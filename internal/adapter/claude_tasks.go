package adapter

import "github.com/open-alex/alex/internal/domain"

// unclear is how a step ends of which nobody told the result.
const unclear = string(domain.SessionOutcomeUnknown)

// claudeTasks follows the calls that Claude Code answers before their work is
// done. Types: SDKTaskStartedMessage, SDKTaskUpdatedMessage and
// SDKTaskNotificationMessage in sdk.d.ts, BashOutput, AgentOutput and
// WorkflowOutput in sdk-tools.d.ts of @anthropic-ai/claude-agent-sdk 0.3.354
// (CLI 2.1.354). What that version prints about a command in the background was
// recorded and is what they say.
type claudeTasks struct {
	call   map[string]string // the call that began a task
	behind map[string]bool   // calls whose task runs in the background
	away   map[string]string // the tool of a call that was answered while its work goes on
}

func newClaudeTasks() *claudeTasks {
	return &claudeTasks{map[string]string{}, map[string]bool{}, map[string]string{}}
}

// hear returns the call that a message brings to its end, and how it ended.
func (t *claudeTasks) hear(raw map[string]any) (call, tool, status string) {
	id, _ := raw["task_id"].(string)
	from, _ := raw["tool_use_id"].(string)
	switch raw["subtype"] {
	case "task_started":
		t.call[id] = from
		// Only commands and helpers say whether they are in the background. All
		// other tasks go on by themselves once their call is answered.
		back, says := raw["is_backgrounded"].(bool)
		kind, _ := raw["task_type"].(string)
		t.behind[from] = back || !says && kind != "" && kind != "local_bash" && kind != "local_agent"
	case "task_updated":
		if patch, _ := raw["patch"].(map[string]any); patch["is_backgrounded"] == true {
			t.behind[t.call[id]] = true
		}
	case "task_notification":
		if from == "" {
			from = t.call[id]
		}
		delete(t.behind, from)
		tool, waited := t.away[from]
		if !waited {
			return "", "", "" // its own answer tells, or it is from an earlier turn
		}
		delete(t.away, from)
		switch raw["status"] {
		case "completed":
			return from, tool, "ok"
		case "failed":
			return from, tool, "error"
		}
		return from, tool, unclear // stopped halfway
	}
	return "", "", ""
}

// goesOn tells whether the work of a call goes on although it was answered.
func (t *claudeTasks) goesOn(call, tool string, output any) bool {
	out, _ := output.(map[string]any)
	task, _ := out["backgroundTaskId"].(string)
	if task == "" && out["status"] != "async_launched" && out["status"] != "remote_launched" && out["detachedToolCall"] != true && !t.behind[call] {
		return false
	}
	t.away[call] = tool
	return true
}

// running tells whether something Claude has put into the background is at work.
func (t *claudeTasks) running() bool {
	for _, back := range t.behind {
		if back {
			return true
		}
	}
	return len(t.away) > 0
}
