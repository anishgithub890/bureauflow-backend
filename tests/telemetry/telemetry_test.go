// Package telemetry_test checks what is measured, and that no names or IDs get into it.
package telemetry_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"bureauflow/internal/platform/httpserver"
	"bureauflow/internal/platform/telemetry"
)

func router(t *testing.T, registry *prometheus.Registry) *chi.Mux {
	t.Helper()
	observe, err := telemetry.ObserveRequests(registry)
	require.NoError(t, err)
	r := httpserver.NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), func(context.Context) error { return nil }, observe)
	r.Get("/orders/{id}", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })
	r.Get("/boom", func(http.ResponseWriter, *http.Request) { panic("boom") })
	return r
}

func get(h http.Handler, method, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w
}

func newRegistry(t *testing.T) *prometheus.Registry {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), "postgres://nobody@127.0.0.1:1/none") // connects only when used
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return telemetry.NewRegistry(pool.Stat)
}

func TestRequestsAreMeasuredByRoute(t *testing.T) {
	registry := newRegistry(t)
	r := router(t, registry)

	get(r, "GET", "/orders/secret-1?q=secret-2")
	get(r, "GET", "/orders/secret-3")
	get(r, "GET", "/boom")
	get(r, "GET", "/secret-4")
	get(r, "GET", "/secret-5")
	get(r, "SECRET", "/orders/1")
	metrics := get(telemetry.Handler(registry), "GET", "/metrics").Body.String()

	assert.Contains(t, metrics, `http_request_duration_seconds_count{method="GET",route="/orders/{id}",status="200"} 2`)
	assert.Contains(t, metrics, `http_request_duration_seconds_count{method="GET",route="/boom",status="500"} 1`, "panics count as errors")
	assert.Contains(t, metrics, `http_request_duration_seconds_count{method="GET",route="unmatched",status="404"} 2`)
	assert.Contains(t, metrics, `method="other"`)
	assert.Contains(t, metrics, `route="/orders/{id}",status="200",le="0.2"`)
	assert.Contains(t, metrics, "db_pool_connections_max")
	assert.NotContains(t, strings.ToLower(metrics), "secret")
}

// The ID in the response, the logs and the audit log finds the trace too.
func TestTracesUseTheIDOfTheResponse(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(telemetry.NewTracerProvider("test", sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })
	r := router(t, prometheus.NewRegistry())
	r.Get("/parent", func(_ http.ResponseWriter, r *http.Request) {
		_, child := otel.Tracer("test").Start(r.Context(), "query")
		child.End()
	})

	response := get(r, "GET", "/parent")
	get(r, "GET", "/orders/secret")
	_, polling := otel.Tracer("test").Start(context.Background(), "poll")
	polling.End()

	spans := recorder.Ended()
	require.Len(t, spans, 3, "background polling is not recorded")
	assert.Equal(t, "query", spans[0].Name())
	assert.Equal(t, "GET /parent", spans[1].Name())
	assert.Equal(t, "GET /orders/{id}", spans[2].Name())
	for _, span := range spans[:2] {
		assert.Equal(t, response.Header().Get("X-Trace-Id"), span.SpanContext().TraceID().String())
	}
	assert.NotEqual(t, spans[1].SpanContext().TraceID(), spans[2].SpanContext().TraceID())
	for _, attribute := range spans[2].Attributes() {
		assert.NotContains(t, attribute.Value.String(), "secret")
	}
}

func TestTracesAreSentWhenAnAddressIsSet(t *testing.T) {
	previous := otel.GetTracerProvider()
	t.Cleanup(func() { otel.SetTracerProvider(previous) })
	received := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { received <- r.URL.Path }))
	defer server.Close()

	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	stop, err := telemetry.StartTracing(context.Background(), "test")
	require.NoError(t, err)
	require.NoError(t, stop(context.Background()))
	assert.Same(t, previous, otel.GetTracerProvider())

	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", server.URL)
	stop, err = telemetry.StartTracing(context.Background(), "test")
	require.NoError(t, err)
	get(router(t, prometheus.NewRegistry()), "GET", "/healthz")
	require.NoError(t, stop(context.Background()), "stopping sends what is left")
	assert.Equal(t, "/v1/traces", <-received)
}
