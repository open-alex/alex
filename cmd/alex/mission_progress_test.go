package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
	"github.com/open-alex/alex/internal/store"
)

type progressTransport func(*http.Request) (*http.Response, error)

func (f progressTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Exercise CLI flag parsing and stdout with only an in-memory mission detail response.
func progressOutput(t *testing.T, status domain.MissionStatus, items []store.MissionMailboxItem, flags ...string) string {
	t.Helper()
	return progressOutputWith(t, status, items, nil, flags...)
}

// A nil delivery omits the field, as an older Hub does.
func progressOutputWith(t *testing.T, status domain.MissionStatus, items []store.MissionMailboxItem, delivery *hub.MissionDelivery, flags ...string) string {
	t.Helper()
	payload := map[string]any{
		"mission":   domain.Mission{ID: "mis_test", CurrentRevisionNo: 2, Title: "验证进度", Status: status},
		"revisions": []domain.MissionRevision{{RevisionNo: 1, CreatedAt: time.Unix(100, 0)}, {RevisionNo: 2, CreatedAt: time.Unix(200, 0)}},
		"mailbox":   items,
	}
	if delivery != nil {
		payload["delivery"] = delivery
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALEX_HUB", "http://mission.invalid")
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	args, stdout, transport := os.Args, os.Stdout, http.DefaultTransport
	defer func() { os.Args, os.Stdout, http.DefaultTransport = args, stdout, transport }()
	os.Args = append([]string{"alex", "mission", "progress", "mis_test"}, flags...)
	os.Stdout = writer
	requests := 0
	http.DefaultTransport = progressTransport(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.Method != http.MethodGet || r.URL.String() != "http://mission.invalid/api/v1/missions/mis_test" || r.Body != nil {
			t.Errorf("unexpected request: %s %s body=%v", r.Method, r.URL, r.Body)
		}
		if r.Header.Get("X-Alex-Web") != "1" || r.Header.Get("Origin") != "http://mission.invalid" {
			t.Error("missing owner headers for progress evidence")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})
	main()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(reader)
	if err != nil || requests != 1 {
		t.Fatalf("requests=%d read error=%v", requests, err)
	}
	return string(out)
}

func TestMissionProgress(t *testing.T) {
	type item = store.MissionMailboxItem
	advance := func(rev int, status, state string) item {
		return item{Status: status, Instruction: "核实交付", Advance: &store.MissionAdvance{Revision: rev, State: state}}
	}
	ready := advance(2, "done", "ready")
	ready.Advance.Summary = "修复了导出文件名"
	ready.Advance.Evidence = "go test ./export"
	old := advance(1, "done", "ready")
	old.Advance.Summary = "旧版交付"
	paused := advance(2, "cancelled", "paused")
	review := advance(2, "needs_review", "paused")
	coordinating := advance(2, "in_flight", "running")
	coordinating.Advance.Phase = "review"
	queued := item{Status: "pending", Instruction: "手动检查"}
	running := item{Status: "in_flight", Instruction: "手动导出"}
	manual := item{Status: "done", Instruction: "追加检查", Result: "检查结束"}
	before, after := time.Unix(150, 0), time.Unix(210, 0)
	earlierManual := item{Status: "done", Instruction: "旧版手动指令", EnqueuedAt: before, StartedAt: &before}
	laterManual := item{Status: "done", Instruction: "新版手动指令", EnqueuedAt: before, StartedAt: &after}
	previous := advance(2, "done", "ready")
	previous.Advance.Summary = "上轮交付"
	for _, tc := range []struct {
		name                string
		status              domain.MissionStatus
		items               []item
		state, phase, actor string
	}{
		{"new", "active", nil, "idle", "未启动", "本人"},
		{"queued", "active", []item{advance(2, "pending", "queued")}, "queued", "待派发", "系统"},
		{"running", "active", []item{advance(2, "in_flight", "running")}, "running", "执行中", "系统"},
		{"coordinating", "active", []item{coordinating}, "running", "协调回合执行中", "系统正在核对"},
		{"uncertain", "active", []item{review, ready, queued}, "needs_review", "待核对", "本人核对"},
		{"uncertainManual", "paused", []item{{Status: "needs_review"}, running}, "needs_review", "待核对", "本人核对"},
		{"uncertainAdvance", "blocked", []item{advance(2, "done", "needs_review")}, "needs_review", "待核对", "本人核对"},
		{"unresolvedOldRun", "active", []item{advance(1, "needs_review", "paused"), queued}, "needs_review", "旧版本执行结果待核对", "本人核对"},
		{"reviewed", "active", []item{advance(2, "reviewed", "paused")}, "paused", "已暂停", "本人"},
		{"blocked", "active", []item{ready, advance(2, "done", "blocked")}, "blocked", "待决策", "本人"},
		{"blockedStatus", "blocked", nil, "blocked", "待决策", "本人"},
		{"paused", "active", []item{ready, paused}, "paused", "已暂停", "本人"},
		{"pausedStatus", "paused", []item{queued}, "paused", "已暂停", "本人"},
		{"stopping", "active", []item{advance(2, "in_flight", "paused")}, "paused", "已暂停", "本人"},
		{"ready", "active", []item{paused, ready}, "ready", "待验收", "本人"},
		{"accepted", "completed", []item{ready}, "completed", "未核实独立交付", "本人核对交付证据"},
		{"archived", "archived", []item{ready}, "archived", "已归档", "无需"},
		{"revised", "active", []item{old}, "idle", "未启动", "本人"},
		{"oldRunning", "active", []item{advance(1, "in_flight", "running")}, "idle", "未启动，旧版本指令仍在执行", "本人等待"},
		{"oldStopping", "active", []item{advance(1, "in_flight", "paused")}, "idle", "未启动，旧版本指令仍在执行", "本人等待"},
		{"oldRunWithQueue", "active", []item{advance(1, "in_flight", "paused"), queued}, "queued", "待派发", "系统需等待旧版本"},
		{"oldManual", "active", []item{old, earlierManual}, "idle", "未启动", "本人"},
		{"oldManualRunning", "active", []item{{Status: "in_flight", StartedAt: &before}}, "idle", "旧版本指令仍在执行", "本人等待"},
		{"oldManualUnknown", "active", []item{{Status: "needs_review", StartedAt: &before}, queued}, "needs_review", "旧版本执行结果待核对", "本人核对"},
		{"manualQueuedBeforeRevision", "active", []item{{Status: "pending", EnqueuedAt: before}}, "queued", "待派发", "系统"},
		{"oldControlWithLaterClock", "active", []item{{Status: "done", ControlRevision: 1, StartedAt: &after}}, "idle", "未启动", "本人"},
		{"currentControlWithEarlierClock", "active", []item{{Status: "done", ControlRevision: 2, StartedAt: &before}}, "idle", "手动指令已执行", "本人查看最新结果"},
		{"manualStartedAfterRevision", "active", []item{old, laterManual}, "idle", "手动指令已执行", "本人查看最新结果"},
		{"manualQueued", "active", []item{paused, queued}, "queued", "待派发", "系统"},
		{"manualRunning", "active", []item{ready, running, queued}, "running", "执行中", "系统"},
		{"manualAfterUncertain", "active", []item{review, manual}, "needs_review", "待核对", "本人核对"},
		{"resumeQueued", "active", []item{previous, manual, advance(2, "pending", "queued")}, "queued", "待派发", "系统"},
		{"resumeRunning", "active", []item{previous, manual, coordinating}, "running", "协调回合执行中", "系统正在核对"},
		{"resumeReady", "active", []item{previous, manual, ready}, "ready", "待验收", "本人"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := progressOutput(t, tc.status, tc.items, "--json")
			var got struct {
				ID       string               `json:"mission_id"`
				Revision int                  `json:"revision"`
				Status   domain.MissionStatus `json:"status"`
				State    string               `json:"state"`
				Summary  string               `json:"summary"`
				Next     string               `json:"next_action"`
			}
			if err := json.Unmarshal([]byte(raw), &got); err != nil {
				t.Fatalf("expected one JSON object: %v: %q", err, raw)
			}
			if got.ID != "mis_test" || got.Revision != 2 || got.Status != tc.status || got.State != tc.state ||
				!strings.Contains(got.Summary, tc.phase) || !strings.Contains(got.Next, tc.actor) {
				t.Errorf("want %s/%s/%s, got %s", tc.state, tc.phase, tc.actor, raw)
			}
			if tc.state == "ready" && (!strings.Contains(got.Summary, ready.Advance.Summary) || !strings.Contains(got.Next, "验收")) {
				t.Errorf("missing delivery or acceptance step: %s", raw)
			}
			out := progressOutput(t, tc.status, tc.items)
			head, _, _ := strings.Cut(out, "执行历史")
			lines := strings.SplitN(head, "\n", 3)
			if len(lines) < 3 || !strings.Contains(lines[0], tc.phase) || lines[1] != "下一步："+got.Next {
				t.Fatalf("missing phase or next action on first screen: %q", out)
			}
			if strings.Contains(raw+out, "自动验收") || (tc.state != "ready" && strings.Contains(raw+head, "待验收")) {
				t.Errorf("misleading acceptance: %s / %s", raw, out)
			}
			if strings.Contains(raw+head, old.Advance.Summary) || strings.Contains(raw+head, previous.Advance.Summary) {
				t.Errorf("stale delivery leaked into current summary: %s / %s", raw, head)
			}
			if strings.Contains(tc.actor, "等待") && strings.Contains(raw+head, "mission advance") {
				t.Errorf("expected wait for previous revision: %s / %s", raw, head)
			}
		})
	}
}

func TestMissionProgressManualAfterReady(t *testing.T) {
	ready := store.MissionMailboxItem{
		Instruction: "检查导出", Status: "done",
		Advance: &store.MissionAdvance{Revision: 2, State: "ready", Summary: "旧交付摘要", Evidence: "export.log"},
	}
	for _, tc := range []struct {
		status, result, message, phase string
	}{
		{"done", "新的回执", "", "已执行"},
		{"failed", "", "执行错误", "失败"},
		{"reviewed", "", "已人工确认", "已核对"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			items := []store.MissionMailboxItem{ready, {
				Instruction: "追加检查", Status: tc.status, Result: tc.result, Error: tc.message,
			}}
			raw := progressOutput(t, "active", items, "--json")
			var got missionProgress
			if err := json.Unmarshal([]byte(raw), &got); err != nil {
				t.Fatal(err)
			}
			out := progressOutput(t, "active", items)
			head, history, _ := strings.Cut(out, "执行历史\n")
			if got.State != "idle" || got.Status != "active" || !strings.Contains(got.Summary, tc.phase) ||
				!strings.Contains(got.NextAction, "本人查看最新结果") || !strings.Contains(head, tc.phase) ||
				!strings.Contains(head, "下一步："+got.NextAction+"\n") {
				t.Errorf("want latest manual outcome and owner follow-up, got %s / %s", raw, head)
			}
			for _, stale := range []string{"待验收", "旧交付摘要", "未启动", "已验收", "自动验收"} {
				if strings.Contains(raw+head, stale) {
					t.Errorf("misleading current progress: %q", stale)
				}
			}
			want := "rev.2  ready  检查导出  旧交付摘要  export.log\n手动  " + tc.status + "  追加检查  " + tc.result + tc.message + "\n"
			if history != want {
				t.Errorf("history = %q, want %q", history, want)
			}
		})
	}
}

