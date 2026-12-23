package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/version"
)

func TestNodeRegisterProtocolVersionEnforcement(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)
	tok := "alex_node_proto_test_tok"
	n := domain.Node{
		ID:            "nod_proto",
		Name:          "proto-node",
		AuthTokenHash: store.HashToken(tok),
		Status:        domain.NodeOffline,
	}
	if err := h.store.UpsertNode(ctx, n); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(h.nodes.ServeWS))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	dial := func() *websocket.Conn {
		hdr := http.Header{}
		hdr.Set("Authorization", "Bearer "+tok)
		hdr.Set("X-Alex-Node-ID", string(n.ID))
		c, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: hdr})
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		return c
	}

	// 1. Mismatched protocol_version must be rejected.
	cBad := dial()
	defer func() { _ = cBad.Close(websocket.StatusNormalClosure, "done") }()
	badParams, _ := json.Marshal(protocol.NodeRegisterParams{
		ProtocolVersion: version.ProtocolVersion + 9,
		NodeName:        "proto-node",
	})
	frame, _ := json.Marshal(protocol.WireMessage{
		JSONRPC: "2.0",
		ID:      "reg_bad",
		Method:  protocol.MethodNodeRegister,
		Params:  badParams,
	})
	if err := cBad.Write(ctx, websocket.MessageText, frame); err != nil {
		t.Fatal(err)
	}
	_, respBytes, err := cBad.Read(ctx)
	if err != nil {
		t.Fatalf("expected error frame before close, got %v", err)
	}
	var resp protocol.WireMessage
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error == nil || !strings.Contains(resp.Error.Message, "protocol_version mismatch") {
		t.Fatalf("expected protocol_version mismatch error, got %+v", resp)
	}

	// 2. Missing (zero) protocol_version must also be rejected.
	cZero := dial()
	defer func() { _ = cZero.Close(websocket.StatusNormalClosure, "done") }()
	zeroParams, _ := json.Marshal(protocol.NodeRegisterParams{NodeName: "proto-node"})
	zFrame, _ := json.Marshal(protocol.WireMessage{
		JSONRPC: "2.0",
		ID:      "reg_zero",
		Method:  protocol.MethodNodeRegister,
		Params:  zeroParams,
	})
	if err := cZero.Write(ctx, websocket.MessageText, zFrame); err != nil {
		t.Fatal(err)
	}
	_, zRespBytes, err := cZero.Read(ctx)
	if err != nil {
		t.Fatalf("expected error frame for zero protocol_version: %v", err)
	}
	var zResp protocol.WireMessage
	_ = json.Unmarshal(zRespBytes, &zResp)
	if zResp.Error == nil || !strings.Contains(zResp.Error.Message, "protocol_version mismatch") {
		t.Fatalf("expected protocol_version mismatch for 0, got %+v", zResp)
	}

	// 3. Matching protocol_version must succeed.
	cOK := dial()
	defer func() { _ = cOK.Close(websocket.StatusNormalClosure, "done") }()
	okParams, _ := json.Marshal(protocol.NodeRegisterParams{
		ProtocolVersion: version.ProtocolVersion,
		NodeName:        "proto-node",
	})
	okFrame, _ := json.Marshal(protocol.WireMessage{
		JSONRPC: "2.0",
		ID:      "reg_ok",
		Method:  protocol.MethodNodeRegister,
		Params:  okParams,
	})
	if err := cOK.Write(ctx, websocket.MessageText, okFrame); err != nil {
		t.Fatal(err)
	}
	_, okRespBytes, err := cOK.Read(ctx)
	if err != nil {
		t.Fatalf("expected register ok frame: %v", err)
	}
	var okResp protocol.WireMessage
	_ = json.Unmarshal(okRespBytes, &okResp)
	if okResp.Error != nil {
		t.Fatalf("unexpected register error: %+v", okResp.Error)
	}
	var regRes protocol.NodeRegisterResult
	if err := json.Unmarshal(okResp.Result, &regRes); err != nil {
		t.Fatal(err)
	}
	if regRes.NodeID != n.ID || regRes.ProtocolVersion != version.ProtocolVersion {
		t.Fatalf("unexpected register result: %+v", regRes)
	}
}

