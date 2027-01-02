package hub

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func wrapRows(t *testing.T, h *Hub) map[string]deskMatter {
	t.Helper()
	out := map[string]deskMatter{}
	for _, r := range homeRows(t, h) {
		if r.Remainder != "" {
			if _, ok := out[r.Title]; ok {
				t.Fatalf("duplicate: %s", r.Title)
			}
			out[r.Title] = r
		}
	}
	return out
}

func TestDeskWrapIndependent(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	start := func(n int, tid domain.ThreadID, prompt string) protocol.DispatchCommandParams {
		chat(t, h, prompt, map[string]string{"thread_id": string(tid)})
		cmd := mac.dispatched(n)
		mac.works(cmd, "work")
		return cmd
	}
	cmd := start(1, "", "核对两份报价")
	bad := map[string]any{"action": "wrap", "pending": []string{"写入前应校验整批", " "}}
	if _, why := calls(t, h, cmd, ownerRequestTool, bad); why == "" {
		t.Fatal("accepted empty item")
	}
	if _, why := calls(t, h, cmd, ownerRequestTool, map[string]any{"action": "wrap", "until": "time", "then": "核对"}); why == "" {
		t.Fatal("accepted pretend wake")
	}
	items := map[string]any{"action": "wrap", "pending": []string{"核对含税价", " 比较运费 ", "比较运费"}, "need_owner": []string{"请补充收货地址"}}
	for range 2 {
		asks(t, h, cmd, items)
	}
	mac.answers(cmd, "还有两项没查。")
	next := start(2, cmd.ThreadID, "换个话题，今天几号？")
	asks(t, h, next, map[string]any{"action": "wrap"})
	mac.answers(next, "周四")
	other := start(3, "", "新对话")
	mac.answers(other, "好的")
	if _, err := h.store.FileThread(t.Context(), cmd.ThreadID, other.ThreadID); err != nil {
		t.Fatal(err)
	}
	rows := wrapRows(t, h)
	if len(rows) != 3 || rows["请补充收货地址"].State != resultOwner || rows["核对含税价"].State != resultFailed {
		t.Fatalf("%+v", rows)
	}
	closeOne := func(tid domain.ThreadID, title, action string, how int) {
		t.Helper()
		w := webCall(t, h, http.MethodPatch, "/api/v1/threads/"+string(tid), map[string]any{"settle": action, "remainder_id": rows[title].ID}, viaLocal)
		if w.Code != how {
			t.Fatalf("%d: %s", w.Code, w.Body)
		}
	}
	if w := webCall(t, h, http.MethodPatch, "/api/v1/threads/"+string(cmd.ThreadID), map[string]any{"settle": "complete", "remainder_id": rows["比较运费"].ID}, notThePage); w.Code != 403 {
		t.Fatalf("not owner: %d", w.Code)
	}
	closeOne(other.ThreadID, "比较运费", "complete", 409)
	closeOne(cmd.ThreadID, "比较运费", "complete", 200)
	closeOne(cmd.ThreadID, "比较运费", "shelve", 409)
	closeOne(cmd.ThreadID, "请补充收货地址", "shelve", 200)
	again := start(4, cmd.ThreadID, "继续核对含税价")
	asks(t, h, again, map[string]any{"action": "wrap", "pending": []string{"核对含税价"}})
	mac.answers(again, "还在等报价")
	if got := wrapRows(t, h); len(got) != 1 || got["核对含税价"].ID != rows["核对含税价"].ID {
		t.Fatalf("settled unrelated work: %+v", got)
	}
}

