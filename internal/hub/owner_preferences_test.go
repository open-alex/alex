package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func (r *awayRig) preferences(mute []string, quiet map[string]any) {
	r.Helper()
	cfg := map[string]any{}
	b, _ := json.Marshal(r.h.GetFeishuConfig(r.Context()))
	_ = json.Unmarshal(b, &cfg)
	cfg["notice_preferences"] = map[string]any{"muted": mute, "quiet": quiet}
	w := r.web("PUT", "/api/v1/channels/feishu/config", cfg)
	if w.Code != http.StatusOK {
		r.Fatal(w.Code, w.Body)
	}
}

func (r *awayRig) quietThrough(d time.Duration) {
	now := r.now().UTC()
	r.preferences(nil, map[string]any{"enabled": true, "start": now.Add(-time.Hour).Format("15:04"), "end": now.Add(d).Format("15:04"), "zone": "UTC"})
}

func (r *awayRig) followupAlerts() {
	r.Helper()
	cfg := r.h.GetFeishuConfig(r.Context())
	cfg.NoticePreferences = &domain.NoticePreferences{RemindAgain: true}
	if _, err := r.h.UpdateFeishuConfig(r.Context(), cfg); err != nil {
		r.Fatal(err)
	}
}

func TestProactiveQuietRechecksAfterRestart(t *testing.T) {
	r := started(t)
	r.quietThrough(3 * time.Hour)
	r.ask(r.say("", "清理旧版本"), "apr_pending", "git clean -n")
	r.ask(r.say("", "稍后处理"), "apr_over", "git status")
	r.fail(r.say("", "写周报"), domain.ErrAPI5xx, "503")
	r.wait(time.Minute)
	r.want(0)
	if list := must(r.h.store.ListApprovals(t.Context(), "pending")); len(list) != 2 {
		t.Fatalf("quiet hours changed an approval: %v", list)
	}
	r.restart()
	r.want(0)
	if w := r.web("POST", "/api/v1/approvals/apr_over/resolve", map[string]any{"approved": false}); w.Code != http.StatusOK {
		t.Fatalf("resolve: %s", w.Body)
	}
	r.wait(3 * time.Hour)
	r.want(1, "2 件事", "写周报", "git clean -n")
	if strings.Contains(r.cards()[0], "git status") {
		t.Fatal("a resolved request was sent")
	}
	r.restart()
	r.wait(time.Hour)
	r.want(1)
}

func TestProactiveOnlyTheKindsWanted(t *testing.T) {
	r := started(t)
	r.preferences([]string{"approval"}, nil)
	r.ask(r.say("", "推分支"), "apr_muted", "git push")
	r.fail(r.say("", "查看服务"), domain.ErrAPI5xx, "503")
	r.wait(time.Minute)
	r.want(1, "查看服务")
	r.restart()
	r.wait(time.Hour)
	r.want(1)
	if len(must(r.h.store.ListApprovals(t.Context(), "pending"))) != 1 {
		t.Fatal("turning a notice off changed an approval")
	}
}

func TestProactiveUpdatesOneCardAcrossTicks(t *testing.T) {
	r := started(t)
	for i := range 4 {
		r.fail(r.say("", fmt.Sprintf("检查服务%d", i)), domain.ErrAPI5xx, "503")
		r.wait(2 * time.Minute)
		if i == 1 {
			r.restart()
		}
	}
	r.want(1, "检查服务0")
	for _, text := range []string{"4 件事", "检查服务0", "检查服务3"} {
		if !strings.Contains(r.lastPatch(), text) {
			t.Fatalf("latest combined card lacks %s: %s", text, r.lastPatch())
		}
	}
	r.wait(time.Hour)
	r.restart()
	r.want(1)
	r.fail(r.say("", "新故障"), domain.ErrAPI5xx, "503")
	r.wait(time.Minute)
	r.want(2, "新故障")
}

