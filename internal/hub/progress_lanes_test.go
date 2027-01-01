package hub

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func fails(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams, class domain.ErrorClass, message string) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"error_class": class, "message": message, "command_id": cmd.CommandID})
	if err != nil {
		t.Fatal(err)
	}
	h.handleNodeEvent(t.Context(), protocol.NodeEventParams{SessionID: cmd.SessionID, EventType: protocol.EventSessionError, Payload: raw})
}

func goalBreaksOff(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams) domain.MissionID {
	t.Helper()
	mid := asks(t, h, cmd, map[string]any{"action": "goal", "hold": true, "goal": "登录页上线"})["mission_id"].(string)
	fails(t, h, cmd, domain.ErrAPI5xx, "503")
	h.tickControls(t.Context())
	return domain.MissionID(mid)
}

// placed finds the lanes that show something, by its conversation or mission.
func placed(t *testing.T, h *Hub, is func(ProgressItem) bool) (lanes []string, item ProgressItem) {
	t.Helper()
	p := board(t, h)
	for _, lane := range []struct {
		name  string
		items []ProgressItem
	}{{"正在做", p.Doing}, {"等你", p.Owner}, {"等条件", p.Waiting}, {"刚完成", p.Done}, {"已回复", p.Replied}, {"待开始", p.Idle}, {"已中断", p.Interrupted}} {
		for _, it := range lane.items {
			if is(it) {
				lanes, item = append(lanes, lane.name), it
			}
		}
	}
	return lanes, item
}

func inThread(id domain.ThreadID) func(ProgressItem) bool {
	return func(it ProgressItem) bool { return it.Thread == id }
}

func ofMission(id domain.MissionID) func(ProgressItem) bool {
	return func(it ProgressItem) bool { return it.Mission == id }
}

// Where something is shown follows from what is on record about it, and from
// nothing else: not from who set the goal where, and not from what a reply says.
func TestEveryFactHasItsLane(t *testing.T) {
	say := func(t *testing.T, h *Hub, prompt string) domain.ThreadID {
		return speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": prompt}, viaLocal).ThreadID
	}
	goal := func(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams) domain.MissionID {
		return domain.MissionID(asks(t, h, cmd, map[string]any{"action": "goal", "hold": true, "goal": "登录页上线"})["mission_id"].(string))
	}
	for _, tc := range []struct {
		name  string
		lane  string
		phase string
		says  []string
		do    func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) func(ProgressItem) bool
	}{
		{"对话失败", "等你", "failed", []string{"没做完", "模型服务出错", "过一会儿"}, func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) func(ProgressItem) bool {
			id := say(t, h, "查一下慢查询")
			fails(t, h, nextDispatch(t, cmds), domain.ErrAPI5xx, "503")
			return inThread(id)
		}},
		{"额度停下", "等你", "failed", []string{"没做完", "额度"}, func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) func(ProgressItem) bool {
			id := say(t, h, "查一下慢查询")
			fails(t, h, nextDispatch(t, cmds), domain.ErrRateLimit, "429")
			return inThread(id)
		}},
		{"目标的一轮失败", "等你", "failed", []string{"没做完", "模型服务出错"}, func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) func(ProgressItem) bool {
			say(t, h, "登录页你盯到上线")
			return ofMission(goalBreaksOff(t, h, nextDispatch(t, cmds)))
		}},
		{"目标的一轮断在半路", "已中断", "outcome_unknown", []string{"执行结果待核对"}, func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) func(ProgressItem) bool {
			say(t, h, "登录页你盯到上线")
			cmd := nextDispatch(t, cmds)
			mid := goal(t, h, cmd)
			if err := h.store.UpdateThreadState(t.Context(), cmd.SessionID, domain.SlotReleased, "outcome_unknown"); err != nil {
				t.Fatal(err)
			}
			return ofMission(mid)
		}},
		{"本人停下的对话", "", "", nil, func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) func(ProgressItem) bool {
			id := say(t, h, "查一下慢查询")
			cmd := nextDispatch(t, cmds)
			mustStop(t, h, id, "")
			fails(t, h, cmd, domain.ErrProtocol, "signal: killed")
			return inThread(id)
		}},
		{"对话里定的目标只有一条回答", "已回复", "replied", nil, func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) func(ProgressItem) bool {
			say(t, h, "登录页你盯到上线")
			cmd := nextDispatch(t, cmds)
			mid := goal(t, h, cmd)
			finishReply(t, h, cmd)
			h.tickControls(t.Context())
			return ofMission(mid)
		}},
		{"从来没安排过", "待开始", "idle", nil, func(t *testing.T, h *Hub, _ <-chan protocol.DispatchCommandParams) func(ProgressItem) bool {
			w := webCall(t, h, "POST", "/api/v1/missions", map[string]any{"title": "整理照片", "goal": "整理照片"}, nil)
			var made struct{ Mission struct{ ID domain.MissionID } }
			if err := json.Unmarshal(w.Body.Bytes(), &made); err != nil || made.Mission.ID == "" {
				t.Fatal(err, w.Body)
			}
			return ofMission(made.Mission.ID)
		}},
		{"取消了等待", "待开始", "idle", []string{"等待已取消"}, func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams) func(ProgressItem) bool {
			id := say(t, h, "一小时后再看日志")
			cmd := nextDispatch(t, cmds)
			asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 3600, "then": "再看日志"})
			asks(t, h, cmd, map[string]any{"action": "cancel_wait"})
			finishReply(t, h, cmd)
			h.tickControls(t.Context())
			return ofMission(mustThread(t, h, id).MissionID)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			lanes, it := placed(t, h, tc.do(t, h, cmds))
			if got := strings.Join(lanes, "、"); got != tc.lane || it.Phase != tc.phase {
				t.Fatalf("in %q as %q, want %q as %q: %+v", got, it.Phase, tc.lane, tc.phase, it)
			}
			for _, part := range tc.says {
				if !strings.Contains(it.Detail, part) {
					t.Errorf("says %q, not %q", it.Detail, part)
				}
			}
		})
	}
}