func TestDeskWrapOnlyNewWork(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	var tid domain.ThreadID
	for i, tc := range []struct {
		prompt, kind, tool, target string
		wrap, left                 bool
	}{
		{"只回答", "", "", "", false, false},
		{"看文件", "file", "Read", "a.txt", false, false},
		{"查知识", "mcp", "mcp__alex__alex_kb_read", "", false, false},
		{"编辑文件", "file", "Edit", "a.txt", false, true},
		{"读完了", "", "", "", false, false},
		{"跑命令", "command", "shell", "pwd", false, true},
		{"改完了", "file", "Write", "b.txt", true, false},
	} {
		tid = chat(t, h, tc.prompt, map[string]string{"thread_id": string(tid)}).ThreadID
		cmd := mac.dispatched(i + 1)
		mac.works(cmd, "session")
		if tc.kind != "" {
			mac.event(cmd.SessionID, protocol.EventToolCompleted, ending(cmd, map[string]any{"id": domain.NewID("step"), "tool": tc.tool, "kind": tc.kind, "target": tc.target, "status": "ok"}))
		}
		if tc.wrap {
			asks(t, h, cmd, map[string]any{"action": "wrap"})
		}
		mac.answers(cmd, "我会核对，等你点一下")
		// That it did not say what is left is on record. It has answered, so nothing broke off.
		if got := unaccounted(t, h, tid); slices.Contains(got, tc.prompt) != tc.left {
			t.Fatalf("%s: %q", tc.prompt, got)
		}
		if rows := homeRows(t, h); len(rows) != 1 || rows[string(tid)].State != "replied" {
			t.Fatalf("%s: %+v", tc.prompt, rows)
		}
	}
	mac.noMore(7)
	// Old replies with historical writes are never inspected when the desk opens.
	old := newConversation(t, h, "之前的问答", "completed")
	if _, err := h.store.UpsertToolRun(t.Context(), domain.ToolRun{ThreadID: old, SessionID: "old", Kind: "file", Tool: "Write", Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	if got := unaccounted(t, h, old); len(got) != 0 {
		t.Fatal(got)
	}
}

// unaccounted are the turns of a conversation that changed something and did not say what is left.
func unaccounted(t *testing.T, h *Hub, tid domain.ThreadID) (titles []string) {
	t.Helper()
	for _, d := range must(h.store.DeskRemainders(t.Context(), tid)) {
		if d.Kind == "missing" {
			titles = append(titles, d.Title)
		}
	}
	return titles
}

// A sentence that was moved to a conversation of its own is nothing the one it was said in
// has left undone, whether it was moved before or after that turn was over.
func TestDeskWrapLeavesOutWhatWasMoved(t *testing.T) {
	const bill, letter = "核对八月的账单", "给物业写封信"
	for name, c := range map[string]struct{ midTurn, late bool }{"taken in, moved at once": {true, false}, "taken in, moved later": {true, true}, "a turn of its own": {false, true}} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			mac.drop()
			mac.runs = append(mac.runs, domain.HarnessCodex) // it takes in what is said meanwhile
			mac.connect()
			sorted(t, h).knows(map[string][2]string{letter: {decide.Say, bill}})
			first := chat(t, h, bill, map[string]string{"harness": "codex"})
			cmd, n := mac.dispatched(1), 2
			mac.works(cmd, "cli-bill")
			ends := func() {
				mac.event(cmd.SessionID, protocol.EventToolCompleted, ending(cmd, map[string]any{"id": domain.NewID("step"), "tool": "Edit", "kind": "file", "target": "a.txt", "status": "ok"}))
				mac.answers(cmd, "差 12.5 元。")
				settled(t, h, first.ThreadID)
			}
			if !c.midTurn {
				ends()
			}
			said := atHome(t, h, letter, nil)
			if c.midTurn {
				mustSteer(t, h, said)
			} else {
				cmd, n = mac.dispatched(2), 3
				mac.works(cmd, "cli-bill")
			}
			if c.late {
				ends()
			}
			if code, _, body := move(t, h, routeOf(t, h, first.ThreadID, letter), ""); code != 200 {
				t.Fatal(code, body)
			}
			if !c.late {
				ends()
			}
			mac.answers(mac.dispatched(n), "信写好了。")
			var titles []string
			for _, d := range must(h.store.DeskRemainders(t.Context(), first.ThreadID)) {
				titles = append(titles, d.Title)
			}
			if slices.Contains(titles, letter) || (!c.midTurn || !c.late) && !slices.Equal(titles, []string{bill}) {
				t.Errorf("left undone there: %q", titles)
			}
			var rows []string
			for _, r := range homeRows(t, h) {
				if r.Thread == first.ThreadID {
					rows = append(rows, r.Title)
				}
			}
			if len(rows) != 1 {
				t.Errorf("the list has %q", rows)
			}
		})
	}
}

