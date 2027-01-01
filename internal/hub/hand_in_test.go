package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// He says once on the page of a project what becomes of finished work. Every conversation
// there hears it once, and hears it when he changes his mind.
func TestWorkIsHandedInTheWayHeChose(t *testing.T) {
	h, mac := newerDesk(t)
	id, err := h.store.SaveProject(t.Context(), store.Project{Name: "小店", Folders: []store.ProjectFolder{{NodeID: mac.id, Path: "/work/site", VCS: "git"}}})
	if err != nil {
		t.Fatal(err)
	}
	set := func(to, how string, want int) {
		t.Helper()
		if w := webCall(t, h, "PUT", "/api/v1/projects/hand-in", map[string]string{"project_id": id, "to": to, "how": how}, viaLocal); w.Code != want {
			t.Fatalf("%s %q: %d %s", to, how, w.Code, w.Body)
		}
	}
	told := func(n int) string {
		t.Helper()
		chat(t, h, "把按钮对齐", map[string]string{"harness": "cc", "cwd": "/work/site"})
		cmd := mac.dispatched(n)
		mac.done(cmd)
		raw, _ := json.Marshal(cmd)
		return string(raw)
	}
	if got := told(1); strings.Contains(got, "交付方式") {
		t.Errorf("nothing was chosen, and yet: %s", got)
	}
	set("pr", "", 200)
	if got := told(2); !strings.Contains(got, "给项目「小店」定的") || !strings.Contains(got, "推分支并开 PR") {
		t.Errorf("a new conversation was not told: %s", got)
	}
	set("release", " ", 400)
	set("somewhere", "", 400)
	set("release", "token=sk-ant-"+"api03-abcdefghijklmnopqrstuvwxyz0123456789", 400)
	set("release", "运行 make deploy", 200)
	if got := told(3); !strings.Contains(got, "运行 make deploy") || strings.Contains(got, "推分支并开 PR") {
		t.Errorf("the way to release it is missing: %s", got)
	}
	list, err := h.store.ListProjects(t.Context())
	if err != nil || list[0].HandIn == nil || list[0].HandIn.How != "运行 make deploy" {
		t.Errorf("%+v %v", list, err)
	}
	if _, err = h.store.EditProject(t.Context(), store.Project{ID: id, Revision: list[0].Revision, Name: "新店"}); err != nil {
		t.Fatal(err)
	}
	if list, _ = h.store.ListProjects(t.Context()); list[0].HandIn == nil {
		t.Error("another name took the choice away")
	}
	set("", "", 200)
	if list, _ = h.store.ListProjects(t.Context()); list[0].HandIn != nil {
		t.Errorf("still %+v", list[0].HandIn)
	}
}

func TestTheWayToHandInIsSaidOnce(t *testing.T) {
	h := newTestHub(t)
	sess := domain.Session{ID: "ses_1", CLISessionRef: "native", Status: domain.SessionCompleted}
	hear := func(resume, his bool, text string) string {
		t.Helper()
		owner := ownerContext{}
		if his {
			owner.HandIn = &text
		}
		block, stamp := h.turnDelta(t.Context(), sess, resume, owner, domain.WorkingStateLedger{}, "")
		if stamp != "" {
			if err := h.store.SetSystemState(t.Context(), contextKey(sess), stamp); err != nil {
				t.Fatal(err)
			}
		}
		return block
	}
	for i, step := range []struct {
		resume, his bool
		text, want  string
	}{
		{false, true, "", ""},
		{true, true, "开 PR", "开 PR"},
		{true, true, "开 PR", ""},
		{true, false, "", ""}, // somebody else speaks, which changes nothing
		{true, true, "开 PR", ""},
		{true, true, "", "不再适用"},
		{true, true, "", ""},
	} {
		if got := hear(step.resume, step.his, step.text); step.want == "" && got != "" || !strings.Contains(got, step.want) {
			t.Errorf("step %d: %q, want %q", i, got, step.want)
		}
	}
}

// What was only on the device is asked about again: he may have pushed it himself.
func TestACommitThatWasPushedLater(t *testing.T) {
	const full = "32f450b17006bc467928f0f24762baffcd38b4b2"
	h, mac := newerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	here := true
	mac.answer = func(msg protocol.WireMessage) any {
		if msg.Method == protocol.MethodCommitFacts {
			return protocol.CommitFacts{Repository: "/work/site", Commit: full, Count: 1, Unpushed: here}
		}
		return nil
	}
	res := chat(t, h, "把按钮对齐", map[string]string{"harness": "cc", "cwd": "/work/site"})
	record := func() {
		if _, refused := calls(t, h, mac.dispatched(1), protocol.ProductTool, map[string]any{"products": []any{map[string]any{"kind": "code", "title": "按钮对齐", "note": "不再错开", "commit": full[:9]}}}); refused != "" {
			t.Fatal(refused)
		}
	}
	unpushed := func() bool {
		list, err := h.store.ProductsIn(t.Context(), res.ThreadID)
		if err != nil || len(list) != 1 {
			t.Fatalf("%+v %v", list, err)
		}
		return list[0].Unpushed
	}
	record()
	if !unpushed() {
		t.Error("it is not said that the commit is only on the device")
	}
	lookForPushed(t.Context(), h)
	if !unpushed() {
		t.Error("it counts as pushed, and nobody pushed it")
	}
	here = false
	lookForPushed(t.Context(), h)
	if unpushed() {
		t.Error("it was pushed, and the page does not know")
	}
	if list, err := h.store.UnpushedProducts(t.Context(), time.Time{}); err != nil || len(list) != 0 {
		t.Errorf("still asked about: %+v %v", list, err)
	}
}
