package server_test

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/driver"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/vault"
)

type scriptedDriver struct {
	id string
	fn func(ctx context.Context, spec driver.RunSpec, emit func(driver.Event))
}

type chanHandle struct {
	ch chan driver.Event
}

func (h *chanHandle) Events() <-chan driver.Event { return h.ch }

func (d *scriptedDriver) Start(ctx context.Context, spec driver.RunSpec) (driver.Handle, error) {
	ch := make(chan driver.Event, 16)
	go func() {
		defer close(ch)
		d.fn(ctx, spec, func(ev driver.Event) {
			if ev.OccurredAt.IsZero() {
				ev.OccurredAt = time.Now().UTC()
			}
			ch <- ev
		})
	}()
	return &chanHandle{ch: ch}, nil
}

func (d *scriptedDriver) Send(_ context.Context, _, _ string) error                    { return nil }
func (d *scriptedDriver) Cancel(_ context.Context, _, _ string) error                  { return nil }
func (d *scriptedDriver) ResolvePermission(_ context.Context, _, _, _, _ string) error { return nil }
func (d *scriptedDriver) Probe(_ context.Context) (driver.ProbeResult, error) {
	return driver.ProbeResult{HarnessInstanceID: d.id, Available: true, Version: "test"}, nil
}

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(context.Background(), "git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	run("config", "user.email", "test@alex.local")
	run("config", "user.name", "Alex Test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello alex\n"), 0o600); err != nil {
		t.Fatalf("write README: %v", err)
	}
	run("add", "README.md")
	run("commit", "-m", "initial commit")
	return dir
}