func TestMCPGatewayRemoteFSAndDaemonEndToEnd(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	h := newTestHub(t)
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tok := "alex_node_fs_tok"
	n := domain.Node{
		ID:            "nod_remote",
		Name:          "mbp-test",
		AuthTokenHash: store.HashToken(tok),
		Status:        domain.NodeOffline,
	}
	if err := h.store.UpsertNode(ctx, n); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(h.nodes.ServeWS))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	scopeDir := t.TempDir()
	outsideFile := filepath.Join(t.TempDir(), "secret.txt")
	_ = os.WriteFile(outsideFile, []byte("OUTSIDE_SECRET"), 0o600)
	symlinkEscape := filepath.Join(scopeDir, "escape.txt")
	_ = os.Symlink(outsideFile, symlinkEscape)

	d, err := node.NewDaemon(ctx, node.DaemonConfig{
		NodeID:      string(n.ID),
		NodeName:    n.Name,
		NodeDir:     t.TempDir(),
		HubWSURL:    wsURL,
		BearerToken: tok,
		Adapters:    map[domain.HarnessKind]protocol.HarnessAdapter{domain.HarnessFake: adapter.NewFakeAdapter("")},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(context.Background()) }()
	go func() { _ = d.Run(ctx) }()

	wCtx, wCancel := context.WithTimeout(ctx, 5*time.Second)
	defer wCancel()
	if err := d.WaitConnected(wCtx); err != nil {
		t.Fatalf("daemon did not connect: %v", err)
	}

	per := domain.Persona{ID: "per_rw", AgentID: ag.ID, Name: "rw", ToolAllow: []string{"*"}}
	_ = h.store.CreatePersona(ctx, per)
	th := ownerToolThread(t, h, ag, per)
	sess, err := h.store.CreateSession(ctx, domain.Session{
		ID:         "ses_fs",
		ThreadID:   th.ID,
		NodeID:     n.ID,
		Harness:    domain.HarnessFake,
		ScopeRoots: []string{scopeDir},
	})
	if err != nil {
		t.Fatal(err)
	}

	dispatch := func(s domain.Session) {
		t.Helper()
		err := h.nodes.SendDispatch(ctx, n.ID, protocol.DispatchCommandParams{
			CommandID: domain.NewID("cmd"), SessionID: s.ID, ThreadID: s.ThreadID, Harness: s.Harness,
			CWD: scopeDir, ScopeRoots: s.ScopeRoots, PermissionMode: s.PermissionMode, UserPrompt: "[FAKE:SLOW]",
		})
		if err != nil {
			t.Fatal(err)
		}
		waitForCondition(t, 20*time.Second, func() bool { // tools are used by an executor that is at work
			now, err := h.store.GetSession(ctx, s.ID)
			return err == nil && now.CLISessionRef != ""
		}, "the turn never began")
	}
	dispatch(sess)
	// Write via remote Node RPC (execute directly since default policy is ask).
	targetFile := filepath.Join(scopeDir, "nested", "hello.txt")
	wArgs, _ := json.Marshal(map[string]string{"path": targetFile, "content": "REMOTE_OK"})
	wRes, err := h.gateway.execute(ctx, sess, th, domain.TrustDomainOwner, "alex_write_file_scoped", wArgs)
	if err != nil {
		t.Fatalf("alex_write_file_scoped failed: %v", err)
	}
	wMap := wRes.(map[string]any)
	if wMap["bytes_written"] != len("REMOTE_OK") {
		t.Fatalf("unexpected write result: %+v", wMap)
	}

	// Read back via MCPGateway.Handle -> NodeHub.ReadFile -> Daemon.
	rArgs, _ := json.Marshal(map[string]string{"path": targetFile})
	rResp := h.gateway.Handle(ctx, protocol.MCPProxyRequest{
		SessionID: sess.ID,
		NodeID:    n.ID,
		ToolName:  "alex_read_file_scoped",
		Arguments: rArgs,
	})
	if !rResp.Allowed || !strings.Contains(string(rResp.Result), "REMOTE_OK") {
		t.Fatalf("expected remote read allowed with REMOTE_OK, got %+v %s", rResp, string(rResp.Result))
	}

	// Test both enforcement points separately. Even direct Node RPCs must
	// respect the active dispatch, without trusting caller-supplied roots.
	plan, err := h.store.CreateSession(ctx, domain.Session{ID: "ses_plan", NodeID: n.ID, ThreadID: th.ID, Harness: domain.HarnessFake, ScopeRoots: []string{scopeDir}, PermissionMode: domain.PermPlan})
	if err != nil {
		t.Fatal(err)
	}
	dispatch(plan)
	if got := h.gateway.Handle(ctx, protocol.MCPProxyRequest{SessionID: plan.ID, NodeID: n.ID, ToolName: "alex_read_file_scoped", Arguments: rArgs}); !got.Allowed {
		t.Fatalf("plan read: %+v", got)
	}
	if got := h.gateway.Handle(ctx, protocol.MCPProxyRequest{SessionID: plan.ID, NodeID: n.ID, ToolName: "alex_write_file_scoped", Arguments: wArgs}); got.Allowed || got.NeedsAsk {
		t.Error("plan write should be denied before approval")
	}
	for _, sid := range []domain.SessionID{"ses_missing", plan.ID} {
		if _, err := h.nodes.WriteFile(ctx, n.ID, protocol.NodeFSWriteParams{SessionID: sid, ScopeRoots: []string{scopeDir}, Path: targetFile, Content: "unexpected"}); err == nil {
			t.Errorf("node allowed write for %s", sid)
		}
	}
	if _, err := h.nodes.ReadFile(ctx, n.ID, protocol.NodeFSReadParams{SessionID: "ses_missing", ScopeRoots: []string{scopeDir}, Path: targetFile}); err == nil {
		t.Error("unknown session read")
	}
	if _, err := h.nodes.ReadFile(ctx, n.ID, protocol.NodeFSReadParams{SessionID: plan.ID, ScopeRoots: []string{filepath.Dir(outsideFile)}, Path: outsideFile}); err == nil {
		t.Error("widened request escaped session roots")
	}
	if b, err := os.ReadFile(targetFile); err != nil || string(b) != "REMOTE_OK" {
		t.Error("file changed after rejected writes")
	}

	// Symlink escape MUST be rejected by Node!
	escArgs, _ := json.Marshal(map[string]string{"path": symlinkEscape})
	escResp := h.gateway.Handle(ctx, protocol.MCPProxyRequest{
		SessionID: sess.ID,
		NodeID:    n.ID,
		ToolName:  "alex_read_file_scoped",
		Arguments: escArgs,
	})
	if escResp.Allowed || strings.Contains(string(escResp.Result), "OUTSIDE_SECRET") {
		t.Fatalf("symlink escape was NOT blocked: %+v %s", escResp, string(escResp.Result))
	}

	// Gateway without NodeFSClient must NOT fall back to Hub os.ReadFile!
	standaloneGW := NewMCPGateway(h.store, h.vault)
	noFSResp := standaloneGW.Handle(ctx, protocol.MCPProxyRequest{
		SessionID: sess.ID,
		NodeID:    n.ID,
		ToolName:  "alex_read_file_scoped",
		Arguments: rArgs,
	})
	if noFSResp.Allowed || !strings.Contains(noFSResp.Reason, "not configured") {
		t.Fatalf("expected error without NodeFSClient (no Hub fallback), got %+v", noFSResp)
	}
}

