// Package identity turns access tokens into known users. It decides who someone is, never
// what they may do.
package identity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/identity/store"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/httpserver"
)

const (
	keyFetchTimeout = 5 * time.Second
	accessTokenType = "Bearer" // Keycloak's "typ" claim; ID tokens carry "ID"
)

// Config describes the identity provider.
type Config struct {
	Issuer   string `env:"OIDC_ISSUER,required,notEmpty"`
	KeysURL  string `env:"OIDC_KEYS_URL,required,notEmpty"`
	Audience string `env:"OIDC_AUDIENCE" envDefault:"bureauflow-api"`
}

// Principal is the authenticated user of a request.
type Principal struct {
	UserID        uuid.UUID
	Email         string
	EmailVerified bool
	Name          string
}

// Scope selects the tenant the user wants to act in. Membership is checked later.
func (p Principal) Scope(organizationID uuid.UUID) database.Scope {
	return database.Scope{OrganizationID: organizationID, UserID: p.UserID}
}

type principalKey struct{}

// FromContext returns the user set by the Authenticator middleware.
func FromContext(ctx context.Context) (Principal, error) {
	principal, ok := ctx.Value(principalKey{}).(Principal)
	if !ok {
		return Principal{}, apperr.Unauthenticated()
	}
	return principal, nil
}

// Authenticator verifies access tokens and keeps user profiles up to date.
type Authenticator struct {
	issuer string
	config *oidc.Config
	keys   oidc.KeySet
	db     *database.DB
	logger *slog.Logger
}

// NewAuthenticator prepares token checks. Signing keys are fetched on first use, so the
// API can start before the identity provider.
func NewAuthenticator(ctx context.Context, cfg Config, db *database.DB, logger *slog.Logger) *Authenticator {
	keyCtx := oidc.ClientContext(context.WithoutCancel(ctx), &http.Client{Timeout: keyFetchTimeout})
	return &Authenticator{
		issuer: cfg.Issuer,
		config: &oidc.Config{ClientID: cfg.Audience, SupportedSigningAlgs: []string{oidc.RS256}},
		keys:   oidc.NewRemoteKeySet(keyCtx, cfg.KeysURL),
		db:     db,
		logger: logger,
	}
}

type claims struct {
	Type          string `json:"typ"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	Username      string `json:"preferred_username"`
}

// Middleware refuses requests without a valid access token.
func (a *Authenticator) Middleware(next http.Handler) http.Handler {
	writeError := httpserver.WriteError(a.logger)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, err := a.authenticate(r.Context(), r.Header.Get("Authorization"))
		if err != nil {
			writeError(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, principal)))
	})
}

func (a *Authenticator) authenticate(ctx context.Context, header string) (Principal, error) {
	scheme, raw, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return Principal{}, apperr.Unauthenticated()
	}
	token, claims, err := a.verify(ctx, raw)
	if errors.Is(err, errKeysUnavailable) {
		// Not the caller's fault: a 401 here would sign everyone out.
		return Principal{}, errors.Join(apperr.Unavailable("Sign-in is temporarily unavailable. Please try again."), err)
	}
	if err != nil {
		a.logger.InfoContext(ctx, "token refused", "trace_id", httpserver.TraceID(ctx), "reason", err)
		return Principal{}, apperr.Unauthenticated()
	}
	principal := Principal{
		Email:         strings.ToLower(strings.TrimSpace(claims.Email)),
		EmailVerified: claims.EmailVerified,
		Name:          firstNonBlank(claims.Name, claims.Username, claims.Email),
	}
	principal.UserID, err = a.syncUser(ctx, token.Issuer, token.Subject, principal)
	return principal, err
}

func (a *Authenticator) verify(ctx context.Context, raw string) (*oidc.IDToken, claims, error) {
	// Despite its name, this verifier checks any signed token: signature, algorithm,
	// issuer, audience and expiry. The type check below refuses real ID tokens.
	keys := &outageDetector{KeySet: a.keys}
	token, err := oidc.NewVerifier(a.issuer, keys, a.config).Verify(ctx, raw)
	if keys.outage != nil {
		return nil, claims{}, fmt.Errorf("%w: %w", errKeysUnavailable, keys.outage)
	}
	if err != nil {
		return nil, claims{}, err
	}
	var parsed claims
	if err := token.Claims(&parsed); err != nil {
		return nil, claims{}, fmt.Errorf("read claims: %w", err)
	}
	if parsed.Type != accessTokenType {
		return nil, claims{}, errors.New("not an access token")
	}
	if token.Subject == "" || parsed.Email == "" {
		return nil, claims{}, errors.New("subject or email is missing")
	}
	return token, parsed, nil
}

func (a *Authenticator) syncUser(ctx context.Context, issuer, subject string, p Principal) (uuid.UUID, error) {
	newID, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, fmt.Errorf("create user ID: %w", err)
	}
	var id uuid.UUID
	err = a.db.InAnonymousTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		id, err = store.New(tx).SyncUser(ctx, store.SyncUserParams{
			ID: newID, Issuer: issuer, Subject: subject,
			Email: p.Email, EmailVerified: p.EmailVerified, DisplayName: p.Name,
		})
		return err
	})
	if err != nil {
		return uuid.Nil, fmt.Errorf("sync user: %w", err)
	}
	return id, nil
}

func firstNonBlank(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