// A failure the owner has seen is out of the way until the next one.
func TestSeenFailureLeavesUntilTheNext(t *testing.T) {
	h, cmds := ownerSite(t)
	id := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "查一下慢查询"}, viaLocal).ThreadID
	fails(t, h, nextDispatch(t, cmds), domain.ErrAPI5xx, "503")
	_, it := placed(t, h, inThread(id))
	if it.Message == "" {
		t.Fatalf("nothing to mark as seen: %+v", it)
	}
	see := func(id string, edit func(*http.Request)) int {
		t.Helper()
		return webCall(t, h, "POST", "/api/v1/progress/seen", map[string]string{"message_id": id}, edit).Code
	}
	if code := see("msg_nobody", nil); code != 404 {
		t.Errorf("an unknown message was marked: %d", code)
	}
	if code := see(it.Message, func(r *http.Request) { r.Header.Del("X-Alex-Web") }); code != 403 {
		t.Errorf("a program marked it: %d", code)
	}
	if lanes, _ := placed(t, h, inThread(id)); !slices.Equal(lanes, []string{"等你"}) {
		t.Fatalf("already gone: %v", lanes)
	}
	if code := see(it.Message, nil); code != 200 {
		t.Fatalf("not marked: %d", code)
	}
	if lanes, _ := placed(t, h, inThread(id)); len(lanes) != 0 {
		t.Fatalf("still in %v", lanes)
	}
	tell(t, h, id, "再试一次", nil)
	fails(t, h, nextDispatch(t, cmds), domain.ErrAPI5xx, "503")
	if lanes, _ := placed(t, h, inThread(id)); !slices.Equal(lanes, []string{"等你"}) {
		t.Fatalf("the next failure is in %v", lanes)
	}
}

