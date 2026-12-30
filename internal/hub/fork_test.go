package hub

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

type branchDesk struct {
	t    *testing.T
	h    *Hub
	mac  *stopDevice
	seen int
}

func newBranchDesk(t *testing.T) *branchDesk {
	h, mac := ownerDesk(t)
	inSettings(t, h, "auto")
	mac.runs = append(mac.runs, domain.HarnessCodex)
	mac.drop()
	mac.connect()
	h.nodes.mu.Lock()
	h.nodes.conns[mac.id].forks = true
	h.nodes.mu.Unlock()
	return &branchDesk{t: t, h: h, mac: mac}
}

// says sends a sentence from the conversation page and has the device answer it.
func (d *branchDesk) says(body map[string]any, answer string) (SendResult, protocol.DispatchCommandParams, domain.MessageID) {
	d.t.Helper()
	w := webCall(d.t, d.h, "POST", "/api/v1/chat/send", body, viaDomain)
	var res SendResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
		d.t.Fatalf("%v: %d %s", body, w.Code, w.Body)
	}
	d.seen++
	cmd := d.mac.dispatched(d.seen)
	ref := "native-" + string(cmd.SessionID)
	d.mac.works(cmd, ref)
	d.mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": answer, "turn": "after " + answer}))
	d.mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	list, err := d.h.store.ListMessages(d.t.Context(), res.ThreadID, 100)
	if err != nil || list[len(list)-1].Content != answer {
		d.t.Fatalf("%+v %v", list, err)
	}
	return res, cmd, list[len(list)-1].ID
}

func (d *branchDesk) page(path string) map[string]any {
	d.t.Helper()
	w := webCall(d.t, d.h, "GET", path, nil, viaDomain)
	var out map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		d.t.Fatalf("%s: %d %s", path, w.Code, w.Body)
	}
	return out
}

func spokenIn(page map[string]any) string {
	raw, _ := json.Marshal(page["branch"])
	return string(raw)
}

func TestABranchKnowsWhatWasSaidUpToItsAnswer(t *testing.T) {
	d := newBranchDesk(t)
	from, one, first := d.says(map[string]any{"prompt": "暗号是红狐", "harness": "cc"}, "记住了红狐")
	d.says(map[string]any{"prompt": "再记一个蓝鲸", "thread_id": from.ThreadID}, "记住了蓝鲸")

	before := d.page("/api/v1/branches/" + string(first))
	if got := spokenIn(before); !strings.Contains(got, "记住了红狐") || strings.Contains(got, "蓝鲸") {
		t.Fatalf("%s", got)
	}
	if n := threadCount(t, d.h); n != 1 {
		t.Fatalf("looking at it began a conversation: %d", n)
	}

	to, cmd, answer := d.says(map[string]any{"prompt": "换个方案试试", "fork": first}, "换好了")
	if to.ThreadID == from.ThreadID || cmd.SessionID == one.SessionID || cmd.ResumeRef != "" || cmd.Harness != one.Harness {
		t.Fatalf("%+v", cmd)
	}
	if cmd.Fork == nil || cmd.Fork.Session != one.SessionID || cmd.Fork.Ref != "native-"+string(one.SessionID) || cmd.Fork.At != "after 记住了红狐" {
		t.Fatalf("%+v", cmd.Fork)
	}
	if note := cmd.Fork.Note; !strings.Contains(note, "暗号是红狐") || strings.Contains(note, "蓝鲸") {
		t.Fatalf("for a device that cannot open it: %s", note)
	}
	if strings.Contains(cmd.LedgerBlock, "记住了红狐") || !strings.Contains(cmd.LedgerBlock, "分出了这条新对话") {
		t.Fatalf("it is told twice, or not where it is: %s", cmd.LedgerBlock)
	}
	if cmd.EarlierSession != one.SessionID {
		t.Fatalf("the files are in the directory of %s, not %q", one.SessionID, cmd.EarlierSession)
	}
	if got := spokenIn(d.page("/api/v1/threads/" + string(to.ThreadID))); !strings.Contains(got, "暗号是红狐") || strings.Contains(got, "蓝鲸") {
		t.Fatalf("%s", got)
	}

	// It goes on in its own session, and the other one in that it had.
	_, next, _ := d.says(map[string]any{"prompt": "继续", "thread_id": to.ThreadID}, "继续了")
	if next.SessionID != cmd.SessionID || next.Fork != nil || next.ResumeRef != "native-"+string(cmd.SessionID) {
		t.Fatalf("%+v", next)
	}
	_, back, _ := d.says(map[string]any{"prompt": "原来那边继续", "thread_id": from.ThreadID}, "好的")
	if back.SessionID != one.SessionID || back.Fork != nil {
		t.Fatalf("%+v", back)
	}

	// Whoever takes the branch over hears also of what was said before it.
	_, other, _ := d.says(map[string]any{"prompt": "从头接着做", "thread_id": to.ThreadID, "harness": "codex", "node": "mac"}, "接着做了")
	if got := other.LedgerBlock; !strings.Contains(got, "记住了红狐") || !strings.Contains(got, "换个方案试试") || strings.Contains(got, "蓝鲸") {
		t.Fatalf("%s", got)
	}

	// And so does a branch of the branch.
	_, again, _ := d.says(map[string]any{"prompt": "再分一次", "fork": answer}, "分了")
	if again.Fork == nil || again.Fork.Session != cmd.SessionID || !strings.Contains(again.Fork.Note, "暗号是红狐") {
		t.Fatalf("%+v", again.Fork)
	}
}

