// Package obs provides unified structured logging (slog JSON), OpenTelemetry trace
// propagation (including W3C traceparent across Hub<->Node frames), 6-boundary
// Prometheus metrics, and local span recording with zero external dependency required.
package obs

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// Correlation holds standard structured fields attached to every log entry across boundaries.
type Correlation struct {
	TraceID   string
	Space     string
	MatterID  string
	StepID    string
	RunID     string
	NodeID    string
	HarnessID string
	GateID    string
}

type correlationKey struct{}
type loggerKey struct{}

// NewLogger creates a JSON slog.Logger writing to w with automatic secret redaction.
func NewLogger(w io.Writer, level slog.Level) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			switch a.Value.Kind() {
			case slog.KindString:
				return slog.String(a.Key, RedactString(a.Value.String()))
			case slog.KindAny:
				val := a.Value.Any()
				if err, ok := val.(error); ok && err != nil {
					return slog.String(a.Key, RedactString(err.Error()))
				}
				if s, ok := val.(fmt.Stringer); ok && s != nil {
					raw := s.String()
					if scrubbed := RedactString(raw); scrubbed != raw {
						return slog.String(a.Key, scrubbed)
					}
				}
				if val != nil {
					raw := fmt.Sprint(val)
					if scrubbed := RedactString(raw); scrubbed != raw {
						return slog.String(a.Key, scrubbed)
					}
				}
			case slog.KindBool, slog.KindDuration, slog.KindFloat64, slog.KindInt64,
				slog.KindTime, slog.KindUint64, slog.KindGroup, slog.KindLogValuer:
			}
			return a
		},
	}))
}

// WithLogger attaches a base slog.Logger to ctx.
func WithLogger(ctx context.Context, l *slog.Logger) context.Context {
	return context.WithValue(ctx, loggerKey{}, l)
}

// WithCorrelation merges non-empty correlation fields into ctx.
func WithCorrelation(ctx context.Context, c Correlation) context.Context {
	cur := GetCorrelation(ctx)
	if c.TraceID != "" {
		cur.TraceID = c.TraceID
	}
	if c.Space != "" {
		cur.Space = c.Space
	}
	if c.MatterID != "" {
		cur.MatterID = c.MatterID
	}
	if c.StepID != "" {
		cur.StepID = c.StepID
	}
	if c.RunID != "" {
		cur.RunID = c.RunID
	}
	if c.NodeID != "" {
		cur.NodeID = c.NodeID
	}
	if c.HarnessID != "" {
		cur.HarnessID = c.HarnessID
	}
	if c.GateID != "" {
		cur.GateID = c.GateID
	}
	return context.WithValue(ctx, correlationKey{}, cur)
}

// GetCorrelation extracts correlation fields from ctx, automatically filling TraceID from
// any active OpenTelemetry span if not explicitly set.
func GetCorrelation(ctx context.Context) Correlation {
	var cur Correlation
	if v, ok := ctx.Value(correlationKey{}).(Correlation); ok {
		cur = v
	}
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() && cur.TraceID == "" {
		cur.TraceID = sc.TraceID().String()
	}
	return cur
}

// Logger returns a slog.Logger enriched with all non-empty correlation fields from ctx.
func Logger(ctx context.Context) *slog.Logger {
	base := slog.Default()
	if l, ok := ctx.Value(loggerKey{}).(*slog.Logger); ok && l != nil {
		base = l
	}
	c := GetCorrelation(ctx)
	attrs := make([]any, 0, 16)
	if c.TraceID != "" {
		attrs = append(attrs, "trace_id", c.TraceID)
	}
	if c.Space != "" {
		attrs = append(attrs, "space", c.Space)
	}
	if c.MatterID != "" {
		attrs = append(attrs, "matter_id", c.MatterID)
	}
	if c.StepID != "" {
		attrs = append(attrs, "step_id", c.StepID)
	}
	if c.RunID != "" {
		attrs = append(attrs, "run_id", c.RunID)
	}
	if c.NodeID != "" {
		attrs = append(attrs, "node_id", c.NodeID)
	}
	if c.HarnessID != "" {
		attrs = append(attrs, "harness_id", c.HarnessID)
	}
	if c.GateID != "" {
		attrs = append(attrs, "gate_id", c.GateID)
	}
	if len(attrs) == 0 {
		return base
	}
	return base.With(attrs...)
}

// InjectTraceparent serializes the active W3C traceparent header for Hub<->Node frames.
func InjectTraceparent(ctx context.Context) string {
	carrier := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, carrier)
	return carrier.Get("traceparent")
}

// ExtractTraceparent restores a remote W3C traceparent into ctx and sets correlation TraceID.
func ExtractTraceparent(ctx context.Context, traceparent string) context.Context {
	if traceparent == "" {
		return ctx
	}
	carrier := propagation.MapCarrier{"traceparent": traceparent}
	ctx = propagation.TraceContext{}.Extract(ctx, carrier)
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		ctx = WithCorrelation(ctx, Correlation{TraceID: sc.TraceID().String()})
	}
	return ctx
}

// RingSpanExporter retains the most recent N spans in memory for local diagnostics
// when no external OTLP collector is configured.
type RingSpanExporter struct {
	mu    sync.Mutex // guards spans and cap
	spans []sdktrace.ReadOnlySpan
	cap   int
}

// NewRingSpanExporter creates an in-memory bounded span exporter.
func NewRingSpanExporter(capacity int) *RingSpanExporter {
	if capacity <= 0 {
		capacity = 512
	}
	return &RingSpanExporter{
		spans: make([]sdktrace.ReadOnlySpan, 0, capacity),
		cap:   capacity,
	}
}

// ExportSpans records completed spans into the bounded ring buffer.
func (e *RingSpanExporter) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, s := range spans {
		if len(e.spans) >= e.cap {
			copy(e.spans, e.spans[1:])
			e.spans[len(e.spans)-1] = s
		} else {
			e.spans = append(e.spans, s)
		}
	}
	return nil
}

// Shutdown implements sdktrace.SpanExporter.
func (e *RingSpanExporter) Shutdown(context.Context) error { return nil }

// Snapshot returns a copy of currently retained spans.
func (e *RingSpanExporter) Snapshot() []sdktrace.ReadOnlySpan {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]sdktrace.ReadOnlySpan, len(e.spans))
	copy(out, e.spans)
	return out
}

// TracerBundle groups a TracerProvider and local RingSpanExporter.
type TracerBundle struct {
	Provider *sdktrace.TracerProvider
	Ring     *RingSpanExporter
}

// NewLocalTracer initializes a zero-dependency OpenTelemetry TracerProvider with local retention.
func NewLocalTracer(capacity int) *TracerBundle {
	ring := NewRingSpanExporter(capacity)
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(ring),
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
	)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	return &TracerBundle{
		Provider: tp,
		Ring:     ring,
	}
}

// Tracer returns a named tracer from the bundle.
func (b *TracerBundle) Tracer(name string) trace.Tracer {
	return b.Provider.Tracer(name)
}