// A task that fails every quarter of an hour is one thing to look at.
func TestScheduledTaskFailsInOneRow(t *testing.T) {
	h, cmds := ownerSite(t)
	w := webCall(t, h, "POST", "/api/v1/triggers", map[string]any{"name": "巡检", "kind": "interval", "schedule_expr": "15m", "prompt": "看看告警", "tier": "workhorse", "enabled": true}, nil)
	var tr struct{ ID domain.TriggerID }
	if err := json.Unmarshal(w.Body.Bytes(), &tr); err != nil || tr.ID == "" {
		t.Fatal(err, w.Code, w.Body)
	}
	run := func() protocol.DispatchCommandParams {
		t.Helper()
		if _, _, err := h.FireTriggerByID(t.Context(), tr.ID); err != nil {
			t.Fatal(err)
		}
		return nextDispatch(t, cmds)
	}
	rows := func() (out []ProgressItem) {
		for _, it := range board(t, h).Owner {
			if strings.Contains(it.Title, "巡检") {
				out = append(out, it)
			}
		}
		return out
	}
	finishReply(t, h, run())
	for range 3 {
		fails(t, h, run(), domain.ErrAPI5xx, "503")
	}
	got := rows()
	if len(got) != 1 || got[0].Phase != "failed" || !strings.Contains(got[0].Detail, "连续 3 次没做完") {
		t.Fatalf("%+v", got)
	}
	if w := webCall(t, h, "POST", "/api/v1/progress/seen", map[string]string{"message_id": got[0].Message}, nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if got = rows(); len(got) != 0 {
		t.Fatalf("an earlier run took its place: %+v", got)
	}
	fails(t, h, run(), domain.ErrAPI5xx, "503")
	if got = rows(); len(got) != 1 || !strings.Contains(got[0].Detail, "连续 4 次没做完") {
		t.Fatalf("%+v", got)
	}
	finishReply(t, h, run())
	if got = rows(); len(got) != 0 {
		t.Fatalf("it works again: %+v", got)
	}
}

// Stopping a run says nothing about the ones that failed before it.
func TestAStoppedRunDoesNotHideTheFailures(t *testing.T) {
	h, cmds := ownerSite(t)
	w := webCall(t, h, "POST", "/api/v1/triggers", map[string]any{"name": "巡检", "kind": "interval", "schedule_expr": "15m", "prompt": "看看告警", "tier": "workhorse", "enabled": true}, nil)
	var tr struct{ ID domain.TriggerID }
	if err := json.Unmarshal(w.Body.Bytes(), &tr); err != nil || tr.ID == "" {
		t.Fatal(err, w.Code, w.Body)
	}
	run := func() protocol.DispatchCommandParams {
		t.Helper()
		if _, _, err := h.FireTriggerByID(t.Context(), tr.ID); err != nil {
			t.Fatal(err)
		}
		return nextDispatch(t, cmds)
	}
	want := func(when, detail string) {
		t.Helper()
		lanes, it := placed(t, h, func(it ProgressItem) bool { return it.Title == "定时任务「巡检」" && it.Phase == "failed" })
		if detail == "" && len(lanes) != 0 || detail != "" && (!slices.Equal(lanes, []string{"等你"}) || !strings.Contains(it.Detail, detail)) {
			t.Fatalf("%s: %v %+v", when, lanes, it)
		}
	}
	for range 3 {
		fails(t, h, run(), domain.ErrAPI5xx, "503")
	}
	want("three failed", "连续 3 次没做完")
	for range 2 {
		cmd := run()
		sess, err := h.store.GetSession(t.Context(), cmd.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		want("the next one runs", "连续 3 次没做完")
		mustStop(t, h, sess.ThreadID, "")
		fails(t, h, cmd, domain.ErrProtocol, "signal: killed")
		want("he stopped it", "连续 3 次没做完")
	}
	fails(t, h, run(), domain.ErrAPI5xx, "503")
	want("it fails again", "连续 4 次没做完")
	finishReply(t, h, run())
	want("it works again", "")
}

// Two conversations work for one goal. That one of them broke off is not undone
// by an answer in the other.
func TestAnAnswerElsewhereDoesNotHideAFailure(t *testing.T) {
	for _, first := range []string{"失败之后另一个才答", "另一个还在跑时失败"} {
		t.Run(first, func(t *testing.T) {
			h, cmds := ownerSite(t)
			tid := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "登录页你盯到上线"}, viaLocal).ThreadID
			cmd := nextDispatch(t, cmds)
			mid := domain.MissionID(asks(t, h, cmd, map[string]any{"action": "goal", "hold": true, "goal": "登录页上线"})["mission_id"].(string))
			finishReply(t, h, cmd)
			h.tickControls(t.Context())
			other := mustSend(t, h, map[string]any{"prompt": "另外看一下日志", "mission_id": mid, "external_chat_id": "second"}).ThreadID
			second := nextDispatch(t, cmds)
			if other == tid {
				t.Fatal("not another conversation")
			}
			answer := func() protocol.DispatchCommandParams {
				tell(t, h, tid, "接口怎么样了", map[string]any{"permission_mode": "plan"}) // so it need not wait for the directory
				return nextDispatch(t, cmds)
			}
			if first == "失败之后另一个才答" {
				fails(t, h, second, domain.ErrAPI5xx, "503")
				finishReply(t, h, answer())
			} else {
				cmd := answer()
				fails(t, h, second, domain.ErrAPI5xx, "503")
				finishReply(t, h, cmd)
			}
			h.tickControls(t.Context())
			lanes, it := placed(t, h, ofMission(mid))
			if !slices.Equal(lanes, []string{"等你"}) || it.Phase != "failed" || it.Thread != other {
				t.Fatalf("%v %+v", lanes, it)
			}
			if w := webCall(t, h, "POST", "/api/v1/progress/seen", map[string]string{"message_id": it.Message}, nil); w.Code != 200 {
				t.Fatal(w.Body)
			}
			if lanes, _ = placed(t, h, ofMission(mid)); !slices.Equal(lanes, []string{"已回复"}) {
				t.Fatalf("after he has seen it: %v", lanes)
			}
		})
	}
}

