package hub

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

// relay is a conversation that begins on Codex and may move on to others.
type relay struct {
	*testing.T
	h   *Hub
	mac *stopDevice
	res SendResult
	cmd protocol.DispatchCommandParams
}

func newRelay(t *testing.T, then ...map[string]any) *relay {
	t.Helper()
	h := newTestHub(t)
	h.assets = feishu.NewAssetStore(h.store, t.TempDir(), 0)
	r := &relay{T: t, h: h}
	r.mac = newStopDevice(t, h, "mac", runs(domain.HarnessCodex, domain.HarnessCC, domain.HarnessAgy, domain.HarnessPi), func(d *stopDevice, _ *domain.Node) {
		d.answer = func(msg protocol.WireMessage) any {
			if msg.Method == protocol.MethodTurnUndo {
				return protocol.TurnUndone{Turn: "a1", Back: []string{"part-1"}, Done: true}
			}
			return nil
		}
	})
	r.tier(then...)
	return r
}

func runs(list ...domain.HarnessKind) func(*stopDevice, *domain.Node) {
	return func(d *stopDevice, _ *domain.Node) { d.runs = list }
}

func (r *relay) tier(then ...map[string]any) {
	r.Helper()
	list := append([]map[string]any{{"harness": "codex", "allowed_node_ids": []string{"nod_mac"}}}, then...)
	if w := webCall(r.T, r.h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": list, "is_default": true}, nil); w.Code != 200 {
		r.Fatalf("set the tier: %d %s", w.Code, w.Body)
	}
}

func (r *relay) begin(more map[string]any) {
	r.Helper()
	body := map[string]any{"prompt": "整理值班手册", "tier": "workhorse"}
	for k, v := range more {
		body[k] = v
	}
	r.res = mustSend(r.T, r.h, body)
	r.cmd = r.mac.dispatched(1)
	if r.cmd.Harness != domain.HarnessCodex {
		r.Fatalf("began on %s", r.cmd.Harness)
	}
	r.mac.event(r.cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": r.cmd.CommandID, "cli_session_ref": "cli-1"})
}

func (r *relay) step(id, kind, tool, target, status string) {
	r.Helper()
	what := protocol.EventToolCompleted
	if status == "running" {
		what = protocol.EventToolStarted
	}
	r.mac.event(r.cmd.SessionID, what, map[string]any{"command_id": r.cmd.CommandID, "id": id, "kind": kind, "tool": tool, "target": target, "status": status})
}

func (r *relay) limit() {
	r.Helper()
	r.mac.event(r.cmd.SessionID, protocol.EventSessionError, ending(r.cmd, map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "You've hit your usage limit.", "resets_at": time.Now().Add(2 * time.Hour).Unix()}))
}

// stays checks that nobody else got the work, and why the owner is told.
func (r *relay) stays(why string) {
	r.Helper()
	waitForCondition(r.T, 3*time.Second, func() bool { return r.h.AtRest(r.Context(), r.res.ThreadID) }, "the turn to end")
	r.mac.noMore(1)
	v := openThread(r.T, r.h, r.res.ThreadID)
	if v.Thread.Status != "paused_quota" || v.Session.ID != r.cmd.SessionID {
		r.Fatalf("the conversation is %s in %s", v.Thread.Status, v.Session.ID)
	}
	if said := v.said(); why != "" && !strings.Contains(said, why) || why == "" && strings.Contains(said, "自动") {
		r.Fatalf("it does not say %q\n%s", why, said)
	}
}

// The second Codex shares the used up quota of the first, on whatever device.
func TestLimitSkipsTheSameExecutorOnOtherDevices(t *testing.T) {
	r := newRelay(t, map[string]any{"harness": "codex"}, map[string]any{"harness": "cc"})
	laptop := newStopDevice(t, r.h, "laptop", runs(domain.HarnessCodex, domain.HarnessCC))
	r.begin(nil)
	r.limit()
	waitForCondition(t, 3*time.Second, func() bool {
		return r.mac.count(protocol.MethodDispatchCommand)+laptop.count(protocol.MethodDispatchCommand) == 2
	}, "somebody to go on")
	next := r.mac
	n := 2
	if laptop.count(protocol.MethodDispatchCommand) > 0 {
		next, n = laptop, 1
	}
	if took := next.dispatched(n); took.Harness != domain.HarnessCC || took.UserPrompt != "整理值班手册" {
		t.Fatalf("%s got %q", took.Harness, took.UserPrompt)
	}
}

