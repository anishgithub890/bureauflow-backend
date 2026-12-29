package api_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/authorization"
)

// FR02
func TestProjectVisibilityFollowsRoleAndAssignment(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	engineer := acme.join(h.person("engineer"), "requester")
	buyer := acme.join(h.person("buyer"), "procurement_officer")
	mine, other := acme.project("MINE"), acme.project("OTHER")
	h.must(200, acme.call(acme.Admin, "PUT", "/projects/"+mine+"/members", object{"member_ids": []string{engineer.ID}}))
	h.must(201, acme.call(acme.Admin, "POST", "/sites", object{"project_id": mine, "name": "Tower A", "address": "Dubai"}))

	seen := h.must(200, acme.call(engineer.person, "GET", "/projects", nil)).list()
	sites := h.must(200, acme.call(engineer.person, "GET", "/sites?project_id="+mine, nil)).list()

	require.Len(t, seen, 1)
	assert.Equal(t, mine, seen[0]["id"])
	require.Len(t, sites, 1)
	assert.Equal(t, "Tower A", sites[0]["name"])
	assert.Equal(t, 404, acme.call(engineer.person, "GET", "/sites?project_id="+other, nil).Status)
	assert.Len(t, h.must(200, acme.call(buyer.person, "GET", "/projects", nil)).list(), 2)
	for _, p := range []person{engineer.person, buyer.person} {
		assert.Equal(t, 403, acme.call(p, "POST", "/projects", object{"code": "NEW", "name": "New"}).Status)
		assert.Equal(t, 403, acme.call(p, "GET", "/audit-logs", nil).Status)
	}
	h.must(200, acme.call(acme.Admin, "PUT", "/projects/"+mine+"/members", object{"member_ids": []string{}}))
	assert.Empty(t, h.must(200, acme.call(engineer.person, "GET", "/projects", nil)).list(), "assignment removed")
}

func TestWidestRoleDecidesWhatIsVisible(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	acme.project("P1")
	both := acme.join(h.person("both"), "requester", "procurement_officer")
	require.Len(t, h.must(200, acme.call(both.person, "GET", "/projects", nil)).list(), 1)

	h.must(200, acme.call(acme.Admin, "PUT", "/members/"+both.ID+"/roles", object{"roles": []string{"requester"}}))

	assert.Empty(t, h.must(200, acme.call(both.person, "GET", "/projects", nil)).list())
}

func TestDuplicateNamesAreRefusedPerTenant(t *testing.T) {
	h := newHarness(t)
	acme, rival := h.company("acme"), h.company("rival")
	project := acme.project("P1")
	site, category := object{"project_id": project, "name": "Gate"}, object{"name": "Electrical"}
	post := func(path string, body object) response { return acme.call(acme.Admin, "POST", path, body) }
	h.must(201, post("/sites", site))
	h.must(201, post("/cost-categories", category))

	assert.Equal(t, "duplicate", post("/projects", object{"code": "P1", "name": "Again"}).code())
	assert.Equal(t, "duplicate", post("/sites", site).code())
	assert.Equal(t, "duplicate", post("/cost-categories", category).code())
	h.must(201, rival.call(rival.Admin, "POST", "/cost-categories", category))
	assert.Len(t, h.must(200, acme.call(acme.Admin, "GET", "/cost-categories", nil)).list(), 1)
}

func TestPagesCoverEveryProjectOnce(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	var created, seen []string
	for i := range 5 {
		created = append(created, acme.project(fmt.Sprintf("P%d", i)))
	}

	path, pages := "/projects?limit=2", 0
	for next := ""; ; pages++ {
		r := h.must(200, acme.call(acme.Admin, "GET", path+next, nil))
		for _, project := range r.list() {
			seen = append(seen, project["id"].(string))
		}
		cursor, more := r.Body["meta"].(object)["next_cursor"].(string)
		if !more {
			break
		}
		next = "&cursor=" + cursor
	}

	slices.Reverse(created)
	assert.Equal(t, created, seen, "newest first, no gaps, no repeats")
	assert.Equal(t, 2, pages)
	assert.Equal(t, 400, acme.call(acme.Admin, "GET", "/projects?cursor=nonsense", nil).Status)
	assert.Equal(t, 400, acme.call(acme.Admin, "GET", "/projects?limit=1000", nil).Status)
}

