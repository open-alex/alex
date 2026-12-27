package hub

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
)

func TestQuotaRelayReconnectUsesTheCurrentDeviceCommand(t *testing.T) {
	for _, restart := range []bool{false, true} {
		name := "device"
		if restart {
			name = "device and Hub"
		}
		t.Run(name, func(t *testing.T) {
			d := newQuotaDesk(t, map[string]any{"harness": "cc"})
			mid := missionIn(t, d.h, project(t, d.h, "对账工具"))
			item := instruct(t, d.h, mid, "复核四月流水")
			first := d.mac.dispatched(1)
			d.runsOut(first, time.Hour)
			took := d.mac.dispatched(2)
			if first.CommandID != item.ID || took.CommandID == item.ID || took.Harness != domain.HarnessCC {
				t.Fatal("expected a different device command for the same instruction")
			}
			d.mac.event(took.SessionID, protocol.EventSessionStarted, ending(took, map[string]any{"cli_session_ref": "second", "checkpoint_ready": true}))
			if restart {
				d.h = rebootHub(t, d.h, d.mac)
			} else {
				d.mac.drop()
				d.mac.connect()
			}
			next := d.mac.dispatched(3)
			if next.PriorCommandID != took.CommandID || next.CommandID == took.CommandID || next.CommandID == item.ID {
				t.Errorf("prior=%s, want %s, mailbox=%s, next=%s", next.PriorCommandID, took.CommandID, item.ID, next.CommandID)
			}
			if next.SessionID != took.SessionID || next.ThreadID != took.ThreadID || next.ResumeRef != "second" || next.By != took.By || next.PermissionMode != took.PermissionMode || next.CWD != took.CWD || !slices.Equal(next.ScopeRoots, took.ScopeRoots) || next.PrefixBlock != took.PrefixBlock || strings.Contains(next.UserPrompt, "复核四月流水") {
				t.Fatal("the continuation changed the native session, identity, permission or workspace, or repeated the original request")
			}
			d.mac.answers(took, "接手时的旧回执")
			current, _, err := d.h.store.LastTurn(t.Context(), next.ThreadID)
			if err != nil || current.Item.ID != next.CommandID || current.Item.Status != "in_flight" || current.Item.ReplyID != "" {
				t.Errorf("stale reply reached the continuation: %s %s %v", current.Item.Status, current.Item.ReplyID, err)
			}
			d.mac.answers(next, "续做后的最终回执")
			d.mac.answers(next, "重复的最终回执")
			current, _, err = d.h.store.LastTurn(t.Context(), next.ThreadID)
			if err != nil || current.Item.ID != next.CommandID || current.Item.Status != "done" || current.Item.ReplyID == "" || d.h.store.MissionReply(t.Context(), current.Item) != "续做后的最终回执" {
				t.Errorf("result: %s %q %v", current.Item.Status, d.h.store.MissionReply(t.Context(), current.Item), err)
			}
			if said := openThread(t, d.h, next.ThreadID).said(); strings.Contains(said, "旧回执") || strings.Contains(said, "重复的最终回执") || strings.Count(said, "续做后的最终回执") != 1 || strings.Count(said, "复核四月流水") != 1 {
				t.Errorf("visible results: %s", said)
			}
			d.mac.noMore(3)
		})
	}
}

