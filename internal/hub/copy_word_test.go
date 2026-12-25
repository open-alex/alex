package hub

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// asksBack has the executor of a turn pass the owner's word on, and tells why Alex did
// not take it.
func (r *copyRig) asksBack(res SendResult) string {
	r.t.Helper()
	out, refused := calls(r.t, r.h, protocol.DispatchCommandParams{SessionID: res.SessionID}, ownerRequestTool, map[string]any{"action": "put_back"})
	if note, _ := out["note"].(string); refused == "" && !strings.Contains(note, "还没有放") {
		r.t.Fatalf("the executor hears %q", note)
	}
	return refused
}

// He says that it is to be put back, and it is once the turn he said it to is over.
// What he says meanwhile, if that turn does not hear it, goes on in his own directory.
func TestACopyIsPutBackOnHisWord(t *testing.T) {
	r := newCopyRig(t)
	first, req := r.say("加个命令", map[string]any{"write_intent": true})
	r.put(req.CWD, "new.txt", "x\n")
	r.ends(first)

	res, req := r.say("再加一行，然后放回去", map[string]any{"thread_id": string(first.ThreadID)})
	r.put(req.CWD, "new.txt", "x\ny\n")
	if refused := r.asksBack(res); refused != "" {
		t.Fatal(refused)
	}
	if r.holds(r.repo, "new.txt") {
		t.Fatal("put back while the turn may still write")
	}
	w := webCall(t, r.h, http.MethodPost, "/api/v1/chat/send", map[string]any{"prompt": "接着写说明", "harness": "fake", "effort": "high", "thread_id": string(first.ThreadID)}, nil)
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	r.hand.events <- protocol.AdapterEvent{SessionID: res.SessionID, Kind: "message", Text: "好了"}
	r.hand.events <- protocol.AdapterEvent{SessionID: res.SessionID, Kind: "completed"}
	select {
	case next := <-r.hand.began:
		if next.CWD != r.repo || !r.holds(r.repo, "new.txt") || len(r.copies(res)) != 0 {
			t.Fatalf("goes on in %s", next.CWD)
		}
		r.ends(SendResult{ThreadID: res.ThreadID, SessionID: next.SessionID})
	case <-time.After(30 * time.Second):
		t.Fatal("what he said next never began")
	}
	if n := r.lines(res, "放回去了 1 个文件"); n != 1 {
		t.Fatalf("says so %d times", n)
	}
}

func (r *copyRig) lines(res SendResult, want string) (n int) {
	r.t.Helper()
	list, err := r.h.store.ListMessages(r.t.Context(), res.ThreadID, 100)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, m := range list {
		if m.SenderType == "system" && strings.Contains(m.Content, want) {
			n++
		}
	}
	return n
}

// Whatever keeps it from going is said, and in Feishu too if he asked there: its card is
// closed by then.
func TestACopyThatStaysSaysWhy(t *testing.T) {
	for name, c := range map[string]struct {
		mine, kind, want string
	}{
		"这一轮没做完": {"", "error", "没有放回去：这一轮没有做完。改动还在副本里，要放的话再说一次。"},
		"撞上了":    {"mine\n", "completed", "a.txt 没有放回去"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newCopyRig(t)
			res, req := r.say("改一下，改完放回去", map[string]any{"write_intent": true})
			r.put(req.CWD, "a.txt", "theirs\n")
			if c.mine != "" {
				r.put(r.repo, "a.txt", c.mine)
			}
			if refused := r.asksBack(res); refused != "" {
				t.Fatal(refused)
			}
			if _, err := r.h.store.Writer().ExecContext(t.Context(), `UPDATE system_state SET value=json_set(value,'$.entry','feishu') WHERE key=?`, backKey(res.ThreadID)); err != nil {
				t.Fatal(err)
			}
			r.hand.events <- protocol.AdapterEvent{SessionID: res.SessionID, Kind: c.kind, Text: "broke"}
			waitForCondition(t, 30*time.Second, func() bool { return r.lines(res, c.want) == 1 }, c.want)
			waitForCondition(t, 30*time.Second, func() bool { return r.h.AtRest(t.Context(), res.ThreadID) }, "rest")
			if len(r.copies(res)) != 1 {
				t.Fatal("the copy is gone")
			}
			news, err := r.h.store.UnsentNews(t.Context())
			if err != nil || len(news) != 1 || !strings.Contains(news[0].Text, c.want) {
				t.Fatalf("Feishu gets %+v %v", news, err)
			}
		})
	}
}

func TestNothingToPutBack(t *testing.T) {
	r := newCopyRig(t)
	res, _ := r.say("放回去", nil)
	if refused := r.asksBack(res); !strings.Contains(refused, "这条对话没有副本") {
		t.Fatalf("%q", refused)
	}
	r.ends(res)
	if w, asked := backAsked(t.Context(), r.h, domain.ThreadID(res.ThreadID)); asked {
		t.Fatalf("%+v", w)
	}
}
