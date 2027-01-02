package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/store"
)

func TestTheSidebarStaysAsHeArrangedIt(t *testing.T) {
	h := stagingHub(t)
	put := func(body any) (int, pageLayout) {
		w := webCall(t, h, "PUT", "/api/v1/settings/layout", body, nil)
		var l pageLayout
		_ = json.Unmarshal(w.Body.Bytes(), &l)
		return w.Code, l
	}
	if w := webCall(t, h, "GET", "/api/v1/settings/layout", nil, nil); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "{}" {
		t.Fatalf("nothing arranged yet: %d %s", w.Code, w.Body)
	}
	if code, _ := put(map[string]any{"menu": menuLayout{Order: []string{"/", "/c", "/progress"}, More: []string{"/nodes"}, Open: true}}); code != http.StatusOK {
		t.Fatal("menu refused", code)
	}
	put(map[string]any{"tree": treeLayout{By: "state", RecentFlat: true, Shut: map[string]bool{"p:prj_1": true}}})
	// Each part is sent on its own, and the others stay.
	code, l := put(map[string]any{"colors": map[string]string{"prj_1": "purple"}})
	if code != http.StatusOK || l.Menu == nil || l.Menu.Order[1] != "/c" || !l.Menu.Open || l.Tree == nil || l.Tree.By != "state" || !l.Tree.RecentFlat || !l.Tree.Shut["p:prj_1"] || l.Colors["prj_1"] != "purple" {
		t.Fatalf("lost a part: %d %+v", code, l)
	}
	put(map[string]any{"projects": []string{"prj_2", "prj_1"}})
	if code, l := put(map[string]any{"colors": map[string]string{"prj_1": "purple"}}); code != http.StatusOK || len(l.Projects) != 2 || l.Projects[0] != "prj_2" {
		t.Fatalf("lost the order of the projects: %d %+v", code, l)
	}
	put(map[string]any{"devices": []string{"nod_2", "nod_1"}})
	if code, l := put(map[string]any{"projects": []string{"prj_2", "prj_1"}}); code != http.StatusOK || len(l.Devices) != 2 || l.Devices[0] != "nod_2" {
		t.Fatalf("lost the order of the devices: %d %+v", code, l)
	}
	for _, by := range []string{"project", "folder", "device", "time", "state"} {
		if code, l := put(map[string]any{"tree": treeLayout{By: by}}); code != http.StatusOK || l.Tree.By != by {
			t.Errorf("by %s: %d %+v", by, code, l.Tree)
		}
	}
	for _, bad := range []any{
		map[string]any{"colors": map[string]string{"prj_1": "url(x)"}},
		map[string]any{"tree": map[string]any{"by": "mood"}},
		map[string]any{"menu": menuLayout{Order: make([]string, maxLayoutItems+1)}},
		map[string]any{"projects": make([]string, maxLayoutItems+1)},
		map[string]any{"devices": make([]string, maxLayoutItems+1)},
		"not a layout",
	} {
		if code, _ := put(bad); code != http.StatusBadRequest {
			t.Errorf("%v: %d, want it refused", bad, code)
		}
	}
	var again pageLayout
	_ = json.Unmarshal(webCall(t, h, "GET", "/api/v1/settings/layout", nil, nil).Body.Bytes(), &again)
	if again.Colors["prj_1"] != "purple" || len(again.Menu.Order) != 3 {
		t.Fatalf("a refused one changed it: %+v", again)
	}
	// What cannot be read is no reason to have no sidebar.
	if err := h.store.SetSystemState(t.Context(), layoutKey, "{"); err != nil {
		t.Fatal(err)
	}
	if code, l := put(map[string]any{"colors": map[string]string{"prj_2": "none"}}); code != http.StatusOK || l.Colors["prj_2"] != "none" {
		t.Fatalf("after a broken one: %d %+v", code, l)
	}
}

func TestConversationsSayWhichProjectTheyAreIn(t *testing.T) {
	h := stagingHub(t)
	ctx := t.Context()
	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	chat, err := h.store.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "live", AgentID: ag.ID, PersonaID: per.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []domain.NodeID{"nod_a", "nod_b"} {
		if err := h.store.UpsertNode(ctx, domain.Node{ID: n, Name: string(n)}); err != nil {
			t.Fatal(err)
		}
	}
	save := func(name string, folders ...store.ProjectFolder) string {
		id, err := h.store.SaveProject(ctx, store.Project{Name: name, Folders: folders})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	site := save("Site", store.ProjectFolder{NodeID: "nod_a", Path: "/work/site"}, store.ProjectFolder{NodeID: "nod_b", Path: "/srv/site"})
	docs := save("Docs", store.ProjectFolder{NodeID: "nod_a", Path: "/work/site/docs"})
	begin := func(node domain.NodeID, dir string) domain.ThreadID {
		th, err := h.store.CreateThread(ctx, domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, Title: dir}, store.ByOwner)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.store.CreateSession(ctx, domain.Session{ThreadID: th.ID, NodeID: node, Harness: domain.HarnessFake, CWD: dir, Status: domain.SessionRunning}); err != nil {
			t.Fatal(err)
		}
		return th.ID
	}
	want := map[domain.ThreadID]string{
		begin("nod_a", "/work/site/src"):       site,
		begin("nod_b", "/srv/site"):            site,
		begin("nod_a", "/work/site/docs/plan"): docs, // the deepest folder it is in
		begin("nod_b", "/work/site"):           "",   // the same path on another device is another place
		begin("nod_a", "/work/site-old"):       "",
	}
	var page struct {
		Threads []threadListItem `json:"threads"`
	}
	if err := json.Unmarshal(webCall(t, h, "GET", "/api/v1/threads?limit=50", nil, nil).Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, it := range page.Threads {
		id, ok := want[it.ID]
		if !ok {
			continue
		}
		seen++
		if got := it.Project; id == "" && got != nil || id != "" && (got == nil || got.ID != id) {
			t.Errorf("%s is in %+v, want %q", it.LatestSession.CWD, got, id)
		}
	}
	if seen != len(want) {
		t.Fatalf("listed %d of %d", seen, len(want))
	}
}

// There is a page for messages once something is attached that they come from,
// and he cannot put it there or away by what he stores.
func TestMessagesAreInTheMenuOnceTheyComeFromSomewhere(t *testing.T) {
	h := stagingHub(t)
	if h.vault == nil {
		h.vault, _ = store.NewVault(h.store, make([]byte, 32))
	}
	there := func(method string, body any) bool {
		t.Helper()
		var l struct{ Messages bool }
		w := webCall(t, h, method, "/api/v1/settings/layout", body, nil)
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &l) != nil {
			t.Fatal(w.Code, w.Body)
		}
		return l.Messages
	}
	if there("GET", nil) || there("PUT", map[string]any{"messages": true}) || there("GET", nil) {
		t.Fatal("a page for messages that come from nowhere")
	}
	for i, live := range []bool{false, true} { // what was only archived from a gateway is not sorted
		s := store.PersonalSource{ID: string(rune('a' + i)), Epoch: "e", Days: 7, Binding: larkarchive.Binding{Pin: "p", Provider: "larkagentx", Account: string(rune('a' + i)), LiveOnly: live}}
		if err := h.vault.SavePersonal(t.Context(), s, nil, h.now()); err != nil {
			t.Fatal(err)
		}
		if there("GET", nil) != live || there("PUT", map[string]any{"projects": []string{"p"}}) != live {
			t.Fatal("live", live)
		}
	}
}
