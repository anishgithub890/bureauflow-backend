package attachment

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/attachment/store"
	"bureauflow/internal/audit"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/outbox"
	"bureauflow/internal/platform/scanner"
	"bureauflow/internal/platform/storage"
)

const (
	entityType     = "attachment"
	outageDelay    = 30 * time.Second // before a file is tried again after an outage
	expiryMargin   = time.Minute      // for clocks that differ
	maxErrorLength = 500
)

var errLeaseLost = errors.New("the lease ended before the file was finished")

// Files is the worker's access to the stored files.
type Files interface {
	ReadUploaded(ctx context.Context, key string, limit int64) ([]byte, error)
	Release(ctx context.Context, key string, content []byte, contentType string) error
	RemoveUploaded(ctx context.Context, key string) error
}

// Scanner looks for malware.
type Scanner interface {
	Scan(ctx context.Context, content []byte) (scanner.Verdict, error)
}

// Checker does what is due for each file: it checks new files, empties the quarantine, and
// forgets uploads that never came. No transaction is open while it talks to storage or the
// scanner.
type Checker struct {
	db      *database.DB
	files   Files
	scanner Scanner
	logger  *slog.Logger
	lease   time.Duration
}

// NewChecker returns a Checker. Lease is how long one file may take before another worker
// may try it.
func NewChecker(db *database.DB, files Files, scan Scanner, logger *slog.Logger, lease time.Duration) *Checker {
	return &Checker{db: db, files: files, scanner: scan, logger: logger, lease: lease}
}

// job is a leased file.
type job struct {
	store.ClaimJobRow
	file  store.FileToProcessRow
	token uuid.UUID
}

func (j job) uploadKey() string { return uploadKey(j.OrganizationID, j.file.ObjectKey) }

// outage is a failure of storage or the scanner, not of the file.
type outage struct{ error }

func (o outage) Unwrap() error { return o.error }

// CheckNext handles one due file and reports whether there may be more. An error means the
// outcome could not be stored; the file returns when its lease ends.
func (c *Checker) CheckNext(ctx context.Context) (found bool, err error) {
	j := job{token: uuid.New()}
	err = c.db.InAnonymousTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		j.ClaimJobRow, err = store.New(tx).ClaimJob(ctx, store.ClaimJobParams{LeaseToken: j.token, LeaseSeconds: c.lease.Seconds()})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim attachment: %w", err)
	}
	// A normal shutdown lets the current file finish.
	ctx = context.WithoutCancel(ctx)
	err = c.process(ctx, j)
	if err == nil || errors.Is(err, errLeaseLost) {
		return true, err
	}
	_, isOutage := errors.AsType[outage](err)
	return !isOutage, c.postpone(ctx, j, err, isOutage)
}

func (c *Checker) process(ctx context.Context, j job) (err error) {
	ctx, cancel := context.WithTimeout(ctx, c.lease)
	defer cancel()
	err = c.db.InSystemTx(ctx, j.OrganizationID, func(ctx context.Context, tx pgx.Tx) error {
		j.file, err = store.New(tx).FileToProcess(ctx, store.FileToProcessParams{OrganizationID: j.OrganizationID, ID: j.AttachmentID})
		return err
	})
	if err != nil {
		return fmt.Errorf("load attachment: %w", err)
	}
	switch openapi.AttachmentState(j.file.State) {
	case openapi.AttachmentStateQUARANTINED:
		decision, err := c.check(ctx, j)
		if err != nil {
			return err
		}
		return c.record(ctx, j, decision)
	case openapi.AttachmentStatePENDINGUPLOAD:
		return c.discard(ctx, j, func(ctx context.Context, queries *store.Queries) (int64, error) {
			return queries.ForgetUpload(ctx, store.ForgetUploadParams{OrganizationID: j.OrganizationID, ID: j.AttachmentID, LeaseToken: j.token})
		})
	default:
		return c.discard(ctx, j, func(ctx context.Context, queries *store.Queries) (int64, error) {
			return queries.DeleteJob(ctx, store.DeleteJobParams{AttachmentID: j.AttachmentID, LeaseToken: j.token})
		})
	}
}

func rejected(reason openapi.AttachmentRejection) store.DecideParams {
	return store.DecideParams{State: string(openapi.AttachmentStateREJECTED), RejectionReason: (*string)(&reason)}
}

