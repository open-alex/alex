package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func (s *resumeSite) anew(tid domain.ThreadID, old domain.MessageID, text string) (int, SendResult) {
	s.Helper()
	w := webCall(s.T, s.hub.Load(), "POST", "/api/v1/chat/send", map[string]string{"prompt": text, "thread_id": string(tid), "replaces": string(old), "cwd": "."}, viaLocal)
	var res SendResult
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	return w.Code, res
}

func (s *resumeSite) mine(tid domain.ThreadID, text string) domain.MessageID {
	s.Helper()
	for _, m := range openThread(s.T, s.hub.Load(), tid).Messages {
		if m.SenderType == "user" && m.Content == text {
			return m.ID
		}
	}
	s.Fatalf("%q is not there", text)
	return ""
}

func said(v stopView) string {
	var all []string
	for _, m := range v.Messages {
		if m.SenderType == "user" {
			all = append(all, m.Content)
		}
	}
	return strings.Join(all, "|")
}

// What he said after a sentence that he says anew is gone from the page, from what
// the executor knows and from the search.
func TestASentenceSaidAnewTakesTheRestAlong(t *testing.T) {
	for _, harness := range []domain.HarnessKind{domain.HarnessCC, domain.HarnessCodex, domain.HarnessAgy, domain.HarnessPi} {
		t.Run(string(harness), func(t *testing.T) {
			s := newResumeSite(t, "本机", harness)
			first := s.say("", "端口用八千零八十")
			tid := first.ThreadID
			s.ends(tid, domain.SessionCompleted)
			for _, text := range []string{"域名用红狐", "再加上蓝鲸"} {
				s.say(tid, text)
				s.ends(tid, domain.SessionCompleted)
			}
			code, res := s.anew(tid, s.mine(tid, "域名用红狐"), "域名用白鹭")
			if code != http.StatusOK || res.ThreadID != tid || res.Held {
				t.Fatalf("%d %+v", code, res)
			}
			v := s.ends(tid, domain.SessionCompleted)
			if got := said(v); got != "端口用八千零八十|域名用白鹭" {
				t.Fatalf("the page has %s", got)
			}
			answer := v.Messages[len(v.Messages)-1].Content
			if !strings.Contains(answer, "白鹭") || strings.Contains(answer, "红狐") || strings.Contains(answer, "蓝鲸") {
				t.Fatalf("the executor heard %s", answer)
			}
			told := s.read("told")
			if last := strings.Join(told[max(0, len(told)-60):], " "); !strings.Contains(last, "八千零八十") {
				t.Errorf("it does not know what was said before: %s", last)
			}
			// It goes on from there like any other conversation.
			s.say(tid, "继续")
			if v = s.ends(tid, domain.SessionCompleted); !strings.Contains(v.Messages[len(v.Messages)-1].Content, "白鹭") {
				t.Errorf("went on with %s", v.Messages[len(v.Messages)-1].Content)
			}
			hits, err := s.hub.Load().store.ListMessages(t.Context(), tid, 100)
			if err != nil || strings.Contains(said(stopView{Messages: hits}), "红狐") {
				t.Errorf("still listed: %v", err)
			}
		})
	}
}

func TestTheFirstSentenceSaidAnewNamesTheConversation(t *testing.T) {
	s := newResumeSite(t, "本机", domain.HarnessCC)
	tid := s.say("", "整理值班手册").ThreadID
	s.ends(tid, domain.SessionCompleted)
	old := s.mine(tid, "整理值班手册")
	if code, _ := s.anew(tid, old, "核对发布清单"); code != http.StatusOK {
		t.Fatal(code)
	}
	v := s.ends(tid, domain.SessionCompleted)
	if v.Thread.Title != "核对发布清单" || said(v) != "核对发布清单" || len(v.Messages) != 2 {
		t.Fatalf("%q %+v", v.Thread.Title, v.Messages)
	}
	if code, _ := s.anew(tid, old, "又改一次"); code == http.StatusOK {
		t.Error("a sentence that is gone was said anew")
	}
	if got := said(openThread(t, s.hub.Load(), tid)); got != "核对发布清单" {
		t.Errorf("refused, and still changed to %s", got)
	}
}

