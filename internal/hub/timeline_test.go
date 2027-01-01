package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func timelineOf(t *testing.T, h *Hub, query string) (v timelinePageView) {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/timeline"+query, nil, viaDomain)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return v
}

// reads is a page of the timeline as the owner reads it.
func reads(rows []*timelineRow) string {
	var out []string
	for _, r := range rows {
		text := r.Text
		if r.More {
			text += "（还有全文）"
		}
		switch r.Kind {
		case "said":
			from := map[string]string{"web": "网页", "domain": "域名", "feishu": "飞书"}[r.From.Entry]
			if r.From.Bot != "" {
				from += "·" + r.From.Bot
			}
			text = from + "：" + text + " [" + r.State + "]"
		case "answer", "failed":
			var to []string
			for _, s := range r.To {
				to = append(to, s.Text)
			}
			who := "答："
			if r.Kind == "failed" {
				who = "没做完，" + r.Stop.Why + "："
			}
			if r.Open != "" {
				text += " [接着做/收起]"
			}
			text = who + text + " ← " + strings.Join(to, "、")
		default:
			text = map[string]string{"receipt": "回执", "news": "提醒", "result": "结果"}[r.Kind] + "：" + text
		}
		out = append(out, text)
	}
	return strings.Join(out, "\n")
}

func wantTimeline(t *testing.T, h *Hub, want ...string) []*timelineRow {
	t.Helper()
	all := strings.Join(want, "\n")
	waitForCondition(t, 5*time.Second, func() bool { return reads(timelineOf(t, h, "").Rows) == all }, "the timeline to read\n"+all+"\n\nnot\n"+reads(timelineOf(t, h, "").Rows))
	return timelineOf(t, h, "").Rows
}

func wholeOf(t *testing.T, h *Hub, id string) (v timelineWholeView) {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/timeline/"+url.PathEscape(id), nil, viaDomain)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return v
}

// All that he and Alex said to each other is on one line, wherever he said it. What
// others said, and what he said among others, is not.
func TestTimelineHasEveryEntry(t *testing.T) {
	h, mac := ownerDesk(t)
	mac.answersOthers(repeats)
	bot := secondBot(t, h, domain.FeishuConfig{Mode: "ws", Brand: "feishu", AppID: "second", OwnerOpenID: "ou_owner", DefaultTier: "workhorse"}, &fakeFeishuSender{})
	sayOnWeb(viaLocal)(t, h, "", "整理手册")
	mac.answers(mac.dispatched(1), "手册分三章")
	res := newOnWeb(viaDomain)(t, h, "", "核对账单")
	mac.answers(mac.dispatched(2), "账单对上了")
	sayInFeishu(t, h, "", "写短一点")
	mac.answers(mac.dispatched(3), "短了一半")
	if _, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_other", ChatID: "oc_second", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "查一下发票", bot: bot, ownerBinding: bot.scope}); err != nil {
		t.Fatal(err)
	}
	mac.answers(mac.dispatched(4), "发票开过了")
	inGroup(t, h, "ou_owner", "@_user_1 群里问一句")
	inGroup(t, h, "ou_someone", "@_user_1 别人问一句")
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "命令行里敲的", "harness": "cc", "channel": "cli"}, noOwner)
	mac.answers(mac.dispatched(5), "敲过了")

	rows := wantTimeline(t, h,
		"网页：整理手册 [done]", "答：手册分三章 ← 整理手册",
		"域名：核对账单 [done]", "答：账单对上了 ← 核对账单",
		"飞书：写短一点 [done]", "答：短了一半 ← 写短一点",
		"飞书·第二个：查一下发票 [done]", "答：发票开过了 ← 查一下发票")
	for i := 1; i < len(rows); i++ {
		if rows[i].At.Before(rows[i-1].At) {
			t.Errorf("%q stands before %q", rows[i-1].Text, rows[i].Text)
		}
	}
	first, later := rows[0], rows[4]
	if first.Route == nil || first.Route.Why != "新开一条对话" || !first.Route.Movable || later.Route.Why != "接着最近一条对话" || later.Thread.ID != res.ThreadID || later.Thread.Title != rows[2].Thread.Title {
		t.Errorf("%+v %+v", first.Route, later)
	}
	// The others are not to be had one by one either.
	on, elsewhere := len(rows)/2, 0
	for _, th := range everyThread(t, h) {
		for _, m := range messagesIn(t, h, th.ID) {
			if m.SenderType == "assistant" && !slices.ContainsFunc(rows, func(r *timelineRow) bool { return r.ID == string(m.ID) }) {
				elsewhere++
				if w := webCall(t, h, "GET", "/api/v1/timeline/"+string(m.ID), nil, viaLocal); w.Code != http.StatusNotFound {
					t.Errorf("%q is there: %d %s", m.Content, w.Code, w.Body)
				}
			} else if m.SenderType == "assistant" {
				on--
			}
		}
	}
	if on != 0 || elsewhere < 3 {
		t.Errorf("looked at %d others, %d are missing", elsewhere, on)
	}
	if w := webCall(t, h, "GET", "/api/v1/timeline", nil, noOwner); w.Code != http.StatusForbidden {
		t.Errorf("anybody reads it: %d %s", w.Code, w.Body)
	}
	if w := webCall(t, h, "GET", "/api/v1/timeline/"+rows[1].ID, nil, noOwner); w.Code != http.StatusForbidden {
		t.Errorf("anybody reads an answer: %d %s", w.Code, w.Body)
	}
	if w := webCall(t, h, "POST", "/api/v1/timeline/seen", map[string]string{"id": rows[1].ID}, noOwner); w.Code != http.StatusForbidden {
		t.Errorf("anybody says that he has seen it: %d %s", w.Code, w.Body)
	}
}

