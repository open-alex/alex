package driver

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

type usageSink struct{ io.Writer }

func (usageSink) Close() error { return nil }

func TestACPRepeatedUsageSnapshotsAndL0AndCache(t *testing.T) {
	t.Parallel()
	stream := `{"jsonrpc":"2.0","id":1,"result":{}}
{"jsonrpc":"2.0","id":2,"result":{"sessionId":"fixture"}}
{"jsonrpc":"2.0","id":3,"result":{}}
{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"usage_update","inputTokens":80,"outputTokens":10}}}
{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"usage_update","inputTokens":80,"outputTokens":10}}}
{"jsonrpc":"2.0","id":4,"result":{"usage":{"inputTokens":100,"cacheReadInputTokens":60,"cacheCreationInputTokens":10,"outputTokens":15}}}
`
	var sent bytes.Buffer
	var in, out int64
	var read, write *int64
	var cost float64
	var costSource string
	err := runACPSession(t.Context(), &acpRunState{stdin: usageSink{&sent}}, strings.NewReader(stream), RunSpec{
		Prompt:                "check",
		Model:                 "claude-sonnet-4-6",
		StaticContextMarkdown: "# L0 Static Mask Rules\nAlways answer in Chinese.",
	}, PermissionReadOnly, func(e Event) {
		in += e.TokensIn
		out += e.TokensOut
		cost += e.CostUSD
		if e.Terminal {
			read = e.CacheReadTokens
			write = e.CacheWriteTokens
			costSource = e.CostSource
		}
	})
	wantCost, priced := domain.TryEstimateTokenCostUSDWithCache("acp", "claude-sonnet-4-6", 30, 60, 10, 15)
	if !priced {
		t.Fatal("expected claude-sonnet-4-6 to be priced")
	}
	if err != nil || in != 100 || out != 15 || read == nil || *read != 60 || write == nil || *write != 10 || cost != wantCost || costSource != domain.CostSourceEstimated {
		t.Fatalf("unexpected acp result: err=%v in=%d out=%d read=%v write=%v cost=%v want=%v src=%q", err, in, out, read, write, cost, wantCost, costSource)
	}
	if !strings.Contains(sent.String(), "L0 Static Mask Rules") {
		t.Fatalf("expected ACP prompt to include StaticContextMarkdown, sent=%s", sent.String())
	}

	// Unknown model on ACP must not fabricate a quote.
	var unknownCost float64
	var unknownSrc string
	err = runACPSession(t.Context(), &acpRunState{stdin: usageSink{io.Discard}}, strings.NewReader(stream), RunSpec{
		Prompt: "check",
		Model:  "my-custom-local-llm",
	}, PermissionReadOnly, func(e Event) {
		if e.Terminal {
			unknownCost = e.CostUSD
			unknownSrc = e.CostSource
		}
	})
	if err != nil || unknownCost != 0 || unknownSrc != domain.CostSourceUnknown {
		t.Fatalf("expected unpriced model to report cost=0 source=unknown, got err=%v cost=%v src=%q", err, unknownCost, unknownSrc)
	}
}