// What the owner said stands there once, with its picture, and that is what the
// second executor gets. It also learns every step that was taken for it.
func TestTheSentenceGoesOnWithItsPictureAndSteps(t *testing.T) {
	r := newRelay(t, map[string]any{"harness": "cc"})
	asset, err := r.h.store.CreateAsset(t.Context(), domain.Asset{ID: "ast_1", Name: "标题.png", ContentType: "image/png", SizeBytes: 3, SHA256: "x", StoragePath: "x"})
	if err != nil {
		t.Fatal(err)
	}
	r.begin(map[string]any{"asset_ids": []string{asset.ID}})
	for i := range 14 {
		r.step(fmt.Sprintf("trn_%d", i), "command", "shell", fmt.Sprintf("make part-%d", i), "ok")
	}
	r.step("trn_mail", "mcp", "send_mail", "ops@example.com", "ok")
	r.step("trn_read", "file", "Read", "/work/readme.md", "ok")
	r.limit()
	took := r.mac.dispatched(2)
	if took.Harness != domain.HarnessCC || took.UserPrompt != "整理值班手册" || len(took.Attachments) != 1 || took.Attachments[0].ID != asset.ID {
		t.Fatalf("%s got %q with %+v", took.Harness, took.UserPrompt, took.Attachments)
	}
	for _, want := range []string{"make part-0", "make part-13", "ops@example.com", "已经由 Codex 做了一部分"} {
		if !strings.Contains(took.LedgerBlock, want) {
			t.Errorf("the note lacks %q\n%s", want, took.LedgerBlock)
		}
	}
	if strings.Contains(took.LedgerBlock, "readme.md") {
		t.Errorf("what was only read is no step\n%s", took.LedgerBlock)
	}
	msgs := openThread(t, r.h, r.res.ThreadID).Messages
	said := slices.DeleteFunc(slices.Clone(msgs), func(m domain.Message) bool { return m.SenderType != "user" })
	if len(said) != 1 || said[0].ID != msgs[0].ID || len(said[0].Attachments) != 1 {
		t.Fatalf("the owner's sentence stands there %d times, first is %+v", len(said), msgs[0])
	}
	// The limit is told with when it ends, and no advice, since the work goes on.
	stop := explainStops(msgs, false)[msgs[1].ID]
	if at := time.Now().Add(2 * time.Hour).Local().Format("15:"); !strings.Contains(stop.Why, "额度用完了，约") || !strings.Contains(stop.Why, at) || stop.Next != "" || stop.Detail != "You've hit your usage limit." {
		t.Errorf("%+v", stop)
	}
	r.mac.done(took)
	if v := openThread(t, r.h, r.res.ThreadID); v.Thread.Status != "completed" || strings.Count(v.said(), "整理值班手册") != 2 { // asked once, answered once
		t.Fatalf("%s\n%s", v.Thread.Status, v.said())
	}
}

// What the first executor said last often tells more than its steps.
func TestTheNoteCarriesTheLastWords(t *testing.T) {
	r := newRelay(t, map[string]any{"harness": "cc"})
	r.begin(nil)
	say := func(text string) {
		r.mac.event(r.cmd.SessionID, protocol.EventAssistantDelta, map[string]any{"command_id": r.cmd.CommandID, "text": text})
	}
	say("先看测试。")
	r.step("trn_1", "command", "shell", "make test", "running")
	r.step("trn_1", "command", "shell", "make test", "ok")
	say("问题在排班表的")
	say("时区换算。")
	r.limit()
	if note := r.mac.dispatched(2).LedgerBlock; !strings.Contains(note, `"做的时候说过":"先看测试。\n问题在排班表的时区换算。……（写到这里断了）"`) {
		t.Fatal(note)
	}
}