func insertWaiting(t *testing.T, h *Hub, tid domain.ThreadID) {
	t.Helper()
	waiting, err := h.store.Followups(t.Context(), tid)
	if err != nil || len(waiting) != 1 {
		t.Fatalf("expected one queued message, got %d (%v)", len(waiting), err)
	}
	if w := webCall(t, h, "POST", "/api/v1/followups/"+waiting[0].ID+"/now", nil, viaDomain); w.Code != 200 {
		t.Fatalf("insert: %d %s", w.Code, w.Body)
	}
}

// A turn has one result, however many sentences it heard and whichever entries
// they came from.
func TestTimelineShowsWhatOneAnswerIsFor(t *testing.T) {
	h, _ := ownerDesk(t)
	air := newStopDevice(t, h, "air", runs(domain.HarnessCodex))
	res := chat(t, h, "整理手册", map[string]string{"harness": "codex", "node": "air"})
	cmd := air.dispatched(1)
	air.works(cmd, "cli-1")
	sayInFeishu(t, h, "", "再加一节")
	insertWaiting(t, h, res.ThreadID)
	sayOnWeb(viaDomain)(t, h, res.ThreadID, "写短一点")
	insertWaiting(t, h, res.ThreadID)
	said := []string{"网页：整理手册 [running]", "飞书：再加一节 [running]", "域名：写短一点 [running]"}
	wantTimeline(t, h, said...)
	air.answers(cmd, "加好了，也短了")
	for i := range said {
		said[i] = strings.Replace(said[i], "running", "done", 1)
	}
	rows := wantTimeline(t, h, append(said, "答：加好了，也短了 ← 整理手册、再加一节、写短一点")...)
	for _, r := range rows {
		if r.Turn != rows[0].Turn || r.Turn == "" {
			t.Fatalf("%s is of turn %q", r.Text, r.Turn)
		}
	}
}

// What waits for the turn before it is on the line at once, under the number it
// keeps, and can be taken off.
func TestTimelineShowsWhatHasNotGoneOut(t *testing.T) {
	h, mac := ownerDesk(t)
	sayOnWeb(viaLocal)(t, h, "", "整理手册")
	first := mac.dispatched(1)
	sayInFeishu(t, h, "", "再加一节")
	sayOnWeb(viaDomain)(t, h, "", "写短一点")
	rows := wantTimeline(t, h, "网页：整理手册 [running]", "飞书：再加一节 [queued]", "域名：写短一点 [queued]")
	if rows[1].Words == "" || rows[1].Note == "" || rows[2].Route == nil || rows[2].Route.Movable {
		t.Fatalf("%+v", rows[1])
	}
	if w := webCall(t, h, "DELETE", "/api/v1/followups/"+rows[2].Words, nil, viaDomain); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	mac.answers(first, "手册分三章")
	mac.answers(mac.dispatched(2), "加好了")
	now := wantTimeline(t, h, "网页：整理手册 [done]", "飞书：再加一节 [done]", "答：手册分三章 ← 整理手册", "答：加好了 ← 再加一节")
	if now[1].ID != rows[1].ID || !now[1].At.Equal(rows[1].At) {
		t.Errorf("queued message moved from %+v to %+v", rows[1], now[1])
	}
}

// The page has just sent a sentence and shows it until it finds it here. The words
// may be on the line before the page hears that they arrived.
func TestTimelineSaysWhichSentenceThePageSent(t *testing.T) {
	h, mac := ownerDesk(t)
	say := func(text, number string, via func(*http.Request)) {
		speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": text, "external_msg_id": number}, via)
	}
	numbers := func(rows []*timelineRow) (out []string) {
		for _, r := range rows {
			out = append(out, r.Sent)
		}
		return out
	}
	say("整理手册", "said-1", viaLocal)
	first := mac.dispatched(1)
	say("写短一点", "said-2", viaDomain)
	sayInFeishu(t, h, "", "再加一节")
	rows := wantTimeline(t, h, "网页：整理手册 [running]", "域名：写短一点 [queued]", "飞书：再加一节 [queued]")
	if got := numbers(rows); !slices.Equal(got, []string{"said-1", "said-2", ""}) {
		t.Errorf("while they wait: %q", got)
	}
	mac.answers(first, "手册分三章")
	mac.answers(mac.dispatched(2), "短了")
	mac.answers(mac.dispatched(3), "加好了")
	rows = wantTimeline(t, h, "网页：整理手册 [done]", "域名：写短一点 [done]", "飞书：再加一节 [done]", "答：手册分三章 ← 整理手册", "答：短了 ← 写短一点", "答：加好了 ← 再加一节")
	if got := numbers(rows); !slices.Equal(got, []string{"said-1", "said-2", "", "", "", ""}) {
		t.Errorf("once they are done: %q", got)
	}
}

