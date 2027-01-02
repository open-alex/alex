package hub

import (
	"context"
	"encoding/json"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRepositoryMapMultipleNodes(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	s := repositoryState{}
	var folders []store.ProjectFolder
	for _, id := range []domain.NodeID{"n1", "n2"} {
		if e := h.store.UpsertNode(ctx, domain.Node{ID: id, Name: string(id), Status: domain.NodeOnline}); e != nil {
			t.Fatal(e)
		}
		c := protocol.RepositoryIdentity{Path: "/a/app", Main: "/a/app", Remote: "example.invalid/team/app"}
		local := protocol.RepositoryIdentity{Path: "/b/app", Main: "/b/app"}
		s.Nodes = append(s.Nodes, repositoryNode{Node: id, Data: protocol.RepositoryInventory{Copies: []protocol.RepositoryIdentity{c, local}}})
		folders = append(folders, store.ProjectFolder{NodeID: id, VCS: "git", Path: c.Path, GitRoot: c.Path})
	}
	groups := s.groups()
	if len(groups) != 3 {
		t.Fatal("unrelated checkouts merged")
	}
	for _, g := range groups {
		if g.Remote != "" && len(g.Locations) != 2 {
			t.Fatal("split remote")
		}
	}
	id, e := h.store.LinkRepositoryFolders(ctx, "", "product", folders)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = h.store.LinkRepositoryFolders(ctx, id, "", folders); e != nil {
		t.Fatal(e)
	}
	projects, e := h.store.ListProjects(ctx)
	if e != nil || len(projects) != 1 || len(projects[0].Folders) != 2 {
		t.Fatal("duplicate association", e)
	}
}

func TestProjectUnlinkWholeRepository(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	repo := protocol.RepositoryIdentity{Path: "/app", Main: "/app", Remote: "example.invalid/team/app"}
	id := repoIdentity("one", repo)
	inv := repositoryState{}
	for _, node := range []domain.NodeID{"one", "two", "gone"} {
		if err := h.store.UpsertNode(ctx, domain.Node{ID: node, Name: string(node)}); err != nil {
			t.Fatal(err)
		}
		inv.Nodes = append(inv.Nodes, repositoryNode{Node: node, Data: protocol.RepositoryInventory{Copies: []protocol.RepositoryIdentity{repo}}})
	}
	if err := h.saveRepoState(ctx, &inv); err != nil {
		t.Fatal(err)
	}
	// The second copy predates stored repository IDs. Only the inventory identifies it.
	folders := []store.ProjectFolder{
		{NodeID: "one", Path: "/app", GitRoot: "/app", VCS: "git", RepositoryID: id, Remote: repo.Remote},
		{NodeID: "gone", Path: "/docs"},
		{NodeID: "two", Path: "/app", GitRoot: "/app", VCS: "git"},
	}
	for _, name := range []string{"A", "B"} {
		if _, err := h.store.SaveProject(ctx, store.Project{Name: name, Folders: folders}); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.store.DeleteNode(ctx, "gone"); err != nil {
		t.Fatal(err)
	}
	list := func() []store.Project {
		t.Helper()
		projects, err := h.store.ListProjects(ctx)
		if err != nil || len(projects) != 2 {
			t.Fatal(projects, err)
		}
		return projects
	}
	before := list()
	for _, project := range before {
		policy := store.ProjectPolicy{NodeID: "one", Repository: "/app", Check: "go-test", Finish: "verify"}
		if err := h.store.SetProjectPolicy(ctx, project.ID, &policy); err != nil {
			t.Fatal(err)
		}
	}
	next := before[0]
	next.Repositories = nil
	next.Folders = next.Folders[1:2]
	save := func(p store.Project) int {
		return webCall(t, h, "POST", "/api/v1/projects", p, nil).Code
	}
	changed := next
	changed.Folders = []store.ProjectFolder{{NodeID: "one", Path: "/new"}}
	if save(changed) == 200 || save(before[0]) == 200 {
		t.Fatal("an edit or unchanged save skipped directory inspection")
	}
	if got := save(next); got != 200 {
		t.Fatalf("unlink returned %d", got)
	}
	after := list()
	if len(after[0].Repositories) != 0 || len(after[0].Folders) != 1 || after[0].Folders[0] != folders[1] || before[1].Revision != after[1].Revision {
		t.Fatalf("wrong scope after unlink: %+v", after)
	}
	hosted, err := h.store.HostedProjects(ctx)
	if err != nil || len(hosted) != 1 || hosted[0].ID != before[1].ID {
		t.Fatalf("wrong hosting scope: %+v %v", hosted, err)
	}
	stale := next
	stale.Folders = nil
	if save(stale) == 200 || list()[0].Revision != after[0].Revision {
		t.Fatal("stale unlink changed the project")
	}
}

// He scanned a new device by itself, and the repositories of all the others were gone.
func TestScanKeepsTheDevicesNotPicked(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	s := repositoryState{}
	for _, id := range []domain.NodeID{"away", "gone", "again", "new"} {
		if err := h.store.UpsertNode(ctx, domain.Node{ID: id, Name: string(id)}); err != nil {
			t.Fatal(err)
		}
		if id != "new" {
			repo := protocol.RepositoryIdentity{Path: "/app", Main: "/app"}
			s.Nodes = append(s.Nodes, repositoryNode{Node: id, Name: string(id), Data: protocol.RepositoryInventory{Roots: 1, Copies: []protocol.RepositoryIdentity{repo}}})
		}
	}
	if err := h.store.DeleteNode(ctx, "gone"); err != nil {
		t.Fatal(err)
	}
	got, err := h.discover(ctx, s, []domain.NodeID{"new", "again"}, false)
	if err != nil || len(got.Nodes) != 3 {
		t.Fatal(got.Nodes, err)
	}
	for i, want := range []domain.NodeID{"away", "again", "new"} {
		row := got.Nodes[i]
		if row.Node != want || (len(row.Data.Copies) == 1) != (want != "new") || (row.Data.Problem == "") != (want == "away") {
			t.Errorf("%s: %+v", want, row)
		}
	}
}

// His phone was put away while the devices were looked through, and nothing was kept.
func TestScanOutlivesThePage(t *testing.T) {
	h := newTestHub(t)
	url, token := addDevice(t, h, "studio")
	oldDevice(t, url, "studio", token, map[string]string{
		protocol.MethodRepositoryMap: `{"Roots":1,"Copies":[{"Path":"/work/app","Main":"/work/app"}]}`,
	})
	scan := map[string]any{"Action": "scan", "Nodes": []string{"studio"}}
	h.scanning.Store(true)
	if w := webCall(t, h, http.MethodPost, "/api/v1/projects/map", scan, nil); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "正在扫描") {
		t.Fatal(w.Code, w.Body)
	}
	h.scanning.Store(false)
	s, err := h.scanForHim(t.Context(), repositoryState{}, mapRequest{Nodes: []domain.NodeID{"studio"}})
	if err != nil || h.scanning.Load() {
		t.Fatal(s, err)
	}
	scan["Revision"] = s.Revision
	webCall(t, h, http.MethodPost, "/api/v1/projects/map", scan, func(r *http.Request) {
		ctx, leave := context.WithCancel(r.Context())
		*r = *r.WithContext(ctx)
		r.Body = leavesAfter{r.Body, leave}
	})
	got, err := h.repoState(t.Context())
	if err != nil || got.Revision != s.Revision+1 || len(got.Nodes) != 1 || len(got.Nodes[0].Data.Copies) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
}

// The window closes at once. What the scan finds comes with the list, and so does why it found nothing.
func TestScanAnswersBeforeTheDevices(t *testing.T) {
	h := newTestHub(t)
	url, token := addDevice(t, h, "studio")
	oldDevice(t, url, "studio", token, map[string]string{
		protocol.MethodRepositoryMap: `{"Roots":1,"Copies":[{"Path":"/work/app","Main":"/work/app"}]}`,
	})
	scan := func(nodes ...string) (int, map[string]any) {
		t.Helper()
		s, err := h.repoState(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		w := webCall(t, h, http.MethodPost, "/api/v1/projects/map", map[string]any{"Action": "scan", "Later": true, "Revision": s.Revision, "Nodes": nodes}, nil)
		var got map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		return w.Code, got
	}
	h.removals.turn.Lock()
	code, got := scan("studio")
	if code != http.StatusOK || got["Scanning"] != true || got["Groups"] != nil {
		t.Fatal(code, got)
	}
	// Something else is written down before its turn comes.
	s := repositoryState{}
	if err := h.saveRepoState(t.Context(), &s); err != nil {
		t.Fatal(err)
	}
	h.removals.turn.Unlock()
	waitForCondition(t, 10*time.Second, func() bool { return !h.scanning.Load() }, "it never came to an end")
	if s, err := h.repoState(t.Context()); err != nil || s.Revision != 2 || len(s.Nodes) != 1 || len(s.Nodes[0].Data.Copies) != 1 {
		t.Fatalf("%+v %v", s, err)
	}
	if code, _ = scan(); code != http.StatusConflict || h.scanning.Load() {
		t.Fatal("no device was picked", code)
	}
	if code, _ = scan("studio", "studio"); code != http.StatusOK {
		t.Fatal(code)
	}
	waitForCondition(t, 10*time.Second, func() bool { return !h.scanning.Load() }, "it never came to an end")
	w := webCall(t, h, http.MethodGet, "/api/v1/projects/map", nil, nil)
	if !strings.Contains(w.Body.String(), `"ScanProblem":"重复选择设备"`) {
		t.Fatal(w.Body)
	}
}

// leavesAfter is a page that goes away as soon as it has said what it wants.
type leavesAfter struct {
	io.ReadCloser
	leave func()
}

func (l leavesAfter) Read(b []byte) (int, error) {
	defer l.leave()
	return l.ReadCloser.Read(b)
}
