package hub

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestProductMilestones(t *testing.T) {
	for _, mode := range []string{"partial", "legacy", "none"} {
		t.Run(mode, func(t *testing.T) {
			h, cmds := ownerSite(t)
			ctx := t.Context()
			res := sayOnWeb(viaDomain)(t, h, "", "核对交接")
			cmd := nextDispatch(t, cmds)
			names := []string{"能登录", "有文档", "保留旧链接", "真机检查"}
			if mode == "none" {
				names = nil
			}
			goal := asks(t, h, cmd, map[string]any{"action": "goal", "goal": "核对交接", "milestones": names})
			mid := mustThread(t, h, res.ThreadID).MissionID
			if strings.Contains(fmt.Sprint(goal["note"]), "alex_product") != (len(names) > 0) {
				t.Fatal(goal)
			}
			args := map[string]any{
				"result":   map[string]any{"title": "交接清单", "summary": "列出了交接内容"},
				"products": []map[string]any{{"kind": "finding", "title": "交接说明", "note": "已整理", "unchecked": "无真机"}},
			}
			record := func() map[string]any {
				t.Helper()
				out, why := calls(t, h, cmd, protocol.ProductTool, args)
				if why != "" || out["result_id"] == nil || out["milestone_error"] != nil {
					t.Fatalf("registration: %v %s", out, why)
				}
				return out
			}
			if mode == "partial" {
				args["milestones"] = []map[string]any{
					{"number": 1, "evidence": "go test ./login passed", "verified": true},
					{"number": 2, "evidence": "https://example.org/docs"},
					{"number": 3, "evidence": "curl /old returned 200"},
					{"number": 4, "reason": "没验证，手边没有设备"},
					{"number": 8, "evidence": "out of range"},
				}
			}
			out := record()
			read := func() *milestoneView {
				t.Helper()
				one, err := oneResult(ctx, h, out["result_id"].(string))
				if err != nil || one.Unchecked != "无真机" {
					t.Fatalf("result %+v: %v", one, err)
				}
				return one.Standards
			}
			if mode == "none" {
				if len(out) != 3 || read() != nil || strings.Contains(goalState(ctx, h, mid), "alex_product") {
					t.Fatal(out)
				}
				return
			}
			reminder := fmt.Sprint(out["reminder"])
			if !strings.Contains(reminder, "4. 真机检查") || strings.Contains(reminder, "1. 能登录") != (mode == "legacy") {
				t.Fatalf("reminder %q", reminder)
			}
			if again := record(); again["reminder"] != nil {
				t.Fatalf("reminded twice: %v", again)
			}
			v := read()
			if mode == "legacy" {
				if v == nil || v.Total != 4 || v.Count != 0 {
					t.Fatalf("old device %+v", v)
				}
				return
			}
			if v == nil || v.Count != 3 || v.Total != 4 || len(v.Verified) != 0 || v.Items[3].Reason == "" {
				t.Fatalf("self-report %+v", v)
			}
			args["milestones"] = []store.MilestoneReport{{Number: 4, Evidence: "phone.png"}}
			if record()["reminder"] != nil || read().Count != 4 {
				t.Fatalf("supplement %+v", read())
			}
			if _, _, err := h.store.ReviseMission(ctx, mid, "核对交接", nil, []string{names[3], names[0], "新版文档", names[0]}, "owner", ""); err != nil {
				t.Fatal(err)
			}
			v = read()
			if v.Count != 2 || v.Items[0].Evidence != "phone.png" || !slices.Equal(v.Missing, []string{"3. 新版文档", "4. 能登录"}) {
				t.Fatalf("revised %+v", v)
			}
		})
	}
}

