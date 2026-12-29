package httpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/platform/httpserver"
)

func newTestRouter(logs io.Writer, ready httpserver.ReadyFunc) *chi.Mux {
	return httpserver.NewRouter(slog.New(slog.NewJSONHandler(logs, nil)), ready)
}

func alwaysReady(context.Context) error { return nil }

func do(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func decodeProblem(t *testing.T, w *httptest.ResponseRecorder) httpserver.Problem {
	t.Helper()
	assert.Equal(t, "application/problem+json", w.Header().Get("Content-Type"))
	var p httpserver.Problem
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &p))
	return p
}

func TestLivenessIgnoresDependencies(t *testing.T) {
	router := newTestRouter(io.Discard, func(context.Context) error { return errors.New("down") })

	w := do(router, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestReadinessReportsFailureWithoutDetails(t *testing.T) {
	var logs bytes.Buffer
	router := newTestRouter(&logs, func(context.Context) error { return errors.New("dial db-internal-host") })

	w := do(router, httptest.NewRequest(http.MethodGet, "/readyz", nil))

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Equal(t, "temporarily_unavailable", decodeProblem(t, w).Code)
	assert.NotContains(t, w.Body.String(), "db-internal-host")
	assert.Contains(t, logs.String(), "db-internal-host")
}

func TestUnknownRouteAndMethodReturnProblems(t *testing.T) {
	router := newTestRouter(io.Discard, alwaysReady)

	notFound := do(router, httptest.NewRequest(http.MethodGet, "/nope", nil))
	wrongMethod := do(router, httptest.NewRequest(http.MethodPost, "/healthz", nil))

	assert.Equal(t, http.StatusNotFound, notFound.Code)
	assert.Equal(t, "not_found", decodeProblem(t, notFound).Code)
	assert.Equal(t, http.StatusMethodNotAllowed, wrongMethod.Code)
	assert.Equal(t, "method_not_allowed", decodeProblem(t, wrongMethod).Code)
}

func TestPanicIsHiddenLoggedAndTraceable(t *testing.T) {
	var logs bytes.Buffer
	router := newTestRouter(&logs, alwaysReady)
	router.Get("/boom", func(http.ResponseWriter, *http.Request) { panic("secret detail") })

	w := do(router, httptest.NewRequest(http.MethodGet, "/boom", nil))

	problem := decodeProblem(t, w)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.NotContains(t, w.Body.String(), "secret detail")
	assert.Len(t, problem.TraceID, 32)
	assert.Equal(t, problem.TraceID, w.Header().Get("X-Trace-Id"))
	assert.Contains(t, logs.String(), problem.TraceID)
}

// N09: credentials and query strings never reach the logs.
func TestRequestLogOmitsSensitiveValues(t *testing.T) {
	var logs bytes.Buffer
	router := newTestRouter(&logs, alwaysReady)
	r := httptest.NewRequest(http.MethodGet, "/nope?email=a@example.com", nil)
	r.Header.Set("Authorization", "Bearer top-secret-token")

	do(router, r)

	assert.Contains(t, logs.String(), `"path":"/nope"`)
	assert.NotContains(t, logs.String(), "a@example.com")
	assert.NotContains(t, logs.String(), "top-secret-token")
}

func TestOversizedBodyIsRefused(t *testing.T) {
	router := newTestRouter(io.Discard, alwaysReady)
	var readErr error
	router.Post("/echo", func(_ http.ResponseWriter, r *http.Request) { _, readErr = io.ReadAll(r.Body) })

	do(router, httptest.NewRequest(http.MethodPost, "/echo", strings.NewReader(strings.Repeat("x", 1<<20+1))))

	var tooLarge *http.MaxBytesError
	assert.ErrorAs(t, readErr, &tooLarge)
}

func TestRequestsHaveADeadline(t *testing.T) {
	router := newTestRouter(io.Discard, alwaysReady)
	hasDeadline := false
	router.Get("/deadline", func(_ http.ResponseWriter, r *http.Request) { _, hasDeadline = r.Context().Deadline() })

	do(router, httptest.NewRequest(http.MethodGet, "/deadline", nil))

	assert.True(t, hasDeadline)
}

func TestServeFinishesInFlightRequestsBeforeStopping(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	router := newTestRouter(io.Discard, alwaysReady)
	router.Get("/slow", func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusNoContent)
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	served := make(chan error, 1)
	go func() { served <- httpserver.Serve(ctx, listener, router) }()

	status := make(chan int, 1)
	go func() {
		resp, err := http.Get("http://" + listener.Addr().String() + "/slow")
		if err != nil {
			status <- 0
			return
		}
		_ = resp.Body.Close()
		status <- resp.StatusCode
	}()
	<-started
	stop()
	time.Sleep(50 * time.Millisecond) // let shutdown begin while the request is open
	close(release)

	assert.Equal(t, http.StatusNoContent, <-status)
	assert.NoError(t, <-served)
}

func TestProbe(t *testing.T) {
	server := httptest.NewServer(newTestRouter(io.Discard, alwaysReady))
	addr := strings.TrimPrefix(server.URL, "http://")

	assert.NoError(t, httpserver.Probe(context.Background(), addr))
	server.Close()
	assert.Error(t, httpserver.Probe(context.Background(), addr))
}
