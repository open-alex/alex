package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func TestQuotaRelayKeepsEveryStepAndSkipsSpentExecutors(t *testing.T) {
	d := newQuotaDesk(t, map[string]any{"harness": "codex"}, map[string]any{"harness": "cc"}, map[string]any{"harness": "agy"})
	other := newStopDevice(t, d.h, "other", runs(domain.HarnessCodex, domain.HarnessCC))
	d.begin(map[string]any{"permission_mode": "plan"})
	first := d.cmd
	d.step("trn_first", "mcp", "report", "上月统计", "ok")
	d.runsOut(first, 2*time.Hour)
	second := d.runs(2)
	if second.Harness != domain.HarnessCC {
		t.Fatalf("second: %+v", second)
	}
	d.cmd = second
	d.step("trn_second", "command", "shell", "make check", "ok")
	d.runsOut(second, 2*time.Hour)
	third := d.runs(3)
	if third.Harness != domain.HarnessAgy || third.UserPrompt != first.UserPrompt || third.PermissionMode != first.PermissionMode ||
		!strings.Contains(third.LedgerBlock, "上月统计") || !strings.Contains(third.LedgerBlock, "make check") {
		t.Fatalf("third: %+v", third)
	}
	d.hits(third, 2*time.Hour)
	if s := d.told(); s.Wait == "" {
		t.Fatalf("no wait after the last executor: %+v", s)
	}
	other.noMore(0)
	d.later(2*time.Hour + time.Second)
	next := d.runs(4)
	if !strings.Contains(next.UserPrompt, "整理值班手册") || next.Harness != third.Harness {
		t.Fatalf("lost the request: %+v", next)
	}
	// A new wait round can try a recovered account again, without losing
	// earlier work even if it was a tool action rather than a command.
	d.runsOut(next, 4*time.Hour)
	resumed := d.runs(5)
	if resumed.Harness != domain.HarnessCodex || !strings.Contains(resumed.LedgerBlock, "上月统计") || !strings.Contains(resumed.LedgerBlock, "make check") {
		t.Fatalf("lost the original progress after waiting: %s", resumed.LedgerBlock)
	}
	d.mac.done(resumed)
	d.mac.noMore(5)
}

func TestQuotaRelaySettlesOneMissionInstruction(t *testing.T) {
	d := newQuotaDesk(t, map[string]any{"harness": "cc"}, map[string]any{"harness": "agy"})
	mid := missionIn(t, d.h, project(t, d.h, "对账工具"))
	item := instruct(t, d.h, mid, "核对四月流水")
	first := d.mac.dispatched(1)
	if first.Harness != domain.HarnessCodex || first.CommandID != item.ID || first.By != protocol.ByOwner {
		t.Fatalf("start %+v %+v", first, item)
	}
	d.mac.works(first, "first")
	d.runsOut(first, 2*time.Hour)
	second := d.mac.dispatched(2)
	d.mac.works(second, "second")
	d.runsOut(second, 2*time.Hour)
	third := d.mac.dispatched(3)
	if second.Harness != domain.HarnessCC || third.Harness != domain.HarnessAgy || first.CommandID == second.CommandID || second.CommandID == third.CommandID || first.CommandID == third.CommandID || first.UserPrompt != third.UserPrompt || third.By != first.By || first.PermissionMode != third.PermissionMode || third.ThreadID != first.ThreadID {
		t.Fatalf("wrong handoff: %+v %+v %+v", first, second, third)
	}
	d.mac.answers(third, "四月流水相符")
	if n, e := d.h.store.GetMissionFailureCount(t.Context(), mid); e != nil || n != 0 {
		t.Fatalf("failures %d %v", n, e)
	}
	items, e := d.h.store.ListMissionMailbox(t.Context(), mid)
	if e != nil || len(items) != 1 || items[0].Status != "done" || items[0].ID != item.ID || items[0].SessionID != third.SessionID || items[0].ReplyID == "" {
		t.Fatalf("receipts %+v %v", items, e)
	}
	d.mac.noMore(3)
}

// A second machine has two logins for accounts that already hit their limit.
func TestQuotaRelayNeverReturnsToTheSameFamily(t *testing.T) {
	d := newQuotaDesk(t, map[string]any{"harness": "codex"}, map[string]any{"harness": "cc"}, map[string]any{"harness": "agy"})
	other := newStopDevice(t, d.h, "other", runs(domain.HarnessCodex, domain.HarnessCC))
	d.begin(nil)
	d.runsOut(d.cmd, time.Hour)
	second := d.runs(2)
	d.runsOut(second, time.Hour)
	third := d.runs(3)
	if second.Harness != domain.HarnessCC || third.Harness != domain.HarnessAgy {
		t.Fatalf("%s then %s", second.Harness, third.Harness)
	}
	d.hits(third, time.Hour)
	d.mac.noMore(3)
	other.noMore(0)
}