func TestDeskWrapTextOnly(t *testing.T) {
	for _, harness := range []string{"pi", "agy"} {
		t.Run(harness, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			chat(t, h, "核对运费", map[string]string{"harness": harness, "permission_mode": "plan"})
			cmd := mac.dispatched(1)
			mac.works(cmd, "test")
			frame := wrapFrame(cmd.CommandID)
			if !strings.Contains(cmd.LedgerBlock, frame) {
				t.Fatalf("missing wrap format for %q (%s)", cmd.Harness, cmd.By)
			}
			// Only the current final frame can register notes. Nothing in a
			// quote, a previous turn, or an attempted executable action can.
			th := mustThread(t, h, cmd.ThreadID)
			sess, err := h.store.GetSession(t.Context(), cmd.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			for _, answer := range []string{
				"示例\n" + frame + `{"action":"wrap","pending":["引用"]}` + "\n完",
				"示例\n" + wrapFrame("old") + `{"action":"wrap","pending":["旧的"]}`,
			} {
				if got := textWrap(t.Context(), h, th, sess, cmd.CommandID, answer); got != answer {
					t.Fatal(got)
				}
			}
			// A malformed frame, or one that asks for more than a note, records
			// nothing and still never reaches him.
			for _, raw := range []string{`{"action":"wait","until":"time","seconds":600,"then":"执行"}`, `{"action":"wrap","pending":[`, ""} {
				if got := textWrap(t.Context(), h, th, sess, cmd.CommandID, "示例\n"+frame+raw+"\n"); got != "示例" {
					t.Fatal(got)
				}
			}
			if rows := wrapRows(t, h); len(rows) != 0 {
				t.Fatal(rows)
			}
			mac.answers(cmd, "需要再查。\n"+frame+`{"action":"wrap","pending":["核对运费"],"need_owner":["补充地址"]}`)
			if rows := wrapRows(t, h); len(rows) != 2 || rows["补充地址"].State != resultOwner {
				t.Fatal(rows)
			}
			for _, m := range messagesIn(t, h, cmd.ThreadID) {
				if m.SenderType == "assistant" && m.Content != "需要再查。" {
					t.Fatal(m.Content)
				}
			}
			old := wrapRows(t, h)["补充地址"]
			ref := "#" + old.ID[4:12]
			chat(t, h, "用上次的地址", map[string]string{"thread_id": string(cmd.ThreadID), "harness": harness})
			next := mac.dispatched(2)
			mac.works(next, "test")
			checkOwnerRows(t, h, cmd.ThreadID, 0, 0) // he has just answered, and it is at work with that
			mac.answers(next, "已填好。\n"+wrapFrame(next.CommandID)+`{"action":"wrap","pending":["`+ref+`! 地址已填好"]}`)
			checkOwnerRows(t, h, cmd.ThreadID, 0, 0)
			if row := wrapRows(t, h)["地址已填好"]; row.ID != old.ID || row.State != "replied" {
				t.Fatalf("lost review: %+v", row)
			}
		})
	}
}

func TestDeskWrapGateway(t *testing.T) {
	for _, harness := range []domain.HarnessKind{domain.HarnessCodex, domain.HarnessCC} {
		t.Run(string(harness), func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) { d.runs = []domain.HarnessKind{harness} })
			chat(t, h, "检查报价", map[string]string{"harness": string(harness), "permission_mode": "plan"})
			cmd := mac.dispatched(1)
			mac.works(cmd, "session")
			if _, why := calls(t, h, cmd, ownerRequestTool, map[string]any{"action": "wrap", "need_owner": []string{"补上发票"}, "seconds": 60}); why == "" {
				t.Fatal("unrelated action arguments accepted")
			}
			asks(t, h, cmd, map[string]any{"action": "wrap", "need_owner": []string{"补上发票"}})
			mac.answers(cmd, "需要发票")
			if got := wrapRows(t, h); len(got) != 1 || got["补上发票"].State != resultOwner {
				t.Fatal(got)
			}
			if _, why := calls(t, h, cmd, ownerRequestTool, map[string]any{"action": "wrap", "pending": []string{"迟到"}}); why == "" {
				t.Fatal("ended turn accepted a write")
			}
		})
	}
}

