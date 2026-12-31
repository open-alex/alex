package hub

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// onlyThese has the default tier try these executors, in this order.
func onlyThese(t *testing.T, h *Hub, list ...domain.HarnessKind) {
	t.Helper()
	var candidates []map[string]string
	for _, kind := range list {
		candidates = append(candidates, map[string]string{"harness": string(kind)})
	}
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": candidates, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// Antigravity changes files without a word whatever it is told. Where the owner
// wants to be asked first, somebody else does the work.
func TestAskPassesOverWhoWouldNotAsk(t *testing.T) {
	for name, say := range map[string]func(*testing.T, *Hub){
		"web": func(t *testing.T, h *Hub) {
			chat(t, h, "整理值班手册", map[string]string{"harness": "", "tier": "workhorse"})
		},
		"web, nothing picked": func(t *testing.T, h *Hub) { chat(t, h, "整理值班手册", map[string]string{"harness": ""}) },
		"home":                func(t *testing.T, h *Hub) { atHome(t, h, "整理值班手册", nil) },
		"feishu":              func(t *testing.T, h *Hub) { tellFeishu(t, h, "om_1", "整理值班手册") },
		"schedule": func(t *testing.T, h *Hub) {
			comesDue(t, h, newTask(t, h, nil))
		},
	} {
		for tier, want := range map[string]domain.HarnessKind{"default": domain.HarnessCC, "auto": domain.HarnessAgy} {
			t.Run(name+" "+tier, func(t *testing.T) {
				h, mac, _ := feishuDesk(t)
				onlyThese(t, h, domain.HarnessAgy, domain.HarnessCC)
				inSettings(t, h, tier)
				say(t, h)
				if cmd := mac.dispatched(1); cmd.Harness != want || string(cmd.PermissionMode) != tier {
					t.Fatalf("%s works in %s, want %s", cmd.Harness, cmd.PermissionMode, want)
				}
			})
		}
	}

	// Without a tier Alex takes a device first and then what runs there. Work that names
	// neither goes by the default model, "auto" is how to ask for whoever can do it.
	for tier, want := range map[string]domain.HarnessKind{"default": domain.HarnessFake, "auto": domain.HarnessAgy} {
		t.Run("no tier at all, "+tier, func(t *testing.T) {
			h := newTestHub(t)
			inSettings(t, h, tier)
			mac := newStopDevice(t, h, "mac", runs(domain.HarnessAgy, domain.HarnessFake))
			if _, err := h.Send(t.Context(), SendRequest{Channel: "web", ExternalChatID: "main", Harness: "auto", Prompt: "整理值班手册"}); err != nil {
				t.Fatal(err)
			}
			if cmd := mac.dispatched(1); cmd.Harness != want {
				t.Fatalf("%s works in %s", cmd.Harness, cmd.PermissionMode)
			}
		})
	}
	t.Run("no tier at all, on the other device", func(t *testing.T) {
		h := newTestHub(t)
		inSettings(t, h, "default")
		mac, mini := newStopDevice(t, h, "mac", runs(domain.HarnessAgy)), newStopDevice(t, h, "mini", runs(domain.HarnessFake))
		for n := 1; n <= 2; n++ {
			if _, err := h.Send(t.Context(), SendRequest{Channel: "web", ExternalChatID: "main", Harness: "auto", Prompt: "整理值班手册"}); err != nil {
				t.Fatal(err)
			}
			mini.done(mini.dispatched(n))
		}
		mac.noMore(0)
	})
}

// The one before it is at its limit. That is no reason to hand the work to
// somebody who does not ask.
func TestAskDoesNotFallBackToWhoWouldNotAsk(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	onlyThese(t, h, domain.HarnessCC, domain.HarnessAgy)
	inSettings(t, h, "default")
	res := chat(t, h, "起草发布说明", map[string]string{"harness": "", "tier": "workhorse"})
	first := mac.dispatched(1)
	mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "limit", "resets_at": time.Now().Add(time.Hour).Unix()}))
	waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the turn to end")
	mac.noMore(1)
	tellFeishu(t, h, "om_1", "把旧的都删了")
	second := mac.dispatched(2)
	if second.Harness != domain.HarnessCC || second.PermissionMode != domain.PermDefault {
		t.Fatalf("%s in %s", second.Harness, second.PermissionMode)
	}
	// What Claude says about its limit is what the owner gets to read.
	mac.event(second.SessionID, protocol.EventSessionError, ending(second, map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "limit", "resets_at": time.Now().Add(time.Hour).Unix()}))
	waitForCondition(t, 5*time.Second, func() bool {
		return strings.Contains(mock.under("om_1"), "Claude") && strings.Contains(mock.under("om_1"), "额度")
	}, "Feishu to say so")
	mac.noMore(2)
}