// What he says to a goal that waits for something can fail like anything else.
func TestAFailureWhileTheGoalWaits(t *testing.T) {
	h, cmds := ownerSite(t)
	tid := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "一小时后再看日志"}, viaDomain).ThreadID
	cmd := nextDispatch(t, cmds)
	asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 3000, "then": "再看日志"})
	finishReply(t, h, cmd)
	h.tickControls(t.Context())
	mid := mustThread(t, h, tid).MissionID
	tell(t, h, tid, "顺便查一下磁盘", nil)
	fails(t, h, nextDispatch(t, cmds), domain.ErrAPI5xx, "503")
	h.tickControls(t.Context())
	lanes, it := placed(t, h, ofMission(mid))
	if !slices.Equal(lanes, []string{"等你"}) || it.Phase != "failed" || !strings.Contains(it.Detail, "没做完") {
		t.Fatalf("%v %+v", lanes, it)
	}
	if w := webCall(t, h, "POST", "/api/v1/progress/seen", map[string]string{"message_id": it.Message}, nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if lanes, _ = placed(t, h, ofMission(mid)); !slices.Equal(lanes, []string{"等条件"}) {
		t.Fatalf("after he has seen it: %v", lanes)
	}
	setTestNow(h, h.now().Add(51*time.Minute))
	h.tickControls(t.Context())
	if next := nextDispatch(t, cmds); !strings.Contains(next.UserPrompt, "再看日志") {
		t.Fatalf("%+v", next)
	}
}

// What the owner says after a thing is done does not list it a second time.
func TestDoneOnceUnderOneName(t *testing.T) {
	h, cmds := ownerSite(t)
	h.SetClock(func() time.Time { return time.Now().UTC() })
	tid := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "把标题改短"}, viaLocal).ThreadID
	changed(t, h, nextDispatch(t, cmds))
	passes(t, h, mustThread(t, h, tid).MissionID)
	time.Sleep(2 * time.Millisecond)
	tell(t, h, tid, "刚才改了哪几处？", nil)
	finishReply(t, h, nextDispatch(t, cmds))
	h.tickControls(t.Context())
	if done := board(t, h).Done; len(done) != 1 || done[0].Title != "把标题改短" || !done[0].Verified {
		t.Fatalf("%+v", done)
	}
	// Another thing done there has its own name, and its own row.
	tell(t, h, tid, "再加一个日期", nil)
	changed(t, h, nextDispatch(t, cmds))
	passes(t, h, mustThread(t, h, tid).MissionID)
	if done := board(t, h).Done; len(done) != 2 || done[0].Title != "再加一个日期" {
		t.Fatalf("%+v", done)
	}
}