// A sentence he took back is gone with its answer, and one he moved stands once,
// where it is now.
func TestTimelineFollowsWhatHeTakesBackAndMoves(t *testing.T) {
	h, mac := ownerDesk(t)
	sayInFeishu(t, h, "", "整理手册")
	mac.answers(mac.dispatched(1), "手册分三章")
	tellFeishu(t, h, "om_back", "查一下晚饭吃什么")
	mac.answers(mac.dispatched(2), "吃面")
	wantTimeline(t, h, "飞书：整理手册 [done]", "答：手册分三章 ← 整理手册", "飞书：查一下晚饭吃什么 [done]", "答：吃面 ← 查一下晚饭吃什么")
	if _, err := h.HandleFeishuRecall(t.Context(), "om_back"); err != nil {
		t.Fatal(err)
	}
	wantTimeline(t, h, "飞书：整理手册 [done]", "答：手册分三章 ← 整理手册")

	d := sorted(t, h)
	letter := chat(t, h, "给邻居写封信", map[string]string{"harness": "cc"})
	mac.answers(mac.dispatched(3), "信写好了")
	d.says(decide.Say, "给邻居写封信", 0.95)
	sayOnWeb(viaLocal)(t, h, "", "另写一封给物业")
	mac.answers(mac.dispatched(4), "也写好了")
	rows := timelineOf(t, h, "").Rows
	if wrong := rows[len(rows)-2]; wrong.Route == nil || wrong.Route.Why != "按意思判断" || !wrong.Route.Movable || wrong.Thread.ID != letter.ThreadID {
		t.Fatalf("%+v", wrong)
	}
	_, moved, body := move(t, h, routeOf(t, h, letter.ThreadID, "另写一封给物业"), "")
	if moved.ThreadID == "" {
		t.Fatal(body)
	}
	if w := webCall(t, h, "GET", "/api/v1/timeline/"+rows[len(rows)-1].ID, nil, viaLocal); w.Code != http.StatusNotFound {
		t.Errorf("what was answered here to a sentence he moved: %d %s", w.Code, w.Body)
	}
	mac.answers(mac.dispatched(5), "单独写了一封")
	rows = wantTimeline(t, h, "飞书：整理手册 [done]", "答：手册分三章 ← 整理手册", "网页：给邻居写封信 [done]", "答：信写好了 ← 给邻居写封信",
		"网页：另写一封给物业 [done]", "答：单独写了一封 ← 另写一封给物业")
	if now := rows[4]; now.Thread.ID != moved.ThreadID || now.Route == nil || now.Route.Why != "你要求新开一条" {
		t.Fatalf("%+v", now.Route)
	}
}

// What came to nothing says why, and stays open until he goes on or puts it away.
func TestTimelineShowsWhatBrokeOff(t *testing.T) {
	const half = "先核对了一月，"
	for name, c := range map[string]struct {
		breaks func(*Hub, *stopDevice, protocol.DispatchCommandParams)
		why    string
		half   bool
	}{
		"出错": {func(_ *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.fails(cmd, domain.ErrAPI5xx, "503")
		}, "", false},
		"写了一半出错": {func(_ *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.says(cmd, "1", half)
			mac.fails(cmd, domain.ErrAPI5xx, "503")
		}, "", true},
		"设备断开，不知道做到哪": {func(h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.drop()
			mac.connect()
		}, "设备中途断开，原来的执行已经不在了", false},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			sayOnWeb(viaLocal)(t, h, "", "核对账单")
			cmd := mac.dispatched(1)
			mac.works(cmd, "cli-1")
			c.breaks(h, mac, cmd)
			waitForCondition(t, 5*time.Second, func() bool { return len(timelineOf(t, h, "").Rows) == 2 }, "the end of it")
			rows := timelineOf(t, h, "").Rows
			said, end := rows[0], rows[1]
			if said.State != "failed" || end.Kind != "failed" || end.Stop == nil || end.Stop.Why == "" || c.why != "" && end.Stop.Why != c.why || end.Stop.Next == "" || end.Session != cmd.SessionID {
				t.Fatalf("%+v %+v", end, end.Stop)
			}
			if c.half && (end.Text != half || end.Wrote == "" || wholeOf(t, h, string(end.Wrote)).Text != half) {
				t.Fatalf("%q %q", end.Text, end.Wrote)
			}
			if end.Open == "" {
				t.Fatal("nothing puts it away")
			}
			if w := webCall(t, h, "POST", "/api/v1/progress/seen", map[string]any{"message_id": end.Open}, viaDomain); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			rows = timelineOf(t, h, "").Rows
			if rows[1].ID != end.ID || rows[1].Open != "" || rows[1].Stop.Why != end.Stop.Why || rows[1].Stop.Next != "" {
				t.Fatalf("put away it reads %+v %+v", rows[1], rows[1].Stop)
			}
			if p := board(t, h); len(p.Interrupted)+len(p.Owner) != 0 {
				t.Fatalf("still on the board: %+v %+v", p.Interrupted, p.Owner)
			}
			sayOnWeb(viaDomain)(t, h, end.Thread.ID, "继续")
			mac.answers(mac.dispatched(2), "都核对完了")
			waitForCondition(t, 3*time.Second, func() bool {
				return strings.HasSuffix(reads(timelineOf(t, h, "").Rows), "域名：继续 [done]\n答：都核对完了 ← 继续")
			}, "the rest of it")
		})
	}
}