func TestM1WorktreeCheckpointRollbackAndMergeFlow(t *testing.T) {
	ctx := context.Background()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	repoDir := initTestGitRepo(t)

	hub := startTestHub(t, home, "127.0.0.1:0")
	defer hub.stop()

	auth := vault.NewAuthService(hub.store.Auth())
	ownerTok, err := auth.IssueAccessToken(ctx, domain.DefaultAuthScope(), "owner", []string{"*"}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}
	pairResp := doJSON[openapi.CreatePairingTokenResponse](t, http.MethodPost, "http://"+hub.addr+"/api/v1/nodes/pair/tokens", ownerTok, map[string]any{
		"node_name": "m1-node",
	}, http.StatusCreated)
	exchResp := doJSON[openapi.ExchangePairingTokenResponse](t, http.MethodPost, "http://"+hub.addr+"/api/v1/nodes/pair/exchange", "", map[string]any{
		"pairing_token": pairResp.PairingToken,
		"node_id":       "m1-node",
	}, http.StatusOK)

	nodeRoot, err := home.OpenNode("m1-node", true)
	if err != nil {
		t.Fatalf("OpenNode: %v", err)
	}
	defer func() { _ = nodeRoot.Close() }()
	hubScope, err := nodeRoot.EnsureHubScope("default")
	if err != nil {
		t.Fatalf("EnsureHubScope: %v", err)
	}
	journal, err := node.OpenJournal(ctx, hubScope.JournalDBPath)
	if err != nil {
		t.Fatalf("OpenJournal: %v", err)
	}
	defer func() { _ = journal.Close() }()

	var (
		capturedMu   sync.Mutex
		capturedSpec driver.RunSpec
	)
	coderDrv := &scriptedDriver{
		id: "coder",
		fn: func(_ context.Context, spec driver.RunSpec, emit func(driver.Event)) {
			capturedMu.Lock()
			capturedSpec = spec
			capturedMu.Unlock()
			emit(driver.Event{Kind: "started", Summary: "coder started", SessionID: "sess-coder-1"})
			if spec.Workdir != "" {
				_ = os.WriteFile(filepath.Join(spec.Workdir, "feature.txt"), []byte("v1 clean feature\n"), 0o600)
			}
			emit(driver.Event{Kind: "tool_call", Summary: "wrote feature.txt", SessionID: "sess-coder-1", PayloadJSON: []byte(`{"tool":"write_file","path":"feature.txt"}`)})
			emit(driver.Event{
				Kind:          "terminal",
				Summary:       "feature implemented",
				SessionID:     "sess-coder-1",
				Terminal:      true,
				TerminalState: domain.RunStateSucceeded,
				TokensIn:      300,
				TokensOut:     120,
				CostUSD:       0.02,
			})
		},
	}

	agent := node.NewAgent(node.Config{
		NodeID:            "m1-node",
		NodeName:          "m1-node",
		HubRef:            "default",
		HubWSURL:          "ws://" + hub.addr + "/ws/node",
		NodeToken:         exchResp.NodeToken,
		HarnessInstances:  []string{"coder"},
		CapacitySlots:     4,
		WorkspacesDir:     hubScope.WorkspacesPath,
		MinDiskFreeBytes:  1,
		HeartbeatInterval: 200 * time.Millisecond,
		ReconnectDelay:    100 * time.Millisecond,
	}, journal, map[string]driver.HarnessDriver{"coder": coderDrv})

	nodeCtx, stopNode := context.WithCancel(context.Background())
	nodeDone := make(chan struct{})
	go func() {
		defer close(nodeDone)
		_ = agent.Run(nodeCtx)
	}()
	defer func() {
		stopNode()
		<-nodeDone
	}()

	waitUntil(t, 5*time.Second, func() bool {
		nodes := doJSON[[]openapi.NodeDTO](t, http.MethodGet, "http://"+hub.addr+"/api/v1/nodes", ownerTok, nil, http.StatusOK)
		return len(nodes) == 1 && nodes[0].State == string(domain.NodeStateOnline)
	})

	// Create Matter with Intent & Pinned Directive.
	matter := doJSON[openapi.MatterDTO](t, http.MethodPost, "http://"+hub.addr+"/api/v1/matters", ownerTok, map[string]any{
		"title":          "Worktree wiring test",
		"kind":           "coding",
		"intent":         "Implement feature.txt in isolated worktree",
		"max_budget_usd": 1.0,
	}, http.StatusCreated)
	doJSON[map[string]any](t, http.MethodPost, "http://"+hub.addr+"/api/v1/matters/"+matter.Id+"/directives", ownerTok, map[string]any{
		"text": "Keep README untouched",
	}, http.StatusOK)

	// Dispatch Run referencing repo_dir so Node provisions worktree & checkpoints automatically.
	run := doJSON[openapi.RunDTO](t, http.MethodPost, "http://"+hub.addr+"/api/v1/matters/"+matter.Id+"/dispatch", ownerTok, map[string]any{
		"step_name":           "implement",
		"harness_instance_id": "coder",
		"prompt":              "Create feature.txt",
		"repo_dir":            repoDir,
		"base_ref":            "main",
	}, http.StatusAccepted)

	var detail openapi.MatterDetailResponse
	waitUntil(t, 5*time.Second, func() bool {
		detail = doJSON[openapi.MatterDetailResponse](t, http.MethodGet, "http://"+hub.addr+"/api/v1/matters/"+matter.Id, ownerTok, nil, http.StatusOK)
		return len(detail.Runs) == 1 &&
			detail.Runs[0].State == string(domain.RunStateSucceeded) &&
			detail.Matter.SpentUsd != nil &&
			*detail.Matter.SpentUsd >= 0.02
	})

	gotRun := detail.Runs[0]
	if gotRun.ParkedSessionId == nil || *gotRun.ParkedSessionId != "sess-coder-1" {
		t.Fatalf("expected parked_session_id=sess-coder-1, got %+v", gotRun.ParkedSessionId)
	}
	if gotRun.WorktreePath == nil || *gotRun.WorktreePath == "" {
		t.Fatalf("expected worktree_path populated, got %+v", gotRun.WorktreePath)
	}
	if gotRun.LastCheckpointRef == nil || !strings.HasPrefix(*gotRun.LastCheckpointRef, "refs/alex/checkpoints/") {
		t.Fatalf("expected hidden checkpoint ref, got %+v", gotRun.LastCheckpointRef)
	}
	if detail.Matter.SpentUsd == nil || *detail.Matter.SpentUsd < 0.02 {
		t.Fatalf("expected matter spent_usd >= 0.02, got %+v", detail.Matter.SpentUsd)
	}

	// Verify ContextPack was passed through both prompt and JSON payload!
	capturedMu.Lock()
	spec := capturedSpec
	capturedMu.Unlock()
	if !strings.Contains(spec.Prompt, "Keep README untouched") || !strings.Contains(string(spec.ContextPackJSON), "Implement feature.txt") {
		t.Fatalf("expected ContextPack injected into driver RunSpec, prompt=%q pack=%s", spec.Prompt, string(spec.ContextPackJSON))
	}

	// Verify cold NDJSON transcript endpoint returns raw wire frames (while SQLite stays lean).
	txReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+hub.addr+"/api/v1/runs/"+run.Id+"/transcript", http.NoBody)
	if err != nil {
		t.Fatalf("new transcript req: %v", err)
	}
	txReq.Header.Set("Authorization", "Bearer "+ownerTok)
	txResp, err := http.DefaultClient.Do(txReq)
	if err != nil {
		t.Fatalf("get transcript: %v", err)
	}
	defer func() { _ = txResp.Body.Close() }()
	if txResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for cold transcript, got %d", txResp.StatusCode)
	}

	// Mutate worktree and invoke Hub -> Node checkpoint rollback API!
	wtPath := *gotRun.WorktreePath
	if err := os.WriteFile(filepath.Join(wtPath, "feature.txt"), []byte("corrupted\n"), 0o600); err != nil {
		t.Fatalf("corrupt feature.txt: %v", err)
	}
	rbResp := doJSON[openapi.RollbackRunResponse](t, http.MethodPost, "http://"+hub.addr+"/api/v1/runs/"+run.Id+"/rollback", ownerTok, map[string]any{
		"checkpoint_ref": *gotRun.LastCheckpointRef,
	}, http.StatusOK)
	if rbResp.CheckpointRef != *gotRun.LastCheckpointRef {
		t.Fatalf("unexpected rollback resp: %+v", rbResp)
	}
	restored, err := os.ReadFile(filepath.Join(wtPath, "feature.txt"))
	if err != nil || string(restored) != "v1 clean feature\n" {
		t.Fatalf("expected rolled-back content, got %q err=%v", string(restored), err)
	}

	// Commit in worktree and trigger MergeQueue -> AutoRebase -> code_merge Gate!
	for _, args := range [][]string{{"add", "feature.txt"}, {"commit", "-m", "add feature"}} {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", wtPath}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	mergeResp := doJSON[openapi.MergeMatterResponse](t, http.MethodPost, "http://"+hub.addr+"/api/v1/matters/"+matter.Id+"/merge", ownerTok, map[string]any{
		"target_branch": "main",
	}, http.StatusOK)
	if mergeResp.Status != "gate_open" || mergeResp.Gate == nil || mergeResp.HeadSha == nil || *mergeResp.HeadSha == "" {
		t.Fatalf("expected clean rebase gate_open, got %+v", mergeResp)
	}
	if mergeResp.Gate.Options == nil || len(*mergeResp.Gate.Options) != 2 {
		t.Fatalf("expected gate options populated in OpenAPI DTO, got %+v", mergeResp.Gate.Options)
	}
	// Resolve gate -> executes REAL git merge --ff-only onto main AND transitions Matter to done!
	doJSON[openapi.GateDTO](t, http.MethodPost, "http://"+hub.addr+"/api/v1/gates/"+mergeResp.Gate.Id+"/resolve", ownerTok, map[string]any{
		"chosen_option": "approve",
		"note":          "lgtm",
	}, http.StatusOK)

	// Verify real git merge landed feature.txt on main in repoDir!
	mergedContent, err := os.ReadFile(filepath.Join(repoDir, "feature.txt"))
	if err != nil || string(mergedContent) != "v1 clean feature\n" {
		t.Fatalf("expected feature.txt merged onto main in %s, got %q err=%v", repoDir, string(mergedContent), err)
	}
	// Verify Matter reached MatterStateDone!
	finalDetail := doJSON[openapi.MatterDetailResponse](t, http.MethodGet, "http://"+hub.addr+"/api/v1/matters/"+matter.Id, ownerTok, nil, http.StatusOK)
	if finalDetail.Matter.State != string(domain.MatterStateDone) {
		t.Fatalf("expected matter state=done after approved code_merge, got %q", finalDetail.Matter.State)
	}
}

