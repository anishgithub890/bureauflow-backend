package telemetry

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"bureauflow/internal/platform/httpserver"
)

const endpointVariable = "OTEL_EXPORTER_OTLP_ENDPOINT"

// StartTracing sends traces to the address in OTEL_EXPORTER_OTLP_ENDPOINT. Without one,
// nothing is recorded. The returned function sends what is left and stops.
func StartTracing(ctx context.Context, service string) (stop func(context.Context) error, err error) {
	if os.Getenv(endpointVariable) == "" {
		return func(context.Context) error { return nil }, nil
	}
	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("start tracing: %w", err)
	}
	provider := NewTracerProvider(service, sdktrace.WithBatcher(exporter))
	otel.SetTracerProvider(provider)
	return provider.Shutdown, nil
}

// NewTracerProvider records requests only. The worker's polling would drown them.
func NewTracerProvider(service string, options ...sdktrace.TracerProviderOption) *sdktrace.TracerProvider {
	return sdktrace.NewTracerProvider(append([]sdktrace.TracerProviderOption{
		sdktrace.WithResource(resource.NewSchemaless(attribute.String("service.name", service))),
		sdktrace.WithIDGenerator(requestIDs{}),
		sdktrace.WithSampler(sdktrace.ParentBased(onlyRequests{})),
	}, options...)...)
}

// requestIDs gives a trace the ID that the response, the logs and the audit log already
// show, so that each leads to the other.
type requestIDs struct{}

func (g requestIDs) NewIDs(ctx context.Context) (trace.TraceID, trace.SpanID) {
	id, err := trace.TraceIDFromHex(httpserver.TraceID(ctx))
	if err != nil {
		_, _ = rand.Read(id[:]) // never fails
	}
	return id, g.NewSpanID(ctx, id)
}

func (requestIDs) NewSpanID(context.Context, trace.TraceID) (id trace.SpanID) {
	_, _ = rand.Read(id[:])
	return id
}

type onlyRequests struct{}

func (onlyRequests) ShouldSample(p sdktrace.SamplingParameters) sdktrace.SamplingResult {
	if p.Kind == trace.SpanKindServer {
		return sdktrace.SamplingResult{Decision: sdktrace.RecordAndSample}
	}
	return sdktrace.SamplingResult{Decision: sdktrace.Drop}
}

func (onlyRequests) Description() string { return "only requests" }