// A long answer says first what came of it. All of it, and what was done for it, is
// there for a tap.
func TestTimelineShortensALongAnswer(t *testing.T) {
	h, mac := ownerDesk(t)
	sayOnWeb(viaLocal)(t, h, "", "核对账单")
	cmd := mac.dispatched(1)
	mac.works(cmd, "cli-1")
	step := map[string]any{"id": "trn_1", "kind": "command", "tool": "Bash", "target": "make check", "status": "ok"}
	mac.event(cmd.SessionID, protocol.EventToolStarted, ending(cmd, step))
	mac.event(cmd.SessionID, protocol.EventToolCompleted, ending(cmd, step))
	long := "## 结论\n\n**三月**多扣了 12 元，其余都对得上。明细在下面。\n\n" + strings.Repeat("- 一月：没有差别，已经逐笔核对过\n", 20)
	mac.answers(cmd, long)
	rows := wantTimeline(t, h, "网页：核对账单 [done]", "答：三月多扣了 12 元，其余都对得上。明细在下面。（还有全文） ← 核对账单")
	whole := wholeOf(t, h, rows[1].ID)
	if whole.Text != strings.TrimSpace(long) && whole.Text != long || whole.Session != cmd.SessionID || rows[1].Session != cmd.SessionID || whole.Truncated {
		t.Fatalf("%+v", whole)
	}
	if len(whole.ToolRuns) != 1 || whole.ToolRuns[0].Target != "make check" || rows[1].Steps != 1 {
		t.Fatalf("%d steps, %+v", rows[1].Steps, whole.ToolRuns)
	}
	// Each answer has its own steps, also if it was asked for while the one before was made.
	sayOnWeb(viaLocal)(t, h, "", "再核对四月")
	second := mac.dispatched(2)
	sayOnWeb(viaLocal)(t, h, "", "写短一点")
	for _, id := range []string{"trn_2", "trn_3"} {
		step["id"] = id
		mac.event(cmd.SessionID, protocol.EventToolStarted, ending(second, step))
		mac.event(cmd.SessionID, protocol.EventToolCompleted, ending(second, step))
	}
	mac.answers(second, "四月都对")
	mac.answers(mac.dispatched(3), "短了")
	waitForCondition(t, 3*time.Second, func() bool { rows = timelineOf(t, h, "").Rows; return len(rows) == 6 && rows[5].Text == "短了" }, "both answers")
	if rows[3].Text != "写短一点" || rows[4].Steps != 2 || rows[5].Steps != 0 || len(wholeOf(t, h, rows[4].ID).ToolRuns) != 2 || len(wholeOf(t, h, rows[5].ID).ToolRuns) != 0 {
		t.Fatalf("%d and %d steps", rows[4].Steps, rows[5].Steps)
	}
	if w := webCall(t, h, "GET", "/api/v1/timeline/msg_nowhere", nil, viaDomain); w.Code != http.StatusNotFound {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestConclusion(t *testing.T) {
	for md, want := range map[string]string{
		"- 第一点\n- 第二点":             "第一点",
		"# 只有标题":                   "只有标题",
		"看 [手册](/a/b.md) 和 `make`": "看 手册 和 make",
		"```\ncode\n```":           "``` code ```",
		strings.Repeat("一二三四五六七八九，", 7) + "完。" + strings.Repeat("后面还有很多字", 9): strings.Repeat("一二三四五六七八九，", 7) + "完。",
		strings.Repeat("长", 100): strings.Repeat("长", 79) + "…",
	} {
		if got := conclusion(md); got != want {
			t.Errorf("%q: %q, want %q", md, got, want)
		}
	}
}

// Going back page by page passes every sentence, and none twice.
func TestTimelineGoesAllTheWayBack(t *testing.T) {
	h, mac := ownerDesk(t)
	var threads []domain.ThreadID
	const sentences = 210
	for i := range sentences {
		var to domain.ThreadID
		if i >= 7 {
			to = threads[i*5%7]
		}
		res := newOnWeb(viaLocal)(t, h, to, fmt.Sprintf("第 %d 句", i))
		if i < 7 {
			threads = append(threads, res.ThreadID)
		}
		mac.answers(mac.dispatched(i+1), fmt.Sprintf("第 %d 答", i))
		waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the turn to end")
	}
	for _, limit := range []int{60, 7} {
		var got []*timelineRow
		pages, before := 0, ""
		for {
			p := timelineOf(t, h, fmt.Sprintf("?limit=%d&before=%s", limit, before))
			if len(p.Rows) > limit {
				t.Fatalf("%d rows for %d", len(p.Rows), limit)
			}
			got = append(slices.Clone(p.Rows), got...)
			if pages++; p.Before == "" {
				break
			}
			before = p.Before
		}
		if len(got) != 2*sentences || pages != (2*sentences+limit-1)/limit {
			t.Fatalf("%d rows on %d pages of %d", len(got), pages, limit)
		}
		for i := range sentences {
			if a, b := got[2*i], got[2*i+1]; a.Text != fmt.Sprintf("第 %d 句", i) || b.Text != fmt.Sprintf("第 %d 答", i) || a.Thread.ID != b.Thread.ID {
				t.Fatalf("at %d: %q, %q", i, a.Text, b.Text)
			}
		}
	}
	if w := webCall(t, h, "GET", "/api/v1/timeline?before=nowhere", nil, viaLocal); w.Code != http.StatusBadRequest {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

// Backfilling history must not push a recent message out of the activity
// window. Otherwise the home page loads old pages looking for a false absence.
func TestTimelineRecentSpeechSurvivesBackfill(t *testing.T) {
	h, mac := ownerDesk(t)
	latest := newOnWeb(viaDomain)(t, h, "", "整理手册")
	mac.rest(1)
	old := h.now().Add(-48 * time.Hour).UTC().Format(time.RFC3339Nano)
	_, err := h.store.Writer().ExecContext(t.Context(), `WITH RECURSIVE history(n) AS (
 VALUES(1) UNION ALL SELECT n+1 FROM history WHERE n<400)
 INSERT INTO messages(id,chat_id,thread_id,sender_type,sender_id,direction,content,created_at)
 SELECT 'msg_old_'||n,chat_id,id,'user','web','inbound','以前的问题',? FROM threads,history WHERE id=?`, old, latest.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	v := timelineOf(t, h, "")
	if v.Away != nil || v.GoesOn == nil || v.GoesOn.ID != latest.ThreadID {
		t.Fatalf("after backfill: away=%+v goes_on=%+v", v.Away, v.GoesOn)
	}
}

// Back after two hours he reads what happened meanwhile, on every page and after
// a restart, until he has been away again. After ten minutes there is no such line.
func TestTimelineTellsWhatHappenedMeanwhile(t *testing.T) {
	h, mac := ownerDesk(t)
	for i, words := range []string{"整理手册", "核对账单", "翻译说明", "清理缓存"} {
		newOnWeb(viaDomain)(t, h, "", words)
		mac.dispatched(i + 1)
	}
	left := time.Now()
	for i := range 4 {
		cmd := mac.dispatched(i + 1)
		mac.works(cmd, fmt.Sprint("cli-", i))
		switch i {
		case 0, 1:
			mac.answers(cmd, "好了")
		case 2:
			mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_1", "kind": "tool_permission", "body": `{"command":"ls"}`, "command_id": cmd.CommandID})
		case 3:
			mac.fails(cmd, domain.ErrProtocol, "exit 1")
		}
	}
	waitForCondition(t, 3*time.Second, func() bool { p := board(t, h); return len(p.Done) == 2 && len(p.Owner) == 2 }, "all of it to happen")
	at := func(later time.Duration) *awayStretch {
		setTestNow(h, left.Add(later))
		return timelineOf(t, h, "").Away
	}
	seen := func() {
		t.Helper()
		rows := timelineOf(t, h, "").Rows
		if w := webCall(t, h, "POST", "/api/v1/timeline/seen", map[string]string{"id": rows[len(rows)-1].ID}, viaLocal); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	if got := at(10 * time.Minute); got != nil {
		t.Fatalf("after ten minutes: %+v", got)
	}
	got := at(2 * time.Hour)
	if got == nil || got.Done != 2 || got.Owner != 1 || got.Failed != 1 || len(got.Items) != 4 || got.Items[0].State != "owner" || got.Items[0].Thread.Title != "翻译说明" || got.Items[1].State != "failed" {
		t.Fatalf("%+v", got)
	}
	seen()
	h = rebootHub(t, h, mac, mac.dispatched(3).SessionID)
	if now := at(2*time.Hour + 20*time.Minute); now == nil || now.Done != 2 || now.Failed != 1 || !now.From.Equal(got.From) || !now.To.Equal(got.To) {
		t.Fatalf("a refresh later: %+v, not %+v", now, got)
	}
	if v := timelineOf(t, h, ""); v.Seen == nil || v.Seen.ID != domain.MessageID(v.Rows[len(v.Rows)-1].ID) {
		t.Fatalf("%+v", v.Seen)
	}
	seen()
	if now := at(5 * time.Hour); now != nil {
		t.Fatalf("nothing has happened since: %+v", now)
	}
}

// Asking how it all goes, or stopping when nothing runs, is about no conversation.
// It is on the line all the same, also after a restart and from another entry.
func TestTimelineKeepsWhatIsAboutNoConversation(t *testing.T) {
	const none = "现在没有在跑的任务。"
	for name, say := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			say(t, h, "", "/stop")
			d.says(decide.Overall, "", 0.9)
			say(t, h, "", "现在进度怎么样")
			from := map[string]string{"本机": "网页", "域名": "域名", "飞书": "飞书"}[name]
			var before string
			waitForCondition(t, 3*time.Second, func() bool { before = reads(timelineOf(t, h, "").Rows); return strings.Count(before, "\n") >= 3 }, "both of them, answered")
			lines := strings.Split(before, "\n")
			if lines[0] != from+"：/stop [done]" || lines[1] != "答："+none+" ← /stop" || !slices.Contains(lines, from+"：现在进度怎么样 [done]") || !strings.HasSuffix(before, " ← 现在进度怎么样") {
				t.Fatal(before)
			}
			h = rebootHub(t, h, mac)
			if now := reads(timelineOf(t, h, "").Rows); now != before {
				t.Fatalf("after a restart:\n%s\nnot\n%s", now, before)
			}
			// What he says next is no part of it.
			setClassifier(t, h, false, nil)
			if res := say(t, h, "", "整理手册"); res.RouteAction != "new_session" {
				t.Fatalf("%+v", res)
			}
		})
	}
}

// How it all stands is a long answer. Its row says in one sentence what there is.
func TestTimelineSaysHowItAllStands(t *testing.T) {
	h, mac := ownerDesk(t)
	turns := 0
	begin := func(words ...string) (cmds []protocol.DispatchCommandParams) {
		for _, w := range words {
			another(t, h, w, nil)
			turns++
			cmd := mac.dispatched(turns)
			mac.works(cmd, "cli-"+w)
			cmds = append(cmds, cmd)
		}
		return cmds
	}
	for _, cmd := range begin("整理值班手册的第一章并检查里面的链接", "核对上个月的账单和报销单", "翻译接口说明并统一里面的术语", "清理缓存目录里过期的文件") {
		mac.answers(cmd, "好了")
	}
	waitForCondition(t, 3*time.Second, func() bool { return len(board(t, h).Done) == 4 }, "all of it to be done")
	wants := func(want string) {
		t.Helper()
		progressAsked(t, h, "现在进度怎么样")
		for name, say := range ownerEntries {
			say(t, h, "", "现在进度怎么样")
			var last *timelineRow
			waitForCondition(t, 3*time.Second, func() bool {
				rows := timelineOf(t, h, "").Rows
				last = rows[len(rows)-1]
				return last.Kind == "answer"
			}, "the answer")
			if last.Text != want || !last.More {
				t.Errorf("%s: %q, more %v", name, last.Text, last.More)
			}
		}
	}
	wants("现在没有在做的事，也没有在等你的。")
	running := begin("统计这一周的访问量", "把旧日志归档到资料盘")
	wants("有 2 件在做，没有在等你的。")
	mac.event(running[0].SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_1", "kind": "tool_permission", "body": `{"command":"ls"}`, "command_id": running[0].CommandID})
	waitForCondition(t, 3*time.Second, func() bool { return len(board(t, h).Owner) == 1 }, "it to ask him")
	wants("有 1 件在做，有 1 件在等你。")
}

// What he says to stop something is answered like anything else, and what was
// written until then stays.
func TestTimelineShowsAStop(t *testing.T) {
	for name, say := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			sayOnWeb(viaLocal)(t, h, "", "整理手册")
			cmd := mac.dispatched(1)
			mac.works(cmd, "cli-1")
			mac.says(cmd, "1", "先写了第一章，")
			newOnWeb(viaLocal)(t, h, "", "核对账单")
			other := mac.dispatched(2)
			sorted(t, h).says(decide.Stop, "整理手册", 1)
			told := say(t, h, "", "别做了").StatusText
			if !strings.HasPrefix(told, "停的是「整理手册」。") || !strings.Contains(told, "另外还有 1 件在跑，没有动。") {
				t.Fatalf("%q", told)
			}
			mac.stopped(1)
			mac.killed(cmd)
			h = rebootHub(t, h, mac, other.SessionID)
			from := map[string]string{"本机": "网页", "域名": "域名", "飞书": "飞书"}[name]
			rows := wantTimeline(t, h, "网页：整理手册 [stopped]", "答：先写了第一章， ← 整理手册", "网页：核对账单 [running]", from+"：别做了 [done]", "答："+told+" ← 别做了")
			if !rows[1].Half || rows[4].Half || string(rows[4].Turn) != rows[3].ID || rows[0].Note != "" {
				t.Errorf("%+v", rows[3])
			}
		})
	}
}

// What he takes over in a terminal has not been stopped, also after he has given it back.
func TestTimelineShowsWhatHeTookOver(t *testing.T) {
	h, mac := ownerDesk(t)
	sayOnWeb(viaLocal)(t, h, "", "整理手册")
	cmd := mac.dispatched(1)
	mac.works(cmd, "cli-1")
	if w := webCall(t, h, "POST", "/api/v1/sessions/"+string(cmd.SessionID)+"/detach", map[string]string{}, viaLocal); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	mac.stopped(1)
	mac.killed(cmd)
	taken := func() {
		t.Helper()
		if rows := wantTimeline(t, h, "网页：整理手册 [stopped]"); rows[0].Note != "已转交终端" {
			t.Fatalf("%q", rows[0].Note)
		}
	}
	taken()
	if w := webCall(t, h, "POST", "/api/v1/sessions/"+string(cmd.SessionID)+"/handback", map[string]string{}, viaLocal); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	taken()
}

// By the time Alex knows that he wants it all stopped it may have come to its end.
func TestTimelineKeepsAStopThatCameTooLate(t *testing.T) {
	h, mac := ownerDesk(t)
	newOnWeb(viaLocal)(t, h, "", "整理手册")
	newOnWeb(viaLocal)(t, h, "", "核对账单")
	mac.dispatched(2)
	d := sorted(t, h)
	end := sync.OnceFunc(func() {
		for i := range 2 {
			mac.answers(mac.dispatched(i+1), "好了")
		}
		waitForCondition(t, 3*time.Second, func() bool {
			live, err := h.store.LiveTurns(t.Context(), "")
			return err == nil && len(live) == 0
		}, "both to end")
	})
	d.mu.Lock()
	d.pick = func(map[string]string, string) (string, float64) { end(); return decide.StopAll, 1 }
	d.mu.Unlock()
	sayOnWeb(viaDomain)(t, h, "", "别做了")
	got := strings.Split(reads(timelineOf(t, h, "").Rows), "\n")
	if len(got) != 7 || got[4] != "域名：别做了 [done]" || !strings.HasPrefix(got[5], "答：") || !strings.HasSuffix(got[6], "没有在跑的任务。 ← 别做了") {
		t.Fatal(strings.Join(got, "\n"))
	}
}

// "Stop everything" is said once, however many conversations it stops.
func TestTimelineHasOneRowForStoppingSeveral(t *testing.T) {
	for name, say := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			newOnWeb(viaLocal)(t, h, "", "整理手册")
			newOnWeb(viaLocal)(t, h, "", "核对账单")
			mac.dispatched(2)
			sorted(t, h).says(decide.StopAll, "", 1)
			say(t, h, "", "都停下")
			for i := range 2 {
				mac.stopped(i + 1)
				mac.killed(mac.dispatched(i + 1))
			}
			waitForCondition(t, 3*time.Second, func() bool {
				all := reads(timelineOf(t, h, "").Rows)
				return strings.Count(all, "都停下 [") == 1 && strings.Count(all, "← 都停下") == 1 && strings.Count(all, "[stopped]") == 2
			}, "one row, not\n"+reads(timelineOf(t, h, "").Rows))
		})
	}
}

