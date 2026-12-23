package adapter

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

func TestFakeAdapterScriptedModes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	fa := NewFakeAdapter("")

	// 1. Rate limit mode
	if err := fa.StartOrResume(ctx, protocol.AdapterStartRequest{
		SessionID:  "ses_rl",
		Harness:    domain.HarnessFake,
		UserPrompt: "test [FAKE:429]",
	}); err != nil {
		t.Fatal(err)
	}
	var gotRL bool
	for range 5 {
		select {
		case ev := <-fa.Events():
			if ev.SessionID == "ses_rl" && ev.Kind == "error" && ev.ErrorClass == domain.ErrRateLimit {
				gotRL = true
			}
		case <-time.After(time.Second):
		}
		if gotRL {
			break
		}
	}
	if !gotRL {
		t.Fatal("expected ErrRateLimit event")
	}

	// 2. Approval mode
	if err := fa.StartOrResume(ctx, protocol.AdapterStartRequest{
		SessionID:  "ses_ap",
		Harness:    domain.HarnessFake,
		UserPrompt: "run push [FAKE:APPROVAL]",
	}); err != nil {
		t.Fatal(err)
	}
	var aprID domain.ApprovalID
	for aprID == "" {
		ev := <-fa.Events()
		if ev.SessionID == "ses_ap" && ev.Kind == "approval" {
			aprID = ev.ApprovalID
		}
	}
	if err := fa.ResolveApproval(ctx, "ses_ap", aprID, true); err != nil {
		t.Fatal(err)
	}
	var completed bool
	for !completed {
		ev := <-fa.Events()
		if ev.SessionID == "ses_ap" && ev.Kind == "completed" {
			completed = true
		}
	}

	// 3. Interrupt slow mode
	if err := fa.StartOrResume(ctx, protocol.AdapterStartRequest{
		SessionID:  "ses_sl",
		Harness:    domain.HarnessFake,
		UserPrompt: "slow [FAKE:SLOW]",
	}); err != nil {
		t.Fatal(err)
	}
	for {
		ev := <-fa.Events()
		if ev.SessionID == "ses_sl" && ev.Kind == "started" {
			break
		}
	}
	if err := fa.Interrupt(ctx, "ses_sl"); err != nil {
		t.Fatal(err)
	}
	if ev := <-fa.Events(); ev.Kind != "error" || ev.ErrorClass != domain.ErrProtocol {
		t.Fatalf("expected an error after Interrupt, got %+v", ev)
	}

	// 4. A native session remembers earlier prompts only when it is resumed
	recall := func(sid domain.SessionID, resume string) string {
		if err := fa.StartOrResume(ctx, protocol.AdapterStartRequest{SessionID: sid, ResumeRef: resume, UserPrompt: "问 [FAKE:RECALL]"}); err != nil {
			t.Fatal(err)
		}
		for {
			if ev := <-fa.Events(); ev.SessionID == sid && ev.Kind == "message" {
				return ev.Text
			}
		}
	}
	if got := recall("ses_again", "fake_ses_sl"); !strings.Contains(got, "slow") {
		t.Fatalf("resumed session forgot: %s", got)
	}
	if got := recall("ses_fresh", ""); strings.Contains(got, "slow") {
		t.Fatalf("fresh session remembered: %s", got)
	}
}

func TestParseAgyStreamLine(t *testing.T) {
	ev, done, isErr, _, _ := ParseAgyStreamLine("ses_1", "gemini-4-neon-low", `{"event":"init","conversation_id":"conv-123"}`)
	if ev == nil || ev.Kind != "started" || ev.CLISessionID != "conv-123" || !strings.Contains(ev.CLIResumeCmd, "agy --resume conv-123") || done || isErr {
		t.Fatalf("unexpected init parse: ev=%+v done=%v isErr=%v", ev, done, isErr)
	}
	ev, _, _, _, _ = ParseAgyStreamLine("ses_1", "gemini-4-neon-low", `{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":"HELLO_"}}`)
	if ev == nil || ev.Kind != "delta" || ev.Text != "HELLO_" {
		t.Fatalf("unexpected delta parse: %+v", ev)
	}
	ev, done, isErr, _, _ = ParseAgyStreamLine("ses_1", "gemini-4-neon-low", `{"event":"result","result":{"status":"SUCCESS","response":"HELLO_AGY\n","usage":{"input_tokens":100,"output_tokens":10,"cache_read_tokens":40}}}`)
	if ev == nil || ev.Kind != "usage" || ev.InputTokens != 100 || ev.CachedTokens != 40 || !ev.PrefixReused || !done || isErr {
		t.Fatalf("unexpected result usage parse: ev=%+v done=%v isErr=%v", ev, done, isErr)
	}
	_, done, isErr, cls, msg := ParseAgyStreamLine("ses_1", "", `{"event":"result","result":{"status":"ERROR","error":"HTTP 429 rate_limit exceeded"}}`)
	if !done || !isErr || cls != domain.ErrRateLimit || !strings.Contains(msg, "429") {
		t.Fatalf("unexpected error parse: done=%v isErr=%v cls=%s msg=%s", done, isErr, cls, msg)
	}
}

