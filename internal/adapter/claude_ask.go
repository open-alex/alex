package adapter

import (
	"cmp"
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

// claudeAsks reports whether a turn can put its steps to the owner. On a granted
// device Claude has only tools that it may use without asking.
func claudeAsks(req protocol.AdapterStartRequest) bool {
	mode := NormalizePermissionMode(req.PermissionMode)
	return req.Grant == nil && !req.OneShot && (mode == domain.PermDefault || mode == domain.PermAuto)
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
	turn, told := c.active[sid], c.instead[sid]
	stopped := turn != nil && turn.stopped()
	switch {
	case turn == nil || stopped:
	case told == nil:
		c.asked[id] = q
	default:
		c.refused[p.Step] = true
	}
	c.mu.Unlock()
	refused := refusedByOwner()
	switch {
	case turn == nil:
		return refuse(say.T("这一轮已经结束，这一步没有执行。"))
	case stopped:
		<-turn.over
		return refuse(refused)
	case told != nil: // asked for before Claude could hear it
		return refuse(c.wayOn(sid))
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
	return refuse(cmp.Or(c.wayOn(sid), refused))
}

// instead is what the owner says rather than approve of a step.
type instead struct {
	words string
	heard bool // by Claude, which has not gone on yet
}

// Steer hands words to a turn. Claude takes none in while it works, except for
// one place: the answer to what it asks the owner. So they go along with the
// refusal that the Hub sends next.
func (c *ClaudeAdapter) Steer(_ context.Context, sid domain.SessionID, words string, files ...protocol.StagedAttachment) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	turn := c.active[sid]
	waits := false
	for _, q := range c.asked {
		waits = waits || q.session == sid
	}
	if turn == nil || turn.stopped() || !waits || len(files) != 0 {
		return fmt.Errorf("claude hears nothing more in this turn of %s", sid)
	}
	if told := c.instead[sid]; told != nil {
		words = told.words + "\n\n" + words
	}
	c.instead[sid] = &instead{words: words}
	return nil
}

// wayOn is why a step was not done if the owner has said something instead, and what.
func (c *ClaudeAdapter) wayOn(sid domain.SessionID) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	told := c.instead[sid]
	switch {
	case told == nil:
		return ""
	case told.heard:
		return say.T("本人改了主意，这一步也没有执行。")
	}
	told.heard = true
	return say.T("本人改了主意，不要做这一步了。它没有执行，也不要换个写法再试。接下来照本人刚说的做：\n%s", told.words)
}

// movesOn is called when Claude speaks again: it has the words, and what it asks
// for from now on it asks for knowing them.
func (c *ClaudeAdapter) movesOn(sid domain.SessionID, over bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if told := c.instead[sid]; told != nil && (told.heard || over) {
		delete(c.instead, sid)
	}
}

// refusedByOwner is what every executor hears when the owner turns a step down.
func refusedByOwner() string {
	return say.T("本人没有同意，这一步没有执行。不要换个写法再试，在回答里说明哪一步没有执行。")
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
	agreed := approved && c.instead[sid] == nil
	if !agreed {
		c.refused[q.step] = true
	}
	q.answer <- agreed
	if approved && !agreed {
		return fmt.Errorf("the owner has said something else instead of approving %s", id)
	}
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
