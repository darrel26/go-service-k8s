package lib

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/trace"
)

const instrumentationName = "github.com/darrel26/go-service-k8s"

type Log struct {
	Instrumentation string
	Level           string
	Otel            OtelLog
}

type OtelLog struct {
	Enabled bool
}

// levelVar is shared by every handler so the level can change at runtime.
var levelVar = new(slog.LevelVar)

// InitLog sets the default slog logger. Each record goes to two places:
//   - stderr as JSON, with trace_id and span_id when the context has a span.
//   - the OTLP log exporter, configured by the standard OTEL_EXPORTER_OTLP_*
//     environment variables.
//
// The returned LogServer runs under the grace app, which flushes the exporter
// on shutdown.
func InitLog(ctx context.Context, opt Log) (*LogServer, error) {
	level, err := parseLevel(opt.Level)
	if err != nil {
		return nil, err
	}
	levelVar.Set(level)

	exporter, err := otlploggrpc.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("create otlp log exporter: %w", err)
	}

	res, err := resource.New(ctx,
		resource.WithFromEnv(),
		resource.WithTelemetrySDK(),
	)
	if err != nil {
		return nil, fmt.Errorf("create log resource: %w", err)
	}

	lp := sdklog.NewLoggerProvider(
		sdklog.WithProcessor(sdklog.NewBatchProcessor(exporter)),
		sdklog.WithResource(res),
	)

	stderr := traceHandler{
		Handler: slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{
			AddSource: true,
			Level:     levelVar,
		}),
	}

	if !opt.Otel.Enabled {
		slog.SetDefault(slog.New(stderr))
		return &LogServer{lp: lp, stop: make(chan struct{})}, nil
	}

	otelHandler := otelslog.NewHandler(opt.Instrumentation,
		otelslog.WithLoggerProvider(lp),
	)

	slog.SetDefault(slog.New(fanout{
		handlers: []slog.Handler{stderr, otelHandler},
	}))

	return &LogServer{lp: lp, stop: make(chan struct{})}, nil
}

// LogServer runs the log exporter under the grace app. Start blocks until
// Shutdown is called, so grace does not treat the logger as stopped early.
type LogServer struct {
	lp   *sdklog.LoggerProvider
	stop chan struct{}
	once sync.Once
}

func (l *LogServer) Name() string {
	return "log"
}

// Start blocks until Shutdown is called. It always returns nil.
func (l *LogServer) Start() error {
	<-l.stop
	return nil
}

// Shutdown flushes buffered log records and stops the exporter.
func (l *LogServer) Shutdown(ctx context.Context) error {
	l.once.Do(func() { close(l.stop) })
	return l.lp.Shutdown(ctx)
}

func parseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("unknown log level %q", s)
	}
}

// traceHandler adds trace_id and span_id to records logged with a context
// that carries a valid span. The OTel bridge already sets these on exported
// records, so this only affects the stderr output.
type traceHandler struct {
	slog.Handler
}

func (h traceHandler) Handle(ctx context.Context, r slog.Record) error {
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		r.AddAttrs(
			slog.String("trace_id", sc.TraceID().String()),
			slog.String("span_id", sc.SpanID().String()),
		)
	}
	if path, ok := GetFromContext[string](ctx, ContextKeyPath); ok {
		r.AddAttrs(slog.String("path", path))
	}
	return h.Handler.Handle(ctx, r)
}

func (h traceHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return traceHandler{Handler: h.Handler.WithAttrs(attrs)}
}

func (h traceHandler) WithGroup(name string) slog.Handler {
	return traceHandler{Handler: h.Handler.WithGroup(name)}
}

// fanout sends each record to every handler that is enabled for its level.
type fanout struct {
	handlers []slog.Handler
}

func (f fanout) Enabled(ctx context.Context, level slog.Level) bool {
	if level < levelVar.Level() {
		return false
	}
	for _, h := range f.handlers {
		if h.Enabled(ctx, level) {
			return true
		}
	}
	return false
}

func (f fanout) Handle(ctx context.Context, r slog.Record) error {
	var firstErr error
	for _, h := range f.handlers {
		if !h.Enabled(ctx, r.Level) {
			continue
		}
		if err := h.Handle(ctx, r.Clone()); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (f fanout) WithAttrs(attrs []slog.Attr) slog.Handler {
	hs := make([]slog.Handler, len(f.handlers))
	for i, h := range f.handlers {
		hs[i] = h.WithAttrs(attrs)
	}
	return fanout{handlers: hs}
}

func (f fanout) WithGroup(name string) slog.Handler {
	hs := make([]slog.Handler, len(f.handlers))
	for i, h := range f.handlers {
		hs[i] = h.WithGroup(name)
	}
	return fanout{handlers: hs}
}
