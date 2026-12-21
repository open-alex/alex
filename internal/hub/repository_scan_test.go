package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/store"
)

func TestRepositoryWatchAcrossNode(t *testing.T) {
	h := newTestHub(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	token := "repo-test"
	n := domain.Node{ID: "worker", Name: "worker", AuthTokenHash: store.HashToken(token), Status: domain.NodeOffline}
	if err := h.store.UpsertNode(ctx, n); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(h.nodes.ServeWS))
	defer srv.Close()
	dir := t.TempDir()
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	grant := filepath.Join(dir, "project-roots.json")
	raw, _ := json.Marshal([]string{root})
	if e = os.WriteFile(grant, raw, 0600); e != nil {
		t.Fatal(e)
	}
	d, e := node.NewDaemon(ctx, node.DaemonConfig{NodeID: string(n.ID), NodeName: n.Name, NodeDir: dir, HubWSURL: "ws" + strings.TrimPrefix(srv.URL, "http"), BearerToken: token})
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = d.Close(context.Background()) }()
	go func() { _ = d.Run(ctx) }()
	deadline, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	if e = d.WaitConnected(deadline); e != nil {
		t.Fatal(e)
	}
	makeRepo := func(name string) {
		if err := exec.CommandContext(ctx, "git", "init", "-q", filepath.Join(root, name)).Run(); err != nil {
			t.Fatal(err)
		}
	}
	makeRepo("existing")
	const url = "/api/v1/projects/repositories"
	in := repositoryRequest{Node: n.ID, Root: root, Action: "watch"}
	if w := webCall(t, h, "POST", url, in, func(r *http.Request) { r.Header.Set("Origin", "https://another.invalid") }); w.Code != 403 {
		t.Fatal("unverified request")
	}
	if w := webCall(t, h, "POST", url, in, nil); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	makeRepo("fresh")
	h.refreshRepositories(ctx)
	if list, _ := h.store.ListProjects(ctx); len(list) != 0 {
		t.Fatal("import before interval")
	}
	start := time.Now()
	advance := func(hours int) {
		when := start.Add(time.Duration(hours) * time.Hour)
		h.SetClock(func() time.Time { return when })
		h.refreshRepositories(ctx)
	}
	advance(2)
	advance(4)
	list, err := h.store.ListProjects(ctx)
	if err != nil || len(list) != 1 || list[0].Name != "fresh" {
		t.Fatal("unexpected auto-import", list, err)
	}
	in.Action = "import"
	in.Paths = []string{filepath.Join(root, "missing")}
	if w := webCall(t, h, "POST", url, in, nil); w.Code != 409 {
		t.Fatal("missing import", w.Code)
	}
	if e = os.Remove(grant); e != nil {
		t.Fatal(e)
	}
	makeRepo("never")
	advance(6)
	watches, e := h.watches(ctx)
	if e != nil || watches[n.ID].Problem == "" {
		t.Fatal("missing revocation feedback")
	}
	in.Action = "stop"
	if w := webCall(t, h, "POST", url, in, nil); w.Code != 200 {
		t.Fatal("stop failed")
	}
	if e = os.WriteFile(grant, raw, 0600); e != nil {
		t.Fatal(e)
	}
	advance(8)
	if list, _ := h.store.ListProjects(ctx); len(list) != 1 {
		t.Fatal("import after disabling")
	}
}