func TestABranchThatCannotForkSaysSo(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(d *branchDesk, answer domain.MessageID, body map[string]any)
		why    string
	}{
		"another executor": {func(_ *branchDesk, _ domain.MessageID, body map[string]any) {
			body["harness"], body["node"] = "codex", "mac"
		}, "执行器从 Claude Code 换成了 Codex"},
		"an answer from before": {func(d *branchDesk, answer domain.MessageID, _ map[string]any) {
			if err := d.h.store.SetSystemState(d.t.Context(), forkPointKey(answer), ""); err != nil {
				d.t.Fatal(err)
			}
		}, "没有留下可以接上的位置"},
		"an old device program": {func(d *branchDesk, _ domain.MessageID, _ map[string]any) {
			d.h.nodes.mu.Lock()
			d.h.nodes.conns[d.mac.id].forks = false
			d.h.nodes.mu.Unlock()
		}, "没有留下可以接上的位置"},
	} {
		t.Run(name, func(t *testing.T) {
			d := newBranchDesk(t)
			_, _, answer := d.says(map[string]any{"prompt": "暗号是红狐", "harness": "cc"}, "记住了红狐")
			body := map[string]any{"prompt": "接着说", "fork": answer}
			tc.change(d, answer, body)
			to, cmd, _ := d.says(body, "好")
			if cmd.Fork != nil || !strings.Contains(cmd.LedgerBlock, "记住了红狐") {
				t.Fatalf("%+v\n%s", cmd.Fork, cmd.LedgerBlock)
			}
			if told := whyNew(t.Context(), d.h, cmd.SessionID); !strings.Contains(told, tc.why) {
				t.Fatalf("%s is told: %s", to.ThreadID, told)
			}
		})
	}
}

