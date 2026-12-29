package service_test

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/httpserver"
	"bureauflow/internal/platform/service"
	"bureauflow/tests/dbtest"
)

func noRoutes(chi.Router, *database.DB) {}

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
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	done := make(chan error, 1)
	go func() { done <- service.Run(ctx, "test", noRoutes) }()

	require.Eventually(t, func() bool { return httpserver.Probe(ctx, addr) == nil }, 10*time.Second, 20*time.Millisecond)
	assert.Equal(t, 0, service.Main("test", []string{"healthcheck"}, noRoutes))
	stop()

	assert.NoError(t, <-done)
}

func TestMainFailsOnBadConfiguration(t *testing.T) {
	t.Setenv("DATABASE_URL", "")

	assert.Equal(t, 1, service.Main("test", nil, noRoutes))
	assert.Equal(t, 1, service.Main("test", []string{"healthcheck"}, noRoutes))
}
