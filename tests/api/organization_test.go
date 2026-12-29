package api_test

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/go-jose/go-jose/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// FR01
func TestCreatingAnOrganizationMakesItsCreatorAdmin(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")

	me := h.must(200, h.call(acme.Admin.Token, "", "GET", "/me", nil))
	members := h.must(200, acme.call(acme.Admin, "GET", "/members", nil)).list()
	roles := h.must(200, acme.call(acme.Admin, "GET", "/roles", nil)).list()

	organizations := me.data()["organizations"].([]any)
	require.Len(t, organizations, 1)
	assert.Equal(t, acme.ID, organizations[0].(object)["id"])
	require.Len(t, members, 1)
	assert.Equal(t, []any{"tenant_admin"}, members[0]["roles"])
	assert.Len(t, roles, 8)
}

func TestOrganizationCreationIsRefused(t *testing.T) {
	h := newHarness(t)
	someone := h.person("someone")
	unverified := validClaims("x@example.test")
	unverified["email_verified"] = false
	slug := "taken-" + uuid.NewString()[:8]
	h.must(201, h.call(someone.Token, "", "POST", "/organizations", object{"name": "First", "slug": slug}))
	var before int
	count := func() (n int) {
		require.NoError(t, h.admin.QueryRow(context.Background(), "SELECT count(*) FROM roles").Scan(&n))
		return n
	}
	before = count()

	duplicate := h.call(someone.Token, "", "POST", "/organizations", object{"name": "Second", "slug": slug})
	notVerified := h.call(sign(t, unverified, signingKey(), jose.RS256), "", "POST", "/organizations", object{"name": "A", "slug": "abc-def"})
	blank := h.call(someone.Token, "", "POST", "/organizations", object{"name": "   ", "slug": "blank-name"})
	badSlug := h.call(someone.Token, "", "POST", "/organizations", object{"name": "A", "slug": "Not A Slug"})

	assert.Equal(t, "duplicate", duplicate.code())
	assert.Equal(t, "email_not_verified", notVerified.code())
	assert.Equal(t, "validation_failed", blank.code())
	assert.Equal(t, "validation_failed", badSlug.code())
	assert.Equal(t, "slug", badSlug.Body["errors"].([]any)[0].(object)["field"])
	assert.NotContains(t, badSlug.Raw, "Not A Slug", "submitted values are not echoed")
	assert.Equal(t, before, count(), "a refused request leaves nothing behind")
}

