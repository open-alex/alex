package adapter

import (
	"cmp"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func field(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

// A branch is itself a step, open until its worker (not the launch call)
// finishes. This lets normal stop, replay and recovery close it too.
type branches struct {
	sid    domain.SessionID
	emit   func(protocol.AdapterEvent)
	owners map[string]domain.StepScope
	ended  map[string]string
}

func newBranches(sid domain.SessionID, emit func(protocol.AdapterEvent)) *branches {
	return &branches{sid, emit, map[string]domain.StepScope{}, map[string]string{}}
}

func (b *branches) head(s domain.StepScope, tool, status, output string, ms int64) {
	if s.Agent == "" {
		return
	}
	kind := "tool_completed"
	if status == "running" {
		kind = "tool_started"
	}
	b.emit(protocol.AdapterEvent{SessionID: b.sid, Scope: s, Kind: kind, ToolCallID: s.Agent, ToolKind: "agent", ToolName: tool, ToolTarget: cmp.Or(s.Task, s.Name), ToolStatus: status, ToolOutput: output, DurationMS: ms})
}

func (b *branches) words(s domain.StepScope, id, tool, target, text string) {
	if id == "" {
		id = domain.NewID("trn")
	}
	b.emit(protocol.AdapterEvent{SessionID: b.sid, Scope: s, Kind: "tool_completed", ToolCallID: id, ToolKind: "agent", ToolName: tool, ToolTarget: target, ToolStatus: "ok", ToolOutput: text})
}

func (b *branches) codexEnd(thread, status string, ms int64) {
	s := b.owners[thread]
	if s.Agent == "" || b.ended[thread] == status || b.ended[thread] != "" && status == "ok" {
		return
	}
	b.ended[thread] = status
	b.head(s, "helper_agent", status, "", ms)
}

// codexActivity accepts both the old collaboration calls and the activity
// pairs emitted by 0.180.0. "interacted" names the recipient, not the author.
// The latter protocol supplies no plaintext prompt or message.
func (b *branches) codexActivity(thread, root string, item map[string]any, started bool) bool {
	modern := item["type"] == "subAgentActivity"
	if !modern && item["type"] != "collabAgentToolCall" {
		return false
	}
	id, path, target, kind := field(item, "id"), field(item, "agentPath"), field(item, "agentThreadId"), field(item, "kind")
	prompt := field(item, "prompt")
	if !modern {
		thread = cmp.Or(field(item, "senderThreadId"), thread)
		ids, _ := item["receiverThreadIds"].([]any)
		if len(ids) > 0 {
			target, _ = ids[0].(string)
		}
		switch item["tool"] {
		case "spawnAgent", "resumeAgent":
			kind = "started"
		case "sendInput", "sendMessage", "followupTask":
			kind = "interacted"
		case "interruptAgent", "closeAgent":
			kind = "interrupted"
		default:
			states, _ := item["agentsStates"].(map[string]any)
			for key, raw := range states {
				state, _ := raw.(map[string]any)
				switch state["status"] {
				case "errored", "notFound":
					b.codexEnd(key, "error", 0)
				case "interrupted", "shutdown":
					b.codexEnd(key, "interrupted", 0)
				case "completed":
					b.codexEnd(key, "ok", 0)
				}
			}
			return true
		}
	}
	if started {
		return true
	}
	actor := b.owners[thread]
	if kind == "interacted" && (target == root && root != "" || path == "/root") {
		b.words(actor, id, "helper_report", "/root", prompt)
		return true
	}
	if target == "" {
		if ev := codexItemEvent(b.sid, item, false); ev != nil {
			ev.Scope = actor
			b.emit(*ev)
		}
		return true
	}
	dst := b.owners[target]
	switch kind {
	case "started":
		if dst.Agent == id && id != "" {
			return true
		}
		if id == "" {
			id = domain.NewID("trn")
		}
		// A child may start before the parent reports its launch.
		if dst.Agent != "" && b.ended[target] == "" {
			id = dst.Agent
		}
		dst = domain.StepScope{Agent: id, Parent: actor.Agent, Name: cmp.Or(path, dst.Name, target), Task: prompt}
		b.owners[target] = dst
		delete(b.ended, target)
		b.head(dst, "helper_agent", "running", "", 0)
		if item["status"] == "failed" {
			b.codexEnd(target, "error", 0)
		}
	case "completed", "interrupted":
		if dst.Agent == "" {
			dst = domain.StepScope{Agent: id, Parent: actor.Agent, Name: cmp.Or(path, target)}
			b.owners[target] = dst
		}
		if kind == "interrupted" {
			b.codexEnd(target, "interrupted", 0)
		} else {
			b.codexEnd(target, "ok", 0)
		}
	case "interacted":
		if actor.Agent != "" && actor.Parent == dst.Agent && dst.Agent != "" {
			b.words(actor, id, "helper_report", cmp.Or(path, dst.Name, "/root"), prompt)
		} else if actor.Agent == "" || dst.Parent == actor.Agent {
			b.words(dst, id, "helper_input", cmp.Or(path, dst.Name, target), prompt)
		} else {
			b.words(actor, id, "helper_input", cmp.Or(path, dst.Name, target), prompt)
		}
	}
	return true
}

func (b *branches) codexTurn(thread, method string, params map[string]any) {
	turn, _ := params["turn"].(map[string]any)
	s := b.owners[thread]
	switch method {
	case "turn/started":
		if s.Agent == "" || b.ended[thread] != "" {
			s.Agent, s.Name = domain.NewID("trn"), cmp.Or(s.Name, thread)
			b.owners[thread] = s
			delete(b.ended, thread)
			b.head(s, "helper_agent", "running", "", 0)
		}
	case "turn/completed", "thread/closed":
		status := "ok"
		if turn["status"] == "failed" || turn["error"] != nil {
			status = "error"
		} else if turn["status"] == "interrupted" || method == "thread/closed" && b.ended[thread] == "" {
			status = "interrupted"
		}
		b.codexEnd(thread, status, int64FromAny(turn["durationMs"]))
	case "item/completed":
		item, _ := params["item"].(map[string]any)
		if text := field(item, "text"); item["type"] == "agentMessage" && strings.TrimSpace(text) != "" {
			tool := "helper_report"
			if item["phase"] == "commentary" {
				tool = "helper_note"
			}
			b.words(s, field(item, "id"), tool, "", text)
		}
	}
}
