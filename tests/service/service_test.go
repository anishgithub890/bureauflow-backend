package service_test

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/httpserver"
	"bureauflow/internal/platform/service"
	"bureauflow/tests/dbtest"
)

func noRoutes(context.Context, service.Runtime) error { return nil }

func freeAddr(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { require.NoError(t, listener.Close()) }()
	return listener.Addr().String()
}

func TestRunBecomesReadyAndStopsCleanly(t *testing.T) {
	addr := freeAddr(t)
	t.Setenv("DATABASE_URL", dbtest.Start(t).App)
	t.Setenv("HTTP_ADDR", addr)
	metricsAddr := freeAddr(t)
	t.Setenv("METRICS_ADDR", metricsAddr)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	done := make(chan error, 1)
	go func() { done <- service.Run(ctx, "test", noRoutes) }()

	require.Eventually(t, func() bool { return httpserver.Probe(ctx, addr) == nil }, 10*time.Second, 20*time.Millisecond)
	assert.Equal(t, 0, service.Main("test", []string{"healthcheck"}, noRoutes))
	response, err := http.Get("http://" + metricsAddr + "/metrics")
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, response.StatusCode)
	require.NoError(t, response.Body.Close())
	response, err = http.Get("http://" + addr + "/metrics")
	require.NoError(t, err)
	assert.Equal(t, http.StatusNotFound, response.StatusCode, "metrics have their own port")
	require.NoError(t, response.Body.Close())
	stop()

	assert.NoError(t, <-done)
}

func TestMainFailsOnBadConfiguration(t *testing.T) {
	t.Setenv("DATABASE_URL", "")

	assert.Equal(t, 1, service.Main("test", nil, noRoutes))
	assert.Equal(t, 1, service.Main("test", []string{"healthcheck"}, noRoutes))
}

func TestRunStopsIfAPortIsTaken(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { require.NoError(t, taken.Close()) }()
	t.Setenv("DATABASE_URL", dbtest.Start(t).App)
	t.Setenv("HTTP_ADDR", freeAddr(t))
	t.Setenv("METRICS_ADDR", taken.Addr().String())

	assert.ErrorContains(t, service.Run(context.Background(), "test", noRoutes), "listen")
}

func TestRunTaskReturnsItsResult(t *testing.T) {
	t.Setenv("DATABASE_URL", dbtest.Start(t).Worker)
	result := func(err error) int {
		return service.RunTask("test", func(ctx context.Context, db *database.DB, _ *slog.Logger) error {
			require.NoError(t, db.Ping(ctx))
			return err
		})
	}
	assert.Equal(t, 0, result(nil))
	assert.Equal(t, 1, result(errors.New("differs")))
	t.Setenv("DATABASE_URL", "")
	assert.Equal(t, 1, result(nil))
}