// With nobody left the owner reads why and what to do, wherever he spoke, and
// nothing is begun.
func TestAskWithNobodyLeftSaysWhy(t *testing.T) {
	const why = "现在没有别的执行器能用。Antigravity 动手之前不会问你，所以选「询问」时不交给它。换一个执行器，或者在网页上换一档权限再发"
	h, mac, mock := feishuDesk(t)
	onlyThese(t, h, domain.HarnessAgy)
	inSettings(t, h, "default")
	send := func(path string, body map[string]string, want string) {
		t.Helper()
		body["prompt"] = "整理值班手册"
		if w := webCall(t, h, "POST", path, body, viaLocal); w.Code != http.StatusBadRequest || strings.TrimSpace(w.Body.String()) != want {
			t.Errorf("%s %v: %d %s", path, body, w.Code, w.Body)
		}
	}
	send("/api/v1/chat/send", map[string]string{"tier": "workhorse"}, why)
	send("/api/v1/intake/send", map[string]string{"tier": "workhorse"}, why)
	// Named by the owner it is turned down in the same words.
	send("/api/v1/chat/send", map[string]string{"harness": "agy"}, strings.TrimPrefix(why, "现在没有别的执行器能用。"))
	tellFeishu(t, h, "om_1", "整理值班手册")
	waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_1"), why) }, "Feishu to say why")
	mac.noMore(0)
	if n := threadCount(t, h); n != 0 {
		t.Errorf("%d conversations nobody works on", n)
	}
	// What it is told to do works.
	chat(t, h, "整理值班手册", map[string]string{"harness": "", "tier": "workhorse", "permission_mode": "auto"})
	if cmd := mac.dispatched(1); cmd.Harness != domain.HarnessAgy || cmd.PermissionMode != domain.PermAuto {
		t.Fatalf("%s in %s", cmd.Harness, cmd.PermissionMode)
	}
}

// A conversation that Antigravity has had so far goes on with somebody who asks.
func TestAConversationMovesToSomebodyWhoAsks(t *testing.T) {
	const why = "Antigravity 动手之前不会问你，换了别的执行器接着做"
	t.Run("web", func(t *testing.T) {
		h, mac, _ := feishuDesk(t)
		onlyThese(t, h, domain.HarnessAgy, domain.HarnessCC)
		res := chat(t, h, "整理值班手册", map[string]string{"harness": "", "tier": "workhorse"})
		mac.done(mac.dispatched(1))
		// The page names the one the conversation has with every sentence.
		tell(t, h, res.ThreadID, "先别自己动手", map[string]any{"permission_mode": "default", "harness": "agy", "node_name": "mac"})
		next := mac.dispatched(2)
		if next.Harness != domain.HarnessCC || next.PermissionMode != domain.PermDefault || next.ThreadID != res.ThreadID {
			t.Fatalf("%s in %s", next.Harness, next.PermissionMode)
		}
		if said := openThread(t, h, res.ThreadID).said(); !strings.Contains(said, why) {
			t.Errorf("the conversation does not say why:\n%s", said)
		}
		mac.done(next)
		// In auto it stays with whoever has it now.
		tell(t, h, res.ThreadID, "放手做", map[string]any{"permission_mode": "auto"})
		if cmd := mac.dispatched(3); cmd.Harness != domain.HarnessCC || cmd.PermissionMode != domain.PermAuto {
			t.Fatalf("%s in %s", cmd.Harness, cmd.PermissionMode)
		}
	})
	t.Run("on another device", func(t *testing.T) {
		h := newTestHub(t)
		mac, mini := newStopDevice(t, h, "mac", runs(domain.HarnessAgy)), newStopDevice(t, h, "mini", runs(domain.HarnessCC))
		onlyThese(t, h, domain.HarnessAgy, domain.HarnessCC)
		res := chat(t, h, "整理值班手册", map[string]string{"harness": "", "tier": "workhorse"})
		mac.done(mac.dispatched(1))
		tell(t, h, res.ThreadID, "先别自己动手", map[string]any{"permission_mode": "default", "harness": "agy", "node_name": "mac"})
		if next := mini.dispatched(1); next.Harness != domain.HarnessCC || next.PermissionMode != domain.PermDefault || next.ThreadID != res.ThreadID {
			t.Fatalf("%s in %s", next.Harness, next.PermissionMode)
		}
		if said := openThread(t, h, res.ThreadID).said(); !strings.Contains(said, "Antigravity 动手之前不会问你，换到 mini 接着做") {
			t.Errorf("the conversation does not say where it goes on:\n%s", said)
		}
		mac.noMore(1)
	})
	t.Run("but not to one without its directory", func(t *testing.T) {
		h := newTestHub(t)
		mac := newStopDevice(t, h, "mac", runs(domain.HarnessAgy), func(d *stopDevice, _ *domain.Node) { d.dirs = []string{"/work/site"} })
		mini := newStopDevice(t, h, "mini", runs(domain.HarnessCC), func(d *stopDevice, _ *domain.Node) { d.dirs = []string{"/elsewhere"} })
		onlyThese(t, h, domain.HarnessAgy, domain.HarnessCC)
		res := chat(t, h, "整理值班手册", map[string]string{"harness": "", "tier": "workhorse", "cwd": "/work/site"})
		mac.done(mac.dispatched(1))
		w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"thread_id": res.ThreadID, "prompt": "先别自己动手", "permission_mode": "default", "harness": "agy", "node_name": "mac", "cwd": "/work/site"}, nil)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "现在没有别的执行器能用。Antigravity") {
			t.Errorf("%d %s", w.Code, w.Body)
		}
		mac.noMore(1)
		mini.noMore(0)
	})
	t.Run("feishu", func(t *testing.T) {
		h, mac, mock := feishuDesk(t)
		onlyThese(t, h, domain.HarnessAgy, domain.HarnessCC)
		res := tellFeishu(t, h, "om_1", "整理值班手册")
		mac.done(mac.dispatched(1))
		if err := h.store.SetSystemState(t.Context(), tierKey(res.ThreadID), "default"); err != nil {
			t.Fatal(err)
		}
		tellFeishu(t, h, "om_2", "再加一节交接")
		if next := mac.dispatched(2); next.Harness != domain.HarnessCC || next.PermissionMode != domain.PermDefault || next.ThreadID != res.ThreadID {
			t.Fatalf("%s in %s", next.Harness, next.PermissionMode)
		}
		waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_2"), why) }, "Feishu to say why")
	})
	t.Run("nobody else", func(t *testing.T) {
		h, mac, _ := feishuDesk(t)
		onlyThese(t, h, domain.HarnessAgy)
		res := chat(t, h, "整理值班手册", map[string]string{"harness": "", "tier": "workhorse"})
		mac.done(mac.dispatched(1))
		w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"thread_id": res.ThreadID, "prompt": "先别自己动手", "permission_mode": "default"}, nil)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "现在没有别的执行器能用。Antigravity") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		mac.noMore(1)
	})
}