// Another conversation said something in the middle of his turn. What the turn ends with is still
// told, and nothing else is done in his name. A turn that is not his at all tells nothing.
func TestDeskWrapAfterAWordOfAnother(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	tid := chat(t, h, "修好档案页", nil).ThreadID
	cmd := mac.dispatched(1)
	mac.works(cmd, "session")
	asks(t, h, cmd, map[string]any{"action": "wrap", "need_owner": []string{"把开关重开一次"}})
	mac.answers(cmd, "要你开一次。")
	note := wrapRows(t, h)["把开关重开一次"]
	joined := func(cmd protocol.DispatchCommandParams) {
		t.Helper()
		th := mustThread(t, h, cmd.ThreadID)
		more, err := h.store.AppendMessage(t.Context(), domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SenderType: "user", SenderID: "cli", Direction: "inbound", Content: "同一页还有一处"})
		if err != nil {
			t.Fatal(err)
		}
		noteSpeaker(t.Context(), h, SendRequest{by: speaker{Name: "model"}}, more.ID)
	}
	chat(t, h, "开好了", map[string]string{"thread_id": string(tid)})
	cmd = mac.dispatched(2)
	mac.works(cmd, "session")
	joined(cmd)
	if _, why := calls(t, h, cmd, ownerRequestTool, map[string]any{"action": "wait", "until": "time", "seconds": 3600, "then": "核对"}); why == "" {
		t.Fatal("something was done in his name")
	}
	asks(t, h, cmd, map[string]any{"action": "wrap", "pending": []string{"#" + note.ID[4:12] + "! 开关已重开"}})
	mac.answers(cmd, "两处都改了。")
	if got := homeRows(t, h)[note.ID]; got.State == resultOwner {
		t.Fatalf("he is still asked: %+v", got)
	}
}

func TestDeskWrapWake(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	chat(t, h, "稍后核对", nil)
	cmd := mac.dispatched(1)
	mac.works(cmd, "session")
	if _, why := calls(t, h, cmd, ownerRequestTool, map[string]any{"action": "wait", "until": "time", "then": "核对"}); why == "" {
		t.Fatal("accepted wait without a time")
	}
	if p, err := h.progress(t.Context()); err != nil || len(p.Conditions) != 0 {
		t.Fatalf("refused wait created a condition: %+v %v", p.Conditions, err)
	}
	out := asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 3600, "then": "核对含税价"})
	mac.answers(cmd, "登记好了")
	if out["wait_id"] == nil || homeRows(t, h)[out["mission_id"].(string)].State != "waiting" || len(wrapRows(t, h)) != 0 {
		t.Fatalf("wait: %+v %+v", out, homeRows(t, h))
	}
}

// The program on a device lists the tools. One from before the wrap action
// cannot be blamed for not calling it, and is held to it once it is replaced.
func TestDeskWrapNeedsTheDeviceToOfferIt(t *testing.T) {
	for _, old := range []bool{true, false} {
		h := newTestHub(t)
		mac := newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) { d.old = old })
		chat(t, h, "跑命令", nil)
		cmd := mac.dispatched(1)
		mac.works(cmd, "session")
		mac.event(cmd.SessionID, protocol.EventToolCompleted, ending(cmd, map[string]any{"id": "step", "tool": "shell", "kind": "command", "target": "pwd", "status": "ok"}))
		mac.answers(cmd, "跑完了")
		if got := unaccounted(t, h, cmd.ThreadID); (len(got) == 0) != old {
			t.Fatalf("old %v: %+v", old, got)
		}
	}
}

