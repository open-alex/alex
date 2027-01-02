package hub

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

// begins has a device say that a turn is under way.
func (d *stopDevice) begins(cmd protocol.DispatchCommandParams) {
	d.t.Helper()
	d.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-" + string(cmd.SessionID)})
}

func TestUnsupportedSteerKeepsTheOriginalOrder(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	first := mac.dispatched(1)
	mac.begins(first)
	tell(t, h, res.ThreadID, "再加一个日期", nil)
	tell(t, h, res.ThreadID, "先别动标题", nil)
	list := waitingIn(t, h, res.ThreadID)
	for range 2 {
		w := webCall(t, h, "POST", "/api/v1/followups/"+list[1].ID+"/now", nil, nil)
		if w.Code != 409 || !strings.Contains(w.Body.String(), noCutIn) {
			t.Fatalf("unsupported: %d %s", w.Code, w.Body)
		}
	}
	if mac.count(protocol.MethodInterruptTurn) != 0 || mac.count(protocol.MethodSteerTurn) != 0 {
		t.Fatal("unsupported click changed the running turn")
	}
	mac.done(first)
	for i, text := range []string{"再加一个日期", "先别动标题"} {
		got := mac.dispatched(i + 2)
		if got.UserPrompt != text {
			t.Fatal(got.UserPrompt)
		}
		mac.done(got)
	}
}

// Codex takes them in without a stop, although others wait before them.
func TestWordsThatCannotWaitAreHeard(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", nil)
	first := mac.dispatched(1)
	mac.begins(first)
	tell(t, h, res.ThreadID, "想仔细一点", map[string]any{"effort": "high"})
	tell(t, h, res.ThreadID, "先别动标题", nil)
	list := wantWaiting(t, h, res.ThreadID, "held", "等它做完就发", "想仔细一点", "先别动标题")
	if w := webCall(t, h, "POST", "/api/v1/followups/"+list[1].ID+"/stop-next/"+first.CommandID, nil, nil); w.Code != 409 {
		t.Fatalf("steerable turn accepted a stop: %d", w.Code)
	}
	if w := webCall(t, h, "POST", "/api/v1/followups/"+list[1].ID+"/now", nil, nil); w.Code != 200 {
		t.Fatalf("now: %d %s", w.Code, w.Body)
	}
	var p protocol.SteerTurnParams
	if mac.wait(protocol.MethodSteerTurn, 1, &p); p.Prompt != "先别动标题" || mac.count(protocol.MethodInterruptTurn) != 0 {
		t.Fatalf("%+v", p)
	}
	wantWaiting(t, h, res.ThreadID, "held", "等它做完就发", "想仔细一点")
}

// A picture goes into the running turn with the words about it. Where it cannot,
// the owner is told why and both keep their place.
func TestWordsWithAPictureAreHeard(t *testing.T) {
	for name, tc := range map[string]struct {
		old  bool
		deaf *protocol.WireError
		why  string
	}{
		"taken":       {},
		"old device":  {old: true, why: "版本太旧"},
		"not fetched": {deaf: &protocol.WireError{Code: protocol.CodeNoFiles, Message: "files not fetched"}, why: "附件没有传到设备上"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			h.assets = feishu.NewAssetStore(h.store, t.TempDir(), 0)
			picture, err := h.assets.Store(t.Context(), strings.NewReader("png"), "image.png", "image/png", "", "", domain.VisibilityPrivate)
			if err != nil {
				t.Fatal(err)
			}
			mac := newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) { d.old, d.deaf = tc.old, tc.deaf })
			res := chat(t, h, "整理值班手册", nil)
			first := mac.dispatched(1)
			mac.begins(first)
			tell(t, h, res.ThreadID, "标题照这张图改", map[string]any{"asset_ids": []string{picture.ID}})
			w := webCall(t, h, "POST", "/api/v1/followups/"+waitingIn(t, h, res.ThreadID)[0].ID+"/now", nil, nil)
			if tc.why != "" {
				if w.Code != 409 || !strings.Contains(w.Body.String(), tc.why) || tc.old && mac.count(protocol.MethodSteerTurn) != 0 {
					t.Fatalf("refused with %d %s", w.Code, w.Body)
				}
				mac.done(first)
				if next := mac.dispatched(2); next.UserPrompt != "标题照这张图改" || len(next.Attachments) != 1 || next.Attachments[0].ID != picture.ID {
					t.Fatalf("then it got %q with %+v", next.UserPrompt, next.Attachments)
				}
				return
			}
			if w.Code != 200 {
				t.Fatalf("now: %d %s", w.Code, w.Body)
			}
			var p protocol.SteerTurnParams
			if mac.wait(protocol.MethodSteerTurn, 1, &p); p.Prompt != "标题照这张图改" || len(p.Attachments) != 1 || p.Attachments[0].ID != picture.ID {
				t.Fatalf("heard %+v", p)
			}
			said, err := h.store.ListMessages(t.Context(), res.ThreadID, 20)
			if err != nil || !slices.ContainsFunc(said, func(m domain.Message) bool {
				return m.Content == "标题照这张图改" && len(m.Attachments) == 1 && m.Attachments[0].ID == picture.ID
			}) {
				t.Fatalf("the picture is not in the conversation: %+v (%v)", said, err)
			}
			h.mu.Lock()
			kept := slices.Clone(h.turnPrompt[first.SessionID].assets)
			h.mu.Unlock()
			if !slices.Contains(kept, picture.ID) {
				t.Fatalf("another executor would take over with %v", kept)
			}
		})
	}
}

