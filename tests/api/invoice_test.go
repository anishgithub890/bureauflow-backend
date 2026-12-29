package api_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mismatches(invoice object) []object {
	raw := invoice["match"].(object)["mismatches"].([]any)
	list := make([]object, len(raw))
	for i, m := range raw {
		list[i] = m.(object)
	}
	return list
}

// FR11, FR12: the worked example of the specification. 100 ordered at AED 50, 80 accepted, 100 billed.
func TestInvoiceForMoreThanWasAccepted(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order := w.issued(item{"100", 5_000, 500})
	w.receive(order, "80")
	id := h.must(201, w.enter(w.billBody(order, "100"))).id()
	assert.Equal(t, "DRAFT", w.invoice(id)["state"])
	assert.Equal(t, "invalid_state", w.authorizeInvoice(id).code(), "never matched")

	invoice := h.must(200, w.match(id)).data()

	assert.Equal(t, "EXCEPTION", invoice["state"])
	found := mismatches(invoice)
	require.Len(t, found, 1)
	assert.Equal(t, object{
		"code": "quantity_exceeds_receipt", "field": "lines.0.quantity", "purchase_order_line_id": w.orderLines(order)[0]["id"],
		"expected": "80.000", "actual": "100.000", "excess_quantity": "20.000", "excess_net_minor": 100_000.0,
	}, found[0])
	assert.Equal(t, "invalid_state", w.authorizeInvoice(id).code())
	assert.Equal(t, 1, h.count("outbox_events", "aggregate_id = $1 AND event_type = 'invoice.exception'", id))

	w.receive(order, "20")
	assert.Equal(t, "MATCH_PENDING", w.invoice(id)["state"], "a receipt makes the result out of date")
	assert.Equal(t, "AUTHORIZED", h.must(200, w.authorizeInvoice(id)).data()["state"])
	assert.Equal(t, balance{Allocated: 1_000_000, Spent: 525_000, Available: 475_000}, w.balance())
	line := w.invoice(id)["lines"].([]any)[0].(object)
	assert.Equal(t, []any{"100.000", "100.000", "100.000"}, []any{line["ordered_quantity"], line["accepted_quantity"], line["invoiced_quantity"]})
	assert.Equal(t, 2, h.count("invoice_receipt_allocations", "organization_id = $1", w.ID), "taken from both receipts")
	h.requireLedgerMatches(t)
}

// FR11: every difference is found, alone and together. Nothing is tolerated.
func TestEveryMismatchIsReported(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order := w.issued(item{"10", 1_000, 500})
	w.receive(order, "10")
	type change = func(body, line object)
	restate := func(body object, net, tax int) {
		body["stated_net_minor"], body["stated_tax_minor"], body["stated_gross_minor"] = net, tax, net+tax
	}
	cases := map[string]struct {
		change change
		fields []string
	}{
		"quantity_exceeds_receipt": {func(b, l object) { l["quantity"] = "10.001"; restate(b, 10_001, 500) }, []string{"lines.0.quantity"}},
		"unit_mismatch":            {func(_, l object) { l["unit"] = "box" }, []string{"lines.0.unit"}},
		"price_mismatch":           {func(b, l object) { l["unit_price_minor"] = 1_001; restate(b, 10_010, 501) }, []string{"lines.0.unit_price_minor"}},
		"tax_mismatch":             {func(b, l object) { l["tax_rate_bps"] = 0; restate(b, 10_000, 0) }, []string{"lines.0.tax_rate_bps"}},
		"total_mismatch":           {func(b, _ object) { restate(b, 10_000, 501) }, []string{"stated_tax_minor", "stated_gross_minor"}},
	}
	for code, c := range cases {
		body := w.billBody(order, "10")
		c.change(body, body["lines"].([]object)[0])
		invoice := h.must(200, w.match(h.must(201, w.enter(body)).id())).data()
		assert.Equal(t, "EXCEPTION", invoice["state"], code)
		var fields []string
		for _, m := range mismatches(invoice) {
			assert.Equal(t, code, m["code"])
			fields = append(fields, m["field"].(string))
		}
		assert.Equal(t, c.fields, fields)
	}

	all := w.billBody(order, "10")
	line := all["lines"].([]object)[0]
	line["quantity"], line["unit"], line["unit_price_minor"], line["tax_rate_bps"] = "11", "box", 999, 0
	assert.Len(t, mismatches(h.must(200, w.match(h.must(201, w.enter(all)).id())).data()), 7)

	written := w.billBody(order, "10")
	written["lines"].([]object)[0]["unit"] = " M "
	assert.Equal(t, "MATCHED", h.must(200, w.match(h.must(201, w.enter(written)).id())).data()["state"], "case and spaces of a unit do not matter")
}