func TestMCPGatewaySecretUseNeverLeaksAndSessionSend(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const secretVal = "sk-super-secret-value-987654321"
	if err := h.vault.SetSecret(ctx, "prod_api_key", "deploy", secretVal); err != nil {
		t.Fatal(err)
	}

	per := domain.Persona{ID: "per_sec", AgentID: ag.ID, Name: "sec", ToolAllow: []string{"*"}}
	_ = h.store.CreatePersona(ctx, per)
	th := ownerToolThread(t, h, ag, per)
	sess, _ := h.store.CreateSession(ctx, domain.Session{
		ID:       "ses_sec",
		ThreadID: th.ID,
		NodeID:   "nod_1",
		Harness:  domain.HarnessFake,
	})

	// Execute alex_secret_use directly (policy layer already verified ActionAsk in protocol_test).
	res, err := h.gateway.execute(ctx, sess, th, domain.TrustDomainOwner, "alex_secret_use", json.RawMessage(`{"name":"prod_api_key"}`))
	if err != nil {
		t.Fatalf("alex_secret_use: %v", err)
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), secretVal) || strings.Contains(string(raw), "super-secret") || strings.Contains(string(raw), "987654") {
		t.Fatalf("secret leaked in MCP output: %s", string(raw))
	}
	if !strings.Contains(string(raw), `"verified":true`) || !strings.Contains(string(raw), `"redacted":true`) {
		t.Fatalf("unexpected alex_secret_use output: %s", string(raw))
	}

	// Missing secret must fail cleanly.
	if _, err := h.gateway.execute(ctx, sess, th, domain.TrustDomainOwner, "alex_secret_use", json.RawMessage(`{"name":"does_not_exist"}`)); err == nil {
		t.Fatal("expected error for missing secret")
	}

	// hub.New wires the default session sender; unknown target returns not found.
	respMissingTarget := h.gateway.Handle(ctx, protocol.MCPProxyRequest{
		SessionID: sess.ID,
		NodeID:    "nod_1",
		ToolName:  "alex_session_send",
		Arguments: json.RawMessage(`{"session_id":"ses_target","message":"hello peer"}`),
	})
	if respMissingTarget.Allowed || !strings.Contains(respMissingTarget.Reason, "not found") {
		t.Fatalf("expected missing target session error from wired sender, got %+v", respMissingTarget)
	}

	// alex_session_send explicitly unconfigured -> clear error.
	h.gateway.SetSessionSender(nil)
	respUnconf := h.gateway.Handle(ctx, protocol.MCPProxyRequest{
		SessionID: sess.ID,
		NodeID:    "nod_1",
		ToolName:  "alex_session_send",
		Arguments: json.RawMessage(`{"session_id":"ses_target","message":"hello peer"}`),
	})
	if respUnconf.Allowed || !strings.Contains(respUnconf.Reason, "not configured") {
		t.Fatalf("expected unconfigured session_send error, got %+v", respUnconf)
	}

	// Wire SessionSender callback and verify dispatch.
	var gotTarget domain.SessionID
	var gotMsg string
	h.gateway.SetSessionSender(func(_ context.Context, from domain.Session, target domain.SessionID, message string) (map[string]any, error) {
		if from.ID != sess.ID {
			return nil, fmt.Errorf("unexpected sender %s", from.ID)
		}
		gotTarget = target
		gotMsg = message
		return map[string]any{"target_session_id": target, "steered": true}, nil
	})
	respSend := h.gateway.Handle(ctx, protocol.MCPProxyRequest{
		SessionID: sess.ID,
		NodeID:    "nod_1",
		ToolName:  "alex_session_send",
		Arguments: json.RawMessage(`{"session_id":"ses_target","message":"ping peer"}`),
	})
	if !respSend.Allowed || gotTarget != "ses_target" || gotMsg != "ping peer" {
		t.Fatalf("unexpected session_send result: resp=%+v target=%q msg=%q", respSend, gotTarget, gotMsg)
	}
}

