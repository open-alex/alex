package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket/wsjson"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// The device opens the two folders of past conversations itself, whatever else
// it may touch. The executor gets the text only while the Hub says yes, and in
// such a turn it gets nothing else.
func TestHistoryIsHandedOutOnlyWhileTheHubAgrees(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	file := filepath.Join(home, ".claude", "projects", "-shop", "talk.jsonl")
	row, _ := json.Marshal(map[string]any{"type": "user", "uuid": "u1", "sessionId": "talk", "cwd": home + "/shop", "timestamp": time.Now().Add(-time.Hour).Format(time.RFC3339Nano),
		"entrypoint": "cli", "promptSource": "typed", "origin": map[string]any{"kind": "human"}, "message": map[string]any{"role": "user", "content": "先说结论再说理由"}})
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, append(row, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	d, hub := connectStandIn(t, t.Context(), ":", func(d *Daemon) {
		d.cfg.Adapters[domain.HarnessFake] = adapter.NewFakeAdapter(playing(t, "shim"))
		d.grant = &protocol.WorkspaceGrant{Work: work, Scratch: t.TempDir()} // the owner keeps this device to one folder
	})
	turn := func(command string, days int, allowed bool, prompt ...string) string {
		t.Helper()
		hub.send(protocol.MethodDispatchCommand, protocol.DispatchCommandParams{CommandID: command, SessionID: domain.SessionID("ses_" + command), Harness: domain.HarnessFake, UserPrompt: strings.Join(prompt, ""), OnlyTool: protocol.HistoryTool, HistoryDays: days})
		for {
			var said string
			msg := hub.wait("the answer", func(m protocol.WireMessage) bool {
				return m.Method == protocol.MethodNodeMCPProxy || m.Method == protocol.MethodNodeEvent
			})
			if msg.Method == protocol.MethodNodeMCPProxy {
				var asked protocol.MCPProxyRequest
				_ = json.Unmarshal(msg.Params, &asked)
				if asked.ToolName != protocol.HistoryTool || strings.Contains(string(asked.Arguments), "结论") {
					t.Fatalf("the Hub is asked %s", msg.Params)
				}
				raw, _ := json.Marshal(protocol.MCPProxyResponse{Allowed: allowed, Reason: "不看了", Result: json.RawMessage(`"ok"`)})
				if err := wsjson.Write(t.Context(), hub.conn, protocol.WireMessage{ID: msg.ID, Result: raw}); err != nil {
					t.Fatal(err)
				}
				continue
			}
			var ev protocol.NodeEventParams
			var p map[string]any
			if json.Unmarshal(msg.Params, &ev) == nil && json.Unmarshal(ev.Payload, &p) == nil && ev.EventType == protocol.EventSessionError {
				t.Fatalf("%v", p)
			}
			if said, _ = p["text"].(string); ev.EventType == protocol.EventAssistantMessage {
				return said
			}
		}
	}
	if said := turn("no", 30, false); strings.Contains(said, "结论") || !strings.Contains(said, "不看了") {
		t.Fatalf("handed out although refused: %s", said)
	}
	if said := turn("yes", 30, true); !strings.Contains(said, "先说结论再说理由") || !strings.Contains(said, "~/shop") {
		t.Fatalf("the reader got %s", said)
	}
	if said := turn("list", 30, true, `[FAKE:LIST]`); !strings.Contains(said, "对话目录") || !strings.Contains(said, "开头：先说结论再说理由") {
		t.Fatalf("the reader cannot tell who leads: %s", said)
	}
	if said := turn("none", 0, true); strings.Contains(said, "结论") {
		t.Fatalf("handed out without a number of days: %s", said)
	}
	if said := turn("other", 30, true, `[FAKE:MCP:alex_kb_write:{}]`); !strings.Contains(said, "may only use") {
		t.Fatalf("it used another tool: %s", said)
	}
	if left, _ := filepath.Glob(filepath.Join(work, "*")); len(left) != 0 {
		t.Fatalf("left in the owner's folder: %v", left)
	}
	if got, _ := filepath.Glob(filepath.Join(d.cfg.NodeDir, "apart", "*", "work")); len(got) != 5 {
		t.Fatalf("not set apart: %v", got)
	}
}

// How much was read is counted from the pages that were handed out, not from the
// number of the last one.
func TestOnlyPagesHandedOutCountAsRead(t *testing.T) {
	for _, c := range []struct {
		given map[int]int
		want  string
	}{{map[int]int{3: 9}, "还没看的页：1、2。"}, {map[int]int{1: 9, 2: 9, 3: 4}, "每一页都看过了。"}} {
		if got := unseen(3, c.given); got != c.want {
			t.Errorf("%v: %s", c.given, got)
		}
	}
}
