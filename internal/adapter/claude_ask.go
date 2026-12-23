package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// Claude gives up on a silent tool after half an hour. The Hub settles every
// request within twelve hours, which this only has to outlast.
const askTimeout = 24 * time.Hour

// question is one step Claude is holding back until the owner decides.
type question struct {
	session domain.SessionID
	step    string // the number Claude gave it
	answer  chan bool
}

// claudeAsks reports whether a turn can put its steps to the owner. A granted
// device starts Claude in --safe-mode, which loads no server to ask through.
func claudeAsks(req protocol.AdapterStartRequest) bool {
	mode := NormalizePermissionMode(req.PermissionMode)
	return req.Grant == nil && !req.OneShot && (mode == domain.PermDefault || mode == domain.PermAcceptEdits)
}

// Ask holds Claude's request until the owner decides, and returns what
// --permission-prompt-tool expects. A stop is no decision: answered while it is
// leaving, Claude would write that the owner refused, and end as if it were done.
func (c *ClaudeAdapter) Ask(sid domain.SessionID, cwd string, request json.RawMessage) json.RawMessage {
	var p struct {
		Tool  string          `json:"tool_name"`
		Step  string          `json:"tool_use_id"`
		Input json.RawMessage `json:"input"`
	}
	if json.Unmarshal(request, &p) != nil || p.Tool == "" {
		return refuse(say.T("没有说明要做什么，这一步没有执行。"))
	}
	// The input goes along whole: what is left out here nobody can object to.
	body, err := json.Marshal(map[string]any{"tool": p.Tool, "args": p.Input, "start_dir": cwd})
	if err != nil {
		return refuse(err.Error())
	}

	id, q := domain.ApprovalID(domain.NewID("apr")), &question{session: sid, step: p.Step, answer: make(chan bool, 1)}
	c.mu.Lock()
	turn := c.active[sid]
	stopped := turn != nil && turn.stopped()
	if turn != nil && !stopped {
		c.asked[id] = q
	}
	c.mu.Unlock()
	refused := say.T("本人没有同意，这一步没有执行。不要换个写法再试，在回答里说明哪一步没有执行。")
	switch {
	case turn == nil:
		return refuse(say.T("这一轮已经结束，这一步没有执行。"))
	case stopped:
		<-turn.over
		return refuse(refused)
	}
	defer func() {
		c.mu.Lock()
		delete(c.asked, id)
		c.mu.Unlock()
	}()
	c.emit(protocol.AdapterEvent{SessionID: sid, Kind: "approval", ApprovalID: id, ApprovalKind: domain.ApprovalToolPerm, ApprovalBody: string(body)})
	select {
	case approved := <-q.answer:
		if approved && turn.stopped() {
			<-turn.over
		} else if approved {
			// Empty keeps the input as it is. Versions before 2.1.207 insist on it.
			return json.RawMessage(`{"behavior":"allow","updatedInput":{}}`)
		}
	case <-turn.over:
	}
	return refuse(refused)
}

func refuse(why string) json.RawMessage {
	b, _ := json.Marshal(map[string]string{"behavior": "deny", "message": why})
	return b
}

func (c *ClaudeAdapter) ResolveApproval(_ context.Context, sid domain.SessionID, id domain.ApprovalID, approved bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	q, turn := c.asked[id], c.active[sid]
	if q == nil || q.session != sid || turn == nil || turn.stopped() {
		return fmt.Errorf("claude is not waiting for approval %s", id)
	}
	delete(c.asked, id)
	if !approved {
		c.refused[q.step] = true
	}
	q.answer <- approved
	return nil
}

// failedStep is how a step ended that Claude reports as an error, and what to
// show of it. One the owner has not agreed to never ran, and what Claude writes
// about that is meant for the model.
func (c *ClaudeAdapter) failedStep(step, output string) (status, shown string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refused[step] {
		delete(c.refused, step)
		return "denied", ""
	}
	for _, q := range c.asked {
		if q.step == step {
			return "interrupted", "" // stopped before there was an answer
		}
	}
	return "error", output
}
