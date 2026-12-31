package hub

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

const directoryNotice = "这台设备限定了目录，按「自动」执行"

func wantDirectoryNotice(t *testing.T, h *Hub, id domain.ThreadID) {
	t.Helper()
	if got := openThread(t, h, id).said(); strings.Count(got, directoryNotice) != 1 {
		t.Fatalf("want one directory notice, got %s", got)
	}
}

func TestInheritedFullAccessOnLimitedDevice(t *testing.T) {
	h := newTestHub(t)
	letHimIn(t, h)
	d := newStopDevice(t, h, "desk", runs(domain.HarnessCC), func(d *stopDevice, _ *domain.Node) { d.grant, d.rights = true, true })
	d.can(domain.HarnessCC, "full_access", true)
	const path = "/api/v1/chat/send"
	first := speak(t, h, path, map[string]string{"prompt": "整理手册", "node": "desk", "harness": "cc", "permission_mode": "bypass"}, viaDomain)
	d.done(d.dispatched(1))
	settled(t, h, first.ThreadID)
	d.can(domain.HarnessCC, "full_access", false)
	req := map[string]string{"thread_id": string(first.ThreadID), "prompt": "继续整理", "permission_mode": "bypass"}
	if w := webCall(t, h, "POST", path, req, viaDomain); w.Code == 200 || !strings.Contains(w.Body.String(), "限定了目录，不能用「完全放开」") {
		t.Fatalf("explicit full access: %d %s", w.Code, w.Body)
	}
	delete(req, "permission_mode")
	res := speak(t, h, path, req, viaDomain)
	got := d.dispatched(2)
	if got.PermissionMode != domain.PermAuto || got.SkillDigest == "" || got.ResumeRef != "" || strings.Count(res.Notice, directoryNotice) != 1 {
		t.Fatalf("inherited %s, managed %t, resume %q, notice %q", got.PermissionMode, got.SkillDigest != "", got.ResumeRef, res.Notice)
	}
	d.done(got)
	settled(t, h, first.ThreadID)
	wantTier(t, h, first.ThreadID, "bypass")
	wantDirectoryNotice(t, h, first.ThreadID)
}

// Neither end of a relay can lend authority to the other. In particular,
// the directory fallback must never turn read-only or ask into auto.
func TestLimitedDeviceNeverWidensCarriedWords(t *testing.T) {
	h := newTestHub(t)
	letHimIn(t, h)
	d := newStopDevice(t, h, "desk", runs(domain.HarnessCC), func(d *stopDevice, _ *domain.Node) { d.grant, d.rights = true, true })
	d.can(domain.HarnessCC, "full_access", false)
	free := newStopDevice(t, h, "free", runs(domain.HarnessFake))
	modes := []domain.PermissionMode{domain.PermPlan, domain.PermDefault, domain.PermAuto, domain.PermBypass}
	for i, from := range modes {
		chat(t, h, "核对接口", map[string]string{"node": "free", "permission_mode": string(from)})
		source := free.dispatched(i + 1)
		free.begins(source)
		for j, to := range modes {
			target := chat(t, h, "整理手册", map[string]string{"node": "desk", "harness": "cc", "permission_mode": "auto"})
			n := 2 * (i*len(modes) + j)
			d.done(d.dispatched(n + 1))
			settled(t, h, target.ThreadID)
			if err := h.store.SetSystemState(t.Context(), tierKey(target.ThreadID), string(to)); err != nil {
				t.Fatal(err)
			}
			sess := must(h.store.GetSession(t.Context(), source.SessionID))
			if _, err := carryWords(t.Context(), h, sess, target.SessionID, "接口改名了", false); err != nil {
				t.Fatalf("%s -> %s: %v", from, to, err)
			}
			got := d.dispatched(n + 2)
			want := least(from, to, domain.PermAuto)
			if got.PermissionMode != want || got.SkillDigest == "" {
				t.Fatalf("%s -> %s: got %s, want %s under grant", from, to, got.PermissionMode, want)
			}
			d.done(got)
			settled(t, h, target.ThreadID)
			wantTier(t, h, target.ThreadID, string(to))
			if has := strings.Contains(openThread(t, h, target.ThreadID).said(), directoryNotice); has != (from == domain.PermBypass && to == domain.PermBypass) {
				t.Fatalf("%s -> %s: directory notice %t", from, to, has)
			}
		}
		free.answers(source, "完成")
	}
}

