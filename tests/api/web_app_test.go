package api_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/authorization"
)

// setMembers replaces a project's members using its current version.
func (c company) setMembers(project string, ids ...string) {
	c.h.t.Helper()
	version := c.h.must(200, c.call(c.Admin, "GET", "/projects/"+project, nil)).data()["version"]
	c.h.must(200, c.call(c.Admin, "PUT", "/projects/"+project+"/members",
		object{"version": version, "member_ids": append([]string{}, ids...)}))
}

func TestMembersSeeTheirOwnPermissions(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	engineer := acme.join(h.person("engineer"), "requester")
	both := acme.join(h.person("both"), "requester", "procurement_officer")
	permissions := func(p person) map[string]string {
		found := map[string]string{}
		for _, entry := range h.must(200, acme.call(p, "GET", "/permissions", nil)).list() {
			found[entry["key"].(string)] = entry["scope"].(string)
		}
		return found
	}

	for role, p := range map[authorization.Role]person{"tenant_admin": acme.Admin, "requester": engineer.person} {
		expected := map[string]string{}
		for permission, reach := range authorization.Catalogue()[role] {
			expected[string(permission)] = string(reach)
		}
		assert.Equal(t, expected, permissions(p), role)
	}
	assert.Equal(t, "ORG", permissions(both.person)["requisition.read"], "the widest scope wins")

	h.must(200, acme.call(acme.Admin, "PUT", "/members/"+engineer.ID+"/roles", object{"roles": []string{"receiver"}}))
	assert.NotContains(t, permissions(engineer.person), "requisition.create", "changes apply at once")
	h.must(200, acme.call(acme.Admin, "POST", "/members/"+engineer.ID+"/revoke", nil))
	assert.Equal(t, 404, acme.call(engineer.person, "GET", "/permissions", nil).Status)
}

func TestProjectDetailShowsMembersOnlyToAdmins(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	engineer := acme.join(h.person("engineer"), "requester")
	outside := acme.join(h.person("outside"), "requester")
	project := acme.project("P1")
	acme.setMembers(project, engineer.ID)
	get := func(p person) response { return acme.call(p, "GET", "/projects/"+project, nil) }

	members := h.must(200, get(acme.Admin)).data()["members"].([]any)
	require.Len(t, members, 1)
	assert.Equal(t, engineer.ID, members[0].(object)["id"])
	assert.NotEmpty(t, members[0].(object)["display_name"])
	assert.NotContains(t, h.must(200, get(engineer.person)).data(), "members")
	assert.Equal(t, 404, get(outside.person).Status)
	empty := h.must(200, acme.call(acme.Admin, "GET", "/projects/"+acme.project("P2"), nil))
	assert.Equal(t, []any{}, empty.data()["members"], "an empty list, not a missing one")
}

// Two admins who loaded the same project must not undo each other's work.
func TestProjectChangesNeedTheCurrentVersion(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	a, b := acme.join(h.person("a"), "requester"), acme.join(h.person("b"), "requester")
	project := acme.project("P1")
	assign := func(version int, ids ...string) response {
		return acme.call(acme.Admin, "PUT", "/projects/"+project+"/members", object{"version": version, "member_ids": ids})
	}

	first := h.must(200, assign(1, a.ID))
	stale := assign(1, b.ID)

	assert.EqualValues(t, 2, first.data()["version"])
	assert.Len(t, first.data()["members"], 1)
	assert.Equal(t, 409, stale.Status)
	assert.Equal(t, "stale_version", stale.code())
	assert.Equal(t, "stale_version", acme.call(acme.Admin, "PATCH", "/projects/"+project, object{"version": 1, "name": "X"}).code())
	assert.Equal(t, 422, acme.call(acme.Admin, "PUT", "/projects/"+project+"/members", object{"member_ids": []string{}}).Status)

	for range 10 {
		version := int(h.must(200, acme.call(acme.Admin, "GET", "/projects/"+project, nil)).data()["version"].(float64))
		results := together(
			func() response { return assign(version, a.ID) },
			func() response { return assign(version, b.ID) },
		)
		require.Len(t, withStatus(results, 200), 1)
		require.Len(t, withStatus(results, 409), 1)
	}
}