func TestQuotaRelayRespectsTheFirstDeviceAndUncertainSteps(t *testing.T) {
	for _, uncertain := range []bool{true, false} {
		d := newQuotaDesk(t, map[string]any{"harness": "cc"}, map[string]any{"harness": "agy", "allowed_node_ids": []string{"nod_other"}})
		other := newStopDevice(t, d.h, "other", runs(domain.HarnessAgy))
		d.begin(nil)
		d.step("trn_first", "command", "shell", "make index", "ok")
		d.runsOut(d.cmd, time.Hour)
		d.cmd = d.runs(2)
		if uncertain {
			d.step("trn_second", "command", "shell", "publish", "running")
		}
		d.hits(d.cmd, time.Hour)
		other.noMore(0)
		if s := d.told(); (s.Wait == "") != uncertain {
			t.Fatalf("uncertain=%t, %+v", uncertain, s)
		}
	}
}

// Earlier failures do not settle the step, even if their events arrive again.
func TestQuotaRelayOnlyTheCurrentMissionAttemptCounts(t *testing.T) {
	d := newQuotaDesk(t, map[string]any{"harness": "cc"})
	mid := missionIn(t, d.h, project(t, d.h, "对账工具"))
	item := instruct(t, d.h, mid, "核对四月流水")
	first := d.mac.dispatched(1)
	d.runsOut(first, time.Hour)
	second := d.mac.dispatched(2)
	d.mac.answers(first, "旧回执")
	if n, e := d.h.store.GetMissionFailureCount(t.Context(), mid); e != nil || n != 0 {
		t.Fatalf("intermediate failures %d %v", n, e)
	}
	current := must(d.h.store.ListMissionMailbox(t.Context(), mid))
	if len(current) != 1 || current[0].Status != "in_flight" || current[0].SessionID != second.SessionID || current[0].ReplyID != "" {
		t.Fatalf("wrong receipt %+v", current)
	}
	d.runsOut(second, time.Hour)
	d.runsOut(second, time.Hour)
	if n, e := d.h.store.GetMissionFailureCount(t.Context(), mid); e != nil || n != 1 {
		t.Fatalf("failures %d %v", n, e)
	}
	got := must(d.h.store.ListMissionMailbox(t.Context(), mid))
	if len(got) != 1 || got[0].ID != item.ID || got[0].Status != "failed" {
		t.Fatalf("wrong final receipt %+v", got)
	}
	d.mac.noMore(2)
}

func TestQuotaRelayRespectsMissionStopAndBudget(t *testing.T) {
	for _, reason := range []string{"budget", "stop"} {
		t.Run(reason, func(t *testing.T) {
			d := newQuotaDesk(t, map[string]any{"harness": "cc"}, map[string]any{"harness": "agy"})
			mid := missionIn(t, d.h, project(t, d.h, "对账工具"))
			instruct(t, d.h, mid, "核对四月流水")
			first := d.mac.dispatched(1)
			d.runsOut(first, time.Hour)
			second := d.mac.dispatched(2)
			want := "failed"
			if reason == "budget" {
				if _, err := d.h.UpdateBudgetConfig(t.Context(), BudgetConfig{DailyCostLimitUSD: 1}); err != nil {
					t.Fatal(err)
				}
				if !spend(t, d.h, 2).Paused {
					t.Fatal("expected budget pause")
				}
			} else {
				if _, err := d.h.InterruptThread(t.Context(), first.ThreadID, "stop"); err != nil {
					t.Fatal(err)
				}
				if cmd := d.mac.stopped(1); cmd.SessionID != second.SessionID {
					t.Fatalf("stopped %+v", cmd)
				}
				want = "interrupted"
			}
			d.runsOut(second, time.Hour)
			got := must(d.h.store.ListMissionMailbox(t.Context(), mid))
			if len(got) != 1 || got[0].Status != want {
				t.Fatalf("unexpected %+v", got)
			}
			d.mac.noMore(2)
		})
	}
}

func TestQuotaRelayAnswersTheOriginalFeishuMessage(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	h.StartOutboxWorker(t.Context())
	t.Cleanup(h.StopOutboxWorker)
	if _, err := h.UpdateModelTier(t.Context(), "workhorse", domain.ModelTier{IsDefault: true, Candidates: []domain.ModelCandidate{{Harness: domain.HarnessCC}, {Harness: domain.HarnessFake}, {Harness: domain.HarnessAgy}}}); err != nil {
		t.Fatal(err)
	}
	res := tellFeishu(t, h, "om_chain", "核对四月流水")
	for i, want := range []domain.HarnessKind{domain.HarnessCC, domain.HarnessFake, domain.HarnessAgy} {
		cmd := mac.dispatched(i + 1)
		if cmd.ThreadID != res.ThreadID || cmd.Harness != want || !strings.Contains(cmd.UserPrompt, "核对四月流水") {
			t.Fatalf("unexpected attempt %+v", cmd)
		}
		if i < 2 {
			mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
		} else {
			mac.answers(cmd, "四月流水相符")
		}
	}
	waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_chain"), "四月流水相符") }, "the answer under the same Feishu message")
	mac.noMore(3)
}

