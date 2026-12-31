package hub

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// What is done says what came of it, and whether its change is live only as far as a
// wait for the release has shown that. Nobody but the owner gets either.
func TestDoneSaysWhatCameOfIt(t *testing.T) {
	h, mac := ownerDesk(t)
	ctx := t.Context()
	read := func(edit func(*http.Request)) (p Progress) {
		t.Helper()
		if err := json.Unmarshal(webCall(t, h, "GET", "/api/v1/progress", nil, edit).Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	turn := 0
	does := func(in domain.ThreadID, words, answer string, files ...protocol.TurnFile) domain.ThreadID {
		t.Helper()
		res := sayOnWeb(viaLocal)(t, h, in, words)
		turn++
		cmd := mac.dispatched(turn)
		mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": answer}))
		mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{"files": files}))
		return res.ThreadID
	}
	tabs := protocol.TurnFile{Path: "tabs.ts", Added: 3}
	id := does("", "给标签条加右键菜单", "菜单加好了，用例都过。\n\n- 能批量关闭\n- 能撤销", tabs)
	wants := func(outcome, live string) {
		t.Helper()
		for _, it := range read(viaLocal).Done {
			if it.Thread != id {
				continue
			}
			if it.OutcomeAt.IsZero() || it.Outcome != outcome || it.Live != live || (it.LiveAt != nil) != (live == liveNow) || it.Detail != "已回复" {
				t.Fatalf("%q %q %v %q", it.Outcome, it.Live, it.LiveAt, it.Detail)
			}
			return
		}
		t.Fatal("it is not among what is done")
	}
	wants("菜单加好了，用例都过。", "")

	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := h.store.CreateMission(ctx, domain.Mission{Title: "等着上线", AgentID: ag.ID}, "等着上线", nil, nil, "owner")
	if err != nil {
		t.Fatal(err)
	}
	wait := domain.Trigger{ID: domain.TriggerID(domain.NewID("trg")), AgentID: ag.ID, MissionID: m.ID, Kind: "condition", Prompt: "核对线上版本", Enabled: true, NextRunAt: time.Now().Add(time.Minute),
		ScheduleExpr: `{"kind":"release","commit":"abc1234","board":"site","subject":"右键菜单","thread_id":"` + string(id) + `"}`}
	if _, err = h.store.ChangeControl(ctx, m.ID, store.ControlChange{Now: time.Now(), State: store.MissionControl{Revision: 1, Phase: "waiting", Thread: id}, Wait: &wait}); err != nil {
		t.Fatal(err)
	}
	wants("菜单加好了，用例都过。", liveQueued)
	if _, err = h.store.Writer().ExecContext(ctx, `UPDATE triggers SET enabled=0,run_count=1,last_run_at=? WHERE id=?`, time.Now().UTC().Format(time.RFC3339Nano), wait.ID); err != nil { // as when the commit is there
		t.Fatal(err)
	}
	wants("菜单加好了，用例都过。", liveQueued) // the tool has not said how it went
	for came, live := range map[string]string{releaseHeld: liveNone, releaseFailed: liveNone, releaseLive: liveNow} {
		if err = h.store.SetSystemState(ctx, waitReleaseKey(wait.ID), came); err != nil {
			t.Fatal(err)
		}
		wants("菜单加好了，用例都过。", live)
	}
	if err = h.store.SetSystemState(ctx, waitReleaseKey(wait.ID), releaseLive); err != nil {
		t.Fatal(err)
	}
	does(id, "线上看一眼", "线上是新的一版。")
	wants("线上是新的一版。", liveNow)
	closed := time.Now() // what comes after a goal was closed is not of it
	does(id, "再把图标换掉", "图标换好了。", tabs)
	wants("图标换好了。", liveNone)
	if came, err := h.store.OutcomeOf(ctx, "", id, closed); err != nil || came.Text != "线上是新的一版。" || came.Changed.After(closed) {
		t.Fatalf("%+v %v", came, err)
	}

	for _, it := range read(noOwner).Done {
		if !it.OutcomeAt.IsZero() || it.Outcome != "" || it.Live != "" {
			t.Fatalf("somebody else reads %+v", it)
		}
	}
}
