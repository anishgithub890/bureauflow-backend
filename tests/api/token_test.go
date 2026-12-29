package api_test

import (
	"crypto/rand"
	"crypto/rsa"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// N06: only a genuine, current access token for this API is accepted.
func TestTokensThatMustBeRefused(t *testing.T) {
	h := newHarness(t)
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	with := func(key string, value any) map[string]any {
		claims := validClaims("a@example.test")
		if value == nil {
			delete(claims, key)
		} else {
			claims[key] = value
		}
		return claims
	}
	rs256 := func(claims map[string]any) string { return sign(t, claims, signingKey(), jose.RS256) }
	valid := rs256(validClaims("a@example.test"))

	cases := map[string]string{
		"missing":             "",
		"garbage":             "not.a.token",
		"expired":             rs256(with("exp", time.Now().Add(-time.Hour).Unix())),
		"no expiry":           rs256(with("exp", nil)),
		"not valid yet":       rs256(with("nbf", time.Now().Add(time.Hour).Unix())),
		"wrong issuer":        rs256(with("iss", "https://evil.test")),
		"wrong audience":      rs256(with("aud", "other-api")),
		"ID token":            rs256(with("typ", "ID")),
		"refresh token":       rs256(with("typ", "Refresh")),
		"no type":             rs256(with("typ", nil)),
		"no email":            rs256(with("email", nil)),
		"no subject":          rs256(with("sub", nil)),
		"signed by other key": sign(t, validClaims("a@example.test"), otherKey, jose.RS256),
		"wrong algorithm":     sign(t, validClaims("a@example.test"), signingKey(), jose.PS256),
		"shared secret":       sign(t, validClaims("a@example.test"), []byte("0123456789abcdef0123456789abcdef"), jose.HS256),
		"unsigned":            "eyJhbGciOiJub25lIn0." + valid[len("eyJ"):] + ".",
		"changed signature":   valid[:len(valid)-8] + "AAAAAAAA",
	}
	for name, token := range cases {
		t.Run(name, func(t *testing.T) {
			r := h.call(token, "", "GET", "/me", nil)

			assert.Equal(t, 401, r.Status)
			assert.Equal(t, "unauthenticated", r.code())
			assert.Equal(t, "Bearer", r.Header.Get("WWW-Authenticate"))
		})
	}
	assert.Equal(t, 200, h.call(valid, "", "GET", "/me", nil).Status)
}

func TestProfileFollowsTheIdentityProvider(t *testing.T) {
	h := newHarness(t)
	claims := validClaims("Old@Example.test")
	first := h.must(200, h.call(sign(t, claims, signingKey(), jose.RS256), "", "GET", "/me", nil))
	claims["email"], claims["name"] = "new@example.test", "New Name"

	second := h.must(200, h.call(sign(t, claims, signingKey(), jose.RS256), "", "GET", "/me", nil))

	assert.Equal(t, "old@example.test", first.data()["email"])
	assert.Equal(t, first.id(), second.id(), "the subject identifies a user, not the email")
	assert.Equal(t, "new@example.test", second.data()["email"])
	assert.Equal(t, "New Name", second.data()["display_name"])
}

// N09: tokens and email addresses stay out of the logs.
func TestLogsHoldNoCredentialsOrAddresses(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	guest := h.person("guest")
	acme.join(guest, "requester")
	invitation := h.mail.lastToken(t)
	h.call(guest.Token[:len(guest.Token)-4]+"AAAA", "", "GET", "/me", nil)

	logs := h.logs.String()

	require.Contains(t, logs, "token refused")
	for _, secret := range []string{guest.Token[:60], guest.Email, acme.Admin.Email, invitation} {
		assert.NotContains(t, logs, secret)
	}
}

// Nobody should be signed out because the identity provider is down for a moment.
func TestIdentityProviderOutageIsNotARefusal(t *testing.T) {
	h := newHarness(t)
	someone := h.person("someone")
	h.idpDown.Store(true)

	assert.Equal(t, 503, h.call(someone.Token, "", "GET", "/me", nil).Status)
	h.idpDown.Store(false)
	assert.Equal(t, 200, h.call(someone.Token, "", "GET", "/me", nil).Status)
	h.idpDown.Store(true)
	assert.Equal(t, 200, h.call(someone.Token, "", "GET", "/me", nil).Status, "known keys are kept")
}

func TestPathsOutsideTheContractAreRefused(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")

	for _, path := range []string{"/nothing", "/projects/", "//projects"} {
		assert.Equal(t, 404, acme.call(acme.Admin, "PUT", path, object{"member_ids": "wrong"}).Status, path)
	}
	encoded := acme.call(acme.Admin, "PUT", "/projects/a%2Fb/members", object{"member_ids": "wrong"})
	assert.Equal(t, 422, encoded.Status, "an encoded slash does not skip validation")
}
