package server_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/driver"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/vault"
)

type spyCloseoutDriver struct {
	mu             sync.Mutex
	seenSecretEnvs []map[string]string
	askPermission  bool
	permWaiters    map[string]chan string
	permResults    []string
}

func (d *spyCloseoutDriver) Start(ctx context.Context, spec driver.RunSpec) (driver.Handle, error) {
	copied := make(map[string]string, len(spec.SecretEnv))
	for k, v := range spec.SecretEnv {
		copied[k] = v
	}
	d.mu.Lock()
	d.seenSecretEnvs = append(d.seenSecretEnvs, copied)
	ask := d.askPermission
	if d.permWaiters == nil {
		d.permWaiters = make(map[string]chan string)
	}
	reqID := "req-" + spec.RunID
	var waitCh chan string
	if ask {
		waitCh = make(chan string, 1)
		d.permWaiters[spec.RunID+"|"+reqID] = waitCh
	}
	d.mu.Unlock()

	ch := make(chan driver.Event, 8)
	go func() {
		defer close(ch)
		ch <- driver.Event{
			Kind:       "started",
			Summary:    "spy driver started",
			OccurredAt: time.Now().UTC(),
		}
		if ask {
			ch <- driver.Event{
				Kind:    "permission_request",
				Summary: "Approve destructive shell command",
				PermissionRequest: &driver.PermissionPrompt{
					RequestID: reqID,
					ToolName:  "bash",
					Summary:   "Run migration script",
					Options: []driver.PermissionOption{
						{ID: "allow_once", Label: "Allow Once", Kind: "allow_once"},
						{ID: "reject_once", Label: "Deny", Kind: "reject_once"},
					},
				},
				OccurredAt: time.Now().UTC(),
			}
			select {
			case opt := <-waitCh:
				d.mu.Lock()
				d.permResults = append(d.permResults, opt)
				d.mu.Unlock()
			case <-ctx.Done():
				return
			}
		}
		ch <- driver.Event{
			Kind:          "terminal",
			Summary:       "spy driver succeeded",
			Terminal:      true,
			TerminalState: domain.RunStateSucceeded,
			OccurredAt:    time.Now().UTC(),
		}
	}()
	return &spyHandle{ch: ch}, nil
}

func (d *spyCloseoutDriver) Send(_ context.Context, _, _ string) error   { return nil }
func (d *spyCloseoutDriver) Cancel(_ context.Context, _, _ string) error { return nil }
func (d *spyCloseoutDriver) ResolvePermission(_ context.Context, runID, reqID, option, _ string) error {
	d.mu.Lock()
	ch, ok := d.permWaiters[runID+"|"+reqID]
	if ok {
		delete(d.permWaiters, runID+"|"+reqID)
	}
	d.mu.Unlock()
	if ok {
		ch <- option
	}
	return nil
}
func (d *spyCloseoutDriver) Probe(_ context.Context) (driver.ProbeResult, error) {
	return driver.ProbeResult{HarnessInstanceID: "spy", Available: true, Version: "1.0.0"}, nil
}

type spyHandle struct{ ch chan driver.Event }

func (h *spyHandle) Events() <-chan driver.Event { return h.ch }