func TestEditingAProject(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	project := acme.project("P1")
	patch := func(body object) response { return acme.call(acme.Admin, "PATCH", "/projects/"+project, body) }

	renamed := h.must(200, patch(object{"version": 1, "name": "  Marina Tower "})).data()
	archived := h.must(200, patch(object{"version": 2, "status": "ARCHIVED"})).data()

	assert.Equal(t, "Marina Tower", renamed["name"])
	assert.Equal(t, "ACTIVE", renamed["status"], "a field that was not sent is kept")
	assert.Equal(t, "Marina Tower", archived["name"])
	assert.Equal(t, "ARCHIVED", archived["status"])
	assert.EqualValues(t, 3, archived["version"])
	for _, body := range []object{{"version": 3}, {"version": 3, "name": " "}, {"version": 3, "status": "GONE"}} {
		assert.Equal(t, 422, patch(body).Status, body)
	}
	log := h.must(200, acme.call(acme.Admin, "GET", "/audit-logs?entity_id="+project, nil)).list()
	assert.Equal(t, "project.update", log[0]["action"])
	assert.Equal(t, object{"name": "Marina Tower", "status": "ACTIVE"}, log[0]["before"])
	assert.Equal(t, object{"name": "Marina Tower", "status": "ARCHIVED"}, log[0]["after"])
}

// Switching something off stops new requests but leaves running approvals alone.
func TestSwitchedOffEntriesStopNewRequests(t *testing.T) {
	h := newHarness(t)
	o := h.office(10_000)
	site := h.must(201, o.call(o.Admin, "POST", "/sites", object{"project_id": o.Project, "name": "Gate"})).id()
	_, running := o.submitted(100)
	body := requisitionBody(o.Project, o.Category, 100)
	body["site_id"] = site
	draft := h.must(201, o.call(o.Engineer.person, "POST", "/requisitions", body)).id()
	create := func() response { return o.call(o.Engineer.person, "POST", "/requisitions", body) }
	patch := func(path string, body object) { h.must(200, o.call(o.Admin, "PATCH", path, body)) }

	patch("/sites/"+site, object{"is_active": false})
	assert.Contains(t, create().Raw, `"field":"site_id"`)
	assert.Contains(t, o.submit(o.Engineer.person, draft).Raw, `"field":"site_id"`)
	patch("/sites/"+site, object{"is_active": true})

	patch("/cost-categories/"+o.Category, object{"is_active": false})
	assert.Contains(t, create().Raw, `"field":"cost_category_id"`)
	patch("/cost-categories/"+o.Category, object{"is_active": true})

	version := h.must(200, o.call(o.Admin, "GET", "/projects/"+o.Project, nil)).data()["version"]
	patch("/projects/"+o.Project, object{"version": version, "status": "ARCHIVED"})
	assert.Equal(t, "invalid_state", create().code())
	assert.Equal(t, "invalid_state", o.submit(o.Engineer.person, draft).code())
	h.must(200, o.decide(o.Manager.person, running, "approve"))
	assert.Equal(t, int64(100), o.balance().Reserved)

	patch("/projects/"+o.Project, object{"version": 3, "status": "ACTIVE"})
	h.must(200, o.submit(o.Engineer.person, draft))
}

func TestEditingSitesAndCategories(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	project := acme.project("P1")
	post := func(path string, body object) string {
		return h.must(201, acme.call(acme.Admin, "POST", path, body)).id()
	}
	gate := post("/sites", object{"project_id": project, "name": "Gate", "address": "Dubai"})
	post("/sites", object{"project_id": project, "name": "Tower"})
	cables := post("/cost-categories", object{"name": "Cables"})
	post("/cost-categories", object{"name": "Paint"})
	patch := func(path string, body object) response { return acme.call(acme.Admin, "PATCH", path, body) }

	site := h.must(200, patch("/sites/"+gate, object{"name": "Main gate"})).data()
	category := h.must(200, patch("/cost-categories/"+cables, object{"is_active": false})).data()

	assert.Equal(t, object{"id": gate, "project_id": project, "name": "Main gate", "address": "Dubai", "is_active": true}, site)
	assert.Equal(t, object{"id": cables, "name": "Cables", "is_active": false}, category)
	assert.Empty(t, h.must(200, patch("/sites/"+gate, object{"address": ""})).data()["address"])
	assert.Equal(t, "duplicate", patch("/sites/"+gate, object{"name": "Tower"}).code())
	assert.Equal(t, "duplicate", patch("/cost-categories/"+cables, object{"name": "Paint"}).code())
	h.must(200, patch("/sites/"+gate, object{"name": "Main gate"})) // its own name is not a duplicate
	for _, path := range []string{"/sites/" + gate, "/cost-categories/" + cables} {
		assert.Equal(t, 422, patch(path, object{}).Status, "nothing to change")
		assert.Equal(t, 422, patch(path, object{"name": "\t"}).Status)
		log := h.must(200, acme.call(acme.Admin, "GET", "/audit-logs?entity_id="+path[len(path)-36:], nil)).list()
		assert.Contains(t, log[0]["action"], ".update")
	}
}

