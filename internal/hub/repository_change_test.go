package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestRepositoryIsChangedOnItsDevice(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	const id = domain.NodeID("studio")
	url, token := addDevice(t, h, id)
	heard, _ := oldDevice(t, url, string(id), token, map[string]string{
		protocol.MethodRepositoryChange: `{"Path":"/work/new","Main":"/work/new","Branch":"main","Changed":2}`,
	})
	at := func(path, main string) protocol.RepositoryIdentity {
		return protocol.RepositoryIdentity{Path: path, Main: main, Branch: "main", Sessions: 3}
	}
	seen := at("/work/seen", "/work/seen")
	seen.DiscoveryOnly = true
	list := repositoryState{Nodes: []repositoryNode{
		{Node: id, Data: protocol.RepositoryInventory{Copies: []protocol.RepositoryIdentity{at("/work/app", "/work/app"), at("/work/app/trees/a", "/work/app"), at("/wt/b", "/work/app"), at("/work/used", "/work/used"), seen}}},
		{Node: "other", Data: protocol.RepositoryInventory{Copies: []protocol.RepositoryIdentity{at("/work/app", "/work/app")}}},
	}}
	if err := h.saveRepoState(ctx, &list); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.SaveProject(ctx, store.Project{Name: "商城", Folders: []store.ProjectFolder{{NodeID: id, Path: "/work/used/web"}}}); err != nil {
		t.Fatal(err)
	}
	change := func(do, path string, edit func(*http.Request)) (int, string) {
		t.Helper()
		w := webCall(t, h, http.MethodPost, "/api/v1/projects/map/change", map[string]any{"Node": id, "Do": do, "Path": path, "To": "/work/new", "Seen": "x"}, edit)
		return w.Code, w.Body.String()
	}
	for _, refused := range []struct{ do, path, why string }{
		{protocol.RepositoryDelete, "/etc", "清单里没有"},
		{protocol.RepositoryDelete, "/work/seen", "清单里没有"},
		{protocol.RepositoryDelete, "/work/used", "「商城」"},
		{protocol.RepositoryMove, "/work/used", "「商城」"},
	} {
		if code, text := change(refused.do, refused.path, nil); code != http.StatusConflict || !strings.Contains(text, refused.why) {
			t.Fatal(refused, code, text)
		}
	}
	if code, _ := change(protocol.RepositoryDelete, "/work/app", func(r *http.Request) { r.Header.Set("Origin", "https://elsewhere.example") }); code != http.StatusForbidden {
		t.Fatal("another site got through", code)
	}
	if n := len(heard()); n != 0 {
		t.Fatal("the device was asked all the same", n)
	}

	code, text := change(protocol.RepositoryLook, "/work/used", nil)
	var looked struct {
		Standing protocol.RepositoryStanding
		Use      repositoryUse
	}
	if json.Unmarshal([]byte(text), &looked) != nil || code != http.StatusOK || looked.Standing.Changed != 2 || len(looked.Use.Projects) != 1 || looked.Use.Busy {
		t.Fatal(code, text)
	}

	paths := func() string {
		t.Helper()
		s, err := h.repoState(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, c := range s.Nodes[0].Data.Copies {
			out = append(out, c.Path+"<"+c.Main)
		}
		if len(s.Nodes[1].Data.Copies) != 1 {
			t.Fatal("the other device lost its copy")
		}
		return strings.Join(out, " ")
	}
	if code, text = change(protocol.RepositoryMove, "/work/app", nil); code != http.StatusOK {
		t.Fatal(code, text)
	}
	if got := paths(); got != "/work/new</work/new /work/new/trees/a</work/new /wt/b</work/new /work/used</work/used /work/seen</work/seen" {
		t.Fatal(got)
	}
	if code, text = change(protocol.RepositoryDelete, "/work/new", nil); code != http.StatusOK {
		t.Fatal(code, text)
	}
	if got := paths(); got != "/wt/b</work/new /work/used</work/used /work/seen</work/seen" {
		t.Fatal(got)
	}
}

// He picked some to delete and went on to another page.
func TestPickedDirectoriesAreRemovedWithoutThePage(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	const id = domain.NodeID("studio")
	url, token := addDevice(t, h, id)
	heard, _ := oldDevice(t, url, string(id), token, map[string]string{
		protocol.MethodRepositoryChange: `{"Path":"/wt/a","Main":"/work/app","Trash":"/trash/a","Kept":"kept/a"}`,
	})
	at := func(path string) protocol.RepositoryIdentity {
		return protocol.RepositoryIdentity{Path: path, Main: "/work/app"}
	}
	list := repositoryState{Nodes: []repositoryNode{{Node: id, Data: protocol.RepositoryInventory{Copies: []protocol.RepositoryIdentity{at("/work/app"), at("/wt/a"), at("/wt/used"), at("/wt/b")}}}}}
	if err := h.saveRepoState(ctx, &list); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.SaveProject(ctx, store.Project{Name: "商城", Folders: []store.ProjectFolder{{NodeID: id, Path: "/wt/used"}}}); err != nil {
		t.Fatal(err)
	}
	type answer struct {
		Removals []repositoryRemoval
		Groups   []repoGroup
	}
	post := func(body map[string]any, edit func(*http.Request)) (int, answer) {
		t.Helper()
		w := webCall(t, h, http.MethodPost, "/api/v1/projects/map/remove", body, edit)
		var got answer
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		return w.Code, got
	}
	var items []map[string]any
	for _, path := range []string{"/wt/a", "/wt/used", "/wt/b", "/wt/a"} {
		items = append(items, map[string]any{"Node": id, "Path": path, "Seen": "x"})
	}
	if code, _ := post(map[string]any{"Items": items}, func(r *http.Request) { r.Header.Set("Origin", "https://elsewhere.example") }); code != http.StatusForbidden {
		t.Fatal("another site got through", code)
	}
	if code, _ := post(map[string]any{}, nil); code != http.StatusBadRequest {
		t.Fatal(code)
	}

	// A scan is still on, so they wait for it, and he has his answer all the same.
	h.removals.turn.Lock()
	code, got := post(map[string]any{"Items": items}, func(r *http.Request) {
		ctx, leave := context.WithCancel(r.Context())
		*r = *r.WithContext(ctx)
		r.Body = leavesAfter{r.Body, leave}
	})
	if code != http.StatusOK || len(got.Removals) != 3 || got.Removals[0].State != removalWaits || len(heard()) != 0 {
		t.Fatal(code, got, len(heard()))
	}
	h.removals.turn.Unlock()
	waitForCondition(t, 10*time.Second, func() bool { return !slices.ContainsFunc(h.removals.now(), repositoryRemoval.open) }, "it never came to an end")
	done := h.removals.now()
	if len(heard()) != 2 || done[0].State != removalDone || done[0].Trash != "/trash/a" || done[0].Kept != "kept/a" || done[1].State != removalFailed || !strings.Contains(done[1].Why, "「商城」") || done[2].State != removalDone {
		t.Fatalf("%d %+v", len(heard()), done)
	}
	s, err := h.repoState(ctx)
	if err != nil || len(s.Nodes[0].Data.Copies) != 2 {
		t.Fatal(s, err)
	}
	if code, got = post(map[string]any{"SeenFailed": true}, nil); code != http.StatusOK || len(got.Removals) != 2 {
		t.Fatal(code, got)
	}
}