// While another executor takes over, the conversation is at work. It used to say
// for a moment that it was out of quota, and whoever read it then told the owner.
func TestATakeoverNeverLooksLikeAnEnd(t *testing.T) {
	for _, moves := range []bool{true, false} {
		t.Run(fmt.Sprint(moves), func(t *testing.T) {
			then := []map[string]any{{"harness": "cc"}}
			if !moves {
				then = nil
			}
			r := newRelay(t, then...)
			r.begin(nil)
			if _, err := r.h.store.Writer().ExecContext(t.Context(), `CREATE TABLE seen(status TEXT);
CREATE TRIGGER watch AFTER UPDATE OF status ON threads WHEN new.id='`+string(r.res.ThreadID)+`' BEGIN INSERT INTO seen VALUES(new.status); END`); err != nil {
				t.Fatal(err)
			}
			r.limit()
			waitForCondition(t, 3*time.Second, func() bool { return r.h.AtRest(t.Context(), r.res.ThreadID) != moves && !isEnding(r.h, r.res.ThreadID) }, "the limit to be dealt with")
			var seen string
			if err := r.h.store.Reader().QueryRowContext(t.Context(), `SELECT group_concat(status) FROM seen`).Scan(&seen); err != nil {
				t.Fatal(err)
			}
			if want := map[bool]string{true: "queued,running", false: "paused_quota"}[moves]; seen != want {
				t.Fatalf("it was %s, want %s", seen, want)
			}
		})
	}
}

// Nobody knows how far the deployment got, so nobody starts it again. A command
// in the background may have been cut off before the limit was reported.
func TestNobodyTakesOverHalfAStep(t *testing.T) {
	for _, status := range []string{"running", "outcome_unknown"} {
		t.Run(status, func(t *testing.T) {
			r := newRelay(t, map[string]any{"harness": "cc"})
			r.begin(nil)
			r.step("trn_1", "command", "shell", "make deploy", status)
			r.limit()
			r.stays("没有自动换执行器：停下的时候「make deploy」还没有结果")
		})
	}
}

// What was pushed, what may have been pushed and what was not pushed are three
// things to whoever goes on, here because the owner says so.
func TestTheNoteTellsDoneFromMaybeDone(t *testing.T) {
	for status, reads := range map[string]string{"ok": "成功", "running": "不知道做没做成，先核对", "error": "没有成功，可能做了一部分，先核对"} {
		t.Run(status, func(t *testing.T) {
			r := newRelay(t)
			r.begin(nil)
			r.step("trn_1", "command", "shell", "git push origin main", "running")
			if status != "running" {
				r.step("trn_1", "command", "shell", "git push origin main", status)
			}
			r.limit()
			waitForCondition(t, 3*time.Second, func() bool { return r.h.AtRest(t.Context(), r.res.ThreadID) }, "the turn to end")
			runs, err := r.h.store.ListToolRunsByThread(t.Context(), r.res.ThreadID, 10)
			if want := map[string]string{"running": "outcome_unknown"}; err != nil || len(runs) != 1 || runs[0].Status != cmp.Or(want[status], status) {
				t.Fatalf("%+v %v", runs, err)
			}
			mustSend(t, r.h, map[string]any{"prompt": "继续", "thread_id": r.res.ThreadID, "node": "mac", "harness": "cc"})
			note := r.mac.dispatched(2).LedgerBlock
			if want := `{"操作":"git push origin main","结果":"` + reads + `"}`; !strings.Contains(note, want) {
				t.Errorf("the note lacks %s\n%s", want, note)
			}
		})
	}
}

// The card in Feishu says the same as the page, in words and without codes.
func TestFeishuSaysWhichStepIsUnclear(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	tellFeishu(t, h, "om_push", "把改动推上去")
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventToolStarted, ending(cmd, map[string]any{"id": "trn_1", "kind": "command", "tool": "Bash", "target": "git push origin main"}))
	mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "limit hit, code 7", "resets_at": time.Now().Add(-time.Minute).Unix()}))
	waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_push"), "没做完") }, "the end to reach Feishu")
	card := mock.under("om_push")
	for _, want := range []string{"额度用完了，现在应该已经恢复", "还没有结果，不知道做没做成", "结果不明"} {
		if !strings.Contains(card, want) {
			t.Errorf("the card lacks %q\n%s", want, card)
		}
	}
	if strings.Contains(card, "code 7") || strings.Contains(card, "quota_exhausted") {
		t.Errorf("the card shows codes\n%s", card)
	}
}

// Whoever is not known to be the owner is no reason to spend another of his
// quotas, or to give the words to one more program.
func TestOnlyTheOwnersConversationMovesOn(t *testing.T) {
	h, mac, _ := feishuDesk(t)
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	res, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_1", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "看看值班表"})
	if err != nil {
		t.Fatal(err)
	}
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
	waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the turn to end")
	mac.noMore(1)
	if v := openThread(t, h, res.ThreadID); v.Thread.Status != "paused_quota" || !strings.Contains(v.said(), "没有自动换执行器：这段对话不是你本人发起的") {
		t.Fatalf("%s\n%s", v.Thread.Status, v.said())
	}
}

