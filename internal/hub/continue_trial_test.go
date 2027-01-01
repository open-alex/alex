package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

type trialDesk struct {
	*openDesk
	mu      sync.Mutex
	answer  string
	reports []decide.Report
	atJudge chan struct{}
	resume  chan struct{}
}

func trialSite(t *testing.T) *trialDesk {
	d := &trialDesk{openDesk: newOpenDesk(t), answer: decide.GoOn}
	judge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			State     string                     `json:"state"`
			Questions map[string]json.RawMessage `json:"questions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		if q.Questions["stands"] == nil {
			http.Error(w, "unrelated", http.StatusBadRequest)
			return
		}
		var report decide.Report
		if err := json.Unmarshal([]byte(q.State), &report); err != nil {
			t.Error(err)
			return
		}
		d.mu.Lock()
		d.reports = append(d.reports, report)
		answer := d.answer
		at, resume := d.atJudge, d.resume
		d.mu.Unlock()
		if at != nil {
			close(at)
			select {
			case <-resume:
			case <-r.Context().Done():
				return
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": map[string]any{"stands": map[string]any{"choice": answer, "probabilities": map[string]float64{answer: 0.99}}}})
	}))
	t.Cleanup(judge.Close)
	at := judge.URL + "/v1/systemone"
	d.h.cfg.ContinueTrial, d.h.cfg.ContinueModel = at, "local"
	d.managed()
	setClassifier(t, d.h, true, nil, map[string]any{"endpoint": at, "model": "local"})
	return d
}

func (d *trialDesk) managed() {
	d.h.nodes.mu.Lock()
	d.h.nodes.conns[d.mac.id].boundedWork = true
	d.h.nodes.conns[d.mac.id].managedCodex = true
	d.h.nodes.conns[d.mac.id].managedVersion = 2
	d.h.nodes.mu.Unlock()
}

func (d *trialDesk) assign() (domain.MissionID, protocol.DispatchCommandParams) {
	d.t.Helper()
	result := ownerEntries["域名"](d.t, d.h, "", "两份核对报告都由你负责到底")
	cmd := d.next()
	d.mac.works(cmd, "cli-"+string(cmd.SessionID))
	asks(d.t, d.h, cmd, map[string]any{"action": "goal", "goal": "核对两份报告", "milestones": []string{"甲的结果", "乙的结果"}})
	return mustThread(d.t, d.h, result.ThreadID).MissionID, cmd
}

func (d *trialDesk) finish(cmd protocol.DispatchCommandParams, text string) {
	d.t.Helper()
	d.finishes(cmd, text)
	waitForCondition(d.t, 3*time.Second, func() bool { return d.h.AtRest(d.t.Context(), cmd.ThreadID) }, "the turn to end")
	d.h.tickControls(d.t.Context())
	carryOn(d.t.Context(), d.h)
}

func TestContinueTrialOneGoal(t *testing.T) {
	d := trialSite(t)
	mid, first := d.assign()
	d.finish(first, "第一份报告核对完成，第二份还没检查。")
	if state := trialOf(t.Context(), d.h, mid); state == nil || state.Round != 2 {
		t.Fatalf("no second round: %+v", state)
	}
	second := d.next()
	if second.By != protocol.ByTask || !second.BoundedWork || second.PermissionMode == domain.PermBypass || second.ThreadID != first.ThreadID || !strings.Contains(second.UserPrompt, "核对两份报告") {
		t.Fatalf("wrong dispatch: %+v", second)
	}
	d.mu.Lock()
	d.answer = decide.Done
	d.mu.Unlock()
	d.finish(second, "甲和乙都已逐一核对，结果一致。")
	d.rests()
	if r := trialOf(t.Context(), d.h, mid); r == nil || r.State != decide.Done || len(r.Evidence) != 2 {
		t.Fatalf("unexpected status: %+v", r)
	}
	p, err := d.h.progress(t.Context())
	if err != nil || !slices.ContainsFunc(p.Owner, func(item ProgressItem) bool {
		return item.Mission == mid && item.Phase == "confirm" && len(item.Criteria) == 2
	}) {
		t.Fatalf("owner unable to review: %+v %v", p.Owner, err)
	}
	if missionStatus(t, d.h, mid) != domain.MissionActive {
		t.Fatal("the model accepted its own result")
	}
}

func TestContinueTrialBatch(t *testing.T) {
	d := trialSite(t)
	id := d.broken("整理目录", nil)
	waitForCondition(t, 3*time.Second, func() bool { return d.h.AtRest(t.Context(), id) }, "failed turn recorded")
	at, receipt := d.handOver("", newEntries["域名"], nil)
	waitForCondition(t, 3*time.Second, func() bool { return d.h.AtRest(t.Context(), at) }, "handover turn recorded")
	carryOn(t.Context(), d.h)
	if !strings.Contains(receipt, "8 轮") {
		t.Fatal(receipt)
	}
	first := d.next()
	mid := mustThread(t, d.h, id).MissionID
	if r := trialOf(t.Context(), d.h, mid); r == nil || r.Run == "" || !first.BoundedWork {
		t.Fatalf("not enrolled: %+v %#v", r, d.list(at))
	}
	d.finish(first, "缺少目录说明。")
	if r := trialOf(t.Context(), d.h, mid); r == nil || r.Round != 2 {
		t.Fatalf("no second round %+v %#v", r, d.list(at))
	}
	second := d.next()
	if second.ThreadID != id || second.By != protocol.ByTask || !second.BoundedWork {
		t.Fatalf("wrong task: %+v", second)
	}
	d.finish(second, "仍无进展。")
	d.rests()
	if r := trialOf(t.Context(), d.h, mid); r == nil || r.State != trialStopped || !strings.Contains(r.Reason, "连续两轮") {
		t.Fatalf("did not stop: %+v", r)
	}
}

func (d *trialDesk) changed(cmd protocol.DispatchCommandParams, name string) {
	d.t.Helper()
	d.mac.works(cmd, "cli-"+string(cmd.SessionID))
	d.mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "有实际改动，仍有下一步。"}))
	d.mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{"files": []protocol.TurnFile{{Path: name, Added: 1}}}))
	waitForCondition(d.t, 3*time.Second, func() bool { return d.h.AtRest(d.t.Context(), cmd.ThreadID) }, "the changes to be recorded")
	d.h.tickControls(d.t.Context())
}

func TestContinueTrialEvidenceAndLimits(t *testing.T) {
	for _, different := range []bool{true, false} {
		t.Run(map[bool]string{true: "eight rounds", false: "repeated evidence"}[different], func(t *testing.T) {
			d := trialSite(t)
			mid, cmd := d.assign()
			rounds := 3
			if different {
				rounds = 8
			}
			for n := 1; n <= rounds; n++ {
				name := "same"
				if different {
					name = string(rune('A' + n))
				}
				d.changed(cmd, name)
				carryOn(t.Context(), d.h)
				if n < rounds {
					cmd = d.next()
				}
			}
			d.rests()
			r := trialOf(t.Context(), d.h, mid)
			if r == nil || r.State != trialStopped || r.Round != rounds || len(r.Evidence) != rounds || !r.Evidence[0].Progress || r.Evidence[rounds-1].Progress != different {
				t.Fatalf("wrong bound or evidence: %+v", r)
			}
			w := webCall(t, d.h, "GET", "/api/v1/missions/"+string(mid), nil, viaDomain)
			var got struct{ Continuation continuation }
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Continuation.Round != rounds || got.Continuation.Evidence[0].Files != 1 {
				t.Fatalf("missing evidence: %s", w.Body)
			}
		})
	}
}

func TestContinueTrialStops(t *testing.T) {
	for _, why := range []string{"expiry", "stop", "recalled", "intervened", "offline", "old device", "ask_owner", "stuck", "judge down", "different model", "disabled after restart", "changed goal"} {
		t.Run(why, func(t *testing.T) {
			d := trialSite(t)
			mid, cmd := d.assign()
			d.changed(cmd, "first")
			ctx := t.Context()
			switch why {
			case "expiry":
				d.later(12 * time.Hour)
			case "stop":
				if _, err := d.h.InterruptThread(ctx, cmd.ThreadID, "owner"); err != nil {
					t.Fatal(err)
				}
				d.h = rebootHub(t, d.h, d.mac)
			case "recalled":
				r := trialOf(ctx, d.h, mid)
				if _, err := d.h.store.Writer().ExecContext(ctx, "UPDATE messages SET recalled=1 WHERE id=?", r.Grant); err != nil {
					t.Fatal(err)
				}
			case "intervened":
				ownerEntries["域名"](t, d.h, cmd.ThreadID, "我自己继续")
				d.finishes(d.next(), "收到")
			case "offline":
				d.mac.drop()
			case "old device":
				d.h.nodes.mu.Lock()
				d.h.nodes.conns[d.mac.id].boundedWork = false
				d.h.nodes.mu.Unlock()
			case "ask_owner", "stuck", "judge down":
				d.mu.Lock()
				d.answer = why
				d.mu.Unlock()
			case "different model":
				d.h.cfg.ContinueModel = "another"
			case "disabled after restart":
				d.h.cfg.ContinueTrial, d.h.cfg.ContinueModel = "", ""
				d.h = rebootHub(t, d.h, d.mac)
			case "changed goal":
				w := webCall(t, d.h, "POST", "/api/v1/missions/"+string(mid)+"/revise", map[string]any{"goal": "改成周报"}, viaDomain)
				if w.Code != 200 {
					t.Fatal(w.Code, w.Body)
				}
			}
			d.rests()
			r := trialOf(ctx, d.h, mid)
			if r == nil || r.active() || r.Reason == "" || r.Round != 1 {
				t.Fatalf("still active: %+v", r)
			}
			if (why == decide.Stuck || why == decide.Asks) && r.State != why {
				t.Fatalf("wrong verdict: %+v", r)
			}
		})
	}
}

func TestContinueTrialRejectsUntrustedJudges(t *testing.T) {
	for _, at := range []string{"http://127.0.0.1:0/v1/systemone", "http://127.0.0.1:65536/v1/systemone", "http://localhost:1234/v1/systemone", "https://example.org/v1/systemone", "http://10.0.0.1:1/v1/systemone", "http://127.0.0.1:1/v1/chat/completions", "http://user@127.0.0.1:1/v1/systemone", "http://127.0.0.1:1/v1/systemone?test"} {
		if ValidateContinuation(at, "local") == nil {
			t.Errorf("accepted %q", at)
		}
	}
	if ValidateContinuation("http://[::1]:1234/v1/systemone", "local") != nil {
		t.Fatal("IPv6 loopback refused")
	}
	d := trialSite(t)
	d.h.cfg.ContinueTrial = ""
	mid, cmd := d.assign()
	d.finish(cmd, "尚未完成")
	d.h.cfg.ContinueTrial = readClassifier(t.Context(), d.h).Candidates[0].Endpoint
	d.rests()
	if r := trialOf(t.Context(), d.h, mid); r != nil {
		t.Fatalf("an old goal was picked up: %+v", r)
	}
}

func TestContinueTrialProjectOnlyChecks(t *testing.T) {
	for _, batch := range []bool{false, true} {
		t.Run(map[bool]string{false: "goal", true: "takeover"}[batch], func(t *testing.T) {
			ctx := t.Context()
			d := trialSite(t)
			d.hosts()
			var cmd protocol.DispatchCommandParams
			var tid domain.ThreadID
			if batch {
				tid = d.broken("分两次整理目录", map[string]string{"cwd": hostedRepo})
				d.handOver("", newEntries["域名"], nil)
				cmd = d.carries()
			} else {
				tid = chat(t, d.h, "负责到底，不要提交", withCC(map[string]string{"cwd": hostedRepo})).ThreadID
				cmd = d.next()
				d.mac.works(cmd, "a")
				asks(t, d.h, cmd, map[string]any{"action": "goal", "goal": "分两次整理目录"})
			}
			mid := mustThread(t, d.h, tid).MissionID
			if !trialOf(ctx, d.h, mid).active() {
				t.Fatal("missing trial")
			}
			d.mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "还有下一项"}))
			d.changes(cmd)
			c, err := d.h.store.Control(ctx, mid)
			if err != nil || c.Job == nil || c.Job.Finish != "verify" || c.Job.Step != "check" {
				t.Fatalf("must only check: %+v %+v %v", c.Job, c.Uncommitted, err)
			}
			if res, ok := jobDue(ctx, d.h, mid, c); !ok || res.Status != "" {
				t.Fatalf("check denied: %v %+v", ok, res)
			}
			d.h.recordProjectResult(ctx, mid, c, protocol.ProjectResult{Status: "passed", Summary: "all checks passed", Commit: strings.Repeat("a", 40), BinaryHash: strings.Repeat("b", 64)})
			c, err = d.h.store.Control(ctx, mid)
			if err != nil || c.Job == nil || c.Job.Step != "check" || c.Uncommitted.Open() || !c.VerifiedJob() {
				t.Fatalf("changed outside check: %+v %v", c, err)
			}
			if cmd = d.carries(); !cmd.BoundedWork || cmd.ThreadID != tid {
				t.Fatal("no bounded next step")
			}
		})
	}
}

func TestContinueTrialStopDuringVerdict(t *testing.T) {
	d := trialSite(t)
	ctx := t.Context()
	mid, cmd := d.assign()
	d.changed(cmd, "first")
	at, resume := make(chan struct{}), make(chan struct{})
	d.mu.Lock()
	d.atJudge, d.resume = at, resume
	d.mu.Unlock()
	done := make(chan struct{})
	go func() { defer close(done); carryOn(ctx, d.h) }()
	select {
	case <-at:
	case <-time.After(3 * time.Second):
		close(resume)
		t.Fatal("judge never started")
	}
	w, err := workOf(ctx, d.h, waitRequest{Kind: "mission", Mission: mid, Early: true})
	if err != nil || !w.goesOn || w.done {
		t.Errorf("work released between rounds: %+v %v", w, err)
	}
	_, err = d.h.InterruptThread(ctx, cmd.ThreadID, "owner")
	close(resume)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	d.rests()
	if r := trialOf(ctx, d.h, mid); r == nil || r.State != trialStopped || r.Round != 1 {
		t.Fatalf("restarted despite stop: %+v", r)
	}
}

func TestContinueTrialAfterRestart(t *testing.T) {
	d := trialSite(t)
	mid, cmd := d.assign()
	d.changed(cmd, "first")
	d.h = rebootHub(t, d.h, d.mac)
	d.managed()
	next := d.carries()
	d.mac.works(next, "second")
	d.rests()
	if r := trialOf(t.Context(), d.h, mid); r == nil || r.Round != 2 || next.ThreadID != cmd.ThreadID || !next.BoundedWork {
		t.Fatalf("restart: %+v", r)
	}
}

func TestContinueTrialFailures(t *testing.T) {
	for _, why := range []string{"approval", "quota", "not_run", "budget", "failures"} {
		t.Run(why, func(t *testing.T) {
			d := trialSite(t)
			mid, cmd := d.assign()
			ctx := t.Context()
			count := 1
			switch why {
			case "approval":
				d.asksApproval(cmd)
			case "budget":
				d.changed(cmd, "first")
				spendAll(t, d.h)
			default:
				var resets int64
				kind := domain.ErrNotRun
				if why == "failures" {
					kind = domain.ErrProtocol
					count = 3
				}
				if why == "quota" {
					kind = domain.ErrQuotaExhaust
					resets = d.h.now().Add(time.Hour).Unix()
				}
				for i := 1; i <= count; i++ {
					d.mac.works(cmd, "cli-"+string(cmd.SessionID))
					d.mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": kind, "message": "exit 1", "resets_at": resets, "files": []protocol.TurnFile{{Path: string(rune('A' + i)), Added: 1}}}))
					d.h.tickControls(ctx)
					if i < count {
						carryOn(ctx, d.h)
						if r := trialOf(ctx, d.h, mid); !r.active() || r.Round != i+1 {
							t.Fatalf("halted after %d failures: %+v", i, r)
						}
						cmd = d.next()
					}
				}
			}
			d.rests()
			if r := trialOf(ctx, d.h, mid); r == nil || r.active() || r.Round != count {
				t.Fatalf("wrong stop: %+v", r)
			}
			if _, waits, e := limitWaitIn(ctx, d.h, cmd.ThreadID); e != nil || waits {
				t.Fatalf("quota replay: %v", e)
			}
		})
	}
}

func TestContinueTrialTwoAndOneDirectory(t *testing.T) {
	d := trialSite(t)
	a, b := map[string]string{"cwd": "/work/a"}, map[string]string{"cwd": "/work/b"}
	first, second, other := d.broken("改甲", a), d.broken("改乙", a), d.broken("改丙", b)
	d.broken("改丁", map[string]string{"cwd": "/work/c"})
	d.handOver("", newEntries["域名"], nil)
	one, two := d.carries(), d.next()
	if one.ThreadID != first || two.ThreadID != other || !one.BoundedWork || !two.BoundedWork {
		t.Fatalf("directory conflict: %s %s", one.ThreadID, two.ThreadID)
	}
	d.rests()
	d.mu.Lock()
	d.answer = decide.Done
	d.mu.Unlock()
	d.finish(two, "已完成")
	three := d.next()
	if three.ThreadID == second {
		t.Fatal("dispatched into a busy directory")
	}
	d.rests()
	d.finish(one, "已完成")
	if four := d.next(); four.ThreadID != second || !four.BoundedWork {
		t.Fatal("the queued item was lost")
	}
}

func TestContinueTrialBatchReceipt(t *testing.T) {
	d := trialSite(t)
	d.broken("整理目录", nil)
	at, _ := d.handOver("", newEntries["域名"], nil)
	first := d.carries()
	d.finish(first, "还剩第二项")
	d.mu.Lock()
	d.answer = decide.Done
	d.mu.Unlock()
	d.finish(d.next(), "两项都已经核对过了。")
	got := d.over(at)
	if strings.Contains(got, "每件一轮") || strings.Contains(got, "检查通过") || !strings.Contains(got, "等你验收") {
		t.Fatal(got)
	}
}

func TestContinueTrialUnknownResult(t *testing.T) {
	d := trialSite(t)
	mid, cmd := d.assign()
	d.changed(cmd, "first")
	next := d.carries()
	d.mac.works(next, "second")
	d.h = rebootHub(t, d.h, d.mac)
	d.managed()
	// The device is asked what became of the turn after it is back, not before.
	waitForCondition(t, 10*time.Second, func() bool {
		last, _, err := d.h.store.LastTurn(t.Context(), cmd.ThreadID)
		return err == nil && last.Item.Status == "needs_review"
	}, "the lost turn to need review")
	d.rests()
	r := trialOf(t.Context(), d.h, mid)
	if r == nil || r.active() || r.Round != 2 {
		t.Fatalf("lost device still going: %+v", r)
	}
	last, _, err := d.h.store.LastTurn(t.Context(), cmd.ThreadID)
	if err != nil || last.Item.ID != next.CommandID || last.Item.Status != "needs_review" {
		t.Fatalf("expected original receipt to need review, got %s %v", last.Item.Status, err)
	}
}

func TestContinueTrialUnstartedBatchDisabled(t *testing.T) {
	d := trialSite(t)
	d.broken("整理目录", nil)
	at, _ := d.handOver("", newEntries["域名"], nil)
	d.h.cfg.ContinueTrial, d.h.cfg.ContinueModel = "", ""
	d.h = rebootHub(t, d.h, d.mac)
	d.rests()
	if got := d.over(at); !strings.Contains(got, "授权有变化") {
		t.Fatal(got)
	}
}
