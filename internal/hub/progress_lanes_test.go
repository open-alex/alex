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
	mid := asks(t, h, cmd, map[string]any{"action": "goal", "goal": "登录页上线"})["mission_id"].(string)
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
		return domain.MissionID(asks(t, h, cmd, map[string]any{"action": "goal", "goal": "登录页上线"})["mission_id"].(string))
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

// What failed long ago is history. On the day Alex learns to show failures, the
// months before must not come up all at once.
func TestOldFailuresDoNotComeUp(t *testing.T) {
	h, cmds := ownerSite(t)
	ctx := t.Context()
	start := time.Now()
	setTestNow(h, start)
	say := func(prompt string, ago time.Duration, end func(protocol.DispatchCommandParams)) domain.ThreadID {
		t.Helper()
		id := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": prompt}, viaLocal).ThreadID
		end(nextDispatch(t, cmds))
		if _, err := h.store.Writer().ExecContext(ctx, `UPDATE threads SET updated_at=? WHERE id=?`, start.Add(-ago).UTC().Format(time.RFC3339Nano), id); err != nil {
			t.Fatal(err)
		}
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

	if p := board(t, h); len(p.Owner) != 1 || p.Owner[0].Thread != last {
		t.Fatalf("on the first day %d wait for the owner: %+v", len(p.Owner), p.Owner)
	}
	for _, id := range []domain.ThreadID{first, limit} {
		if lanes, _ := placed(t, h, inThread(id)); len(lanes) != 0 {
			t.Errorf("old news in %v", lanes)
		}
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
}
