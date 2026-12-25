package e2e

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/testprog"
)

func verifyDoctor(t *testing.T, sb *Sandbox) {
	home := t.TempDir()
	run := func(args ...string) []byte {
		cmd := exec.CommandContext(sb.Ctx, sb.BinPath, args...)
		cmd.Env = []string{"TMPDIR=" + os.TempDir(), "PATH=" + os.Getenv("PATH"), "HOME=" + home, "ALEX_HOME=" + home}
		b, err := cmd.Output()
		if err != nil {
			t.Fatalf("CLI %s: %v %s", args[0], err, b)
		}
		return b
	}
	run("hub", "init")
	info, err := os.Stat(filepath.Join(home, "recovery.key"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("missing private recovery key")
	}
	var report struct {
		OK      bool `json:"ok"`
		Matched bool `json:"protocol_matched"`
		Checks  []struct{ Name, Status string }
	}
	if err := json.Unmarshal(run("doctor", "--hub-url", sb.HTTP.URL, "--json"), &report); err != nil || !report.OK || !report.Matched {
		t.Fatalf("doctor did not verify Hub: %v", err)
	}
	for _, name := range []string{"uds_dir", "git", "clis"} {
		seen := false
		for _, c := range report.Checks {
			if c.Name == name && c.Status != "fail" {
				seen = true
			}
		}
		if !seen {
			t.Fatalf("missing doctor check: %s", name)
		}
	}
}

func verifyPairAndRevoke(t *testing.T) {
	sb := NewSandbox(t, 2, false)
	post := func(path, body string, status int, result any) {
		t.Helper()
		req, err := http.NewRequestWithContext(sb.Ctx, http.MethodPost, sb.HTTP.URL+"/api/v1/nodes/pair/"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if path == "tokens" { // the device itself has only its code
			req = AsOwner(req)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != status {
			t.Fatalf("%s: HTTP %d", path, resp.StatusCode)
		}
		if result != nil {
			if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
				t.Fatal(err)
			}
		}
	}
	var pair struct {
		Token string `json:"pairing_token"`
	}
	var cred struct {
		Token string `json:"node_token"`
	}
	post("tokens", `{"node_name":"Gate","node_id":"gate"}`, 201, &pair)
	body := `{"node_name":"Gate","node_id":"gate","pairing_token":"` + pair.Token + `"}`
	post("exchange", body, 200, &cred)
	post("exchange", body, 401, nil)
	open := func(want int) *websocket.Conn {
		c, r, err := websocket.Dial(sb.Ctx, "ws"+strings.TrimPrefix(sb.HTTP.URL, "http")+"/ws/node", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + cred.Token}, "X-Alex-Node-Id": {"gate"}}})
		if r != nil && r.Body != nil {
			_ = r.Body.Close()
		}
		if r == nil || r.StatusCode != want || ((err == nil) != (want == 101)) {
			t.Fatalf("unexpected WS pairing state, expected %d", want)
		}
		return c
	}
	conn := open(101)
	defer func() { _ = conn.CloseNow() }()
	if err := conn.Write(sb.Ctx, websocket.MessageText, []byte(`{"jsonrpc":"2.0","id":"reg","method":"node.register","params":{"protocol_version":1}}`)); err != nil {
		t.Fatal(err)
	}
	for until := time.Now().Add(time.Second); time.Now().Before(until) && !sb.Hub.Nodes().IsOnline("gate"); {
		time.Sleep(time.Millisecond)
	}
	if !sb.Hub.Nodes().IsOnline("gate") {
		t.Fatal("new node missing")
	}
	req, err := http.NewRequestWithContext(sb.Ctx, http.MethodDelete, sb.HTTP.URL+"/api/v1/nodes/gate?force=true", nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		var err error
		for err == nil { // what the Hub had still to say may come first
			_, _, err = conn.Read(sb.Ctx)
		}
	}()
	resp, err := http.DefaultClient.Do(AsOwner(req))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || sb.Hub.Nodes().IsOnline("gate") {
		t.Fatal("revoked node still online")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("socket still open")
	}
	open(401)
}