// A real daemon validates the saved checkpoint against the last command it
// actually received. Only the executors are stand-ins. Reopen the same
// journal across a service restart and never replay the original instruction.
func TestQuotaRelayReconnectUsesTheDeviceJournal(t *testing.T) {
	h := newTestHub(t)
	letHimIn(t, h)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", home)
	dir := t.TempDir()
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.UpdateModelTier(t.Context(), "workhorse", domain.ModelTier{IsDefault: true, Candidates: []domain.ModelCandidate{{Harness: domain.HarnessFake}, {Harness: domain.HarnessCodex}}}); err != nil {
		t.Fatal(err)
	}
	mid := missionIn(t, h, project(t, h, "对账工具"))
	start := func(t *testing.T) (*handAdapter, *handAdapter) {
		t.Helper()
		next := &handAdapter{started: make(chan domain.SessionID, 4), asked: make(chan protocol.AdapterStartRequest, 4), events: make(chan protocol.AdapterEvent, 8)}
		first := realDevice(t, h, func(c *node.DaemonConfig) {
			c.NodeDir = dir
			c.Harnesses = append(c.Harnesses, domain.NodeHarness{Harness: domain.HarnessCodex, Status: "ready"})
			c.Adapters[domain.HarnessCodex] = next
		})
		return first, next
	}
	var tid domain.ThreadID
	take := func(t *testing.T, a *handAdapter) protocol.AdapterStartRequest {
		t.Helper()
		select {
		case q := <-a.asked:
			return q
		case <-time.After(5 * time.Second):
			if tid != "" {
				v := openThread(t, h, tid)
				t.Fatalf("expected executor not reached, tier=%s status=%s: %s", v.Session.Tier, v.Session.Status, v.said())
			}
			t.Fatal("daemon did not start the expected executor")
		}
		return protocol.AdapterStartRequest{}
	}
	var sid domain.SessionID
	if !t.Run("before", func(t *testing.T) {
		first, next := start(t)
		talk := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "先只看不改", "permission_mode": "plan", "tier": "workhorse", "mission_id": string(mid), "cwd": cwd}, viaDomain)
		began := take(t, first)
		first.events <- protocol.AdapterEvent{SessionID: began.SessionID, Kind: "started", CLISessionID: "initial"}
		first.events <- protocol.AdapterEvent{SessionID: began.SessionID, Kind: "message", Text: "好"}
		first.events <- protocol.AdapterEvent{SessionID: began.SessionID, Kind: "completed"}
		settled(t, h, talk.ThreadID)
		w := webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/instruct", map[string]string{"thread_id": string(talk.ThreadID), "instruction": "复核四月流水", "tier": "workhorse", "cwd": cwd}, viaDomain)
		var r MissionInstructResult
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		tid = r.Item.ThreadID
		q := take(t, first)
		first.events <- protocol.AdapterEvent{SessionID: q.SessionID, Kind: "started", CLISessionID: "first"}
		first.events <- protocol.AdapterEvent{SessionID: q.SessionID, Kind: "error", ErrorClass: domain.ErrQuotaExhaust, ErrorMessage: "usage limit"}
		q = take(t, next)
		if q.Harness != domain.HarnessCodex || q.PermissionMode != domain.PermPlan || q.CWD != cwd || !strings.Contains(q.UserPrompt, "复核四月流水") {
			t.Fatalf("unexpected handoff to %s in %s under %s", q.Harness, q.CWD, q.PermissionMode)
		}
		sid = q.SessionID
		next.events <- protocol.AdapterEvent{SessionID: sid, Kind: "started", CLISessionID: "second"}
		waitForCondition(t, 4*time.Second, func() bool {
			list, err := h.store.OpenDeliveries(t.Context())
			return err == nil && len(list) == 1 && list[0].Item.SessionID == sid && list[0].Item.QuotaCommand != "" && list[0].Reversible
		}, "the second executor to save its real checkpoint")
	}) {
		return
	}
	waitForCondition(t, 4*time.Second, func() bool { return !h.nodes.IsOnline("nod_mac") }, "the device to leave")
	h.StopFeishu(context.Background())
	h = New(h.store, h.vault, h.cfg)
	if _, err := h.RecoverMissionMailboxes(t.Context()); err != nil {
		t.Fatal(err)
	}
	beforeResume := must(h.store.GetNode(t.Context(), "nod_mac")).LastHubEventSeq
	first, next := start(t)
	q := take(t, next)
	if q.SessionID != sid || q.CWD != cwd || q.ResumeRef != "second" || q.PermissionMode != domain.PermPlan || q.ChatNetwork || strings.Contains(q.UserPrompt, "复核四月流水") {
		t.Fatal("did not resume the same read-only turn")
	}
	next.events <- protocol.AdapterEvent{SessionID: sid, Kind: "started", CLISessionID: "second"}
	next.events <- protocol.AdapterEvent{SessionID: sid, Kind: "message", Text: "核对完成"}
	waitForCondition(t, 4*time.Second, func() bool {
		last, _, err := h.store.LastTurn(t.Context(), tid)
		return err == nil && last.Item.ReplyID != ""
	}, "the continuation to receive its own reply")
	next.events <- protocol.AdapterEvent{SessionID: sid, Kind: "completed"}
	waitForCondition(t, 4*time.Second, func() bool {
		last, _, err := h.store.LastTurn(t.Context(), tid)
		return err == nil && last.State == "done" && h.store.MissionReply(t.Context(), last.Item) == "核对完成"
	}, "the final response to settle the mission")
	// Wait for the Hub to acknowledge the terminal event before closing its store.
	waitForCondition(t, 4*time.Second, func() bool {
		n, err := h.store.GetNode(t.Context(), "nod_mac")
		return err == nil && n.LastHubEventSeq >= beforeResume+3
	}, "the terminal event to reach the journal high-water mark")
	if len(first.asked) != 0 || len(next.asked) != 0 {
		t.Fatal("a second turn was started")
	}
}

// A valid wire ID does not make an unconfirmed operation reversible. A
// checkpoint used for one continuation cannot buy a second attempt either.
func TestQuotaRelayReconnectRequiresASafeUnusedCheckpoint(t *testing.T) {
	for _, mode := range []string{"unfinished action", "already continued"} {
		t.Run(mode, func(t *testing.T) {
			d := newQuotaDesk(t, map[string]any{"harness": "cc"})
			mid := missionIn(t, d.h, project(t, d.h, "对账工具"))
			instruct(t, d.h, mid, "复核四月流水")
			d.runsOut(d.mac.dispatched(1), time.Hour)
			opened := func(cmd protocol.DispatchCommandParams) {
				d.mac.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "second", "checkpoint_ready": true}))
			}
			d.cmd = d.mac.dispatched(2)
			opened(d.cmd)
			want := 2
			if mode == "unfinished action" {
				d.step("trn_undecided", "command", "shell", "publish report", "running")
			} else {
				d.mac.drop()
				d.mac.connect()
				want++
				opened(d.mac.dispatched(want))
			}
			h := rebootHub(t, d.h, d.mac)
			waitForCondition(t, 4*time.Second, func() bool {
				last, _, err := h.store.LastTurn(t.Context(), d.cmd.ThreadID)
				return err == nil && last.Item.InDoubt()
			}, "the incomplete instruction to require review")
			d.mac.noMore(want)
		})
	}
}
