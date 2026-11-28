package server

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/sdk/trace"
)

// InitTracer sets up the global TracerProvider that exports spans over OTLP
// gRPC, plus the W3C propagators. The exporter reads its endpoint and TLS
// settings from the standard OTEL_EXPORTER_OTLP_* environment variables.
func InitTracer(ctx context.Context) (*trace.TracerProvider, error) {
	exporter, err := otlptracegrpc.New(ctx)
	if err != nil {
		return nil, err
	}

	res, err := resource.New(ctx,
		resource.WithFromEnv(),
		resource.WithTelemetrySDK(),
	)
	if err != nil {
		return nil, err
	}

	tp := trace.NewTracerProvider(
		trace.WithBatcher(exporter),
		trace.WithResource(res),
	)

	otel.SetTracerProvider(tp)
	// Extract incoming traceparent/baggage headers and inject them into outgoing requests.
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	return tp, nil
}

// TracerServer runs a TracerProvider under the grace app. Start blocks until
// Shutdown is called, so grace does not treat the tracer as stopped early.
// Shutdown flushes buffered spans and stops the exporter.
type TracerServer struct {
	tp   *trace.TracerProvider
	stop chan struct{}
	once sync.Once
}

// NewTracerServer wraps tp so it can be passed to grace.New.
func NewTracerServer(tp *trace.TracerProvider) *TracerServer {
	return &TracerServer{tp: tp, stop: make(chan struct{})}
}

func (t *TracerServer) Name() string {
	return "otel"
}

// Start blocks until Shutdown is called. It always returns nil.
func (t *TracerServer) Start() error {
	<-t.stop
	return nil
}

func (t *TracerServer) Shutdown(ctx context.Context) error {
	t.once.Do(func() { close(t.stop) })
	return t.tp.Shutdown(ctx)
}