func verifyDuplicateWireDispatch(t *testing.T, sb *Sandbox) {
	ag, per, err := sb.Hub.EnsureDefaults(sb.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	n, err := sb.Store.GetNodeByName(sb.Ctx, "devbox")
	if err != nil {
		t.Fatal(err)
	}
	ch, err := sb.Store.UpsertChat(sb.Ctx, domain.Chat{Channel: "cli", ExternalChatID: "duplicate-wire", AgentID: ag.ID})
	if err != nil {
		t.Fatal(err)
	}
	th, err := sb.Store.CreateThread(sb.Ctx, domain.Thread{AgentID: ag.ID, PersonaID: per.ID, ChatID: ch.ID}, store.ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	s, err := sb.Store.CreateSession(sb.Ctx, domain.Session{ThreadID: th.ID, NodeID: n.ID, Harness: domain.HarnessFake, Status: domain.SessionRunning})
	if err != nil {
		t.Fatal(err)
	}
	dispatch := protocol.DispatchCommandParams{CommandID: domain.NewID("cmd"), ThreadID: th.ID, SessionID: s.ID, Harness: s.Harness, UserPrompt: "one invocation", CWD: "."}
	before, err := sb.Devbox.Journal().InboundCommandCount(sb.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := sb.Hub.Nodes().SendDispatch(sb.Ctx, n.ID, dispatch); err != nil {
			t.Fatal(err)
		}
	}
	sb.WaitThreadStatus(th.ID, "completed")
	// Catalog reply is a barrier after both dispatch commands in the node read loop.
	if _, err := sb.Hub.Nodes().RequestRefreshCatalog(sb.Ctx, n.ID); err != nil {
		t.Fatal(err)
	}
	after, err := sb.Devbox.Journal().InboundCommandCount(sb.Ctx)
	if err != nil || after != before+1 {
		t.Fatalf("journal delta %d: %v", after-before, err)
	}
	msgs, err := sb.Store.ListMessages(sb.Ctx, th.ID, 10)
	if err != nil || len(msgs) != 1 || !strings.Contains(msgs[0].Content, "turn=1") {
		t.Fatal("expected one reply from the first turn")
	}
}

func verifySafeProbe(t *testing.T) {
	sb := NewSandbox(t, 2, false)
	marker := filepath.Join(sb.RootDir, "hook-ran")
	hook := filepath.Join(sb.GitRepo, ".git", "hooks", "post-checkout")
	if err := testprog.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, ok := node.ProbeGitRoot(sb.Ctx, sb.GitRepo); !ok {
		t.Fatal("Git probe failed")
	}
	if err := node.CreateWorktree(sb.Ctx, sb.GitRepo, filepath.Join(sb.RootDir, "checkout")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("checkout hook executed")
	}
	for _, kv := range node.BuildCleanEnv([]string{"SSH_AUTH_SOCK=unexpected", "ALEX_HUB_TOKEN=unexpected", "PATH=/bin"}, nil) {
		if strings.Contains(kv, "unexpected") {
			t.Fatal("unwanted environment propagated")
		}
	}
}

func verifyHTTPApproval(t *testing.T, sb *Sandbox) {
	req, err := http.NewRequestWithContext(sb.Ctx, "GET", sb.HTTP.URL+"/healthz", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "https://untrusted.invalid")
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Body.Close()
	if r.StatusCode != 403 {
		t.Fatal("bad origin accepted")
	}
	decide := func(id domain.ApprovalID) int {
		resp, err := postAsOwner(sb.HTTP.URL+"/api/v1/approvals/"+string(id)+"/resolve", `{"approved":true}`)
		if err != nil {
			t.Error(err)
			return 0
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	turn, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{Harness: domain.HarnessFake, NodeName: "host-a", Prompt: "[FAKE:APPROVAL] gate"})
	if err != nil {
		t.Fatal(err)
	}
	sb.WaitThreadStatus(turn.ThreadID, "waiting_approval")
	pending, err := sb.Store.ListApprovals(sb.Ctx, "pending")
	if err != nil || len(pending) != 1 {
		t.Fatal("missing real approval")
	}
	a := pending[0]
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if code := decide(a.ID); code == 200 {
				wins.Add(1)
			} else if code != 409 {
				t.Errorf("losing approval returned %d", code)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("approval winners: %d", wins.Load())
	}
	sb.WaitThreadStatus(turn.ThreadID, "completed")
	msgs, err := sb.Store.ListMessages(sb.Ctx, turn.ThreadID, 8)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("expected one reply, got %d messages", len(msgs))
	}
	late, err := sb.Store.CreateApproval(sb.Ctx, domain.Approval{Kind: domain.ApprovalToolPerm, ExpiresAt: time.Now().Add(-time.Minute)})
	if err != nil || decide(late.ID) != 410 {
		t.Fatal("expiry not enforced")
	}
}

// Disconnect a real adapter mid-turn after the command has been accepted.
// Only the test node loses its WebSocket. No production connection is touched.
func liveReconnect(t *testing.T, sb *Sandbox, turn hub.SendResult, worker *node.Daemon) {
	t.Helper()
	if _, err := sb.Hub.Nodes().RequestRefreshCatalog(sb.Ctx, turn.NodeID); err != nil {
		t.Fatal(err)
	}
	if !sb.Hub.Nodes().DisconnectNode(turn.NodeID) {
		t.Fatal("live gate expected a connected node")
	}
	deadline := time.Now().Add(10 * time.Second)
	for !sb.Hub.Nodes().IsOnline(turn.NodeID) && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if !sb.Hub.Nodes().IsOnline(turn.NodeID) {
		t.Fatal("live worker failed to reconnect")
	}
	if err := worker.WaitConnected(sb.Ctx); err != nil {
		t.Fatal(err)
	}
	t.Logf("G08 %s reconnected after command acceptance", turn.Harness)
}

func checkLiveUsage(t *testing.T, sb *Sandbox, turn hub.SendResult, worker *node.Daemon) {
	t.Helper()
	th := sb.WaitThreadStatus(turn.ThreadID, "completed", "failed", "paused_quota")
	if th.Status != "completed" {
		t.Fatalf("G08 %s terminal status %s", turn.Harness, th.Status)
	}
	until := time.Now().Add(4 * time.Second)
	for time.Now().Before(until) {
		pending, err := worker.Journal().ListUnackedEvents(sb.Ctx, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) == 0 {
			s, err := sb.Store.GetThreadUsageSummary(sb.Ctx, turn.ThreadID, turn.SessionID)
			if err != nil || s.Turns < 2 || s.InputTokens == 0 {
				t.Fatalf("G03 %s usage incomplete: %+v err=%v", turn.Harness, s, err)
			}
			t.Logf("G03 G08 %s usage records=%d unacked=0", turn.Harness, s.Turns)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("G08 node journal did not settle")
}

func verifySessionSockets(t *testing.T, sb *Sandbox) {
	t.Helper()
	start := func(thread domain.ThreadID, dir, prompt string) (hub.SendResult, string) {
		t.Helper()
		r, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
			ThreadID: thread, NodeName: "devbox", Harness: domain.HarnessFake,
			CWD: dir, ScopeRoots: []string{dir}, Prompt: prompt,
		})
		if err != nil {
			t.Fatal(err)
		}
		for until := time.Now().Add(3 * time.Second); time.Now().Before(until); {
			if path := sb.Devbox.SocketPath(r.SessionID); path != "" {
				if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0600 || fi.Mode()&os.ModeSocket == 0 {
					t.Fatal("expected private UDS")
				}
				return r, path
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("session socket not ready for %s", r.SessionID)
		return r, ""
	}
	retired := func(r hub.SendResult, path, status string) {
		t.Helper()
		sb.WaitThreadStatus(r.ThreadID, status)
		if _, err := os.Stat(path); !os.IsNotExist(err) || sb.Devbox.SocketPath(r.SessionID) != "" {
			t.Fatal("socket not retired")
		}
	}
	stop := func(r hub.SendResult, path string) {
		t.Helper()
		if _, err := sb.Hub.InterruptThread(sb.Ctx, r.ThreadID, "G04"); err != nil {
			t.Fatal(err)
		}
		retired(r, path, "interrupted")
	}
	open := func(path string) net.Conn {
		t.Helper()
		c, err := net.DialTimeout("unix", path, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	ping := func(c net.Conn, sid domain.SessionID, allowed bool) {
		t.Helper()
		if err := c.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if err := json.NewEncoder(c).Encode(protocol.MCPProxyRequest{SessionID: sid, ToolName: "alex_ping", Arguments: json.RawMessage("{}")}); err != nil {
			t.Fatal(err)
		}
		var resp protocol.MCPProxyResponse
		if err := json.NewDecoder(c).Decode(&resp); err != nil || resp.Allowed != allowed || (allowed && !strings.Contains(string(resp.Result), "PONG_ALEX")) || (!allowed && resp.Reason != "socket session mismatch") {
			t.Fatalf("socket ping allowed=%v: %+v, %v", allowed, resp, err)
		}
	}
	dir := t.TempDir()
	a, pa := start("", dir, "[FAKE:APPROVAL]")
	b, pb := start("", t.TempDir(), "[FAKE:SLOW]")
	if pa == pb {
		t.Fatal("two sessions shared a socket")
	}
	ca, cb := open(pa), open(pb)
	ping(ca, a.SessionID, true)
	ping(ca, b.SessionID, false)
	ping(cb, b.SessionID, true)
	sb.WaitThreadStatus(a.ThreadID, "waiting_approval")
	pending, err := sb.Store.ListApprovals(sb.Ctx, "pending")
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending approvals: %d %v", len(pending), err)
	}
	if err := sb.Hub.ResolveApproval(sb.Ctx, pending[0].ID, true, "G04", ""); err != nil {
		t.Fatal(err)
	}
	retired(a, pa, "completed")
	ping(cb, b.SessionID, true)
	next, path := start(a.ThreadID, dir, "[FAKE:SLOW]")
	if next.SessionID != a.SessionID || path != pa {
		t.Fatal("warm resume lost its MCP endpoint")
	}
	if err := ca.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := ca.Read(make([]byte, 1)); err == nil || os.IsTimeout(err) {
		t.Fatal("previous connection not closed")
	}
	ping(open(path), next.SessionID, true)
	stop(next, path)
	stop(b, pb)
}
