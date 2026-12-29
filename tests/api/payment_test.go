package api_test

import (
	"math/rand/v2"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// FR13, FR14: pay in parts, close, find a bounced transfer, and pay again.
func TestPayingAndClosing(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order := w.issued(item{"10", 1_000, 500})
	assert.Equal(t, "open_obligations", w.closeOrder(order).code(), "nothing received")
	w.receive(order, "10")
	refused := w.closeOrder(order)
	assert.Equal(t, 422, refused.Status)
	assert.Equal(t, "open_obligations", refused.code(), "nothing invoiced")
	id := w.matched(order, "10")
	assert.Equal(t, "invalid_state", w.pay(id, 1, "TR-1").code(), "not authorized")
	h.must(200, w.authorizeInvoice(id))
	spent := w.balance()

	h.must(201, w.pay(id, 10_000, "TR-1"))
	assert.Equal(t, "PARTIALLY_PAID", w.invoice(id)["state"])
	assert.Equal(t, "open_obligations", w.closeOrder(order).code())
	assert.Equal(t, "invalid_state", w.reverseInvoice(id).code(), "reverse the payment first")
	tooMuch := w.pay(id, 501, "TR-2")
	assert.Equal(t, 422, tooMuch.Status)
	assert.Equal(t, "overpayment", tooMuch.code())
	last := h.must(201, w.pay(id, 500, "TR-2")).data()
	assert.Equal(t, []any{"PAID", 10_500.0}, []any{w.invoice(id)["state"], w.invoice(id)["paid_minor"]})
	assert.Equal(t, "overpayment", w.pay(id, 1, "TR-3").code())
	assert.Equal(t, spent, w.balance(), "paying changes no budget")
	assert.Equal(t, 403, w.receiving("POST", "/purchase-orders/"+order+"/close", nil).Status)
	assert.Equal(t, "CLOSED", h.must(200, w.closeOrder(order)).data()["state"])
	assert.Equal(t, "invalid_state", w.closeOrder(order).code())
	assert.Equal(t, "invalid_state", w.enter(w.billBody(order, "1")).code())

	reversed := h.must(200, w.reversePayment(last["id"].(string))).data()
	assert.Equal(t, []any{"REVERSED", "bounced"}, []any{reversed["state"], reversed["reversal"].(object)["reason"]})
	assert.Equal(t, "invalid_state", w.reversePayment(last["id"].(string)).code())
	assert.Equal(t, "RECEIVED", w.orderData(order)["state"], "open again")
	assert.Equal(t, "PARTIALLY_PAID", w.invoice(id)["state"])
	h.must(201, w.pay(id, 500, "TR-2"))
	h.must(200, w.closeOrder(order))
	assert.Len(t, h.must(200, w.finance("GET", "/invoices/"+id+"/payments", nil)).list(), 3)
	assert.Len(t, h.must(200, w.finance("GET", "/invoices/"+id+"/payments?limit=2", nil)).list(), 2)
	assert.Equal(t, 2, h.count("outbox_events", "aggregate_id = $1 AND event_type = 'po.closed'", order))
	h.requireLedgerMatches(t)
}

// FR13: one transfer may pay several invoices, but counts once on each.
func TestPaymentReferences(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order := w.issued(item{"10", 100, 0})
	w.receive(order, "10")
	first, second := w.authorized(order, "4"), w.authorized(order, "6")
	payment := h.must(201, w.pay(first, 100, "FT 2700-1")).id()

	for _, again := range []string{"FT 2700-1", " ft2700-1 "} {
		r := w.pay(first, 100, again)
		assert.Equal(t, 409, r.Status)
		assert.Equal(t, "duplicate", r.code())
	}
	h.must(201, w.pay(second, 600, "FT 2700-1"))
	h.must(200, w.reversePayment(payment))
	assert.Equal(t, "AUTHORIZED", w.invoice(first)["state"])
	h.must(201, w.pay(first, 400, "FT 2700-1"))
	h.requireLedgerMatches(t)
}

func TestPaymentRefusals(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order := w.issued(item{"10", 100, 0})
	w.receive(order, "10")
	id := w.authorized(order, "10")
	path := "/invoices/" + id + "/payments"
	pay := func(p person, change object) response {
		body := object{"amount_minor": 100, "paid_on": today(), "reference": "TR-1"}
		for key, value := range change {
			body[key] = value
		}
		return w.call(p, "POST", path, body)
	}

	future := pay(w.Payer.person, object{"paid_on": time.Now().AddDate(0, 0, 2).Format(time.DateOnly)})
	assert.Contains(t, future.Raw, `"field":"paid_on"`)
	assert.Contains(t, pay(w.Payer.person, object{"reference": " "}).Raw, `"field":"reference"`)
	assert.Equal(t, 422, pay(w.Payer.person, object{"amount_minor": 0}).Status)
	assert.Equal(t, 403, pay(w.Finance2.person, nil).Status)
	assert.Equal(t, 404, w.reversePayment(uuid.NewString()).Status)

	// SOD4: the roles cannot be held together, but a person can move from one to the other.
	h.must(200, w.call(w.Admin, "PUT", "/members/"+w.Finance.ID+"/roles", object{"roles": []string{"payment_recorder"}}))
	r := pay(w.Finance.person, nil)
	assert.Equal(t, 403, r.Status)
	assert.Equal(t, "separation_of_duties", r.code())
	h.must(201, pay(w.Payer.person, nil))
}

// FR14: closing works although 0.004 of the goods, worth less than half a fils, stays without an invoice.
func TestClosingIgnoresAWorthlessRemainder(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000)
	order := w.issued(item{"1", 100, 0})
	w.receive(order, "1")
	id := w.authorized(order, "0.996")
	h.must(201, w.pay(id, 100, "TR-1"))
	assert.Equal(t, balance{Allocated: 1_000, Spent: 100, Available: 900}, w.balance())
	h.must(200, w.closeOrder(order))
	h.requireLedgerMatches(t)
}

