package driver

import (
	"io"
	"os"
	"path/filepath"

	"github.com/open-alex/alex/internal/domain"
	"strings"
	"testing"
)

type usageSink struct{ io.Writer }

func (usageSink) Close() error { return nil }

func TestACPRepeatedUsageSnapshots(t *testing.T) {
	t.Parallel()
	stream := `{"jsonrpc":"2.0","id":1,"result":{}}
{"jsonrpc":"2.0","id":2,"result":{"sessionId":"fixture"}}
{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"usage_update","inputTokens":80,"outputTokens":10}}}
{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"usage_update","inputTokens":80,"outputTokens":10}}}
{"jsonrpc":"2.0","id":3,"result":{"usage":{"inputTokens":100,"outputTokens":15}}}
`
	var in, out int64
	var cost float64
	err := runACPSession(t.Context(), &acpRunState{stdin: usageSink{io.Discard}}, strings.NewReader(stream), RunSpec{Prompt: "check"}, PermissionReadOnly, func(e Event) {
		in += e.TokensIn
		out += e.TokensOut
		cost += e.CostUSD
	})
	if err != nil || in != 100 || out != 15 || cost != EstimateTokenCostUSD("acp", "", 100, 15) {
		t.Fatal(err, in, out, cost)
	}
}

func TestCodexProtocolProbe(t *testing.T) {
	t.Parallel()
	for _, v := range []string{"0.174.0", "0.175.0"} {
		dir := t.TempDir()
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 'codex-cli " + v + "'; exit; fi\n" + `echo '{"type":"thread.started","thread_id":"sample"}'
echo '{"type":"turn.completed","usage":{"input_tokens":1100,"cached_input_tokens":800,"cache_write_input_tokens":0,"output_tokens":31}}'
`
		if err := root.WriteFile("fixture", []byte(script), 0700); err != nil {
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
		if protocol == "" || (protocol == domain.CodexCumulativeProtocol) != (v == "0.174.0") {
			t.Fatal(v, protocol)
		}
	}
}