func TestOnlyAdminsEdit(t *testing.T) {
	h := newHarness(t)
	o, rival := h.office(0), h.office(0)
	site := func(o office) string {
		return h.must(201, o.call(o.Admin, "POST", "/sites", object{"project_id": o.Project, "name": "Gate"})).id()
	}
	type edit struct {
		path string
		body object
	}
	edits := func(o office) []edit {
		return []edit{
			{"/projects/" + o.Project, object{"version": 2, "name": "X"}},
			{"/sites/" + site(o), object{"name": "X"}},
			{"/cost-categories/" + o.Category, object{"name": "X"}},
		}
	}

	for _, e := range edits(o) {
		assert.Equal(t, 403, o.call(o.Manager.person, "PATCH", e.path, e.body).Status, e.path)
	}
	for _, e := range edits(rival) {
		assert.Equal(t, 404, o.call(o.Admin, "PATCH", e.path, e.body).Status, e.path)
	}
	assert.Equal(t, 404, o.call(o.Admin, "GET", "/projects/"+rival.Project, nil).Status)
}

func TestOpenInvitationsCanBeSeenAndWithdrawn(t *testing.T) {
	h := newHarness(t)
	acme, rival := h.company("acme"), h.company("rival")
	engineer := acme.join(h.person("engineer"), "requester")
	guest := h.person("guest")
	invite := func(p person) string {
		return h.must(201, acme.call(acme.Admin, "POST", "/invitations",
			object{"email": p.Email, "roles": []string{"requester", "receiver"}})).id()
	}
	list := func(query string) response {
		return h.must(200, acme.call(acme.Admin, "GET", "/invitations"+query, nil))
	}
	revoke := func(c company, p person, id string) response {
		return c.call(p, "POST", "/invitations/"+id+"/revoke", nil)
	}
	id := invite(guest)
	token := h.mail.lastToken(t)
	invite(h.person("second"))

	open := list("")
	require.Len(t, open.list(), 2, "accepted invitations are not listed")
	mine := open.list()[1]
	assert.Equal(t, id, mine["id"])
	assert.Equal(t, guest.Email, mine["email"])
	assert.Equal(t, []any{"receiver", "requester"}, mine["roles"])
	assert.NotEmpty(t, mine["invited_by"].(object)["display_name"])
	assert.NotContains(t, open.Raw, "token")
	assert.Len(t, list("?limit=1").list(), 1)

	assert.Equal(t, 403, acme.call(engineer.person, "GET", "/invitations", nil).Status)
	assert.Equal(t, 403, revoke(acme, engineer.person, id).Status)
	assert.Equal(t, 404, revoke(rival, rival.Admin, id).Status)
	assert.Equal(t, 404, revoke(acme, acme.Admin, uuid.NewString()).Status)
	assert.Equal(t, id, h.must(200, revoke(acme, acme.Admin, id)).id())
	assert.Equal(t, "invalid_state", revoke(acme, acme.Admin, id).code())

	assert.Len(t, list("").list(), 1)
	assert.Equal(t, 404, h.call(guest.Token, "", "POST", "/invitations/accept", object{"token": token}).Status)
	log := h.must(200, acme.call(acme.Admin, "GET", "/audit-logs?entity_id="+id, nil)).list()
	assert.Equal(t, "invitation.revoke", log[0]["action"])
}

// Accepting and withdrawing at the same moment must agree on one outcome.
func TestAcceptingWhileWithdrawing(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	for range 8 {
		guest := h.person("guest")
		id := h.must(201, acme.call(acme.Admin, "POST", "/invitations",
			object{"email": guest.Email, "roles": []string{"requester"}})).id()
		token := h.mail.lastToken(t)

		results := together(
			func() response {
				return h.call(guest.Token, "", "POST", "/invitations/accept", object{"token": token})
			},
			func() response { return acme.call(acme.Admin, "POST", "/invitations/"+id+"/revoke", nil) },
		)

		require.Len(t, withStatus(results, 200), 1)
		joined := acme.call(guest, "GET", "/permissions", nil).Status == 200
		assert.Equal(t, results[0].Status == 200, joined)
	}
}