func TestM1AutomaticQuotaHandoffAndBudgetGuardrail(t *testing.T) {
	ctx := context.Background()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hub := startTestHub(t, home, "127.0.0.1:0")
	defer hub.stop()

	auth := vault.NewAuthService(hub.store.Auth())
	ownerTok, err := auth.IssueAccessToken(ctx, domain.DefaultAuthScope(), "owner", []string{"*"}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}
	pairResp := doJSON[openapi.CreatePairingTokenResponse](t, http.MethodPost, "http://"+hub.addr+"/api/v1/nodes/pair/tokens", ownerTok, map[string]any{
		"node_name": "handoff-node",
	}, http.StatusCreated)
	exchResp := doJSON[openapi.ExchangePairingTokenResponse](t, http.MethodPost, "http://"+hub.addr+"/api/v1/nodes/pair/exchange", "", map[string]any{
		"pairing_token": pairResp.PairingToken,
		"node_id":       "handoff-node",
	}, http.StatusOK)

	nodeRoot, err := home.OpenNode("handoff-node", true)
	if err != nil {
		t.Fatalf("OpenNode: %v", err)
	}
	defer func() { _ = nodeRoot.Close() }()
	hubScope, err := nodeRoot.EnsureHubScope("default")
	if err != nil {
		t.Fatalf("EnsureHubScope: %v", err)
	}
	journal, err := node.OpenJournal(ctx, hubScope.JournalDBPath)
	if err != nil {
		t.Fatalf("OpenJournal: %v", err)
	}
	defer func() { _ = journal.Close() }()

	var (
		mu             sync.Mutex
		fallbackPrompt string
	)
	quotaDrv := &scriptedDriver{
		id: "claude-code",
		fn: func(_ context.Context, _ driver.RunSpec, emit func(driver.Event)) {
			emit(driver.Event{Kind: "started", Summary: "claude started", SessionID: "claude-parked-99"})
			emit(driver.Event{
				Kind:          "terminal",
				Summary:       "usage limit exceeded",
				SessionID:     "claude-parked-99",
				Terminal:      true,
				TerminalState: domain.RunStateFailedQuota,
				ErrorCode:     "quota_exhausted",
				ErrorMessage:  "usage limit reached",
				CostUSD:       0.06,
			})
		},
	}
	fallbackDrv := &scriptedDriver{
		id: "codex",
		fn: func(_ context.Context, spec driver.RunSpec, emit func(driver.Event)) {
			mu.Lock()
			fallbackPrompt = spec.Prompt
			mu.Unlock()
			emit(driver.Event{Kind: "started", Summary: "codex resumed", SessionID: "codex-th-1"})
			emit(driver.Event{
				Kind:          "terminal",
				Summary:       "codex finished handoff",
				SessionID:     "codex-th-1",
				Terminal:      true,
				TerminalState: domain.RunStateSucceeded,
				CostUSD:       0.04,
			})
		},
	}

	agent := node.NewAgent(node.Config{
		NodeID:            "handoff-node",
		NodeName:          "handoff-node",
		HubRef:            "default",
		HubWSURL:          "ws://" + hub.addr + "/ws/node",
		NodeToken:         exchResp.NodeToken,
		HarnessInstances:  []string{"claude-code", "codex"},
		CapacitySlots:     4,
		WorkspacesDir:     hubScope.WorkspacesPath,
		HeartbeatInterval: 200 * time.Millisecond,
		ReconnectDelay:    100 * time.Millisecond,
	}, journal, map[string]driver.HarnessDriver{
		"claude-code": quotaDrv,
		"codex":       fallbackDrv,
	})

	nodeCtx, stopNode := context.WithCancel(context.Background())
	nodeDone := make(chan struct{})
	go func() {
		defer close(nodeDone)
		_ = agent.Run(nodeCtx)
	}()
	defer func() {
		stopNode()
		<-nodeDone
	}()

	waitUntil(t, 5*time.Second, func() bool {
		nodes := doJSON[[]openapi.NodeDTO](t, http.MethodGet, "http://"+hub.addr+"/api/v1/nodes", ownerTok, nil, http.StatusOK)
		return len(nodes) == 1 && nodes[0].State == string(domain.NodeStateOnline)
	})

	// Matter with tight $0.08 budget: claude ($0.06) fails quota -> auto hands off to codex ($0.04) -> total $0.10 > $0.08!
	matter := doJSON[openapi.MatterDTO](t, http.MethodPost, "http://"+hub.addr+"/api/v1/matters", ownerTok, map[string]any{
		"title":          "Auto quota handoff test",
		"kind":           "coding",
		"intent":         "Complete refactor across quota handoff",
		"max_budget_usd": 0.08,
	}, http.StatusCreated)
	doJSON[map[string]any](t, http.MethodPost, "http://"+hub.addr+"/api/v1/matters/"+matter.Id+"/directives", ownerTok, map[string]any{
		"text": "Preserve zero external deps in domain",
	}, http.StatusOK)

	doJSON[openapi.RunDTO](t, http.MethodPost, "http://"+hub.addr+"/api/v1/matters/"+matter.Id+"/dispatch", ownerTok, map[string]any{
		"step_name":           "refactor",
		"harness_instance_id": "claude-code",
		"prompt":              "Refactor scheduler",
		"fallback_harnesses":  []string{"codex"},
	}, http.StatusAccepted)

	// Wait until BOTH runs exist and codex replacement run succeeded automatically!
	var detail openapi.MatterDetailResponse
	waitUntil(t, 5*time.Second, func() bool {
		detail = doJSON[openapi.MatterDetailResponse](t, http.MethodGet, "http://"+hub.addr+"/api/v1/matters/"+matter.Id, ownerTok, nil, http.StatusOK)
		return len(detail.Runs) == 2 && detail.Runs[1].State == string(domain.RunStateSucceeded)
	})

	if detail.Runs[0].State != string(domain.RunStateFailedQuota) || detail.Runs[1].HarnessInstanceId != "codex" {
		t.Fatalf("unexpected handoff runs: %+v", detail.Runs)
	}
	if detail.Steps[0].HandoffCount == nil || *detail.Steps[0].HandoffCount != 1 {
		t.Fatalf("expected step handoff_count=1, got %+v", detail.Steps[0].HandoffCount)
	}
	mu.Lock()
	fp := fallbackPrompt
	mu.Unlock()
	if !strings.Contains(fp, "Complete refactor across quota handoff") || !strings.Contains(fp, "Preserve zero external deps in domain") {
		t.Fatalf("expected fallback prompt to carry ContextPack intent and pinned directives, got:\n%s", fp)
	}

	// Now spent ($0.10) > max_budget_usd ($0.08): next dispatch must be blocked with HTTP 402 and open a budget Gate!
	doJSON[map[string]any](t, http.MethodPost, "http://"+hub.addr+"/api/v1/matters/"+matter.Id+"/dispatch", ownerTok, map[string]any{
		"step_name":           "extra-step",
		"harness_instance_id": "codex",
		"prompt":              "Should be blocked by budget cap",
	}, http.StatusPaymentRequired)

	gates := doJSON[[]openapi.GateDTO](t, http.MethodGet, "http://"+hub.addr+"/api/v1/gates", ownerTok, nil, http.StatusOK)
	foundBudgetGate := false
	for _, g := range gates {
		if g.Kind == string(domain.GateKindBudgetCap) && g.MatterId != nil && *g.MatterId == matter.Id {
			foundBudgetGate = true
			break
		}
	}
	if !foundBudgetGate {
		t.Fatalf("expected budget_cap gate opened when matter budget exceeded, got %+v", gates)
	}
}