// Billed for a fils each, a quantity can be so large that its value at the ordered price has no number.
func TestAbsurdQuantityIsStillAMismatch(t *testing.T) {
	h := newHarness(t)
	w := h.works(100_000_000)
	order := w.issued(item{"1", 90_000_000, 0})
	body := w.billBody(order, "1")
	line := body["lines"].([]object)[0]
	line["quantity"], line["unit_price_minor"] = "99999999999.999", 1

	found := mismatches(h.must(200, w.match(h.must(201, w.enter(body)).id())).data())

	assert.Equal(t, "quantity_exceeds_receipt", found[0]["code"])
	assert.NotContains(t, found[0], "excess_net_minor")
}

func TestInvoiceRefusals(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order, other := w.issued(item{"10", 100, 0}), w.issued(item{"10", 100, 0})
	for field, change := range map[string]func(body, line object){
		"purchase_order_id":              func(b, _ object) { b["purchase_order_id"] = uuid.NewString() },
		"supplier_number":                func(b, _ object) { b["supplier_number"] = "  " },
		"due_date":                       func(b, _ object) { b["due_date"] = "2020-01-01" },
		"lines.0.purchase_order_line_id": func(_, l object) { l["purchase_order_line_id"] = w.orderLines(other)[0]["id"] },
		"lines.1.purchase_order_line_id": func(b, l object) { b["lines"] = []object{l, l} },
		"lines.0.unit":                   func(_, l object) { l["unit"] = " " },
		"lines.0.quantity":               func(_, l object) { l["quantity"] = "0" },
		"lines.0":                        func(_, l object) { l["quantity"], l["unit_price_minor"] = "0.001", 1 },
	} {
		body := w.billBody(order, "1")
		change(body, body["lines"].([]object)[0])
		r := w.enter(body)
		assert.Equal(t, 422, r.Status, field+" "+r.Raw)
		assert.Contains(t, r.Raw, `"field":"`+field+`"`)
	}
	approved, _ := w.orderAt("APPROVED", 1_000, 1_000)
	assert.Equal(t, "invalid_state", w.enter(w.billBody(approved, "1")).code())
	assert.Equal(t, 403, w.buy("POST", "/invoices", w.billBody(order, "1")).Status, "buyers do not enter invoices")
}

