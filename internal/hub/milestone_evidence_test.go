package hub

import (
	"encoding/json"
	"fmt"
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
				list, err := resultViews(ctx, h, out["result_id"].(string))
				if err != nil || len(list) != 1 || list[0].Unchecked != "无真机" {
					t.Fatalf("result %+v: %v", list, err)
				}
				return list[0].Standards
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