// endedAt has what was done in some conversations end at another time.
func endedAt(t *testing.T, h *Hub, at time.Time, ids ...domain.ThreadID) {
	t.Helper()
	for _, id := range ids {
		for _, set := range []string{`UPDATE threads SET updated_at=?1 WHERE id=?2`, `UPDATE instructions SET updated_at=?1 WHERE session_id IN (SELECT id FROM sessions WHERE thread_id=?2)`} {
			if _, err := h.store.Writer().Exec(set, at.UTC().Format(time.RFC3339Nano), id); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// What failed long ago is history. On the day Alex learns to show failures, the
// months before must not come up all at once. What stopped at a limit is not
// over: it was on the page before, and can go on.
func TestOldFailuresDoNotComeUp(t *testing.T) {
	h, cmds := ownerSite(t)
	start := time.Now()
	setTestNow(h, start)
	say := func(prompt string, ago time.Duration, end func(protocol.DispatchCommandParams)) domain.ThreadID {
		t.Helper()
		id := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": prompt}, viaLocal).ThreadID
		end(nextDispatch(t, cmds))
		endedAt(t, h, start.Add(-ago), id)
		return id
	}
	broke := func(cmd protocol.DispatchCommandParams) { fails(t, h, cmd, domain.ErrAPI5xx, "503") }
	last, first := domain.ThreadID(""), domain.ThreadID("")
	for range 5 {
		first = say("两个月前的", 60*24*time.Hour, broke)
		say("三天前的", 3*24*time.Hour, broke)
	}
	limit := say("上个月停在额度", 30*24*time.Hour, func(cmd protocol.DispatchCommandParams) { fails(t, h, cmd, domain.ErrRateLimit, "429") })
	goal := mustThread(t, h, say("两个月前的目标", 60*24*time.Hour, func(cmd protocol.DispatchCommandParams) { goalBreaksOff(t, h, cmd) })).MissionID
	last = say("昨晚的", 10*time.Hour, broke)

	if p := board(t, h); len(p.Owner) != 2 || p.Owner[0].Thread != last || p.Owner[1].Thread != limit || !strings.Contains(p.Owner[1].Detail, "额度") {
		t.Fatalf("on the first day %d wait for the owner: %+v", len(p.Owner), p.Owner)
	}
	if lanes, _ := placed(t, h, inThread(first)); len(lanes) != 0 {
		t.Errorf("old news in %v", lanes)
	}
	if _, err := h.store.TellNews(t.Context(), nil, domain.Message{ID: "news-1", ThreadID: first, Content: "提醒你：交周报", CreatedAt: start}, "", false); err != nil {
		t.Fatal(err)
	}
	if lanes, _ := placed(t, h, inThread(first)); len(lanes) != 0 {
		t.Errorf("a reminder there brings it up again in %v", lanes)
	}
	// An open goal does not drop out of sight with it.
	if lanes, it := placed(t, h, ofMission(goal)); !slices.Equal(lanes, []string{"待开始"}) || !strings.Contains(it.Detail, "上一轮没做完") {
		t.Errorf("the old goal is in %v: %+v", lanes, it)
	}
	setTestNow(h, start.Add(6*24*time.Hour))
	if lanes, _ := placed(t, h, inThread(last)); !slices.Equal(lanes, []string{"等你"}) {
		t.Errorf("after six days in %v", lanes)
	}
	setTestNow(h, start.Add(8*24*time.Hour))
	if lanes, _ := placed(t, h, inThread(last)); len(lanes) != 0 {
		t.Errorf("after eight days still in %v", lanes)
	}
	_, it := placed(t, h, inThread(limit))
	if w := webCall(t, h, "POST", "/api/v1/progress/seen", map[string]string{"message_id": it.Message}, nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if p := board(t, h); len(p.Owner) != 0 {
		t.Errorf("he has seen it: %+v", p.Owner)
	}
}

// "Just done" is about the last day, whatever kind of thing was done. What the
// owner only talked about says that it was answered, not that it was delivered.
func TestJustDoneIsTheLastDay(t *testing.T) {
	h, cmds := ownerSite(t)
	start := time.Now()
	setTestNow(h, start)
	id := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "慢查询一般怎么看"}, viaLocal).ThreadID
	finishReply(t, h, nextDispatch(t, cmds))
	mid := alexsOwn(t, h)
	if err := h.store.ChangeMission(t.Context(), mid, store.MissionChange{Action: "complete", Checked: &[]int{}, Revision: 1}); err != nil {
		t.Fatal(err)
	}
	if w := webCall(t, h, "POST", "/api/v1/triggers", map[string]any{"name": "巡检", "kind": "interval", "schedule_expr": "15m", "prompt": "看看告警", "tier": "workhorse", "enabled": true}, nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	list, err := h.store.ListTriggers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, _, err := h.FireTriggerByID(t.Context(), list[0].ID); err != nil {
			t.Fatal(err)
		}
		finishReply(t, h, nextDispatch(t, cmds))
	}
	p := board(t, h)
	if len(p.Done) != 3 || p.Done[2].Thread != id || p.Done[2].Phase != "replied" || p.Done[2].Detail != "已回复" || p.Done[1].Mission != mid || p.Done[0].Title != "定时任务「巡检」" {
		t.Fatalf("%+v", p.Done)
	}
	text := summaryOf(t, h, false)
	if !strings.Contains(text, "刚完成 · 3") || !strings.Contains(text, "已回复") || strings.Contains(text, "最近结束") {
		t.Errorf("%s", text)
	}
	setTestNow(h, start.Add(25*time.Hour))
	if p = board(t, h); len(p.Done) != 0 {
		t.Fatalf("a day later: %+v", p.Done)
	}
}

// The summary Feishu gets has to say what there is to decide and lead there.
func TestSummarySaysWhatThereIsToDecide(t *testing.T) {
	r := started(t)
	res := r.say("", "把发布分支推上去")
	r.ask(res, "apr_first", "git push origin release-4")
	r.wait(50 * time.Second)
	node := nameOfDevice(t.Context(), r.h, res.NodeID)
	at := r.h.cfg.PrivateWeb
	r.h.cfg.PrivateWeb = nil // no address was ever set
	plain := summaryOf(t, r.h, false)
	for _, part := range []string{"把发布分支推上去", "批准或拒绝：git push origin release-4 · " + node, "批准按钮在", "发你的那张卡上"} {
		if !strings.Contains(plain, part) {
			t.Errorf("lacks %q: %s", part, plain)
		}
	}
	if strings.Contains(plain, "](") {
		t.Errorf("a link that leads nowhere: %s", plain)
	}
	r.h.cfg.PrivateWeb = at
	if text := summaryOf(t, r.h, false); !strings.Contains(text, "[把发布分支推上去](https://alex.example.org/c/"+string(res.ThreadID)+")") {
		t.Errorf("no way to it: %s", text)
	}
	if text := summaryOf(t, r.h, true); !strings.Contains(text, "[把发布分支推上去](/c/"+string(res.ThreadID)+")") || !strings.Contains(text, "git push origin release-4") {
		t.Errorf("on the page: %s", text)
	}
	var page Progress
	if err := json.Unmarshal(r.web("GET", "/api/v1/progress", nil).Body.Bytes(), &page); err != nil || len(page.Owner) != 1 || page.Owner[0].Detail != "批准或拒绝：git push origin release-4 · "+node {
		t.Errorf("%+v %v", page.Owner, err)
	}
}

// How long it has been going on counts from the start of the turn. What it is at are
// the executor's own words, never the command it runs.
func TestWorkShowsItsStartAndLastWords(t *testing.T) {
	h, cmds := ownerSite(t)
	setTestNow(h, time.Now().UTC())
	id := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "查一下慢查询"}, viaLocal).ThreadID
	cmd := nextDispatch(t, cmds)
	_, first := placed(t, h, inThread(id))
	if first.Phase != "running" || first.Step != "" || time.Since(first.Since).Abs() > time.Minute {
		t.Fatalf("%+v", first)
	}
	var seq int64
	event := func(kind string, payload map[string]string) {
		t.Helper()
		seq++
		time.Sleep(2 * time.Millisecond)
		setTestNow(h, time.Now().UTC())
		payload["command_id"] = cmd.CommandID
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		h.handleNodeEvent(t.Context(), protocol.NodeEventParams{SessionID: cmd.SessionID, Seq: seq, EventType: kind, Payload: raw})
	}
	for _, tc := range []struct{ kind, text, want string }{
		{"command", "go test ./...", ""},
		{"says", "先看**慢日志**。\n\n- 再读 [计划](docs/plan.md)：", "再读 计划"},
		{"command", "/bin/zsh -lc 'go vet ./... && ls'", "再读 计划"},
		{"thinking", "", "再读 计划"},
		{"says", "对照 `/Users/x/work/app/slow.log` 里的三条\n\n```sh\nmake check\n```\n| 表 | 行 |", "对照 slow.log 里的三条"},
		{"file", "internal/hub/progress.go", "对照 slow.log 里的三条"},
	} {
		if tc.kind == "says" {
			event(protocol.EventAssistantDelta, map[string]string{"text": tc.text, "part": domain.NewID("p")})
		} else {
			event(protocol.EventToolStarted, map[string]string{"id": domain.NewID("trn"), "kind": tc.kind, "tool": "shell", "target": tc.text})
		}
		if _, it := placed(t, h, inThread(id)); it.Step != tc.want || !it.Since.Equal(first.Since) {
			t.Errorf("after %s %q: %q since %v, want %q since %v", tc.kind, tc.text, it.Step, it.Since, tc.want, first.Since)
		}
	}
	finishReply(t, h, cmd)

	// The next turn starts afresh, and a goal set in it counts from there too.
	time.Sleep(2 * time.Millisecond)
	tell(t, h, id, "再看看索引", nil)
	next := nextDispatch(t, cmds)
	_, again := placed(t, h, inThread(id))
	if again.Step != "" || !again.Since.After(first.Since) {
		t.Errorf("%+v", again)
	}
	asks(t, h, next, map[string]any{"action": "goal", "goal": "慢查询都有索引"})
	if _, it := placed(t, h, inThread(id)); it.Mission == "" || !it.Since.Equal(again.Since) || it.Step != "" {
		t.Errorf("%+v", it)
	}
}