// A reply, a ready summary or the completed status is not a delivery. Only
// the Hub's receipt-derived verdict may say so.
func TestMissionProgressCompletionNeedsDeliveryReceipts(t *testing.T) {
	reply := store.MissionMailboxItem{Instruction: "修复导出", Status: "done", Advance: &store.MissionAdvance{Revision: 2, State: "ready", Summary: "已回复：修好了"}}
	partial := &hub.MissionDelivery{Passed: 2, Steps: 5, OpenTasks: 1, Unchecked: 1, Checklist: []store.CheckResult{
		{Step: "独立检查", Passed: true, Detail: "校验通过"},
		{Step: "构建", Passed: true, Detail: "aaaa · bbbb"},
		{Step: "分支集成", Detail: "快进失败\n存在冲突"},
		{Step: "演练部署", Missing: true, Detail: "尚未收到本次回执"},
		{Step: "健康回读", Missing: true, Detail: "尚未收到本次回执"},
	}}
	const unverified = "已标记完成，未核实独立交付"
	for _, tc := range []struct {
		name     string
		delivery *hub.MissionDelivery
		verified bool
		phase    string
		want     []string
	}{
		{"olderHub", nil, false, unverified, []string{"交付核验：Hub 未返回交付记录\n"}},
		{"replyOnly", &hub.MissionDelivery{}, false, unverified, []string{"交付核验：没有独立检查记录\n"}},
		{"partial", partial, false, unverified, []string{
			"交付核验：完成清单 2/5 项已满足，1 个子任务未完成，1 条验收条件未勾选\n",
			"完成清单\n- 独立检查 · 已满足 · 校验通过\n- 构建 · 已满足 · aaaa · bbbb\n- 分支集成 · 未满足 · 快进失败 存在冲突\n- 演练部署 · 无法判断 · 尚未收到本次回执\n- 健康回读 · 无法判断 · 尚未收到本次回执\n",
		}},
		{"viewerCounts", &hub.MissionDelivery{Passed: 3, Steps: 5}, false, unverified, []string{"交付核验：完成清单 3/5 项已满足\n"}},
		{"verified", &hub.MissionDelivery{Verified: true, Passed: 5, Steps: 5}, true, "已做完，每一步检查都通过", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := []store.MissionMailboxItem{reply}
			raw := progressOutputWith(t, "completed", items, tc.delivery, "--json")
			var got missionProgress
			if err := json.Unmarshal([]byte(raw), &got); err != nil {
				t.Fatal(err)
			}
			out := progressOutputWith(t, "completed", items, tc.delivery)
			head, _, _ := strings.Cut(out, "执行历史")
			if got.State != "completed" || got.DeliveryVerified != tc.verified || !strings.HasPrefix(got.Summary, tc.phase) ||
				!strings.Contains(head, "当前阶段："+tc.phase+"\n下一步："+got.NextAction+"\n") {
				t.Fatalf("want %s verified=%v, got %s / %q", tc.phase, tc.verified, raw, head)
			}
			for _, s := range tc.want {
				if !strings.Contains(head, s) {
					t.Errorf("missing %q in %q", s, head)
				}
			}
			if tc.verified {
				if !strings.Contains(got.NextAction, "无需操作") || strings.Contains(head, "交付核验") {
					t.Errorf("verified delivery still flagged: %s / %q", raw, head)
				}
				return
			}
			for _, claim := range []string{"已完成", "已核验", "无需操作"} {
				if strings.Contains(raw+head, claim) {
					t.Errorf("unverified delivery claimed %q: %s / %q", claim, raw, head)
				}
			}
			if !strings.Contains(got.NextAction, "本人核对交付证据") {
				t.Errorf("no owner follow-up: %s", raw)
			}
		})
	}
}

func TestMissionProgressHistory(t *testing.T) {
	out := progressOutput(t, "active", []store.MissionMailboxItem{
		{Instruction: "手动检查", Status: "done", Result: "原始回执"},
		{Instruction: "旧指令", Advance: &store.MissionAdvance{Revision: 1, State: "failed", Summary: "旧结果", Evidence: "old.log"}, Error: "原始错误"},
		{Instruction: "交付检查", Advance: &store.MissionAdvance{Revision: 2, State: "ready", Summary: "完整交付摘要\n第二行", Evidence: "evidence.log"}},
	})
	if !strings.Contains(out, "手动  done  手动检查  原始回执\nrev.1  failed  旧指令  旧结果  old.log  原始错误\nrev.2  ready  交付检查  完整交付摘要\n第二行  evidence.log\n") {
		t.Fatalf("missing original history: %q", out)
	}
}