// The page says before he sends where a sentence will go on.
func TestTimelineSaysWhereHeGoesOn(t *testing.T) {
	h, mac := ownerDesk(t)
	if v := timelineOf(t, h, ""); v.GoesOn != nil || len(v.Rows) != 0 || v.Seen != nil {
		t.Fatalf("%+v", v)
	}
	first := sayInFeishu(t, h, "", "整理手册")
	mac.rest(1)
	if on := timelineOf(t, h, "").GoesOn; on == nil || on.ID != first.ThreadID || on.Title != "整理手册" {
		t.Fatalf("%+v", on)
	}
	if res := sayOnWeb(viaDomain)(t, h, "", "再加一节"); res.ThreadID != first.ThreadID {
		t.Fatalf("%+v", res)
	}
	mac.rest(2)
	sorted(t, h)
	if on := timelineOf(t, h, "").GoesOn; on != nil {
		t.Fatalf("the classifier decides that: %+v", on)
	}
	setClassifier(t, h, false, nil)
	setTestNow(h, h.now().Add(25*time.Hour))
	if on := timelineOf(t, h, "").GoesOn; on != nil {
		t.Fatalf("a day later: %+v", on)
	}
}

// What Alex says by itself is there: that a reminder is set, and the reminder. What
// a schedule does that is only for the page is not.
func TestTimelineHasRemindersAndReceipts(t *testing.T) {
	r := started(t)
	res := r.say("", "一分钟后提醒我喝水")
	r.asks(res, map[string]any{"action": "schedule", "what": "remind", "then": "喝水", "cron": "@every 1m"})
	r.answers(res, "定好了")
	if w := r.web("POST", "/api/v1/triggers", map[string]any{"name": "晨报", "kind": "interval", "schedule_expr": "1m", "prompt": "写一份晨报", "target_node": "TestNode", "enabled": true}); w.Code != 200 {
		t.Fatal(w.Body)
	}
	r.tick(time.Minute)
	rows := timelineOf(t, r.h, "").Rows
	var kinds []string
	for _, row := range rows {
		kinds = append(kinds, row.Kind)
		if strings.Contains(row.Text, "晨报") {
			t.Errorf("%+v", row)
		}
	}
	slices.Sort(kinds)
	if !slices.Equal(kinds, []string{"answer", "news", "receipt", "said"}) || rows[len(rows)-1].Kind != "news" || !strings.Contains(rows[len(rows)-1].Text, "喝水") {
		t.Fatalf("%s", reads(rows))
	}
}

