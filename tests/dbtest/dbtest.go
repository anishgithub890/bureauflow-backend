// Package dbtest starts a real PostgreSQL for integration tests, set up exactly like
// production: same bootstrap script, same migrations, same restricted roles.
package dbtest

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"bureauflow/migrations"
)

const (
	image        = "postgres:18.7-alpine3.25" // keep in step with compose.yaml
	password     = "test-only"
	startTimeout = 90 * time.Second
)

// URLs connect to one database under each role. Admin is the superuser: use it only to
// arrange or inspect data that no application role may touch.
type URLs struct{ Admin, Owner, App, Worker string }

var start = sync.OnceValues(startPostgres)

// Start returns a database shared by all tests in the package. Skipped by go test -short.
func Start(t *testing.T) URLs {
	t.Helper()
	if testing.Short() {
		t.Skip("needs Docker")
	}
	urls, err := start()
	if err != nil {
		t.Fatalf("start test database: %v", err)
	}
	return urls
}

func startPostgres() (URLs, error) {
	ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
	defer cancel()

	_, self, _, _ := runtime.Caller(0)
	script := filepath.Join(filepath.Dir(self), "../../infrastructure/docker/postgres/10-roles.sh")

	// Testcontainers' reaper removes the container when the test process ends.
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		Started: true,
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        image,
			ExposedPorts: []string{"5432/tcp"},
			Env: map[string]string{
				"POSTGRES_PASSWORD": password, "POSTGRES_DB": "bureauflow",
				"BF_OWNER_PASSWORD": password, "BF_APP_PASSWORD": password, "BF_WORKER_PASSWORD": password, "BF_BACKUP_PASSWORD": password,
			},
			Files: []testcontainers.ContainerFile{{
				HostFilePath: script, ContainerFilePath: "/docker-entrypoint-initdb.d/10-roles.sh", FileMode: 0o755,
			}},
			// The server restarts once after the bootstrap script.
			WaitingFor: wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).WithStartupTimeout(startTimeout),
		},
	})
	if err != nil {
		return URLs{}, fmt.Errorf("start container: %w", err)
	}
	endpoint, err := container.PortEndpoint(ctx, "5432/tcp", "")
	if err != nil {
		return URLs{}, fmt.Errorf("find endpoint: %w", err)
	}
	url := func(role string) string {
		return fmt.Sprintf("postgres://%s:%s@%s/bureauflow?sslmode=disable", role, password, endpoint)
	}
	urls := URLs{Admin: url("postgres"), Owner: url("bf_owner"), App: url("bf_app"), Worker: url("bf_worker")}
	if _, err := migrations.Up(ctx, urls.Owner); err != nil {
		return URLs{}, err
	}
	return urls, nil
}