// A queued replacement has not been sent, but its predecessor did work
// already. Once the transient note is lost, never replay the whole item.
func TestQuotaRelayInQueueAtRestartNeedsReview(t *testing.T) {
	d := newQuotaDesk(t, map[string]any{"harness": "cc"})
	d.h.slots.SetCaps(map[domain.NodeID]int{d.mac.id: 1})
	mid := missionIn(t, d.h, project(t, d.h, "对账工具"))
	instruct(t, d.h, mid, "核对四月流水")
	d.cmd = d.mac.dispatched(1)
	d.step("trn_index", "command", "shell", "make index", "ok")
	other := mustSend(t, d.h, map[string]any{"prompt": "读另一张表", "node": "mac", "harness": "cc"})
	if !other.Queued {
		t.Fatal("expected second conversation to queue")
	}
	d.runsOut(d.cmd, time.Hour)
	busy := d.mac.dispatched(2)
	if busy.ThreadID != other.ThreadID {
		t.Fatal("lost queue order")
	}
	before, _, err := d.h.store.LastTurn(t.Context(), d.cmd.ThreadID)
	if err != nil || before.State != "queued" || before.Item.QuotaCommand == "" {
		t.Fatalf("not waiting for a slot: %+v %v", before, err)
	}
	h := rebootHub(t, d.h, d.mac, busy.SessionID)
	waitForCondition(t, 4*time.Second, func() bool {
		items, err := h.store.ListMissionMailbox(t.Context(), mid)
		return err == nil && len(items) == 1 && items[0].InDoubt()
	}, "review after restart")
	if got := openThread(t, h, d.cmd.ThreadID).said(); strings.Count(got, "核对四月流水") != 1 {
		t.Fatal(got)
	}
	d.mac.answers(busy, "读过了")
	d.mac.noMore(2)
}

func TestQuotaRelayKeepsTheReceiptAndQueueOrder(t *testing.T) {
	d := newQuotaDesk(t, map[string]any{"harness": "cc"})
	mid := missionIn(t, d.h, project(t, d.h, "对账工具"))
	send := func() MissionInstructResult {
		t.Helper()
		w := webCall(t, d.h, "POST", "/api/v1/missions/"+string(mid)+"/instruct", map[string]string{"request_id": "april", "instruction": "核对四月流水", "tier": "workhorse"}, viaDomain)
		var r MissionInstructResult
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return r
	}
	first := send()
	original := d.mac.dispatched(1)
	queued := instruct(t, d.h, mid, "再核对五月流水")
	if queued.Status != "pending" {
		t.Fatalf("expected a pending instruction %+v", queued)
	}
	d.runsOut(original, time.Hour)
	replacement := d.mac.dispatched(2)
	if got := send().Item; got.ID != first.Item.ID || got.SessionID != replacement.SessionID || got.Status != "in_flight" {
		t.Fatalf("duplicate request %+v", got)
	}
	d.mac.noMore(2)
	d.mac.answers(replacement, "四月流水相符")
	next := d.mac.dispatched(3)
	if next.CommandID != queued.ID || !strings.Contains(next.UserPrompt, "五月流水") {
		t.Fatalf("lost the queue: %+v", next)
	}
	d.mac.answers(next, "五月流水相符")
	if got := send().Item; got.ID != first.Item.ID || got.Status != "done" {
		t.Fatalf("lost first receipt %+v", got)
	}
	d.mac.noMore(3)
}

func TestQuotaRelayRechecksBudgetAfterQueue(t *testing.T) {
	d := newQuotaDesk(t, map[string]any{"harness": "cc"})
	d.h.slots.SetCaps(map[domain.NodeID]int{d.mac.id: 1})
	mid := missionIn(t, d.h, project(t, d.h, "对账工具"))
	instruct(t, d.h, mid, "核对四月流水")
	first := d.mac.dispatched(1)
	mustSend(t, d.h, map[string]any{"prompt": "读另一张表", "node": "mac", "harness": "cc"})
	d.runsOut(first, time.Hour)
	busy := d.mac.dispatched(2)
	if _, err := d.h.UpdateBudgetConfig(t.Context(), BudgetConfig{DailyCostLimitUSD: 1}); err != nil {
		t.Fatal(err)
	}
	if !spend(t, d.h, 2).Paused {
		t.Fatal("expected budget pause")
	}
	d.mac.answers(busy, "读完了")
	d.mac.noMore(2)
	if got := must(d.h.store.ListMissionMailbox(t.Context(), mid)); len(got) != 1 || !got[0].InDoubt() {
		t.Fatalf("expected review for unfinished earlier work: %+v", got)
	}
}

func TestQuotaRelayKeepsTheDeviceList(t *testing.T) {
	d := newQuotaDesk(t, map[string]any{"harness": "cc"}, map[string]any{"harness": "agy", "allowed_node_ids": []string{"nod_other"}})
	other := newStopDevice(t, d.h, "other", runs(domain.HarnessAgy))
	d.begin(map[string]any{"nodes": []string{"nod_mac"}})
	d.runsOut(d.cmd, time.Hour)
	second := d.runs(2)
	d.runsOut(second, time.Hour)
	other.noMore(0)
	if s := d.told(); s.Wait == "" {
		t.Fatal("expected the original device to wait")
	}
}