// The limit can be hit before Alex has noted which conversation the owner's
// message in Feishu began. It is his all the same.
func TestTheOwnersNewConversationInFeishuMovesOn(t *testing.T) {
	for _, who := range []string{"ou_owner", "ou_colleague"} {
		t.Run(who, func(t *testing.T) {
			h, mac, _ := feishuDesk(t)
			if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			ctx, cfg := t.Context(), h.GetFeishuConfig(t.Context())
			ev := FeishuInboundEvent{MessageID: "om_a", ChatID: "oc_dm", ChatType: "p2p", SenderID: who, MsgType: "text", Text: "看看值班表", ownerBinding: feishuOwnerBinding(cfg)}
			reply, err := takeFeishuReply(ctx, h, cfg, feishuOwnerBinding(cfg), ev)
			if err != nil {
				t.Fatal(err)
			}
			res, err := h.startFromFeishu(ctx, cfg, ev, reply)
			if err != nil {
				t.Fatal(err)
			}
			cmd := mac.dispatched(1)
			mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
			if who == "ou_owner" {
				if took := mac.dispatched(2); took.Harness != domain.HarnessFake {
					t.Fatalf("%s took over", took.Harness)
				}
				return
			}
			waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(ctx, res.ThreadID) }, "the turn to end")
			mac.noMore(1)
			if said := openThread(t, h, res.ThreadID).said(); !strings.Contains(said, "没有自动换执行器：这段对话不是你本人发起的") {
				t.Fatal(said)
			}
		})
	}
}

