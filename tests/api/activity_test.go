package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// settled is an order that was delivered, invoiced and paid.
func (w works) settled() (requisition, order, invoice string) {
	w.h.t.Helper()
	order = w.issued(item{"10", 123_456, 0})
	w.receive(order, "10")
	invoice = w.authorized(order, "10")
	w.h.must(201, w.pay(invoice, 1_234_560, "TR-"+invoice))
	return w.orderData(order)["requisition_id"].(string), order, invoice
}

// FR15: whoever may read a document may comment on it; for others it does not exist.
func TestCommentsFollowTheDocument(t *testing.T) {
	h := newHarness(t)
	w := h.works(9_000_000)
	requisition, order, invoice := w.settled()
	h.redis.FlushAll()   // allow more invitations
	rival := h.office(0) // their finance approver may read all three kinds
	everyone := map[string]person{
		"requester": w.Engineer.person, "manager": w.Manager.person, "buyer": w.Buyer.person, "receiver": w.Receiver.person,
		"payer": w.Payer.person, "finance": w.Finance.person, "admin": w.Admin,
	}

	for _, document := range []string{"/requisitions/" + requisition, "/purchase-orders/" + order, "/invoices/" + invoice} {
		written := 0
		for name, p := range everyone {
			allowed := w.call(p, "GET", document, nil).Status
			posted := w.call(p, "POST", document+"/comments", object{"body": "  From " + name + " \n"})
			if allowed != 200 {
				assert.Equal(t, allowed, posted.Status, "%s on %s", name, document)
				assert.Equal(t, allowed, w.call(p, "GET", document+"/comments", nil).Status)
				assert.Equal(t, allowed, w.call(p, "GET", document+"/timeline", nil).Status)
				continue
			}
			written++
			comment := h.must(201, posted).data()
			assert.Equal(t, "From "+name, comment["body"])
			list := h.must(200, w.call(p, "GET", document+"/comments", nil)).list()
			require.Len(t, list, written)
			assert.Equal(t, comment, list[0], "newest first")
			assert.Equal(t, strings.Split(p.Email, "@")[0], comment["author"].(object)["display_name"])
		}
		assert.Greater(t, written, 2)
		for _, path := range []string{"/comments", "/timeline"} {
			assert.Equal(t, 404, rival.call(rival.Finance.person, "GET", document+path, nil).Status)
		}
		assert.Equal(t, 404, rival.call(rival.Finance.person, "POST", document+"/comments", object{"body": "x"}).Status)
	}
	assert.Equal(t, 404, w.call(w.Buyer.person, "GET", "/requisitions/"+order+"/comments", nil).Status, "an order is no requisition")
	assert.Equal(t, 404, w.call(w.Finance.person, "GET", "/invoices/"+uuid.NewString()+"/timeline", nil).Status)
}

func TestCommentRules(t *testing.T) {
	h := newHarness(t)
	o := h.office(1_000)
	path := "/requisitions/" + o.draft(o.Engineer.person, 100) + "/comments"
	post := func(key string, body any) response {
		return h.callWithKey(key, o.Engineer.Token, o.ID, "POST", path, body)
	}

	for name, body := range map[string]any{
		"blank": object{"body": " \n "}, "empty": object{"body": ""}, "too long": object{"body": strings.Repeat("é", 2001)}, "missing": object{},
	} {
		assert.Contains(t, []int{400, 422}, post(uuid.NewString(), body).Status, name)
	}
	h.must(201, post(uuid.NewString(), object{"body": strings.Repeat("é", 2000)}))
	key := uuid.NewString()
	first := h.must(201, post(key, object{"body": "<script>alert(1)</script>"}))
	again := h.must(201, post(key, object{"body": "<script>alert(1)</script>"}))
	assert.Equal(t, first.data(), again.data(), "a repeated request writes one comment")
	assert.Equal(t, 409, post(key, object{"body": "other"}).Status)
	assert.Equal(t, 400, h.callWithKey("", o.Engineer.Token, o.ID, "POST", path, object{"body": "x"}).Status, "needs a key")
	page := h.must(200, o.call(o.Engineer.person, "GET", path+"?limit=1", nil))
	assert.Equal(t, "<script>alert(1)</script>", page.list()[0]["body"], "stored as written; it is plain text")
	next := page.Body["meta"].(object)["next_cursor"].(string)
	assert.Len(t, h.must(200, o.call(o.Engineer.person, "GET", path+"?cursor="+next, nil)).list(), 1)
	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
		assert.Contains(t, []int{404, 405}, o.call(o.Engineer.person, method, path, nil).Status)
	}
}

