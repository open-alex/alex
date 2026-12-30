package adapter

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// Trimmed recordings from codex-cli 0.180.0 and Claude Code 2.1.358.
// In particular the activity's own item/completed does not end the helper.
func TestReplayAgentBranches(t *testing.T) {
	for _, file := range []string{"codex/agents", "claude/agents", "claude/workflow"} {
		t.Run(file, func(t *testing.T) {
			bin := writeReplayScript(t, replayFixturePath(t, file+".ndjson"))
			var a protocol.HarnessAdapter
			if strings.HasPrefix(file, "codex") {
				a = NewCodexAdapter(bin, "")
			} else {
				a = NewClaudeAdapter(bin, "")
			}
			closeAfter(t, a)
			if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "ses", Harness: a.Kind(), CWD: t.TempDir(), UserPrompt: "test"}); err != nil {
				t.Fatal(err)
			}
			steps := map[string]protocol.AdapterEvent{}
			var answer string
			for done := false; !done; {
				select {
				case ev := <-a.Events():
					switch ev.Kind {
					case "tool_started", "tool_completed":
						if ev.Scope.Agent == "" || ev.ToolName == "helper_agent" && ev.ToolTarget == "/root" {
							t.Fatalf("unowned or reversed: %+v", ev)
						}
						if ev.ToolKind == "command" && steps[ev.Scope.Agent].ToolStatus != "running" {
							t.Fatalf("worker ended before its command: %+v", ev)
						}
						steps[ev.ToolCallID] = ev
					case "message":
						answer += ev.Text
					case "delta":
						if ev.Text != "done" {
							t.Fatalf("child leaked into answer: %q", ev.Text)
						}
					case "completed":
						done = true
					case "error":
						t.Fatal(ev.ErrorMessage)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("no end")
				}
			}
			if answer != "done" {
				t.Fatalf("answer %q", answer)
			}
			check := func(id, owner, tool, out string) {
				t.Helper()
				ev := steps[id]
				if ev.Scope.Agent != owner || ev.ToolName != tool || ev.ToolOutput != out || ev.ToolStatus != "ok" {
					t.Errorf("%s: %+v", id, ev)
				}
			}
			switch file {
			case "codex/agents":
				check("step-2", "step-1", "shell", "red")
				check("step-4", "step-1", "helper_report", "")
				check("step-5", "step-1", "helper_input", "")
				check("step-7", "step-3", "shell", "blue")
				check("step-8", "step-1", "helper_report", "red")
				check("step-11", "step-3", "helper_report", "blue")
				if steps["step-1"].Scope.Name != "/root/red" || steps["step-1"].DurationMS != 12851 {
					t.Error(steps["step-1"])
				}
			case "claude/agents":
				check("step-1", "step-1", "Agent", "red")
				check("step-3", "step-3", "Agent", "blue")
				check("step-5", "step-1", "Bash", "red")
				check("step-6", "step-3", "Bash", "blue")
			case "claude/workflow":
				const phase = "step-1/phase/1"
				const agent = "step-1/agent/1"
				check(phase, phase, "workflow_phase", "")
				check(agent, agent, "workflow_agent", "red")
				if len(steps) != 3 || steps[phase].Scope.Parent != "step-1" || steps[phase].Scope.Name != "colors" || steps[agent].Scope.Parent != phase || steps[agent].DurationMS != 936 || steps["step-1"].Scope.Name != "colors-protocol-test" || steps["step-1"].ToolStatus != "ok" {
					t.Fatalf("%+v", steps)
				}
			}
		})
	}
}

func TestAgentDirectionsAndFailure(t *testing.T) {
	steps := map[string]protocol.AdapterEvent{}
	tree := newBranches("ses", func(ev protocol.AdapterEvent) { steps[ev.ToolCallID] = ev })
	call := func(id, from, to, tool, text string) {
		tree.codexActivity(from, "main", map[string]any{"id": id, "type": "collabAgentToolCall", "receiverThreadIds": []any{to}, "tool": tool, "prompt": text}, false)
	}
	call("a", "main", "one", "spawnAgent", "read")
	call("b", "one", "two", "spawnAgent", "review")
	call("c", "two", "one", "sendMessage", "looks good")
	call("d", "one", "two", "sendInput", "verify")
	tree.codexTurn("two", "turn/completed", map[string]any{"turn": map[string]any{"status": "failed"}})
	tree.codexActivity("one", "main", map[string]any{"type": "subAgentActivity", "agentThreadId": "two", "kind": "completed"}, false)
	tree.codexTurn("one", "turn/completed", map[string]any{"turn": map[string]any{"status": "interrupted"}})
	if steps["b"].Scope.Parent != "a" || steps["b"].Scope.Task != "review" || steps["c"].ToolName != "helper_report" || steps["c"].ToolOutput != "looks good" || steps["d"].ToolName != "helper_input" || steps["d"].Scope.Agent != "b" || steps["b"].ToolStatus != "error" || steps["a"].ToolStatus != "interrupted" {
		t.Fatalf("%+v", steps)
	}
}

func TestAgentClaudeNestedMessages(t *testing.T) {
	steps := map[string]protocol.AdapterEvent{}
	tree := newClaudeBranches("ses", func(ev protocol.AdapterEvent) { steps[ev.ToolCallID] = ev })
	start := func(id, name, parent string, input map[string]any) {
		tree.start(protocol.AdapterEvent{ToolCallID: id, ToolName: name, ToolKind: "agent", Kind: "tool_started", ToolStatus: "running"}, parent, input)
	}
	start("parent", "Agent", "", map[string]any{"name": "editor"})
	start("child", "Agent", "parent", map[string]any{"name": "proofreader", "description": "read appendix"})
	start("send", "SendMessage", "parent", map[string]any{"to": "proofreader", "message": "check headings"})
	start("back", "SendMessage", "child", map[string]any{"to": "editor", "message": "checked"})
	for _, id := range []string{"send", "back"} {
		tree.finish(protocol.AdapterEvent{ToolCallID: id, ToolName: "SendMessage", Kind: "tool_completed", ToolStatus: "ok"}, nil)
	}
	if steps["send"].Scope.Agent != "child" || steps["send"].ToolName != "helper_input" || steps["back"].Scope.Parent != "parent" || steps["back"].ToolOutput != "checked" || steps["back"].ToolName != "helper_report" {
		t.Fatal(steps)
	}
	tasks := newClaudeTasks()
	tasks.call["one"] = "child"
	tree.system(map[string]any{"subtype": "task_updated", "task_id": "one", "patch": map[string]any{"status": "stopped"}}, tasks)
	tree.finish(protocol.AdapterEvent{ToolCallID: "child", ToolStatus: "ok"}, nil)
	if steps["child"].ToolStatus != "interrupted" {
		t.Fatal(steps["child"])
	}
}
