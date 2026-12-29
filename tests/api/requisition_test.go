package api_test

import (
	"context"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// FR04: the server calculates; whatever totals a client sends are ignored.
func TestServerCalculatesTotals(t *testing.T) {
	h := newHarness(t)
	o := h.office(0)
	body := requisitionBody(o.Project, o.Category, 1)
	body["gross_minor"] = 1
	body["lines"] = []object{
		{"description": "Cable", "unit": "m", "quantity": "100.000", "unit_price_minor": 5000, "tax_rate_bps": 500, "gross_minor": 1},
		{"description": "Tape", "unit": "roll", "quantity": "2.5", "unit_price_minor": 333, "tax_rate_bps": 500}, // 832.5 -> 833, 41.65 -> 42
	}

	r := h.must(201, o.call(o.Engineer.person, "POST", "/requisitions", body)).data()

	assert.EqualValues(t, 500_833, r["net_minor"])
	assert.EqualValues(t, 25_042, r["tax_minor"])
	assert.EqualValues(t, 525_875, r["gross_minor"])
	assert.Equal(t, "2.500", r["lines"].([]any)[1].(object)["quantity"])
	assert.Equal(t, "DRAFT", r["state"])
	assert.NotContains(t, r, "number")
}

func TestDraftRefusals(t *testing.T) {
	h := newHarness(t)
	o, rival := h.office(0), h.office(0)
	otherProject := o.project("P2")
	site := h.must(201, o.call(o.Admin, "POST", "/sites", object{"project_id": otherProject, "name": "Elsewhere"})).id()
	post := func(p person, key string, value any) response {
		body := requisitionBody(o.Project, o.Category, 100)
		body[key] = value
		return o.call(p, "POST", "/requisitions", body)
	}
	line := func(quantity string, price int64) []object {
		return []object{{"description": "x", "unit": "x", "quantity": quantity, "unit_price_minor": price, "tax_rate_bps": 500}}
	}

	assert.Equal(t, 404, post(o.Engineer.person, "project_id", otherProject).Status, "not assigned")
	assert.Equal(t, 404, post(o.Engineer.person, "project_id", rival.Project).Status)
	assert.Equal(t, 422, post(o.Engineer.person, "cost_category_id", rival.Category).Status)
	assert.Equal(t, 422, post(o.Engineer.person, "site_id", site).Status, "a site of another project")
	assert.Equal(t, 403, post(o.Finance.person, "justification", "x").Status)
	for name, value := range map[string]any{
		"zero quantity":       line("0", 100),
		"negative quantity":   line("-1", 100),
		"four decimals":       line("1.0001", 100),
		"exponent":            line("1e3", 100),
		"zero price":          line("1", 0),
		"rounds to nothing":   line("0.001", 1),
		"line too large":      line("99999999999", 9_007_199_254_740_991),
		"document too large":  append(line("1", 6_000_000_000_000_000), line("1", 6_000_000_000_000_000)...),
		"blank description":   []object{{"description": " ", "unit": "x", "quantity": "1", "unit_price_minor": 1, "tax_rate_bps": 0}},
		"tax above 100%":      []object{{"description": "x", "unit": "x", "quantity": "1", "unit_price_minor": 1, "tax_rate_bps": 10_001}},
		"more than 200 lines": make([]object, 201),
	} {
		r := post(o.Engineer.person, "lines", value)
		assert.Equal(t, 422, r.Status, name)
		assert.Contains(t, r.Raw, `"field":"lines`, name)
	}
}

// FR04: only the owner edits, only the current version, only a draft.
func TestEditingADraft(t *testing.T) {
	h := newHarness(t)
	o := h.office(10_000)
	site := h.must(201, o.call(o.Admin, "POST", "/sites", object{"project_id": o.Project, "name": "Gate"})).id()
	id := o.draft(o.Engineer.person, 100)
	patch := func(p person, body object) response { return o.call(p, "PATCH", "/requisitions/"+id, body) }

	withSite := h.must(200, patch(o.Engineer.person, object{"version": 1, "site_id": site})).data()
	kept := h.must(200, patch(o.Engineer.person, object{"version": 2, "justification": "Changed"})).data()
	cleared := h.must(200, patch(o.Engineer.person, object{"version": 3, "site_id": nil,
		"lines": []object{{"description": "New", "unit": "m", "quantity": "3", "unit_price_minor": 100, "tax_rate_bps": 0}}})).data()

	assert.Equal(t, site, withSite["site_id"])
	assert.EqualValues(t, 100, withSite["gross_minor"], "lines that were not sent are kept")
	assert.Equal(t, site, kept["site_id"], "a field that was not sent is kept")
	assert.Equal(t, "Changed", kept["justification"])
	assert.NotContains(t, cleared, "site_id", "null removes the site")
	assert.EqualValues(t, 300, cleared["gross_minor"])
	assert.Len(t, cleared["lines"], 1)
	assert.EqualValues(t, 4, cleared["version"])

	assert.Equal(t, "stale_version", patch(o.Engineer.person, object{"version": 1}).code())
	assert.Equal(t, 403, patch(o.Manager.person, object{"version": 4}).Status, "can see it, does not own it")
	h.must(200, o.call(o.Engineer.person, "POST", "/requisitions/"+id+"/submit", object{"version": 4}))
	assert.Equal(t, "invalid_state", patch(o.Engineer.person, object{"version": 5}).code())
}

func TestWhoSeesARequisition(t *testing.T) {
	h := newHarness(t)
	o := h.office(0)
	id := o.draft(o.Engineer.person, 100)
	colleague := o.join(h.person("colleague"), "requester")
	outside := o.join(h.person("outside"), "project_manager")
	buyer := o.join(h.person("buyer"), "procurement_officer")
	o.assign(o.Engineer, o.Manager, colleague)

	for name, c := range map[string]struct {
		who    member
		status int
	}{
		"owner":                      {o.Engineer, 200},
		"manager of the project":     {o.Manager, 200},
		"procurement":                {buyer, 200},
		"finance":                    {o.Finance, 200},
		"colleague on the project":   {colleague, 404},
		"manager of another project": {outside, 404},
	} {
		assert.Equal(t, c.status, o.call(c.who.person, "GET", "/requisitions/"+id, nil).Status, name)
		list := h.must(200, o.call(c.who.person, "GET", "/requisitions?state=DRAFT&project_id="+o.Project, nil)).list()
		assert.Len(t, list, map[int]int{200: 1, 404: 0}[c.status], name)
	}
	assert.Equal(t, 403, o.call(o.Admin, "GET", "/requisitions", nil).Status)
	assert.Equal(t, 404, o.call(colleague.person, "POST", "/requisitions/"+id+"/cancel", object{"reason": "x"}).Status)
	assert.Empty(t, h.must(200, o.call(o.Engineer.person, "GET", "/requisitions?state=APPROVED", nil)).list())
}

// FR05
func TestSubmittingReservesBudgetAndAsksForApproval(t *testing.T) {
	h := newHarness(t)
	o := h.office(10_000)

	id, _ := o.submitted(4_000)

	r := o.requisition(id)
	assert.Equal(t, "IN_REVIEW", r["state"])
	assert.Regexp(t, `^PR-\d{4}-000001$`, r["number"])
	approvals := r["approvals"].([]any)
	require.Len(t, approvals, 1)
	assert.Equal(t, "PENDING", approvals[0].(object)["state"])
	assert.Len(t, approvals[0].(object)["candidates"], 1)
	assert.Equal(t, balance{Allocated: 10_000, Reserved: 4_000, Available: 6_000}, o.balance())
	assert.Equal(t, 1, h.count("outbox_events", "aggregate_id = $1 AND event_type = 'requisition.submitted'", id))
	h.requireLedgerMatches(t)
}

func TestSubmitRefusals(t *testing.T) {
	h := newHarness(t)
	o := h.office(1_500_000)
	code := func(r response) string { return r.code() }

	tooExpensive := o.draft(o.Engineer.person, 1_800_000)
	r := o.submit(o.Engineer.person, tooExpensive)
	assert.Equal(t, "budget_exceeded", code(r))
	assert.EqualValues(t, 300_000, r.Body["shortfall_minor"])
	assert.Contains(t, r.Body["detail"], "AED 3,000.00")
	assert.NotContains(t, r.Body, "available_minor", "N11: a requester may not learn the balance")
	managers := o.draft(o.Manager.person, 1_800_000)
	second := o.join(h.person("second"), "project_manager")
	o.assign(o.Engineer, o.Manager, second)
	assert.EqualValues(t, 1_500_000, o.submit(o.Manager.person, managers).Body["available_minor"], "a budget reader may")

	empty := requisitionBody(o.Project, o.Category, 1)
	empty["lines"] = []object{}
	noLines := h.must(201, o.call(o.Engineer.person, "POST", "/requisitions", empty)).id()
	assert.Equal(t, "validation_failed", code(o.submit(o.Engineer.person, noLines)))

	unbudgeted := h.must(201, o.call(o.Admin, "POST", "/cost-categories", object{"name": "Paint"})).id()
	noBudget := h.must(201, o.call(o.Engineer.person, "POST", "/requisitions", requisitionBody(o.Project, unbudgeted, 1))).id()
	assert.Equal(t, "budget_not_found", code(o.submit(o.Engineer.person, noBudget)))

	valid := o.draft(o.Engineer.person, 100)
	stale := o.call(o.Engineer.person, "POST", "/requisitions/"+valid+"/submit", object{"version": 9})
	assert.Equal(t, "stale_version", code(stale))
	assert.Equal(t, 403, o.submit(o.Manager.person, valid).Status)
	missing := h.callWithKey("", o.Engineer.Token, o.ID, "POST", "/requisitions/"+valid+"/submit", object{"version": 1})
	assert.Equal(t, 400, missing.Status, "the idempotency key is required")

	o.assign(o.Manager)
	assert.Equal(t, 404, o.submit(o.Engineer.person, valid).Status, "no longer assigned to the project")
	o.assign(o.Engineer)
	noApprover := o.submit(o.Engineer.person, valid)
	assert.Equal(t, "no_eligible_approver", code(noApprover))
	assert.Contains(t, noApprover.Body["detail"], "Project approval")
	assert.Equal(t, balance{Allocated: 1_500_000, Available: 1_500_000}, o.balance())
}

// FR05: a failure after any step leaves nothing behind, and the same key then works.
func TestSubmitIsAllOrNothing(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	o := h.office(1_000_000)
	exec := func(sql string) {
		_, err := h.admin.Exec(ctx, sql)
		require.NoError(t, err)
	}
	tables := []string{
		"workflow_instances", "approval_tasks", "approval_task_candidates", "document_counters",
		"budget_movements", "audit_logs", "outbox_events",
	}
	for _, table := range tables {
		t.Run(table, func(t *testing.T) {
			id, key := o.draft(o.Engineer.person, 100), uuid.NewString()
			submit := func() response {
				return h.callWithKey(key, o.Engineer.Token, o.ID, "POST", "/requisitions/"+id+"/submit", object{"version": 1})
			}
			before := o.balance()
			exec("REVOKE INSERT ON " + table + " FROM bf_app")
			t.Cleanup(func() { exec("GRANT INSERT ON " + table + " TO bf_app") })

			failed := submit()

			assert.Equal(t, 500, failed.Status)
			assert.NotContains(t, failed.Raw, table)
			assert.Equal(t, before, o.balance())
			assert.Equal(t, "DRAFT", o.requisition(id)["state"])
			assert.Zero(t, h.count("workflow_instances", "requisition_id = $1", id))
			assert.Zero(t, h.count("idempotency_keys", "key = $1", key))
			exec("GRANT INSERT ON " + table + " TO bf_app")
			h.must(200, submit())
		})
	}
	h.requireLedgerMatches(t)
}

func TestCancelling(t *testing.T) {
	h := newHarness(t)
	o := h.office(10_000)
	cancel := func(p person, id string) response {
		return o.call(p, "POST", "/requisitions/"+id+"/cancel", object{"reason": "changed plans"})
	}
	draft := o.draft(o.Engineer.person, 100)
	inReview, task := o.submitted(1_000)
	approved, approvedTask := o.submitted(2_000)
	h.must(200, o.decide(o.Manager.person, approvedTask, "approve"))
	rejected, rejectedTask := o.submitted(3_000)
	h.must(200, o.decide(o.Manager.person, rejectedTask, "reject"))
	assert.Equal(t, int64(3_000), o.balance().Reserved)

	assert.Equal(t, 403, cancel(o.Manager.person, inReview).Status)
	for _, id := range []string{draft, inReview, approved} {
		assert.Equal(t, "CANCELLED", h.must(200, cancel(o.Engineer.person, id)).data()["state"])
	}

	assert.Equal(t, "invalid_state", cancel(o.Engineer.person, rejected).code())
	assert.Equal(t, "invalid_state", cancel(o.Engineer.person, draft).code())
	assert.Equal(t, "invalid_state", o.decide(o.Manager.person, task, "approve").code(), "its task was cancelled")
	assert.Equal(t, balance{Allocated: 10_000, Available: 10_000}, o.balance())
	h.requireLedgerMatches(t)
}

func TestRepeatedRequestsActOnce(t *testing.T) {
	h := newHarness(t)
	o := h.office(10_000)
	id, key := o.draft(o.Engineer.person, 4_000), uuid.NewString()
	submit := func(p person, id string, version int) response {
		return h.callWithKey(key, p.Token, o.ID, "POST", "/requisitions/"+id+"/submit", object{"version": version})
	}

	first := h.must(200, submit(o.Engineer.person, id, 1))
	h.must(200, o.decide(o.Manager.person, lastTask(first), "approve"))
	repeat := h.must(200, submit(o.Engineer.person, id, 1))

	assert.JSONEq(t, first.Raw, repeat.Raw, "the original response, even though the state has moved on")
	assert.Equal(t, "idempotency_key_reused", submit(o.Engineer.person, id, 2).code())
	other := o.draft(o.Engineer.person, 1)
	assert.Equal(t, "idempotency_key_reused", submit(o.Engineer.person, other, 1).code())
	managers := o.draft(o.Manager.person, 1)
	assert.Equal(t, "no_eligible_approver", submit(o.Manager.person, managers, 1).code(), "keys belong to one user")
	assert.Equal(t, int64(4_000), o.balance().Reserved)
	short := h.callWithKey("short", o.Engineer.Token, o.ID, "POST", "/requisitions/"+other+"/submit", object{"version": 1})
	assert.Equal(t, 400, short.Status)
}

// N07
func TestHostileTextInRequisitions(t *testing.T) {
	h := newHarness(t)
	o := h.office(0)
	text := `'); DROP TABLE requisitions; -- <b>مضخة</b>`
	body := requisitionBody(o.Project, o.Category, 100)
	body["justification"] = text
	body["lines"].([]object)[0]["description"] = text

	r := h.must(201, o.call(o.Engineer.person, "POST", "/requisitions", body)).data()

	assert.Equal(t, text, r["justification"])
	assert.Equal(t, text, r["lines"].([]any)[0].(object)["description"])
	body["justification"] = "a\x00b"
	assert.Equal(t, 422, o.call(o.Engineer.person, "POST", "/requisitions", body).Status)
	assert.Equal(t, 400, o.call(o.Engineer.person, "GET", "/requisitions?state=DRAFT'--", nil).Status)
}

// Any mixture of actions keeps the budget at or above zero and equal to its ledger.
func TestRandomActionsKeepTheBudgetConsistent(t *testing.T) {
	h := newHarness(t)
	o := h.office(20_000)
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 1))
	type open struct{ id, task string }
	var pending []open
	var allowed = map[int]bool{200: true, 409: true, 422: true}

	for range 150 {
		var r response
		switch action := random.IntN(6); {
		case action <= 1 || len(pending) == 0:
			id := o.draft(o.Engineer.person, 1+random.Int64N(8_000))
			if r = o.submit(o.Engineer.person, id); r.Status == 200 {
				pending = append(pending, open{id, lastTask(r)})
			}
		case action == 2:
			r = o.call(o.Finance2.person, "POST", "/budget-adjustments/"+o.propose(random.Int64N(8_000)-4_001)+"/approve", nil)
		default:
			chosen := pending[random.IntN(len(pending))]
			switch action {
			case 3:
				r = o.decide(o.Manager.person, chosen.task, "approve")
			case 4:
				r = o.decide(o.Manager.person, chosen.task, "reject")
			case 5:
				r = o.call(o.Engineer.person, "POST", "/requisitions/"+chosen.id+"/cancel", object{"reason": "x"})
			}
		}
		require.True(t, allowed[r.Status], r.Raw)
		require.GreaterOrEqual(t, o.balance().Available, int64(0))
		h.redis.FlushAll() // the rate limit is not under test
	}
	h.requireLedgerMatches(t)
	assert.False(t, strings.Contains(h.logs.String(), `"status":500`))
}
