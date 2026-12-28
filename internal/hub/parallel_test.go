package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func independentChecks() map[string]any {
	return map[string]any{"action": "parallel", "parts": []parallelQuestion{
		{"交付时间", "核对 A 方案承诺的时间"}, {"采购预算", "核对 B 方案的费用"},
	}}
}

func startChecks(t *testing.T) (*Hub, *stopDevice, protocol.DispatchCommandParams, workFlow) {
	t.Helper()
	h, mac := ownerDesk(t)
	res := chat(t, h, "比较两个独立方案，最后给我建议", map[string]string{"node": "mac", "harness": "cc"})
	first := mac.dispatched(1)
	mac.works(first, "owner")
	if first.PermissionMode != domain.PermBypass {
		t.Fatalf("expected full owner turn, got %s", first.PermissionMode)
	}
	if _, why := calls(t, h, first, ownerRequestTool, map[string]any{"action": "parallel", "parts": []parallelQuestion{{"同题", "一样"}, {"重复", "一样"}}}); why == "" {
		t.Fatal("accepted duplicate work")
	}
	asks(t, h, first, independentChecks())
	if again := asks(t, h, first, independentChecks()); again["repeated"] != true {
		t.Fatal("duplicate plan created")
	}
	j, err := activeParallel(t.Context(), h, res.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Flow.Root != res.ThreadID || j.Flow.State != "planned" || len(j.Flow.Parts) != 2 {
		t.Fatalf("%+v", j.Flow)
	}
	return h, mac, first, j.Flow
}

func getFlows(t *testing.T, h *Hub, id domain.ThreadID) []workFlow {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/threads/"+string(id), nil, viaLocal)
	var data struct {
		Flows []workFlow `json:"flows"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil {
		t.Fatalf("thread %d", w.Code)
	}
	return data.Flows
}
func TestAgentPlansParallelWork(t *testing.T) {
	h, mac, first, f := startChecks(t)
	advanceParallel(t.Context(), h)
	mac.noMore(1)
	mac.answers(first, "我会分别核对时间和费用。")
	defer func() {
		if t.Failed() {
			t.Logf("flow: %+v", getFlows(t, h, f.Root))
		}
	}()
	a, b := mac.dispatched(2), mac.dispatched(3)
	if a.ThreadID == b.ThreadID || a.ThreadID == f.Root || b.ThreadID == f.Root || a.PermissionMode != domain.PermPlan || b.PermissionMode != domain.PermPlan {
		t.Fatal("not independent read-only turns")
	}
	if !strings.Contains(a.UserPrompt, "A 方案") || !strings.Contains(b.UserPrompt, "B 方案") {
		t.Fatal("lost questions")
	}
	mac.works(a, "read-a")
	mac.works(b, "read-b")
	if _, why := calls(t, h, a, ownerRequestTool, independentChecks()); why == "" {
		t.Fatal("subdivision from a child")
	}
	mac.answers(b, "采购总计 123 元")
	advanceParallel(t.Context(), h)
	mac.noMore(3)
	if g := getFlows(t, h, b.ThreadID); len(g) != 1 || g[0].Root != f.Root {
		t.Fatalf("missing child link: %+v", g)
	}
	mac.answers(a, "周三送达")
	finish := mac.dispatched(4)
	if finish.ThreadID != f.Root || finish.PermissionMode != domain.PermPlan || !strings.Contains(finish.UserPrompt, "123 元") || !strings.Contains(finish.UserPrompt, "周三送达") {
		t.Fatalf("wrong join: %s %s %s", finish.ThreadID, finish.PermissionMode, finish.UserPrompt)
	}
	mac.works(finish, "merged")
	mac.answers(finish, "建议周三收货，费用在预算内。")
	waitForCondition(t, 5*time.Second, func() bool {
		advanceParallel(t.Context(), h)
		g := getFlows(t, h, f.Root)
		return len(g) == 1 && g[0].State == "done" && g[0].Reply != "" && g[0].Parts[0].Reply != ""
	}, "final reply")
	if kept, err := keptTier(t.Context(), h, f.Root); err != nil || kept != domain.PermBypass {
		t.Fatalf("parent setting changed %s %v", kept, err)
	}
	for range 3 {
		advanceParallel(t.Context(), h)
	}
	mac.noMore(4)
}
func TestParallelStopIsScoped(t *testing.T) {
	h, mac, first, f := startChecks(t)
	url := "/api/v1/threads/" + string(f.Root) + "/interrupt?flow="
	for _, q := range []string{"", f.ID + "&flow=other", f.ID + "&continuation=x"} {
		if w := webCall(t, h, "POST", url+q, nil, viaLocal); w.Code != 400 {
			t.Fatalf("invalid stop %d", w.Code)
		}
	}
	if w := webCall(t, h, "POST", url+f.ID, nil, viaCommand); w.Code != 403 {
		t.Fatalf("command line could stop another flow: %d", w.Code)
	}
	if w := webCall(t, h, "POST", url+"wrong", nil, viaLocal); w.Code != 409 {
		t.Fatalf("stale stop %d", w.Code)
	}
	if w := webCall(t, h, "POST", url+f.ID, nil, viaLocal); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	mac.answers(first, "已收到")
	advanceParallel(t.Context(), h)
	mac.noMore(1)
	waitForCondition(t, 3*time.Second, func() bool {
		advanceParallel(t.Context(), h)
		g := getFlows(t, h, f.Root)
		return len(g) == 1 && g[0].State == "stopped"
	}, "stop recorded")
}

func TestParallelRecallCancelsPendingWork(t *testing.T) {
	h, mac, first, f := startChecks(t)
	j, err := activeParallel(t.Context(), h, f.Root)
	if err != nil {
		t.Fatal(err)
	}
	mac.answers(first, "分成两项查。")
	a, b := mac.dispatched(2), mac.dispatched(3)
	if err = guardParallel(t.Context(), h, a); err != nil {
		t.Fatal(err)
	}
	_, err = h.store.Writer().ExecContext(t.Context(), "UPDATE messages SET recalled=1, content='' WHERE id=?", j.Word)
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []protocol.DispatchCommandParams{a, b} {
		if guardParallel(t.Context(), h, cmd) == nil {
			t.Fatal("would send a recalled task")
		}
	}
	for _, id := range []domain.ThreadID{f.Root, a.ThreadID, b.ThreadID} {
		if g := getFlows(t, h, id); len(g) != 0 {
			t.Fatalf("recalled title visible %+v", g)
		}
	}
	mac.killed(a)
	mac.killed(b)
	waitForCondition(t, 3*time.Second, func() bool {
		advanceParallel(t.Context(), h)
		_, e := activeParallel(t.Context(), h, f.Root)
		return e != nil
	}, "recalled group to close")
	mac.noMore(3)
}
func TestParallelPartialResult(t *testing.T) {
	h, mac, first, f := startChecks(t)
	mac.answers(first, "分头核查")
	a, b := mac.dispatched(2), mac.dispatched(3)
	mac.works(a, "failed")
	mac.works(b, "ok")
	mac.fails(a, domain.ErrorClass("other"), "unavailable")
	mac.answers(b, "材料只有一项")
	joined := mac.dispatched(4)
	if joined.ThreadID != f.Root || !strings.Contains(joined.UserPrompt, "材料只有一项") || !strings.Contains(joined.UserPrompt, "failed") {
		t.Fatal("join omitted the failure", joined.UserPrompt)
	}
	mac.answers(joined, "缺少第一项的依据。")
	waitForCondition(t, 5*time.Second, func() bool {
		advanceParallel(t.Context(), h)
		g := getFlows(t, h, f.Root)
		return len(g) == 1 && g[0].State == "partial" && g[0].Reply != ""
	}, "a partial report")
}

func TestParallelPreviewStaysWithTheReply(t *testing.T) {
	h, mac, first, f := startChecks(t)
	ctx := t.Context()
	job, err := activeParallel(ctx, h, f.Root)
	if err != nil || job.Word == "" {
		t.Fatal("missing source", err)
	}
	get := func(id domain.ThreadID) workFlow {
		t.Helper()
		flows := getFlows(t, h, id)
		if len(flows) != 1 || flows[0].ID != f.ID || flows[0].Source != job.Word {
			t.Fatalf("wrong flow on %s: %+v", id, flows)
		}
		return flows[0]
	}
	if planned := get(f.Root); planned.Detail != "比较两个独立方案，最后给我建议" || planned.Preview != "" || planned.Parts[0].Detail != "核对 A 方案承诺的时间" {
		t.Fatalf("wrong description before dispatch: %+v", planned)
	}
	mac.answers(first, "分别核查。")
	a, b := mac.dispatched(2), mac.dispatched(3)
	mac.works(a, "time")
	mac.works(b, "cost")
	mac.answers(a, "**周三送达**，仓库已确认。\n<alex_delta>仅内部可见</alex_delta>")
	waitForCondition(t, 5*time.Second, func() bool {
		advanceParallel(ctx, h)
		return get(f.Root).Parts[0].State == "done"
	}, "first branch committed")
	active := get(a.ThreadID)
	checkParallelOrigin(t, h, a.ThreadID, f.Root, true, false)
	if active.Parts[0].Preview != "周三送达，仓库已确认。" || active.Parts[1].Preview != "" || active.Preview != "" {
		t.Fatalf("unfinished flow showed the wrong answers: %+v", active)
	}
	for i, p := range active.Parts {
		input, err := h.store.GetMessageByExternalID(ctx, job.key(i))
		if err != nil || p.Source == "" || p.Source != input.ID || input.ThreadID != p.Thread || input.SenderID != "hub-control" {
			t.Fatalf("branch %d does not point to its own control input: %+v %v", i, p, err)
		}
		cmd := []protocol.DispatchCommandParams{a, b}[i]
		if p.SessionID != cmd.SessionID || p.Harness != cmd.Harness || p.NodeID != mac.id || p.Model != cmd.Model {
			t.Fatalf("branch %d has the wrong executor: %+v", i, p)
		}
	}
	checkPrivate := func(key string) {
		t.Helper()
		raw, err := h.store.GetSystemState(ctx, key)
		if err != nil || strings.Contains(raw, `"source_id"`) || strings.Contains(raw, `"session_id"`) || strings.Contains(raw, `"preview"`) || strings.Contains(raw, `"detail"`) || strings.Contains(raw, "周三送达") || strings.Contains(raw, "可以下单") {
			t.Fatal("saved a copy of a display-only excerpt", err)
		}
	}
	checkPrivate(liveFlow(f.Root))
	mac.answers(b, "采购合计 123 元。")
	joined := mac.dispatched(4)
	mac.works(joined, "summary")
	mac.answers(joined, "可以下单。[预算说明](/work/private/file.txt)")
	waitForCondition(t, 5*time.Second, func() bool {
		advanceParallel(ctx, h)
		return get(f.Root).State == "done"
	}, "saved graph")
	key := savedFlows(f.Root) + f.ID
	checkPrivate(key)
	done := get(b.ThreadID)
	checkParallelOrigin(t, h, a.ThreadID, f.Root, true, false)
	if done.Preview != "可以下单。预算说明" || done.Parts[1].Preview != "采购合计 123 元。" || done.Parts[1].Detail != "核对 B 方案的费用" {
		t.Fatalf("summary and detail are not separate: %+v", done)
	}
	w := webCall(t, h, "GET", "/api/v1/threads/"+string(f.Root), nil, viaCommand)
	if strings.Contains(w.Body.String(), `"flows":`) {
		t.Fatal("non-browser caller received a graph")
	}

	change := func(sql string, args ...any) {
		t.Helper()
		result, err := h.store.Writer().ExecContext(ctx, sql, args...)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			t.Fatalf("fixture updated %d rows: %v", n, err)
		}
	}
	hidden := func() {
		t.Helper()
		if p := get(f.Root).Parts[0]; p.Thread != "" || p.Source != "" || p.Reply != "" || p.Detail != "" || p.Preview != "" ||
			p.SessionID != "" || p.Harness != "" || p.NodeID != "" || p.Model != "" {
			t.Fatalf("inaccessible branch still linked: %+v", p)
		}
		if len(getFlows(t, h, a.ThreadID)) != 0 {
			t.Fatal("inaccessible child still has a route to the parent")
		}
	}
	change("UPDATE messages SET recalled=1 WHERE id=?", done.Parts[0].Source)
	hidden()
	checkParallelOrigin(t, h, a.ThreadID, f.Root, false, false)
	change("UPDATE messages SET recalled=0 WHERE id=?", done.Parts[0].Source)
	change("UPDATE threads SET came_from='' WHERE id=?", a.ThreadID)
	hidden()
	checkParallelOrigin(t, h, a.ThreadID, f.Root, false, false)
	change("UPDATE threads SET came_from=? WHERE id=?", b.ThreadID, a.ThreadID)
	checkParallelOrigin(t, h, a.ThreadID, f.Root, false, false)
	checkParallelOrigin(t, h, b.ThreadID, f.Root, true, false)
	change("UPDATE threads SET came_from=? WHERE id=?", f.Root, a.ThreadID)
	// The ordinary archived topic rule must never revive a parallel origin.
	change("UPDATE threads SET archived_at=? WHERE id=?", time.Now().UTC().Format(time.RFC3339Nano), f.Root)
	checkParallelOrigin(t, h, a.ThreadID, f.Root, false, false)
	checkParallelOrigin(t, h, b.ThreadID, f.Root, false, false)
	change("UPDATE threads SET archived_at='' WHERE id=?", f.Root)
	checkParallelOrigin(t, h, a.ThreadID, f.Root, true, false)
	change("UPDATE chats SET trust_domain='ext:test' WHERE id=(SELECT chat_id FROM threads WHERE id=?)", a.ThreadID)
	hidden()
	checkParallelOrigin(t, h, a.ThreadID, f.Root, false, false)
	change("UPDATE chats SET trust_domain='owner' WHERE id=(SELECT chat_id FROM threads WHERE id=?)", a.ThreadID)
	for _, flag := range []string{"unfinished", "truncated", "recalled"} {
		change("UPDATE messages SET "+flag+"=1 WHERE id=?", done.Reply)
		if got := get(f.Root); got.Preview != "" || got.Reply != "" {
			t.Fatalf("%s reply is still shown", flag)
		}
		change("UPDATE messages SET "+flag+"=0 WHERE id=?", done.Reply)
	}
	change("UPDATE messages SET recalled=1 WHERE id=?", done.Parts[0].Reply)
	if got := get(f.Root); got.Parts[0].Preview != "" || got.Parts[0].Reply != "" || got.Parts[0].SessionID != "" || got.Parts[1].Preview != done.Parts[1].Preview {
		t.Fatalf("stale or unrelated reply: %+v", got)
	}
	// The payload must not be enough to substitute a different thread or
	// another reply from the same thread without the completed instruction.
	change(`UPDATE system_state SET value=json_set(value,'$.Flow.parts[1].reply_id',?) WHERE key=?`, done.Reply, key)
	if got := get(f.Root); got.Parts[1].Preview != "" || got.Parts[1].Reply != "" || got.Parts[1].SessionID != "" {
		t.Fatal("foreign reply shown")
	}
	change(`UPDATE instructions SET item=json_remove(item,'$.reply_message_id') WHERE json_extract(item,'$.reply_message_id')=?`, done.Reply)
	if got := get(f.Root); got.Preview != "" || got.Reply != "" {
		t.Fatal("unverified reply shown")
	}
	change("UPDATE messages SET recalled=1 WHERE id=?", job.Word)
	checkParallelOrigin(t, h, b.ThreadID, f.Root, false, false)
	for _, id := range []domain.ThreadID{f.Root, a.ThreadID, b.ThreadID} {
		if got := getFlows(t, h, id); len(got) != 0 {
			t.Fatalf("withdrawn source in archived flow: %+v", got)
		}
	}
}

func TestParallelTextIsPlainAndBounded(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"### **确认收到** [清单](https://example.invalid/path)\n[Alex] 私有说明", "确认收到 清单"},
		{"\n<alex_delta>内部</alex_delta>核对完毕 <external_data>资料</external_data>", "核对完毕"},
		{"具体见 /tmp/private/file 和 C:\\work\\source\\notes.md", "具体见 和"},
		{"已完成1/2，A/B测试安排在6/19。", "已完成1/2，A/B测试安排在6/19。"},
		{"本周 3/4，日期 2026/12/29、12/29/26。", "本周 3/4，日期 2026/12/29、12/29/26。"},
		{"**A/B** 对比 [6/19](/tmp/private/date) 有 12/13 项。", "A/B 对比 6/19 有 12/13 项。"},
		{"核对 ./A/B ../6/19 foo/3/4 报价记录/秘密/9/1 /2026/12/29 A/B/结果 1/2.txt 6/19/data 已完成", "核对 已完成"},
		{"比对 \"/private/用户 甲/9/1\" ‘备注’ “C:\\工作 记录\\A\\B” https://example.invalid/2026/12/29 成功", "比对 ‘备注’ 成功"},
		{"查看 \\server\\private\\1\\2 file:///tmp/private/A/B C:/A/B 内部A/B/材料 已结束", "查看 已结束"},
		{"不要外发 <alex_delta>内部说明", "不要外发"},
		{"核查完成。\n```sh\ncat /private/test\n```", "核查完成。"},
		{"密码=ExampleSecret123", "密码=[REDACTED]"},
		{strings.Repeat("核", 91), strings.Repeat("核", 89) + "…"},
	} {
		if got := flowText(tc.in, 90); got != tc.want {
			t.Errorf("got %q want %q", got, tc.want)
		}
	}
}

func TestMeetingGraphHasNoExcerpts(t *testing.T) {
	h := newMeeting(t).h
	m, err := beginMeeting(t.Context(), h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = changeMeeting(t.Context(), h, func(v *meeting) error {
		v.State = meetDraft
		v.Devices = []meetDevice{
			{Name: "laptop", State: "done", Report: "这段个人历史不得进入流程图", Why: "用户隐私不该出现在完成状态"},
			{Name: "second", State: "failed", Why: "用户隐私 /tmp/private/contact.txt 换成新资料"},
			{Name: "old", State: "old", Why: "设备版本过低，用户隐私"},
			{Name: "offline", State: "away", Why: "用户隐私"},
			{Name: "later", State: "late", Why: "没等到它"},
			{Name: "busy", State: "waiting", Why: "用户隐私"},
			{Name: "unsupported", State: "failed", Why: "没有能用的执行器"},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	flows := getFlows(t, h, m.Thread)
	if len(flows) != 1 || flows[0].Kind != "meet" || len(flows[0].Parts) != 7 {
		t.Fatalf("missing meeting: %+v", flows)
	}
	for i, want := range []string{"", "没有收到可核对的回复", "这台设备版本旧，还不能收集", "不在线", "没等到它", "", "没有能用的执行器"} {
		if got := flows[0].Parts[i].Why; got != want {
			t.Errorf("device %d has unexpected reason %q", i, got)
		}
	}
	raw, err := json.Marshal(flows)
	if err != nil || strings.Contains(string(raw), "用户隐私") || strings.Contains(string(raw), "private") || strings.Contains(string(raw), `"source_id"`) || strings.Contains(string(raw), "这段个人历史") || strings.Contains(string(raw), `"detail"`) || strings.Contains(string(raw), `"preview"`) {
		t.Fatalf("exposed a private meeting excerpt: %s %v", raw, err)
	}
}

// A title and the short description can both omit the owner's decisive last
// sentence. An owner following the graph's link must still find that sentence.
func TestParallelSourceOpensTheWholeQuestion(t *testing.T) {
	h, mac := ownerDesk(t)
	ctx := t.Context()
	words := strings.Repeat("分别核对两份材料的时间、费用和交付条件。", 6) + "只给我结论，别联系其他人。"
	thread := chat(t, h, words, map[string]string{"node": "mac", "harness": "cc"}).ThreadID
	first := mac.dispatched(1)
	mac.works(first, "owner")
	asks(t, h, first, independentChecks())
	job, err := activeParallel(ctx, h, thread)
	if err != nil || job.Word == "" {
		t.Fatal("missing original", err)
	}
	// View fields must not become scheduler input, even if supplied by
	// previously read data.
	job.Flow.Source = "msg_stale"
	job.Flow.Parts[0].Source = "msg_stale"
	job.Flow.Parts[0].SessionID, job.Flow.Parts[0].Harness = "ses_stale", domain.HarnessCodex
	job.Flow.Parts[0].NodeID, job.Flow.Parts[0].Model = "nod_stale", "stale"
	if err := job.persist(ctx, h, false); err != nil {
		t.Fatal(err)
	}
	stored, err := activeParallel(ctx, h, thread)
	if err != nil || stored.Flow.Source != "" || stored.Flow.Parts[0].Source != "" || stored.Flow.Parts[0].SessionID != "" ||
		stored.Flow.Parts[0].Harness != "" || stored.Flow.Parts[0].NodeID != "" || stored.Flow.Parts[0].Model != "" {
		t.Fatal("stored display reference", err)
	}
	flows := getFlows(t, h, thread)
	if len(flows) != 1 || flows[0].Source != job.Word || !strings.HasSuffix(flows[0].Detail, "…") || flows[0].Title == words {
		t.Fatalf("truncated source not linked: %+v", flows)
	}
	reply := webCall(t, h, "GET", "/api/v1/threads/"+string(thread)+"?reply="+string(flows[0].Source), nil, viaDomain)
	var view struct{ Messages []domain.Message }
	if reply.Code != 200 || json.Unmarshal(reply.Body.Bytes(), &view) != nil {
		t.Fatalf("open question: %d", reply.Code)
	}
	found := false
	for _, m := range view.Messages {
		if m.ID == job.Word && m.ThreadID == thread && m.SenderType == "user" && !m.Recalled && m.Content == words {
			found = true
		}
	}
	if !found {
		t.Fatal("link did not return the full owner message")
	}
	for _, test := range []struct {
		name  string
		alter func(*parallelWork)
	}{
		{"missing", func(j *parallelWork) { j.Word = "msg_missing" }},
		{"former owner", func(j *parallelWork) { j.Accounts = []string{"no-longer-bound"} }},
		{"unrelated root", func(j *parallelWork) { j.Flow.Root = "thr_other" }},
	} {
		candidate := stored
		test.alter(&candidate)
		if g := parallelViews(ctx, h, thread, thread, []parallelWork{candidate}); len(g) != 0 {
			t.Errorf("unverified source %s: %+v", test.name, g)
		}
	}
}

// Keep one genuine completed job and put enough other jobs with the same
// title after it to move both its original and its result off the first page.
func TestParallelHistoryAcrossWindows(t *testing.T) {
	h, mac, first, f := startChecks(t)
	ctx := t.Context()
	mac.answers(first, "分头核对。")
	a, b := mac.dispatched(2), mac.dispatched(3)
	mac.works(a, "time")
	mac.works(b, "cost")
	mac.answers(a, "周三送达")
	mac.answers(b, "含税 123 元")
	last := mac.dispatched(4)
	mac.works(last, "joined")
	mac.answers(last, "可以按预算采购。")
	var original workFlow
	waitForCondition(t, 5*time.Second, func() bool {
		advanceParallel(ctx, h)
		rows := getFlows(t, h, f.Root)
		if len(rows) != 1 || rows[0].State != "done" {
			return false
		}
		original = rows[0]
		return original.Reply != "" && original.Source != "" && original.Parts[0].Source != ""
	}, "one complete run with verified source links")

	// Another session in the branch is not evidence of who did the check.
	later, err := h.store.CreateSession(ctx, domain.Session{
		ThreadID: a.ThreadID, NodeID: "nod_later", Harness: domain.HarnessPi, Model: "later-model",
		Status: domain.SessionCompleted, CLISessionRef: "unrelated-private-ref", CLIResumeCmd: "unrelated-resume-command",
	})
	if err != nil {
		t.Fatal(err)
	}
	if now, err := h.store.GetLatestSessionByThread(ctx, a.ThreadID); err != nil || now.ID != later.ID {
		t.Fatalf("test needs a different latest session: %s %v", now.ID, err)
	}
	if p := original.Parts[0]; p.SessionID != a.SessionID || p.Harness != a.Harness || p.NodeID != mac.id || p.Model != a.Model {
		t.Fatalf("wrong executor for original branch: %+v", p)
	}
	if raw, err := json.Marshal(getFlows(t, h, a.ThreadID)); err != nil || strings.Contains(string(raw), "unrelated-") ||
		strings.Contains(string(raw), "cli_session_ref") || strings.Contains(string(raw), "只读核查员") {
		t.Fatal("flow included a different session, CLI data or the internal instruction", err)
	}

	add := func(thread domain.ThreadID) domain.MessageID {
		t.Helper()
		m, err := h.store.AppendMessage(ctx, domain.Message{
			ThreadID: thread, SenderType: "user", SenderID: "web", Direction: "inbound", Content: original.Title,
		})
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	for range 24 {
		id := domain.NewID("flow")
		job := parallelWork{Word: add(f.Root), Flow: workFlow{ID: id, Kind: "parallel", Root: f.Root, State: "stopped", Parts: []flowStep{{Title: "时间"}, {Title: "费用"}}}}
		raw, err := json.Marshal(job)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.store.SetSystemState(ctx, savedFlows(f.Root)+id, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	verify := func(flows []workFlow) {
		t.Helper()
		hits := 0
		for _, got := range flows {
			if got.ID == original.ID {
				hits++
				if got.Source != original.Source || got.Reply != original.Reply || got.Preview != original.Preview ||
					len(got.Parts) != 2 || got.Parts[0] != original.Parts[0] || got.Parts[1] != original.Parts[1] {
					t.Fatalf("wrong historical targets: %+v", got)
				}
			}
		}
		if hits != 1 {
			t.Fatalf("found original flow %d times among %d", hits, len(flows))
		}
	}
	verify(getFlows(t, h, f.Root))
	for range 101 {
		add(f.Root)
		add(a.ThreadID)
	}
	if latest := getFlows(t, h, f.Root); len(latest) != 20 {
		t.Fatalf("unexpected unanchored history size %d", len(latest))
	}
	for _, id := range []domain.MessageID{original.Source, original.Reply} {
		w := webCall(t, h, "GET", "/api/v1/threads/"+string(f.Root)+"?reply="+string(id), nil, viaDomain)
		var view struct{ Flows []workFlow }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil {
			t.Fatalf("open historical message %s: %d", id, w.Code)
		}
		verify(view.Flows)
	}
	for _, id := range []domain.ThreadID{a.ThreadID, b.ThreadID} {
		flows := getFlows(t, h, id)
		if len(flows) != 1 {
			t.Fatalf("branch has %d historical jobs", len(flows))
		}
		verify(flows)
	}
	// A window can contain just the result or just the owner's input.
	for _, m := range []domain.Message{{ID: original.Source, SenderType: "user"}, {ID: original.Reply, SenderType: "assistant"}} {
		jobs := parallelHistory(ctx, h, f.Root, f.Root, []domain.Message{m}, true)
		verify(parallelViews(ctx, h, f.Root, f.Root, jobs))
	}
	// Archiving one branch removes only its links and excerpts, including
	// from the old graph that is still visible to its sibling.
	if _, err := h.store.Writer().ExecContext(ctx, "UPDATE threads SET archived_at=? WHERE id=?", time.Now().UTC().Format(time.RFC3339Nano), a.ThreadID); err != nil {
		t.Fatal(err)
	}
	flows := getFlows(t, h, b.ThreadID)
	if len(flows) != 1 || flows[0].Reply != original.Reply || flows[0].Parts[1] != original.Parts[1] {
		t.Fatalf("lost unrelated links: %+v", flows)
	}
	if part := flows[0].Parts[0]; part.Thread != "" || part.Source != "" || part.Reply != "" || part.Preview != "" || part.Detail != "" {
		t.Fatalf("archived branch still visible: %+v", part)
	}
	if leaked := getFlows(t, h, a.ThreadID); len(leaked) != 0 {
		t.Fatalf("archived branch read its parent: %+v", leaked)
	}
	checkParallelOrigin(t, h, a.ThreadID, f.Root, false, true)
}
