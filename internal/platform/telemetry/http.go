// Package telemetry measures requests and records traces. Labels and span names never hold
// tenants, people or IDs: only the pattern of a route, such as /requisitions/{id}.
package telemetry

import (
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	tracerName     = "bureauflow"
	unmatchedRoute = "unmatched" // one label for all unknown paths, however many are tried
)

// The targets are 200 ms for reads and 500 ms for writes, so both are bucket limits.
var durationBuckets = []float64{.005, .01, .025, .05, .1, .2, .35, .5, 1, 2.5, 5, 15}

// ObserveRequests returns middleware that measures and traces every request.
func ObserveRequests(registry prometheus.Registerer) (func(http.Handler) http.Handler, error) {
	durations := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "http_request_duration_seconds", Help: "Duration of HTTP requests.", Buckets: durationBuckets,
	}, []string{"method", "route", "status"})
	if err := registry.Register(durations); err != nil {
		return nil, err
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, span := otel.Tracer(tracerName).Start(r.Context(), r.Method, trace.WithSpanKind(trace.SpanKindServer))
			defer span.End()
			started, recorder := time.Now(), middleware.NewWrapResponseWriter(w, r.ProtoMajor)

			next.ServeHTTP(recorder, r.WithContext(ctx))

			route, status := routeOf(r), statusOf(recorder)
			durations.WithLabelValues(methodOf(r), route, strconv.Itoa(status)).Observe(time.Since(started).Seconds())
			span.SetName(r.Method + " " + route)
			span.SetAttributes(attribute.String("http.route", route), attribute.Int("http.response.status_code", status))
			if status >= http.StatusInternalServerError {
				span.SetStatus(codes.Error, "")
			}
		})
	}, nil
}

func routeOf(r *http.Request) string {
	if routing := chi.RouteContext(r.Context()); routing != nil && routing.RoutePattern() != "" && routing.RoutePattern() != "/*" {
		return routing.RoutePattern()
	}
	return unmatchedRoute
}

// methodOf keeps invented methods from creating new series.
func methodOf(r *http.Request) string {
	switch r.Method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return r.Method
	default:
		return "other"
	}
}

func statusOf(w middleware.WrapResponseWriter) int {
	if w.Status() == 0 {
		return http.StatusOK
	}
	return w.Status()
}
