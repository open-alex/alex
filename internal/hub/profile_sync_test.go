package hub

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/collab"
)

func TestSessionResultsUpdatePersonalSettings(t *testing.T) {
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.gateway.sag2().Close() }()
	const existing = "我手填的要求"
	const binding = "pinned-test-scope"
	if err = h.writeSettings(personalSettings{Web: true, Name: "林舟", Preferences: existing, binding: binding}); err != nil {
		t.Fatal(err)
	}
	prior, _ := h.readSettings()
	now := time.Now()
	h.SetClock(func() time.Time { return now })
	s := nativeJob{ID: "sample", Days: 90, Status: "done", Decisions: map[string]string{"plan": "pin", "visual": "reject", "go": "forget"}}
	for _, key := range []string{"conclusion", "plan", "frontend", "python", "go", "visual", "independent", "ask"} {
		t, _ := collab.Lookup(key)
		f := collab.Finding{Key: key, Label: t.Label, Kind: t.Kind, Support: 4, Sessions: 2, Last: now.Unix(), Grade: "长期偏好"}
		switch key {
		case "plan", "independent":
			f.Grade = "待核对"
		case "ask":
			f.Conflict = true
		case "python", "go", "frontend":
			f.Grade = "近期关注"
		}
		s.Findings = append(s.Findings, f)
	}
	// Model an existing installation with evidence but no materialized fields.
	raw, _ := json.Marshal(s)
	if e := h.store.SetSystemState(ctx, nativeKey, string(raw)); e != nil {
		t.Fatal(e)
	}
	if e := h.syncProfile(ctx); e != nil {
		t.Fatal(e)
	}
	p, e := h.readSettings()
	if e != nil || p.Name != prior.Name || p.binding != binding || !p.Web || p.Preferences != existing+"\n先给结论，再解释依据" || p.Style != "先对齐方案和验收范围" || p.Focus != "界面设计与交互体验" || p.Tools != "Python 开发" || len(p.Generated) != 4 {
		t.Fatalf("invalid personal profile: %+v %v", p, e)
	}
	b, e := os.ReadFile(h.profilePath())
	if e != nil || !strings.Contains(string(b), p.Focus) || !strings.Contains(string(b), p.Style) {
		t.Fatal("missing fields on disk")
	}
	if e = h.syncProfile(ctx); e != nil {
		t.Fatal(e)
	}
	again, _ := h.readSettings()
	if again.Revision != p.Revision {
		t.Fatal("same input changed profile")
	}
	if w := webCall(t, h, "PUT", "/api/v1/settings", prior, nil); w.Code != 409 {
		t.Fatal("stale form overwrote profile")
	}
	for _, origin := range []string{localWebBinding, privateWebBinding} {
		actual := h.ownerTurnData(ctx, origin, ag, "新的工作").Profile
		if strings.Count(actual, "先给结论，再解释依据") != 1 || !strings.Contains(actual, p.Tools) || !strings.Contains(actual, p.Focus) {
			t.Fatal("missing or duplicated dispatch context", actual)
		}
	}
	if h.ownerProfile("other") != "" || h.ownerProfile("") != "" {
		t.Fatal("unauthorized profile")
	}
	p.Preferences = existing + "\n我的自定义表述"
	p.Style = ""
	p.Web = false
	if w := webCall(t, h, "PUT", "/api/v1/settings", p, nil); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if e = h.saveNative(ctx, s); e != nil {
		t.Fatal(e)
	}
	updated, _ := h.readSettings()
	if updated.Preferences != p.Preferences || updated.Style != "" || h.ownerProfile(localWebBinding) != "" || updated.binding != binding {
		t.Fatal("manual changes overwritten", updated)
	}
	now = now.Add(91 * 24 * time.Hour)
	if e = h.syncProfile(ctx); e != nil {
		t.Fatal(e)
	}
	updated, _ = h.readSettings()
	if updated.Focus != "" || updated.Tools != "" || updated.Preferences != p.Preferences || updated.Name != prior.Name {
		t.Fatal("expired or manual information mishandled", updated)
	}
}

func TestOfflineProfileSourceAndRevocation(t *testing.T) {
	now := time.Now()
	source := nativeSource{Node: "test", Query: collab.Query{Source: "cc"}, Inventory: collab.Inventory{Evidence: []collab.Evidence{{Session: "s", Turn: "a", Topic: "plan", At: now.Unix()}}}}
	job := nativeJob{Days: 90, Sources: []nativeSource{source}, Decisions: map[string]string{"plan": "pin"}}
	job.rebuild(now, true)
	var profile personalSettings
	if !profile.mergeFindings(job, sessionDraft{}, now) || profile.Style == "" {
		t.Fatal("missing pin")
	}
	job.Sources[0].Inventory = collab.Inventory{Problem: "offline"}
	job.rebuild(now, true)
	if profile.mergeFindings(job, sessionDraft{}, now) || profile.Style == "" {
		t.Fatal("lost pinned line while offline")
	}
	job.Sources = nil
	job.rebuild(now, false)
	if !profile.mergeFindings(job, sessionDraft{}, now) || profile.Style != "" || job.Decisions["plan"] != "" {
		t.Fatal("retained revoked source")
	}
}
