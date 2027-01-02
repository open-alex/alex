package hub

import (
	"testing"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/protocol"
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
	if compareAsks(t.Context(), r.h); asked != 3 || d.asked != asked {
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