func TestM1CloseoutSecretInjectionAndPermissionRelay(t *testing.T) {
	ctx := context.Background()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hub := startTestHub(t, home, "127.0.0.1:0")
	defer hub.stop()
	hubAddr := hub.addr

	scope := domain.DefaultAuthScope()
	auth := vault.NewAuthService(hub.store.Auth())
	ownerTok, err := auth.IssueAccessToken(ctx, scope, "closeout-owner", []string{"*"}, 0)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	// Pair & connect a live Node hosting our spyCloseoutDriver.
	pairResp := doJSON[openapi.CreatePairingTokenResponse](t, http.MethodPost, "http://"+hubAddr+"/api/v1/nodes/pair/tokens", ownerTok, map[string]any{
		"node_name":   "Closeout Node",
		"ttl_seconds": 300,
	}, http.StatusCreated)
	exchResp := doJSON[openapi.ExchangePairingTokenResponse](t, http.MethodPost, "http://"+hubAddr+"/api/v1/nodes/pair/exchange", "", map[string]any{
		"pairing_token": pairResp.PairingToken,
		"node_id":       "closeout-node",
	}, http.StatusOK)

	nodeRoot, err := home.OpenNode("closeout-node", false)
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

	spy := &spyCloseoutDriver{}
	agent := node.NewAgent(node.Config{
		NodeID:           "closeout-node",
		NodeName:         "Closeout Node",
		HubWSURL:         "ws://" + hubAddr + "/ws/node",
		NodeToken:        exchResp.NodeToken,
		HarnessInstances: []string{"spy"},
		CapacitySlots:    4,
	}, journal, map[string]driver.HarnessDriver{"spy": spy})

	nodeCtx, stopNode := context.WithCancel(ctx)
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
		nodes := doJSON[[]openapi.NodeDTO](t, http.MethodGet, "http://"+hubAddr+"/api/v1/nodes", ownerTok, nil, http.StatusOK)
		return len(nodes) == 1 && nodes[0].State == string(domain.NodeStateOnline)
	})

	// === Part 1: One-Time Vault Secret Injection with Zero Disk/DB Leakage ===
	const secretPlain = "sk_secret_zero_leak_9981"
	doJSON[map[string]any](t, http.MethodPost, "http://"+hubAddr+"/api/v1/vault/secrets", ownerTok, map[string]any{
		"space_id":    "personal",
		"name":        "DEPLOY_API_KEY",
		"description": "One-time deploy key",
		"value":       secretPlain,
	}, http.StatusCreated)

	matter := doJSON[openapi.MatterDTO](t, http.MethodPost, "http://"+hubAddr+"/api/v1/matters", ownerTok, map[string]any{
		"title":  "M1 Closeout Verification",
		"intent": "Verify one-time secret injection and awaiting_approval relay",
	}, http.StatusCreated)

	// Open & approve a secret_grant Gate.
	secGate, err := hub.eng.RequestSecretGrant(ctx, scope, matter.Id, "personal", "DEPLOY_API_KEY", "Need key for deploy step")
	if err != nil {
		t.Fatalf("RequestSecretGrant: %v", err)
	}
	doJSON[openapi.GateDTO](t, http.MethodPost, "http://"+hubAddr+"/api/v1/gates/"+secGate.ID+"/resolve", ownerTok, map[string]any{
		"chosen_option": "approve_once",
	}, http.StatusOK)

	// Run #1 must receive DEPLOY_API_KEY ephemerally in SecretEnv.
	run1 := doJSON[openapi.RunDTO](t, http.MethodPost, "http://"+hubAddr+"/api/v1/matters/"+matter.Id+"/dispatch", ownerTok, map[string]any{
		"step_name":           "use_secret",
		"harness_instance_id": "spy",
		"prompt":              "deploy with secret",
	}, http.StatusAccepted)
	waitUntil(t, 5*time.Second, func() bool {
		insp := doJSON[openapi.InspectRunResponse](t, http.MethodGet, "http://"+hubAddr+"/api/v1/runs/"+run1.Id+"/inspect", ownerTok, nil, http.StatusOK)
		return insp.Run.State == string(domain.RunStateSucceeded)
	})

	// Run #2 on the same Matter must NOT receive DEPLOY_API_KEY (strictly one-time consumption!).
	run2 := doJSON[openapi.RunDTO](t, http.MethodPost, "http://"+hubAddr+"/api/v1/matters/"+matter.Id+"/dispatch", ownerTok, map[string]any{
		"step_name":           "after_secret",
		"harness_instance_id": "spy",
		"prompt":              "normal follow-up without secret",
	}, http.StatusAccepted)
	waitUntil(t, 5*time.Second, func() bool {
		insp := doJSON[openapi.InspectRunResponse](t, http.MethodGet, "http://"+hubAddr+"/api/v1/runs/"+run2.Id+"/inspect", ownerTok, nil, http.StatusOK)
		return insp.Run.State == string(domain.RunStateSucceeded)
	})

	spy.mu.Lock()
	if len(spy.seenSecretEnvs) != 2 {
		spy.mu.Unlock()
		t.Fatalf("expected 2 spy runs, got %d", len(spy.seenSecretEnvs))
	}
	if spy.seenSecretEnvs[0]["DEPLOY_API_KEY"] != secretPlain {
		spy.mu.Unlock()
		t.Fatalf("run #1 missing approved secret env: %+v", spy.seenSecretEnvs[0])
	}
	if len(spy.seenSecretEnvs[1]) != 0 {
		spy.mu.Unlock()
		t.Fatalf("run #2 should NOT receive one-time secret again: %+v", spy.seenSecretEnvs[1])
	}
	spy.mu.Unlock()

	// Verify secret plaintext NEVER leaked into Hub SQLite DB or Node local journal DB!
	for _, dbFile := range []string{hub.hubRoot.DBPath(), hubScope.JournalDBPath} {
		raw, rErr := os.ReadFile(dbFile)
		if rErr != nil {
			t.Fatalf("read %s: %v", dbFile, rErr)
		}
		if bytes.Contains(raw, []byte(secretPlain)) {
			t.Fatalf("SECURITY VIOLATION: secret plaintext leaked into %s", dbFile)
		}
	}

	// === Part 2: Run == awaiting_approval Permission Relay & Hard Invariant #4 Guard ===
	spy.mu.Lock()
	spy.askPermission = true
	spy.mu.Unlock()

	run3 := doJSON[openapi.RunDTO](t, http.MethodPost, "http://"+hubAddr+"/api/v1/matters/"+matter.Id+"/dispatch", ownerTok, map[string]any{
		"step_name":           "needs_approval",
		"harness_instance_id": "spy",
		"prompt":              "run gated command",
	}, http.StatusAccepted)

	// Wait for Run #3 to enter awaiting_approval and open a high_risk_tool Gate.
	var permGate openapi.GateDTO
	waitUntil(t, 5*time.Second, func() bool {
		insp := doJSON[openapi.InspectRunResponse](t, http.MethodGet, "http://"+hubAddr+"/api/v1/runs/"+run3.Id+"/inspect", ownerTok, nil, http.StatusOK)
		if insp.Run.State != string(domain.RunStateAwaitingApproval) {
			return false
		}
		gates := doJSON[[]openapi.GateDTO](t, http.MethodGet, "http://"+hubAddr+"/api/v1/gates", ownerTok, nil, http.StatusOK)
		for _, g := range gates {
			if g.RunId != nil && *g.RunId == run3.Id && g.Kind == string(domain.GateKindHighRiskTool) {
				permGate = g
				return true
			}
		}
		return false
	})

	// Hard Invariant #4: injecting a new Run while awaiting_approval must be rejected with ErrAwaitingApproval!
	_, _, injErr := hub.eng.DispatchRun(ctx, scope, matter.Id, engine.DispatchRunInput{
		StepName:          "illegal_inject",
		HarnessInstanceID: "spy",
		Prompt:            "try to bypass approval",
	})
	if !errors.Is(injErr, domain.ErrAwaitingApproval) {
		t.Fatalf("expected ErrAwaitingApproval while Run == awaiting_approval, got %v", injErr)
	}

	// Resolve Gate -> Hub relays ResolvePermissionCommand to Node -> Run resumes and completes!
	doJSON[openapi.GateDTO](t, http.MethodPost, "http://"+hubAddr+"/api/v1/gates/"+permGate.Id+"/resolve", ownerTok, map[string]any{
		"chosen_option": "allow_once",
	}, http.StatusOK)

	waitUntil(t, 5*time.Second, func() bool {
		insp := doJSON[openapi.InspectRunResponse](t, http.MethodGet, "http://"+hubAddr+"/api/v1/runs/"+run3.Id+"/inspect", ownerTok, nil, http.StatusOK)
		return insp.Run.State == string(domain.RunStateSucceeded)
	})

	spy.mu.Lock()
	gotPerm := strings.Join(spy.permResults, ",")
	spy.mu.Unlock()
	if gotPerm != "allow_once" {
		t.Fatalf("expected driver ResolvePermission to receive allow_once, got %q", gotPerm)
	}

	// Verify Presence decision audit event was recorded when gates opened.
	events, err := hub.store.Events().QueryEvents(ctx, scope, domain.EventQuery{
		MatterID: matter.Id,
		Limit:    100,
	})
	if err != nil {
		t.Fatalf("QueryEvents: %v", err)
	}
	foundPresenceAudit := false
	for _, ev := range events {
		if ev.Kind == "decision.presence.evaluated" {
			foundPresenceAudit = true
			break
		}
	}
	if !foundPresenceAudit {
		t.Fatalf("expected decision.presence.evaluated audit event for opened gates")
	}
}
