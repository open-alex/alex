package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// The list tells how many there are and goes on to the first one. What is still
// open is on its first page, however old it is.
func TestMissionListGoesAllTheWay(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []domain.MissionID
	for i := range 61 {
		m, _, err := h.store.CreateMission(ctx, domain.Mission{AgentID: ag.ID, Title: fmt.Sprintf("第 %d 件", i)}, "理顺发布流程", nil, nil, "owner")
		if err != nil {
			t.Fatal(err)
		}
		if i > 0 {
			if err := h.store.ChangeMission(ctx, m.ID, store.MissionChange{Revision: 1, Action: "complete", Checked: &[]int{}}); err != nil {
				t.Fatal(err)
			}
		}
		ids = append(ids, m.ID)
	}
	type page struct {
		Missions []domain.Mission
		Total    int
		Next     string
	}
	get := func(query string) (p page) {
		t.Helper()
		w := webCall(t, h, "GET", "/api/v1/missions"+query, nil, nil)
		if err := json.Unmarshal(w.Body.Bytes(), &p); w.Code != http.StatusOK || err != nil {
			t.Fatal(w.Code, w.Body, err)
		}
		return p
	}
	first := get("")
	if len(first.Missions) != 51 || first.Total != 61 || first.Next == "" || first.Missions[0].ID != ids[60] || first.Missions[50].ID != ids[0] {
		t.Fatalf("%d of %d, then %q", len(first.Missions), first.Total, first.Next)
	}
	rest := get("?before=" + url.QueryEscape(first.Next))
	if len(rest.Missions) != 11 || rest.Next != "" || rest.Missions[0].ID != ids[10] || rest.Missions[10].ID != ids[0] {
		t.Fatalf("%d more, then %q", len(rest.Missions), rest.Next)
	}
	for _, words := range []string{"第 3 件", string(ids[3])} {
		if found := get("?limit=5&q=" + url.QueryEscape(words)); found.Total != 1 || len(found.Missions) != 1 || found.Missions[0].ID != ids[3] {
			t.Errorf("%q finds %+v", words, found)
		}
	}
	if found := get("?limit=5&q=" + url.QueryEscape("发布流程")); found.Total != 61 || len(found.Missions) != 6 || found.Next == "" {
		t.Errorf("the goal finds %d of %d", len(found.Missions), found.Total)
	}
	if w := webCall(t, h, "GET", "/api/v1/missions?before=x", nil, nil); w.Code != http.StatusBadRequest {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

// Giving a goal once is enough. Generating the display name must never
// shorten the stored instructions or trigger a run.
func TestMissionTitleCanComeFromTheGoal(t *testing.T) {
	h, _ := ownerSite(t)
	const goal = "核对跨设备续聊\n换电脑也能接着上次的任务"
	for title, want := range map[string]string{"": "核对跨设备续聊 换电脑也能接着上次的任务", "续聊": "续聊"} {
		body := map[string]string{"goal": goal}
		if title != "" {
			body["title"] = title
		}
		w := webCall(t, h, "POST", "/api/v1/missions", body, viaDomain)
		var result struct {
			Mission domain.Mission
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusOK || result.Mission.Title != want {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		m, versions, err := h.store.GetMission(t.Context(), result.Mission.ID)
		if err != nil || m.Title != want || len(versions) != 1 || versions[0].Goal != goal {
			t.Fatalf("read back %v %+v: %v", m, versions, err)
		}
		if items, err := h.store.ListMissionMailbox(t.Context(), m.ID); err != nil || len(items) != 0 {
			t.Fatalf("creating the goal dispatched work: %v %v", items, err)
		}
	}
	if got := webCall(t, h, "POST", "/api/v1/missions", map[string]string{"title": "标题", "goal": " "}, viaDomain); got.Code != http.StatusBadRequest {
		t.Fatalf("blank goal was accepted: %d", got.Code)
	}
}
