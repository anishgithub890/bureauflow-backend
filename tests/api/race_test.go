package api_test

import (
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// together runs all calls at the same moment.
func together(calls ...func() response) []response {
	results := make([]response, len(calls))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, call := range calls {
		wg.Go(func() {
			<-start
			results[i] = call()
		})
	}
	close(start)
	wg.Wait()
	return results
}

func withStatus(results []response, status int) (matching []response) {
	for _, r := range results {
		if r.Status == status {
			matching = append(matching, r)
		}
	}
	return matching
}

// FR06: two requests for AED 8,000 against AED 10,000. Exactly one may succeed, every time.
func TestSimultaneousRequestsNeverOverspend(t *testing.T) {
	h := newHarness(t)
	o := h.office(1_000_000)
	second := o.join(h.person("second"), "project_manager") // so the manager's request has an approver
	o.assign(o.Engineer, o.Manager, second)
	for range 100 {
		a, b := o.draft(o.Engineer.person, 800_000), o.draft(o.Manager.person, 800_000)

		results := together(
			func() response { return o.submit(o.Engineer.person, a) },
			func() response { return o.submit(o.Manager.person, b) },
		)

		won, lost := withStatus(results, 200), withStatus(results, 422)
		require.Len(t, won, 1)
		require.Len(t, lost, 1)
		require.Equal(t, "budget_exceeded", lost[0].code())
		require.Equal(t, int64(800_000), o.balance().Reserved)
		winner := o.Engineer.person
		if won[0].id() == b {
			winner = o.Manager.person
		}
		h.must(200, o.call(winner, "POST", "/requisitions/"+won[0].id()+"/cancel", object{"reason": "next round"}))
		h.redis.FlushAll() // the rate limit is not under test
	}
	h.requireLedgerMatches(t)
}

// FR05: the same request sent five times at once acts once and answers five times.
func TestSimultaneousRepeatsActOnce(t *testing.T) {
	h := newHarness(t)
	o := h.office(1_000_000)
	for range 20 {
		id, key := o.draft(o.Engineer.person, 100), uuid.NewString()
		submit := func() response {
			return h.callWithKey(key, o.Engineer.Token, o.ID, "POST", "/requisitions/"+id+"/submit", object{"version": 1})
		}

		results := together(submit, submit, submit, submit, submit)

		require.Len(t, withStatus(results, 200), 5)
		for _, r := range results {
			require.JSONEq(t, results[0].Raw, r.Raw)
		}
		require.Equal(t, 1, h.count("budget_movements", "requisition_id = $1", id))
		require.Equal(t, 1, h.count("outbox_events", "aggregate_id = $1", id))
		h.redis.FlushAll()
	}
}

// FR07: of several simultaneous decisions, or a decision and a cancellation, one wins.
func TestSimultaneousDecisionsHaveOneWinner(t *testing.T) {
	h := newHarness(t)
	o := h.office(1_000_000)
	second := o.join(h.person("second"), "project_manager")
	o.assign(o.Engineer, o.Manager, second)
	for range 30 {
		id, task := o.submitted(100)

		results := together(
			func() response { return o.decide(o.Manager.person, task, "approve") },
			func() response { return o.decide(second.person, task, "reject") },
		)

		require.Len(t, withStatus(results, 200), 1)
		lost := withStatus(results, 409)
		require.Len(t, lost, 1)
		assert.Equal(t, "task_already_decided", lost[0].code())
		expected := map[bool]string{true: "APPROVED", false: "REJECTED"}[results[0].Status == 200]
		assert.Equal(t, expected, o.requisition(id)["state"])

		id, task = o.submitted(100)
		results = together(
			func() response { return o.decide(o.Manager.person, task, "reject") },
			func() response {
				return o.call(o.Engineer.person, "POST", "/requisitions/"+id+"/cancel", object{"reason": "x"})
			},
		)
		require.Len(t, withStatus(results, 200), 1)
		require.Len(t, withStatus(results, 409), 1)
		h.redis.FlushAll()
	}
	h.requireLedgerMatches(t)
}

// Different budgets, numbers and tenants must not disturb each other.
func TestSimultaneousSubmissionsGetDistinctNumbers(t *testing.T) {
	h := newHarness(t)
	o := h.office(1_000_000)
	const count = 12
	calls := make([]func() response, count)
	for i := range calls {
		id := o.draft(o.Engineer.person, 100)
		calls[i] = func() response { return o.submit(o.Engineer.person, id) }
	}

	results := together(calls...)

	numbers := map[any]bool{}
	for _, r := range results {
		require.Equal(t, 200, r.Status, r.Raw)
		numbers[r.data()["number"]] = true
	}
	assert.Len(t, numbers, count)
	assert.Equal(t, int64(count*100), o.balance().Reserved)
	h.requireLedgerMatches(t)
}
