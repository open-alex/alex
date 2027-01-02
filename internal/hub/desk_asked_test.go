package hub

import (
	"net/http"
	"testing"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// One reply asked him a question with buttons, put the same down as something for him to do,
// and its own next step as well. He read three rows of one matter, and two of them told him
// nothing that he could do.
func TestAnOpenQuestionSaysItOnce(t *testing.T) {
	r := newChoiceRig(t)
	const same, other, next, before = "定下先发哪一版", "把测试账号的密码改掉", "发完以后核对下载", "看旧版还有没有人用"
	res := r.begins("发布导出功能")
	wrap := func(args map[string]any) {
		t.Helper()
		args["action"] = "wrap"
		if got := r.calls(res.SessionID, "alex_owner_request", args); !got.Allowed {
			t.Fatalf("%+v", got)
		}
	}
	// He was asked for this one before, and now the conversation sees to it itself.
	wrap(map[string]any{"need_owner": []string{before}})
	r.device(res, protocol.EventAssistantMessage, map[string]any{"text": "先看看旧版。"})
	r.finish(res)
	res = r.say(res.ThreadID, "你自己看")
	nextDispatch(t, r.to)
	wrap(map[string]any{"need_owner": []string{same, other}, "pending": []string{next, before}})
	id := r.asks(res)

	rows := func() map[string]deskMatter {
		t.Helper()
		out := map[string]deskMatter{}
		for _, row := range homeRows(t, r.h) {
			if row.Thread == res.ThreadID && (row.State == resultOwner || row.State == resultFailed) {
				out[row.Title] = row
			}
		}
		return out
	}
	if got := rows(); got[next].ID != "" || got[before].ID != "" || got[same].ID == "" || got[other].ID == "" || len(got) != 3 {
		t.Fatalf("what it does itself waits for his answer, and nobody has compared the rest: %+v", got)
	}
	from := must(r.h.store.GetThread(t.Context(), res.ThreadID)).Title
	question := must(r.h.store.GetChoice(t.Context(), id)).Question
	d := compares(t, r.h, [2]decide.ToDo{{From: from, Asks: question}, {From: from, Asks: same}})
	compareAsks(t.Context(), r.h)
	if got := rows(); got[same].ID != "" || got[other].State != resultOwner || len(got) != 2 {
		t.Fatalf("the same once, and another thing still there: %+v", got)
	}
	asked := d.asked
	if compareAsks(t.Context(), r.h); asked != 2 || d.asked != asked { // with what is still his to do
		t.Fatalf("compared %d times, then %d", asked, d.asked)
	}

	// He puts the question aside. Nothing that was put down is lost by that.
	if ok, err := r.h.store.EndChoiceByID(t.Context(), id, "dismissed", r.h.now()); err != nil || !ok {
		t.Fatal(ok, err)
	}
	got := rows()
	for _, title := range []string{same, other, next, before} {
		if got[title].ID == "" {
			t.Fatalf("%q is gone with the question: %+v", title, got)
		}
	}
}

// The executor says that he need not do it after all, as it is told to: under the number of what
// it had asked him for, among what it has still to do itself. That was kept as waiting for him.
func TestWhatIsTakenBackNoLongerWaitsForHim(t *testing.T) {
	r := newChoiceRig(t)
	const login, back = "在打开的窗口里登录一次", "暂时不用登录，登了也用不上"
	res := r.begins("看看真实首页")
	wrap := func(args map[string]any) {
		t.Helper()
		args["action"] = "wrap"
		if got := r.calls(res.SessionID, "alex_owner_request", args); !got.Allowed {
			t.Fatalf("%+v", got)
		}
		r.device(res, protocol.EventAssistantMessage, map[string]any{"text": "看过了。"})
		r.finish(res)
	}
	wrap(map[string]any{"need_owner": []string{login}})
	note := openAsks(t, r.h)[login]
	if note.ID == "" {
		t.Fatalf("he is not asked: %+v", openAsks(t, r.h))
	}
	res = r.say(res.ThreadID, "继续")
	nextDispatch(t, r.to)
	wrap(map[string]any{"pending": []string{store.DeskRemainder{ID: note.ID}.Ref() + " " + back}})
	if got := homeRows(t, r.h)[note.ID]; got.Title != back || got.State != resultFailed || got.Remainder != "pending" {
		t.Fatalf("%+v", got)
	}
}

// Most of his conversations begin at the front desk. He picked an option in one that had left
// the seat and it went on with that, and still he was told to go there and choose.
func TestAPickedOptionIsNotAskedForAgain(t *testing.T) {
	for _, sat := range []bool{false, true} {
		t.Run(map[bool]string{false: "its own", true: "once the desk"}[sat], func(t *testing.T) {
			r := newChoiceRig(t)
			const same, other = "在这里选先发哪一版", "把测试账号的密码改掉"
			res := r.begins("发布导出功能")
			if sat {
				if err := leftSeat(t.Context(), r.h, res.ThreadID); err != nil {
					t.Fatal(err)
				}
			}
			if got := r.calls(res.SessionID, "alex_owner_request", map[string]any{"action": "wrap", "need_owner": []string{same, other}}); !got.Allowed {
				t.Fatalf("%+v", got)
			}
			id := r.asks(res)
			asked := func(want ...string) {
				t.Helper()
				got := openAsks(t, r.h)
				for title, row := range got {
					if row.Remainder == "" {
						delete(got, title) // the question itself
					}
				}
				for _, title := range want {
					if got[title].ID == "" {
						t.Fatalf("%q is not there: %+v", title, got)
					}
				}
				if len(got) != len(want) {
					t.Fatalf("want %q: %+v", want, got)
				}
			}
			asked(same, other)
			if w := r.picks(id, 0); w.Code != http.StatusOK {
				t.Fatal(w.Code, w.Body)
			}
			cmd := nextDispatch(t, r.to)
			asked() // it goes on with his answer

			from := must(r.h.store.GetThread(t.Context(), res.ThreadID)).Title
			question := must(r.h.store.GetChoice(t.Context(), id)).Question
			d := compares(t, r.h, [2]decide.ToDo{{From: from, Asks: question}, {From: from, Asks: same}})
			compareAsks(t.Context(), r.h)
			if d.asked != 2 {
				t.Fatalf("compared %d times", d.asked)
			}
			next := SendResult{ThreadID: res.ThreadID, SessionID: cmd.SessionID}
			r.device(next, protocol.EventAssistantMessage, map[string]any{"text": "第一版发了。"})
			r.finish(next)
			asked(other) // he has chosen, and the password is still his to change
		})
	}
}