// FR01: invitations are single-use, expiring and bound to a verified email.
func TestInvitationRefusals(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	invite := func(p person) string {
		h.must(201, acme.call(acme.Admin, "POST", "/invitations", object{"email": p.Email, "roles": []string{"requester"}}))
		return h.mail.lastToken(t)
	}
	accept := func(p person, token string) response {
		return h.call(p.Token, "", "POST", "/invitations/accept", object{"token": token})
	}
	exec := func(sql string, args ...any) {
		_, err := h.admin.Exec(context.Background(), sql, args...)
		require.NoError(t, err)
	}
	guest, thief := h.person("guest"), h.person("thief")
	unverifiedClaims := validClaims(guest.Email)
	unverifiedClaims["email_verified"] = false
	unverified := person{Email: guest.Email, Token: sign(t, unverifiedClaims, signingKey(), jose.RS256)}

	replaced := invite(guest)
	expired := invite(guest)
	exec("UPDATE invitations SET expires_at = now() - interval '1 second' WHERE email = $1", guest.Email)
	results := map[string]response{
		"unknown":  accept(guest, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"),
		"replaced": accept(guest, replaced),
		"expired":  accept(guest, expired),
	}
	valid := invite(guest)
	results["other email"] = accept(thief, valid)
	results["unverified email"] = accept(unverified, valid)
	h.must(200, accept(guest, valid))
	results["used"] = accept(guest, valid)

	for name, r := range results {
		assert.Equal(t, 404, r.Status, name)
		assert.Equal(t, "not_found", r.code(), name)
		assert.NotContains(t, r.Body, "detail", "every refusal looks the same: "+name)
	}
	again := acme.call(acme.Admin, "POST", "/invitations", object{"email": guest.Email, "roles": []string{"requester"}})
	assert.Equal(t, 409, again.Status, "already a member")
}

func TestInvitationTokenIsOnlyInTheEmail(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	guest := h.person("guest")

	r := h.must(201, acme.call(acme.Admin, "POST", "/invitations", object{"email": guest.Email, "roles": []string{"requester"}}))

	token := h.mail.lastToken(t)
	assert.NotContains(t, r.Raw, token)
	var stored string
	require.NoError(t, h.admin.QueryRow(context.Background(),
		"SELECT row_to_json(i)::text FROM invitations i WHERE id = $1", r.id()).Scan(&stored))
	assert.NotContains(t, stored, token)
}

func TestInvitationIsWithdrawnWhenTheEmailFails(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	guest := h.person("guest")
	h.mail.broken = true

	r := acme.call(acme.Admin, "POST", "/invitations", object{"email": guest.Email, "roles": []string{"requester"}})

	assert.Equal(t, 503, r.Status)
	assert.NotContains(t, r.Raw, "smtp is down")
	assert.Contains(t, h.logs.String(), "smtp is down")
	assert.Equal(t, 404, h.call(guest.Token, "", "POST", "/invitations/accept", object{"token": h.mail.lastToken(t)}).Status)
}

// A removed admin must not return through an invitation they sent earlier.
func TestInvitationDiesWithItsSender(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	second := acme.join(h.person("second"), "tenant_admin")
	accomplice := h.person("accomplice")
	h.must(201, acme.call(second.person, "POST", "/invitations", object{"email": accomplice.Email, "roles": []string{"tenant_admin"}}))
	token := h.mail.lastToken(t)
	h.must(200, acme.call(acme.Admin, "POST", "/members/"+second.ID+"/revoke", nil))

	r := h.call(accomplice.Token, "", "POST", "/invitations/accept", object{"token": token})

	assert.Equal(t, 404, r.Status)
}

// N05: the same token stops working the moment the membership is revoked.
func TestRevokedMemberLosesAccessAtOnce(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	buyer := acme.join(h.person("buyer"), "procurement_officer")
	h.must(200, acme.call(buyer.person, "GET", "/projects", nil))

	revoked := h.must(200, acme.call(acme.Admin, "POST", "/members/"+buyer.ID+"/revoke", nil))

	assert.Equal(t, "REVOKED", revoked.data()["status"])
	assert.Equal(t, 404, acme.call(buyer.person, "GET", "/projects", nil).Status)
	assert.Empty(t, h.must(200, h.call(buyer.Token, "", "GET", "/me", nil)).data()["organizations"])
	assert.Equal(t, 409, acme.call(acme.Admin, "POST", "/members/"+buyer.ID+"/revoke", nil).Status)
}

func TestReturningMemberStartsFromNothing(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	engineer := acme.join(h.person("engineer"), "project_manager")
	project := acme.project("P1")
	h.must(200, acme.call(acme.Admin, "PUT", "/projects/"+project+"/members", object{"member_ids": []string{engineer.ID}}))
	require.Len(t, h.must(200, acme.call(engineer.person, "GET", "/projects", nil)).list(), 1)
	h.must(200, acme.call(acme.Admin, "POST", "/members/"+engineer.ID+"/revoke", nil))

	returned := acme.join(engineer.person, "requester")

	assert.Equal(t, engineer.ID, returned.ID, "history stays attached to one membership")
	assert.Empty(t, h.must(200, acme.call(returned.person, "GET", "/projects", nil)).list())
	assert.Equal(t, 403, acme.call(returned.person, "GET", "/members", nil).Status)
}

// N03
func TestRoleChangesThatMustBeRefused(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	buyer := acme.join(h.person("buyer"), "requester")
	self := acme.memberID(acme.Admin.Email)
	put := func(p person, id string, roles ...string) response {
		return acme.call(p, "PUT", "/members/"+id+"/roles", object{"roles": roles})
	}

	assert.Equal(t, 403, put(acme.Admin, self, "tenant_admin", "finance_approver").Status, "own roles")
	assert.Equal(t, 403, acme.call(acme.Admin, "POST", "/members/"+self+"/revoke", nil).Status, "own membership")
	assert.Equal(t, 403, put(buyer.person, buyer.ID, "tenant_admin").Status, "not an admin")
	for name, roles := range map[string][]string{
		"approve and pay":  {"finance_approver", "payment_recorder"},
		"audit and act":    {"auditor", "requester"},
		"no role":          {},
		"unknown role":     {"platform_operator"},
		"duplicated roles": {"requester", "requester"},
	} {
		assert.Equal(t, 422, put(acme.Admin, buyer.ID, roles...).Status, name)
		invite := acme.call(acme.Admin, "POST", "/invitations", object{"email": "x@example.test", "roles": roles})
		assert.Equal(t, 422, invite.Status, name)
	}
	changed := h.must(200, put(acme.Admin, buyer.ID, "requester", "procurement_officer"))
	assert.Equal(t, []any{"procurement_officer", "requester"}, changed.data()["roles"])
}

// N03: two admins removing each other at the same moment must leave one admin.
func TestAdminsRemovingEachOtherLeaveOneAdmin(t *testing.T) {
	h := newHarness(t)
	const rounds = 15
	for range rounds {
		acme := h.company("acme")
		second := acme.join(h.person("second"), "tenant_admin")
		first := member{person: acme.Admin, ID: acme.memberID(acme.Admin.Email)}
		statuses := make([]int, 2)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i, pair := range [][2]member{{first, second}, {second, first}} {
			wg.Go(func() {
				<-start
				statuses[i] = acme.call(pair[0].person, "POST", "/members/"+pair[1].ID+"/revoke", nil).Status
			})
		}
		close(start)
		wg.Wait()

		// The loser is refused with 403 or 404, depending on when the removal lands.
		slices.Sort(statuses)
		assert.Equal(t, 200, statuses[0])
		assert.Contains(t, []int{403, 404}, statuses[1])
		var admins int
		require.NoError(t, h.admin.QueryRow(context.Background(), `SELECT count(*) FROM memberships m
			JOIN member_roles mr ON mr.membership_id = m.id JOIN roles r ON r.id = mr.role_id
			WHERE m.organization_id = $1 AND m.status = 'ACTIVE' AND r.key = 'tenant_admin'`, acme.ID).Scan(&admins))
		assert.Equal(t, 1, admins)
	}
}

// FR01: organization and admin are created together, or neither.
func TestFailedCreationLeavesNoHalfOrganization(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	someone := h.person("someone")
	slug := "half-" + uuid.NewString()[:8]
	body := object{"name": "Half", "slug": slug}
	_, err := h.admin.Exec(ctx, "REVOKE INSERT ON audit_logs FROM bf_app") // the last step fails
	require.NoError(t, err)
	restore := func() {
		_, err := h.admin.Exec(ctx, "GRANT INSERT ON audit_logs TO bf_app")
		require.NoError(t, err)
	}
	t.Cleanup(restore)

	failed := h.call(someone.Token, "", "POST", "/organizations", body)

	assert.Equal(t, 500, failed.Status)
	assert.NotContains(t, failed.Raw, "audit_logs")
	assert.Empty(t, h.must(200, h.call(someone.Token, "", "GET", "/me", nil)).data()["organizations"])
	restore()
	h.must(201, h.call(someone.Token, "", "POST", "/organizations", body))
}
