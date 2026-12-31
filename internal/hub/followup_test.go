package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

// waitingWords is what the page shows under a conversation's messages.
type waitingWords struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Status string `json:"status"`
	Note   string `json:"note"`
}

func waitingIn(t *testing.T, h *Hub, tid domain.ThreadID) []waitingWords {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/threads/"+string(tid), nil, nil)
	var v struct {
		Followups []waitingWords `json:"followups"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("read conversation: %d %s", w.Code, w.Body)
	}
	return v.Followups
}

// tell says something more in a conversation, the way its page does.
func tell(t *testing.T, h *Hub, tid domain.ThreadID, prompt string, more map[string]any) SendResult {
	t.Helper()
	body := map[string]any{"thread_id": tid, "prompt": prompt}
	for k, v := range more {
		body[k] = v
	}
	return mustSend(t, h, body)
}

func wantWaiting(t *testing.T, h *Hub, tid domain.ThreadID, status, note string, texts ...string) []waitingWords {
	t.Helper()
	list := waitingIn(t, h, tid)
	var got []string
	for _, w := range list {
		got = append(got, w.Text)
		if w.Status != status || !strings.Contains(w.Note, note) {
			t.Fatalf("%q is %s, %q; want %s, %q", w.Text, w.Status, w.Note, status, note)
		}
	}
	if !slices.Equal(got, texts) {
		t.Fatalf("waiting: %q, want %q", got, texts)
	}
	return list
}

// done has a device finish a turn with an answer.
func (d *stopDevice) done(cmd protocol.DispatchCommandParams) {
	d.t.Helper()
	d.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-" + string(cmd.SessionID)})
	d.event(cmd.SessionID, protocol.EventAssistantMessage, map[string]any{"text": "做完了：" + cmd.UserPrompt, "command_id": cmd.CommandID})
	d.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
}

// noMore checks that nothing else reaches the device.
func (d *stopDevice) noMore(n int) {
	d.t.Helper()
	time.Sleep(150 * time.Millisecond)
	if got := d.count(protocol.MethodDispatchCommand); got != n {
		d.t.Fatalf("%d turns reached the device, want %d", got, n)
	}
}

// Claude, Antigravity and Pi hear nothing once they work. What the owner adds
// waits, and becomes the next turn of the same session.
func TestWordsWaitForAnExecutorThatCannotHear(t *testing.T) {
	for _, kind := range []string{"cc", "agy", "pi"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			res := chat(t, h, "整理值班手册", map[string]string{"harness": kind})
			first := mac.dispatched(1)
			tell(t, h, res.ThreadID, "顺便把标题改短", nil)
			tell(t, h, res.ThreadID, "再加一个日期", nil)
			wantWaiting(t, h, res.ThreadID, "held", "等它做完就发", "顺便把标题改短", "再加一个日期")
			if said := openThread(t, h, res.ThreadID).said(); strings.Contains(said, "标题") {
				t.Fatalf("it stands among what the executor has read:\n%s", said)
			}
			mac.noMore(1)
			mac.done(first)
			next := mac.dispatched(2)
			if next.SessionID != first.SessionID || next.ResumeRef == "" || next.UserPrompt != "顺便把标题改短" {
				t.Fatalf("went on in %s (%q) with %q", next.SessionID, next.ResumeRef, next.UserPrompt)
			}
			wantWaiting(t, h, res.ThreadID, "held", "等它做完就发", "再加一个日期")
			mac.done(next)
			third := mac.dispatched(3)
			if third.UserPrompt != "再加一个日期" || third.SessionID != first.SessionID {
				t.Fatalf("third turn: %+v", third)
			}
			wantWaiting(t, h, res.ThreadID, "", "")
			mac.done(third)
			mac.noMore(3)
		})
	}
}

// Queued, starting or waiting for an approval is as busy as running. A second
// session next to it used to start.
func TestWordsWaitWhateverTheTurnIsAt(t *testing.T) {
	t.Run("queued", func(t *testing.T) {
		h := newTestHub(t)
		oneAtATime(t, h)
		mac := newStopDevice(t, h, "mac")
		chat(t, h, "先跑这个", nil)
		busy := mac.dispatched(1)
		res := chat(t, h, "排着的这个", nil)
		tell(t, h, res.ThreadID, "它的补充", nil)
		wantWaiting(t, h, res.ThreadID, "held", "等它做完就发", "它的补充")
		mac.done(busy)
		second := mac.dispatched(2)
		if second.UserPrompt != "排着的这个" {
			t.Fatalf("next came %q", second.UserPrompt)
		}
		mac.noMore(2)
		mac.done(second)
		if third := mac.dispatched(3); third.UserPrompt != "它的补充" || third.SessionID != second.SessionID {
			t.Fatalf("%s got %q", third.SessionID, third.UserPrompt)
		}
	})
	t.Run("waiting for an approval", func(t *testing.T) {
		h := newTestHub(t)
		mac := newStopDevice(t, h, "mac")
		res := chat(t, h, "整理值班手册", nil)
		first := mac.dispatched(1)
		mac.event(first.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_1", "kind": "tool_permission", "body": `{"command":"ls"}`, "command_id": first.CommandID})
		if s := openThread(t, h, res.ThreadID).Session.Status; s != domain.SessionWaitingApproval {
			t.Fatalf("the turn is %s", s)
		}
		// The page and the answer to a chat message say the same.
		const note = "它在等你批准，请先点那张批准卡片，这句随后送到"
		if said := tell(t, h, res.ThreadID, "顺便把标题改短", nil).StatusText; said != note {
			t.Fatalf("answered %q", said)
		}
		wantWaiting(t, h, res.ThreadID, "held", note, "顺便把标题改短")
		mac.noMore(1)
		if w := webCall(t, h, "POST", "/api/v1/approvals/apr_1/resolve", map[string]any{"approved": true, "resolver": "owner-web"}, nil); w.Code != 200 {
			t.Fatalf("approve: %d %s", w.Code, w.Body)
		}
		wantWaiting(t, h, res.ThreadID, "held", "等它做完就发", "顺便把标题改短")
		mac.done(first)
		if next := mac.dispatched(2); next.SessionID != first.SessionID || next.UserPrompt != "顺便把标题改短" {
			t.Fatalf("%+v", next)
		}
	})
}

// More effort, another model or another program is for the next turn. It used to
// start a second session next to the one at work.
func TestOtherSettingsWaitForTheNextTurn(t *testing.T) {
	for name, more := range map[string]map[string]any{
		"effort":     {"effort": "high"},
		"model":      {"model": "other"},
		"program":    {"harness": "cc"},
		"permission": {"permission_mode": "bypass"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			res := chat(t, h, "整理值班手册", map[string]string{"permission_mode": "auto"})
			first := mac.dispatched(1)
			tell(t, h, res.ThreadID, "想仔细一点", more)
			wantWaiting(t, h, res.ThreadID, "held", "等它做完就发", "想仔细一点")
			mac.noMore(1)
			if mac.count(protocol.MethodSteerTurn) != 0 || mac.count(protocol.MethodInterruptTurn) != 0 {
				t.Fatal("the running turn was touched")
			}
			mac.done(first)
			next := mac.dispatched(2)
			got := map[string]any{"effort": next.Effort, "model": next.Model, "harness": string(next.Harness), "permission_mode": string(next.PermissionMode)}
			for k, v := range more {
				if got[k] != v {
					t.Errorf("%s is %v, want %v", k, got[k], v)
				}
			}
		})
	}
}

// Taking rights away does not wait: the turn that still has them ends first.
func TestReadOnlyStopsTheTurnAndGoesOnReading(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", nil)
	first := mac.dispatched(1)
	tell(t, h, res.ThreadID, "先别动文件", map[string]any{"permission_mode": "plan"})
	if p := mac.stopped(1); p.SessionID != first.SessionID {
		t.Fatalf("stopped %s", p.SessionID)
	}
	if n := mac.count(protocol.MethodSteerTurn); n != 0 {
		t.Fatal("handed to the turn that may still write")
	}
	wantWaiting(t, h, res.ThreadID, "held", "只读", "先别动文件")
	mac.noMore(1)
	mac.killed(first)
	next := mac.dispatched(2)
	if next.PermissionMode != domain.PermPlan || next.UserPrompt != "先别动文件" {
		t.Fatalf("went on with %s: %q", next.PermissionMode, next.UserPrompt)
	}
	if said := openThread(t, h, res.ThreadID).said(); !strings.Contains(said, "已停下，改成只读继续") {
		t.Fatalf("the conversation does not say so:\n%s", said)
	}
}

// Two sentences at the same moment are still one after the other.
func TestTwoSentencesAtOnceAreBothDone(t *testing.T) {
	for range 10 {
		h := newTestHub(t)
		mac := newStopDevice(t, h, "mac")
		res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
		mac.done(mac.dispatched(1))
		var both sync.WaitGroup
		for _, words := range []string{"第一句", "第二句"} {
			both.Go(func() { tell(t, h, res.ThreadID, words, nil) })
		}
		both.Wait()
		second := mac.dispatched(2)
		mac.noMore(2)
		mac.done(second)
		third := mac.dispatched(3)
		if got := []string{second.UserPrompt, third.UserPrompt}; !slices.Contains(got, "第一句") || !slices.Contains(got, "第二句") {
			t.Fatalf("the device was told %q", got)
		}
		if second.SessionID != third.SessionID {
			t.Fatal("in two sessions")
		}
	}
}

// A picture cannot be added to a running turn, so the sentence waits with it.
func TestAttachmentsWaitWithTheirSentence(t *testing.T) {
	h := newTestHub(t)
	h.assets = feishu.NewAssetStore(h.store, t.TempDir(), 0)
	asset, err := h.store.CreateAsset(t.Context(), domain.Asset{ID: "ast_1", Name: "标题.png", ContentType: "image/png", SizeBytes: 3, SHA256: "x", StoragePath: "x"})
	if err != nil {
		t.Fatal(err)
	}
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", nil)
	first := mac.dispatched(1)
	tell(t, h, res.ThreadID, "标题照这张图来", map[string]any{"asset_ids": []string{asset.ID}})
	wantWaiting(t, h, res.ThreadID, "held", "等它做完就发", "标题照这张图来")
	if n := mac.count(protocol.MethodSteerTurn); n != 0 {
		t.Fatal("the sentence went without its picture")
	}
	mac.done(first)
	next := mac.dispatched(2)
	if len(next.Attachments) != 1 || next.Attachments[0].ID != asset.ID {
		t.Fatalf("went out with %+v", next.Attachments)
	}
	msgs := openThread(t, h, res.ThreadID).Messages
	if len(msgs) != 3 || msgs[1].Content != "标题照这张图来" || len(msgs[1].Attachments) != 1 || msgs[1].Attachments[0].ID != asset.ID || msgs[2].SenderType != "assistant" {
		t.Fatalf("attachment must stay with the queued question before the first reply: %+v", msgs)
	}
}

// What could not be sent stays with whoever wrote it. An empty conversation
// nobody can delete would be all that is left of it here.
func TestNothingStaysOfWhatCouldNotBeSent(t *testing.T) {
	h := newTestHub(t)
	h.assets = feishu.NewAssetStore(h.store, t.TempDir(), 0)
	mac := newStopDevice(t, h, "mac")
	if w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "看看这张图", "harness": "fake", "asset_ids": []string{"ast_gone"}}, nil); w.Code == 200 {
		t.Fatal("sent without its picture")
	}
	if list, err := h.store.ListThreads(t.Context(), 10); err != nil || len(list) != 0 {
		t.Fatalf("left behind: %+v %v", list, err)
	}
	// One that has been spoken in stays, whatever happens to the next sentence.
	res := chat(t, h, "整理值班手册", nil)
	mac.done(mac.dispatched(1))
	if w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"thread_id": res.ThreadID, "prompt": "看看这张图", "harness": "fake", "asset_ids": []string{"ast_gone"}}, nil); w.Code == 200 {
		t.Fatal("sent without its picture")
	}
	if len(openThread(t, h, res.ThreadID).Messages) == 0 {
		t.Fatal("the conversation is gone")
	}
}

// Codex refuses words before it has named the turn and after it has finished.
// They are done once all the same.
func TestWordsTheDeviceRefusesAreDoneNext(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", nil)
	first := mac.dispatched(1)
	mac.begins(first)
	mac.mu.Lock()
	mac.deaf = &protocol.WireError{Code: -32003, Message: "codex active turn not found"}
	mac.mu.Unlock()
	if err := steerHeld(t, h, tell(t, h, res.ThreadID, "顺便把标题改短", nil)); err == nil {
		t.Fatal("no refusal")
	}
	if mac.count(protocol.MethodSteerTurn) != 1 || mac.count(protocol.MethodInterruptTurn) != 0 {
		t.Fatal("rejected steer must never interrupt the turn")
	}
	wantWaiting(t, h, res.ThreadID, "held", "等它做完就发", "顺便把标题改短")
	mac.done(first)
	if next := mac.dispatched(2); next.UserPrompt != "顺便把标题改短" {
		t.Fatalf("%q", next.UserPrompt)
	}
	mac.noMore(2)
	if n := strings.Count(openThread(t, h, res.ThreadID).said(), "user: 顺便把标题改短"); n != 1 {
		t.Fatalf("said %d times\n%s", n, openThread(t, h, res.ThreadID).said())
	}
}

// The page names the executor the conversation has, which is no wish for that
// one. If another takes the turn over, it does what was said meanwhile as well.
func TestWaitingWordsFollowWhoeverTookOver(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "", "tier": "workhorse"})
	first := mac.dispatched(1)
	if first.Harness != domain.HarnessCC {
		t.Fatal(first.Harness)
	}
	page := map[string]any{"node": "mac", "harness": "cc", "model": "default", "effort": "default", "cwd": "."}
	tell(t, h, res.ThreadID, "顺便把标题改短", page)
	tell(t, h, res.ThreadID, "再补一段说明", map[string]any{"harness": "cc", "effort": "high"})
	mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
	took := mac.dispatched(2)
	if took.Harness != domain.HarnessFake || took.UserPrompt != "整理值班手册" {
		t.Fatalf("%s: %q", took.Harness, took.UserPrompt)
	}
	wantWaiting(t, h, res.ThreadID, "held", "", "顺便把标题改短", "再补一段说明")
	mac.done(took)
	next := mac.dispatched(3)
	if next.Harness != domain.HarnessFake || next.UserPrompt != "顺便把标题改短" {
		t.Fatalf("%s: %q", next.Harness, next.UserPrompt)
	}
	mac.done(next)
	if own := mac.dispatched(4); own.Harness != domain.HarnessCC || own.Effort != "high" {
		t.Fatalf("a choice of the owner's got lost: %s %s", own.Harness, own.Effort)
	}
}

// The device may say that it took words in after it has said that the executor
// hit its limit. Whoever takes the turn over knows nothing of them then. They
// become the next turn, unless the first one may have acted on them already.
func TestWordsTakenInAtTheLimitAreNotLost(t *testing.T) {
	for name, c := range map[string]struct {
		before, after string // what the executor does before and after it hears the words
		end           func(*stopDevice, protocol.DispatchCommandParams)
		alone         bool // nobody else goes on
		sent, held    bool
	}{
		"换了执行器": {held: true},
		"换了执行器，之前做过别的步骤":   {before: "make test", held: true},
		"换了执行器，之后又做了几步":    {after: "make title"},
		"换了执行器，之后只看了看":     {after: "Read", held: true},
		"没有人接手":            {alone: true, sent: true},
		"没有人接手，之后又做了几步":    {alone: true, after: "make title", sent: true},
		"第一家做完了":           {end: (*stopDevice).done, sent: true},
		"第一家做完了，说完之后又做了几步": {end: (*stopDevice).done, after: "make title", sent: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newTestHub(t)
			slow := make(chan struct{})
			mac := newStopDevice(t, h, "mac", runs(domain.HarnessCodex, domain.HarnessCC), func(d *stopDevice, _ *domain.Node) { d.slow = slow })
			tier := []map[string]string{{"harness": "codex"}, {"harness": "cc"}}
			if c.alone {
				tier = tier[:1]
			}
			if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": tier, "is_default": true}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			res := chat(t, h, "整理值班手册", map[string]string{"harness": "", "tier": "workhorse"})
			first := mac.dispatched(1)
			mac.works(first, "cli-1")
			step := func(id, what string) {
				p := map[string]any{"id": id, "kind": "command", "tool": "shell", "target": what, "status": "ok"}
				if what == "Read" {
					p["kind"], p["tool"] = "file", what
				}
				if what != "" {
					mac.event(first.SessionID, protocol.EventToolStarted, ending(first, p))
					mac.event(first.SessionID, protocol.EventToolCompleted, ending(first, p))
				}
			}
			step("trn_1", c.before)
			tell(t, h, res.ThreadID, "顺便把标题改短", nil)
			id := waitingIn(t, h, res.ThreadID)[0].ID
			answer := make(chan int, 1)
			go func() {
				answer <- webCall(t, h, "POST", "/api/v1/followups/"+id+"/now", nil, viaLocal).Code
			}()
			var words protocol.SteerTurnParams
			mac.wait(protocol.MethodSteerTurn, 1, &words)
			step("trn_2", c.after)
			if c.end != nil {
				c.end(mac, first)
			} else {
				mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
			}
			close(slow)
			out := <-answer
			if (out == 200) != c.sent {
				t.Errorf("the page is told: %d", out)
			}
			said := strings.Contains(openThread(t, h, res.ThreadID).said(), "user: 顺便把标题改短")
			if said != c.sent {
				t.Errorf("it stands among what an executor has read: %v", said)
			}
			if c.sent {
				wantWaiting(t, h, res.ThreadID, "", "")
				mac.noMore(1)
				return
			}
			took := mac.dispatched(2)
			if took.Harness != domain.HarnessCC || took.UserPrompt != "整理值班手册" {
				t.Fatalf("%s got %q", took.Harness, took.UserPrompt)
			}
			if !c.held {
				wantWaiting(t, h, res.ThreadID, "unsent", "不确定之前那个有没有照做", "顺便把标题改短")
				mac.done(took)
				mac.noMore(2)
				return
			}
			wantWaiting(t, h, res.ThreadID, "held", "等它做完就发", "顺便把标题改短")
			mac.done(took)
			if next := mac.dispatched(3); next.Harness != domain.HarnessCC || next.UserPrompt != "顺便把标题改短" {
				t.Fatalf("%s got %q", next.Harness, next.UserPrompt)
			}
			mac.noMore(3)
			if n := strings.Count(openThread(t, h, res.ThreadID).said(), "user: 顺便把标题改短"); n != 1 {
				t.Errorf("it stands there %d times", n)
			}
		})
	}
}

// A device that still has a turn of the session, or is just shutting down, takes
// no other one. Its refusal used to go nowhere, and the sentence with it.
func TestWordsADeviceIsTooBusyForGoOutLater(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	busy := func(e *protocol.WireError) {
		mac.mu.Lock()
		mac.full = e
		mac.mu.Unlock()
	}
	no := &protocol.WireError{Code: protocol.CodeBusy, Message: "session busy or node stopping"}
	busy(no)
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.dispatched(1)
	held := func(texts ...string) {
		t.Helper()
		waitForCondition(t, 3*time.Second, func() bool { return len(waitingIn(t, h, res.ThreadID)) == len(texts) }, "the words to be kept")
		wantWaiting(t, h, res.ThreadID, "held", "", texts...)
	}
	held("整理值班手册")
	tell(t, h, res.ThreadID, "顺便把标题改短", nil)
	mac.dispatched(2) // the device is asked again, and refuses again
	held("整理值班手册", "顺便把标题改短")
	busy(nil)
	flushAll(t, h)
	next := mac.dispatched(3)
	if next.Harness != domain.HarnessCC || !strings.HasPrefix(next.UserPrompt, "整理值班手册") {
		t.Fatalf("%+v", next)
	}
	mac.done(next)
	if next.UserPrompt == "整理值班手册" {
		mac.done(mac.dispatched(4))
	}
	if said := openThread(t, h, res.ThreadID).said(); strings.Count(said, "user: 整理值班手册") != 1 || strings.Count(said, "user: 顺便把标题改短") != 1 {
		t.Fatalf("%s", said)
	}
}

// The refusal may come after more has been said. The order stays.
func TestWordsBehindARefusedTurnKeepTheirPlace(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	first := mac.dispatched(1)
	tell(t, h, res.ThreadID, "顺便把标题改短", nil)
	turnedAway(t.Context(), h, first.CommandID, &protocol.WireError{Code: protocol.CodeBusy, Message: "session busy or node stopping"})
	wantWaiting(t, h, res.ThreadID, "held", "", "整理值班手册", "顺便把标题改短")
}

// Words the running turn takes in are part of it and wait for nothing.
func TestWordsTheRunningTurnTakesInAreNotDoneAgain(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", nil)
	first := mac.dispatched(1)
	mustSteer(t, h, tell(t, h, res.ThreadID, "顺便把标题改短", nil))
	var p protocol.SteerTurnParams
	if mac.wait(protocol.MethodSteerTurn, 1, &p); p.SessionID != first.SessionID || p.Prompt != "顺便把标题改短" {
		t.Fatalf("%+v", p)
	}
	wantWaiting(t, h, res.ThreadID, "", "")
	mac.done(first)
	mac.noMore(1)
	if said := openThread(t, h, res.ThreadID).said(); strings.Count(said, "user: 顺便把标题改短") != 1 {
		t.Fatalf("%s", said)
	}
}

func pageUnsent(t *testing.T, h *Hub, tid domain.ThreadID) []followupView {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/progress", nil, viaLocal)
	var p Progress
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil || !p.CanAnswer {
		t.Fatalf("read progress: %d %s", w.Code, w.Body)
	}
	var list []followupView
	for _, it := range p.Owner {
		if it.Thread == tid && it.Unsent != nil {
			if list != nil || it.Unsent.Title == "" {
				t.Fatalf("duplicate or unnamed destination: %+v", p.Owner)
			}
			list = it.Unsent.Words
		}
	}
	return list
}

// After a stop, a failure or a lost device nothing goes out by itself. The
// sentence says so, and the owner sends it or drops it.
func TestWordsAreNotSentAfterATurnThatEndedBadly(t *testing.T) {
	for name, end := range map[string]func(*testing.T, *Hub, *stopDevice, protocol.DispatchCommandParams){
		"stopped": func(t *testing.T, h *Hub, d *stopDevice, cmd protocol.DispatchCommandParams) {
			mustStop(t, h, cmd.ThreadID, "正在停止")
			d.killed(cmd)
		},
		"stopped when it was just done": func(t *testing.T, h *Hub, d *stopDevice, cmd protocol.DispatchCommandParams) {
			mustStop(t, h, cmd.ThreadID, "正在停止")
			d.done(cmd)
		},
		"failed": func(_ *testing.T, _ *Hub, d *stopDevice, cmd protocol.DispatchCommandParams) {
			d.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrProtocol, "message": "exit 1"}))
		},
		"device lost it": func(_ *testing.T, _ *Hub, d *stopDevice, _ protocol.DispatchCommandParams) {
			d.drop()
			d.connect()
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
			first := mac.dispatched(1)
			tell(t, h, res.ThreadID, "顺便把标题改短", nil)
			tell(t, h, res.ThreadID, "再加一个日期", nil)
			end(t, h, mac, first)
			waitForCondition(t, 3*time.Second, func() bool {
				list := waitingIn(t, h, res.ThreadID)
				return len(list) == 2 && list[1].Status == "unsent"
			}, "the words to be given back")
			list := wantWaiting(t, h, res.ThreadID, "unsent", "没有送到", "顺便把标题改短", "再加一个日期")
			got := pageUnsent(t, h, res.ThreadID)
			if strings.HasPrefix(name, "stopped") {
				if len(got) != 0 {
					t.Fatalf("owner stopped it: %+v", got)
				}
			} else if len(got) != 2 || got[0].ID != list[0].ID || got[1].Text != list[1].Text || got[1].Note != list[1].Note || got[1].Auto {
				t.Fatalf("wrong decisions: %+v", got)
			}
			mac.noMore(1)
			if w := webCall(t, h, "DELETE", "/api/v1/followups/"+list[0].ID, nil, nil); w.Code != 200 {
				t.Fatalf("drop: %d %s", w.Code, w.Body)
			}
			if w := webCall(t, h, "POST", "/api/v1/followups/"+list[1].ID+"/resend", nil, nil); w.Code != 200 {
				t.Fatalf("send again: %d %s", w.Code, w.Body)
			}
			if next := mac.dispatched(2); next.UserPrompt != "再加一个日期" {
				t.Fatalf("%q", next.UserPrompt)
			}
			wantWaiting(t, h, res.ThreadID, "", "")
			if left := pageUnsent(t, h, res.ThreadID); len(left) != 0 {
				t.Fatalf("still waiting after drop and resend: %+v", left)
			}
			mac.noMore(2)
		})
	}
}

// A turn that waited for a yes did nothing when its device went away. What was
// said meanwhile goes on from there, unless it is unsure whether a yes arrived.
func TestWordsSaidDuringAnApprovalGoOutWhenTheDeviceRestarts(t *testing.T) {
	type turn struct {
		h     *Hub
		mac   *stopDevice
		first protocol.DispatchCommandParams
		tid   domain.ThreadID
	}
	ask := func(c turn, id, command string) {
		c.mac.event(c.first.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": id, "kind": "tool_permission", "payload": `{"tool":"Bash","args":{"command":"` + command + `"}}`, "command_id": c.first.CommandID})
	}
	step := func(c turn, command, status string) {
		kind := protocol.EventToolStarted
		if status != "running" {
			kind = protocol.EventToolCompleted
		}
		c.mac.event(c.first.SessionID, kind, map[string]any{"command_id": c.first.CommandID, "id": command, "kind": "command", "tool": "Bash", "target": command, "status": status})
	}
	yes := func(c turn, id string) {
		if w := webCall(t, c.h, "POST", "/api/v1/approvals/"+id+"/resolve", map[string]any{"approved": true, "resolver": "owner-web"}, nil); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
	}
	heard := func(c turn, id string) {
		if err := errors.Join(c.h.store.ResolveApprovalAt(t.Context(), domain.ApprovalID(id), domain.ApprovalApproved, "owner-web", c.h.now()), c.h.store.MarkHeard(t.Context(), domain.ApprovalID(id), c.h.now())); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		asked, away func(turn)
		sent        bool
	}{
		"one step waits":                       {func(c turn) { ask(c, "apr_1", "npm install") }, nil, true},
		"the step that waits shows as running": {func(c turn) { step(c, "npm install", "running"); ask(c, "apr_1", "npm install") }, nil, true},
		"the first step is done": {func(c turn) {
			ask(c, "apr_1", "npm install")
			heard(c, "apr_1")
			step(c, "npm install", "running")
			step(c, "npm install", "ok")
			ask(c, "apr_2", "npm test")
		}, nil, true},
		"a yes is on its way":               {func(c turn) { ask(c, "apr_1", "npm install") }, func(c turn) { yes(c, "apr_1") }, false},
		"a yes to one of two is on its way": {func(c turn) { ask(c, "apr_1", "npm install"); ask(c, "apr_2", "npm test") }, func(c turn) { yes(c, "apr_1") }, false},
		"the first step runs, another waits": {func(c turn) {
			ask(c, "apr_1", "npm install")
			heard(c, "apr_1")
			step(c, "npm install", "running")
			ask(c, "apr_2", "npm test")
		}, nil, false},
		"a step nobody was asked about runs": {func(c turn) { step(c, "npm run dev", "running"); ask(c, "apr_1", "npm install") }, nil, false},
		"a tool of Alex asked, the turn runs": {func(c turn) {
			if _, err := c.h.store.CreateApproval(t.Context(), domain.Approval{ID: "ask_1", SessionID: c.first.SessionID, ThreadID: c.tid, NodeID: c.mac.id, Kind: domain.ApprovalToolPerm, Payload: `{"tool":"alex_x","args":{}}`, CreatedAt: c.h.now()}); err != nil {
				t.Fatal(err)
			}
		}, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
			first := mac.dispatched(1)
			mac.event(first.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": first.CommandID, "cli_session_ref": "cli-1"})
			on := turn{h, mac, first, res.ThreadID}
			c.asked(on)
			tell(t, h, res.ThreadID, "改用 pnpm", nil)
			mac.drop()
			if c.away != nil {
				c.away(on)
			}
			mac.connect()
			back := func() {
				t.Helper()
				waitForCondition(t, 3*time.Second, func() bool {
					list := waitingIn(t, h, res.ThreadID)
					return len(list) == 1 && list[0].Status == "unsent"
				}, "the words to be given back")
			}
			if !c.sent {
				back()
				mac.noMore(1)
				return
			}
			next := mac.dispatched(2)
			if next.UserPrompt != "改用 pnpm" || next.SessionID != first.SessionID || next.ResumeRef != "cli-1" {
				t.Fatalf("%+v", next)
			}
			wantWaiting(t, h, res.ThreadID, "", "")
			// The next turn asked for nothing, so nobody knows how far it got.
			tell(t, h, res.ThreadID, "再加一个日期", nil)
			mac.drop()
			mac.connect()
			back()
			mac.noMore(2)
		})
	}
}

// The owner takes back what still waits.
func TestWaitingWordsCanBeDropped(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	first := mac.dispatched(1)
	tell(t, h, res.ThreadID, "顺便把标题改短", nil)
	list := wantWaiting(t, h, res.ThreadID, "held", "等它做完就发", "顺便把标题改短")
	if w := webCall(t, h, "DELETE", "/api/v1/followups/"+list[0].ID, nil, nil); w.Code != 200 {
		t.Fatalf("drop: %d %s", w.Code, w.Body)
	}
	wantWaiting(t, h, res.ThreadID, "", "")
	mac.done(first)
	mac.noMore(1)
	if w := webCall(t, h, "DELETE", "/api/v1/followups/"+list[0].ID, nil, nil); w.Code == 200 {
		t.Fatal("dropped twice")
	}
}

// What is said after the stop button is the next thing to do.
func TestWordsSaidAfterTheStopGoOut(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	first := mac.dispatched(1)
	tell(t, h, res.ThreadID, "停之前说的", nil)
	mustStop(t, h, res.ThreadID, "正在停止")
	tell(t, h, res.ThreadID, "停之后说的", nil)
	mac.noMore(1)
	mac.killed(first)
	if next := mac.dispatched(2); next.UserPrompt != "停之后说的" {
		t.Fatalf("%q", next.UserPrompt)
	}
	wantWaiting(t, h, res.ThreadID, "unsent", "没有送到", "停之前说的")
}

// The device has stopped or given up, and Alex is still busy with that turn.
func TestWordsSaidWhileAnEndIsWrittenDownGoOut(t *testing.T) {
	for name, end := range map[string]func(*testing.T, *Hub, *stopDevice, protocol.DispatchCommandParams){
		"stopped": func(t *testing.T, h *Hub, d *stopDevice, cmd protocol.DispatchCommandParams) {
			mustStop(t, h, cmd.ThreadID, "正在停止")
			d.killed(cmd)
		},
		"failed": func(_ *testing.T, _ *Hub, d *stopDevice, cmd protocol.DispatchCommandParams) {
			d.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrProtocol, "message": "exit 1"}))
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
			first := mac.dispatched(1)
			windingUp(h, res.ThreadID, 1)
			end(t, h, mac, first)
			waitForCondition(t, 5*time.Second, func() bool {
				_, status, err := h.store.LastTurn(t.Context(), res.ThreadID)
				turns, _, e := underWay(t.Context(), h, res.ThreadID)
				return err == nil && e == nil && len(turns) == 0 && !domain.SessionStatus(status).UnderWay()
			}, "the turn to be off the list")
			tell(t, h, res.ThreadID, "之后说的", nil)
			windingUp(h, res.ThreadID, -1)
			goOn(t.Context(), h, res.ThreadID, "")
			if next := mac.dispatched(2); next.UserPrompt != "之后说的" {
				t.Fatalf("%q", next.UserPrompt)
			}
		})
	}
}

// A stop takes a moment to put on record. What is said in that moment is said
// after it as well.
func TestWordsSaidWhileTheStopIsRecordedGoOut(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	first := mac.dispatched(1)
	mustStop(t, h, res.ThreadID, "正在停止")
	mac.killed(first)
	waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the turn to be over")
	recording := func(n int) {
		h.mu.Lock()
		h.ending.now[res.ThreadID] = n
		h.mu.Unlock()
	}
	recording(1)
	tell(t, h, res.ThreadID, "换个做法", nil)
	mac.noMore(1)
	recording(0)
	goOn(t.Context(), h, res.ThreadID, "")
	wantWaiting(t, h, res.ThreadID, "", "")
	if next := mac.dispatched(2); next.UserPrompt != "换个做法" {
		t.Fatalf("%q", next.UserPrompt)
	}
}

func restarted(t *testing.T, h *Hub) *Hub {
	t.Helper()
	next := New(h.store, h.vault, h.cfg)
	if _, err := next.RecoverMissionMailboxes(t.Context()); err != nil {
		t.Fatal(err)
	}
	return next
}

// What waits outlasts a restart of Alex, and goes out once.
func TestWaitingWordsOutlastARestart(t *testing.T) {
	t.Run("while the turn runs", func(t *testing.T) {
		h := newTestHub(t)
		mac := newStopDevice(t, h, "mac")
		res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
		first := mac.dispatched(1)
		long := "顺便把标题改短。" + strings.Repeat("字", 9000) + "到此为止"
		tell(t, h, res.ThreadID, long, map[string]any{"effort": "high"})
		mac.drop()
		h = restarted(t, h)
		mac.serve(h)
		mac.connect(first.SessionID)
		wantWaiting(t, h, res.ThreadID, "held", "等它做完就发", long)
		mac.noMore(1)
		mac.done(first)
		if next := mac.dispatched(2); next.UserPrompt != long || next.Effort != "high" {
			t.Fatalf("went out as %d characters at %q", len(next.UserPrompt), next.Effort)
		}
		mac.done(mac.dispatched(2))
		mac.noMore(2)
	})
	// Alex goes away after it has made a turn of the words and before that turn
	// has left for the device.
	t.Run("while their own turn is queued", func(t *testing.T) {
		h := newTestHub(t)
		oneAtATime(t, h)
		mac := newStopDevice(t, h, "mac")
		res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
		first := mac.dispatched(1)
		tell(t, h, res.ThreadID, "顺便把标题改短", nil)
		tell(t, h, res.ThreadID, "再加一个日期", nil)
		chat(t, h, "另一件事", nil)
		mac.done(first)
		other := mac.dispatched(2)
		waitForCondition(t, 3*time.Second, func() bool { return len(waitingIn(t, h, res.ThreadID)) == 1 }, "their turn to be queued")
		mac.drop()
		h = restarted(t, h)
		oneAtATime(t, h)
		mac.serve(h)
		mac.connect(other.SessionID)
		mac.done(other)
		waitForCondition(t, 3*time.Second, func() bool { flushAll(t, h); return mac.count(protocol.MethodDispatchCommand) == 3 }, "the words to go out")
		if next := mac.dispatched(3); next.UserPrompt != "顺便把标题改短" {
			t.Fatalf("%q", next.UserPrompt)
		}
		mac.done(mac.dispatched(3))
		if last := mac.dispatched(4); last.UserPrompt != "再加一个日期" {
			t.Fatal(last.UserPrompt)
		}
		mac.done(mac.dispatched(4))
		flushAll(t, h)
		mac.noMore(4)
		if said := openThread(t, h, res.ThreadID).said(); strings.Count(said, "user: 顺便把标题改短") != 1 {
			t.Fatalf("%s", said)
		}
	})
}

// A device that never says whether it took the words in is asked again under the
// same number, so that they are neither lost nor said twice.
func TestWordsWithoutAnAnswerAreAskedAbout(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", nil)
	first := mac.dispatched(1)
	mac.mu.Lock()
	mac.mute = true
	mac.mu.Unlock()
	mustSteer(t, h, tell(t, h, res.ThreadID, "顺便把标题改短", nil))
	wantWaiting(t, h, res.ThreadID, "sending", "", "顺便把标题改短")
	mac.mu.Lock()
	mac.mute = false
	mac.mu.Unlock()
	flushAll(t, h)
	var once, again protocol.SteerTurnParams
	mac.wait(protocol.MethodSteerTurn, 1, &once)
	mac.wait(protocol.MethodSteerTurn, 2, &again)
	if once.CommandID == "" || once.CommandID != again.CommandID {
		t.Fatalf("asked about %q, then %q", once.CommandID, again.CommandID)
	}
	waitForCondition(t, 3*time.Second, func() bool { return len(waitingIn(t, h, res.ThreadID)) == 0 }, "the words to arrive")
	mac.done(first)
	mac.noMore(1)
}

// The page sends a sentence again when it never learned what became of the
// first try. It is the same sentence.
func TestTheSameSentenceTwiceIsOne(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	send := func(want int, prompt, id string, tid domain.ThreadID) (res SendResult) {
		t.Helper()
		w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": prompt, "harness": "cc", "thread_id": tid, "external_msg_id": id}, nil)
		if w.Code != want {
			t.Fatalf("%s: %d %s", prompt, w.Code, w.Body)
		}
		_ = json.Unmarshal(w.Body.Bytes(), &res)
		return res
	}
	// It is stored, and then the turn does not start.
	breakSessions(t, h, true)
	send(400, "整理值班手册", "web_1", "")
	breakSessions(t, h, false)
	first := send(200, "整理值班手册", "web_1", "")
	cmd := mac.dispatched(1)
	if again := send(200, "整理值班手册", "web_1", ""); again.ThreadID != first.ThreadID {
		t.Fatalf("a second conversation: %+v", again)
	}
	mac.done(cmd)
	send(200, "整理值班手册", "web_1", "") // the answer got lost, not the sentence
	mac.noMore(1)
	if said := openThread(t, h, first.ThreadID).said(); strings.Count(said, "user: ") != 1 {
		t.Fatalf("%s", said)
	}
	if n := threadCount(t, h); n != 1 {
		t.Fatalf("%d conversations", n)
	}
	send(200, "再看一遍", "web_2", first.ThreadID)
	mac.dispatched(2)
	for range 2 { // while it runs
		send(200, "顺便把标题改短", "web_3", first.ThreadID)
	}
	wantWaiting(t, h, first.ThreadID, "held", "", "顺便把标题改短")
}

// A page that was cut off while it was sending has only the number of the
// sentence to ask by. It clears the box if the answer is yes.
func TestAskingWhetherASentenceArrived(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	where := func(number string) string {
		t.Helper()
		w := webCall(t, h, "GET", "/api/v1/chat/said/"+number, nil, viaDomain)
		var at struct {
			ThreadID *string `json:"thread_id"`
		}
		if w.Code != 200 {
			return fmt.Sprint(w.Code)
		}
		if err := json.Unmarshal(w.Body.Bytes(), &at); err != nil || at.ThreadID == nil {
			t.Fatalf("%s: %s", number, w.Body)
		}
		return *at.ThreadID
	}
	first := string(chat(t, h, "整理值班手册", map[string]string{"harness": "cc", "external_msg_id": "web_said"}).ThreadID)
	cmd := mac.dispatched(1)
	mac.works(cmd, "cli-x")
	chat(t, h, "顺便把标题改短", map[string]string{"harness": "cc", "thread_id": first, "external_msg_id": "web_waits"})
	chat(t, h, "这句不要了", map[string]string{"harness": "cc", "thread_id": first, "external_msg_id": "web_dropped"})
	for _, f := range waitingIn(t, h, domain.ThreadID(first)) {
		if f.Text == "这句不要了" {
			if w := webCall(t, h, "DELETE", "/api/v1/followups/"+f.ID, nil, nil); w.Code != 200 {
				t.Fatal(w.Body)
			}
		}
	}
	d.says(decide.Say, "整理值班手册", 0.4)
	if res := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "再加一节交接", "external_msg_id": "web_asked"}, viaDomain); res.Asking == nil {
		t.Fatalf("%+v", res)
	}
	for number, want := range map[string]string{"web_said": first, "web_waits": first, "web_dropped": "404", "web_asked": "", "web_never": "404"} {
		if got := where(number); got != want {
			t.Errorf("%s: %q, not %q", number, got, want)
		}
	}
}

func breakSessions(t *testing.T, h *Hub, on bool) {
	t.Helper()
	sql := "DROP TRIGGER broken"
	if on {
		sql = "CREATE TRIGGER broken BEFORE INSERT ON sessions BEGIN SELECT RAISE(ABORT,'disk full'); END"
	}
	if _, err := h.store.Writer().ExecContext(t.Context(), sql); err != nil {
		t.Fatal(err)
	}
}

func flushAll(t *testing.T, h *Hub) {
	t.Helper()
	sendWaiting(t.Context(), h)
}