// FR11: a supplier's number counts once, however it is typed. Close ones only warn.
func TestDuplicateInvoices(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order := w.issued(item{"10", 100, 0}, item{"10", 77, 0})
	numbered := func(number, date string, quantities ...string) object {
		body := w.billBody(order, quantities...)
		body["supplier_number"], body["invoice_date"] = number, date
		return body
	}
	first := h.must(201, w.enter(numbered("INV-007", "2026-01-01", "1"))).data()
	assert.Equal(t, false, first["possible_duplicate"])

	for _, number := range []string{"INV-007", " inv-007 ", "I N V-007"} {
		r := w.enter(numbered(number, "2026-02-02", "2"))
		assert.Equal(t, 409, r.Status)
		assert.Equal(t, "duplicate", r.code())
	}
	// Without the dash it is another number for the rule, but it looks alike.
	alike := h.must(201, w.enter(numbered("INV007", "2026-02-02", "3"))).data()
	assert.Equal(t, true, alike["possible_duplicate"])
	assert.Equal(t, true, w.invoice(first["id"].(string))["possible_duplicate"], "the warning is on both")
	sameTotal := h.must(201, w.enter(numbered("X-1", "2026-02-02", "3"))).data()
	assert.Equal(t, true, sameTotal["possible_duplicate"], "same date and total")
	assert.Equal(t, false, h.must(201, w.enter(numbered("X-2", "2026-02-02", "", "3"))).data()["possible_duplicate"])
	punctuation := h.must(201, w.enter(numbered("--", "2026-03-03", "1"))).data()
	assert.Equal(t, false, punctuation["possible_duplicate"])
	assert.Equal(t, false, h.must(201, w.enter(numbered("//", "2026-03-04", "1"))).data()["possible_duplicate"], "no letters to compare")

	h.must(200, w.voidInvoice(first["id"].(string)))
	h.must(201, w.enter(numbered("INV-007", "2026-05-05", "5")))
	assert.Equal(t, false, w.invoice(first["id"].(string))["possible_duplicate"], "a voided invoice is out of the comparison")

	rename := w.call(w.Payer.person, "PATCH", "/invoices/"+alike["id"].(string), object{"version": 1, "supplier_number": "inv-007"})
	assert.Equal(t, "duplicate", rename.code())
	second := w.supplier("SUP-2", "Other Cables")
	elsewhere := w
	elsewhere.Supplier = second
	h.must(201, w.enter(func() object {
		body := elsewhere.billBody(elsewhere.issued(item{"1", 100, 0}), "1")
		body["supplier_number"] = "INV-007"
		return body
	}()))
}

func TestCorrectingAnInvoice(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order := w.issued(item{"10", 100, 0})
	w.receive(order, "10")
	body := w.billBody(order, "9")
	body["stated_gross_minor"], body["due_date"] = 901, "2099-01-01"
	id := h.must(201, w.enter(body)).id()
	patch := func(p person, change object) response { return w.call(p, "PATCH", "/invoices/"+id, change) }

	assert.Equal(t, "DRAFT", h.must(200, patch(w.Payer.person, object{"version": 1, "due_date": nil})).data()["state"])
	assert.NotContains(t, w.invoice(id), "due_date")
	assert.Equal(t, "EXCEPTION", h.must(200, w.match(id)).data()["state"])
	version := w.invoice(id)["version"]
	assert.Equal(t, 403, patch(w.Finance.person, object{"version": version, "stated_gross_minor": 900}).Status, "only who entered it")
	assert.Equal(t, "stale_version", patch(w.Payer.person, object{"version": 1, "stated_gross_minor": 900}).code())
	assert.Equal(t, 422, patch(w.Payer.person, object{"version": version, "due_date": "2020-01-01"}).Status)
	corrected := h.must(200, patch(w.Payer.person, object{"version": version, "stated_gross_minor": 900})).data()
	assert.Equal(t, "MATCH_PENDING", corrected["state"])
	assert.Equal(t, "MATCHED", h.must(200, w.finance("POST", "/invoices/"+id+"/match", nil)).data()["state"])

	lines := w.billBody(order, "10")
	changed := h.must(200, patch(w.Payer.person, object{
		"version": w.invoice(id)["version"], "lines": lines["lines"], "stated_net_minor": 1_000, "stated_gross_minor": 1_000,
	})).data()
	assert.Equal(t, []any{"MATCH_PENDING", 1_000.0}, []any{changed["state"], changed["gross_minor"]})
	authorized := h.must(200, w.authorizeInvoice(id)).data()
	assert.Equal(t, "invalid_state", patch(w.Payer.person, object{"version": authorized["version"], "supplier_number": "x"}).code())
	assert.Equal(t, "invalid_state", w.voidInvoice(id).code())
	assert.Equal(t, "invalid_state", w.match(id).code())
	assert.Equal(t, 3, h.count("invoice_matches", "invoice_id = $1", id), "every match stays on record")
}

