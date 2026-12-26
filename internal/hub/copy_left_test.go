package hub

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// waits is the row about a conversation among what waits for the owner on his page.
func (r *copyRig) waits(res SendResult) (rows []ProgressItem) {
	r.t.Helper()
	for _, it := range board(r.t, r.h).Owner {
		if it.Thread == res.ThreadID {
			rows = append(rows, it)
		}
	}
	return rows
}

func (r *copyRig) untilItWaits(res SendResult, file string) ProgressItem {
	r.t.Helper()
	var rows []ProgressItem
	waitForCondition(r.t, 30*time.Second, func() bool {
		rows = r.waits(res)
		return len(rows) == 1 && strings.Contains(rows[0].Detail, file)
	}, "to see "+file+" among what waits for him")
	return rows[0]
}

func (r *copyRig) untilItIsGone(res SendResult) {
	r.t.Helper()
	waitForCondition(r.t, 30*time.Second, func() bool { return len(r.waits(res)) == 0 }, "to be through with it")
}

// Two pieces of work go on in one repository, so the second one is done in a copy. What
// it changed is not where he looks for it, and he is told so without opening it.
func TestWhatIsLeftInACopyWaitsForHim(t *testing.T) {
	left := func(t *testing.T) (*copyRig, SendResult, string) {
		r := newCopyRig(t)
		other, _ := r.say("整理台账", nil)
		res, req := r.say("写周报", nil)
		if req.CWD == r.repo {
			t.Fatal("not in a copy")
		}
		r.put(req.CWD, "周报.md", "写好了\n")
		if len(r.waits(res)) != 0 {
			t.Fatal("waits for him while it is being done")
		}
		r.ends(res)
		it := r.untilItWaits(res, "周报.md")
		if it.Phase != phaseCopy || it.Copy != res.SessionID || !strings.Contains(it.Detail, "改动在副本里，还没放回你的目录") || !strings.Contains(it.Detail, "说一声「放回去」") {
			t.Fatalf("%+v", it)
		}
		for _, done := range board(t, r.h).Done {
			if done.Thread == res.ThreadID {
				t.Fatalf("counts as done as well: %+v", done)
			}
		}
		r.ends(other)
		if len(r.waits(other)) != 0 {
			t.Fatal("what is in his directory waits for him")
		}
		return r, res, req.CWD
	}
	for name, over := range map[string]func(r *copyRig, res SendResult){
		"put back": func(r *copyRig, res SendResult) {
			r.calls(res, http.MethodPost, "merge", map[string]any{}, http.StatusOK, `"merged":true`)
		},
		"put back, and the copy stays": func(r *copyRig, res SendResult) {
			r.calls(res, http.MethodPost, "merge", map[string]any{"keep": true}, http.StatusOK, `"merged":true`)
		},
		"dropped": func(r *copyRig, res SendResult) {
			r.calls(res, http.MethodPost, "clean", map[string]any{"force": true, "agreed": "*"}, http.StatusOK, "")
		},
		"put back on his word": func(r *copyRig, res SendResult) {
			res, _ = r.say("放回去", map[string]any{"thread_id": string(res.ThreadID)})
			if refused := r.asksBack(res); refused != "" {
				r.t.Fatal(refused)
			}
			r.ends(res)
		},
		"archived": func(r *copyRig, res SendResult) {
			if w := webCall(r.t, r.h, http.MethodPatch, "/api/v1/threads/"+string(res.ThreadID), map[string]any{"archived": true}, nil); w.Code != http.StatusOK {
				r.t.Fatal(w.Code, w.Body)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, res, _ := left(t)
			over(r, res)
			r.untilItIsGone(res)
		})
	}

	t.Run("put away", func(t *testing.T) {
		r, res, own := left(t)
		if w := webCall(t, r.h, http.MethodPost, "/api/v1/progress/seen", map[string]string{"message_id": r.waits(res)[0].Message}, nil); w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body)
		}
		r.untilItIsGone(res)
		again, _ := r.say("写了几条？只看不改", map[string]any{"thread_id": string(res.ThreadID)})
		r.ends(again)
		noteCopies(t.Context(), r.h, res.ThreadID, "", false) // whatever still asks about it is through by then
		if rows := r.waits(res); len(rows) != 0 {
			t.Fatalf("is back though nothing was changed: %+v", rows)
		}
		again, _ = r.say("再写一份月报", map[string]any{"thread_id": string(res.ThreadID)})
		r.put(own, "月报.md", "也写好了\n")
		r.ends(again)
		if it := r.untilItWaits(res, "月报.md"); !strings.Contains(it.Detail, "周报.md") {
			t.Fatalf("leaves out what it did before: %q", it.Detail)
		}
	})
}

// Alex is to do what is open. What is in a copy is for the owner to take, as before.
func TestWhatIsLeftInACopyIsNotTakenUp(t *testing.T) {
	r := newCopyRig(t)
	res, req := r.say("写周报", map[string]any{"write_intent": true})
	r.put(req.CWD, "周报.md", "写好了\n")
	r.ends(res)
	r.untilItWaits(res, "周报.md")
	self, _ := r.say("把没做完的都做掉", map[string]any{"new_thread": true})
	list, err := openWork(t.Context(), r.h, self.ThreadID, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, it := range list {
		if it.Thread == res.ThreadID {
			if n++; it.next() || !strings.Contains(it.Left, "还没放回你的目录") {
				t.Fatalf("%+v", it)
			}
		}
	}
	if n != 1 {
		t.Fatalf("listed %d times: %+v", n, list)
	}
	r.hand.events <- protocol.AdapterEvent{SessionID: self.SessionID, Kind: "completed"}
}