// A schedule has no owner at the keyboard. What was said before in its
// conversation cannot be passed on, so it moves only if nothing was.
func TestWhatCannotBePassedOnIsNotLeftBehind(t *testing.T) {
	r := newRelay(t, map[string]any{"harness": "cc"})
	send := func(tid domain.ThreadID) SendResult {
		res, err := r.h.Send(t.Context(), SendRequest{Channel: "cli", ThreadID: tid, Prompt: "整理值班手册", Tier: "workhorse", NodeName: "mac", by: speaker{Name: itself}})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	r.res = send("")
	r.cmd = r.mac.dispatched(1)
	r.step("trn_1", "command", "shell", "make part-1", "ok")
	r.limit()
	took := r.mac.dispatched(2)
	if took.Harness != domain.HarnessCC || !strings.Contains(took.LedgerBlock, "make part-1") {
		t.Fatalf("%s got %s", took.Harness, took.LedgerBlock)
	}
	r.mac.done(took)
	r.h.circuit.RecordSuccess("nod_mac", domain.HarnessCodex)
	send(r.res.ThreadID)
	again := r.mac.dispatched(3)
	r.mac.event(again.SessionID, protocol.EventSessionError, ending(again, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
	waitForCondition(t, 3*time.Second, func() bool { return r.h.AtRest(t.Context(), r.res.ThreadID) }, "the turn to end")
	r.mac.noMore(3)
	if said := openThread(t, r.h, r.res.ThreadID).said(); !strings.Contains(said, "没有自动换执行器：这段对话之前的内容不能交给另一个执行器") {
		t.Fatal(said)
	}
}

// What was done lies on the first device.
func TestNobodyTakesOverFromAnotherDevice(t *testing.T) {
	r := newRelay(t, map[string]any{"harness": "cc", "allowed_node_ids": []string{"laptop"}})
	newStopDevice(t, r.h, "laptop")
	r.begin(nil)
	r.step("trn_1", "file", "file_change", "/work/site/index.html", "ok")
	r.limit()
	r.stays("没有自动换执行器：这一轮已经在mac上动过手，能接手的 Claude Code 不在这台设备上")
}

// Codex says that it gave work to a helper, not what the helper did.
func TestNobodyTakesOverFromHelpers(t *testing.T) {
	r := newRelay(t, map[string]any{"harness": "cc"})
	r.begin(nil)
	r.step("trn_1", "agent", "helper_agent", "把改动推上去", "ok")
	r.limit()
	r.stays("没有自动换执行器：这一轮还派了别的助手去做")
}

// Reading twice does no harm.
func TestAHalfReadFileHoldsNothingUp(t *testing.T) {
	r := newRelay(t, map[string]any{"harness": "cc"})
	r.begin(nil)
	r.step("trn_1", "file", "Read", "/work/readme.md", "running")
	r.limit()
	if took := r.mac.dispatched(2); took.Harness != domain.HarnessCC {
		t.Fatalf("%s took over", took.Harness)
	}
}

// More steps than the note can hold would leave the next one to do some again.
func TestNobodyTakesOverMoreThanTheNoteHolds(t *testing.T) {
	r := newRelay(t, map[string]any{"harness": "cc"})
	r.begin(nil)
	for i := range noteSteps + 1 {
		r.step(fmt.Sprintf("trn_%d", i), "command", "shell", fmt.Sprintf("make part-%d", i), "ok")
	}
	r.limit()
	r.stays("没有自动换执行器：这一轮已经做了 41 步")
}

// Where the owner wants to be asked first, only somebody who can ask takes over.
// Antigravity cannot. In auto it does, and the conversation says what that means.
func TestNobodyWhoCannotAskTakesOver(t *testing.T) {
	for mode, takes := range map[string]bool{"default": false, "auto": true, "plan": true, "bypass": true} {
		t.Run(mode, func(t *testing.T) {
			r := newRelay(t, map[string]any{"harness": "agy"})
			r.begin(map[string]any{"permission_mode": mode})
			r.limit()
			if !takes {
				r.stays("没有自动换执行器：能接手的只有 Antigravity，它碰到要你批准的步骤不会停下来问")
				return
			}
			if took := r.mac.dispatched(2); took.Harness != domain.HarnessAgy || took.PermissionMode != r.cmd.PermissionMode {
				t.Fatalf("%s took over with %s", took.Harness, took.PermissionMode)
			}
			if told := strings.Contains(openThread(t, r.h, r.res.ThreadID).said(), "它改文件、跑命令都会直接做"); told != (mode == "auto") {
				t.Errorf("the owner is told that it works right away: %v", told)
			}
		})
	}
}

// The other one hit its own limit a moment ago.
func TestNobodyAtALimitTakesOver(t *testing.T) {
	r := newRelay(t, map[string]any{"harness": "cc"})
	r.begin(nil)
	r.h.circuit.RecordFailure("nod_mac", domain.HarnessCC, domain.ErrRateLimit, "429")
	r.limit()
	r.stays("")
}

// Two turns answer the same sentence now. What became of it is what the second
// one came to.
func TestTheSecondEndingCounts(t *testing.T) {
	r := newRelay(t, map[string]any{"harness": "cc"})
	r.begin(nil)
	r.limit()
	took := r.mac.dispatched(2)
	r.mac.event(took.SessionID, protocol.EventSessionError, ending(took, map[string]any{"error_class": domain.ErrAPI5xx, "message": "503"}))
	waitForCondition(t, 3*time.Second, func() bool { return r.h.AtRest(t.Context(), r.res.ThreadID) }, "the turn to end")
	msgs := openThread(t, r.h, r.res.ThreadID).Messages
	if text, _ := howItEnded(t.Context(), r.h, msgs[0]); !strings.Contains(text, "模型服务出错") {
		t.Error(text)
	}
	stops := explainStops(msgs, false)
	if len(stops) != 2 || stops[msgs[1].ID].Next != "" || stops[msgs[len(msgs)-1].ID].Next != "过一会儿说「继续」" {
		t.Errorf("%+v", stops)
	}
	r.mac.noMore(2)
}

// The device was too busy for the second executor. Kept for later, the sentence
// would go out without what was already done for it.
func TestATakeoverTurnedAwayIsNotKeptForLater(t *testing.T) {
	r := newRelay(t, map[string]any{"harness": "cc"})
	r.begin(nil)
	r.step("trn_1", "command", "shell", "make part-1", "ok")
	r.mac.mu.Lock()
	r.mac.full = &protocol.WireError{Code: protocol.CodeBusy, Message: "session busy or node stopping"}
	r.mac.mu.Unlock()
	r.limit()
	r.mac.dispatched(2)
	waitForCondition(t, 3*time.Second, func() bool { return r.h.AtRest(t.Context(), r.res.ThreadID) }, "the turn to end")
	wantWaiting(t, r.h, r.res.ThreadID, "", "")
	if v := openThread(t, r.h, r.res.ThreadID); v.Thread.Status != "failed" {
		t.Fatalf("%s\n%s", v.Thread.Status, v.said())
	}
}

// The other one was free a moment ago, and then could not be given the work. The
// conversation must not end with the words that somebody goes on.
func TestATakeoverThatFailsSaysSo(t *testing.T) {
	r := newRelay(t, map[string]any{"harness": "cc"})
	r.begin(nil)
	if err := r.h.store.SetSystemState(t.Context(), "isolation:"+string(r.res.ThreadID), domain.IsolationL1); err != nil {
		t.Fatal(err)
	}
	r.limit()
	r.stays("想换成 Claude Code（mac）接着做，没有换成")
	for id, stop := range explainStops(openThread(t, r.h, r.res.ThreadID).Messages, false) {
		if stop.Next == "" {
			t.Errorf("%s reads as if somebody went on: %+v", id, stop)
		}
	}
}

// An older device sends what the executor said as it is. The owner reads it on
// the page and in Feishu, others with him.
func TestAFailureShowsNoSecrets(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	res := tellFeishu(t, h, "om_push", "把改动推上去")
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrAPI5xx,
		"message": strings.Repeat("retry ", 4) + "cannot read /Users/lin/work/key.txt, password=made-up-hunter2, postgres://ops:made-up-hunter2@db.example/app"}))
	waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_push"), "没做完") }, "the end to reach Feishu")
	page := webCall(t, h, "GET", "/api/v1/threads/"+string(res.ThreadID), nil, nil).Body.String()
	nodes := webCall(t, h, "GET", "/api/v1/nodes", nil, nil).Body.String()
	status := webCall(t, h, "GET", "/api/v1/status", nil, nil).Body.String()
	for where, text := range map[string]string{"the page": page, "Feishu": mock.under("om_push"), "the devices": nodes, "the status": status} {
		if strings.Contains(text, "hunter2") || strings.Contains(text, "/Users/lin") {
			t.Errorf("%s shows it: %s", where, text)
		}
	}
	if !strings.Contains(page, "cannot read ~/work/key.txt") {
		t.Errorf("what went wrong is gone: %s", page)
	}
}

