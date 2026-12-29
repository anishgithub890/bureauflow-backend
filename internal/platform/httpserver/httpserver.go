// Package httpserver provides the router, middleware, error format and server lifecycle.
package httpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
)

const (
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 15 * time.Second
	writeTimeout      = 30 * time.Second
	idleTimeout       = 60 * time.Second
	shutdownTimeout   = 20 * time.Second
	readyTimeout      = 2 * time.Second
	probeTimeout      = 3 * time.Second
)

// ReadyFunc reports whether the service can do useful work.
type ReadyFunc func(ctx context.Context) error

// NewRouter returns a router with the standard middleware and health endpoints.
// /healthz means "the process runs"; /readyz means "send it traffic". The observers see
// every request, with its trace ID and including those that panic.
func NewRouter(logger *slog.Logger, ready ReadyFunc, observers ...func(http.Handler) http.Handler) *chi.Mux {
	router := chi.NewRouter()
	router.Use(withTraceID)
	router.Use(observers...)
	router.Use(logRequests(logger), recoverPanics(logger), limitRequests)
	router.NotFound(func(w http.ResponseWriter, r *http.Request) {
		WriteProblem(w, r, http.StatusNotFound, "not_found", "")
	})
	router.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		WriteProblem(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "")
	})
	router.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	router.Get("/readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), readyTimeout)
		defer cancel()
		if err := ready(ctx); err != nil {
			logger.WarnContext(ctx, "not ready", "trace_id", TraceID(ctx), "error", err)
			WriteProblem(w, r, http.StatusServiceUnavailable, "temporarily_unavailable", "")
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	return router
}

// Serve handles requests until ctx ends, then lets open requests finish.
func Serve(ctx context.Context, listener net.Listener, handler http.Handler) error {
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
	}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()

	select {
	case err := <-failed:
		return fmt.Errorf("serve HTTP: %w", err)
	case <-ctx.Done():
	}
	// ctx has ended, so the shutdown deadline needs a context of its own.
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return errors.Join(fmt.Errorf("shut down HTTP server: %w", err), server.Close())
	}
	return nil
}

// Probe asks a running service whether it is ready. Container health checks use it,
// because the runtime image has no shell or curl.
func Probe(ctx context.Context, addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("parse address: %w", err)
	}
	if host == "" {
		host = "127.0.0.1"
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, port)+"/readyz", nil)
	if err != nil {
		return fmt.Errorf("build probe request: %w", err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return fmt.Errorf("probe service: %w", err)
	}
	if err := response.Body.Close(); err != nil {
		return fmt.Errorf("close probe response: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("probe service: status %d", response.StatusCode)
	}
	return nil
}