func TestMilestoneFactsAreSeparate(t *testing.T) {
	h, cmds := ownerSite(t)
	tid, mid := goalReached(t, h, cmds, sayOnWeb(viaDomain), map[string]any{"milestones": []string{"真机检查"}})
	w := webCall(t, h, "GET", "/api/v1/missions/"+string(mid), nil, viaDomain)
	var got struct {
		Standards milestoneView
		Workspace struct{ Checked []int }
		Mission   domain.Mission
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	v := got.Standards
	if v.Count != 0 || v.Total != 1 || len(v.Verified) != 1 || v.Verified[0].Branch != "main" || v.Verified[0].Live || len(got.Workspace.Checked) != 0 || got.Mission.Status != domain.MissionActive {
		t.Fatalf("branch proof cannot check a criterion: %+v", got)
	}

	// Even a locally known commit is not a live version until a board says so.
	ctx := t.Context()
	id := strings.Repeat("b", 40)
	p := store.Product{ID: "prd_test", Kind: "code", Mission: mid, Thread: tid, Title: "交接", Commit: id, State: store.ProductCommitted, Known: true, At: h.now()}
	if err := h.store.SaveProduct(ctx, p, ""); err != nil {
		t.Fatal(err)
	}
	read := func() *milestoneView {
		t.Helper()
		views, err := milestoneViews(ctx, h, []domain.MissionID{mid})
		if err != nil || views[mid] == nil {
			t.Fatalf("%+v %v", views, err)
		}
		return views[mid]
	}
	if before := read(); len(before.Verified) != 1 {
		t.Fatalf("local commit: %+v", before)
	}
	if _, err := h.store.FollowReleases(ctx, []store.Release{{Commit: id, Version: "2.1", State: releaseLive}}, h.now()); err != nil {
		t.Fatal(err)
	}
	if after := read(); after.Count != 0 || !slices.Contains(after.Verified, deliveryFact{Commit: id, Version: "2.1", Live: true}) {
		t.Fatalf("live: %+v", after)
	}
}

// What proves a criterion can be opened from it. When that is replaced, or does not go live,
// the criterion is open again, whatever the old words say.
func TestACriterionRestsOnWhatWasMade(t *testing.T) {
	h, cmds := ownerSite(t)
	ctx := t.Context()
	res := sayOnWeb(viaDomain)(t, h, "", "做两张地图")
	cmd := nextDispatch(t, cmds)
	asks(t, h, cmd, map[string]any{"action": "goal", "goal": "做两张地图", "milestones": []string{"认领", "做洱海", "写说明", "上线"}})
	mid := mustThread(t, h, res.ThreadID).MissionID
	record := func(args map[string]any) map[string]any {
		t.Helper()
		out, why := calls(t, h, cmd, protocol.ProductTool, args)
		if why != "" || out["milestone_error"] != nil {
			t.Fatalf("%v %s", out, why)
		}
		return out
	}
	page := func(title, url string, more map[string]any) map[string]any {
		p := map[string]any{"kind": "page", "title": title, "note": title + "看得到", "url": url, "state": "in_effect"}
		maps.Copy(p, more)
		return p
	}
	out := record(map[string]any{"result": map[string]any{"title": "地图", "summary": "x"}, "products": []map[string]any{
		page("任务认领", "https://example.org/issues/31", nil),
		page("洱海地图", "https://example.org/maps/", map[string]any{"for": []int{2}}),
		{"kind": "finding", "title": "制作说明", "note": "坡度按实测", "for": []int{3, 9}},
	}, "milestones": []map[string]any{
		{"number": 1, "evidence": "已认领 https://example.org/issues/31#comment-7，有回执"},
		{"number": 4, "evidence": "见 https://example.org/issues/312", "products": []string{"prd_made_up"}},
	}})
	read := func() []store.MilestoneItem {
		t.Helper()
		views, err := milestoneViews(ctx, h, []domain.MissionID{mid})
		if err != nil || views[mid] == nil {
			t.Fatalf("%+v %v", views, err)
		}
		return views[mid].Items
	}
	proof := func(item store.MilestoneItem) string {
		var names []string
		for _, p := range item.Made {
			if p.Result != out["result_id"] {
				t.Errorf("%s is not in the result: %+v", p.Title, p)
			}
			names = append(names, p.Title)
		}
		return strings.Join(names, ",")
	}
	items := read()
	for i, want := range []string{"任务认领", "洱海地图", "制作说明", ""} {
		if got := proof(items[i]); got != want || items[i].Evidence == "" || items[i].Lost {
			t.Errorf("criterion %d rests on %q: %+v", i+1, got, items[i])
		}
	}
	if items[2].Evidence != "坡度按实测" {
		t.Errorf("what was made says itself what it proves: %+v", items[2])
	}
	// The result is of the goal, and so the page of the goal finds it.
	if one, err := oneResult(ctx, h, out["result_id"].(string)); err != nil || one.Mission != mid || one.Standards == nil {
		t.Fatalf("%+v %v", one, err)
	}

	// Another map takes its place. Nobody has said that it proves anything.
	record(map[string]any{"result": map[string]any{"title": "地图", "summary": "x"}, "products": []map[string]any{
		page("洱海新地图", "https://example.org/maps-2/", map[string]any{"replaces": "洱海地图"}),
	}})
	if items = read(); items[1].Evidence != "" || !items[1].Lost || proof(items[1]) != "洱海地图" || items[0].Evidence == "" {
		t.Fatalf("a replaced product proves nothing: %+v", items[1])
	}
	record(map[string]any{"result": map[string]any{"title": "地图", "summary": "x"}, "products": []map[string]any{
		page("洱海新地图", "https://example.org/maps-2/", map[string]any{"for": []int{2}}),
	}})
	if items = read(); items[1].Lost || items[1].Evidence == "" || proof(items[1]) != "洱海新地图" {
		t.Fatalf("the new one does: %+v", items[1])
	}
}

// What was made for a goal is one matter on the desk. Under the next goal the same name is
// another result, and the old one stays where it was.
func TestResultsBelongToOneGoal(t *testing.T) {
	h, cmds := ownerSite(t)
	ctx := t.Context()
	res := sayOnWeb(viaDomain)(t, h, "", "整理两份清单")
	cmd := nextDispatch(t, cmds)
	record := func(title string) string {
		t.Helper()
		out, why := calls(t, h, cmd, protocol.ProductTool, map[string]any{"result": map[string]any{"title": title, "summary": title}, "products": []map[string]any{{"kind": "finding", "title": title + "的结论", "note": "x"}}})
		if why != "" {
			t.Fatal(why)
		}
		return out["result_id"].(string)
	}
	before := record("动手之前")
	asks(t, h, cmd, map[string]any{"action": "goal", "goal": "整理两份清单"})
	first := mustThread(t, h, res.ThreadID).MissionID
	one, two := record("甲清单"), record("乙清单")
	of := func(id string) domain.MissionID {
		t.Helper()
		list, err := h.store.Results(ctx, id)
		if err != nil || len(list) != 1 {
			t.Fatalf("%+v %v", list, err)
		}
		return list[0].Mission
	}
	if of(before) != "" || of(one) != first || of(two) != first || one == two {
		t.Fatalf("%q %q %q", of(before), of(one), of(two))
	}
	list, err := h.store.DeskResults(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	folded := ofOneGoal(list, map[domain.MissionID]string{first: "整理两份清单"})
	if len(list) != 3 || len(folded) != 2 || folded[0].ID != two || folded[0].Title != "整理两份清单" || len(folded[0].Products) != 2 || folded[1].ID != before {
		t.Fatalf("%d records, %+v", len(list), folded)
	}
	if err := h.store.UpdateMissionStatus(ctx, first, domain.MissionCompleted); err != nil {
		t.Fatal(err)
	}
	m, _, err := h.store.CreateMission(ctx, domain.Mission{AgentID: mustThread(t, h, res.ThreadID).AgentID, Title: "清单排成一页"}, "清单排成一页", nil, nil, theOwner)
	if err != nil {
		t.Fatal(err)
	}
	second := m.ID
	if err := h.store.LinkRunningTurn(ctx, second, res.ThreadID, "", ""); err != nil {
		t.Fatal(err)
	}
	if next := record("甲清单"); next == one || of(next) != second || of(one) != first {
		t.Fatalf("%s is of %q, %s of %q", next, of(next), one, of(one))
	}
	if again := record("动手之前"); again != before || of(before) != second {
		t.Fatalf("one without a goal goes on: %s %q", again, of(before))
	}
}
