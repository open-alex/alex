package hub

import (
	"encoding/json"
	"github.com/open-alex/alex/internal/domain"
	"slices"
	"testing"
	"time"
)

func TestIncrementalKnowledgePatrol(t *testing.T) {
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	idx := h.gateway.sag2()
	defer func() { _ = idx.Close() }()
	now := time.Now().Add(-time.Hour)
	h.SetClock(func() time.Time { return now })
	const path = "/api/v1/settings/knowledge/patrol"
	if w := webCall(t, h, "PUT", path, map[string]bool{"enabled": true}, nil); w.Code != 200 {
		t.Fatal(w.Code)
	}
	for _, content := range []string{"周一开会", "周五开会"} {
		w := webCall(t, h, "POST", "/api/v1/settings/memories", map[string]string{"title": "每周例会", "content": content}, nil)
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
	}
	m, _, err := h.store.CreateMission(ctx, domain.Mission{AgentID: ag.ID, Title: "交付方案"}, "检查项目", nil, nil, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if err = h.store.UpdateMissionStatus(ctx, m.ID, domain.MissionCompleted); err != nil {
		t.Fatal(err)
	}
	if _, err = h.store.Writer().ExecContext(ctx, `UPDATE knowledge_completions SET note='[{"title":"项目检查","text":"检查项目的办法"}]'`); err != nil {
		t.Fatal(err)
	}
	call := func() knowledgePatrol {
		var result knowledgePatrol
		w := webCall(t, h, "POST", path, nil, nil)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return result
	}
	first := call()
	if len(first.Reports) != 1 || first.Reports[0].Archived != 1 || !first.Reports[0].Monthly || len(first.Conflicts) != 1 {
		t.Fatalf("patrol %+v", first)
	}
	if hits, e := idx.OwnerMemories(ctx, string(ag.ID), "例会"); e != nil || !slices.Equal(hits, []string{"周五开会"}) {
		t.Fatal("not the latest word", hits, e)
	}
	second := call()
	if second.Reports[0].Archived != 0 || second.Reports[0].Changes != 0 || second.Reports[0].Weekly {
		t.Fatal("duplicate work")
	}
	now = now.Add(7 * 24 * time.Hour)
	next, e := h.patrolKnowledge(ctx, false)
	if e != nil || !next.Reports[0].Weekly || next.Reports[0].Monthly {
		t.Fatal("weekly patrol", e)
	}
}
