package adapter

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// Claude refers to ordinary children by parent_tool_use_id, and streams
// workflow snapshots by index. Neither is a message in the main conversation.
type claudeBranches struct {
	*branches
	calls     map[string]domain.StepScope
	named     map[string]string
	messages  map[string]protocol.AdapterEvent
	workflows map[string][]string
}

func newClaudeBranches(sid domain.SessionID, emit func(protocol.AdapterEvent)) *claudeBranches {
	return &claudeBranches{newBranches(sid, emit), map[string]domain.StepScope{}, map[string]string{}, map[string]protocol.AdapterEvent{}, map[string][]string{}}
}

func (b *claudeBranches) owner(parent string) domain.StepScope {
	s := b.owners[parent]
	if parent != "" && s.Agent == "" {
		s.Agent = parent
	}
	return s
}

func (b *claudeBranches) start(ev protocol.AdapterEvent, parent string, input any) {
	id := ev.ToolCallID
	in, _ := input.(map[string]any)
	s := b.owner(parent)
	switch ev.ToolName {
	case "Task", "Agent", "Workflow":
		s = domain.StepScope{Agent: id, Parent: s.Agent, Name: cmp.Or(field(in, "name"), field(in, "subagent_type"), ev.ToolName), Task: cmp.Or(field(in, "description"), field(in, "prompt"))}
		b.owners[id] = s
		if name := field(in, "name"); name != "" {
			b.named[name] = id
		}
		ev.ToolTarget = s.Task
	case "SendMessage":
		to := cmp.Or(field(in, "to"), field(in, "recipient"))
		dst := b.owners[b.named[to]]
		ev.ToolName = "helper_input"
		if parent != "" && (dst.Agent == s.Parent || to == "/root") {
			ev.ToolName = "helper_report"
		} else if dst.Agent != "" {
			s = dst
		}
		ev.ToolTarget = to
		ev.ToolInput = cmp.Or(field(in, "message"), field(in, "content"), ev.ToolInput)
		b.messages[id] = ev
	}
	ev.Scope = s
	b.calls[id] = s
	b.emit(ev)
}

func (b *claudeBranches) finish(ev protocol.AdapterEvent, result any) {
	id := ev.ToolCallID
	ev.Scope = b.calls[id]
	if msg, ok := b.messages[id]; ok {
		ev.ToolName, ev.ToolTarget, ev.ToolInput = msg.ToolName, msg.ToolTarget, msg.ToolInput
		if ev.ToolStatus == "ok" {
			ev.ToolOutput = msg.ToolInput
		}
		delete(b.messages, id)
	}
	if s := b.owners[id]; s.Agent != "" {
		ev.Scope = s
		out, _ := result.(map[string]any)
		if parts, ok := out["content"].([]any); ev.ToolStatus == "ok" && ok && len(parts) > 0 {
			ev.ToolOutput = extractToolResultContent(parts)
		}
		if status := b.ended[id]; status != "" {
			ev.ToolStatus = status
		}
		if ev.DurationMS == 0 {
			ev.DurationMS = int64FromAny(out["totalDurationMs"])
		}
		b.closeWorkflow(id, ev.ToolStatus)
	}
	delete(b.calls, id)
	b.emit(ev)
}

func (b *claudeBranches) system(raw map[string]any, tasks *claudeTasks) {
	id := cmp.Or(field(raw, "tool_use_id"), tasks.call[field(raw, "task_id")])
	s := b.owners[id]
	if s.Agent == "" {
		return
	}
	switch raw["subtype"] {
	case "task_started":
		if task := field(raw, "task_id"); task != "" {
			b.named[task] = id
		}
		if raw["task_type"] == "local_workflow" {
			s.Name, s.Task = cmp.Or(field(raw, "workflow_name"), s.Name), field(raw, "description")
			b.owners[id] = s
			b.head(s, "Workflow", "running", "", 0)
		}
	case "task_progress":
		b.workflow(s, raw)
	case "task_updated", "task_notification":
		patch, _ := raw["patch"].(map[string]any)
		switch cmp.Or(field(raw, "status"), field(patch, "status")) {
		case "failed":
			b.ended[id] = "error"
		case "stopped":
			b.ended[id] = "interrupted"
		}
	}
}

func workflowID(base, kind string, index any) string {
	return fmt.Sprintf("%s/%s/%d", base, kind, int64FromAny(index))
}

func (b *claudeBranches) workflow(root domain.StepScope, raw map[string]any) {
	id := root.Agent
	progress, _ := raw["workflow_progress"].([]any)
	for _, v := range progress {
		item, _ := v.(map[string]any)
		s := domain.StepScope{Parent: id}
		switch item["type"] {
		case "workflow_phase":
			s.Agent, s.Name = workflowID(id, "phase", item["index"]), field(item, "title")
			if _, seen := b.owners[s.Agent]; !seen {
				b.owners[s.Agent] = s
				b.workflows[id] = append(b.workflows[id], s.Agent)
				b.head(s, "workflow_phase", "running", "", 0)
			}
		case "workflow_agent":
			s.Agent = workflowID(id, "agent", item["index"])
			if item["phaseIndex"] != nil {
				s.Parent = workflowID(id, "phase", item["phaseIndex"])
			}
			s.Name, s.Task = field(item, "label"), field(item, "promptPreview")
			s.Calls = int64FromAny(item["toolCalls"])
			if b.ended[s.Agent] != "" {
				continue
			}
			prior, seen := b.owners[s.Agent]
			if !seen {
				b.workflows[id] = append(b.workflows[id], s.Agent)
			}
			if prior.Calls > s.Calls {
				s.Calls = prior.Calls
			}
			b.owners[s.Agent] = s
			status := "running"
			switch item["state"] {
			case "done":
				status = "ok"
			case "failed", "error":
				status = "error"
			case "stopped", "cancelled", "interrupted":
				status = "interrupted"
			}
			if status != "running" {
				b.ended[s.Agent] = status
			}
			if !seen || prior != s || status != "running" {
				b.head(s, "workflow_agent", status, cmp.Or(field(item, "resultPreview"), field(item, "error")), int64FromAny(item["durationMs"]))
			}
		}
	}
	counts, _ := raw["workflow_agent_tool_calls"].([]any)
	for _, v := range counts {
		item, _ := v.(map[string]any)
		key := workflowID(id, "agent", item["index"])
		s, seen := b.owners[key]
		if n := int64FromAny(item["toolCalls"]); seen && b.ended[key] == "" && n > s.Calls {
			s.Calls = n
			b.owners[key] = s
			b.head(s, "workflow_agent", "running", "", 0)
		}
	}
}

func (b *claudeBranches) closeWorkflow(id, status string) {
	for _, key := range b.workflows[id] {
		if b.ended[key] != "" {
			continue
		}
		tool := "workflow_agent"
		if strings.HasPrefix(key, id+"/phase/") {
			tool = "workflow_phase"
		}
		b.head(b.owners[key], tool, status, "", 0)
		b.ended[key] = status
	}
	delete(b.workflows, id)
}
