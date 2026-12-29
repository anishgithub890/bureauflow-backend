package api_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// FR07
func TestApprovingAndRejecting(t *testing.T) {
	h := newHarness(t)
	o := h.office(10_000)
	first, approveTask := o.submitted(4_000)
	second, rejectTask := o.submitted(5_000)
	inbox := h.must(200, o.call(o.Manager.person, "GET", "/approval-tasks?state=PENDING", nil)).list()
	require.Len(t, inbox, 2)
	assert.Equal(t, second, inbox[0]["subject_id"])
	assert.EqualValues(t, 5_000, inbox[0]["gross_minor"])

	approved := h.must(200, o.call(o.Manager.person, "POST", "/approval-tasks/"+approveTask+"/approve", nil))
	noReason := o.call(o.Manager.person, "POST", "/approval-tasks/"+rejectTask+"/reject", object{"reason": " "})
	rejected := h.must(200, o.decide(o.Manager.person, rejectTask, "reject"))

	assert.Equal(t, "APPROVED", approved.data()["state"])
	assert.Equal(t, 422, noReason.Status)
	assert.Equal(t, "because", rejected.data()["reason"])
	assert.Equal(t, "APPROVED", o.requisition(first)["state"])
	assert.Equal(t, "REJECTED", o.requisition(second)["state"])
	assert.Equal(t, balance{Allocated: 10_000, Reserved: 4_000, Available: 6_000}, o.balance(), "rejection restores the money")
	assert.Equal(t, "task_already_decided", o.decide(o.Manager.person, approveTask, "reject").code())
	assert.Empty(t, h.must(200, o.call(o.Manager.person, "GET", "/approval-tasks?state=PENDING", nil)).list())
	h.requireLedgerMatches(t)
}

// SOD1, N04: roles never let anyone approve their own request.
func TestRequesterCannotApprove(t *testing.T) {
	h := newHarness(t)
	o := h.office(10_000)
	everything := o.join(h.person("boss"), "requester", "project_manager", "finance_approver")
	o.assign(o.Engineer, o.Manager, everything)
	id := o.draft(everything.person, 100)
	r := h.must(200, o.submit(everything.person, id))

	own := o.decide(everything.person, lastTask(r), "approve")

	assert.Equal(t, 403, own.Status)
	assert.Equal(t, "self_approval_forbidden", own.code())
	candidates := r.data()["approvals"].([]any)[0].(object)["candidates"].([]any)
	assert.Len(t, candidates, 1, "the requester is not even a candidate")
}

func TestOnlyCurrentApproversDecide(t *testing.T) {
	h := newHarness(t)
	o := h.office(10_000)
	second := o.join(h.person("second"), "project_manager")
	outside := o.join(h.person("outside"), "project_manager")
	o.assign(o.Engineer, o.Manager, second)
	id, task := o.submitted(100)
	late := o.join(h.person("late"), "project_manager")
	o.assign(o.Engineer, o.Manager, second, late)
	setRoles := func(m member, roles ...string) {
		h.must(200, o.call(o.Admin, "PUT", "/members/"+m.ID+"/roles", object{"roles": roles}))
	}

	assert.Equal(t, 403, o.decide(o.Engineer.person, task, "approve").Status)
	assert.Equal(t, 403, o.decide(o.Finance.person, task, "approve").Status, "wrong role for the step")
	assert.Equal(t, 404, o.decide(outside.person, task, "approve").Status, "cannot see the project")
	assert.Equal(t, 403, o.decide(late.person, task, "approve").Status, "joined after submission")
	setRoles(second, "finance_approver")
	assert.Equal(t, 403, o.decide(second.person, task, "approve").Status, "no longer holds the role")
	o.assign(o.Engineer, late)
	assert.Equal(t, 404, o.decide(o.Manager.person, task, "approve").Status, "no longer on the project")
	assert.Empty(t, h.must(200, o.call(o.Manager.person, "GET", "/approval-tasks", nil)).list())

	assert.Equal(t, 403, o.call(late.person, "POST", "/approval-tasks/"+task+"/refresh-candidates", nil).Status)
	refreshed := h.must(200, o.call(o.Admin, "POST", "/approval-tasks/"+task+"/refresh-candidates", nil))
	assert.Len(t, refreshed.data()["candidates"], 1)
	assert.NotContains(t, refreshed.data(), "gross_minor", "admins do not see amounts")
	h.must(200, o.decide(late.person, task, "approve"))
	assert.Equal(t, "APPROVED", o.requisition(id)["state"])
	assert.Equal(t, 409, o.call(o.Admin, "POST", "/approval-tasks/"+task+"/refresh-candidates", nil).Status)
}