// FR10, FR12, FR13: whoever comes second is refused, and nothing is counted twice.
func TestSimultaneousSettlementHasOneWinner(t *testing.T) {
	h := newHarness(t)
	w := h.works(100_000_000)
	twice := func(call func(i string) response, a, b string) []response {
		h.redis.FlushAll() // the rate limit is not under test
		results := together(func() response { return call(a) }, func() response { return call(b) })
		require.Empty(t, withStatus(results, 500))
		require.Len(t, withStatus(results, 200), 1)
		return results
	}
	for range 10 {
		h.redis.FlushAll()
		order := w.issued(item{"10", 100, 0})
		receipts := twice(w.post, w.draftReceipt(order, "6"), w.draftReceipt(order, "6"))
		require.Equal(t, "over_receipt", withStatus(receipts, 422)[0].code())

		invoices := twice(w.authorizeInvoice, w.matched(order, "4"), w.matched(order, "4"))
		require.Equal(t, "match_failed", withStatus(invoices, 422)[0].code())
		id := withStatus(invoices, 200)[0].id()

		h.redis.FlushAll()
		payments := together(
			func() response { return w.pay(id, 300, "TR-1") }, func() response { return w.pay(id, 300, "TR-2") },
			func() response { return w.reverseInvoice(id) },
		)
		require.Empty(t, withStatus(payments, 500))
		require.Len(t, append(withStatus(payments, 200), withStatus(payments, 201)...), 1)

		// Authorizing races with taking the goods back: one of the two must fail.
		h.redis.FlushAll()
		contested := w.issued(item{"10", 100, 0})
		receipt := w.receive(contested, "10")
		bill := w.matched(contested, "10")
		race := together(
			func() response { return w.authorizeInvoice(bill) }, func() response { return w.reverseReceipt(receipt) },
			func() response { return w.shortClose(contested) },
		)
		require.Empty(t, withStatus(race, 500))
		require.Len(t, withStatus(race[:2], 200), 1)
	}
	h.requireLedgerMatches(t)
}

// A cancelled order must not have an open invoice, even if both happen at the same moment.
func TestSimultaneousCancelAndInvoice(t *testing.T) {
	h := newHarness(t)
	w := h.works(100_000_000)
	for range 12 {
		h.redis.FlushAll() // the rate limit is not under test
		order := w.issued(item{"10", 100, 0})
		body := w.billBody(order, "1")
		results := together(
			func() response { return w.cancelOrder(order) }, func() response { return w.enter(body) },
			func() response { return w.cancelOrder(order) },
		)
		require.Empty(t, withStatus(results, 500))
		require.Len(t, append(withStatus(results, 200), withStatus(results, 201)...), 1)
	}
	h.requireLedgerMatches(t)
}

func TestSimultaneousPaymentRepeatsActOnce(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order := w.issued(item{"10", 100, 0})
	w.receive(order, "10")
	id, key := w.authorized(order, "10"), uuid.NewString()
	pay := func() response {
		return h.callWithKey(key, w.Payer.Token, w.ID, "POST", "/invoices/"+id+"/payments",
			object{"amount_minor": 100, "paid_on": today(), "reference": "TR-1"})
	}
	results := together(pay, pay, pay, pay, pay)
	assert.Len(t, withStatus(results, 201), 5)
	assert.EqualValues(t, 100, w.invoice(id)["paid_minor"])
}