// A new conversation has rights that what others take part in has not.
func TestOnlyTheOwnersOwnAnswersBranch(t *testing.T) {
	d := newBranchDesk(t)
	from, _, answer := d.says(map[string]any{"prompt": "暗号是红狐", "harness": "cc"}, "记住了红狐")
	refused := func(body map[string]any) {
		t.Helper()
		body["prompt"] = "接着说"
		if w := webCall(t, d.h, "POST", "/api/v1/chat/send", body, viaDomain); w.Code == 200 {
			t.Fatalf("%v: %s", body, w.Body)
		}
	}
	list, err := d.h.store.ListMessages(t.Context(), from.ThreadID, 10)
	if err != nil {
		t.Fatal(err)
	}
	refused(map[string]any{"fork": "msg_none"})
	refused(map[string]any{"fork": list[0].ID}) // his own words, not an answer
	if _, err := d.h.store.Writer().ExecContext(t.Context(), `UPDATE chats SET trust_domain='ext:group' WHERE id=(SELECT chat_id FROM threads WHERE id=?)`, from.ThreadID); err != nil {
		t.Fatal(err)
	}
	refused(map[string]any{"fork": answer})
	if w := webCall(t, d.h, "GET", "/api/v1/branches/"+string(answer), nil, viaDomain); w.Code == 200 {
		t.Fatalf("%s", w.Body)
	}
	d.mac.noMore(d.seen)
}

func TestASideQuestionDoesNotTakeOverTheWork(t *testing.T) {
	d := newBranchDesk(t)
	from, _, first := d.says(map[string]any{"prompt": "暗号是红狐", "harness": "cc"}, "记住了红狐")
	side, cmd, _ := d.says(map[string]any{"prompt": "暗号是哪种动物", "fork": first, "side": true}, "狐狸")
	if side.ThreadID == from.ThreadID || cmd.Fork == nil || !strings.Contains(cmd.LedgerBlock, "旁支提问") {
		t.Fatalf("%+v", cmd)
	}
	_, cmd, _ = d.says(map[string]any{"prompt": "换个方案试试", "fork": first}, "换好了")
	if strings.Contains(cmd.LedgerBlock, "旁支提问") {
		t.Fatalf("a branch goes on with the work: %s", cmd.LedgerBlock)
	}
}

// He may rewrite what he said in either of the two. The other one keeps what it had.
func TestABranchAndWordsSaidAnew(t *testing.T) {
	d := newBranchDesk(t)
	from, one, first := d.says(map[string]any{"prompt": "暗号是红狐", "harness": "cc"}, "记住了红狐")
	to, _, _ := d.says(map[string]any{"prompt": "分支里第一句", "fork": first}, "分支答了")
	words := func(tid domain.ThreadID, text string) domain.MessageID {
		t.Helper()
		list, err := d.h.store.ListMessages(t.Context(), tid, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range list {
			if m.SenderType == "user" && m.Content == text {
				return m.ID
			}
		}
		t.Fatalf("no %q in %+v", text, list)
		return ""
	}

	_, again, _ := d.says(map[string]any{"prompt": "改过的第一句", "thread_id": to.ThreadID, "replaces": words(to.ThreadID, "分支里第一句")}, "重新答了")
	if again.Fork == nil || again.Fork.Session != one.SessionID || again.Fork.At != "after 记住了红狐" || strings.Contains(again.Fork.Note, "分支里第一句") {
		t.Fatalf("it does not begin where it was branched off: %+v\n%s", again.Fork, again.LedgerBlock)
	}

	d.says(map[string]any{"prompt": "暗号是白鹿", "thread_id": from.ThreadID, "replaces": words(from.ThreadID, "暗号是红狐")}, "记住了白鹿")
	if got := spokenIn(d.page("/api/v1/threads/" + string(to.ThreadID))); !strings.Contains(got, "记住了红狐") || strings.Contains(got, "记住了白鹿") {
		t.Fatalf("%s", got)
	}
	_, other, _ := d.says(map[string]any{"prompt": "换人接着", "thread_id": to.ThreadID, "harness": "codex", "node": "mac"}, "接着了")
	if got := other.LedgerBlock; !strings.Contains(got, "记住了红狐") || strings.Contains(got, "记住了白鹿") || strings.Contains(got, "分支里第一句") {
		t.Fatalf("%s", got)
	}
	if w := webCall(t, d.h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "再分", "fork": first}, viaDomain); w.Code == 200 {
		t.Fatalf("branched off at an answer that does not count any more: %s", w.Body)
	}
}