func TestProactiveHoursUseStartDate(t *testing.T) {
	q := &domain.QuietHours{Enabled: true, Zone: "Asia/Shanghai", NoticeHours: domain.NoticeHours{Start: "23:00", End: "08:30"}, Weekend: &domain.NoticeHours{Start: "22:00", End: "10:00"}}
	p := &domain.NoticePreferences{Quiet: q}
	for _, c := range []struct {
		at   string
		want bool
	}{
		{"2026-12-24T14:59:00Z", false}, // Thursday
		{"2026-12-24T15:00:00Z", true},
		{"2026-12-25T00:29:59Z", true},
		{"2026-12-25T00:30:00Z", false},
		{"2026-12-25T14:00:00Z", true}, // Friday
		{"2026-12-26T01:59:59Z", true},
		{"2026-12-27T01:59:59Z", true},
		{"2026-12-27T02:00:00Z", false},
		{"2026-12-27T14:00:00Z", false}, // Sunday
	} {
		at, err := time.Parse(time.RFC3339, c.at)
		if err != nil || noticeQuiet(p, at) != c.want {
			t.Errorf("%s: want %t", c.at, c.want)
		}
	}
	q.Zone, q.Weekend, q.Start, q.End = "America/New_York", nil, "01:00", "04:15"
	for _, c := range []struct {
		at   string
		want bool
	}{
		{"2026-03-08T05:59:59Z", false}, {"2026-03-08T06:00:00Z", true}, {"2026-03-08T08:14:59Z", true}, {"2026-03-08T08:15:00Z", false},
		{"2026-11-01T05:10:00Z", true}, {"2026-11-01T06:10:00Z", true}, {"2026-11-01T09:15:00Z", false},
	} {
		at, err := time.Parse(time.RFC3339, c.at)
		if err != nil || noticeQuiet(p, at) != c.want {
			t.Errorf("%s: want %t", c.at, c.want)
		}
	}
}

func TestProactiveRejectsInvalidPreferencesAndKeepsLast(t *testing.T) {
	r := started(t)
	r.quietThrough(3 * time.Hour)
	path := "/api/v1/channels/feishu/config"
	saved := r.h.GetFeishuConfig(t.Context()).NoticePreferences
	if saved == nil || saved.Quiet == nil {
		t.Fatal("not saved")
	}
	for _, bad := range []map[string]any{
		{"muted": []string{"unknown"}},
		{"quiet": map[string]any{"enabled": true, "start": "22:00", "end": "22:00"}},
		{"quiet": map[string]any{"enabled": true, "start": "25:00", "end": "09:00"}},
		{"quiet": map[string]any{"enabled": true, "start": "22:00", "end": "09:00", "zone": "Bad/Zone"}},
		{"quiet": map[string]any{"enabled": true, "start": "22:00", "end": "09:00", "weekend": map[string]any{"start": "1:00", "end": "08:00"}}},
	} {
		if w := r.web("PUT", path, map[string]any{"notice_preferences": bad}); w.Code != http.StatusBadRequest {
			t.Fatalf("%v: %d", bad, w.Code)
		}
	}
	// A client with the previous config shape does not reset quiet hours.
	cfg := r.h.GetFeishuConfig(t.Context())
	cfg.NoticePreferences = nil
	if w := r.web("PUT", path, cfg); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	r.restart()
	if got := r.h.GetFeishuConfig(t.Context()).NoticePreferences; got == nil || got.Quiet == nil || got.Quiet.End != saved.Quiet.End {
		t.Fatalf("lost hours: %v", got)
	}
}

func TestProactiveDeliversOnlyWhatHeAskedForDuringQuietHours(t *testing.T) {
	r := started(t)
	r.quietThrough(3 * time.Hour)
	res := r.say("", "跑完叫我")
	r.asks(res, map[string]any{"action": "tell_when_done"})
	r.answers(res, "全部通过")
	r.fail(r.say("", "故障一"), domain.ErrAPI5xx, "503")
	r.tick(time.Minute)
	r.want(1, "全部通过")
	task := r.say("", "提醒我喝水")
	r.asks(task, map[string]any{"action": "schedule", "what": "remind", "then": "喝水", "seconds": 3600})
	r.finish(task)
	r.tick(61 * time.Minute)
	r.want(2, "提醒你：喝水")
	r.preferences([]string{"failure"}, nil)
	r.restart()
	r.tick(24 * time.Hour)
	r.want(2)
}

