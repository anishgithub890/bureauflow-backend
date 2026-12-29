package api_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// FR03, SOD5
func TestBudgetChangesNeedTwoPeople(t *testing.T) {
	h := newHarness(t)
	o := h.office(0)
	assert.Equal(t, balance{}, o.balance(), "a new budget is empty")
	adjustment := o.propose(50_000)
	path := "/budget-adjustments/" + adjustment
	assert.Equal(t, balance{}, o.balance(), "a proposal changes nothing")

	for _, verb := range []string{"approve", "reject"} {
		own := o.call(o.Finance.person, "POST", path+"/"+verb, object{"reason": "mine"})
		assert.Equal(t, 403, own.Status)
		assert.Equal(t, "self_approval_forbidden", own.code())
	}
	assert.Equal(t, 403, o.call(o.Manager.person, "POST", path+"/approve", nil).Status)
	approved := h.must(200, o.call(o.Finance2.person, "POST", path+"/approve", nil))
	again := o.call(o.Finance2.person, "POST", path+"/approve", nil)

	assert.Equal(t, "APPROVED", approved.data()["state"])
	assert.NotNil(t, approved.data()["decided_by"])
	assert.Equal(t, "invalid_state", again.code())
	assert.Equal(t, balance{Allocated: 50_000, Available: 50_000}, o.balance())
	movements := h.must(200, o.call(o.Manager.person, "GET", "/budgets/"+o.Budget+"/movements", nil)).list()
	require.Len(t, movements, 1)
	assert.Equal(t, "ALLOCATE", movements[0]["movement_type"])
	h.requireLedgerMatches(t)
}

func TestRejectedAdjustmentChangesNothing(t *testing.T) {
	h := newHarness(t)
	o := h.office(1_000)
	path := "/budget-adjustments/" + o.propose(9_000) + "/reject"

	assert.Equal(t, 422, o.call(o.Finance2.person, "POST", path, object{"reason": "  "}).Status)
	rejected := h.must(200, o.call(o.Finance2.person, "POST", path, object{"reason": "too much"}))

	assert.Equal(t, "REJECTED", rejected.data()["state"])
	assert.Equal(t, "too much", rejected.data()["decision_reason"])
	assert.Equal(t, int64(1_000), o.balance().Allocated)
	assert.Len(t, h.must(200, o.call(o.Finance.person, "GET", "/budgets/"+o.Budget+"/adjustments", nil)).list(), 2)
}

func TestDecreaseCannotTakeReservedMoney(t *testing.T) {
	h := newHarness(t)
	o := h.office(10_000)
	o.submitted(7_000)

	tooMuch := o.call(o.Finance2.person, "POST", "/budget-adjustments/"+o.propose(-3_001)+"/approve", nil)
	assert.Equal(t, "budget_exceeded", tooMuch.code())
	assert.EqualValues(t, 1, tooMuch.Body["shortfall_minor"])
	o.allocate(-3_000)

	assert.Equal(t, balance{Allocated: 7_000, Reserved: 7_000}, o.balance())
	h.requireLedgerMatches(t)
}

func TestBudgetRefusals(t *testing.T) {
	h := newHarness(t)
	o, rival := h.office(100), h.office(100)
	create := func(project, category string) response {
		return o.call(o.Finance.person, "POST", "/budgets", object{"project_id": project, "cost_category_id": category})
	}
	adjust := func(p person, budget string, amount int64) response {
		return o.call(p, "POST", "/budgets/"+budget+"/adjustments", object{"amount_minor": amount, "reason": "x"})
	}
	outside := o.join(h.person("outside"), "project_manager") // not assigned to the project

	assert.Equal(t, "duplicate", create(o.Project, o.Category).code())
	assert.Equal(t, 404, create(rival.Project, o.Category).Status)
	assert.Equal(t, 422, create(o.Project, rival.Category).Status)
	assert.Equal(t, 422, adjust(o.Finance.person, o.Budget, 0).Status)
	assert.Equal(t, 404, adjust(o.Finance.person, rival.Budget, 5).Status)
	assert.Equal(t, 404, adjust(outside.person, o.Budget, 5).Status)
	assert.Equal(t, 403, adjust(o.Engineer.person, o.Budget, 5).Status)
	assert.Equal(t, 201, adjust(o.Manager.person, o.Budget, 5).Status)
	assert.Empty(t, h.must(200, o.call(outside.person, "GET", "/budgets", nil)).list())
	assert.Equal(t, 404, o.call(outside.person, "GET", "/budgets/"+o.Budget+"/movements", nil).Status)
	assert.Equal(t, 404, o.call(o.Finance.person, "GET", "/budgets/"+rival.Budget+"/adjustments", nil).Status)
	assert.Equal(t, 403, o.call(o.Engineer.person, "GET", "/budgets", nil).Status)
	assert.Equal(t, 404, o.call(o.Finance2.person, "POST", "/budget-adjustments/"+rival.propose(5)+"/approve", nil).Status)

	const largest = 1<<53 - 1
	overflow := o.call(o.Finance2.person, "POST", "/budget-adjustments/"+o.propose(largest)+"/approve", nil)
	assert.Equal(t, 422, overflow.Status, "the total must stay exact in every client")
}