// What a goal was told to do, a command or a path maybe, is no answer to what it is
// doing. That its device is gone is one.
func TestInstructionIsNotWhatItIsDoing(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	var made struct{ Mission domain.Mission }
	w := webCall(t, h, "POST", "/api/v1/missions", map[string]string{"title": "慢查询", "goal": "慢查询都有索引"}, viaLocal)
	if err := json.Unmarshal(w.Body.Bytes(), &made); err != nil || w.Code != 200 && w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w = webCall(t, h, "POST", "/api/v1/missions/"+string(made.Mission.ID)+"/instruct", map[string]string{"instruction": "cd /srv/app && make check", "harness": "fake"}, viaLocal); w.Code >= 300 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	mac.dispatched(1)
	// A record from before this was kept has nothing but the instruction.
	if _, err := h.store.Writer().Exec("UPDATE mission_workspace SET control_json='' WHERE mission_id=?", made.Mission.ID); err != nil {
		t.Fatal(err)
	}
	doing := func() ProgressItem {
		t.Helper()
		var p Progress
		if err := json.Unmarshal(webCall(t, h, "GET", "/api/v1/progress", nil, viaLocal).Body.Bytes(), &p); err != nil || len(p.Doing) != 1 {
			t.Fatalf("%+v %v", p, err)
		}
		return p.Doing[0]
	}
	if it := doing(); it.Detail != "正在做" || it.Step != "" {
		t.Errorf("%+v", it)
	}
	mac.drop()
	if it := doing(); it.Phase != "offline" || !strings.Contains(it.Detail, "mac 不在线") {
		t.Errorf("%+v", it)
	}
}

