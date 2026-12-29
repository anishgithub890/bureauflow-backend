package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/platform/scanner"
	"bureauflow/tests/dbtest"
)

// FR15: who may read a document may see its files; adding one needs the right to work on it.
func TestAttachmentsFollowTheDocument(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	w := h.works(9_000_000)
	requisition, order, invoice := w.settled()
	receipt := h.must(200, w.call(w.Receiver.person, "GET", "/purchase-orders/"+order+"/receipts", nil)).list()[0]["id"].(string)
	h.redis.FlushAll()
	rival := h.office(0)
	everyone := map[string]person{
		"requester": w.Engineer.person, "manager": w.Manager.person, "buyer": w.Buyer.person, "receiver": w.Receiver.person,
		"payer": w.Payer.person, "finance": w.Finance.person, "admin": w.Admin,
	}
	for _, document := range []struct {
		subject, path, id string
		writers           []string
	}{
		{"REQUISITION", "/requisitions/", requisition, []string{"requester"}},
		{"PURCHASE_ORDER", "/purchase-orders/", order, []string{"buyer"}},
		{"GOODS_RECEIPT", "/receipts/", receipt, []string{"receiver"}},
		{"INVOICE", "/invoices/", invoice, []string{"payer", "finance"}},
	} {
		var id string
		for name, p := range everyone {
			readable := w.call(p, "GET", document.path+document.id, nil).Status
			started := w.call(p, "POST", "/attachments/initiate", fileInput(document.subject, document.id, name+".pdf", len(pdf)))
			switch {
			case slices.Contains(document.writers, name):
				require.Equal(t, 201, started.Status, "%s on %s: %s", name, document.subject, started.Raw)
				id, _ = w.uploaded(p, document.subject, document.id, name+".pdf", pdf)
			case readable == 200:
				assert.Equal(t, 403, started.Status, "%s on %s", name, document.subject)
			default:
				assert.Equal(t, readable, started.Status, "%s on %s", name, document.subject)
			}
		}
		worker.check(ordinaryScan)
		for name, p := range everyone {
			readable := w.call(p, "GET", document.path+document.id, nil).Status
			list := w.call(p, "GET", document.path+document.id+"/attachments", nil)
			assert.Equal(t, readable, list.Status, "%s on %s", name, document.subject)
			expected := 404
			if readable == 200 {
				expected = 200
				assert.NotEmpty(t, list.list())
			}
			assert.Equal(t, expected, w.call(p, "GET", "/attachments/"+id, nil).Status, "%s on %s", name, document.subject)
			assert.Equal(t, expected, w.call(p, "GET", "/attachments/"+id+"/download", nil).Status, "%s on %s", name, document.subject)
		}
		for _, path := range []string{document.path + document.id + "/attachments", "/attachments/" + id, "/attachments/" + id + "/download"} {
			assert.Equal(t, 404, rival.call(rival.Finance.person, "GET", path, nil).Status, path)
		}
		theft := rival.call(rival.Finance.person, "POST", "/attachments/initiate", fileInput(document.subject, document.id, "x.pdf", 5))
		assert.Contains(t, []int{403, 404}, theft.Status)
	}
}