// SOD3: whoever entered an invoice cannot authorize it, whatever roles they hold.
func TestEnteringAndAuthorizingNeedTwoPeople(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order := w.issued(item{"10", 100, 0})
	w.receive(order, "10")
	id := h.must(201, w.finance("POST", "/invoices", w.billBody(order, "10"))).id()
	h.must(200, w.match(id))

	r := w.authorizeInvoice(id)

	assert.Equal(t, 403, r.Status)
	assert.Equal(t, "separation_of_duties", r.code())
	assert.Equal(t, 403, w.call(w.Payer.person, "POST", "/invoices/"+id+"/authorize", nil).Status)
	assert.Equal(t, 403, w.buy("POST", "/invoices/"+id+"/match", nil).Status, "reading is not enough to match")
	authorized := h.must(200, w.call(w.Finance2.person, "POST", "/invoices/"+id+"/authorize", nil)).data()
	assert.NotEqual(t, authorized["entered_by"].(object)["id"], authorized["authorized_by"].(object)["id"])
}

// FR12: what one authorized invoice took is gone for the next one.
func TestAuthorizingUsesUpTheGoods(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order := w.issued(item{"10", 100, 0})
	w.receive(order, "10")
	first, second := w.matched(order, "6"), w.matched(order, "6")
	h.must(200, w.authorizeInvoice(first))
	assert.Equal(t, "MATCH_PENDING", w.invoice(second)["state"])

	key := uuid.NewString()
	authorize := func() response {
		return h.callWithKey(key, w.Finance.Token, w.ID, "POST", "/invoices/"+second+"/authorize", nil)
	}
	r := authorize()

	assert.Equal(t, 422, r.Status)
	assert.Equal(t, "match_failed", r.code())
	invoice := w.invoice(second)
	assert.Equal(t, "EXCEPTION", invoice["state"], "the failure is stored")
	assert.Equal(t, []any{"4.000", "2.000"}, []any{mismatches(invoice)[0]["expected"], mismatches(invoice)[0]["excess_quantity"]})
	assert.Equal(t, "match_failed", authorize().code(), "a repeat gives the same answer")
	assert.Equal(t, 2, h.count("invoice_matches", "invoice_id = $1", second), "and runs nothing again")
	assert.Equal(t, balance{Allocated: 1_000_000, Committed: 400, Spent: 600, Available: 999_000}, w.balance())
	h.requireLedgerMatches(t)
}

// FR13: reversing restores every total exactly, and the goods can be invoiced again.
func TestReversingAnInvoice(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order := w.issued(item{"3", 333, 500}, item{"7.5", 1_001, 500})
	receipt := w.receive(order, "3", "7.5")
	assert.Equal(t, "invalid_state", w.reverseInvoice(w.matched(order, "1")).code())
	w.authorized(order, "1", "2.5")
	before, linesBefore := w.balance(), w.orderLines(order)
	body := w.billBody(order, "2", "5")
	id := h.must(201, w.enter(body)).id()
	h.must(200, w.match(id))
	h.must(200, w.authorizeInvoice(id))
	assert.Equal(t, int64(0), w.balance().Committed)
	assert.Equal(t, "invalid_state", w.reverseReceipt(receipt).code())
	assert.Equal(t, 403, w.call(w.Payer.person, "POST", "/invoices/"+id+"/reverse", object{"reason": "x"}).Status)

	reversed := h.must(200, w.reverseInvoice(id)).data()

	assert.Equal(t, "wrong price", reversed["reversal"].(object)["reason"])
	assert.Equal(t, before, w.balance())
	assert.Equal(t, linesBefore, w.orderLines(order))
	assert.Equal(t, "invalid_state", w.reverseInvoice(id).code())
	again := h.must(201, w.enter(body)).id()
	h.must(200, w.match(again))
	h.must(200, w.authorizeInvoice(again))
	h.requireLedgerMatches(t)
}