// What Alex began himself is not among what got done, whatever it is called. A
// conversation of the owner's with the same name is.
func TestJustDoneIsWhatHeAskedFor(t *testing.T) {
	h, cmds := ownerSite(t)
	setTestNow(h, time.Now().UTC())
	ask := func() domain.ThreadID {
		t.Helper()
		id := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看「desk」上的历史对话"}, viaLocal).ThreadID
		finishReply(t, h, nextDispatch(t, cmds))
		return id
	}
	his, reads, greets, found := ask(), ask(), ask(), ask()
	if err := h.store.SetSystemState(t.Context(), historyThread(reads), "1"); err != nil {
		t.Fatal(err)
	}
	for id, change := range map[domain.ThreadID]string{
		greets: `UPDATE messages SET sender_type='assistant' WHERE rowid=(SELECT MIN(rowid) FROM messages WHERE thread_id=?)`,
		found:  `UPDATE threads SET begun_by='alex' WHERE id=?`,
	} {
		if _, err := h.store.Writer().Exec(change, id); err != nil {
			t.Fatal(err)
		}
	}
	if done := board(t, h).Done; len(done) != 1 || done[0].Thread != his {
		t.Errorf("%+v", done)
	}
}

// When he wants to confirm a task before the next one begins, both say so. A
// reply nobody checked is enough of an end for a task by itself, but not when
// the next one starts from it.
func TestWaitSaysWhoHoldsItUp(t *testing.T) {
	for _, tc := range []struct {
		name  string
		phase string
		says  string
		ends  func(*testing.T, *Hub, protocol.DispatchCommandParams, domain.MissionID)
	}{
		{"检查通过", "confirm", "「做完接口」在等你确认做完", func(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams, mid domain.MissionID) {
			changed(t, h, cmd)
			finishReply(t, h, cmd)
			passes(t, h, mid)
		}},
		{"只有回答", "confirm", "「做完接口」在等你确认做完", func(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams, _ domain.MissionID) {
			finishReply(t, h, cmd)
		}},
		{"没做完", "failed", "「做完接口」没做完，在等你处理", func(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams, _ domain.MissionID) {
			fails(t, h, cmd, domain.ErrAPI5xx, "503")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			say := func(prompt string, ask map[string]any) (protocol.DispatchCommandParams, domain.MissionID) {
				speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": prompt}, viaLocal)
				cmd := nextDispatch(t, cmds)
				return cmd, domain.MissionID(asks(t, h, cmd, ask)["mission_id"].(string))
			}
			cmd, first := say("接口你来做完", map[string]any{"action": "goal", "hold": true, "goal": "做完接口", "milestones": []string{"接口改完"}})
			tc.ends(t, h, cmd, first)
			h.tickControls(t.Context())
			cmd, second := say("接口做完后部署", map[string]any{"action": "wait", "until": "mission", "mission_id": string(first), "confirmed": true, "then": "部署到演练站"})
			finishReply(t, h, cmd)
			h.tickControls(t.Context())

			lanes, before := placed(t, h, ofMission(first))
			if strings.Join(lanes, "、") != "等你" || before.Phase != tc.phase || len(before.Holds) != 1 || !strings.Contains(before.Holds[0], "部署") {
				t.Fatalf("%v %+v", lanes, before)
			}
			lanes, after := placed(t, h, ofMission(second))
			if strings.Join(lanes, "、") != "等条件" || !strings.Contains(after.Detail, tc.says) {
				t.Fatalf("%v %+v", lanes, after)
			}
			if c := board(t, h).Conditions; len(c) != 1 || c[0].Note != tc.says {
				t.Fatalf("%+v", c)
			}
			if tc.phase != "confirm" {
				return
			}
			if before.Revision != 1 || !slices.Equal(before.Criteria, []string{"接口改完"}) || before.Generation == "" {
				t.Fatalf("nothing to confirm it with: %+v", before)
			}
			if w := webCall(t, h, "POST", "/api/v1/missions/"+string(first)+"/workspace", map[string]any{"revision": before.Revision, "action": "complete", "checked": []int{0}}, viaDomain); w.Code != http.StatusOK {
				t.Fatal(w.Code, w.Body)
			}
			setTestNow(h, h.now().Add(2*conditionInterval))
			h.tickControls(t.Context())
			if next := nextDispatch(t, cmds); !strings.Contains(next.UserPrompt, "部署到演练站") {
				t.Fatalf("%+v", next)
			}
		})
	}
}

// The owner can also say what comes next instead.
func TestConfirmTakesAnInstructionToo(t *testing.T) {
	h, cmds := ownerSite(t)
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "接口你来做完"}, viaLocal)
	cmd := nextDispatch(t, cmds)
	mid := domain.MissionID(asks(t, h, cmd, map[string]any{"action": "goal", "goal": "做完接口"})["mission_id"].(string))
	finishReply(t, h, cmd)
	h.tickControls(t.Context())
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "接口做完后部署"}, viaLocal)
	next := nextDispatch(t, cmds)
	asks(t, h, next, map[string]any{"action": "wait", "until": "mission", "mission_id": string(mid), "confirmed": true, "then": "部署到演练站"})
	finishReply(t, h, next)
	_, it := placed(t, h, ofMission(mid))
	if w := webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/answer", map[string]any{"generation": it.Generation, "instruction": "再补上分页"}, nil); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if again := nextDispatch(t, cmds); again.ThreadID != cmd.ThreadID || !strings.Contains(again.UserPrompt, "再补上分页") {
		t.Fatalf("%+v", again)
	}
}
