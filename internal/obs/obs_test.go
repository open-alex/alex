package obs_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/obs"
)

func TestTraceparentPropagationAndLoggerCorrelation(t *testing.T) {
	t.Parallel()
	tb := obs.NewLocalTracer(32)
	defer func() { _ = tb.Provider.Shutdown(context.Background()) }()

	var buf bytes.Buffer
	ctx := obs.WithLogger(context.Background(), obs.NewLogger(&buf, slog.LevelDebug))
	ctx, span := tb.Tracer("hub").Start(ctx, "dispatch_run")
	tp := obs.InjectTraceparent(ctx)
	if tp == "" {
		t.Fatal("expected non-empty W3C traceparent")
	}
	span.End()

	// Simulate Node side extracting traceparent from Protobuf frame header.
	nodeCtx := obs.WithLogger(context.Background(), obs.NewLogger(&buf, slog.LevelDebug))
	nodeCtx = obs.ExtractTraceparent(nodeCtx, tp)
	nodeCtx = obs.WithCorrelation(nodeCtx, obs.Correlation{
		MatterID: "m-1",
		RunID:    "r-1",
		NodeID:   "n-1",
	})
	obs.Logger(nodeCtx).Info("run started")

	logOut := buf.String()
	wantTraceID := span.SpanContext().TraceID().String()
	for _, needle := range []string{wantTraceID, `"matter_id":"m-1"`, `"run_id":"r-1"`, `"node_id":"n-1"`} {
		if !strings.Contains(logOut, needle) {
			t.Fatalf("expected log %q to contain %q", logOut, needle)
		}
	}
	if len(tb.Ring.Snapshot()) != 1 {
		t.Fatalf("expected 1 recorded span, got %d", len(tb.Ring.Snapshot()))
	}
}

func TestPrometheusSixBoundaryMetrics(t *testing.T) {
	t.Parallel()
	m := obs.NewMetrics()
	m.FSMTransitions.WithLabelValues("run", "queued", "dispatching", "ok").Inc()
	m.OutboxDeadLetters.Inc()
	m.NodeOnline.WithLabelValues("node-1").Set(1)
	m.HarnessHandoffs.WithLabelValues("claude", "codex", "quota").Inc()
	m.SecurityDenials.WithLabelValues("external_safe_violation").Inc()
	m.SQLiteBusy.Inc()

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/metrics", http.NoBody)
	m.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	for _, metricName := range []string{
		"alex_fsm_transitions_total",
		"alex_outbox_dead_letters_total",
		"alex_node_online",
		"alex_harness_handoffs_total",
		"alex_security_denials_total",
		"alex_sqlite_busy_total",
	} {
		if !strings.Contains(body, metricName) {
			t.Fatalf("expected /metrics output to include %q", metricName)
		}
	}
}