// The device itself says which directory it could not use. The owner has to find
// it, so it stays as it is, and only secrets are taken out.
func TestADirectoryIsNamedAsItIs(t *testing.T) {
	for class, said := range map[domain.ErrorClass]string{
		domain.ErrNotReady:      "目录 /Users/lin/work/手册 不存在，请先在设备上建好",
		domain.ErrPolicyBlocked: "工作目录 /Users/lin/secret 不在这台设备允许的范围里，允许 /Users/lin/work",
		domain.ErrNoWorkdir:     "没有这个目录：/home/lin/手册",
	} {
		t.Run(string(class), func(t *testing.T) {
			t.Parallel()
			h, mac, mock := feishuDesk(t)
			res := tellFeishu(t, h, "om_a", "整理值班手册")
			cmd := mac.dispatched(1)
			mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": class, "message": said + "，password=made-up-hunter2"}))
			waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_a"), "没做完") }, "the end to reach Feishu")
			var page struct{ Stops map[string]stopping }
			if err := json.Unmarshal(webCall(t, h, "GET", "/api/v1/threads/"+string(res.ThreadID), nil, nil).Body.Bytes(), &page); err != nil || len(page.Stops) != 1 {
				t.Fatal(page, err)
			}
			for _, stop := range page.Stops {
				if !strings.Contains(stop.Detail, said) || strings.Contains(stop.Detail, "hunter2") {
					t.Errorf("the page says %+v", stop)
				}
			}
			if text := mock.under("om_a"); class != domain.ErrNoWorkdir && !strings.Contains(text, said) || strings.Contains(text, "hunter2") {
				t.Errorf("Feishu says %s", text)
			}
		})
	}
}

