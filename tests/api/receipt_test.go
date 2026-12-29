package api_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// FR10: goods arrive in parts. Rejected goods are noted, but do not count.
func TestReceivingInParts(t *testing.T) {
	h := newHarness(t)
	w := h.works(10_000_000)
	order := w.issued(item{"100", 5_000, 500}, item{"2.5", 1_000, 0})
	lines := w.orderLines(order)
	assert.Equal(t, []any{"0.000", "0.000", "0.000"}, []any{lines[0]["accepted_quantity"], lines[0]["short_closed_quantity"], lines[0]["invoiced_quantity"]})
	body := w.receiptBody(order, "80")
	body["lines"].([]object)[0]["rejected_quantity"], body["lines"].([]object)[0]["rejection_reason"] = "5", "wet"

	draft := h.must(201, w.receiving("POST", "/purchase-orders/"+order+"/receipts", body))
	assert.Equal(t, "DRAFT", draft.data()["state"])
	assert.NotContains(t, draft.data(), "number")
	assert.Equal(t, "ISSUED", w.orderData(order)["state"], "a draft changes nothing")
	posted := h.must(200, w.post(draft.id())).data()
	assert.Regexp(t, `^GR-20\d\d-000001$`, posted["number"])
	line := posted["lines"].([]any)[0].(object)
	assert.Equal(t, []any{"80.000", "5.000", "wet"}, []any{line["accepted_quantity"], line["rejected_quantity"], line["rejection_reason"]})
	assert.Equal(t, "PARTIALLY_RECEIVED", w.orderData(order)["state"])

	tooMuch := w.post(w.draftReceipt(order, "20.001", "2.5"))
	assert.Equal(t, 422, tooMuch.Status)
	assert.Equal(t, "over_receipt", tooMuch.code())
	assert.Contains(t, tooMuch.Raw, "line 1 by 0.001 m")
	last := w.receive(order, "20", "2.5")
	assert.Equal(t, "RECEIVED", w.orderData(order)["state"])
	assert.Equal(t, "invalid_state", w.receiving("POST", "/purchase-orders/"+order+"/receipts", body).code())

	assert.Equal(t, "REVERSED", h.must(200, w.reverseReceipt(last)).data()["state"])
	assert.Equal(t, "PARTIALLY_RECEIVED", w.orderData(order)["state"])
	assert.Equal(t, "invalid_state", w.reverseReceipt(last).code())
	h.must(200, w.reverseReceipt(draft.id()))
	assert.Equal(t, "ISSUED", w.orderData(order)["state"])
	assert.Equal(t, balance{Allocated: 10_000_000, Committed: 527_500, Available: 9_472_500}, w.balance(), "goods alone cost nothing yet")
	assert.Equal(t, 2, h.count("outbox_events", "organization_id = $1 AND event_type = 'receipt.posted'", w.ID))
	h.requireLedgerMatches(t)
}