// N07: hostile text is stored as plain text or refused, never executed.
func TestHostileTextIsHarmless(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	for i, text := range []string{
		"'; DROP TABLE projects; --", `" OR 1=1 --`, "$1", "%s%n", `\'); SELECT 1; --`, "<script>alert(1)</script>", "مشروع برج 🏗",
	} {
		r := h.must(201, acme.call(acme.Admin, "POST", "/projects", object{"code": fmt.Sprintf("H%d", i), "name": text}))
		assert.Equal(t, text, r.data()["name"])
	}

	nul := acme.call(acme.Admin, "POST", "/projects", object{"code": "NUL", "name": "a\x00b"})
	injectedID := acme.call(acme.Admin, "GET", "/sites?project_id=1'%20OR%20'1'='1", nil)
	brokenJSON := acme.call(acme.Admin, "POST", "/projects", `{"code": "A", `)
	huge := acme.call(acme.Admin, "POST", "/projects", object{"code": "BIG", "name": strings.Repeat("x", 2<<20)})

	assert.Equal(t, 422, nul.Status)
	assert.Equal(t, 400, injectedID.Status)
	assert.Equal(t, "malformed_request", brokenJSON.code())
	assert.Equal(t, 413, huge.Status)
	assert.NotContains(t, h.logs.String(), `"status":500`)
}

func TestChangesAreAudited(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	buyer := acme.join(h.person("buyer"), "requester")
	h.must(200, acme.call(acme.Admin, "PUT", "/members/"+buyer.ID+"/roles", object{"roles": []string{"receiver"}}))
	auditor := acme.join(h.person("auditor"), "auditor")

	all := h.must(200, acme.call(auditor.person, "GET", "/audit-logs?limit=100", nil)).list()
	one := h.must(200, acme.call(auditor.person, "GET", "/audit-logs?entity_id="+buyer.ID, nil)).list()

	var actions []string
	for _, entry := range all {
		actions = append(actions, entry["action"].(string))
	}
	slices.Reverse(actions)
	assert.Equal(t, []string{
		"organization.create", "invitation.create", "member.join", "member.set_roles", "invitation.create", "member.join",
	}, actions)
	require.Len(t, one, 2)
	assert.Equal(t, object{"roles": []any{"requester"}}, one[0]["before"])
	assert.Equal(t, object{"roles": []any{"receiver"}}, one[0]["after"])
	assert.Len(t, one[0]["correlation_id"], 32)
	assert.NotEmpty(t, one[0]["actor"].(object)["display_name"])
}

// The Go catalogue and the database must know the same permissions.
func TestPermissionCatalogueMatchesTheDatabase(t *testing.T) {
	h := newHarness(t)
	rows, err := h.admin.Query(context.Background(), "SELECT key FROM permissions")
	require.NoError(t, err)
	stored, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	granted := map[string]bool{}
	for _, permissions := range authorization.Catalogue() {
		for permission := range permissions {
			granted[string(permission)] = true
		}
	}

	for _, key := range stored {
		assert.True(t, granted[key], "no role grants %s", key)
	}
	assert.Len(t, granted, len(stored))
}

// N10
func TestRateLimits(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	guess := func(p person) response {
		return h.call(p.Token, "", "POST", "/invitations/accept", object{"token": "AAAAAAAAAAAAAAAAAAAAAAAA"})
	}
	guesser := h.person("guesser")
	var last response
	for range 11 {
		last = guess(guesser)
	}
	assert.Equal(t, 429, last.Status)
	assert.NotEmpty(t, last.Header.Get("Retry-After"))
	assert.Equal(t, 404, guess(h.person("other")).Status, "limits are per user")

	h.redis.Close()

	assert.Equal(t, 503, guess(h.person("late")).Status, "sensitive actions stop without Redis")
	assert.Equal(t, 200, acme.call(acme.Admin, "GET", "/projects", nil).Status, "ordinary work continues")
}