// Under the permission where the owner is asked first, Codex may only read by
// itself, whoever chose it and whatever was allowed in between. Under the other
// permissions it does what they say, and Alex adds no questions of its own.
func TestCodexAsksWhereTheOwnerWantsToBeAsked(t *testing.T) {
	const asks, writes = "readOnly on-request user", "workspaceWrite on-request auto_review"
	last := func(s *resumeSite, n int) string {
		s.Helper()
		var turns []string
		waitForCondition(s.T, 15*time.Second, func() bool {
			raw, err := os.ReadFile(filepath.Join(s.dir, "told"))
			if err != nil && !os.IsNotExist(err) {
				s.Fatal(err)
			}
			// The stand-in may still be appending a long request when we see "turn/start".
			turns = slices.DeleteFunc(strings.SplitAfter(string(raw), "\n"), func(line string) bool {
				return !strings.HasSuffix(line, "\n") || !strings.Contains(line, `"turn/start"`)
			})
			return len(turns) >= n
		}, "Codex to be given turn "+fmt.Sprint(n))
		var msg struct{ Params map[string]any }
		if err := json.Unmarshal([]byte(turns[n-1]), &msg); err != nil {
			s.Fatal(err)
		}
		box, _ := msg.Params["sandboxPolicy"].(map[string]any)
		return fmt.Sprint(box["type"], " ", msg.Params["approvalPolicy"], " ", msg.Params["approvalsReviewer"])
	}
	send := func(s *resumeSite, more map[string]string) SendResult {
		s.Helper()
		body := map[string]string{"prompt": "整理值班手册"}
		maps.Copy(body, more)
		return speak(s.T, s.hub.Load(), "/api/v1/chat/send", body, viaLocal)
	}
	t.Run("本人选的 Codex", func(t *testing.T) {
		t.Parallel()
		s := newResumeSite(t, "本机", domain.HarnessCodex)
		res := send(s, map[string]string{"harness": "codex", "permission_mode": "default"})
		for n, step := range []struct{ mode, want string }{{"", asks}, {"plan", ""}, {"default", asks}, {"auto", writes}, {"default", asks}} {
			if n > 0 {
				send(s, map[string]string{"thread_id": string(res.ThreadID), "harness": "codex", "permission_mode": step.mode})
			}
			if got := last(s, n+1); step.want != "" && got != step.want {
				t.Errorf("turn %d under %q began with %s, want %s", n+1, step.mode, got, step.want)
			}
			s.ends(res.ThreadID, domain.SessionCompleted)
		}
	})
	for mode, want := range map[string]string{"default": asks, "auto": writes} {
		t.Run("Claude 用完额度/"+mode, func(t *testing.T) {
			t.Parallel()
			s := newResumeSite(t, "本机", domain.HarnessCC)
			s.tier(domain.HarnessCC, domain.HarnessCodex)
			s.mood("429", "claude")
			res := send(s, map[string]string{"tier": "workhorse", "permission_mode": mode})
			if got := last(s, 1); got != want {
				t.Errorf("it took over with %s, want %s", got, want)
			}
			s.ends(res.ThreadID, domain.SessionCompleted)
			send(s, map[string]string{"thread_id": string(res.ThreadID), "harness": "codex", "permission_mode": mode})
			if got := last(s, 2); got != want {
				t.Errorf("it went on with %s, want %s", got, want)
			}
		})
	}
}

