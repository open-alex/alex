package hub

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func restartCall(t *testing.T, h *Hub, mac *stopDevice, action string, agreed map[string]bool, from func(*http.Request)) (int, restartPlan) {
	t.Helper()
	res := webCall(t, h, "POST", "/api/v1/nodes/"+string(mac.id)+"/restart", restartRequest{Action: action, Interrupt: agreed}, from)
	var plan restartPlan
	_ = json.Unmarshal(res.Body.Bytes(), &plan)
	return res.Code, plan
}

// He restarts the program of a device that is at work. The turn he was shown goes on in its
// session, and only a program that was started since counts as restarted.
func TestARestartFromThePage(t *testing.T) {
	r := newUpgradeRig(t, "")
	inSettings(t, r.h, "bypass")
	start := time.Now().Add(-time.Hour).UTC()
	answers := make(chan any, blindTries+1)
	r.mac.answer = func(msg protocol.WireMessage) any {
		if msg.Method != protocol.MethodRestart {
			return nil
		}
		return <-answers
	}
	if code, plan := restartCall(t, r.h, r.mac, "restart", nil, viaLocal); code != http.StatusConflict || plan.State != "old" || r.mac.count(protocol.MethodRestart) != 0 {
		t.Fatalf("an older program is asked for what it does not know: %d %+v", code, plan)
	}
	r.mac.started = start
	r.mac.connect()

	chat(t, r.h, "跑一遍数据", nil)
	cmd := r.mac.dispatched(1)
	r.mac.opens(cmd)
	var plan restartPlan
	waitForCondition(t, 5*time.Second, func() bool {
		_, plan = restartCall(t, r.h, r.mac, "plan", nil, viaLocal)
		return plan.State == "busy" && len(plan.Interrupt.Turns) == 1 && plan.Interrupt.Turns[0].GoesOn
	}, "the turn to begin")
	for what, agreed := range map[string]map[string]bool{"nothing": nil, "another turn": {"cmd_other": true}} {
		if code, _ := restartCall(t, r.h, r.mac, "restart", agreed, viaLocal); code != http.StatusConflict || r.mac.count(protocol.MethodRestart) != 0 {
			t.Fatalf("agreed to %s: %d", what, code)
		}
	}
	agreed := map[string]bool{cmd.CommandID: true}

	// A check or an undo is under way there.
	for range blindTries + 1 {
		answers <- &protocol.WireError{Code: protocol.CodeInUse}
	}
	if code, _ := restartCall(t, r.h, r.mac, "restart", agreed, viaLocal); code != http.StatusAccepted {
		t.Fatal(code)
	}
	if got := r.shows(domain.UpgradeFailed, domain.UpgradeInstall, "jobs"); !got.Restart || !r.h.nodes.IsOnline(r.mac.id) {
		t.Fatalf("%+v", got)
	}

	answers <- map[string]bool{"ok": true}
	restartCall(t, r.h, r.mac, "restart", agreed, viaLocal)
	r.shows(domain.UpgradeRunning, domain.UpgradeRestart, "")
	waitForCondition(t, 5*time.Second, func() bool { return !r.h.nodes.IsOnline(r.mac.id) }, "the old program to be let go")
	r.mac.started = start.Add(time.Minute)
	r.mac.connect()
	r.shows(domain.UpgradeDone, domain.UpgradeReconnect, "")
	if next := r.mac.dispatched(2); next.PriorCommandID != cmd.CommandID || next.SessionID != cmd.SessionID {
		t.Fatalf("goes on as %+v", next)
	}
}

func TestARestartThatOnlyReconnects(t *testing.T) {
	r := newUpgradeRig(t, "")
	r.mac.started = time.Now().UTC()
	r.mac.answer = func(protocol.WireMessage) any { return map[string]bool{"ok": true} }
	r.mac.connect()
	if code, _ := restartCall(t, r.h, r.mac, "restart", nil, viaLocal); code != http.StatusAccepted {
		t.Fatal(code)
	}
	waitForCondition(t, 5*time.Second, func() bool { return !r.h.nodes.IsOnline(r.mac.id) }, "the old program to be let go")
	if _, plan := restartCall(t, r.h, r.mac, "plan", nil, viaLocal); plan.State != "offline" {
		t.Fatalf("%+v", plan)
	}
	r.mac.connect()
	r.shows(domain.UpgradeFailed, domain.UpgradeReconnect, "old")
}

// An approval that the executor might not ask for again blocks a restart like an upgrade.
func TestARestartDoesNotApproveAnything(t *testing.T) {
	r := newUpgradeRig(t, "")
	inSettings(t, r.h, "auto")
	r.mac.started = time.Now().UTC()
	r.mac.connect()
	chat(t, r.h, "跑一遍数据", nil)
	cmd := r.mac.dispatched(1)
	r.mac.opens(cmd)
	asksToPush(r.mac, cmd)
	waitForCondition(t, 5*time.Second, func() bool { return cutsBlocked(t, r.h, r.mac) != "" }, "it to ask")
	code, plan := restartCall(t, r.h, r.mac, "restart", map[string]bool{cmd.CommandID: true}, viaLocal)
	if code != http.StatusConflict || plan.State != "busy" || plan.Interrupt.Offer || r.mac.count(protocol.MethodRestart) != 0 {
		t.Fatalf("%d %+v", code, plan)
	}
}
