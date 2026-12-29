package api_test

import (
	"math/rand/v2"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// FR09: from the selected offer to an issued order, with one rejection on the way.
func TestOrderLifecycle(t *testing.T) {
	h := newHarness(t)
	s := h.shop(10_000)
	requisition := s.approved(4_000)
	draft := h.must(201, s.order(s.selected(requisition, 3_000))).data()
	id := draft["id"].(string)
	assert.Equal(t, "2027-04-01", draft["delivery_date"], "taken from the quotation")
	assert.NotContains(t, draft, "number")

	assert.Equal(t, "invalid_state", s.issue(id).code())
	first := h.must(200, s.submitOrder(id))
	inbox := h.must(200, s.call(s.Finance.person, "GET", "/approval-tasks?state=PENDING", nil)).list()
	require.Len(t, inbox, 1)
	assert.Equal(t, "PURCHASE_ORDER", inbox[0]["subject_type"])
	assert.Equal(t, id, inbox[0]["subject_id"])
	assert.EqualValues(t, 3_000, inbox[0]["gross_minor"])
	assert.Equal(t, draft["requisition_number"], inbox[0]["requisition_number"])
	assert.NotContains(t, inbox[0], "subject_number")
	assert.Equal(t, "invalid_state", s.issue(id).code())

	h.must(200, s.decide(s.Finance.person, lastTask(first), "reject"))
	h.must(200, s.buy("PATCH", "/purchase-orders/"+id, object{"version": 3, "delivery_address": "Gate 4", "notes": "Call first"}))
	second := h.must(200, s.submitOrder(id))
	assert.Len(t, second.data()["approvals"], 2, "the rejected attempt stays visible")
	h.must(200, s.decide(s.Finance.person, lastTask(second), "approve"))
	assert.Equal(t, balance{Allocated: 10_000, Reserved: 4_000, Available: 6_000}, s.balance())

	issued := h.must(200, s.issue(id)).data()
	assert.Regexp(t, `^PO-20\d\d-000001$`, issued["number"])
	assert.Equal(t, "Gate 4", issued["delivery_address"])
	assert.Equal(t, balance{Allocated: 10_000, Committed: 3_000, Available: 7_000}, s.balance(), "the saving is free again")
	assert.Equal(t, "ORDERED", s.requisition(requisition)["state"])
	assert.Equal(t, "invalid_state", s.issue(id).code())
	assert.Equal(t, "invalid_state", s.buy("PATCH", "/purchase-orders/"+id, object{"version": 7, "notes": "x"}).code())
	h.requireLedgerMatches(t)
}

// N12
func TestIssuedOrderKeepsItsPrintedDetails(t *testing.T) {
	h := newHarness(t)
	s := h.shop(10_000)
	h.must(200, s.call(s.Admin, "PATCH", "/organization", object{"version": 1, "legal_name": "Acme LLC"}))
	id, _ := s.orderAt("ISSUED", 1_000, 1_000)
	get := func() object { return h.must(200, s.buy("GET", "/purchase-orders/"+id, nil)).data() }
	before := get()

	h.must(200, s.buy("PATCH", "/suppliers/"+s.Supplier, object{"version": 1, "name": "Renamed", "tax_number": "999", "is_active": false}))
	h.must(200, s.call(s.Admin, "PATCH", "/organization", object{"version": 2, "legal_name": "Other LLC"}))

	printed := before["issued_details"].(object)
	assert.Equal(t, "Acme LLC", printed["buyer"].(object)["name"])
	assert.Equal(t, "Gulf Cables", printed["supplier"].(object)["name"])
	assert.Equal(t, printed, get()["issued_details"])
	assert.Equal(t, before["lines"], get()["lines"])
}

func TestDeliveryDetailsHaveDefaults(t *testing.T) {
	h := newHarness(t)
	s := h.shop(10_000)
	for address, expected := range map[string]string{"Plot 7, Al Quoz": "Plot 7, Al Quoz", "": "Tower without address"} {
		site := h.must(201, s.call(s.Admin, "POST", "/sites",
			object{"project_id": s.Project, "name": "Tower without address" + address, "address": address})).id()
		body := requisitionBody(s.Project, s.Category, 100)
		body["site_id"] = site
		requisition := h.must(201, s.call(s.Engineer.person, "POST", "/requisitions", body)).id()
		task := lastTask(h.must(200, s.submit(s.Engineer.person, requisition)))
		h.must(200, s.decide(s.Manager.person, task, "approve"))
		quotation := s.selected(requisition, 100)

		draft := h.must(201, s.order(quotation))
		assert.Equal(t, expected, draft.data()["delivery_address"])

		h.must(200, s.cancelOrder(draft.id()))
		own := h.must(201, s.buy("POST", "/purchase-orders", object{
			"quotation_id": quotation, "delivery_date": "2027-06-01", "delivery_address": "Warehouse", "notes": "Ring twice",
		})).data()
		assert.Equal(t, []any{"2027-06-01", "Warehouse", "Ring twice"}, []any{own["delivery_date"], own["delivery_address"], own["notes"]})
	}
}

func TestOrderRefusals(t *testing.T) {
	h := newHarness(t)
	s := h.shop(10_000)
	requisition := s.approved(1_000)
	body := s.quoteBody(requisition, 1_000)
	delete(body, "delivery_date")
	undated := h.must(201, s.buy("POST", "/requisitions/"+requisition+"/quotations", body)).id()
	h.must(200, s.buy("POST", "/quotations/"+undated+"/record", object{"version": 1}))
	other := s.quoted(requisition, 900)

	assert.Equal(t, "invalid_state", s.order(undated).code(), "not selected")
	assert.Equal(t, 422, s.order(uuid.NewString()).Status)
	h.must(200, s.choose(undated))
	id := h.must(201, s.order(undated)).id()

	assert.Equal(t, "invalid_state", s.order(undated).code(), "one live order at a time")
	assert.Equal(t, "invalid_state", s.choose(other).code(), "the choice is fixed while an order exists")
	cancelRequisition := func() response {
		return s.call(s.Engineer.person, "POST", "/requisitions/"+requisition+"/cancel", object{"reason": "x"})
	}
	assert.Equal(t, "invalid_state", cancelRequisition().code())
	assert.Contains(t, s.submitOrder(id).Raw, `"field":"delivery_date"`)
	assert.Equal(t, "stale_version", s.buy("PATCH", "/purchase-orders/"+id, object{"version": 9, "notes": "x"}).code())
	h.must(200, s.buy("PATCH", "/purchase-orders/"+id, object{"version": 1, "delivery_date": "2027-05-01"}))
	h.must(200, s.buy("PATCH", "/suppliers/"+s.Supplier, object{"version": 1, "is_active": false}))
	assert.Contains(t, s.submitOrder(id).Raw, `"field":"supplier_id"`)
	h.must(200, s.buy("PATCH", "/suppliers/"+s.Supplier, object{"version": 2, "is_active": true}))
	h.must(200, s.submitOrder(id))

	h.must(200, s.cancelOrder(id))
	h.must(200, s.choose(other))
	h.must(201, s.order(other))
}

// SOD1 and SOD2: nobody who requested, chose or created may approve, whatever roles they hold.
func TestPeopleBehindAnOrderCannotApproveIt(t *testing.T) {
	h := newHarness(t)
	s := h.shop(10_000)
	all := []string{"requester", "procurement_officer", "finance_approver"}
	chooser, creator := s.join(h.person("chooser"), all...), s.join(h.person("creator"), all...)
	h.must(200, s.call(s.Admin, "PUT", "/members/"+s.Engineer.ID+"/roles", object{"roles": all}))
	quotation := s.quoted(s.approved(1_000), 1_000)
	h.must(200, s.call(chooser.person, "POST", "/quotations/"+quotation+"/select", object{"reason": "x"}))
	id := h.must(201, s.call(creator.person, "POST", "/purchase-orders", object{"quotation_id": quotation})).id()
	submitted := h.must(200, s.submitOrder(id))

	candidates := submitted.data()["approvals"].([]any)[0].(object)["candidates"].([]any)
	assert.Len(t, candidates, 2, "only the two finance people who took no part")
	for _, p := range []member{s.Engineer, chooser, creator} {
		r := s.decide(p.person, lastTask(submitted), "approve")
		assert.Equal(t, "self_approval_forbidden", r.code())
	}
	h.must(200, s.decide(s.Finance.person, lastTask(submitted), "approve"))
}

func TestOrderNeedsAnApprover(t *testing.T) {
	h := newHarness(t)
	s := h.shop(10_000)
	id, _ := s.orderAt("DRAFT", 1_000, 1_000)
	for _, p := range []member{s.Finance, s.Finance2} {
		h.must(200, s.call(s.Admin, "POST", "/members/"+p.ID+"/revoke", nil))
	}

	assert.Equal(t, "no_eligible_approver", s.submitOrder(id).code())
	assert.Equal(t, "DRAFT", h.must(200, s.buy("GET", "/purchase-orders/"+id, nil)).data()["state"])
}

// FR14: what happens to the budget depends on how far the order had come.
func TestCancellingAnOrder(t *testing.T) {
	h := newHarness(t)
	s := h.shop(10_000)
	for _, state := range []string{"DRAFT", "PENDING_APPROVAL", "APPROVED"} {
		id, requisition := s.orderAt(state, 2_000, 1_500)
		assert.Equal(t, "CANCELLED", h.must(200, s.cancelOrder(id)).data()["state"], state)
		assert.Equal(t, "APPROVED", s.requisition(requisition)["state"])
		assert.Equal(t, balance{Allocated: 10_000, Reserved: 2_000, Available: 8_000}, s.balance())
		assert.Equal(t, "invalid_state", s.cancelOrder(id).code())
		h.must(200, s.call(s.Engineer.person, "POST", "/requisitions/"+requisition+"/cancel", object{"reason": "x"}))
	}
	assert.Zero(t, h.count("approval_tasks", "organization_id = $1 AND state = 'PENDING'", s.ID), "no approval is left open")

	id, requisition := s.orderAt("ISSUED", 2_000, 1_500)
	cancelled := h.must(200, s.cancelOrder(id)).data()
	assert.NotEmpty(t, cancelled["number"], "the number stays on record")
	assert.Equal(t, balance{Allocated: 10_000, Available: 10_000}, s.balance())
	assert.Equal(t, "ORDERED", s.requisition(requisition)["state"])
	h.requireLedgerMatches(t)
}

// FR09: a failure after any step of issuing leaves nothing behind, and the same key works later.
func TestIssueIsAllOrNothing(t *testing.T) {
	h := newHarness(t)
	s := h.shop(100_000)
	for _, table := range []string{"budget_movements", "document_counters", "audit_logs", "outbox_events"} {
		t.Run(table, func(t *testing.T) {
			id, requisition := s.orderAt("APPROVED", 1_000, 900)
			key, before := uuid.NewString(), s.balance()
			issue := func() response {
				return h.callWithKey(key, s.Buyer.Token, s.ID, "POST", "/purchase-orders/"+id+"/issue", nil)
			}
			h.exec(t, "REVOKE INSERT ON "+table+" FROM bf_app")
			t.Cleanup(func() { h.exec(t, "GRANT INSERT ON "+table+" TO bf_app") })

			assert.Equal(t, 500, issue().Status)

			assert.Equal(t, before, s.balance())
			assert.Equal(t, "APPROVED", s.requisition(requisition)["state"])
			h.exec(t, "GRANT INSERT ON "+table+" TO bf_app")
			first := h.must(200, issue())
			assert.JSONEq(t, first.Raw, h.must(200, issue()).Raw, "a repeat returns the first answer")
		})
	}
	assert.Equal(t, 4, h.count("purchase_orders", "organization_id = $1 AND number IS NOT NULL", s.ID))
	h.requireLedgerMatches(t)
}

func TestForeignPurchasesLookMissing(t *testing.T) {
	h := newHarness(t)
	s, rival := h.shop(10_000), h.shop(10_000)
	order, requisition := rival.orderAt("DRAFT", 1_000, 1_000)
	quotation := h.must(200, rival.buy("GET", "/purchase-orders/"+order, nil)).data()["quotation_id"].(string)

	for _, path := range []string{
		"/suppliers/" + rival.Supplier, "/requisitions/" + requisition + "/quotations", "/quotations/" + quotation, "/purchase-orders/" + order,
	} {
		assert.Equal(t, 404, s.buy("GET", path, nil).Status, path)
	}
	assert.Equal(t, 404, s.buy("PATCH", "/suppliers/"+rival.Supplier, object{"version": 1, "name": "X"}).Status)
	assert.Equal(t, 404, s.choose(quotation).Status)
	assert.Equal(t, 404, s.issue(order).Status)
	assert.Equal(t, 404, s.cancelOrder(order).Status)
	assert.Equal(t, 422, s.order(quotation).Status)
	body := s.quoteBody(s.approved(100), 100)
	body["supplier_id"] = rival.Supplier
	assert.Equal(t, 422, s.buy("POST", "/requisitions/"+s.approved(100)+"/quotations", body).Status)
	assert.Empty(t, h.must(200, s.buy("GET", "/purchase-orders?supplier_id="+rival.Supplier, nil)).list())
}

// FR09: two people press the button at once. One order, one commitment, one number.
func TestSimultaneousPurchasingHasOneWinner(t *testing.T) {
	h := newHarness(t)
	s := h.shop(1_000_000)
	for range 10 {
		h.redis.FlushAll() // the rate limit is not under test
		requisition := s.approved(1_000)
		quotation, other := s.selected(requisition, 1_000), s.quoted(requisition, 1_200)

		created := together(
			func() response { return s.order(quotation) }, func() response { return s.order(quotation) },
			func() response { return s.choose(other) },
			func() response {
				return s.call(s.Engineer.person, "POST", "/requisitions/"+requisition+"/cancel", object{"reason": "x"})
			},
		)
		require.Empty(t, withStatus(created, 500))
		require.LessOrEqual(t, len(withStatus(created, 201)), 1)
		live := h.count("purchase_orders", "requisition_id = $1 AND state <> 'CANCELLED'", requisition)
		require.Equal(t, len(withStatus(created, 201)), live)
		if created[3].Status == 200 {
			require.Zero(t, live, "a cancelled requisition has no order")
		}

		id, _ := s.orderAt("APPROVED", 1_000, 900)
		issued := together(
			func() response { return s.issue(id) }, func() response { return s.issue(id) },
			func() response { return s.cancelOrder(id) },
		)
		require.Empty(t, withStatus(issued, 500))
		require.LessOrEqual(t, len(withStatus(issued[:2], 200)), 1)
		require.Len(t, withStatus(issued[2:], 200), 1, "an approved or issued order can always be cancelled")
	}
	h.requireLedgerMatches(t)
}

// Any mixture of purchasing steps keeps the budget at or above zero and equal to its ledger.
func TestRandomPurchasingKeepsTheBudgetConsistent(t *testing.T) {
	h := newHarness(t)
	s := h.shop(20_000)
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 1))
	pick := func(table, where string) string {
		var id string
		err := h.admin.QueryRow(t.Context(), "SELECT id::text FROM "+table+" WHERE organization_id = $1 AND "+where+
			" ORDER BY md5(id::text || $2) LIMIT 1", s.ID, uuid.NewString()).Scan(&id)
		if err != nil {
			return uuid.NewString() // nothing to pick: the request must answer 404 or 422
		}
		return id
	}
	allowed := map[int]bool{200: true, 201: true, 404: true, 409: true, 422: true}
	done := map[string]int{}

	for range 250 {
		var name string
		var r response
		switch random.IntN(14) {
		case 0, 1:
			name = "request"
			id := s.draft(s.Engineer.person, 1+random.Int64N(6_000))
			if r = s.submit(s.Engineer.person, id); r.Status == 200 {
				r = s.decide(s.Manager.person, lastTask(r), "approve")
			}
		case 2, 3:
			name = "quote"
			if id := pick("requisitions", "state = 'APPROVED'"); h.count("requisitions", "id = $1", id) == 1 {
				r = s.choose(s.quoted(id, 1+random.Int64N(9_000)))
			} else {
				r.Status = 404
			}
		case 4, 5, 6:
			name, r = "order", s.order(pick("quotations", "state = 'SELECTED'"))
			if r.Status == 201 {
				r = s.submitOrder(r.id())
			}
		case 7, 8:
			name, r = "decide", s.decide(s.Finance.person, pick("approval_tasks", "state = 'PENDING'"), []string{"approve", "approve", "reject"}[random.IntN(3)])
		case 9, 10, 11:
			name, r = "issue", s.issue(pick("purchase_orders", "state = 'APPROVED'"))
		case 12:
			name, r = "cancel order", s.cancelOrder(pick("purchase_orders", "true"))
		case 13:
			name = "cancel requisition"
			r = s.call(s.Engineer.person, "POST", "/requisitions/"+pick("requisitions", "true")+"/cancel", object{"reason": "x"})
		}
		require.True(t, allowed[r.Status], "%s: %s", name, r.Raw)
		if r.Status < 300 {
			done[name]++
		}
		require.GreaterOrEqual(t, s.balance().Available, int64(0))
		h.redis.FlushAll() // the rate limit is not under test
	}
	t.Log(done)
	assert.Positive(t, done["issue"], "the mixture must reach issued orders")
	h.requireLedgerMatches(t)
}