func TestWorkdirLockerFIFOAndCancellation(t *testing.T) {
	if !ShouldUseWorktree(true, 1, true) {
		t.Fatal("git concurrent write must use worktree")
	}
	if ShouldUseWorktree(false, 1, true) {
		t.Fatal("non-git concurrent write must NOT use worktree")
	}

	l := NewWorkdirLocker()
	key := WorkdirLockKey("nod_1", "/tmp/non-git/../non-git")
	if key != "nod_1|/tmp/non-git" {
		t.Fatalf("unexpected canonical key: %q", key)
	}

	// TryAcquire + re-entrancy.
	rel1, ok := l.TryAcquire(key, "ses_1")
	if !ok {
		t.Fatal("expected TryAcquire success")
	}
	rel1b, ok := l.TryAcquire(key, "ses_1")
	if !ok {
		t.Fatal("expected re-entrant TryAcquire success")
	}
	if _, ok := l.TryAcquire(key, "ses_2"); ok {
		t.Fatal("expected ses_2 rejected while ses_1 holds lock")
	}

	// Queue ses_2 then ses_3; cancel ses_cancel in between.
	order := make([]string, 0, 2)
	var omu sync.Mutex
	acquired2 := make(chan struct{})
	done := make(chan struct{}, 3)

	go func() {
		rel, queued, err := l.Acquire(context.Background(), key, "ses_2")
		if err != nil || !queued {
			t.Errorf("ses_2 acquire: queued=%v err=%v", queued, err)
			return
		}
		close(acquired2)
		omu.Lock()
		order = append(order, "ses_2")
		omu.Unlock()
		time.Sleep(15 * time.Millisecond)
		rel()
		done <- struct{}{}
	}()

	waitForQueue := func(want int) {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if l.QueueLen(key) >= want {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for queue len >= %d (got %d)", want, l.QueueLen(key))
	}
	waitForQueue(1)

	cCtx, cCancel := context.WithCancel(context.Background())
	go func() {
		_, _, err := l.Acquire(cCtx, key, "ses_cancel")
		if err == nil {
			t.Errorf("expected canceled error for ses_cancel")
		}
		done <- struct{}{}
	}()
	waitForQueue(2)

	go func() {
		rel, queued, err := l.Acquire(context.Background(), key, "ses_3")
		if err != nil || !queued {
			t.Errorf("ses_3 acquire: queued=%v err=%v", queued, err)
			return
		}
		omu.Lock()
		order = append(order, "ses_3")
		omu.Unlock()
		rel()
		done <- struct{}{}
	}()
	waitForQueue(3)

	cCancel()
	<-done // Wait for ses_cancel to exit queue.

	// Releasing only one re-entrant hold must NOT unlock yet.
	rel1b()
	if h, held := l.Holder(key); !held || h != "ses_1" {
		t.Fatalf("expected ses_1 still holding lock after 1 of 2 releases, got %q held=%v", h, held)
	}
	// Idempotent double call on rel1b must also not release ses_1.
	rel1b()
	if h, held := l.Holder(key); !held || h != "ses_1" {
		t.Fatalf("double release should be no-op, got %q held=%v", h, held)
	}

	rel1()
	<-acquired2
	<-done
	<-done

	omu.Lock()
	gotOrder := strings.Join(order, ",")
	omu.Unlock()
	if gotOrder != "ses_2,ses_3" {
		t.Fatalf("expected FIFO order ses_2,ses_3, got %q", gotOrder)
	}
	if len(l.ActiveLocks()) != 0 {
		t.Fatalf("expected no leaked locks, got %+v", l.ActiveLocks())
	}
}

func TestSelectorSkipsUnhealthyAndPicksLeastBusyL1(t *testing.T) {
	nodes := []domain.Node{
		{
			ID: "n_degraded", Name: "deg", Isolation: domain.IsolationL1, ActiveSlots: 0,
			Harnesses: []domain.NodeHarness{{Harness: domain.HarnessCodex, Status: "degraded"}},
		},
		{
			ID: "n_busy", Name: "busy", Isolation: domain.IsolationL1, ActiveSlots: 2,
			Harnesses: []domain.NodeHarness{{Harness: domain.HarnessCodex, Status: "ready"}},
		},
		{
			ID: "n_free", Name: "free", Isolation: domain.IsolationL1, ActiveSlots: 1,
			Harnesses: []domain.NodeHarness{{Harness: domain.HarnessCodex, Status: "ready"}},
		},
		{
			ID: "n_l0", Name: "l0", Isolation: domain.IsolationL0, ActiveSlots: 0,
			Harnesses: []domain.NodeHarness{{Harness: domain.HarnessCodex, Status: "ready"}},
		},
	}
	picked, err := SelectNodeForTask(nodes, func(domain.NodeID) bool { return true }, SelectionRequest{
		Harness:   domain.HarnessCodex,
		Isolation: domain.IsolationL1,
	})
	if err != nil {
		t.Fatalf("SelectNodeForTask: %v", err)
	}
	if picked.ID != "n_free" {
		t.Fatalf("expected n_free (ready L1 least busy), got %+v", picked.ID)
	}
}

func TestMCPGatewayApprovedGrantOneShot(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.vault.SetSecret(ctx, "api_tok", "prod", "sk-never-leak-this-secret-12345"); err != nil {
		t.Fatal(err)
	}
	per := domain.Persona{ID: "per_gr", AgentID: ag.ID, Name: "gr", ToolAllow: []string{"*"}}
	_ = h.store.CreatePersona(ctx, per)
	th := ownerToolThread(t, h, ag, per)
	sess, _ := h.store.CreateSession(ctx, domain.Session{
		ID:       "ses_gr",
		ThreadID: th.ID,
		NodeID:   "nod_gr",
		Harness:  domain.HarnessFake,
	})

	req := protocol.MCPProxyRequest{
		SessionID: sess.ID,
		NodeID:    sess.NodeID,
		ToolName:  "alex_secret_use",
		Arguments: json.RawMessage(`{"name":"api_tok"}`),
	}

	// 1. First call triggers ActionAsk and creates pending approval.
	r1 := h.gateway.Handle(ctx, req)
	if r1.Allowed || !r1.NeedsAsk {
		t.Fatalf("expected NeedsAsk on first call, got %+v", r1)
	}
	var askBody struct {
		ApprovalID domain.ApprovalID `json:"approval_id"`
	}
	if err := json.Unmarshal(r1.Result, &askBody); err != nil || askBody.ApprovalID == "" {
		t.Fatalf("missing approval_id: %s err=%v", string(r1.Result), err)
	}

	// 2. Approve the exact grant.
	if err := h.store.ResolveApproval(ctx, askBody.ApprovalID, domain.ApprovalApproved, "owner"); err != nil {
		t.Fatal(err)
	}

	// 3. Different secret name MUST NOT match the approved grant!
	rOther := h.gateway.Handle(ctx, protocol.MCPProxyRequest{
		SessionID: sess.ID,
		NodeID:    sess.NodeID,
		ToolName:  "alex_secret_use",
		Arguments: json.RawMessage(`{"name":"other_tok"}`),
	})
	if rOther.Allowed || !rOther.NeedsAsk {
		t.Fatalf("expected NeedsAsk for different secret name, got %+v", rOther)
	}

	// 4. Matching retry consumes the one-shot approval and executes cleanly.
	r2 := h.gateway.Handle(ctx, req)
	if !r2.Allowed || strings.Contains(string(r2.Result), "never-leak") {
		t.Fatalf("expected allowed redacted retry, got %+v %s", r2, string(r2.Result))
	}

	// 5. Third call MUST ask again (one-shot consumed!), even on a fresh MCPGateway instance (simulating Hub restart).
	restartedGW := NewMCPGateway(h.store, h.vault)
	r3 := restartedGW.Handle(ctx, req)
	if r3.Allowed || !r3.NeedsAsk {
		t.Fatalf("expected NeedsAsk after one-shot grant consumed across restart, got %+v", r3)
	}
}

// TestNodeHubWSRemoteFSReadNoDeadlock guards against the synchronous ServeWS read-loop deadlock:
// when a Node sends MethodNodeMCPProxy for alex_read_file_scoped, the Hub must dispatch it off
// the read loop so the nested Hub->Node MethodNodeFSRead RPC receives its reply on the same WS.
func TestNodeHubWSRemoteFSReadNoDeadlock(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	h := newTestHub(t)
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tok := "alex_node_ws_deadlock_tok"
	n := domain.Node{
		ID:            "nod_ws_fs",
		Name:          "ws-fs-node",
		AuthTokenHash: store.HashToken(tok),
		Status:        domain.NodeOffline,
	}
	if err := h.store.UpsertNode(ctx, n); err != nil {
		t.Fatal(err)
	}
	scopeDir := t.TempDir()
	targetFile := filepath.Join(scopeDir, "proof.txt")
	per := domain.Persona{ID: "per_ws_rw", AgentID: ag.ID, Name: "ws_rw", ToolAllow: []string{"*"}}
	_ = h.store.CreatePersona(ctx, per)
	th := ownerToolThread(t, h, ag, per)
	sess, err := h.store.CreateSession(ctx, domain.Session{
		ID:         "ses_ws_fs",
		ThreadID:   th.ID,
		NodeID:     n.ID,
		Harness:    domain.HarnessFake,
		ScopeRoots: []string{scopeDir},
	})
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(h.Handler())
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/node"

	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Authorization":    []string{"Bearer " + tok},
			"X-Alex-Node-ID":   []string{string(n.ID)},
			"X-Alex-Node-Name": []string{n.Name},
		},
	})
	if resp != nil && resp.Body != nil {
		defer func() { _ = resp.Body.Close() }()
	}
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

	writeWire := func(msg protocol.WireMessage) {
		t.Helper()
		if msg.JSONRPC == "" {
			msg.JSONRPC = "2.0"
		}
		b, err := json.Marshal(msg)
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.Write(ctx, websocket.MessageText, b); err != nil {
			t.Fatalf("ws write %s: %v", msg.Method, err)
		}
	}

	regBytes, _ := json.Marshal(protocol.NodeRegisterParams{
		NodeName:        n.Name,
		ProtocolVersion: version.ProtocolVersion,
		Harnesses:       []domain.NodeHarness{{Harness: domain.HarnessFake, Status: "ready"}},
	})
	writeWire(protocol.WireMessage{ID: "reg_1", Method: protocol.MethodNodeRegister, Params: regBytes})

	// Wait for register ACK before sending MCP proxy request.
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read register ack: %v", err)
		}
		var msg protocol.WireMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		if msg.ID == "reg_1" {
			if msg.Error != nil {
				t.Fatalf("register rejected: %+v", msg.Error)
			}
			break
		}
	}

	argsBytes, _ := json.Marshal(map[string]string{"path": targetFile})
	proxyParams, _ := json.Marshal(protocol.MCPProxyRequest{
		SessionID: sess.ID,
		NodeID:    n.ID,
		ToolName:  "alex_read_file_scoped",
		Arguments: argsBytes,
	})
	writeWire(protocol.WireMessage{ID: "mcp_1", Method: protocol.MethodNodeMCPProxy, Params: proxyParams})

	sawFSRead := false
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("ws read waiting for mcp_1 (sawFSRead=%v): %v", sawFSRead, err)
		}
		var msg protocol.WireMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		switch {
		case msg.Method == protocol.MethodNodeFSRead:
			sawFSRead = true
			resBytes, _ := json.Marshal(protocol.NodeFSReadResult{
				Path:    targetFile,
				Content: "LIVE_WS_NO_DEADLOCK",
			})
			writeWire(protocol.WireMessage{ID: msg.ID, Result: resBytes})
		case msg.ID == "mcp_1":
			var resp protocol.MCPProxyResponse
			if err := json.Unmarshal(msg.Result, &resp); err != nil {
				t.Fatalf("unmarshal mcp_1 result: %v", err)
			}
			if !sawFSRead {
				t.Fatal("expected Hub to issue MethodNodeFSRead over the same WS")
			}
			if !resp.Allowed || !strings.Contains(string(resp.Result), "LIVE_WS_NO_DEADLOCK") {
				t.Fatalf("unexpected mcp_1 response: %+v raw=%s", resp, string(resp.Result))
			}
			return
		}
	}
}

func TestApprovalBindsExactAction(t *testing.T) {
	for _, tc := range []struct{ tool, approved, changed string }{
		{"alex_kb_forget", `{"doc_id":"d","purge":false}`, `{"doc_id":"d","purge":true}`},
		{"alex_secret_use", `{"name":"qa","purpose":"inspect"}`, `{"name":"qa","purpose":"deploy"}`},
		{"alex_write_file_scoped", `{"path":"/tmp/test","content":"a"}`, `{"path":"/tmp/test","content":"b"}`},
	} {
		if !grantArgsMatch(tc.tool, json.RawMessage(tc.approved), json.RawMessage(tc.approved)) || grantArgsMatch(tc.tool, json.RawMessage(tc.approved), json.RawMessage(tc.changed)) {
			t.Errorf("%s: changed action reused approval", tc.tool)
		}
	}
}