func TestM1MultiStepDAGProgressPropagationAndDesignPublish(t *testing.T) {
	ctx := context.Background()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	repoDir := initTestGitRepo(t)

	hub := startTestHub(t, home, "127.0.0.1:0")
	defer hub.stop()

	auth := vault.NewAuthService(hub.store.Auth())
	ownerTok, err := auth.IssueAccessToken(ctx, domain.DefaultAuthScope(), "owner", []string{"*"}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}
	pairResp := doJSON[openapi.CreatePairingTokenResponse](t, http.MethodPost, "http://"+hub.addr+"/api/v1/nodes/pair/tokens", ownerTok, map[string]any{
		"node_name": "dag-node",
	}, http.StatusCreated)
	exchResp := doJSON[openapi.ExchangePairingTokenResponse](t, http.MethodPost, "http://"+hub.addr+"/api/v1/nodes/pair/exchange", "", map[string]any{
		"pairing_token": pairResp.PairingToken,
		"node_id":       "dag-node",
	}, http.StatusOK)

	nodeRoot, err := home.OpenNode("dag-node", true)
	if err != nil {
		t.Fatalf("OpenNode: %v", err)
	}
	defer func() {
		if cErr := nodeRoot.Close(); cErr != nil {
			t.Errorf("close nodeRoot: %v", cErr)
		}
	}()
	hubScope, err := nodeRoot.EnsureHubScope("default")
	if err != nil {
		t.Fatalf("EnsureHubScope: %v", err)
	}
	journal, err := node.OpenJournal(ctx, hubScope.JournalDBPath)
	if err != nil {
		t.Fatalf("OpenJournal: %v", err)
	}
	defer func() {
		if cErr := journal.Close(); cErr != nil {
			t.Errorf("close journal: %v", cErr)
		}
	}()

	var (
		mu          sync.Mutex
		step2Prompt string
		step2SawF1  bool
	)
	step1Drv := &scriptedDriver{
		id: "coder",
		fn: func(_ context.Context, spec driver.RunSpec, emit func(driver.Event)) {
			if spec.Workdir != "" {
				if wErr := os.WriteFile(filepath.Join(spec.Workdir, "step1_artifact.txt"), []byte("from-step-1\n"), 0o600); wErr != nil {
					t.Errorf("write step1_artifact.txt: %v", wErr)
				}
			}
			emit(driver.Event{
				Kind:          "terminal",
				Summary:       "Created step1_artifact.txt",
				Terminal:      true,
				TerminalState: domain.RunStateSucceeded,
			})
		},
	}
	step2Drv := &scriptedDriver{
		id: "verifier",
		fn: func(_ context.Context, spec driver.RunSpec, emit func(driver.Event)) {
			_, statErr := os.Stat(filepath.Join(spec.Workdir, "step1_artifact.txt"))
			mu.Lock()
			step2Prompt = spec.Prompt
			step2SawF1 = statErr == nil
			mu.Unlock()
			emit(driver.Event{
				Kind:          "terminal",
				Summary:       "Verified step1_artifact.txt",
				Terminal:      true,
				TerminalState: domain.RunStateSucceeded,
			})
		},
	}

	agent := node.NewAgent(node.Config{
		NodeID:            "dag-node",
		NodeName:          "dag-node",
		HubRef:            "default",
		HubWSURL:          "ws://" + hub.addr + "/ws/node",
		NodeToken:         exchResp.NodeToken,
		HarnessInstances:  []string{"coder", "verifier"},
		CapacitySlots:     4,
		WorkspacesDir:     hubScope.WorkspacesPath,
		MinDiskFreeBytes:  1,
		HeartbeatInterval: 200 * time.Millisecond,
		ReconnectDelay:    100 * time.Millisecond,
	}, journal, map[string]driver.HarnessDriver{
		"coder":    step1Drv,
		"verifier": step2Drv,
	})

	nodeCtx, stopNode := context.WithCancel(context.Background())
	nodeDone := make(chan struct{})
	go func() {
		defer close(nodeDone)
		if rErr := agent.Run(nodeCtx); rErr != nil && !strings.Contains(rErr.Error(), "context canceled") {
			t.Errorf("agent.Run: %v", rErr)
		}
	}()
	defer func() {
		stopNode()
		<-nodeDone
	}()

	waitUntil(t, 5*time.Second, func() bool {
		nodes := doJSON[[]openapi.NodeDTO](t, http.MethodGet, "http://"+hub.addr+"/api/v1/nodes", ownerTok, nil, http.StatusOK)
		return len(nodes) == 1 && nodes[0].State == string(domain.NodeStateOnline)
	})

	matter := doJSON[openapi.MatterDTO](t, http.MethodPost, "http://"+hub.addr+"/api/v1/matters", ownerTok, map[string]any{
		"title":  "DAG E2E test",
		"kind":   "coding",
		"intent": "Create and verify artifact across 2 DAG steps",
	}, http.StatusCreated)

	planResp := doJSON[openapi.PlanStepsResponse](t, http.MethodPost, "http://"+hub.addr+"/api/v1/matters/"+matter.Id+"/plan", ownerTok, map[string]any{
		"steps": []map[string]any{
			{
				"name":                "implement",
				"harness_instance_id": "coder",
				"prompt":              "Create step1_artifact.txt",
				"repo_dir":            repoDir,
				"base_ref":            "main",
				"fallback_harnesses":  []string{},
			},
			{
				"name":                "verify",
				"harness_instance_id": "verifier",
				"prompt":              "Verify step1_artifact.txt exists",
				"repo_dir":            repoDir,
				"base_ref":            "main",
				"depends_on":          []string{"implement"},
				"fallback_harnesses":  []string{},
			},
		},
	}, http.StatusCreated)
	if len(planResp.Steps) != 2 || len(planResp.DispatchedRuns) != 1 {
		t.Fatalf("expected 2 planned steps and 1 initial root run, got steps=%d runs=%d", len(planResp.Steps), len(planResp.DispatchedRuns))
	}

	var detail openapi.MatterDetailResponse
	waitUntil(t, 5*time.Second, func() bool {
		detail = doJSON[openapi.MatterDetailResponse](t, http.MethodGet, "http://"+hub.addr+"/api/v1/matters/"+matter.Id, ownerTok, nil, http.StatusOK)
		return len(detail.Runs) == 2 &&
			detail.Runs[1].State == string(domain.RunStateSucceeded) &&
			detail.Matter.State == string(domain.MatterStateVerifying)
	})

	mu.Lock()
	gotPrompt := step2Prompt
	sawF1 := step2SawF1
	mu.Unlock()
	if !sawF1 {
		t.Fatal("expected step 2 to share matter worktree and see step1_artifact.txt")
	}
	if !strings.Contains(gotPrompt, "step1_artifact.txt") {
		t.Fatalf("expected step 2 prompt to include step 1 ChangedFiles via ContextPack, got:\n%s", gotPrompt)
	}

	// Test Design Confirm gate + publish_html real endpoint!
	gate := doJSON[openapi.GateDTO](t, http.MethodPost, "http://"+hub.addr+"/api/v1/matters/"+matter.Id+"/design-confirm", ownerTok, map[string]any{
		"draft_title":   "Final Spec",
		"draft_summary": "Verified 2-step DAG pipeline with `step1_artifact.txt`.",
	}, http.StatusCreated)
	doJSON[openapi.GateDTO](t, http.MethodPost, "http://"+hub.addr+"/api/v1/gates/"+gate.Id+"/resolve", ownerTok, map[string]any{
		"chosen_option": "publish_html",
		"note":          "Publish for review",
	}, http.StatusOK)

	afterPublish := doJSON[openapi.MatterDetailResponse](t, http.MethodGet, "http://"+hub.addr+"/api/v1/matters/"+matter.Id, ownerTok, nil, http.StatusOK)
	if afterPublish.Matter.ContextPack == nil || afterPublish.Matter.ContextPack.Progress == nil || afterPublish.Matter.ContextPack.Progress.Artifacts == nil || len(*afterPublish.Matter.ContextPack.Progress.Artifacts) == 0 {
		t.Fatalf("expected published /p/ artifact in ContextPack, got %+v", afterPublish.Matter.ContextPack)
	}
	pubPath := (*afterPublish.Matter.ContextPack.Progress.Artifacts)[0]
	pubReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+hub.addr+pubPath, http.NoBody)
	if err != nil {
		t.Fatalf("new published req: %v", err)
	}
	pubResp, err := http.DefaultClient.Do(pubReq)
	if err != nil {
		t.Fatalf("get published html: %v", err)
	}
	defer func() {
		if cErr := pubResp.Body.Close(); cErr != nil {
			t.Errorf("close pubResp: %v", cErr)
		}
	}()
	if pubResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 at %s, got %d", pubPath, pubResp.StatusCode)
	}

	// Test alert storm dedup_key folding over HTTP POST /api/v1/events.
	ev1 := doJSON[openapi.EventDTO](t, http.MethodPost, "http://"+hub.addr+"/api/v1/events", ownerTok, map[string]any{
		"source":    "alertmanager",
		"kind":      "alert.oom",
		"dedup_key": "k8s-pod-api:oom",
		"summary":   "Pod api OOMKilled",
	}, http.StatusAccepted)
	ev2 := doJSON[openapi.EventDTO](t, http.MethodPost, "http://"+hub.addr+"/api/v1/events", ownerTok, map[string]any{
		"source":    "alertmanager",
		"kind":      "alert.oom",
		"dedup_key": "k8s-pod-api:oom",
		"summary":   "Pod api OOMKilled again",
	}, http.StatusAccepted)
	if ev1.MatterId == nil || *ev1.MatterId == "" || ev2.MatterId == nil || *ev2.MatterId != *ev1.MatterId {
		t.Fatalf("expected alert dedup folding into single Matter, ev1=%+v ev2=%+v", ev1.MatterId, ev2.MatterId)
	}
}
