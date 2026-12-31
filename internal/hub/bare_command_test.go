package hub

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

func TestAStepSaysWhatWasRun(t *testing.T) {
	for raw, want := range map[string]string{
		`/bin/zsh -lc 'go test ./cmd/ledger -run Month -count=1'`: `go test ./cmd/ledger -run Month -count=1`,
		`/bin/bash -c ls`: `ls`,
		`/bin/zsh -lc "ls AGENTS.md; grep -n 'top\\|Top' cmd/{main,month_test}.go"`: `ls AGENTS.md; grep -n 'top\|Top' cmd/{main,month_test}.go`,
		`zsh -lc 'printf '"'"'\n'"'"' >> README.md'`:                                `printf '\n' >> README.md`,
		"/bin/zsh -lc \"perl -e 'my \"'$f=\"a\"; print $f'\"'\"":                    `perl -e 'my $f="a"; print $f'`,
		"/bin/zsh -lc 'a=$(wc -l < x)\necho $a'":                                    "a=$(wc -l < x)\necho $a",
		`go test ./...`:                                                             `go test ./...`,
		`/bin/zsh -lc 'ls' && rm x`:                                                 `/bin/zsh -lc 'ls' && rm x`,
		`/bin/zsh -lc 'ls' > out`:                                                   `/bin/zsh -lc 'ls' > out`,
		`/bin/zsh -lc "echo $HOME"`:                                                 `/bin/zsh -lc "echo $HOME"`,
		`/bin/zsh -lc 'cut off in the mid`:                                          `/bin/zsh -lc 'cut off in the mid`,
		`/bin/zsh script.sh -lc`:                                                    `/bin/zsh script.sh -lc`,
		`/bin/zsh -lc 'npm run dev' &`:                                              `/bin/zsh -lc 'npm run dev' &`,
		`! /bin/zsh -lc 'grep -q x y'`:                                              `! /bin/zsh -lc 'grep -q x y'`,
		`git commit -m 'run /bin/zsh -lc "x" here'`:                                 `git commit -m 'run /bin/zsh -lc "x" here'`,
	} {
		if got := feishu.BareCommand(raw); got != want {
			t.Errorf("%s\n is %s\nnot %s", raw, got, want)
		}
	}
	// A card shows all of what is to be approved, also where that begins with a shell of its own.
	const all = `bash -lc 'npm run build' && git push --force`
	if got := feishu.CleanShellCommand(`/bin/zsh -lc "` + all + `"`); got != all {
		t.Errorf("the card says %s", got)
	}
}

// An open page hears of a step while it goes on, and reads it when it is over.
func TestThePageGetsTheBareCommand(t *testing.T) {
	const wrapped, bare = `/bin/zsh -lc 'go test ./...'`, "go test ./..."
	h, cmds := ownerSite(t)
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "跑一遍测试"}, viaLocal)
	cmd := nextDispatch(t, cmds)
	news, stop := h.bus.Subscribe()
	defer stop()
	for _, kind := range []string{protocol.EventToolStarted, protocol.EventToolCompleted} {
		raw, err := json.Marshal(map[string]string{"id": "trn_1", "kind": "command", "tool": "shell", "target": wrapped, "input_preview": wrapped, "command_id": cmd.CommandID})
		if err != nil {
			t.Fatal(err)
		}
		h.handleNodeEvent(t.Context(), protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: kind, Payload: raw})
		heard := false
		for !heard {
			select {
			case ev := <-news:
				if ev.Type != kind {
					continue
				}
				heard = true
				if run := ev.Payload.(map[string]any)["tool_run"].(domain.ToolRun); run.InputPreview != bare || run.Target != bare {
					t.Errorf("%s: %+v", kind, run)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("%s was not heard", kind)
			}
		}
	}
	shown := toolRunsShown([]domain.ToolRun{{Kind: "command", Tool: "shell", Target: wrapped, InputPreview: wrapped}, {Kind: "mcp", Tool: "note", Target: "x", InputPreview: wrapped}})
	if shown[0].InputPreview != bare || shown[0].Target != bare || shown[1].InputPreview != wrapped {
		t.Fatalf("%+v", shown)
	}
}