func TestDeskWrapIssuedReferences(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	start := func(n int, tid domain.ThreadID) protocol.DispatchCommandParams {
		chat(t, h, "核对场地", map[string]string{"thread_id": string(tid)})
		cmd := mac.dispatched(n)
		mac.works(cmd, "work")
		return cmd
	}
	first := start(1, "")
	if strings.Contains(first.LedgerBlock, "未了结的登记") {
		t.Fatal("empty list added to prompt")
	}
	asks(t, h, first, map[string]any{"action": "wrap", "need_owner": []string{"请定展览日期"}})
	mac.answers(first, "周六、周日选哪天？")
	old := wrapRows(t, h)["请定展览日期"]
	ref := "#" + old.ID[4:12]
	second := start(2, first.ThreadID)
	if !strings.Contains(second.LedgerBlock, ref+" need_owner") || !strings.Contains(second.LedgerBlock, old.Title) {
		t.Fatalf("no reference in dispatch: %s", second.LedgerBlock)
	}
	for range 2 {
		asks(t, h, second, map[string]any{"action": "wrap", "pending": []string{ref + " 确定开放时间", "预订音响"}})
	}
	mac.answers(second, "请定开放日，音响由我订。")
	now := wrapRows(t, h)["确定开放时间"]
	if now.ID != old.ID || !now.Since.Equal(old.Since) || now.State != resultFailed || len(now.History) != 1 || now.Reply == old.Reply || now.History[0].Reply != old.Reply {
		t.Fatalf("lost identity or provenance, or still his although it was put down as its own: %+v", now)
	}
	if err := h.store.SettleRemainder(t.Context(), first.ThreadID, old.ID, "complete", old.Version); err == nil {
		t.Fatal("stale tab settled newer version")
	}
	other := start(3, "")
	if strings.Contains(other.LedgerBlock, ref) {
		t.Fatal("reference crossed threads")
	}
	asks(t, h, other, map[string]any{"action": "wrap", "pending": []string{ref + "! 假回执"}})
	mac.answers(other, "无关")
	rows := wrapRows(t, h)
	if len(rows) != 3 || rows[ref+"! 假回执"].State != resultFailed || rows["确定开放时间"].State != resultFailed {
		t.Fatalf("foreign reference accepted: %+v", rows)
	}
	last := start(4, first.ThreadID)
	asks(t, h, last, map[string]any{"action": "wrap", "pending": []string{ref + "! 开放日已排定"}})
	mac.answers(last, "排在周日，等你核对。")
	review := wrapRows(t, h)["开放日已排定"]
	if review.ID != old.ID || review.State != "replied" || len(review.History) != 2 {
		t.Fatalf("a report must stay for review: %+v", review)
	}
	if err := h.store.SettleRemainder(t.Context(), first.ThreadID, old.ID, "complete", review.Version); err != nil {
		t.Fatal(err)
	}
	if len(wrapRows(t, h)) != 2 {
		t.Fatal("settlement affected unrelated notes")
	}
}

// Two turns wrote "#ref ! done" and "! done", and what they had done stood under 没做完.
func TestDeskWrapDoneMarkWithASpace(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	chat(t, h, "看板上线", nil)
	first := mac.dispatched(1)
	mac.works(first, "work")
	asks(t, h, first, map[string]any{"action": "wrap", "pending": []string{"上线后核对版本", "! 已查清原因"}})
	mac.answers(first, "在排队。")
	rows := wrapRows(t, h)
	if rows["已查清原因"].State != "replied" || rows["上线后核对版本"].State != resultFailed {
		t.Fatalf("a new note that is done: %+v", rows)
	}
	ref := "#" + rows["上线后核对版本"].ID[4:12]
	chat(t, h, "上线没有", map[string]string{"thread_id": string(first.ThreadID)})
	second := mac.dispatched(2)
	mac.works(second, "work")
	asks(t, h, second, map[string]any{"action": "wrap", "pending": []string{ref + " ! 已上线，版本核对过"}})
	mac.answers(second, "已上线。")
	done := wrapRows(t, h)["已上线，版本核对过"]
	if done.State != "replied" || done.ID != rows["上线后核对版本"].ID {
		t.Fatalf("a space before the mark: %+v", done)
	}
}

// What he had decided, and was marked as done, went on waiting for him.
func TestDeskWrapDoneMarkOnWhatWasHis(t *testing.T) {
	for name, mark := range map[string]string{"behind the number": "! ", "with a space": " ! "} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			chat(t, h, "告警太多", nil)
			first := mac.dispatched(1)
			mac.works(first, "work")
			asks(t, h, first, map[string]any{"action": "wrap", "need_owner": []string{"定下三条规则改不改"}})
			mac.answers(first, "改不改？")
			asked := wrapRows(t, h)["定下三条规则改不改"]
			if asked.State != resultOwner {
				t.Fatalf("%+v", asked)
			}
			chat(t, h, "都改", map[string]string{"thread_id": string(first.ThreadID)})
			second := mac.dispatched(2)
			mac.works(second, "work")
			asks(t, h, second, map[string]any{"action": "wrap", "need_owner": []string{"#" + asked.ID[4:12] + mark + "三处都改了，不用你操作"}})
			mac.answers(second, "都改了。")
			if got := wrapRows(t, h)["三处都改了，不用你操作"]; got.State != "replied" || got.ID != asked.ID {
				t.Fatalf("%+v", wrapRows(t, h))
			}
		})
	}
}

