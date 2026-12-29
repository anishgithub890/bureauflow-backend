// Package keycloak_test checks real Keycloak tokens, issued by the realm in this repository.
package keycloak_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"bureauflow/internal/identity"
	"bureauflow/internal/platform/database"
	"bureauflow/tests/dbtest"
)

const (
	image    = "quay.io/keycloak/keycloak:26.8.4" // keep in step with compose.yaml
	password = "test-only"
)

type tokens struct {
	Access  string `json:"access_token"`
	ID      string `json:"id_token"`
	Refresh string `json:"refresh_token"`
}

func startKeycloak(t *testing.T) (realmURL string) {
	t.Helper()
	ctx := context.Background()
	realm, err := filepath.Abs("../../infrastructure/docker/keycloak/bureauflow-realm.json")
	require.NoError(t, err)
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		Started: true,
		ContainerRequest: testcontainers.ContainerRequest{
			Image: image, ExposedPorts: []string{"8080/tcp"}, Cmd: []string{"start-dev", "--import-realm"},
			Env: map[string]string{"DEV_USER_PASSWORD": password, "KEYCLOAK_WEB_SECRET": password},
			Files: []testcontainers.ContainerFile{{
				HostFilePath: realm, ContainerFilePath: "/opt/keycloak/data/import/bureauflow-realm.json", FileMode: 0o644,
			}},
			WaitingFor: wait.ForHTTP("/realms/bureauflow").WithPort("8080/tcp").WithStartupTimeout(2 * time.Minute),
		},
	})
	testcontainers.CleanupContainer(t, container)
	require.NoError(t, err)
	base, err := container.PortEndpoint(ctx, "8080/tcp", "http")
	require.NoError(t, err)
	return base + "/realms/bureauflow"
}

func login(t *testing.T, realmURL, client string) tokens {
	t.Helper()
	response, err := http.PostForm(realmURL+"/protocol/openid-connect/token", url.Values{
		"grant_type": {"password"}, "scope": {"openid"}, "client_id": {client},
		"username": {"amira"}, "password": {password},
	})
	require.NoError(t, err)
	defer func() { require.NoError(t, response.Body.Close()) }()
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.StatusCode, string(body))
	var issued tokens
	require.NoError(t, json.Unmarshal(body, &issued))
	return issued
}

func TestKeycloakTokens(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(ctx, dbtest.Start(t).App, 2)
	require.NoError(t, err)
	t.Cleanup(db.Close)
	realmURL := startKeycloak(t)
	authenticator := identity.NewAuthenticator(ctx, identity.Config{
		Issuer: realmURL, KeysURL: realmURL + "/protocol/openid-connect/certs", Audience: "bureauflow-api",
	}, db, slog.New(slog.DiscardHandler))
	var user identity.Principal
	handler := authenticator.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		user, err = identity.FromContext(r.Context())
	}))
	statusFor := func(token string) int {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	issued := login(t, realmURL, "bureauflow-dev")

	require.Equal(t, http.StatusOK, statusFor(issued.Access))
	require.NoError(t, err)
	assert.Equal(t, "amira@example.test", user.Email)
	assert.Equal(t, "Amira Demo", user.Name)
	assert.True(t, user.EmailVerified)
	assert.Equal(t, http.StatusUnauthorized, statusFor(issued.ID), "ID token")
	assert.Equal(t, http.StatusUnauthorized, statusFor(issued.Refresh), "refresh token")
	assert.Equal(t, http.StatusUnauthorized, statusFor(login(t, realmURL, "unrelated-app").Access), "token for another app")
}