// A few fils of rounding above the order must come out of the available budget.
func TestRoundingNeedsAvailableBudget(t *testing.T) {
	h := newHarness(t)
	w := h.works(105)
	order := w.issued(item{"1", 100, 500})
	w.receive(order, "1")
	// 0.5 x 1.00 is 50 fils and 2.5 of tax, which rounds up to 3: twice 53 is one more than 105.
	w.authorized(order, "0.5")
	assert.Equal(t, balance{Allocated: 105, Committed: 52, Spent: 53}, w.balance())
	second := w.matched(order, "0.5")

	r := w.authorizeInvoice(second)

	assert.Equal(t, 422, r.Status)
	assert.Equal(t, "budget_exceeded", r.code())
	assert.EqualValues(t, 1, r.Body["shortfall_minor"])
	w.allocate(1)
	h.must(200, w.authorizeInvoice(second))
	assert.Equal(t, balance{Allocated: 106, Spent: 106}, w.balance())
	h.requireLedgerMatches(t)
}

// N08, FR12: a failure after any step of authorizing leaves nothing behind.
func TestAuthorizingIsAllOrNothing(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order := w.issued(item{"10", 100, 0})
	w.receive(order, "10")
	id := w.matched(order, "10")
	before := w.balance()
	key := uuid.NewString()
	authorize := func() response {
		return h.callWithKey(key, w.Finance.Token, w.ID, "POST", "/invoices/"+id+"/authorize", nil)
	}
	for _, table := range []string{"invoice_matches", "invoice_receipt_allocations", "budget_movements", "audit_logs", "outbox_events"} {
		t.Run(table, func(t *testing.T) {
			columns := ""
			if table == "invoice_receipt_allocations" {
				columns = " (id, organization_id, purchase_order_line_id, invoice_line_id, goods_receipt_line_id, quantity)"
			}
			h.exec(t, "REVOKE INSERT"+columns+" ON "+table+" FROM bf_app")
			t.Cleanup(func() { h.exec(t, "GRANT INSERT"+columns+" ON "+table+" TO bf_app") })

			assert.Equal(t, 500, authorize().Status)

			assert.Equal(t, before, w.balance())
			assert.Equal(t, "MATCHED", w.invoice(id)["state"])
			assert.Equal(t, "0.000", w.orderLines(order)[0]["invoiced_quantity"])
		})
	}
	first := h.must(200, authorize())
	assert.JSONEq(t, first.Raw, h.must(200, authorize()).Raw)
	h.requireLedgerMatches(t)
}

func TestListingInvoices(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order, other := w.issued(item{"10", 100, 0}), w.issued(item{"10", 100, 0})
	w.receive(order, "10")
	authorized := w.authorized(order, "1")
	h.must(201, w.enter(w.billBody(order, "2")))
	h.must(201, w.enter(w.billBody(other, "3")))
	count := func(p person, query string) int {
		return len(h.must(200, w.call(p, "GET", "/invoices?"+query, nil)).list())
	}

	assert.Equal(t, 3, count(w.Finance.person, ""))
	assert.Equal(t, 2, count(w.Finance.person, "purchase_order_id="+order))
	assert.Equal(t, 1, count(w.Finance.person, "state=AUTHORIZED"))
	assert.Equal(t, 3, count(w.Finance.person, "supplier_id="+w.Supplier+"&project_id="+w.Project))
	assert.Equal(t, 0, count(w.Finance.person, "project_id="+uuid.NewString()))
	assert.Equal(t, 1, count(w.Finance.person, "limit=1"))
	assert.Equal(t, 403, w.receiving("GET", "/invoices", nil).Status)
	assert.Equal(t, 403, w.call(w.Manager.person, "GET", "/invoices/"+authorized, nil).Status)
}
