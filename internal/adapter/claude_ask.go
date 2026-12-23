package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

const (
	ownerTools = "mcp__" + protocol.OwnerServer + "__"
	// Claude gives up on a silent tool after half an hour. The Hub settles every
	// request within twelve hours, which this only has to outlast.
	askTimeout = 24 * time.Hour
)

// question is one step Claude is holding back until the owner decides.
type question struct {
	session domain.SessionID
	answer  chan bool
}

// claudeAsks reports whether a turn can put its steps to the owner. A granted
// device starts Claude in --safe-mode, which loads no server to ask through.
func claudeAsks(req protocol.AdapterStartRequest) bool {
	mode := NormalizePermissionMode(req.PermissionMode)
	return req.Grant == nil && !req.OneShot && (mode == domain.PermDefault || mode == domain.PermAcceptEdits)
}

// builtIn is true for Alex's own tools, which the owner does not follow step by step.
func builtIn(tool string) bool {
	return strings.HasPrefix(tool, "mcp__alex__") || strings.HasPrefix(tool, ownerTools)
}

// Ask holds Claude's request until the owner decides or the turn is over, and
// returns what --permission-prompt-tool expects.
func (c *ClaudeAdapter) Ask(ctx context.Context, sid domain.SessionID, cwd string, request json.RawMessage) json.RawMessage {
	var p struct {
		Tool  string         `json:"tool_name"`
		Input map[string]any `json:"input"`
	}
	if json.Unmarshal(request, &p) != nil || p.Tool == "" {
		return refuse("没有说明要做什么，这一步没有执行。")
	}
	if p.Tool == "AskUserQuestion" {
		return refuse("这里弹不出选项，请直接在回答里问。")
	}
	shown := map[string]any{"tool": p.Tool, "args": p.Input}
	if command, _ := p.Input["command"].(string); command != "" {
		shown = map[string]any{"kind": "command", "command": command, "cwd": cwd, "reason": p.Input["description"]}
	}
	body, err := json.Marshal(shown)
	if err != nil {
		return refuse(err.Error())
	}

	id, q := domain.ApprovalID(domain.NewID("apr")), &question{session: sid, answer: make(chan bool, 1)}
	c.mu.Lock()
	turn := c.active[sid]
	if turn != nil {
		c.asked[id] = q
	}
	c.mu.Unlock()
	if turn == nil {
		return refuse("这一轮已经结束，这一步没有执行。")
	}
	defer func() {
		c.mu.Lock()
		delete(c.asked, id)
		c.mu.Unlock()
	}()
	c.emit(protocol.AdapterEvent{SessionID: sid, Kind: "approval", ApprovalID: id, ApprovalKind: domain.ApprovalToolPerm, ApprovalBody: string(body)})
	select {
	case approved := <-q.answer:
		if approved {
			// Empty keeps the input as it is. Versions before 2.1.207 insist on it.
			return json.RawMessage(`{"behavior":"allow","updatedInput":{}}`)
		}
	case <-turn.over:
	case <-ctx.Done():
	}
	return refuse("本人没有同意，这一步没有执行。不要换个写法再试，在回答里说明哪一步没有执行。")
}

func refuse(why string) json.RawMessage {
	b, _ := json.Marshal(map[string]string{"behavior": "deny", "message": why})
	return b
}

func (c *ClaudeAdapter) ResolveApproval(_ context.Context, sid domain.SessionID, id domain.ApprovalID, approved bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	q := c.asked[id]
	if q == nil || q.session != sid {
		return fmt.Errorf("claude is not waiting for approval %s", id)
	}
	delete(c.asked, id)
	q.answer <- approved
	return nil
}
