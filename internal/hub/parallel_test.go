package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func independentChecks() map[string]any {
	return map[string]any{"action": "parallel", "parts": []parallelQuestion{
		{"交付时间", "核对 A 方案承诺的时间"}, {"采购预算", "核对 B 方案的费用"},
	}}
}

func startChecks(t *testing.T) (*Hub, *stopDevice, protocol.DispatchCommandParams, workFlow) {
	t.Helper()
	h, mac := ownerDesk(t)
	res := chat(t, h, "比较两个独立方案，最后给我建议", map[string]string{"node": "mac", "harness": "cc"})
	first := mac.dispatched(1)
	mac.works(first, "owner")
	if first.PermissionMode != domain.PermBypass {
		t.Fatalf("expected full owner turn, got %s", first.PermissionMode)
	}
	if _, why := calls(t, h, first, ownerRequestTool, map[string]any{"action": "parallel", "parts": []parallelQuestion{{"同题", "一样"}, {"重复", "一样"}}}); why == "" {
		t.Fatal("accepted duplicate work")
	}
	asks(t, h, first, independentChecks())
	if again := asks(t, h, first, independentChecks()); again["repeated"] != true {
		t.Fatal("duplicate plan created")
	}
	j, err := activeParallel(t.Context(), h, res.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Flow.Root != res.ThreadID || j.Flow.State != "planned" || len(j.Flow.Parts) != 2 {
		t.Fatalf("%+v", j.Flow)
	}
	return h, mac, first, j.Flow
}

func getFlows(t *testing.T, h *Hub, id domain.ThreadID) []workFlow {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/threads/"+string(id), nil, viaLocal)
	var data struct {
		Flows []workFlow `json:"flows"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil {
		t.Fatalf("thread %d", w.Code)
	}
	return data.Flows
}
func TestAgentPlansParallelWork(t *testing.T) {
	h, mac, first, f := startChecks(t)
	advanceParallel(t.Context(), h)
	mac.noMore(1)
	mac.answers(first, "我会分别核对时间和费用。")
	defer func() {
		if t.Failed() {
			t.Logf("flow: %+v", getFlows(t, h, f.Root))
		}
	}()
	a, b := mac.dispatched(2), mac.dispatched(3)
	if a.ThreadID == b.ThreadID || a.ThreadID == f.Root || b.ThreadID == f.Root || a.PermissionMode != domain.PermPlan || b.PermissionMode != domain.PermPlan {
		t.Fatal("not independent read-only turns")
	}
	if !strings.Contains(a.UserPrompt, "A 方案") || !strings.Contains(b.UserPrompt, "B 方案") {
		t.Fatal("lost questions")
	}
	mac.works(a, "read-a")
	mac.works(b, "read-b")
	if _, why := calls(t, h, a, ownerRequestTool, independentChecks()); why == "" {
		t.Fatal("subdivision from a child")
	}
	mac.answers(b, "采购总计 123 元")
	advanceParallel(t.Context(), h)
	mac.noMore(3)
	if g := getFlows(t, h, b.ThreadID); len(g) != 1 || g[0].Root != f.Root {
		t.Fatalf("missing child link: %+v", g)
	}
	mac.answers(a, "周三送达")
	finish := mac.dispatched(4)
	if finish.ThreadID != f.Root || finish.PermissionMode != domain.PermPlan || !strings.Contains(finish.UserPrompt, "123 元") || !strings.Contains(finish.UserPrompt, "周三送达") {
		t.Fatalf("wrong join: %s %s %s", finish.ThreadID, finish.PermissionMode, finish.UserPrompt)
	}
	mac.works(finish, "merged")
	mac.answers(finish, "建议周三收货，费用在预算内。")
	waitForCondition(t, 5*time.Second, func() bool {
		advanceParallel(t.Context(), h)
		g := getFlows(t, h, f.Root)
		return len(g) == 1 && g[0].State == "done" && g[0].Reply != "" && g[0].Parts[0].Reply != ""
	}, "final reply")
	if kept, err := keptTier(t.Context(), h, f.Root); err != nil || kept != domain.PermBypass {
		t.Fatalf("parent setting changed %s %v", kept, err)
	}
	for range 3 {
		advanceParallel(t.Context(), h)
	}
	mac.noMore(4)
}
func TestParallelStopIsScoped(t *testing.T) {
	h, mac, first, f := startChecks(t)
	url := "/api/v1/threads/" + string(f.Root) + "/interrupt?flow="
	for _, q := range []string{"", f.ID + "&flow=other", f.ID + "&continuation=x"} {
		if w := webCall(t, h, "POST", url+q, nil, viaLocal); w.Code != 400 {
			t.Fatalf("invalid stop %d", w.Code)
		}
	}
	if w := webCall(t, h, "POST", url+"wrong", nil, viaLocal); w.Code != 409 {
		t.Fatalf("stale stop %d", w.Code)
	}
	if w := webCall(t, h, "POST", url+f.ID, nil, viaLocal); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	mac.answers(first, "已收到")
	advanceParallel(t.Context(), h)
	mac.noMore(1)
	waitForCondition(t, 3*time.Second, func() bool {
		advanceParallel(t.Context(), h)
		g := getFlows(t, h, f.Root)
		return len(g) == 1 && g[0].State == "stopped"
	}, "stop recorded")
}

func TestParallelRecallCancelsPendingWork(t *testing.T) {
	h, mac, first, f := startChecks(t)
	j, err := activeParallel(t.Context(), h, f.Root)
	if err != nil {
		t.Fatal(err)
	}
	mac.answers(first, "分成两项查。")
	a, b := mac.dispatched(2), mac.dispatched(3)
	if err = guardParallel(t.Context(), h, a); err != nil {
		t.Fatal(err)
	}
	_, err = h.store.Writer().ExecContext(t.Context(), "UPDATE messages SET recalled=1, content='' WHERE id=?", j.Word)
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []protocol.DispatchCommandParams{a, b} {
		if guardParallel(t.Context(), h, cmd) == nil {
			t.Fatal("would send a recalled task")
		}
	}
	for _, id := range []domain.ThreadID{f.Root, a.ThreadID, b.ThreadID} {
		if g := getFlows(t, h, id); len(g) != 0 {
			t.Fatalf("recalled title visible %+v", g)
		}
	}
	mac.killed(a)
	mac.killed(b)
	waitForCondition(t, 3*time.Second, func() bool {
		advanceParallel(t.Context(), h)
		_, e := activeParallel(t.Context(), h, f.Root)
		return e != nil
	}, "recalled group to close")
	mac.noMore(3)
}
func TestParallelPartialResult(t *testing.T) {
	h, mac, first, f := startChecks(t)
	mac.answers(first, "分头核查")
	a, b := mac.dispatched(2), mac.dispatched(3)
	mac.works(a, "failed")
	mac.works(b, "ok")
	mac.fails(a, domain.ErrorClass("other"), "unavailable")
	mac.answers(b, "材料只有一项")
	joined := mac.dispatched(4)
	if joined.ThreadID != f.Root || !strings.Contains(joined.UserPrompt, "材料只有一项") || !strings.Contains(joined.UserPrompt, "failed") {
		t.Fatal("join omitted the failure", joined.UserPrompt)
	}
	mac.answers(joined, "缺少第一项的依据。")
	waitForCondition(t, 5*time.Second, func() bool {
		advanceParallel(t.Context(), h)
		g := getFlows(t, h, f.Root)
		return len(g) == 1 && g[0].State == "partial" && g[0].Reply != ""
	}, "a partial report")
}
