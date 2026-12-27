package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func TestContinuationViewOnlyForTheOwner(t *testing.T) {
	d := trialSite(t)
	mid, first := d.assign()
	d.finish(first, "第一份有签名，第二份待核对。")
	second := d.next()
	d.mu.Lock()
	d.answer = decide.Done
	d.mu.Unlock()
	d.finish(second, "两份签名都已核对。")
	d.rests()
	path := "/api/v1/missions/" + string(mid)
	w := webCall(t, d.h, "GET", path, nil, viaDomain)
	var payload struct {
		Continuation struct {
			Round    int    `json:"round"`
			Limit    int    `json:"limit"`
			State    string `json:"state"`
			CanStop  bool   `json:"can_stop"`
			Evidence []struct {
				Round    int
				Decision string
				Summary  string
				Reply    string `json:"reply_id"`
			}
		}
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &payload) != nil {
		t.Fatal(w.Code)
	}
	r := payload.Continuation
	if r.Limit != 8 || r.CanStop || r.Round != 2 || r.State != "done" || len(r.Evidence) != 2 || !strings.Contains(r.Evidence[0].Summary, "第一份有签名") || r.Evidence[1].Summary != "两份签名都已核对。" {
		t.Errorf("没有对齐两轮的公开结果")
	}
	if strings.Contains(w.Body.String(), "这是你负责的同一个目标") || strings.Contains(w.Body.String(), `"judge"`) || strings.Contains(w.Body.String(), `"fingerprint"`) {
		t.Error("返回了内部指令或判断模型状态")
	}
	if m := missionStatus(t, d.h, mid); m != domain.MissionActive {
		t.Error("已给出结果不代表验收通过")
	}
	read := webCall(t, d.h, "GET", path, nil, noOwner)
	if strings.Contains(read.Body.String(), `"continuation"`) || strings.Contains(read.Body.String(), "这是你负责的同一个目标") {
		t.Error("旁观者收到内部状态或指令")
	}
}

func TestContinuationStopMustMatchTheCurrentGrant(t *testing.T) {
	d := trialSite(t)
	mid, first := d.assign()
	run := trialOf(t.Context(), d.h, mid)
	path := "/api/v1/threads/" + string(first.ThreadID) + "/interrupt?continuation="
	if w := webCall(t, d.h, "POST", path+run.ID, nil, noOwner); w.Code != 403 {
		t.Fatalf("旁观者可停止: %d", w.Code)
	}
	if w := webCall(t, d.h, "POST", path+"run_old", nil, viaDomain); w.Code != 409 {
		t.Fatalf("过期页面停止了新任务: %d", w.Code)
	}
	if !trialOf(t.Context(), d.h, mid).active() || d.mac.count(protocol.MethodInterruptTurn) != 0 {
		t.Fatal("影响了当前交代")
	}
	if w := webCall(t, d.h, "POST", path+run.ID, nil, viaDomain); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if d.mac.stopped(1).SessionID != first.SessionID {
		t.Fatal("停的不是当前轮")
	}
	d.mac.killed(first)
	if trialOf(t.Context(), d.h, mid).State != "stopped" {
		t.Fatal("没有停")
	}
}