func TestProactiveChangingHoursReleasesOnlyLiveRequests(t *testing.T) {
	r := started(t)
	r.quietThrough(3 * time.Hour)
	r.ask(r.say("", "推新分支"), "apr_live", "git push")
	recovered := r.say("", "整理手册")
	r.fail(recovered, domain.ErrAPI5xx, "503")
	r.wait(time.Minute)
	r.want(0)
	r.finish(r.say(recovered.ThreadID, "接着整理"))
	r.followupAlerts()
	r.wait(10 * time.Second)
	r.want(1, "git push", "批准")
	if strings.Contains(r.cards()[0], "整理手册") {
		t.Fatal("resolved item included")
	}
	r.wait(10 * time.Hour)
	r.want(2, "审批即将到期", "到期后不会执行")
	r.restart()
	r.wait(time.Hour)
	r.want(2)
}

func TestProactiveChoiceRemindedOnceAndNeverPicked(t *testing.T) {
	r := newChoiceRig(t)
	r.followupAlerts()
	res := r.begins("导出功能要做哪一版")
	id := r.asks(res)
	r.wait(time.Minute)
	r.want(1, "导出功能差一半")
	r.wait(23 * time.Hour)
	r.want(1)
	r.restart()
	r.wait(time.Hour)
	r.want(2, "最后提醒")
	r.wait(48 * time.Hour)
	r.want(2)
	if c := r.open(res.ThreadID); c.ID != id {
		t.Fatal("choice was answered")
	}
}

