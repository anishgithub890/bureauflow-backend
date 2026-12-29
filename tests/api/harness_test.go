package api_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/app"
	"bureauflow/internal/identity"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/httpserver"
	"bureauflow/internal/platform/mail"
	"bureauflow/internal/platform/ratelimit"
	"bureauflow/tests/dbtest"
)

const (
	issuer   = "https://id.test/realms/bureauflow"
	audience = "bureauflow-api"
	keyID    = "test-key"
)

var signingKey = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

// harness is the complete API on a real database, with a test identity provider.
type harness struct {
	t       *testing.T
	handler http.Handler
	admin   *pgxpool.Pool // superuser, for arranging and inspecting only
	redis   *miniredis.Miniredis
	mail    *outbox
	files   *fileStore
	idpDown atomic.Bool // the identity provider stops serving its keys
	logs    *syncBuffer
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	urls := dbtest.Start(t)
	ctx := context.Background()
	h := &harness{t: t, redis: miniredis.RunT(t), mail: &outbox{}, files: newFileStore(), logs: &syncBuffer{}}

	db, err := database.Open(ctx, urls.App, 8)
	require.NoError(t, err)
	t.Cleanup(db.Close)
	h.admin, err = pgxpool.New(ctx, urls.Admin)
	require.NoError(t, err)
	t.Cleanup(h.admin.Close)

	keys := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if h.idpDown.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
			{Key: signingKey().Public(), KeyID: keyID, Algorithm: "RS256", Use: "sig"},
		}})
	}))
	t.Cleanup(keys.Close)
	client, err := ratelimit.NewClient("redis://" + h.redis.Addr())
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })

	logger := slog.New(slog.NewJSONHandler(h.logs, nil))
	router := httpserver.NewRouter(logger, db.Ping)
	require.NoError(t, app.Mount(router, app.Dependencies{
		DB: db, Logger: logger, Mailer: h.mail, Files: h.files, WebBaseURL: "https://app.test",
		Authenticator: identity.NewAuthenticator(ctx, identity.Config{Issuer: issuer, KeysURL: keys.URL, Audience: audience}, db, logger),
		Limiter:       ratelimit.New(client, logger, time.Now),
	}))
	h.handler = router
	return h
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// outbox collects emails instead of sending them.
type outbox struct {
	mu     sync.Mutex
	sent   []mail.Message
	broken bool
}

func (o *outbox) Send(_ context.Context, m mail.Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.sent = append(o.sent, m)
	if o.broken {
		return errors.New("smtp is down")
	}
	return nil
}

var tokenInLink = regexp.MustCompile(`#token=(\S+)`)

func (o *outbox) lastToken(t *testing.T) string {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	require.NotEmpty(t, o.sent)
	match := tokenInLink.FindStringSubmatch(o.sent[len(o.sent)-1].Text)
	require.Len(t, match, 2)
	return match[1]
}

// person is someone with an account at the identity provider.
type person struct{ Email, Token string }

func validClaims(email string) map[string]any {
	return map[string]any{
		"iss": issuer, "aud": audience, "sub": uuid.NewString(), "typ": "Bearer",
		"exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
		"email": email, "email_verified": true, "name": strings.Split(email, "@")[0],
	}
}

func sign(t *testing.T, claims map[string]any, key any, algorithm jose.SignatureAlgorithm) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: algorithm, Key: key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", keyID))
	require.NoError(t, err)
	token, err := jwt.Signed(signer).Claims(claims).Serialize()
	require.NoError(t, err)
	return token
}

func (h *harness) person(name string) person {
	h.t.Helper()
	email := name + "-" + uuid.NewString()[:8] + "@example.test"
	return person{Email: email, Token: sign(h.t, validClaims(email), signingKey(), jose.RS256)}
}

// response is a decoded reply.
type response struct {
	Status int
	Header http.Header
	Raw    string
	Body   map[string]any
}

func (r response) code() string { code, _ := r.Body["code"].(string); return code }

func (r response) data() map[string]any { data, _ := r.Body["data"].(map[string]any); return data }

func (r response) id() string { id, _ := r.data()["id"].(string); return id }

func (r response) list() []map[string]any {
	items, _ := r.Body["data"].([]any)
	list := make([]map[string]any, len(items))
	for i, item := range items {
		list[i], _ = item.(map[string]any)
	}
	return list
}

type object = map[string]any

// call sends one request. Every POST gets a new idempotency key; use callWithKey to repeat one.
func (h *harness) call(token, organization, method, path string, body any) response {
	h.t.Helper()
	key := ""
	if method == http.MethodPost {
		key = uuid.NewString()
	}
	return h.callWithKey(key, token, organization, method, path, body)
}

func (h *harness) callWithKey(key, token, organization, method, path string, body any) response {
	h.t.Helper()
	var payload io.Reader
	if raw, ok := body.(string); ok {
		payload = strings.NewReader(raw)
	} else if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(h.t, err)
		payload = bytes.NewReader(raw)
	}
	r := httptest.NewRequest(method, app.BasePath+path, payload)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if organization != "" {
		r.Header.Set("X-Organization-Id", organization)
	}
	w := httptest.NewRecorder()
	h.handler.ServeHTTP(w, r)
	result := response{Status: w.Code, Header: w.Header(), Raw: w.Body.String()}
	if w.Body.Len() > 0 && !strings.HasPrefix(w.Header().Get("Content-Type"), "text/csv") {
		require.NoError(h.t, json.Unmarshal(w.Body.Bytes(), &result.Body), w.Body.String())
	}
	return result
}

// must fails the test unless the reply has the expected status.
func (h *harness) must(status int, r response) response {
	h.t.Helper()
	require.Equal(h.t, status, r.Status, r.Raw)
	return r
}

// company is an organization with one admin.
type company struct {
	h     *harness
	ID    string
	Admin person
}

func (h *harness) company(name string) company {
	h.t.Helper()
	admin := h.person(name + "-admin")
	created := h.must(201, h.call(admin.Token, "", "POST", "/organizations",
		object{"name": name, "slug": name + "-" + uuid.NewString()[:8]}))
	return company{h: h, ID: created.id(), Admin: admin}
}

func (c company) call(p person, method, path string, body any) response {
	c.h.t.Helper()
	return c.h.call(p.Token, c.ID, method, path, body)
}

type member struct {
	person
	ID string // membership
}

func (c company) memberID(email string) string {
	c.h.t.Helper()
	for _, m := range c.h.must(200, c.call(c.Admin, "GET", "/members?limit=100", nil)).list() {
		if m["email"] == email {
			return m["id"].(string)
		}
	}
	require.Fail(c.h.t, "member not found", email)
	return ""
}

// join invites a person and accepts on their behalf.
func (c company) join(p person, roles ...string) member {
	c.h.t.Helper()
	c.h.must(201, c.call(c.Admin, "POST", "/invitations", object{"email": p.Email, "roles": roles}))
	c.h.must(200, c.h.call(p.Token, "", "POST", "/invitations/accept", object{"token": c.h.mail.lastToken(c.h.t)}))
	return member{person: p, ID: c.memberID(p.Email)}
}

func (c company) project(code string) string {
	c.h.t.Helper()
	return c.h.must(201, c.call(c.Admin, "POST", "/projects", object{"code": code, "name": "Project " + code})).id()
}