func TestContinuationStopSecondRoundDoesNotSendTwice(t *testing.T) {
	d := trialSite(t)
	mid, first := d.assign()
	d.later(time.Second) // after the receipt for the goal
	for _, kind := range []string{"command", "thinking"} {
		p := map[string]any{"id": "check-" + kind, "kind": kind, "tool": "private-tool-name", "target": "private-target", "status": "running"}
		d.mac.event(first.SessionID, protocol.EventToolStarted, ending(first, p))
		p["status"], p["output_preview"] = "ok", "private-output"
		d.mac.event(first.SessionID, protocol.EventToolCompleted, ending(first, p))
	}
	d.later(time.Second)
	d.changed(first, "private-filename")
	carryOn(t.Context(), d.h)
	second := d.next()
	d.mac.works(second, "second")
	view := func() continuationReceipt {
		t.Helper()
		w := webCall(t, d.h, "GET", "/api/v1/missions/"+string(mid), nil, viaDomain)
		var page struct{ Continuation continuationReceipt }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil {
			t.Fatal(w.Code)
		}
		record, _ := json.Marshal(page.Continuation)
		if strings.Contains(string(record), "private-") {
			t.Fatal("命令、文件名或思考经过进入推进摘要")
		}
		return page.Continuation
	}
	r := view()
	if r.Round != 2 || !r.CanStop || len(r.Evidence) != 1 || r.Evidence[0].OK != 1 || r.Evidence[0].Files != 1 || !r.Evidence[0].Progress {
		t.Fatal("执行记录未绑定第一轮的事实", r)
	}
	path := "/api/v1/threads/" + string(first.ThreadID) + "/interrupt?continuation=" + r.ID
	for range 2 {
		if w := webCall(t, d.h, "POST", path, nil, viaDomain); w.Code != 200 {
			t.Fatalf("同一次停止应幂等: %d %s", w.Code, w.Body)
		}
	}
	if got := d.mac.stopped(1); got.SessionID != second.SessionID || d.mac.count(protocol.MethodInterruptTurn) != 1 {
		t.Fatal("没有只停一次当前续轮")
	}
	d.mac.killed(second)
	d.rests()
	if after := view(); after.CanStop || after.State != "stopped" || after.Round != 2 || len(after.Evidence) != 1 {
		t.Fatal("按停后丢了记录或重新发出", after)
	}
}

func TestContinuationEarlierRevisionIsOnlyHistory(t *testing.T) {
	d := trialSite(t)
	mid, first := d.assign()
	d.changed(first, "example")
	run := trialOf(t.Context(), d.h, mid)
	path := "/api/v1/missions/" + string(mid)
	if w := webCall(t, d.h, "POST", path+"/revise", map[string]any{"goal": "换成周报"}, viaDomain); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	w := webCall(t, d.h, "GET", path, nil, viaDomain)
	var payload struct{ Continuation continuationReceipt }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &payload) != nil || !payload.Continuation.Historical || payload.Continuation.CanStop {
		t.Fatal("旧版授权被当成当前任务", w.Code)
	}
	w = webCall(t, d.h, "POST", "/api/v1/threads/"+string(first.ThreadID)+"/interrupt?continuation="+run.ID, nil, viaDomain)
	if w.Code != 409 {
		t.Fatal("切换目标后仍能按旧版停止", w.Code)
	}
}

func TestContinuationOmitsRecalledReplyAndPromptEcho(t *testing.T) {
	d := trialSite(t)
	mid, first := d.assign()
	d.finish(first, "不再展示的样例答复")
	second := d.next()
	d.mu.Lock()
	d.answer = decide.Done
	d.mu.Unlock()
	d.finish(second, "重复了一段执行器输入："+second.UserPrompt)
	read := trialOf(t.Context(), d.h, mid)
	if len(read.Evidence) != 2 {
		t.Fatal("expected two rounds")
	}
	if _, err := d.h.store.Writer().ExecContext(t.Context(), "UPDATE messages SET recalled=1 WHERE id=?", read.Evidence[0].Reply); err != nil {
		t.Fatal(err)
	}
	w := webCall(t, d.h, "GET", "/api/v1/missions/"+string(mid), nil, viaDomain)
	var payload struct{ Continuation continuationReceipt }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &payload) != nil || len(payload.Continuation.Evidence) != 2 {
		t.Fatal(w.Code)
	}
	for _, r := range payload.Continuation.Evidence {
		if r.Reply != "" || r.Summary != "" {
			t.Error("不应提供隐藏答复或重复内部指令的摘要和链接")
		}
	}
	if strings.Contains(w.Body.String(), "只用获准的本地文件工具") || strings.Contains(w.Body.String(), "不再展示的样例答复") {
		t.Error("受限指令或撤回答复进入详情")
	}
}