// The permission of a conversation stays what it was when Codex takes over, in
// the turn itself, in what waited for it and after the device was away.
func TestCodexTakesOverUnderTheSamePermission(t *testing.T) {
	begin := func(t *testing.T, mode string, with ...func(*stopDevice, *domain.Node)) (*Hub, *stopDevice, SendResult) {
		h := newTestHub(t)
		mac := newStopDevice(t, h, "mac", append([]func(*stopDevice, *domain.Node){runs(domain.HarnessCodex, domain.HarnessCC)}, with...)...)
		if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "codex"}}, "is_default": true}, nil); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return h, mac, mustSend(t, h, map[string]any{"prompt": "整理值班手册", "tier": "workhorse", "permission_mode": mode})
	}
	hit := func(mac *stopDevice) {
		cmd := mac.dispatched(1)
		mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "limit", "resets_at": time.Now().Add(time.Hour).Unix()}))
	}
	for _, mode := range []string{"default", "auto", "plan", "bypass"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			h, mac, res := begin(t, mode)
			tell(t, h, res.ThreadID, "顺便把标题改短", nil)
			hit(mac)
			took := mac.dispatched(2)
			if took.Harness != domain.HarnessCodex || string(took.PermissionMode) != mode {
				t.Fatalf("%s took over under %s", took.Harness, took.PermissionMode)
			}
			mac.done(took)
			if next := mac.dispatched(3); next.UserPrompt != "顺便把标题改短" || next.SessionID != took.SessionID || string(next.PermissionMode) != mode {
				t.Fatalf("%q under %s, in the same session: %v", next.UserPrompt, next.PermissionMode, next.SessionID == took.SessionID)
			}
		})
	}
	t.Run("设备重启后自己续上", func(t *testing.T) {
		t.Parallel()
		_, mac, _ := begin(t, "default")
		hit(mac)
		took := mac.dispatched(2)
		mac.event(took.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": took.CommandID, "cli_session_ref": "cli-2", "checkpoint_ready": true})
		mac.drop()
		mac.connect()
		// Back within a moment, it may be there before the Hub has noted what was cut
		// off. Then its next heartbeat settles that.
		waitForCondition(t, 5*time.Second, func() bool {
			mac.heartbeat()
			return mac.count(protocol.MethodDispatchCommand) > 2
		}, "the turn to go on")
		if again := mac.dispatched(3); again.PriorCommandID != took.CommandID || again.PermissionMode != domain.PermDefault {
			t.Fatalf("it goes on with %s under %s", again.PriorCommandID, again.PermissionMode)
		}
	})
	// There Codex would write without a word. It gets no such turn, and what the
	// owner is told to do instead works.
	old := func(d *stopDevice, _ *domain.Node) { d.old = true }
	t.Run("设备上的版本旧", func(t *testing.T) {
		t.Parallel()
		h, mac, res := begin(t, "default", old)
		hit(mac)
		waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the turn to end")
		mac.noMore(1)
		if said := openThread(t, h, res.ThreadID).said(); !strings.Contains(said, "没有自动换执行器：能接手的只有 Codex，mac 上的 Alex 版本旧，还不能让它先问你再动手") {
			t.Fatal(said)
		}
		before, err := h.store.ListThreads(t.Context(), 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, body := range []map[string]any{{"thread_id": res.ThreadID, "harness": "codex"}, {"harness": "codex", "permission_mode": "default"}} {
			body["prompt"] = "继续"
			w := webCall(t, h, "POST", "/api/v1/chat/send", body, viaLocal)
			if w.Code == 200 || !strings.Contains(w.Body.String(), "先更新这台设备，或者在网页上换一档权限再发") {
				t.Errorf("%v: %d %s", body, w.Code, w.Body)
			}
		}
		mac.noMore(1)
		if after, err := h.store.ListThreads(t.Context(), 0); err != nil || len(after) != len(before) {
			t.Errorf("a refused sentence left a conversation behind: %d, %d before, %v", len(after), len(before), err)
		}
		// Not named, Codex is passed over there. Claude is tried again although it is at its limit.
		tell(t, h, res.ThreadID, "继续", map[string]any{"tier": "workhorse"})
		again := mac.dispatched(2)
		if again.Harness != domain.HarnessCC || again.PermissionMode != domain.PermDefault {
			t.Fatalf("%s under %s", again.Harness, again.PermissionMode)
		}
		mac.done(again)
		tell(t, h, res.ThreadID, "继续", map[string]any{"harness": "codex", "permission_mode": "auto"})
		if own := mac.dispatched(3); own.Harness != domain.HarnessCodex || own.PermissionMode != domain.PermAuto {
			t.Fatalf("%s under %s", own.Harness, own.PermissionMode)
		}
	})
	t.Run("旧设备上的其他权限", func(t *testing.T) {
		t.Parallel()
		_, mac, _ := begin(t, "auto", old)
		hit(mac)
		if took := mac.dispatched(2); took.Harness != domain.HarnessCodex || took.PermissionMode != domain.PermAuto {
			t.Fatalf("%s took over under %s", took.Harness, took.PermissionMode)
		}
	})
}

// Codex only names the step it asks for. The device adds what that step writes.
func TestTheOwnerSeesWhatCodexWantsToWrite(t *testing.T) {
	r := newRelay(t)
	r.begin(nil)
	r.mac.event(r.cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_1", "kind": domain.ApprovalToolPerm,
		"payload": `{"itemId":"i1","reason":"要写配置","tool":"file_change","args":{"path":"/work/a.txt\n/work/b.txt","diff":"update /work/a.txt\n-old\n+new\n\ndelete /work/b.txt"}}`})
	list, err := r.h.store.ListApprovals(t.Context(), "")
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	raw, _ := json.Marshal(feishu.PresentApproval(list[0], "mac", ""))
	page := string(raw)
	for _, want := range []string{"请求编辑文件：", `/work/a.txt\n/work/b.txt`, "改动", `-old\n+new`, `delete /work/b.txt`, "执行器的说明：要写配置"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q: %s", want, page)
		}
	}
}