func TestCodexProtocolProbeAndAutoReprobeOnUpgrade(t *testing.T) {
	t.Parallel()
	cases := []struct {
		version  string
		verified bool
	}{
		{"0.173.9", false},
		{"0.174.0", true},
		{"0.174.9", true},
		{"0.175.0", false},
		{"0.177.2", false},
		{"0.200.0", false},
		{"1.0.0", false},
	}
	for _, tc := range cases {
		t.Run(tc.version, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 'codex-cli " + tc.version + "'; exit; fi\n" +
				`echo '{"type":"thread.started","thread_id":"sample"}'
echo '{"type":"turn.completed","usage":{"input_tokens":1100,"cached_input_tokens":800,"cache_write_input_tokens":0,"output_tokens":31}}'
`
			if err := root.WriteFile("fixture", []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := root.Close(); err != nil {
				t.Fatal(err)
			}
			d := NewCodexDriver(InstanceProfile{ID: "c", Binary: filepath.Join(dir, "fixture")}, nil)
			if _, err := d.Probe(t.Context()); err != nil {
				t.Fatal(err)
			}
			h, err := d.Start(t.Context(), RunSpec{RunID: "test", Workdir: dir, Prompt: "OK"})
			if err != nil {
				t.Fatal(err)
			}
			var protocol string
			for e := range h.Events() {
				if e.Terminal {
					protocol = e.UsageProtocol
				}
			}
			want := "codex-unknown"
			if tc.verified {
				want = domain.CodexCumulativeProtocol
			}
			if protocol != want {
				t.Fatalf("version %s: got protocol=%q want %q", tc.version, protocol, want)
			}
		})
	}

	// Upgrading the binary in place must invalidate cached probe info and re-probe automatically.
	dir := t.TempDir()
	bin := filepath.Join(dir, "codex-bin")
	writeFixture := func(ver string) {
		script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 'codex-cli " + ver + "'; exit; fi\n" +
			`echo '{"type":"turn.completed","usage":{"input_tokens":500,"cached_input_tokens":100,"output_tokens":10}}'
`
		if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		future := time.Now().Add(2 * time.Second)
		if ver == "0.174.0" {
			_ = os.Chtimes(bin, future, future)
		}
	}
	writeFixture("0.200.0")
	d := NewCodexDriver(InstanceProfile{ID: "c", Binary: bin}, nil)
	runOnce := func(id string) string {
		h, err := d.Start(t.Context(), RunSpec{RunID: id, Workdir: dir, Prompt: "OK"})
		if err != nil {
			t.Fatal(err)
		}
		var proto string
		for e := range h.Events() {
			if e.Terminal {
				proto = e.UsageProtocol
			}
		}
		return proto
	}
	if p := runOnce("r1"); p != "codex-unknown" {
		t.Fatalf("before upgrade: got %q want codex-unknown", p)
	}
	writeFixture("0.174.0")
	if p := runOnce("r2"); p != domain.CodexCumulativeProtocol {
		t.Fatalf("after binary change: got %q want %q", p, domain.CodexCumulativeProtocol)
	}
}

func TestAGYProtocolProbeAndNilUsageAndClaudeZeroCostProtocol(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "agy-bin")
	writeAGY := func(ver, body string) {
		script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 'agy " + ver + "'; exit; fi\n" + body
		if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		future := time.Now().Add(2 * time.Second)
		_ = os.Chtimes(bin, future, future)
	}
	withUsage := `echo '{"event":"result","result":{"conversation_id":"s1","status":"SUCCESS","response":"ok","usage":{"input_tokens":100,"cache_read_tokens":50,"output_tokens":10}}}'
`
	withoutUsage := `echo '{"event":"result","result":{"conversation_id":"s1","status":"SUCCESS","response":"ok"}}'
`
	writeAGY("1.5.30", withUsage)
	d := NewAGYDriver(InstanceProfile{ID: "agy", Kind: "agy", Binary: bin}, nil)
	runOnce := func(id string) Event {
		h, err := d.Start(t.Context(), RunSpec{RunID: id, Workdir: dir, Prompt: "OK"})
		if err != nil {
			t.Fatal(err)
		}
		var term Event
		for e := range h.Events() {
			if e.Terminal {
				term = e
			}
		}
		return term
	}
	if e := runOnce("a1"); e.UsageProtocol != domain.AGYCumulativeProtocol || e.TokensIn != 150 {
		t.Fatalf("verified agy 1.5.30 mismatch: %+v", e)
	}
	writeAGY("2.0.0", withUsage)
	if e := runOnce("a2"); e.UsageProtocol != "agy-unknown" {
		t.Fatalf("unverified agy 2.0.0 expected agy-unknown, got %+v", e)
	}
	writeAGY("1.5.30", withoutUsage)
	if e := runOnce("a3"); e.UsageProtocol != "" {
		t.Fatalf("agy result without usage must leave UsageProtocol empty, got %+v", e)
	}

	// Claude zero-cost stream must still emit ClaudeStreamProtocol (never fall through to legacy-node).
	var claudeZero Event
	ParseClaudeStream(strings.NewReader(`{"type":"result","subtype":"success","session_id":"c1","result":"ok","total_cost_usd":0,"usage":{"input_tokens":10,"cache_read_input_tokens":90,"cache_creation_input_tokens":0,"output_tokens":5}}`+"\n"), func(e Event) {
		if e.Terminal {
			claudeZero = e
		}
	})
	if claudeZero.UsageProtocol != domain.ClaudeStreamProtocol || claudeZero.CostSource != domain.CostSourceEstimated || claudeZero.TokensIn != 100 {
		t.Fatalf("claude zero-cost mismatch: %+v", claudeZero)
	}
}

