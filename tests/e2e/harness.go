package e2e

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/store/storetest"
)

var openEmptyStore = storetest.NewOpener(store.Open)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type Sandbox struct {
	T            *testing.T
	Ctx          context.Context
	Cancel       context.CancelFunc
	RootDir      string
	RepoRoot     string
	BinPath      string
	Store        *store.Store
	Vault        *store.Vault
	Hub          *hub.Hub
	HTTP         *httptest.Server
	Clock        *fakeClock
	KeyPath      string
	HostA        *node.Daemon
	Devbox       *node.Daemon
	HostACancel  context.CancelFunc
	DevboxCancel context.CancelFunc
	GitRepo      string
}

func repoRootDir(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

func NewSandbox(t *testing.T, slotCap int, liveAdapters bool) *Sandbox {
	t.Helper()
	ttl := 90 * time.Second
	if liveAdapters {
		ttl = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), ttl)
	root := t.TempDir()
	rRoot := repoRootDir(t)
	binPath := filepath.Join(rRoot, "bin", "alex")
	if _, err := os.Stat(binPath); err != nil {
		build := exec.CommandContext(ctx, "go", "build", "-o", binPath, "./cmd/alex")
		build.Dir = rRoot
		if out, bErr := build.CombinedOutput(); bErr != nil {
			cancel()
			t.Fatalf("build alex bin: %v\n%s", bErr, string(out))
		}
	}

	dbPath := filepath.Join(root, "alex.db")
	st, err := openEmptyStore(ctx, dbPath)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	key, enc, _ := store.GenerateRecoveryKey()
	keyPath := filepath.Join(root, "recovery.key")
	_ = store.WriteRecoveryKeyFile(keyPath, enc)
	vault, _ := store.NewVault(st, key)

	h := hub.New(st, vault, hub.Config{TurnsPerDevice: slotCap})
	if _, _, err := h.EnsureDefaults(ctx); err != nil {
		cancel()
		t.Fatal(err)
	}

	srv := httptest.NewServer(h.Handler())
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/node"

	tokA, tokB := "tok_host_a_secret", "tok_devbox_secret"
	_ = st.UpsertNode(ctx, domain.Node{
		ID:            domain.NodeID(domain.NewID("nod")),
		Name:          "host-a",
		Labels:        map[string]string{"role": "workstation", "os": "macos"},
		AuthTokenHash: store.HashToken(tokA),
		Status:        domain.NodeOffline,
	})
	_ = st.UpsertNode(ctx, domain.Node{
		ID:            domain.NodeID(domain.NewID("nod")),
		Name:          "devbox",
		Labels:        map[string]string{"role": "linux", "gpu": "4090"},
		AuthTokenHash: store.HashToken(tokB),
		Status:        domain.NodeOffline,
	})

	clk := &fakeClock{now: time.Date(2026, 12, 19, 1, 0, 0, 0, time.UTC)}

	adaptersA := map[domain.HarnessKind]protocol.HarnessAdapter{
		domain.HarnessFake: adapter.NewFakeAdapter(binPath),
	}
	harnessesA := []domain.NodeHarness{
		{Harness: domain.HarnessFake, Version: "0.1", Status: "ready"},
		{Harness: domain.HarnessCC, Version: "2.1", Status: "ready"},
		{Harness: domain.HarnessAgy, Version: "agy-cli", Status: "ready"},
	}
	adaptersB := map[domain.HarnessKind]protocol.HarnessAdapter{
		domain.HarnessFake: adapter.NewFakeAdapter(binPath),
	}
	harnessesB := []domain.NodeHarness{
		{Harness: domain.HarnessFake, Version: "0.1", Status: "ready"},
		{Harness: domain.HarnessCodex, Version: "0.178", Status: "ready"},
	}
	if liveAdapters {
		adaptersA[domain.HarnessCC] = adapter.NewClaudeAdapter("", binPath)
		adaptersA[domain.HarnessAgy] = adapter.NewAgyAdapter("", binPath)
		adaptersB[domain.HarnessCodex] = adapter.NewCodexAdapter("", binPath)
	} else {
		adaptersA[domain.HarnessCC] = adapter.NewFakeAdapter(binPath)
		adaptersA[domain.HarnessAgy] = adapter.NewFakeAdapter(binPath)
		adaptersB[domain.HarnessCodex] = adapter.NewFakeAdapter(binPath)
	}

	hostA, err := node.NewDaemon(ctx, node.DaemonConfig{
		NodeName:       "host-a",
		NodeDir:        filepath.Join(root, "nodes", "host-a"),
		HubWSURL:       wsURL,
		BearerToken:    tokA,
		Labels:         map[string]string{"role": "workstation", "os": "macos"},
		Harnesses:      harnessesA,
		Adapters:       adaptersA,
		Clock:          clk,
		WatchdogIdle:   10 * time.Second,
		ShimSocketSeed: root + "-a",
	})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	devbox, err := node.NewDaemon(ctx, node.DaemonConfig{
		NodeName:       "devbox",
		NodeDir:        filepath.Join(root, "nodes", "devbox"),
		HubWSURL:       wsURL,
		BearerToken:    tokB,
		Labels:         map[string]string{"role": "linux", "gpu": "4090"},
		Harnesses:      harnessesB,
		Adapters:       adaptersB,
		Clock:          clk,
		WatchdogIdle:   10 * time.Second,
		ShimSocketSeed: root + "-b",
	})
	if err != nil {
		cancel()
		t.Fatal(err)
	}

	ctxA, cancelA := context.WithCancel(ctx)
	ctxB, cancelB := context.WithCancel(ctx)
	go func() { _ = hostA.Run(ctxA) }()
	go func() { _ = devbox.Run(ctxB) }()

	if err := hostA.WaitConnected(ctx); err != nil {
		cancel()
		t.Fatalf("hostA WaitConnected: %v", err)
	}
	if err := devbox.WaitConnected(ctx); err != nil {
		cancel()
		t.Fatalf("devbox WaitConnected: %v", err)
	}

	gitRepo := filepath.Join(root, "sample-repo")
	_ = os.MkdirAll(gitRepo, 0o755)
	for _, args := range [][]string{
		{"init"},
		{"config", "user.email", "e2e@alex.local"},
		{"config", "user.name", "Alex E2E"},
	} {
		_ = exec.CommandContext(ctx, "git", append([]string{"-C", gitRepo}, args...)...).Run()
	}
	_ = os.WriteFile(filepath.Join(gitRepo, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644)
	_ = exec.CommandContext(ctx, "git", "-C", gitRepo, "add", ".").Run()
	_ = exec.CommandContext(ctx, "git", "-C", gitRepo, "commit", "-m", "initial commit").Run()

	sb := &Sandbox{
		T:            t,
		Ctx:          ctx,
		Cancel:       cancel,
		RootDir:      root,
		RepoRoot:     rRoot,
		BinPath:      binPath,
		Store:        st,
		Vault:        vault,
		Hub:          h,
		HTTP:         srv,
		Clock:        clk,
		KeyPath:      keyPath,
		HostA:        hostA,
		Devbox:       devbox,
		HostACancel:  cancelA,
		DevboxCancel: cancelB,
		GitRepo:      gitRepo,
	}
	t.Cleanup(func() {
		sb.HostACancel()
		sb.DevboxCancel()
		_ = sb.HostA.Close(context.Background())
		_ = sb.Devbox.Close(context.Background())
		sb.HTTP.Close()
		_ = sb.Store.Close()
		sb.Cancel()
	})
	return sb
}

// live is a status in which a turn is still open.
func live(status string) bool {
	return status == "queued" || status == "running" || status == "waiting_approval" || status == "open"
}

func (sb *Sandbox) WaitThreadStatus(tid domain.ThreadID, want ...string) domain.Thread {
	sb.T.Helper()
	timeout := 20 * time.Second
	if os.Getenv("ALEX_LIVE_CLI") == "1" {
		timeout = 60 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		th, err := sb.Store.GetThread(sb.Ctx, tid)
		if err == nil {
			for _, w := range want {
				if th.Status == w && (live(w) || sb.Hub.AtRest(sb.Ctx, tid)) {
					return th
				}
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	th, _ := sb.Store.GetThread(sb.Ctx, tid)
	sb.T.Fatalf("timeout waiting thread %s for %v (current=%s)", tid, want, th.Status)
	return th
}

func (sb *Sandbox) RestartDevbox(newCancel context.CancelFunc) {
	sb.DevboxCancel()
	_ = sb.Devbox.Close(context.Background())
	time.Sleep(50 * time.Millisecond)

	wsURL := "ws" + strings.TrimPrefix(sb.HTTP.URL, "http") + "/ws/node"
	ctxB, cancelB := context.WithCancel(sb.Ctx)
	if newCancel != nil {
		cancelB = newCancel
	}
	d, err := node.NewDaemon(ctxB, node.DaemonConfig{
		NodeName:    "devbox",
		NodeDir:     filepath.Join(sb.RootDir, "nodes", "devbox"),
		HubWSURL:    wsURL,
		BearerToken: "tok_devbox_secret",
		Labels:      map[string]string{"role": "linux", "gpu": "4090"},
		Harnesses: []domain.NodeHarness{
			{Harness: domain.HarnessFake, Version: "0.1", Status: "ready"},
			{Harness: domain.HarnessCodex, Version: "0.178", Status: "ready"},
		},
		Adapters: map[domain.HarnessKind]protocol.HarnessAdapter{
			domain.HarnessFake:  adapter.NewFakeAdapter(sb.BinPath),
			domain.HarnessCodex: adapter.NewFakeAdapter(sb.BinPath),
		},
		Clock:          sb.Clock,
		WatchdogIdle:   10 * time.Second,
		ShimSocketSeed: fmt.Sprintf("%s-b-restarted", sb.RootDir),
	})
	if err != nil {
		sb.T.Fatal(err)
	}
	sb.Devbox = d
	sb.DevboxCancel = cancelB
	go func() { _ = d.Run(ctxB) }()
	if err := d.WaitConnected(sb.Ctx); err != nil {
		sb.T.Fatal(err)
	}
}

// AsOwner makes a request the one that the owner's page on this machine sends.
func AsOwner(r *http.Request) *http.Request {
	r.Header.Set("X-Alex-Web", "1")
	r.Header.Set("Origin", "http://"+r.Host)
	if r.RemoteAddr != "" { // it goes to the handler and not over a connection
		r.RemoteAddr = "127.0.0.1:54321"
	}
	return r
}

func postAsOwner(url, body string) (*http.Response, error) {
	r, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	return http.DefaultClient.Do(AsOwner(r))
}