func TestAttachmentLifecycle(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	o := h.office(10_000)
	requisition, _ := o.submitted(100)
	engineer := o.Engineer.person
	started := h.must(201, o.call(engineer, "POST", "/attachments/initiate", fileInput("REQUISITION", requisition, " Angebot كهرباء.PDF ", len(pdf)))).data()
	file, upload := started["attachment"].(object), started["upload"].(object)
	id := file["id"].(string)
	expiry, err := time.Parse(time.RFC3339, upload["expires_at"].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now().Add(10*time.Minute), expiry, 5*time.Second)
	assert.Contains(t, upload["url"], fmt.Sprintf("size=%d&valid=10m0s", len(pdf)))
	assert.NotContains(t, upload["url"], "Angebot", "the name is no part of the storage path")
	assert.Equal(t, "Angebot كهرباء.PDF", file["file_name"])
	assert.Equal(t, "PENDING_UPLOAD", file["state"])

	list := func(p person) []object {
		return h.must(200, o.call(p, "GET", "/requisitions/"+requisition+"/attachments", nil)).list()
	}
	assert.Len(t, list(engineer), 1)
	assert.Empty(t, list(o.Manager.person), "others do not see unfinished uploads")
	assert.Equal(t, 404, o.call(o.Manager.person, "POST", "/attachments/"+id+"/complete", nil).Status)
	h.files.upload(upload["url"].(string), pdf)
	for range 2 {
		assert.Equal(t, "QUARANTINED", h.must(200, o.call(engineer, "POST", "/attachments/"+id+"/complete", nil)).data()["state"])
	}
	assert.Equal(t, 1, h.count("audit_logs", "organization_id = $1 AND action = 'attachment.upload'", o.ID))
	assert.Equal(t, 403, o.call(o.Manager.person, "POST", "/attachments/"+id+"/complete", nil).Status)
	assert.Len(t, list(o.Manager.person), 1)
	early := o.call(engineer, "GET", "/attachments/"+id+"/download", nil)
	assert.Equal(t, 409, early.Status)
	assert.Equal(t, "invalid_state", early.code())

	worker.check(ordinaryScan)
	clean := o.attachment(o.Manager.person, id)
	sum := sha256.Sum256(pdf)
	assert.Equal(t, "CLEAN", clean["state"])
	assert.Equal(t, hex.EncodeToString(sum[:]), clean["sha256"])
	assert.Equal(t, "application/pdf", clean["content_type"])
	assert.Equal(t, "CLEAN", h.must(200, o.call(engineer, "POST", "/attachments/"+id+"/complete", nil)).data()["state"])
	download := h.must(200, o.call(o.Manager.person, "GET", "/attachments/"+id+"/download", nil)).data()["url"].(string)
	assert.Contains(t, download, "valid=1m0s")
	assert.Contains(t, download, "name=Angebot كهرباء.PDF&type=application/pdf")
	assert.Equal(t, pdf, h.files.download(download))

	timeline := h.must(200, o.call(o.Manager.person, "GET", "/requisitions/"+requisition+"/timeline", nil)).list()
	assert.Equal(t, "Angebot كهرباء.PDF", find(timeline, "attachment.upload")["file_name"])
	assert.NotContains(t, h.logs.String(), "SECRET", "signed URLs work like passwords")
}

func TestAttachmentRefusals(t *testing.T) {
	h := newHarness(t)
	o := h.office(0)
	draft := o.draft(o.Engineer.person, 100)
	start := func(subject, id, name string, size int) response {
		return o.call(o.Engineer.person, "POST", "/attachments/initiate", fileInput(subject, id, name, size))
	}
	for _, name := range []string{
		"x.exe", "pdf", ".pdf", " .pdf", "x.pdf.exe", "x.svg", "a/b.pdf", `a\b.pdf`, "a\u0000.pdf", "a\r\nX: y.pdf", "a\u202efdp.pdf", strings.Repeat("é", 197) + ".pdf",
	} {
		assert.Contains(t, []int{400, 422}, start("REQUISITION", draft, name, 5).Status, "%q", name)
	}
	h.must(201, start("REQUISITION", draft, strings.Repeat("é", 196)+".pdf", 10<<20))
	assert.Equal(t, 422, start("REQUISITION", draft, "x.pdf", 0).Status)
	assert.Equal(t, 422, start("REQUISITION", draft, "x.pdf", 10<<20+1).Status)
	assert.Equal(t, 422, start("SUPPLIER", draft, "x.pdf", 5).Status)
	assert.Equal(t, 404, start("REQUISITION", uuid.NewString(), "x.pdf", 5).Status)
	assert.Equal(t, 404, o.call(o.Engineer.person, "GET", "/attachments/"+uuid.NewString(), nil).Status)

	h.rewrite(t, `INSERT INTO attachments (id, organization_id, requisition_id, file_name, object_key, size_bytes, upload_expires_at, uploaded_by)
		SELECT uuidv7(), organization_id, requisition_id, 'x.pdf', gen_random_uuid(), 1, now(), uploaded_by FROM attachments, generate_series(1, 49)
		WHERE organization_id = $1`, o.ID)
	full := start("REQUISITION", draft, "x.pdf", 5)
	assert.Equal(t, 422, full.Status)
	assert.Equal(t, "too_many_files", full.code())
	page := h.must(200, o.call(o.Engineer.person, "GET", "/requisitions/"+draft+"/attachments?limit=30", nil))
	rest := h.must(200, o.call(o.Engineer.person, "GET", "/requisitions/"+draft+"/attachments?limit=30&cursor="+page.Body["meta"].(object)["next_cursor"].(string), nil))
	assert.Len(t, append(page.list(), rest.list()...), 50)
}