func TestClaudeAdapterStreamingDeltaEmission(t *testing.T) {
	dir := t.TempDir()
	script := dir + "/fake-claude.sh"
	body := `#!/bin/sh
echo '{"type":"system","subtype":"init","session_id":"cc-stream-1","model":"claude-opus-5-5"}'
echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"HI_"}}}'
echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"STREAM"}}}'
echo '{"type":"result","is_error":false,"result":"HI_STREAM","total_cost_usd":0.01,"usage":{"input_tokens":10,"output_tokens":2,"cache_read_input_tokens":5}}'
`
	if err := testprog.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	ca := NewClaudeAdapter(script, "")
	if err := ca.StartOrResume(t.Context(), protocol.AdapterStartRequest{
		SessionID:  "ses_cc_s",
		Harness:    domain.HarnessCC,
		CWD:        dir,
		UserPrompt: "hi",
	}); err != nil {
		t.Fatal(err)
	}
	var deltas []string
	var msgText string
	var gotUsage, gotDone bool
	for !gotDone {
		select {
		case ev := <-ca.Events():
			switch ev.Kind {
			case "delta":
				deltas = append(deltas, ev.Text)
			case "message":
				msgText = ev.Text
			case "usage":
				gotUsage = ev.PrefixReused && ev.CachedTokens == 5
			case "completed":
				gotDone = true
			case "error":
				t.Fatalf("unexpected error: %s %s", ev.ErrorClass, ev.ErrorMessage)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timeout waiting for claude streaming events")
		}
	}
	if strings.Join(deltas, "") != "HI_STREAM" || len(deltas) != 2 {
		t.Fatalf("expected 2 deltas summing to HI_STREAM, got %v", deltas)
	}
	if msgText != "HI_STREAM" || !gotUsage {
		t.Fatalf("unexpected message=%q gotUsage=%v", msgText, gotUsage)
	}
}

func TestCodexTokenUsageLastAndDeltaDedup(t *testing.T) {
	// Case 1: prefers "last" and deduplicates identical "total" snapshots.
	cs := &codexSession{}
	step1 := map[string]any{
		"last":  map[string]any{"inputTokens": float64(12000), "cachedInputTokens": float64(8000), "cacheWriteInputTokens": float64(0), "outputTokens": float64(300)},
		"total": map[string]any{"inputTokens": float64(12000), "cachedInputTokens": float64(8000), "cacheWriteInputTokens": float64(0), "outputTokens": float64(300)},
	}
	in, cached, cw, out, emit := computeCodexUsageDelta(cs, step1)
	if !emit || in != 12000 || cached != 8000 || cw != 0 || out != 300 {
		t.Fatalf("step1 mismatch: in=%d cached=%d cw=%d out=%d emit=%v", in, cached, cw, out, emit)
	}

	// Duplicate snapshot with identical total is suppressed.
	if _, _, _, _, emit := computeCodexUsageDelta(cs, step1); emit {
		t.Fatal("expected duplicate total snapshot to be skipped")
	}

	step2 := map[string]any{
		"last":  map[string]any{"inputTokens": float64(15000), "cachedInputTokens": float64(11000), "cacheWriteInputTokens": float64(100), "outputTokens": float64(450)},
		"total": map[string]any{"inputTokens": float64(27000), "cachedInputTokens": float64(19000), "cacheWriteInputTokens": float64(100), "outputTokens": float64(750)},
	}
	in, cached, cw, out, emit = computeCodexUsageDelta(cs, step2)
	if !emit || in != 15000 || cached != 11000 || cw != 100 || out != 450 {
		t.Fatalf("step2 mismatch: in=%d cached=%d cw=%d out=%d emit=%v", in, cached, cw, out, emit)
	}

	step3 := map[string]any{
		"last":  map[string]any{"inputTokens": float64(9000), "cachedInputTokens": float64(7000), "cacheWriteInputTokens": float64(0), "outputTokens": float64(200)},
		"total": map[string]any{"inputTokens": float64(36000), "cachedInputTokens": float64(26000), "cacheWriteInputTokens": float64(100), "outputTokens": float64(950)},
	}
	in, cached, cw, out, emit = computeCodexUsageDelta(cs, step3)
	if !emit || in != 9000 || cached != 7000 || cw != 0 || out != 200 {
		t.Fatalf("step3 mismatch: in=%d cached=%d cw=%d out=%d emit=%v", in, cached, cw, out, emit)
	}

	// Case 2: fallback when "last" is absent emits incremental delta, handling reset cleanly.
	cs2 := &codexSession{}
	in, cached, _, out, emit = computeCodexUsageDelta(cs2, map[string]any{
		"total": map[string]any{"inputTokens": float64(1000), "cachedInputTokens": float64(400), "outputTokens": float64(100)},
	})
	if !emit || in != 1000 || cached != 400 || out != 100 {
		t.Fatalf("delta1 mismatch: in=%d cached=%d out=%d emit=%v", in, cached, out, emit)
	}
	in, cached, _, out, emit = computeCodexUsageDelta(cs2, map[string]any{
		"total": map[string]any{"inputTokens": float64(1600), "cachedInputTokens": float64(900), "outputTokens": float64(250)},
	})
	if !emit || in != 600 || cached != 500 || out != 150 {
		t.Fatalf("delta2 mismatch: in=%d cached=%d out=%d emit=%v", in, cached, out, emit)
	}
	// Reset/compaction (total < prev) emits new total directly.
	in, cached, _, out, emit = computeCodexUsageDelta(cs2, map[string]any{
		"total": map[string]any{"inputTokens": float64(500), "cachedInputTokens": float64(100), "outputTokens": float64(50)},
	})
	if !emit || in != 500 || cached != 100 || out != 50 {
		t.Fatalf("reset mismatch: in=%d cached=%d out=%d emit=%v", in, cached, out, emit)
	}
}