// A step of a mission waits for a device that comes back. If nobody would ever
// ask, it does not wait for good: the mission says why it stopped.
func TestAMissionSaysThatNobodyWouldAsk(t *testing.T) {
	for name, tc := range map[string]struct {
		list         []domain.HarnessKind
		status, note string
	}{
		"only one that never asks": {[]domain.HarnessKind{domain.HarnessAgy}, "failed", "Antigravity 动手之前不会问你"},
		"the other device is away": {[]domain.HarnessKind{domain.HarnessCC, domain.HarnessAgy}, "pending", ""},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			inSettings(t, h, "default")
			onlyThese(t, h, tc.list...)
			mac, mini := newStopDevice(t, h, "mac", runs(domain.HarnessAgy)), newStopDevice(t, h, "mini", runs(domain.HarnessCC))
			mini.drop()
			waitForCondition(t, 3*time.Second, func() bool { return !h.nodes.IsOnline("nod_mini") }, "the device to be gone")
			m, _, err := h.store.CreateMission(t.Context(), domain.Mission{Title: "整理手册", AgentID: "a"}, "整理手册", nil, nil, "owner")
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := h.store.EnqueueMissionMailbox(t.Context(), m.ID, store.MissionMailboxItem{Instruction: "先写目录", Tier: "workhorse"}); err != nil {
				t.Fatal(err)
			}
			h.drainPendingMissions(t.Context())
			box, err := h.store.ListMissionMailbox(t.Context(), m.ID)
			if err != nil || len(box) != 1 || box[0].Status != tc.status || !strings.Contains(box[0].Error, tc.note) {
				t.Fatalf("%+v %v", box, err)
			}
			mac.noMore(0)
			if tc.status == "pending" {
				mini.connect()
				h.drainPendingMissions(t.Context())
				if cmd := mini.dispatched(1); cmd.Harness != domain.HarnessCC || cmd.PermissionMode != domain.PermDefault {
					t.Fatalf("%s in %s", cmd.Harness, cmd.PermissionMode)
				}
			}
		})
	}
}