func TestTwoStepPolicy(t *testing.T) {
	h := newHarness(t)
	o := h.office(10_000)
	running, runningTask := o.submitted(100)
	policies := h.must(200, o.call(o.Admin, "GET", "/workflows", nil)).list()
	require.Len(t, policies, 2)
	require.Equal(t, "REQUISITION", policies[1]["subject_type"])
	path := "/workflows/" + policies[1]["id"].(string) + "/versions"
	steps := []object{{"name": "Project", "role": "project_manager"}, {"name": "Finance", "role": "finance_approver"}}

	published := h.must(201, o.call(o.Admin, "POST", path, object{"steps": steps}))
	assert.EqualValues(t, 2, published.data()["version"])
	id, task := o.submitted(200)
	h.must(200, o.decide(o.Manager.person, task, "approve"))
	waiting := o.requisition(id)
	assert.Equal(t, "IN_REVIEW", waiting["state"], "one step is left")
	approvals := waiting["approvals"].([]any)
	require.Len(t, approvals, 2)
	assert.Equal(t, "Finance", approvals[1].(object)["step_name"])
	h.must(200, o.decide(o.Finance.person, approvals[1].(object)["id"].(string), "approve"))
	assert.Equal(t, "APPROVED", o.requisition(id)["state"])

	h.must(200, o.decide(o.Manager.person, runningTask, "approve"))
	assert.Equal(t, "APPROVED", o.requisition(running)["state"], "running approvals keep their old policy")

	for _, m := range []member{o.Finance, o.Finance2} {
		h.must(200, o.call(o.Admin, "POST", "/members/"+m.ID+"/revoke", nil))
	}
	assert.Equal(t, "no_eligible_approver", o.submit(o.Engineer.person, o.draft(o.Engineer.person, 1)).code(), "every step is checked")

	cannot := o.call(o.Admin, "POST", path, object{"steps": []object{{"name": "X", "role": "requester"}}})
	assert.Equal(t, 422, cannot.Status)
	assert.Equal(t, 422, o.call(o.Admin, "POST", path, object{"steps": []object{}}).Status)
	assert.Equal(t, 403, o.call(o.Manager.person, "POST", path, object{"steps": steps}).Status)
}

// Staff changes between two steps must not leave a request stuck without an approver.
func TestMissingNextApproverKeepsTheTaskOpen(t *testing.T) {
	h := newHarness(t)
	o := h.office(10_000)
	policies := h.must(200, o.call(o.Admin, "GET", "/workflows", nil)).list()
	h.must(201, o.call(o.Admin, "POST", "/workflows/"+policies[1]["id"].(string)+"/versions", object{"steps": []object{
		{"name": "Project", "role": "project_manager"}, {"name": "Finance", "role": "finance_approver"},
	}}))
	_, task := o.submitted(100)
	for _, m := range []member{o.Finance, o.Finance2} {
		h.must(200, o.call(o.Admin, "PUT", "/members/"+m.ID+"/roles", object{"roles": []string{"receiver"}}))
	}

	stuck := o.decide(o.Manager.person, task, "approve")
	assert.Equal(t, "no_eligible_approver", stuck.code())
	h.must(200, o.call(o.Admin, "PUT", "/members/"+o.Finance.ID+"/roles", object{"roles": []string{"finance_approver"}}))
	h.must(200, o.decide(o.Manager.person, task, "approve"))
}

func TestForeignApprovalsLookMissing(t *testing.T) {
	h := newHarness(t)
	o, rival := h.office(10_000), h.office(10_000)
	requisition, task := rival.submitted(100)
	policy := h.must(200, rival.call(rival.Admin, "GET", "/workflows", nil)).list()[0]["id"].(string)

	for name, r := range map[string]response{
		"get":     o.call(o.Finance.person, "GET", "/requisitions/"+requisition, nil),
		"submit":  o.submit(o.Engineer.person, requisition),
		"cancel":  o.call(o.Engineer.person, "POST", "/requisitions/"+requisition+"/cancel", object{"reason": "x"}),
		"patch":   o.call(o.Engineer.person, "PATCH", "/requisitions/"+requisition, object{"version": 1}),
		"approve": o.decide(o.Manager.person, task, "approve"),
		"reject":  o.decide(o.Finance.person, task, "reject"),
		"refresh": o.call(o.Admin, "POST", "/approval-tasks/"+task+"/refresh-candidates", nil),
		"policy": o.call(o.Admin, "POST", "/workflows/"+policy+"/versions",
			object{"steps": []object{{"name": "X", "role": "project_manager"}}}),
	} {
		assert.Equal(t, 404, r.Status, name)
	}
}
