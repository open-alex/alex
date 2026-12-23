package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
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

	id, q := domain.ApprovalID(domain.NewID("apr")), &question{session: sid, answer: make(chan bool, 1)}
	c.mu.Lock()
	turn := c.active[sid]
	stopped := turn != nil && turn.stopped()
	if turn != nil && !stopped {
		c.asked[id] = q
	}
	c.mu.Unlock()
	refused := refusedByOwner()
	switch {
	case turn == nil:
		return refuse(say.T("这一轮已经结束，这一步没有执行。"))
	case stopped:
		<-turn.over
		return refuse(refused)
	}
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if delete(c.asked, id); !c.waits(sid) {
			delete(c.along, sid)
		}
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
	c.mu.Lock()
	defer c.mu.Unlock()
	if words := c.along[sid]; len(words) > 0 {
		delete(c.along, sid)
		refused += "\n" + say.T("本人另外说：%s", strings.Join(words, "\n"))
	}
	return refuse(refused)
}

// refusedByOwner is what every executor hears when the owner turns a step down.
func refusedByOwner() string {
	return say.T("本人没有同意，这一步没有执行。不要换个写法再试，在回答里说明哪一步没有执行。")
}

// Steer keeps words for a Claude that waits for the owner. It hears them with his
// refusal, which is all that comes after them. At any other time it reads nothing.
func (c *ClaudeAdapter) Steer(_ context.Context, sid domain.SessionID, prompt string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.waits(sid) {
		return fmt.Errorf("claude -p mid-turn steer queued for next turn (%s: %s)", sid, prompt)
	}
	c.along[sid] = append(c.along[sid], prompt)
	return nil
}

func (c *ClaudeAdapter) waits(sid domain.SessionID) bool {
	for _, q := range c.asked {
		if q.session == sid {
			return true
		}
	}
	return false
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
	q.answer <- approved
	return nil
}