// What Alex goes on with by itself has one result, and it stands in the place of
// what came to nothing before. What it was told for that is no word of his.
func TestTimelineShowsTheLatestOfWhatAlexWentOnWith(t *testing.T) {
	d := newOpenDesk(t)
	d.broken("整理值班手册", nil)
	before := timelineOf(t, d.h, "").Rows
	if len(before) != 2 || before[1].Kind != "failed" || before[1].Open == "" {
		t.Fatal(reads(before))
	}
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	step := d.carries()
	if rows := timelineOf(t, d.h, "").Rows; rows[0].State != "running" || rows[1].Kind != "said" || rows[1].Text != "没完成的都做掉" {
		t.Fatal(reads(rows))
	}
	d.finishes(step, "手册分三章")
	receipt := d.over(id)
	rows := timelineOf(t, d.h, "").Rows
	var got []string
	for _, r := range rows {
		got = append(got, r.Kind+" "+r.Text)
	}
	if n := slices.IndexFunc(rows, func(r *timelineRow) bool { return r.Text == "手册分三章" }); n < 0 || rows[n].Turn != before[0].Turn || len(rows[n].To) != 1 || rows[n].To[0].Text != "整理值班手册" || rows[0].State != "done" {
		t.Fatal(strings.Join(got, "\n"))
	}
	if last := rows[len(rows)-1]; last.Kind != "receipt" || !strings.HasPrefix(receipt, last.Text) && !last.More || slices.ContainsFunc(rows, func(r *timelineRow) bool { return r.Kind == "failed" }) {
		t.Fatal(strings.Join(got, "\n"))
	}
}