func TestOnlyTheUploaderCompletes(t *testing.T) {
	h := newHarness(t)
	w := h.works(100_000)
	order := w.issued(item{"10", 100, 0})
	w.receive(order, "10")
	invoice := h.must(201, w.enter(w.billBody(order, "10"))).id()
	started := h.must(201, w.call(w.Payer.person, "POST", "/attachments/initiate", fileInput("INVOICE", invoice, "a.pdf", 5))).data()
	complete := func(p person) int {
		return w.call(p, "POST", "/attachments/"+started["attachment"].(object)["id"].(string)+"/complete", nil).Status
	}

	assert.Equal(t, 404, complete(w.Finance.person), "not visible yet")
	assert.Equal(t, 200, complete(w.Payer.person))
	assert.Equal(t, 403, complete(w.Finance.person))
}

// N13: only what the scanner has seen and found clean ever leaves quarantine.
func TestOnlyCheckedFilesAreReleased(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	o := h.office(0)
	draft := o.draft(o.Engineer.person, 100)
	big := append(bytes.Clone(pdf), make([]byte, 10<<20)...)
	for name, file := range map[string]struct {
		name    string
		content []byte
		reason  any // nil for clean files
	}{
		"pdf": {"a.pdf", pdf, nil}, "png": {"a.png", png, nil}, "jpeg": {"a.JPEG", jpeg, nil}, "jpg": {"a.jpg", jpeg, nil},
		"virus": {"a.pdf", append(bytes.Clone(pdf), "VIRUS"...), "MALWARE"}, "locked": {"a.pdf", append(bytes.Clone(pdf), "PASSWORD"...), "UNSCANNABLE"},
		"program": {"a.pdf", []byte("MZ\x90\x00"), "WRONG_TYPE"}, "page": {"a.pdf", []byte("<html><script>"), "WRONG_TYPE"},
		"other type": {"a.png", pdf, "WRONG_TYPE"}, "empty": {"a.pdf", []byte{}, "WRONG_TYPE"},
		"never uploaded": {"a.pdf", nil, "MISSING"},
	} {
		id, _ := o.uploaded(o.Engineer.person, "REQUISITION", draft, file.name, file.content)
		worker.check(ordinaryScan)
		checked := o.attachment(o.Engineer.person, id)
		assert.Equal(t, file.reason, checked["rejection_reason"], name)
		download := o.call(o.Engineer.person, "GET", "/attachments/"+id+"/download", nil)
		if file.reason == nil {
			assert.Equal(t, 200, download.Status, name)
			assert.EqualValues(t, len(file.content), checked["size_bytes"])
			continue
		}
		assert.Equal(t, "REJECTED", checked["state"], name)
		assert.Equal(t, 409, download.Status, name)
	}
	_, clean := h.files.count()
	assert.Equal(t, 4, clean)
	entry := find(h.must(200, o.call(o.Engineer.person, "GET", "/requisitions/"+draft+"/timeline?limit=100", nil)).list(), "attachment.reject")
	assert.NotEmpty(t, entry["reason"])
	assert.NotContains(t, entry, "actor", "the system rejected it")

	// Storage normally refuses more than was announced, but the check does not rely on it.
	started := h.must(201, o.call(o.Engineer.person, "POST", "/attachments/initiate", fileInput("REQUISITION", draft, "a.pdf", 5))).data()
	h.files.upload(started["upload"].(object)["url"].(string), big)
	id := started["attachment"].(object)["id"].(string)
	h.must(200, o.call(o.Engineer.person, "POST", "/attachments/"+id+"/complete", nil))
	worker.check(ordinaryScan)
	assert.Equal(t, "TOO_LARGE", o.attachment(o.Engineer.person, id)["rejection_reason"])
}

// N13: swapping the file during or after the scan changes nothing.
func TestReplacingAFileAfterTheScan(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	o := h.office(0)
	virus := append(bytes.Clone(pdf), "VIRUS"...)
	id, url := o.uploaded(o.Engineer.person, "REQUISITION", o.draft(o.Engineer.person, 100), "a.pdf", pdf)

	worker.check(func(content []byte) (scanner.Verdict, error) {
		h.files.upload(url, virus)
		return ordinaryScan(content)
	})
	h.files.upload(url, virus)
	worker.check(ordinaryScan)

	assert.Equal(t, "CLEAN", o.attachment(o.Engineer.person, id)["state"])
	download := h.must(200, o.call(o.Engineer.person, "GET", "/attachments/"+id+"/download", nil)).data()["url"].(string)
	assert.Equal(t, pdf, h.files.download(download))
}