func TestDeskDelegationUsesAutoOnLimitedDevice(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	r.says("整理手册", map[string]any{"permission_mode": "bypass"})
	cmd := r.turn(1)
	r.mac.begins(cmd)
	d := newStopDevice(t, r.h, "worker", runs(domain.HarnessCC), func(d *stopDevice, _ *domain.Node) { d.grant, d.rights = true, true })
	d.can(domain.HarnessCC, "full_access", false)
	onlyThese(t, r.h, domain.HarnessCC)
	out, why := r.uses(cmd, protocol.DeskStartTool, map[string]any{"event_id": eventAbout(t, cmd, "整理手册"), "part": 1, "title": "手册", "task": "整理手册", "done_when": "写好了", "device": "worker"})
	if why != "" || out["thread_id"] == nil {
		t.Fatalf("desk: %v %s", out, why)
	}
	got := d.dispatched(1)
	if cmd.PermissionMode != domain.PermBypass || got.PermissionMode != domain.PermAuto || got.SkillDigest == "" {
		t.Fatalf("desk %s -> delegated %s", cmd.PermissionMode, got.PermissionMode)
	}
	wantDirectoryNotice(t, r.h, got.ThreadID)
}

func TestLimitedDeviceStopsWhenAutoCannotIsolate(t *testing.T) {
	h := newTestHub(t)
	letHimIn(t, h)
	d := newStopDevice(t, h, "desk", runs(domain.HarnessAgy), func(d *stopDevice, _ *domain.Node) { d.grant, d.rights = true, true })
	d.can(domain.HarnessAgy, "full_access", true)
	first := chat(t, h, "整理手册", map[string]string{"node": "desk", "harness": "agy", "permission_mode": "bypass"})
	d.done(d.dispatched(1))
	settled(t, h, first.ThreadID)
	if _, err := carryWords(t.Context(), h, domain.Session{PermissionMode: domain.PermBypass}, first.SessionID, "接口改名了", false); err == nil || !strings.Contains(err.Error(), "不支持设备要求的目录隔离") {
		t.Fatalf("unsupported auto: %v", err)
	}
	d.noMore(1)
}

func TestDirectoryNoticeOnSteer(t *testing.T) {
	h := newTestHub(t)
	letHimIn(t, h)
	d := newStopDevice(t, h, "desk", runs(domain.HarnessCodex), func(d *stopDevice, _ *domain.Node) { d.grant, d.rights = true, true })
	d.can(domain.HarnessCodex, "full_access", false)
	target := chat(t, h, "整理手册", map[string]string{"node": "desk", "harness": "codex", "permission_mode": "auto"})
	d.begins(d.dispatched(1))
	if err := h.store.SetSystemState(t.Context(), tierKey(target.ThreadID), "bypass"); err != nil {
		t.Fatal(err)
	}
	free := newStopDevice(t, h, "free")
	chat(t, h, "核对接口", map[string]string{"node": "free", "permission_mode": "bypass"})
	source := free.dispatched(1)
	free.begins(source)
	out, why := calls(t, h, source, "alex_session_send", map[string]any{"thread_id": target.ThreadID, "message": "接口改名了"})
	if why != "" || out["steered"] != true {
		t.Fatalf("steer: %v %s", out, why)
	}
	wantDirectoryNotice(t, h, target.ThreadID)
	d.noMore(1)
}

// A device can opt into full access while another conversation's words wait.
func TestCarriedAutoCannotWidenWhileWaiting(t *testing.T) {
	h := newTestHub(t)
	letHimIn(t, h)
	d := newStopDevice(t, h, "desk", runs(domain.HarnessCC), func(d *stopDevice, _ *domain.Node) { d.grant, d.rights = true, true })
	d.can(domain.HarnessCC, "full_access", false)
	target := chat(t, h, "整理手册", map[string]string{"node": "desk", "harness": "cc", "permission_mode": "auto"})
	busy := d.dispatched(1)
	d.begins(busy)
	if err := h.store.SetSystemState(t.Context(), tierKey(target.ThreadID), "bypass"); err != nil {
		t.Fatal(err)
	}
	free := newStopDevice(t, h, "free")
	chat(t, h, "核对接口", map[string]string{"node": "free", "permission_mode": "bypass"})
	source := free.dispatched(1)
	free.begins(source)
	if _, why := calls(t, h, source, "alex_session_send", map[string]any{"thread_id": target.ThreadID, "message": "接口改名了"}); why != "" {
		t.Fatal(why)
	}
	d.can(domain.HarnessCC, "full_access", true)
	d.answers(busy, "整理好了")
	got := d.dispatched(2)
	if got.PermissionMode != domain.PermAuto || got.SkillDigest == "" {
		t.Fatalf("queued relay gained %s", got.PermissionMode)
	}
	wantDirectoryNotice(t, h, target.ThreadID)
}