// What Alex says when a time has come takes nothing from the answers he was given,
// and is for none of the sentences since.
func TestTimelineShowsAWakeBesideTheAnswers(t *testing.T) {
	k := newTimer(t)
	first := k.send("先帮我想个猫的名字，两分钟后再提醒我给猫喂药", nil, nil)
	k.does(first, "叫年糕吧", func() { k.later(first, map[string]any{"then": "给猫喂药", "answer_only": true}) })
	k.does(k.send("年糕几岁算老", nil, nil), "十岁以后", nil)
	wake := k.due()
	rows := timelineOf(t, k.h, "").Rows
	if len(rows) != 5 || rows[3].State != "done" || rows[4].Text != "十岁以后" {
		t.Fatalf("while it says so:\n%s", reads(rows))
	}
	k.does(wake, "该给年糕喂药了", nil)
	rows = wantTimeline(t, k.h, "网页：先帮我想个猫的名字，两分钟后再提醒我给猫喂药 [done]", "回执："+rows[1].Text, "答：叫年糕吧 ← 先帮我想个猫的名字，两分钟后再提醒我给猫喂药",
		"网页：年糕几岁算老 [done]", "答：十岁以后 ← 年糕几岁算老", "答：该给年糕喂药了 ← ")
	if rows[5].Turn == rows[3].Turn {
		t.Fatalf("%+v", rows[5])
	}
}

func TestTimelineKeepsQueuedInputAcrossPagesAndRestart(t *testing.T) {
	h, mac := ownerDesk(t)
	a := sayOnWeb(viaDomain)(t, h, "", "跨设备核对提交")
	first := mac.dispatched(1)
	mac.works(first, "cli-1")
	mac.says(first, "part1", "核对当前分支。")
	mac.looksAt(first, "status")
	sayOnWeb(viaDomain)(t, h, a.ThreadID, "会话怎么归类")
	b := timelineOf(t, h, "").Rows[1]
	if b.State != "queued" || b.Words == "" {
		t.Fatalf("not queued: %+v", b)
	}
	mac.looksAt(first, "log")
	mac.answers(first, "两边提交一致。")
	mac.answers(mac.dispatched(2), "按项目归类。")
	wantTimeline(t, h, "域名：跨设备核对提交 [done]", "域名：会话怎么归类 [done]", "答：两边提交一致。 ← 跨设备核对提交", "答：按项目归类。 ← 会话怎么归类")
	check := func() {
		var all []*timelineRow
		for cursor := ""; ; {
			page := timelineOf(t, h, "?limit=1&before="+cursor)
			if len(page.Rows) != 1 || len(all) >= 4 {
				t.Fatalf("bad cursor %q: %+v", cursor, page)
			}
			all = append([]*timelineRow{page.Rows[0]}, all...)
			if cursor = page.Before; cursor == "" {
				break
			}
		}
		if len(all) != 4 || all[1].ID != b.ID || !all[1].At.Equal(b.At) || all[2].Turn != domain.MessageID(all[0].ID) || all[3].Turn != domain.MessageID(b.ID) {
			t.Fatalf("moved or misattributed: %s", reads(all))
		}
		trace := wholeOf(t, h, all[2].ID).ToolRuns
		if len(trace) != 2 || trace[0].ProgressBefore != "核对当前分支。" || trace[0].Target != "status" || trace[1].Target != "log" {
			t.Fatalf("wrong steps: %+v", trace)
		}
		thread, err := h.store.ThreadSnapshot(t.Context(), a.ThreadID, 100, "")
		if err != nil {
			t.Fatal(err)
		}
		for i, row := range all {
			if m := thread.Window.Messages[i]; string(m.ID) != row.ID || !m.CreatedAt.Equal(row.At) || row.Kind == "answer" && thread.Window.ReplyInputs[m.ID] != row.Turn {
				t.Fatalf("row %d: %+v, %+v", i, m, row)
			}
		}
	}
	check()
	h = rebootHub(t, h, mac)
	check()
}