func TestReceiptRefusals(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order, other := w.issued(item{"10", 100, 0}), w.issued(item{"10", 100, 0})
	path := "/purchase-orders/" + order + "/receipts"
	for field, change := range map[string]func(body, line object){
		"received_on":                    func(body, _ object) { body["received_on"] = time.Now().AddDate(0, 0, 2).Format(time.DateOnly) },
		"lines.0.accepted_quantity":      func(_, line object) { line["accepted_quantity"] = "0" },
		"lines.0.rejection_reason":       func(_, line object) { line["rejected_quantity"] = "1" },
		"lines.0.purchase_order_line_id": func(_, line object) { line["purchase_order_line_id"] = w.orderLines(other)[0]["id"] },
		"lines.1.purchase_order_line_id": func(body, line object) { body["lines"] = []object{line, line} },
	} {
		body := w.receiptBody(order, "1")
		change(body, body["lines"].([]object)[0])
		r := w.receiving("POST", path, body)
		assert.Equal(t, 422, r.Status, field)
		assert.Contains(t, r.Raw, `"field":"`+field+`"`)
	}
	draft, _ := w.orderAt("APPROVED", 1_000, 1_000)
	assert.Equal(t, "invalid_state", w.receiving("POST", "/purchase-orders/"+draft+"/receipts", w.receiptBody(draft, "1")).code())
	assert.Equal(t, 403, w.buy("POST", path, w.receiptBody(order, "1")).Status, "buyers do not receive")

	id := w.draftReceipt(order, "1")
	patched := h.must(200, w.receiving("PATCH", "/receipts/"+id, object{
		"version": 1, "remarks": "two boxes", "lines": w.receiptBody(order, "2")["lines"],
	})).data()
	assert.Equal(t, []any{"two boxes", "DN-1"}, []any{patched["remarks"], patched["delivery_note"]})
	assert.Equal(t, "stale_version", w.post(id).code())
	assert.Equal(t, "stale_version", w.receiving("PATCH", "/receipts/"+id, object{"version": 1, "remarks": "x"}).code())
	assert.Equal(t, "invalid_state", w.reverseReceipt(id).code())
	h.must(200, w.receiving("POST", "/receipts/"+id+"/post", object{"version": 2}))
	assert.Equal(t, "2.000", w.orderLines(order)[0]["accepted_quantity"])
	assert.Equal(t, "invalid_state", w.receiving("PATCH", "/receipts/"+id, object{"version": 3, "remarks": "x"}).code())
	assert.Equal(t, 422, w.receiving("POST", "/receipts/"+id+"/reverse", object{"reason": "  "}).Status)
}

// Receivers work on their own projects only; others cannot tell that the order exists.
func TestReceiversStayInTheirProjects(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order := w.issued(item{"10", 100, 0})
	id := w.receive(order, "4")
	stranger := w.join(h.person("stranger"), "receiver")
	do := func(method, path string, body any) int { return w.call(stranger.person, method, path, body).Status }

	assert.Equal(t, 404, do("GET", "/purchase-orders/"+order+"/receipts", nil))
	assert.Equal(t, 404, do("POST", "/purchase-orders/"+order+"/receipts", w.receiptBody(order, "1")))
	assert.Equal(t, 404, do("GET", "/receipts/"+id, nil))
	assert.Equal(t, 404, do("PATCH", "/receipts/"+id, object{"version": 1, "remarks": "x"}))
	assert.Equal(t, 404, do("POST", "/receipts/"+id+"/post", object{"version": 1}))
	assert.Equal(t, 404, do("POST", "/receipts/"+id+"/reverse", object{"reason": "x"}))
	assert.Len(t, h.must(200, w.receiving("GET", "/purchase-orders/"+order+"/receipts", nil)).list(), 1)
	assert.Equal(t, id, h.must(200, w.receiving("GET", "/receipts/"+id, nil)).id())
}

func TestReceiptPages(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order := w.issued(item{"10", 100, 0})
	for range 5 {
		w.draftReceipt(order, "1")
	}
	seen, path := map[any]bool{}, "/purchase-orders/"+order+"/receipts?limit=2"
	cursor := ""
	for range 3 {
		page := h.must(200, w.receiving("GET", path+cursor, nil))
		for _, receipt := range page.list() {
			seen[receipt["id"]] = true
			assert.Len(t, receipt["lines"], 1)
		}
		if next, ok := page.Body["meta"].(object)["next_cursor"].(string); ok {
			cursor = "&cursor=" + next
		}
	}
	assert.Len(t, seen, 5)
}