func (h *harness) dueNow(t *testing.T, organization string) {
	t.Helper()
	h.exec(t, "UPDATE attachment_jobs SET available_at = now() WHERE organization_id = '"+organization+"'")
}

// Files wait for a scanner or storage that is down, however long that takes.
func TestFilesWaitDuringAnOutage(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	o := h.office(0)
	id, _ := o.uploaded(o.Engineer.person, "REQUISITION", o.draft(o.Engineer.person, 100), "a.pdf", pdf)
	down := func([]byte) (scanner.Verdict, error) {
		return scanner.Unknown, fmt.Errorf("%w: refused", scanner.ErrUnavailable)
	}
	for i := range 24 {
		h.files.down = i%2 == 0
		worker.check(down)
		require.Equal(t, 1, h.count("attachment_jobs", "organization_id = $1 AND attempts = 0 AND lease_token IS NULL AND available_at > now()", o.ID))
		h.dueNow(t, o.ID)
	}
	assert.Equal(t, "QUARANTINED", o.attachment(o.Engineer.person, id)["state"])
	_, clean := h.files.count()
	assert.Zero(t, clean)

	h.files.down = false
	worker.check(ordinaryScan)
	assert.Equal(t, "CLEAN", o.attachment(o.Engineer.person, id)["state"])
}

// A file that always fails, or crashes the worker, is rejected in the end and never released.
func TestFilesThatCannotBeCheckedAreRejected(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	o := h.office(0)
	draft := o.draft(o.Engineer.person, 100)
	failing, _ := o.uploaded(o.Engineer.person, "REQUISITION", draft, "a.pdf", pdf)
	tries := 0
	for range 14 {
		worker.check(func([]byte) (scanner.Verdict, error) {
			tries++
			if tries%2 == 0 {
				return scanner.Unknown, nil // no error, but no verdict either
			}
			return scanner.Unknown, errors.New("connection reset")
		})
		h.exec(t, "UPDATE attachment_jobs j SET available_at = now() FROM attachments a WHERE a.id = j.attachment_id AND a.state = 'QUARANTINED'")
	}
	assert.Equal(t, 10, tries)
	assert.Equal(t, "UNSCANNABLE", o.attachment(o.Engineer.person, failing)["rejection_reason"])

	crashing, _ := o.uploaded(o.Engineer.person, "REQUISITION", draft, "b.pdf", pdf)
	h.exec(t, "UPDATE attachment_jobs SET attempts = 10, lease_token = uuidv7() WHERE attachment_id = '"+crashing+"'")
	worker.check(func([]byte) (scanner.Verdict, error) { t.Error("must not be tried again"); return scanner.Clean, nil })
	assert.Equal(t, "UNSCANNABLE", o.attachment(o.Engineer.person, crashing)["rejection_reason"])
}

// The quarantine is emptied, but only when the upload URL no longer works.
func TestQuarantineIsEmptied(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	o := h.office(0)
	draft := o.draft(o.Engineer.person, 100)
	o.uploaded(o.Engineer.person, "REQUISITION", draft, "a.pdf", pdf)
	o.uploaded(o.Engineer.person, "REQUISITION", draft, "b.pdf", append(bytes.Clone(pdf), "VIRUS"...))
	abandoned := h.must(201, o.call(o.Engineer.person, "POST", "/attachments/initiate", fileInput("REQUISITION", draft, "c.pdf", 5))).data()
	h.files.upload(abandoned["upload"].(object)["url"].(string), pdf)
	jobs := func(where string) int {
		return h.count("attachment_jobs j JOIN attachments a ON a.id = j.attachment_id", "j.organization_id = $1 AND "+where, o.ID)
	}
	worker.check(ordinaryScan)
	quarantined, clean := h.files.count()
	assert.Equal(t, 3, quarantined, "the upload URLs still work")
	assert.Equal(t, 1, clean)
	assert.Equal(t, 2, jobs("j.available_at = a.upload_expires_at + interval '1 minute' AND a.state <> 'PENDING_UPLOAD'"))
	assert.Equal(t, 1, jobs("j.available_at BETWEEN now() + interval '23 hours' AND now() + interval '24 hours' AND a.state = 'PENDING_UPLOAD'"))

	h.dueNow(t, o.ID)
	h.files.down = true
	worker.check(ordinaryScan)
	assert.Equal(t, 3, jobs("true"), "tried again when storage is back")
	h.files.down = false
	h.dueNow(t, o.ID)
	worker.check(ordinaryScan)

	quarantined, clean = h.files.count()
	assert.Zero(t, quarantined)
	assert.Equal(t, 1, clean)
	assert.Zero(t, jobs("true"))
	assert.Equal(t, 2, h.count("attachments", "organization_id = $1", o.ID), "the abandoned one is forgotten")
	assert.Equal(t, 404, o.call(o.Engineer.person, "POST", "/attachments/"+abandoned["attachment"].(object)["id"].(string)+"/complete", nil).Status)
}