func TestProactiveOverdueConditionAndNoProgressNoise(t *testing.T) {
	r := started(t)
	ctx := t.Context()
	r.wait(24 * time.Hour)
	r.want(0)
	if len(r.rows()) != 0 {
		t.Fatal("empty day wrote notices")
	}
	ag, _, err := r.h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	goal := func(name string) domain.MissionID {
		m, _, err := r.h.store.CreateMission(ctx, domain.Mission{AgentID: ag.ID, Title: name}, name, nil, nil, "owner")
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	dep, mid := goal("先构建"), goal("等构建完成再测")
	if _, err := r.h.registerWait(ctx, mid, waitRequest{Kind: "mission", Mission: dep, Instruction: "检查", Deadline: r.now().Add(2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	r.wait(90 * time.Minute)
	r.want(0)
	r.forward(31 * time.Minute)
	r.h.tickControls(ctx)
	r.wait(time.Minute)
	r.want(1, "等待超时", "查看进度")
	r.restart()
	r.wait(time.Hour)
	r.want(1)
	if len(must(r.h.store.ListMissionMailbox(ctx, mid))) != 0 {
		t.Fatal("notice started a turn")
	}
}

func TestProactiveMissedRunOptInOnceUntilRecovery(t *testing.T) {
	r := started(t)
	r.followupAlerts()
	conn := r.h.nodes.conn("nod_test")
	r.h.nodes.detachConn("nod_test", conn)
	r.task(map[string]any{"name": "交周报", "kind": "once", "schedule_expr": "+1h"})
	r.tick(time.Hour)
	r.wait(59 * time.Minute)
	r.want(0)
	r.wait(61 * time.Second)
	r.want(1, "交周报", "还没开始", "条件满足后会自动补跑")
	r.restart()
	r.wait(time.Hour)
	r.want(1)
}

func TestProactiveMissionAwaitingConfirmation(t *testing.T) {
	r := started(t)
	ctx := t.Context()
	first := r.say("", "接口你来做完")
	mid := r.asks(first, map[string]any{"action": "goal", "hold": true, "goal": "做完接口", "milestones": []string{"接口改完"}})["mission_id"].(string)
	r.answers(first, "接口已更新，内部附件地址不进入提醒")
	r.h.tickControls(ctx)
	next := r.say("", "接口做完后部署")
	r.asks(next, map[string]any{"action": "wait", "until": "mission", "mission_id": mid, "confirmed": true, "then": "部署到演练站"})
	r.answers(next, "等你确认")
	r.h.tickControls(ctx)
	r.wait(time.Minute)
	r.want(1, "做完接口", "等你确认", "查看进度")
	var sent noticeState
	if err := json.Unmarshal([]byte(r.rows()[0].PayloadJSON), &sent); err != nil || sent.Message == "" {
		t.Fatal("missing Feishu message")
	}
	if got, err := r.h.store.ThreadOfNotice(ctx, sent.Message); err != nil || got != first.ThreadID {
		t.Fatalf("single confirmation belongs to %s, got %s: %v", first.ThreadID, got, err)
	}
	if strings.Contains(r.cards()[0], "内部附件地址") {
		t.Fatal("reply leaked into the alert")
	}
	r.restart()
	r.wait(time.Hour)
	r.want(1)
}

func TestProactiveHeldNoticesNeverTransferToANewBinding(t *testing.T) {
	r := started(t)
	r.quietThrough(3 * time.Hour)
	r.ask(r.say("", "检查清单"), "apr_bound", "git status")
	r.fail(r.say("", "核对服务"), domain.ErrAPI5xx, "503")
	r.wait(time.Minute)
	r.want(0)
	if len(r.rows()) != 2 {
		t.Fatal("nothing was held")
	}
	cfg := r.h.GetFeishuConfig(t.Context())
	cfg.OwnerOpenID = "ou_replaced"
	if _, err := r.h.UpdateFeishuConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	r.restart()
	r.wait(3 * time.Hour)
	for _, row := range r.rows() {
		if row.Status != "canceled" {
			t.Fatalf("left %s on new binding", row.Status)
		}
	}
	for _, call := range r.mock.snapshotCalls() {
		if strings.Contains(call.Body, "ou_replaced") {
			t.Fatal("a deferred message went to the new binding")
		}
	}
}

func TestProactiveMutedBeforeNetworkReturned(t *testing.T) {
	r := started(t)
	r.online(false)
	r.ask(r.say("", "核对清单"), "apr_pending", "git status")
	r.wait(time.Minute)
	r.preferences([]string{"approval"}, nil)
	r.online(true)
	r.wait(time.Minute)
	r.want(0)
	r.restart()
	r.wait(11 * time.Hour)
	r.want(0)
	if w := r.web("POST", "/api/v1/approvals/apr_pending/resolve", map[string]any{"approved": false}); w.Code != http.StatusOK {
		t.Fatal(w.Body)
	}
	r.preferences(nil, nil)
	r.wait(time.Minute)
	r.want(0)
}

func TestProactivePatchOmitsResolvedEvents(t *testing.T) {
	r := started(t)
	one := r.say("", "第一个故障")
	r.fail(one, domain.ErrAPI5xx, "503")
	r.fail(r.say("", "第二个故障"), domain.ErrAPI5xx, "503")
	r.wait(time.Minute)
	r.want(1, "第一个故障", "第二个故障")
	r.finish(r.say(one.ThreadID, "继续"))
	r.fail(r.say("", "第三个故障"), domain.ErrAPI5xx, "503")
	r.wait(time.Minute)
	r.want(1)
	if card := r.lastPatch(); strings.Contains(card, "第一个故障") || !strings.Contains(card, "第二个故障") || !strings.Contains(card, "第三个故障") {
		t.Fatalf("stale digest: %s", card)
	}
	total := len(r.mock.snapshotCalls())
	r.wait(time.Minute)
	r.restart()
	r.wait(time.Minute)
	if n := len(r.mock.snapshotCalls()); n != total {
		t.Errorf("unchanged digest called Feishu again, %d calls before, %d after", total, n)
	}
}

// A summary can contain one conversation and another event with no
// conversation at all. Quoting the summary must not select the former.
func TestProactiveMixedSummaryNeedsAnExplicitConversation(t *testing.T) {
	r := started(t)
	r.followupAlerts()
	task := r.task(map[string]any{"name": "巡检", "kind": "once", "schedule_expr": "+1h"})
	tr := must(r.h.store.GetTrigger(t.Context(), task))
	tr.State.Waits = "设备暂时不在线"
	saveTrigger(t.Context(), r.h, tr)
	res := r.say("", "检查发布结果")
	r.fail(res, domain.ErrAPI5xx, "503")
	r.wait(2*time.Hour + time.Minute)
	r.want(1, "检查发布结果", "巡检")
	if len(r.rows()) != 2 {
		t.Fatal("not a summary")
	}
	var state noticeState
	if err := json.Unmarshal([]byte(r.rows()[0].PayloadJSON), &state); err != nil || state.Message == "" {
		t.Fatal("missing Feishu message")
	}
	if thread, err := r.h.store.ThreadOfNotice(t.Context(), state.Message); err == nil || thread != "" {
		t.Fatalf("summary automatically selected %s", thread)
	}
}