// Any mixture of steps keeps every total equal to its history, and every order can be finished.
func TestRandomSettlementCanAlwaysBeFinished(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 1))
	some := func() string { return []string{"0.333", "0.5", "1.007", "1", "0.25", "0.001", "0.75"}[random.IntN(7)] }
	pick := func(table, where string, args ...any) string {
		var id string
		err := h.admin.QueryRow(t.Context(), "SELECT id::text FROM "+table+" WHERE organization_id = $1 AND "+where+
			" ORDER BY md5(id::text || $2) LIMIT 1", append([]any{w.ID, uuid.NewString()}, args...)...).Scan(&id)
		if err != nil {
			return uuid.NewString() // nothing to pick: the request must answer 404
		}
		return id
	}
	orders := make([]string, 6)
	for i := range orders {
		orders[i] = w.issued(item{"3", 333, 500}, item{"2.5", 1_001, 500})
	}
	committed := w.balance().Committed
	allowed := map[int]bool{200: true, 201: true, 404: true, 409: true, 422: true}
	done := map[string]int{}

	for range 260 {
		h.redis.FlushAll() // the rate limit is not under test
		order := orders[random.IntN(len(orders))]
		var name string
		var r response
		switch random.IntN(20) {
		case 0, 1, 2, 3, 4:
			name, r = "receive", w.receiving("POST", "/purchase-orders/"+order+"/receipts", w.receiptBody(order, some(), some()))
			if r.Status == 201 {
				r = w.post(r.id())
			}
		case 5:
			name, r = "return", w.reverseReceipt(pick("goods_receipts", "state = 'POSTED'"))
		case 6, 7, 8, 9:
			lines := w.orderLines(order)
			quantities := []string{w.billable(lines[0]), w.billable(lines[1])}
			if random.IntN(2) == 0 {
				quantities = []string{some(), some()} // often more than was accepted
			}
			if quantities[0]+quantities[1] == "" {
				continue
			}
			name, r = "invoice", w.enter(w.billBody(order, quantities...))
			if r.Status == 201 {
				w.match(r.id())
			}
		case 10, 11, 12, 13:
			name, r = "authorize", w.authorizeInvoice(pick("invoices", "state = 'MATCHED'"))
		case 14, 15:
			name, r = "reverse invoice", w.reverseInvoice(pick("invoices", "state = 'AUTHORIZED'"))
		case 16, 17:
			name, r = "pay", w.pay(pick("invoices", "state IN ('AUTHORIZED', 'PARTIALLY_PAID')"), 1+random.Int64N(900), uuid.NewString())
		case 18:
			name, r = "reverse payment", w.reversePayment(pick("payment_records", "state = 'RECORDED'"))
		case 19:
			name = "short-close"
			if random.IntN(4) == 0 {
				r = w.shortClose(order)
			} else {
				r = w.closeOrder(order)
			}
		}
		require.True(t, allowed[r.Status], "%s: %s", name, r.Raw)
		if r.Status < 300 {
			done[name]++
		}
	}
	t.Log(done)
	h.requireLedgerMatches(t)
	differences, _, _ := h.worker().reconcile(w.ID)
	assert.Empty(t, differences, "the nightly check agrees")
	for _, step := range []string{"receive", "authorize", "reverse invoice", "pay"} {
		assert.Positive(t, done[step], step)
	}

	for _, order := range orders {
		w.finish(order)
	}
	h.requireLedgerMatches(t)
	after := w.balance()
	assert.Zero(t, after.Committed)
	assert.Less(t, after.Spent, committed+100, "only rounding may exceed the orders")
}

// finish settles an order from whatever state it is in.
func (w works) finish(order string) {
	w.h.t.Helper()
	w.h.redis.FlushAll()
	for _, invoice := range w.h.must(200, w.finance("GET", "/invoices?limit=100&purchase_order_id="+order, nil)).list() {
		switch invoice["state"] {
		case "DRAFT", "MATCH_PENDING", "MATCHED", "EXCEPTION":
			w.h.must(200, w.voidInvoice(invoice["id"].(string)))
		}
	}
	switch w.orderData(order)["state"] {
	case "CLOSED":
		return
	case "ISSUED":
		w.h.must(200, w.cancelOrder(order))
		return
	case "PARTIALLY_RECEIVED":
		w.h.must(200, w.shortClose(order))
	}
	var rest []string
	left := false
	for _, line := range w.orderLines(order) {
		quantity := w.billable(line)
		left = left || quantity != ""
		rest = append(rest, quantity)
	}
	if left {
		w.authorized(order, rest...)
	}
	w.h.redis.FlushAll()
	for _, invoice := range w.h.must(200, w.finance("GET", "/invoices?limit=100&purchase_order_id="+order, nil)).list() {
		if owed := int64(invoice["gross_minor"].(float64) - invoice["paid_minor"].(float64)); owed > 0 && invoice["state"] != "VOIDED" && invoice["state"] != "REVERSED" {
			w.h.must(201, w.pay(invoice["id"].(string), owed, uuid.NewString()))
		}
	}
	require.Equal(w.h.t, "CLOSED", w.h.must(200, w.closeOrder(order)).data()["state"])
}