func TestTimelineSplitsStreamingTextAtQueueArrival(t *testing.T) {
	for _, tool := range []bool{false, true} {
		t.Run(fmt.Sprintf("tool=%t", tool), func(t *testing.T) {
			h, mac := ownerDesk(t)
			a := sayOnWeb(viaDomain)(t, h, "", "核对进展")
			first := mac.dispatched(1)
			mac.works(first, "cli-1")
			mac.says(first, "one", "甲🧪")
			sayOnWeb(viaDomain)(t, h, a.ThreadID, "第二件")
			b := domain.MessageID(timelineOf(t, h, "").Rows[1].ID)
			mac.says(first, "one", "乙")
			sayOnWeb(viaDomain)(t, h, a.ThreadID, "第三件")
			c := domain.MessageID(timelineOf(t, h, "").Rows[2].ID)
			mac.says(first, "one", "丙")
			draft, err := h.store.OpenDraft(t.Context(), a.ThreadID, first.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			view, err := h.store.DraftCuts(t.Context(), a.ThreadID)
			if err != nil || view[b].Letters != 2 || view[c].Letters != 3 || view[b].Part != draft.ID || view[c].Part != draft.ID {
				t.Fatalf("active cuts %+v %v", view, err)
			}
			text := "甲🧪乙丙"
			if tool {
				mac.looksAt(first, "inspect")
				text = "检查好了"
			}
			mac.answers(first, text)
			mac.answers(mac.dispatched(2), "第二件好了")
			mac.answers(mac.dispatched(3), "第三件好了")
			waitForCondition(t, 3*time.Second, func() bool { return len(timelineOf(t, h, "").Rows) == 6 }, "all replies")
			h = rebootHub(t, h, mac)
			whole := wholeOf(t, h, timelineOf(t, h, "").Rows[3].ID)
			target := string(whole.ID)
			if tool {
				if len(whole.ToolRuns) != 1 || whole.ToolRuns[0].ProgressBefore != "甲🧪乙丙" {
					t.Fatalf("progress: %+v", whole.ToolRuns)
				}
				target = whole.ToolRuns[0].ID
			}
			if whole.Text != text || whole.Cuts[b].Part != target || whole.Cuts[c].Part != target || whole.Cuts[b].Letters != 2 || whole.Cuts[c].Letters != 3 {
				t.Fatalf("settled: %+v", whole)
			}
		})
	}
}

// What broke off after the owner had cut in twice ends below what he said last, and the
// turn that comes next does not take it for its own.
func TestBrokenReplyStaysInOrderWithWhatCutIt(t *testing.T) {
	for _, how := range []string{"failed", "lost"} {
		t.Run(how, func(t *testing.T) {
			h, mac := ownerDesk(t)
			a := sayOnWeb(viaDomain)(t, h, "", "核对进展")
			first := mac.dispatched(1)
			mac.works(first, "cli-1")
			mac.says(first, "one", "甲🧪\n\n")
			sayOnWeb(viaDomain)(t, h, a.ThreadID, "第二件")
			mac.says(first, "one", "乙")
			sayOnWeb(viaDomain)(t, h, a.ThreadID, "第三件")
			mac.says(first, "one", "丙")
			if how == "failed" {
				mac.fails(first, domain.ErrProtocol, "断开了")
			} else {
				sess, err := h.store.GetSession(t.Context(), first.SessionID)
				if err != nil || !h.reconcileSingleOrphan(t.Context(), sess, orphanLost) {
					t.Fatalf("not given up: %v", err)
				}
			}
			var half domain.Message
			waitForCondition(t, 3*time.Second, func() bool {
				w, err := h.store.ThreadWindow(t.Context(), a.ThreadID, 100, "")
				i := slices.IndexFunc(w.Messages, func(m domain.Message) bool { return m.Unfinished })
				if err != nil || i < 0 {
					return false
				}
				half = w.Messages[i]
				if w.ReplyInputs[half.ID] != w.Messages[0].ID {
					t.Fatalf("it answers %q", w.ReplyInputs[half.ID])
				}
				return true
			}, "what was written")
			cuts, err := h.store.DraftCuts(t.Context(), a.ThreadID)
			if err != nil || half.Content != "甲🧪\n\n乙丙" || len(cuts) != 2 {
				t.Fatalf("%q %+v %v", half.Content, cuts, err)
			}
			for _, cut := range cuts {
				if cut.Part != string(half.ID) {
					t.Errorf("the cut is not in the reply: %+v", cut)
				}
			}
			waiting, err := h.store.Followups(t.Context(), a.ThreadID)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range waiting {
				if !half.CreatedAt.After(f.At) {
					t.Errorf("%q came at %s, and the reply is put at %s", f.Text, f.At, half.CreatedAt)
				}
			}
		})
	}
}
