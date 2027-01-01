package hub

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func historyFor(t *testing.T, h *Hub, repository string, entries ...map[string]any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(h.cfg.HomeDir, publishingDir, "history"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeBoard(t, h, "history/site", repository, entries...)
}

func TestReleaseHistoryScope(t *testing.T) {
	h, _ := newerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	const repo = "example.org/team/site"
	change, batch := strings.Repeat("a", 40), strings.Repeat("b", 40)
	receipt := map[string]any{"commit": batch, "state": "live", "version": "1.2", "includes": []string{change}}
	historyFor(t, h, repo, receipt)
	if len(readBoards(h.cfg.HomeDir)) != 0 {
		t.Fatal("history alone created a board")
	}
	if _, ok := readBoard(h.cfg.HomeDir, "history/site"); ok {
		t.Fatal("history became a wait target")
	}
	for _, remote := range []string{"", repo + "-mirror", repo} {
		writeBoard(t, h, "site", remote, map[string]any{"state": "queued", "commit": strings.Repeat("e", 40)})
		b, ok := readBoard(h.cfg.HomeDir, "site")
		if !ok || (len(releaseHistory(h.cfg.HomeDir, b)) == 1) != (remote == repo) {
			t.Fatalf("unexpected match for %q", remote)
		}
	}
	var entries []map[string]any
	for _, bad := range []map[string]any{
		{"state": "failed"}, {"state": "queued"}, {"state": "checking"}, {"state": "held"},
		{"commit": batch[:9]}, {"commit": "bad"}, {"version": " "}, {"includes": []string{change[:7]}},
	} {
		for k, v := range receipt {
			if _, exists := bad[k]; !exists {
				bad[k] = v
			}
		}
		entries = append(entries, bad)
	}
	// History is not cut off at the queue's display limit.
	for len(entries) <= publishingItems {
		entries = append(entries, entries[0])
	}
	historyFor(t, h, repo+".git", append(entries, receipt)...)
	b, _ := readBoard(h.cfg.HomeDir, "site")
	if got := releaseHistory(h.cfg.HomeDir, b); len(got) != 1 || got[0].Commit != batch {
		t.Fatalf("unexpected receipts: %+v", got)
	}
	if _, ok := b.find(change); ok || latestLive(b).Commit != "" {
		t.Fatal("history changed the queue")
	}
	w := webCall(t, h, "GET", "/api/v1/publishing", nil, viaDomain)
	if w.Code != 200 || strings.Contains(w.Body.String(), batch) || strings.Contains(w.Body.String(), change) {
		t.Fatalf("history appeared in the publishing list: %d %s", w.Code, w.Body)
	}
}

func TestReleaseHistoryBackfill(t *testing.T) {
	h, mac := newerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	const repo = "example.org/team/site"
	res := chat(t, h, "看一下之前的版本", map[string]string{"harness": "cc", "cwd": "/work/site"})
	when := time.Now().UTC().Add(-time.Hour)
	result, err := h.store.ResultFor(ctx, store.NamedResult{Title: "排版"}, res.ThreadID, "", "", when)
	if err != nil {
		t.Fatal(err)
	}
	other := "/work/other"
	inventory, _ := json.Marshal(repositoryState{Nodes: []repositoryNode{{Node: mac.id, Data: protocol.RepositoryInventory{
		Copies: []protocol.RepositoryIdentity{{Path: other, Main: "/work/other-main", Remote: "example.org/team/other"}},
	}}}})
	if err := h.store.SetSystemState(ctx, mapKey, string(inventory)); err != nil {
		t.Fatal(err)
	}

	original, batch := strings.Repeat("a", 40), strings.Repeat("b", 40)
	var includes []string
	type example struct{ id, commit, state, want, version, dir string }
	cases := []example{
		{"missing-checkout", original, "committed", "live", "1.2", ""},
		{"short", original[:9], "committed", "committed", "", ""},
		{"other", strings.Repeat("c", 40), "committed", "committed", "", other},
		{"prior", strings.Repeat("d", 40), "live", "live", "1.1", ""},
		{"replaced", strings.Repeat("e", 40), "replaced", "replaced", "", ""},
		{"dropped", strings.Repeat("f", 40), "dropped", "dropped", "", ""},
		{"failed", strings.Repeat("7", 64), "failed", "live", "1.2", ""},
		{"held", strings.Repeat("6", 40), "held", "live", "1.2", ""},
		{"current", strings.Repeat("5", 40), "queued", "live", "2.0", ""},
		{"current-short", strings.Repeat("5", 10), "committed", "committed", "", ""},
		{"tip", batch, "committed", "committed", "", ""},
	}
	for _, c := range cases {
		p := store.Product{ID: c.id, Thread: res.ThreadID, Title: c.id, Result: result, Commit: c.commit, State: c.state, Kind: "code", At: when}
		if c.dir != "" {
			p.Node, p.Repo = mac.id, c.dir
		}
		if c.state == "live" {
			p.Known, p.Version = true, c.version
		}
		if err := h.store.SaveProduct(ctx, p, ""); err != nil {
			t.Fatal(err)
		}
		if c.commit != batch {
			includes = append(includes, strings.ToUpper(c.commit))
		}
	}
	closed := store.ResultDone
	if err := h.store.ChangeResult(ctx, result, nil, &closed, when); err != nil {
		t.Fatal(err)
	}
	writeBoard(t, h, "site", repo, map[string]any{"commit": strings.Repeat("4", 40), "state": "live", "version": "2.0", "includes": []string{strings.Repeat("5", 40)}})
	historyFor(t, h, repo, map[string]any{"commit": batch, "state": "live", "version": "1.2", "includes": append(includes, original)}, map[string]any{"commit": batch, "state": "live", "version": "1.0", "includes": includes})
	followReleases(ctx, h)
	if moved, err := followBoards(ctx, h, readBoards(h.cfg.HomeDir)); err != nil || len(moved) != 0 {
		t.Fatalf("replaying receipts changed products %v %v", moved, err)
	}
	for _, c := range cases {
		p, err := h.store.GetProduct(ctx, c.id)
		if err != nil || p.State != c.want || p.Commit != c.commit || p.Version != c.version || !p.Changed.Equal(when) || (p.State == "live" && !p.Known) {
			t.Errorf("%s: %+v %v", c.id, p, err)
		}
	}
	if got, err := h.store.Results(ctx, result); err != nil || len(got) != 1 || got[0].Closed != closed || !got[0].Changed.Equal(when) {
		t.Fatalf("changed manual decision or order: %+v %v", got, err)
	}
}

func TestReleaseHistoryWatch(t *testing.T) {
	h, mac := newerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	res := chat(t, h, "核实上线版本", map[string]string{"harness": "cc", "cwd": "/work/site"})
	const repo = "example.org/team/site"
	writeBoard(t, h, "site", repo)
	first, second, third := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	record := func(id string) {
		t.Helper()
		if err := h.store.WaitedCommit(ctx, store.Product{ID: id, Thread: res.ThreadID, Commit: id, Title: id, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	record(first)
	record(second)
	history := func(ids ...string) {
		t.Helper()
		historyFor(t, h, repo, map[string]any{"commit": strings.Repeat("d", 40), "state": "live", "version": "2.0", "includes": ids})
	}
	history(first)
	go watchPublishing(ctx, h, nil)
	seen := func(id string) {
		t.Helper()
		waitForCondition(t, 3*publishingLook, func() bool {
			p, err := h.store.GetProduct(ctx, id)
			return err == nil && p.State == "live"
		}, "release receipt")
	}
	seen(first)
	history(first, second, third)
	seen(second)
	waitsForCommit(ctx, h, "", res.ThreadID, waitRequest{Kind: "git", Commit: third, Node: mac.id})
	if products, err := h.store.ProductsIn(ctx, res.ThreadID); err != nil || len(products) != 3 || products[0].State != "live" || products[0].Commit != third {
		t.Fatalf("registration missed history: %+v %v", products, err)
	}
}

func TestDirectReleaseScope(t *testing.T) {
	h, mac := newerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	const repo = "example.org/team/site"
	const dir = "/work/site"
	res := chat(t, h, "核实这次提交", map[string]string{"harness": "cc", "cwd": dir})
	inventory, _ := json.Marshal(repositoryState{Nodes: []repositoryNode{{Node: mac.id, Data: protocol.RepositoryInventory{
		Copies: []protocol.RepositoryIdentity{{Path: dir, Remote: repo}},
	}}}})
	if err := h.store.SetSystemState(ctx, mapKey, string(inventory)); err != nil {
		t.Fatal(err)
	}
	commit := strings.Repeat("a", 40)
	p := store.Product{ID: "original", Thread: res.ThreadID, Title: "原提交", Commit: commit, State: "committed", Kind: "code", At: time.Now(), Node: mac.id, Repo: dir}
	if err := h.store.SaveProduct(ctx, p, ""); err != nil {
		t.Fatal(err)
	}
	receipt := func(id, version string) map[string]any {
		return map[string]any{"commit": id, "version": version, "state": "live"}
	}
	// A differently named project uses the same commit. The correct project
	// only has a short ID and a SHA-256 with the same first 40 digits.
	writeBoard(t, h, "other", "example.org/team/other", receipt(commit, "other"))
	short := receipt(commit[:9], "short")
	short["includes"] = []string{commit}
	writeBoard(t, h, "site", repo, short, receipt(commit+strings.Repeat("b", 24), "long"))
	followReleases(ctx, h)
	if got, err := h.store.GetProduct(ctx, p.ID); err != nil || got.State != "committed" || got.Version != "" {
		t.Fatalf("a different release vouched for the original: %+v %v", got, err)
	}
	b, _ := readBoard(h.cfg.HomeDir, "site")
	if _, ok := b.find(commit); ok {
		t.Fatal("mistook a SHA-256 for the requested SHA-1")
	}
	mac.answer = func(msg protocol.WireMessage) any {
		if msg.Method == protocol.MethodProjectProbe {
			t.Error("batch probe used a short commit")
			return protocol.ProbeResult{Ready: true}
		}
		return nil
	}
	if err := checkBatch(ctx, h, b, nil); err != nil {
		t.Fatal(err)
	}
	writeBoard(t, h, "site", repo, receipt(commit, "right"))
	followReleases(ctx, h)
	if got, err := h.store.GetProduct(ctx, p.ID); err != nil || !got.Known || got.State != "live" || got.Version != "right" {
		t.Fatalf("missed exact evidence for this checkout: %+v %v", got, err)
	}
	p.ID, p.Title, p.Commit = "short", "等待", strings.Repeat("b", 9)
	if err := h.store.SaveProduct(ctx, p, ""); err != nil {
		t.Fatal(err)
	}
	b, _ = readBoard(h.cfg.HomeDir, "site")
	if err := checkBatch(ctx, h, b, nil); err != nil {
		t.Fatal(err)
	}
}

func TestShortWaitDoesNotProveAnExpandedCommit(t *testing.T) {
	h, mac := newerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	res := chat(t, h, "等提交发布", map[string]string{"harness": "cc", "cwd": "/work/site"})
	short := strings.Repeat("b", 9)
	one, two := short+strings.Repeat("a", 31), short+strings.Repeat("c", 31)
	board := func(commit string) {
		writeBoard(t, h, "site", "", map[string]any{"commit": commit, "state": "live", "version": "1.0"})
	}
	board(one)
	waitsForCommit(ctx, h, "", res.ThreadID, waitRequest{Kind: waitRelease, Commit: short})
	if got, err := h.store.ProductsIn(ctx, res.ThreadID); err != nil || len(got) != 1 || got[0].Commit != short || got[0].State != "live" {
		t.Fatalf("short wait: %+v %v", got, err)
	}
	p := store.Product{ID: "full", Thread: res.ThreadID, Title: "新证据", Commit: two, Kind: "code", State: "committed", Known: true, At: time.Now(), Node: mac.id, Repo: "/work/site"}
	if err := h.store.SaveProduct(ctx, p, ""); err != nil {
		t.Fatal(err)
	}
	followReleases(ctx, h)
	if got, err := h.store.ProductsIn(ctx, res.ThreadID); err != nil || len(got) != 1 || got[0].Commit != two || got[0].State != "committed" || got[0].Version != "" {
		t.Fatalf("short receipt survived expansion: %+v %v", got, err)
	}
	board(two)
	followReleases(ctx, h)
	if got, err := h.store.ProductsIn(ctx, res.ThreadID); err != nil || len(got) != 1 || got[0].State != "live" || got[0].Commit != two {
		t.Fatalf("full receipt: %+v %v", got, err)
	}
}