func TestDeskWrapReconcile(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	var tid domain.ThreadID
	for i, title := range []string{"确认展览日期", "确定开放日", "预订音响"} {
		tid = chat(t, h, "核对", map[string]string{"thread_id": string(tid)}).ThreadID
		cmd := mac.dispatched(i + 1)
		mac.works(cmd, "work")
		kind := "pending"
		if i == 0 {
			kind = "need_owner"
		}
		asks(t, h, cmd, map[string]any{"action": "wrap", kind: []string{title}})
		mac.answers(cmd, "请定开放日。")
	}
	before := wrapRows(t, h)
	if len(before) != 3 {
		t.Fatal(before)
	}
	d := newDecider(t)
	d.where = map[string]string{"\"earlier_note\": \"确认展览日期\",\n \"new_note\": \"确定开放日\"": "the same thing open", `"new_note": "预订音响"`: "different things open"}
	// Kept apart by the earlier, stricter question: compared again.
	for _, row := range before {
		if _, err := h.store.Writer().ExecContext(t.Context(), `INSERT INTO desk_groups(item,root,reviewed) VALUES(?,?,1)`, row.ID, row.ID); err != nil {
			t.Fatal(err)
		}
	}
	d.sure = .999
	if err := writeClassifier(t.Context(), h, Classifier{On: true, Candidates: []ClassifierCandidate{{Endpoint: d.url, ModelCandidate: domain.ModelCandidate{Model: "test-model"}}}}); err != nil {
		t.Fatal(err)
	}
	reconcileWraps(t.Context(), h, "")
	reconcileWraps(t.Context(), h, "")
	after := wrapRows(t, h)
	kept := after["确定开放日"]
	if len(after) != 2 || kept.State != resultOwner || kept.ID != before["确认展览日期"].ID || len(kept.History) != 1 || after["预订音响"].ID == "" {
		t.Fatal(after)
	}
	if err := h.store.SettleRemainder(t.Context(), tid, kept.ID, "split", kept.Version); err != nil {
		t.Fatal(err)
	}
	reconcileWraps(t.Context(), h, "")
	if len(wrapRows(t, h)) != 3 {
		t.Fatal("undo was lost")
	}
}

func TestDeskReplyGrouping(t *testing.T) {
	for _, tc := range []struct {
		question, answer, criterion, state string
		sure                               float64
	}{
		{"拟一个参观方案", "方案写好了，请确认后再实施。", "owner is asked", "owner", .99},
		{"打印清单", "还剩最后两页，稍后继续。", "work in scope", "failed", .99},
		{"准备报名表", "报名表已交付。", "requested work", "replied", .99},
		{"闰年几天", "366 天。", "only a factual", "answer_only", .99},
		{"路程多久", "约半小时。", "only a factual", "replied", .55},
	} {
		t.Run(tc.question, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			d := newDecider(t)
			d.where = map[string]string{tc.answer: tc.criterion}
			d.sure = tc.sure
			chat(t, h, tc.question, nil)
			cmd := mac.dispatched(1)
			mac.works(cmd, "work")
			if err := writeClassifier(t.Context(), h, Classifier{On: true, DeskSort: true, Candidates: []ClassifierCandidate{{Endpoint: d.url, ModelCandidate: domain.ModelCandidate{Model: "test-model"}}}}); err != nil {
				t.Fatal(err)
			}
			mac.answers(cmd, tc.answer)
			var row deskMatter
			for until := time.Now().Add(2 * time.Second); ; {
				row = homeRows(t, h)[string(cmd.ThreadID)]
				if row.Classified || tc.sure < .85 || time.Now().After(until) {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if row.State != tc.state || row.Classified != (tc.sure >= .85) || row.Released || row.Input == "" || row.State == "owner" && (row.Reply == "" || row.Quote != tc.answer) {
				t.Fatalf("bad grouping: %+v", row)
			}
		})
	}
}