// FR14: what will not come is given back, what came can still be invoiced.
func TestShortClosing(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order := w.issued(item{"100", 5_000, 500})
	assert.Equal(t, "invalid_state", w.shortClose(order).code(), "nothing accepted: cancel instead")
	receipt := w.receive(order, "80")
	assert.Equal(t, "invalid_state", w.cancelOrder(order).code())
	w.authorized(order, "30")
	draft := w.draftReceipt(order, "1")

	closed := h.must(200, w.shortClose(order)).data()

	assert.Equal(t, "RECEIVED", closed["state"])
	assert.Equal(t, "20.000", closed["lines"].([]any)[0].(object)["short_closed_quantity"])
	assert.Equal(t, balance{Allocated: 1_000_000, Committed: 262_500, Spent: 157_500, Available: 580_000}, w.balance())
	assert.Equal(t, "invalid_state", w.post(draft).code())
	assert.Equal(t, "invalid_state", w.reverseReceipt(receipt).code(), "an invoice uses these goods")
	assert.Equal(t, 1, h.count("po_short_closes", "purchase_order_id = $1 AND reason = 'supplier stopped'", order))
	assert.Equal(t, 1, h.count("budget_movements", "organization_id = $1 AND source_type = 'SHORT_CLOSE' AND committed_delta = -105000", w.ID))
	h.requireLedgerMatches(t)
}

// An order whose goods were all returned is like a new one, but may be partly released.
func TestCancellingAfterReturningEverything(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order := w.issued(item{"10", 1_000, 0})
	receipt := w.receive(order, "4")
	h.must(200, w.shortClose(order))
	assert.Equal(t, int64(4_000), w.balance().Committed)
	h.must(200, w.reverseReceipt(receipt))
	draft := h.must(201, w.enter(w.billBody(order, "4"))).id()
	assert.Equal(t, "invalid_state", w.cancelOrder(order).code(), "an invoice is open")
	h.must(200, w.voidInvoice(draft))

	assert.Equal(t, "CANCELLED", h.must(200, w.cancelOrder(order)).data()["state"])

	assert.Equal(t, balance{Allocated: 1_000_000, Available: 1_000_000}, w.balance())
	assert.Equal(t, "invalid_state", w.enter(w.billBody(order, "1")).code())
	h.requireLedgerMatches(t)
}

func TestForeignSettlementsLookMissing(t *testing.T) {
	h := newHarness(t)
	w, rival := h.works(1_000_000), h.works(1_000_000)
	order := rival.issued(item{"10", 100, 0})
	receipt, invoice := rival.receive(order, "10"), rival.authorized(order, "5")
	payment := h.must(201, rival.pay(invoice, 100, "TR-1")).id()
	own := w.issued(item{"10", 100, 0})

	for name, r := range map[string]response{
		"receipts": w.receiving("GET", "/purchase-orders/"+order+"/receipts", nil), "receipt": w.receiving("GET", "/receipts/"+receipt, nil),
		"receive": w.receiving("POST", "/purchase-orders/"+order+"/receipts", rival.receiptBody(order, "1")),
		"post":    w.post(receipt), "reverse receipt": w.reverseReceipt(receipt),
		"invoice": w.finance("GET", "/invoices/"+invoice, nil), "match": w.match(invoice), "authorize": w.authorizeInvoice(invoice),
		"void": w.voidInvoice(invoice), "reverse invoice": w.reverseInvoice(invoice),
		"payments": w.finance("GET", "/invoices/"+invoice+"/payments", nil), "pay": w.pay(invoice, 1, "TR-2"),
		"reverse payment": w.reversePayment(payment), "short-close": w.shortClose(order), "close": w.closeOrder(order),
	} {
		assert.Equal(t, 404, r.Status, name)
	}
	assert.Equal(t, 422, w.enter(rival.billBody(order, "1")).Status)
	mixed := w.billBody(own, "1")
	mixed["lines"].([]object)[0]["purchase_order_line_id"] = rival.orderLines(order)[0]["id"]
	assert.Equal(t, 422, w.enter(mixed).Status)
	assert.Empty(t, h.must(200, w.finance("GET", "/invoices?purchase_order_id="+order, nil)).list())
	assert.Equal(t, 404, w.post(uuid.NewString()).Status)
	require.Equal(t, "PARTIALLY_PAID", rival.invoice(invoice)["state"])
}