func TestASentenceIsSaidAnewWhileItIsWorkedOn(t *testing.T) {
	for _, harness := range []domain.HarnessKind{domain.HarnessCC, domain.HarnessCodex} {
		t.Run(string(harness), func(t *testing.T) {
			s := newResumeSite(t, "本机", harness)
			tid := s.say("", "端口用八千零八十").ThreadID
			s.ends(tid, domain.SessionCompleted)
			s.mood("busy")
			s.say(tid, "域名用红狐")
			waitForCondition(t, restPatience, func() bool { return len(s.turns()) == 2 }, "the turn to begin")
			if harness == domain.HarnessCC {
				s.say(tid, "再加上蓝鲸") // waits
			}
			s.mood("fine")
			if code, res := s.anew(tid, s.mine(tid, "域名用红狐"), "域名用白鹭"); code != http.StatusOK || res.Held {
				t.Fatalf("%d %+v", code, res)
			}
			v := s.ends(tid, domain.SessionCompleted)
			if got := said(v); got != "端口用八千零八十|域名用白鹭" {
				t.Fatalf("the page has %s", got)
			}
			if left, _ := s.hub.Load().store.Followups(t.Context(), tid); len(left) > 0 {
				t.Errorf("still waits: %+v", left)
			}
		})
	}
}

// A sentence that does not get out leaves everything as it was.
func TestNothingIsLostIfItCannotBeSaidAnew(t *testing.T) {
	s := newResumeSite(t, "本机", domain.HarnessCC)
	tid := s.say("", "整理值班手册").ThreadID
	s.ends(tid, domain.SessionCompleted)
	s.say(tid, "继续")
	before := s.ends(tid, domain.SessionCompleted)
	s.shut.Store(true)
	s.leave()
	code, res := s.anew(tid, s.mine(tid, "整理值班手册"), "核对发布清单")
	after := openThread(t, s.hub.Load(), tid)
	if code == http.StatusOK {
		if !res.Held && !res.Queued {
			t.Fatalf("%+v", res)
		}
		return
	}
	if said(after) != said(before) || after.Thread.Title != before.Thread.Title || len(after.Messages) != len(before.Messages) {
		t.Fatalf("%q %s, want %q %s", after.Thread.Title, said(after), before.Thread.Title, said(before))
	}
}

// Where the executor can cut its session off, it keeps what was said before that word
// for word. After a turn that broke off there is no such place, and a note has to do.
func TestASentenceSaidAnewCutsTheSessionOff(t *testing.T) {
	h, mac := ownerDesk(t)
	inSettings(t, h, "auto")
	h.nodes.mu.Lock()
	h.nodes.conns[mac.id].forks = true
	h.nodes.mu.Unlock()
	var tid domain.ThreadID
	n := 0
	say := func(text, turn string) domain.SessionID {
		t.Helper()
		tid = sayOnWeb(viaLocal)(t, h, tid, text).ThreadID
		n++
		cmd := mac.dispatched(n)
		mac.works(cmd, "native")
		mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "好", "turn": turn}))
		mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
		settled(t, h, tid)
		return cmd.SessionID
	}
	anew := func(old, text string) protocol.DispatchCommandParams {
		t.Helper()
		var id domain.MessageID
		for _, m := range openThread(t, h, tid).Messages {
			if m.SenderType == "user" && m.Content == old {
				id = m.ID
			}
		}
		speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": text, "thread_id": string(tid), "replaces": string(id)}, viaLocal)
		n++
		return mac.dispatched(n)
	}
	sid := say("端口用八千零八十", "turn-1")
	say("域名用红狐", "turn-2")
	say("再加上蓝鲸", "turn-3")
	cmd := anew("域名用红狐", "域名用白鹭")
	if cmd.Fork == nil || cmd.Fork.Session != sid || cmd.Fork.Ref != "native" || cmd.Fork.At != "turn-1" || cmd.ResumeRef != "" || cmd.SessionID == sid {
		t.Fatalf("%+v", cmd)
	}
	if !strings.Contains(cmd.Fork.Note, "八千零八十") || strings.Contains(cmd.Fork.Note+cmd.LedgerBlock, "红狐") || strings.Contains(cmd.LedgerBlock, "交接单") {
		t.Errorf("told %s\n%s", cmd.Fork.Note, cmd.LedgerBlock)
	}
	mac.works(cmd, "native-2")
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "好", "turn": ""}))
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	settled(t, h, tid)
	say("再写说明", "turn-5")
	if cmd = anew("再写说明", "不写了"); cmd.Fork != nil || !strings.Contains(cmd.LedgerBlock, "白鹭") {
		t.Errorf("no cut is known there: %+v %s", cmd.Fork, cmd.LedgerBlock)
	}
}