// FR15: a timeline tells who did what, and never how much.
func TestTimelines(t *testing.T) {
	h := newHarness(t)
	w := h.works(9_000_000)
	requisition, order, invoice := w.settled()
	payment := h.must(200, w.finance("GET", "/invoices/"+invoice+"/payments", nil)).list()[0]["id"].(string)
	h.must(200, w.reversePayment(payment))
	timeline := func(p person, path string) (actions []string, entries []object, raw string) {
		r := h.must(200, w.call(p, "GET", path+"/timeline?limit=100", nil))
		entries = r.list()
		for i := range entries {
			actions = append(actions, entries[len(entries)-1-i]["action"].(string))
		}
		return actions, entries, r.Raw
	}

	actions, entries, raw := timeline(w.Engineer.person, "/requisitions/"+requisition)
	assert.Equal(t, []string{"requisition.create", "requisition.submit", "requisition.approve", "approval_task.decide", "requisition.order"}, sortedPairs(actions))
	decision := find(entries, "approval_task.decide")
	assert.Equal(t, "APPROVED", decision["decision"])
	assert.Equal(t, "because", decision["reason"])
	assert.NotEmpty(t, decision["step"])
	assert.Equal(t, strings.Split(w.Manager.Email, "@")[0], decision["actor"].(object)["display_name"])
	all := raw

	actions, _, raw = timeline(w.Buyer.person, "/purchase-orders/"+order)
	for _, action := range []string{"purchase_order.create", "purchase_order.submit", "purchase_order.approve", "approval_task.decide", "purchase_order.issue", "receipt.create", "receipt.post"} {
		assert.Contains(t, actions, action)
	}
	assert.NotContains(t, strings.Join(actions, " "), "invoice", "invoices have their own timeline")
	all += raw

	actions, entries, raw = timeline(w.Payer.person, "/invoices/"+invoice)
	// Authorizing matches once more.
	assert.Equal(t, []string{"invoice.create", "invoice.match", "invoice.match", "invoice.authorize", "payment.record", "payment.reverse"}, actions)
	assert.Equal(t, "bounced", find(entries, "payment.reverse")["reason"])
	all += raw

	for _, amount := range []string{"123456", "1234560", "_minor", "TR-"} {
		assert.NotContains(t, all, amount)
	}
	page := h.must(200, w.call(w.Payer.person, "GET", "/invoices/"+invoice+"/timeline?limit=2", nil))
	require.Len(t, page.list(), 2)
	rest := h.must(200, w.call(w.Payer.person, "GET", "/invoices/"+invoice+"/timeline?cursor="+page.Body["meta"].(object)["next_cursor"].(string), nil))
	assert.Len(t, rest.list(), 4)
}

// sortedPairs orders two entries of one transaction, whose times are equal.
func sortedPairs(actions []string) []string {
	for i := range len(actions) - 1 {
		if actions[i] == "approval_task.decide" && actions[i+1] == "requisition.approve" {
			actions[i], actions[i+1] = actions[i+1], actions[i]
		}
	}
	return actions
}

func find(entries []object, action string) object {
	for _, entry := range entries {
		if entry["action"] == action {
			return entry
		}
	}
	return nil
}

func TestSearchingLists(t *testing.T) {
	h := newHarness(t)
	w := h.works(9_000_000)
	requisition, order, invoice := w.settled()
	draft := requisitionBody(w.Project, w.Category, 100)
	draft["justification"] = "Lights for 100% of the Lobby_1"
	lobby := h.must(201, w.call(w.Engineer.person, "POST", "/requisitions", draft)).id()
	ids := func(p person, path, q string) (ids []string) {
		for _, row := range h.must(200, w.call(p, "GET", path+"?q="+strings.ReplaceAll(strings.ReplaceAll(q, "%", "%25"), " ", "%20"), nil)).list() {
			ids = append(ids, row["id"].(string))
		}
		return ids
	}
	number := w.requisition(requisition)["number"].(string)
	orderNumber := w.orderData(order)["number"].(string)
	invoiceNumber := w.invoice(invoice)["supplier_number"].(string)

	assert.Equal(t, []string{requisition}, ids(w.Engineer.person, "/requisitions", strings.ToLower(number)))
	assert.Equal(t, []string{lobby}, ids(w.Engineer.person, "/requisitions", "the lobby"))
	assert.Equal(t, []string{lobby}, ids(w.Engineer.person, "/requisitions", "100%"), "a percent sign is only a percent sign")
	assert.Empty(t, ids(w.Engineer.person, "/requisitions", "lobbyx1"))
	assert.Empty(t, ids(w.Engineer.person, "/requisitions", "o_b"))
	assert.Empty(t, ids(w.Manager.person, "/requisitions", "nothing like this"))
	for _, q := range []string{orderNumber, number, "gulf cab"} {
		assert.Equal(t, []string{order}, ids(w.Buyer.person, "/purchase-orders", q), q)
	}
	for _, q := range []string{invoiceNumber, orderNumber, "CABLES"} {
		assert.Equal(t, []string{invoice}, ids(w.Payer.person, "/invoices", q), q)
	}
	assert.Empty(t, ids(w.Payer.person, "/invoices", "steel"))

	// Searching must not reach beyond what the lists show.
	outsider := w.join(h.person("outsider"), "requester")
	assert.Empty(t, ids(outsider.person, "/requisitions", number))
	stranger := h.shop(0)
	assert.Empty(t, h.must(200, stranger.buy("GET", "/purchase-orders?q="+orderNumber, nil)).list())
	assert.Equal(t, 400, w.buy("GET", "/purchase-orders?q=", nil).Status)
	assert.Equal(t, 400, w.buy("GET", "/purchase-orders?q="+strings.Repeat("x", 101), nil).Status)
}
