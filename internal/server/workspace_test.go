package server_test

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/driver"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/vault"
)

type reportDriver struct{ *driver.MockDriver }

func (d reportDriver) Start(ctx context.Context, spec driver.RunSpec) (driver.Handle, error) {
	root, err := os.OpenRoot(spec.Workdir)
	if err != nil {
		return nil, err
	}
	defer root.Close() // temporary fixture directory
	files := map[string]string{"report.md": "# 搜索回归报告\n\n12 项回归均通过，弱网仍需补测。\n\n| 场景 | P95 |\n|---|---|\n|关键词|180 ms|\n|翻页|108 ms|\n", "results.csv": "场景,P95\n关键词,180\n翻页,108\n"}
	if strings.Contains(spec.Prompt, "追加结论") {
		files = map[string]string{"note.md": "已补测"}
	}
	for p, v := range files {
		if err := root.WriteFile(p, []byte(v), 0600); err != nil {
			return nil, err
		}
	}
	return d.MockDriver.Start(ctx, spec)
}

func workspaceRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	root, err := os.OpenRoot(repo)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close() // temporary fixture directory
	if err := root.WriteFile("report.md", []byte("# 初稿\n\n待验证。\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-b", "main"}, {"add", "report.md"}, {"-c", "user.name=Alex", "-c", "user.email=test@example.com", "commit", "-m", "initial report"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git fixture: %v %s", err, out)
		}
	}
	return repo
}