func TestSeveralWorkersCheckEachFileOnce(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	o := h.office(0)
	draft := o.draft(o.Engineer.person, 100)
	for i := range 8 {
		o.uploaded(o.Engineer.person, "REQUISITION", draft, "a.pdf", fmt.Appendf(bytes.Clone(pdf), "%d", i))
	}
	var mu sync.Mutex
	seen := map[string]int{}
	var workers sync.WaitGroup
	for range 4 {
		workers.Go(func() {
			worker.check(func(content []byte) (scanner.Verdict, error) {
				mu.Lock()
				defer mu.Unlock()
				seen[string(content)]++
				return scanner.Clean, nil
			})
		})
	}
	workers.Wait()
	assert.Len(t, seen, 8)
	for content, times := range seen {
		assert.Equal(t, 1, times, content)
	}

	// A worker that lost its lease must not decide.
	id, _ := o.uploaded(o.Engineer.person, "REQUISITION", draft, "late.pdf", pdf)
	_, err := worker.checker(func([]byte) (scanner.Verdict, error) {
		h.exec(t, "UPDATE attachment_jobs SET lease_token = uuidv7() WHERE attachment_id = '"+id+"'")
		return scanner.Clean, nil
	}).CheckNext(context.Background())
	require.ErrorContains(t, err, "lease ended")
	assert.Equal(t, "QUARANTINED", o.attachment(o.Engineer.person, id)["state"])
}

// Even a broken or hijacked API cannot release a file: the database does not let it.
func TestOnlyTheWorkerCanReleaseFiles(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	worker := h.worker()
	o := h.office(0)
	draft := o.draft(o.Engineer.person, 100)
	id, _ := o.uploaded(o.Engineer.person, "REQUISITION", draft, "a.pdf", pdf)
	pending := h.must(201, o.call(o.Engineer.person, "POST", "/attachments/initiate", fileInput("REQUISITION", draft, "b.pdf", 5))).data()["attachment"].(object)["id"].(string)
	run := func(url, sql string, args ...any) (int64, error) {
		pool, err := pgxpool.New(ctx, url)
		require.NoError(t, err)
		defer pool.Close()
		var changed int64
		err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT set_config('app.org_id', $1, true), set_config('app.user_id', $2, true)", o.ID, h.userID(o.Engineer.Email)); err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, sql, args...)
			changed = tag.RowsAffected()
			return err
		})
		return changed, err
	}
	urls := dbtest.Start(t)

	for _, state := range []string{"CLEAN", "REJECTED"} {
		_, err := run(urls.App, "UPDATE attachments SET state = $2 WHERE id = $1", pending, state)
		assert.ErrorContains(t, err, "row-level security")
	}
	changed, err := run(urls.App, "UPDATE attachments SET state = 'QUARANTINED' WHERE id = $1", id)
	require.NoError(t, err)
	assert.Zero(t, changed, "no longer the API's turn")
	clean := "UPDATE attachments SET state = 'CLEAN', content_type = 'application/pdf', sha256 = sha256('x') WHERE id = $1"
	changed, err = run(urls.Worker, clean, pending)
	require.NoError(t, err)
	assert.Zero(t, changed, "not uploaded yet")
	worker.check(func([]byte) (scanner.Verdict, error) { return scanner.Malicious, nil })
	changed, err = run(urls.Worker, clean, id)
	require.NoError(t, err)
	assert.Zero(t, changed, "a rejection is final")
	changed, err = run(urls.Worker, "DELETE FROM attachments WHERE id = $1", id)
	require.NoError(t, err)
	assert.Zero(t, changed, "only unfinished uploads can be forgotten")
}