// Put behind work it has nothing to do with, a sentence begins its own conversation. The
// work goes on, and the sentence is done once.
func TestWaitingWordsBeginAConversationOfTheirOwn(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	first := mac.dispatched(1)
	tell(t, h, res.ThreadID, "查一下明天的天气", map[string]any{"external_msg_id": "w-1"})
	id := waitingIn(t, h, res.ThreadID)[0].ID
	w := webCall(t, h, "POST", "/api/v1/followups/"+id+"/apart", nil, nil)
	var out SendResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.ThreadID == "" || out.ThreadID == res.ThreadID {
		t.Fatalf("apart: %d %s", w.Code, w.Body)
	}
	next := mac.dispatched(2)
	if next.SessionID == first.SessionID || !strings.HasPrefix(next.UserPrompt, "查一下明天的天气") || !strings.Contains(next.UserPrompt, "整理值班手册") {
		t.Fatalf("%s got %q", next.SessionID, next.UserPrompt)
	}
	if mac.count(protocol.MethodInterruptTurn) != 0 {
		t.Fatal("the running turn was touched")
	}
	wantWaiting(t, h, res.ThreadID, "", "")
	if said := openThread(t, h, out.ThreadID).said(); !strings.HasPrefix(said, "user: 查一下明天的天气") || strings.Contains(said, "整理值班手册") {
		t.Fatalf("the new one reads\n%s", said)
	}
	if s := openThread(t, h, res.ThreadID).Session.Status; s != domain.SessionRunning && s != domain.SessionStarting {
		t.Fatalf("the old one is %s", s)
	}
	if w := webCall(t, h, "POST", "/api/v1/followups/"+id+"/apart", nil, nil); w.Code == 200 {
		t.Fatal("begun twice")
	}
	mac.done(first)
	mac.noMore(2)
}

func TestClaudeStopNext(t *testing.T) {
	for _, refused := range []bool{false, true} {
		t.Run(map[bool]string{false: "accepted", true: "refused"}[refused], func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac", runs(domain.HarnessCC), func(d *stopDevice, _ *domain.Node) {
				if refused {
					d.refuse = "still running"
				}
			})
			res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
			a := mac.dispatched(1)
			tell(t, h, res.ThreadID, "补日期", nil)
			tell(t, h, res.ThreadID, "先别动标题", nil)
			list := followupsIn(t.Context(), h, res.ThreadID)
			path := "/api/v1/followups/" + list[1].ID + "/stop-next/"
			stop := func(id string) int { return webCall(t, h, "POST", path+id, nil, nil).Code }
			if list[1].Now || list[1].StopNext != "" || stop(a.CommandID) == 200 {
				t.Fatal("no resume ref")
			}
			mac.begins(a)
			list = followupsIn(t.Context(), h, res.ThreadID)
			if list[1].Now || list[1].StopNext != a.CommandID || stop("old") == 200 || webCall(t, h, "POST", path+a.CommandID, nil, notThePage).Code != 403 || mac.count(protocol.MethodInterruptTurn) != 0 {
				t.Fatal(list)
			}
			if code := stop(a.CommandID); (code == 200) == refused {
				t.Fatal(code)
			}
			if p := mac.stopped(1); p.SessionID != a.SessionID || p.Reason != "now" {
				t.Fatal(p)
			}
			mac.noMore(1)
			want, next := "先别动标题", "补日期"
			if refused {
				mac.done(a)
				want, next = next, want
			} else {
				if stop(a.CommandID) == 200 || mac.count(protocol.MethodInterruptTurn) != 1 {
					t.Fatal("duplicate stop")
				}
				mac.killed(a)
			}
			b := mac.dispatched(2)
			if b.UserPrompt != want || b.SessionID != a.SessionID || b.ResumeRef == "" {
				t.Fatal(b)
			}
			mac.done(b)
			if c := mac.dispatched(3); c.UserPrompt != next {
				t.Fatal(c)
			}
			mac.noMore(3)
		})
	}
}