// check reads the file once. Everything that follows, including what is released, uses
// those bytes, so replacing the file afterwards has no effect.
func (c *Checker) check(ctx context.Context, j job) (decision store.DecideParams, err error) {
	if j.Attempts > outbox.MaxAttempts {
		return rejected(openapi.UNSCANNABLE), nil
	}
	content, err := c.files.ReadUploaded(ctx, j.uploadKey(), maxSize+1)
	if errors.Is(err, storage.ErrNotFound) {
		return rejected(openapi.MISSING), nil
	}
	if err != nil {
		return decision, outage{err}
	}
	contentType := actualType(content)
	if len(content) > maxSize {
		return rejected(openapi.TOOLARGE), nil
	}
	if contentType != expectedType(j.file.FileName) {
		return rejected(openapi.WRONGTYPE), nil
	}
	verdict, err := c.scanner.Scan(ctx, content)
	if errors.Is(err, scanner.ErrUnavailable) {
		return decision, outage{err}
	}
	if err != nil {
		return decision, err
	}
	switch verdict {
	case scanner.Clean:
		return c.release(ctx, j, content, contentType)
	case scanner.Malicious:
		return rejected(openapi.MALWARE), nil
	case scanner.Uncheckable:
		return rejected(openapi.UNSCANNABLE), nil
	default:
		return decision, fmt.Errorf("no verdict for attachment: %d", verdict)
	}
}

func (c *Checker) release(ctx context.Context, j job, content []byte, contentType string) (store.DecideParams, error) {
	sum, size := sha256.Sum256(content), int64(len(content))
	key := cleanKey(j.OrganizationID, j.file.ObjectKey, hex.EncodeToString(sum[:]))
	if err := c.files.Release(ctx, key, content, contentType); err != nil {
		return store.DecideParams{}, outage{err}
	}
	return store.DecideParams{
		State: string(openapi.AttachmentStateCLEAN), SizeBytes: &size, ContentType: &contentType, Sha256: sum[:],
	}, nil
}

// record stores the decision and plans the removal from quarantine for when the upload URL
// no longer works. Removing the file earlier would let it be uploaded again.
func (c *Checker) record(ctx context.Context, j job, decision store.DecideParams) error {
	decision.OrganizationID, decision.ID = j.OrganizationID, j.AttachmentID
	return c.db.InSystemTx(ctx, j.OrganizationID, func(ctx context.Context, tx pgx.Tx) error {
		queries := store.New(tx)
		held, err := queries.RescheduleJob(ctx, store.RescheduleJobParams{
			AvailableAt: j.file.UploadExpiresAt.Add(expiryMargin), AttachmentID: j.AttachmentID, LeaseToken: j.token,
		})
		if err != nil {
			return fmt.Errorf("plan removal from quarantine: %w", err)
		}
		if held == 0 {
			return errLeaseLost
		}
		if _, err := queries.Decide(ctx, decision); err != nil {
			return fmt.Errorf("record decision: %w", err)
		}
		if decision.RejectionReason == nil {
			return nil
		}
		return audit.Record(ctx, tx, audit.Entry{
			OrganizationID: j.OrganizationID, Action: "attachment.reject", EntityType: entityType, EntityID: j.AttachmentID,
			After: map[string]any{"file_name": j.file.FileName, "reason": *decision.RejectionReason},
		})
	})
}

// discard empties the quarantine of a file and then ends its job.
func (c *Checker) discard(ctx context.Context, j job, end func(context.Context, *store.Queries) (int64, error)) error {
	if err := c.files.RemoveUploaded(ctx, j.uploadKey()); err != nil {
		return outage{err}
	}
	return c.db.InSystemTx(ctx, j.OrganizationID, func(ctx context.Context, tx pgx.Tx) error {
		ended, err := end(ctx, store.New(tx))
		if err != nil {
			return fmt.Errorf("end attachment job: %w", err)
		}
		if ended == 0 {
			return errLeaseLost
		}
		return nil
	})
}

// postpone plans another attempt. After too many the file is rejected, but an outage does
// not count: such files wait until the service is back.
func (c *Checker) postpone(ctx context.Context, j job, cause error, isOutage bool) error {
	attempts, delay := j.Attempts, outbox.RetryDelay(int(j.Attempts))
	if isOutage {
		attempts, delay = attempts-1, outageDelay
	}
	c.logger.WarnContext(ctx, "attachment not processed", "attachment_id", j.AttachmentID, "attempt", j.Attempts, "outage", isOutage, "error", cause)
	text := []rune(cause.Error())
	message := string(text[:min(len(text), maxErrorLength)])
	return c.db.InAnonymousTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := store.New(tx).RescheduleJob(ctx, store.RescheduleJobParams{
			Attempts: attempts, LastError: &message, AvailableAt: time.Now().Add(delay), AttachmentID: j.AttachmentID, LeaseToken: j.token,
		})
		if err != nil {
			return fmt.Errorf("record failure: %w", err)
		}
		return nil
	})
}