func TestRecordedMultiTurnWireFixtures(t *testing.T) {
	t.Parallel()

	readFixture := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatalf("read fixture %s: %v", name, err)
		}
		return b
	}

	t.Run("codex_0174_two_turns", func(t *testing.T) {
		var t1, t2 Event
		ParseCodexStream(bytes.NewReader(readFixture("codex_resume_0174_t1.ndjson")), func(e Event) {
			if e.Terminal {
				t1 = e
			}
		})
		ParseCodexStream(bytes.NewReader(readFixture("codex_resume_0174_t2.ndjson")), func(e Event) {
			if e.Terminal {
				t2 = e
			}
		})
		if t1.TokensIn != 17731 || t1.CacheReadTokens == nil || *t1.CacheReadTokens != 0 {
			t.Fatalf("codex t1 mismatch: %+v", t1)
		}
		if t2.TokensIn != 35479 || t2.CacheReadTokens == nil || *t2.CacheReadTokens != 17664 {
			t.Fatalf("codex t2 mismatch: %+v", t2)
		}
	})

	t.Run("claude_21346_two_turns", func(t *testing.T) {
		var t1, t2 Event
		ParseClaudeStream(bytes.NewReader(readFixture("claude_resume_21346_t1.ndjson")), func(e Event) {
			if e.Terminal {
				t1 = e
			}
		})
		ParseClaudeStream(bytes.NewReader(readFixture("claude_resume_21346_t2.ndjson")), func(e Event) {
			if e.Terminal {
				t2 = e
			}
		})
		if t1.UsageProtocol != domain.ClaudeStreamProtocol || t1.CostSource != domain.CostSourceReported || t1.TokensIn != 24146 || t1.CostUSD != 0.096704 {
			t.Fatalf("claude t1 mismatch: %+v", t1)
		}
		if t2.UsageProtocol != domain.ClaudeStreamProtocol || t2.TokensIn != 24812 || t2.CacheReadTokens == nil || *t2.CacheReadTokens != 23936 || t2.CostUSD != 0.1051152 {
			t.Fatalf("claude t2 mismatch: %+v", t2)
		}
	})

	t.Run("agy_1530_two_turns", func(t *testing.T) {
		var t1, t2 Event
		ParseAGYStream(bytes.NewReader(readFixture("agy_resume_1530_t1.ndjson")), func(e Event) {
			if e.Terminal {
				t1 = e
			}
		})
		ParseAGYStream(bytes.NewReader(readFixture("agy_resume_1530_t2.ndjson")), func(e Event) {
			if e.Terminal {
				t2 = e
			}
		})
		if t1.UsageProtocol != domain.AGYCumulativeProtocol || t1.TokensIn != 31932 || t1.TokensOut != 244 || t1.CacheReadTokens == nil || *t1.CacheReadTokens != 0 {
			t.Fatalf("agy t1 mismatch: %+v", t1)
		}
		// T2 raw input_tokens=36657 (uncached) + cache_read_tokens=28313 => total cumulative TokensIn = 64970.
		if t2.UsageProtocol != domain.AGYCumulativeProtocol || t2.TokensIn != 64970 || t2.TokensOut != 422 || t2.CacheReadTokens == nil || *t2.CacheReadTokens != 28313 {
			t.Fatalf("agy t2 mismatch: %+v", t2)
		}
	})
}