func TestSessionWorkspace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}

	hub1 := startTestHub(t, home, "127.0.0.1:0")
	defer hub1.stop()
	hubAddr := hub1.addr

	auth := vault.NewAuthService(hub1.store.Auth())
	ownerTok, err := auth.IssueAccessToken(ctx, domain.DefaultAuthScope(), "test-owner", []string{"*"}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	pairResp := doJSON[openapi.CreatePairingTokenResponse](t, http.MethodPost, "http://"+hubAddr+"/api/v1/nodes/pair/tokens", ownerTok, map[string]any{
		"node_name": "test-node-1",
	}, http.StatusCreated)
	exchResp := doJSON[openapi.ExchangePairingTokenResponse](t, http.MethodPost, "http://"+hubAddr+"/api/v1/nodes/pair/exchange", "", map[string]any{
		"pairing_token": pairResp.PairingToken,
		"node_id":       "node-1",
	}, http.StatusOK)

	nodeRoot, err := home.OpenNode("node-1", true)
	if err != nil {
		t.Fatalf("OpenNode: %v", err)
	}
	defer nodeRoot.Close() // temporary test directory
	hubScope, err := nodeRoot.EnsureHubScope("default")
	if err != nil {
		t.Fatalf("EnsureHubScope: %v", err)
	}
	journal, err := node.OpenJournal(ctx, hubScope.JournalDBPath)
	if err != nil {
		t.Fatalf("OpenJournal: %v", err)
	}
	defer func() {
		if err := journal.Close(); err != nil {
			t.Error(err)
		}
	}()

	mockDrv := reportDriver{driver.NewMockDriver(1, time.Millisecond)}
	agent := node.NewAgent(node.Config{
		NodeID: "node-1", WorkspacesDir: hubScope.WorkspacesPath, MinDiskFreeBytes: 1,
		NodeName:          "test-node-1",
		HubWSURL:          "ws://" + hubAddr + "/ws/node",
		NodeToken:         exchResp.NodeToken,
		Labels:            map[string]string{"env": "lab"},
		HarnessInstances:  []string{"mock"},
		CapacitySlots:     4,
		HeartbeatInterval: 200 * time.Millisecond,
		ReconnectDelay:    100 * time.Millisecond,
	}, journal, map[string]driver.HarnessDriver{"mock": mockDrv})

	nodeCtx, stopNode := context.WithCancel(context.Background())
	nodeDone := make(chan struct{})
	go func() {
		defer close(nodeDone)
		if err := agent.Run(nodeCtx); err != nil && nodeCtx.Err() == nil {
			t.Error(err)
		}
	}()
	defer func() {
		stopNode()
		<-nodeDone
	}()

	waitUntil(t, 5*time.Second, func() bool {
		nodes := doJSON[[]openapi.NodeDTO](t, http.MethodGet, "http://"+hubAddr+"/api/v1/nodes", ownerTok, nil, http.StatusOK)
		return len(nodes) == 1 && nodes[0].State == string(domain.NodeStateOnline)
	})

	repo := workspaceRepo(t)
	url := "http://" + hubAddr + "/api/v1"
	makeThread := func(title string) openapi.ThreadDTO {
		return doJSON[openapi.ThreadDTO](t, "POST", url+"/threads", ownerTok, map[string]string{"space_id": domain.SeedDefaultSpaceID, "topic": "搜索改版", "title": title}, 201)
	}
	a, b := makeThread("移动端弱网补测"), makeThread("整理访谈")
	send := func(prompt string) string {
		res := doJSON[openapi.SendThreadTurnResponse](t, "POST", url+"/threads/"+a.Id+"/turns", ownerTok, map[string]any{"prompt": prompt, "repo_dir": repo, "base_ref": "main", "harness_instance_id": "mock", "explicit_node_id": "node-1"}, 201)
		if res.Run == nil {
			t.Fatal("missing run")
		}
		waitUntil(t, 8*time.Second, func() bool {
			run, err := hub1.store.Runs().GetRun(ctx, domain.DefaultAuthScope(), res.Run.Id)
			return err == nil && run.State == domain.RunStateSucceeded
		})
		return url + "/runs/" + res.Run.Id + "/workspace?space_id=" + a.SpaceId + "&thread_id="
	}
	first := send("请核对搜索延迟与弱网覆盖范围")
	read := func(prefix, q string) openapi.WorkspaceReview {
		return doJSON[openapi.WorkspaceReview](t, "GET", prefix+a.Id+"&view="+q, ownerTok, nil, 200)
	}
	changes := read(first, "changes")
	if len(changes.Entries) != 2 || changes.Base == changes.Head {
		t.Fatalf("unexpected changes %+v", changes)
	}
	if !strings.Contains(read(first, "file&path=report.md").Content, "12 项") || !strings.Contains(read(first, "file&path=report.md&before=true").Content, "初稿") {
		t.Fatal("snapshot mismatch")
	}
	if !read(first, "file&path=results.csv&before=true").Missing {
		t.Fatal("new file must have a missing baseline")
	}
	if len(read(first, "branches").Entries) < 2 || len(read(first, "history").Entries) < 2 || len(read(first, "tree").Entries) != 2 {
		t.Fatal("missing repository data")
	}
	doJSON[map[string]any](t, "GET", first+b.Id+"&view=changes", ownerTok, nil, 403)
	for _, q := range []string{"file&path=../report.md", "file&path=.env", "file&path=.git/config", "tree&branch=--help", "tree&revision=HEAD", "tree&branch=../other"} {
		doJSON[map[string]any](t, "GET", first+a.Id+"&view="+q, ownerTok, nil, 502)
	}
	rows := doJSON[[]openapi.ThreadDTO](t, "GET", url+"/threads/catalog?space_id="+a.SpaceId+"&q=覆盖范围", ownerTok, nil, 200)
	if len(rows) != 1 || rows[0].Id != a.Id || rows[0].Topic == nil || *rows[0].Topic != "搜索改版" {
		t.Fatal("catalog search failed")
	}
	share := func(threadID, topic string, want int) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+"/threads/"+threadID+"/topic-entries", strings.NewReader(`{"topic":"`+topic+`","kind":"conclusion","body":"验收阈值为 250 毫秒"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+ownerTok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if err := resp.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != want {
			t.Fatalf("share status %d want %d", resp.StatusCode, want)
		}
	}
	share(a.Id, "其他话题", 403)
	share(a.Id, "搜索改版", 204)
	share(a.Id, "搜索改版", 204)
	shared := doJSON[[]openapi.TopicEntryDTO](t, "GET", url+"/threads/"+b.Id+"/topic-entries", ownerTok, nil, 200)
	if len(shared) != 1 || shared[0].ThreadId != a.Id {
		t.Fatal("topic entry was duplicated or lost its source")
	}
	matches := doJSON[[]openapi.ThreadDTO](t, "GET", url+"/threads/catalog?space_id="+a.SpaceId+"&q=验收阈值", ownerTok, nil, 200)
	if len(matches) != 1 || matches[0].Id != a.Id {
		t.Fatal("topic content search failed")
	}
	second := send("追加结论")
	if diff := read(second, "changes"); len(diff.Entries) != 1 || diff.Entries[0].Name != "note.md" {
		t.Fatalf("second review %+v", diff)
	}
	if len(read(first, "tree").Entries) != 2 {
		t.Fatal("older snapshot mutated")
	}
}
