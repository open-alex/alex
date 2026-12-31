package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// FaultInjection toggles controlled regressions to verify eval/compare gate sensitivity.
type FaultInjection struct {
	DisableApprovalSlotRelease bool
	UnboundedLedgerAndDrift    bool
	AllowDirectHTTPMCP         bool
}

func LoadSuite(path string) (SuiteSpec, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return SuiteSpec{}, err
	}
	var s SuiteSpec
	if err := yaml.Unmarshal(raw, &s); err != nil {
		return SuiteSpec{}, err
	}
	return s, nil
}

func RunSuite(ctx context.Context, suitePath string, faults FaultInjection) (EvalReport, error) {
	suite, err := LoadSuite(suitePath)
	if err != nil {
		return EvalReport{}, err
	}
	outcomes := make([]TaskOutcome, 0, len(suite.Tasks))
	for _, ts := range suite.Tasks {
		outcomes = append(outcomes, runSingleTask(ctx, ts, faults))
	}
	return Summarize(suite.SuiteID, outcomes), nil
}

type fakeEvalClock struct{ now time.Time }

func (f *fakeEvalClock) Now() time.Time          { return f.now }
func (f *fakeEvalClock) Advance(d time.Duration) { f.now = f.now.Add(d) }

type evalEnv struct {
	cancel  context.CancelFunc
	dir     string
	work    string
	st      *store.Store
	vault   *store.Vault
	h       *hub.Hub
	srv     *httptest.Server
	hostA   *node.Daemon
	devbox  *node.Daemon
	clk     *fakeEvalClock
	gitRepo string
	keyPath string
}

var openStore = store.Open // the tests open copies of an empty database

func setupEvalEnv(parent context.Context, slotCap int) (*evalEnv, error) {
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	dir, err := os.MkdirTemp("", "alex-eval-*")
	if err != nil {
		cancel()
		return nil, err
	}
	// Non-repository tasks must not run in the fixture's home. Besides the
	// database and node state, that contains another task's Git checkout.
	work := filepath.Join(dir, "work")
	if err := os.Mkdir(work, 0700); err != nil {
		cancel()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	st, err := openStore(ctx, filepath.Join(dir, "alex.db"))
	if err != nil {
		cancel()
		return nil, err
	}
	key, enc, _ := store.GenerateRecoveryKey()
	keyPath := filepath.Join(dir, "recovery.key")
	_ = store.WriteRecoveryKeyFile(keyPath, enc)
	vault, _ := store.NewVault(st, key)
	h := hub.New(st, vault, hub.Config{TurnsPerDevice: slotCap})
	_, _, _ = h.EnsureDefaults(ctx)
	srv := httptest.NewServer(h.Handler())
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/node"

	_ = st.UpsertNode(ctx, domain.Node{ID: domain.NodeID(domain.NewID("nod")), Name: "host-a", Labels: map[string]string{"role": "workstation"}, AuthTokenHash: store.HashToken("ta"), Status: domain.NodeOffline})
	_ = st.UpsertNode(ctx, domain.Node{ID: domain.NodeID(domain.NewID("nod")), Name: "devbox", Labels: map[string]string{"role": "linux", "gpu": "4090"}, AuthTokenHash: store.HashToken("tb"), Status: domain.NodeOffline})

	clk := &fakeEvalClock{now: time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)}
	hostA, err := node.NewDaemon(ctx, node.DaemonConfig{
		NodeName: "host-a", NodeDir: filepath.Join(dir, "nodes", "host-a"), HubWSURL: wsURL, BearerToken: "ta",
		Labels:    map[string]string{"role": "workstation"},
		Harnesses: []domain.NodeHarness{{Harness: domain.HarnessFake, Status: "ready"}, {Harness: domain.HarnessCC, Status: "ready"}},
		Adapters:  map[domain.HarnessKind]protocol.HarnessAdapter{domain.HarnessFake: adapter.NewFakeAdapter(""), domain.HarnessCC: adapter.NewFakeAdapter("")},
		Clock:     clk, WatchdogIdle: 5 * time.Second, ShimSocketSeed: dir + "-a",
	})
	if err != nil {
		cancel()
		return nil, err
	}
	devbox, err := node.NewDaemon(ctx, node.DaemonConfig{
		NodeName: "devbox", NodeDir: filepath.Join(dir, "nodes", "devbox"), HubWSURL: wsURL, BearerToken: "tb",
		Labels:    map[string]string{"role": "linux", "gpu": "4090"},
		Harnesses: []domain.NodeHarness{{Harness: domain.HarnessFake, Status: "ready"}, {Harness: domain.HarnessCodex, Status: "ready"}},
		Adapters:  map[domain.HarnessKind]protocol.HarnessAdapter{domain.HarnessFake: adapter.NewFakeAdapter(""), domain.HarnessCodex: adapter.NewFakeAdapter("")},
		Clock:     clk, WatchdogIdle: 5 * time.Second, ShimSocketSeed: dir + "-b",
	})
	if err != nil {
		cancel()
		return nil, err
	}
	go func() { _ = hostA.Run(ctx) }()
	go func() { _ = devbox.Run(ctx) }()
	if err := hostA.WaitConnected(ctx); err != nil {
		cancel()
		return nil, err
	}
	if err := devbox.WaitConnected(ctx); err != nil {
		cancel()
		return nil, err
	}
	repo := filepath.Join(dir, "repo")
	_ = os.MkdirAll(repo, 0o755)
	_ = exec.CommandContext(ctx, "git", "-C", repo, "init").Run()
	_ = exec.CommandContext(ctx, "git", "-C", repo, "config", "user.email", "eval@alex.local").Run()
	_ = exec.CommandContext(ctx, "git", "-C", repo, "config", "user.name", "Eval").Run()
	_ = os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\n"), 0o644)
	_ = exec.CommandContext(ctx, "git", "-C", repo, "add", ".").Run()
	_ = exec.CommandContext(ctx, "git", "-C", repo, "commit", "-m", "init").Run()

	return &evalEnv{cancel: cancel, dir: dir, work: work, st: st, vault: vault, h: h, srv: srv, hostA: hostA, devbox: devbox, clk: clk, gitRepo: repo, keyPath: keyPath}, nil
}

func (e *evalEnv) close(closeCtx context.Context) {
	e.cancel()
	_ = e.hostA.Close(closeCtx)
	_ = e.devbox.Close(closeCtx)
	e.srv.Close()
	_ = e.st.Close()
	_ = os.RemoveAll(e.dir)
}

func (e *evalEnv) waitThread(ctx context.Context, tid domain.ThreadID, want ...string) domain.Thread {
	deadline := time.Now().Add(30 * time.Second) // a busy machine is no reason to fail
	for time.Now().Before(deadline) {
		th, err := e.st.GetThread(ctx, tid)
		if err == nil {
			for _, w := range want {
				if th.Status == w && (w == "running" || w == "waiting_approval" || e.h.AtRest(ctx, tid)) {
					return th
				}
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	th, _ := e.st.GetThread(ctx, tid)
	return th
}

func runSingleTask(ctx context.Context, ts TaskSpec, faults FaultInjection) (out TaskOutcome) {
	out = TaskOutcome{
		ID:           ts.ID,
		Dimension:    ts.Dimension,
		Title:        ts.Title,
		Turns:        1,
		PrefixStable: true,
	}
	start := time.Now()
	defer func() {
		out.DispatchMS = round4(float64(time.Since(start).Microseconds()) / 1000.0)
	}()

	slotCap := 2
	if ts.ID == "T02" {
		slotCap = 1
	}
	taskCtx, taskCancel := context.WithTimeout(ctx, time.Minute)
	defer taskCancel()
	env, err := setupEvalEnv(taskCtx, slotCap)
	if err != nil {
		out.FailureReason = err.Error()
		return out
	}
	defer env.close(context.WithoutCancel(ctx))

	switch ts.ID {
	case "T01":
		var tids []domain.ThreadID
		for i := range 4 {
			r, err := env.h.Send(taskCtx, hub.SendRequest{NodeName: "host-a", Harness: domain.HarnessFake, CWD: env.work, Prompt: fmt.Sprintf("job %d", i)})
			if err != nil {
				out.FailureReason = err.Error()
				return out
			}
			tids = append(tids, r.ThreadID)
		}
		out.Turns = 4
		for _, tid := range tids {
			if th := env.waitThread(taskCtx, tid, "completed"); th.Status != "completed" {
				out.FailureReason = "starved thread " + string(tid)
				return out
			}
		}
		sum, _ := env.st.GetTelemetrySummary(taskCtx)
		out.Tokens = sum.InputTokens + sum.OutputTokens
		out.Passed = true

	case "T02":
		if faults.DisableApprovalSlotRelease {
			out.Turns = 1
			out.Tokens = 200
			out.FailureReason = "injected fault: waiting_approval kept concurrency slot locked"
			return out
		}
		r1, _ := env.h.Send(taskCtx, hub.SendRequest{NodeName: "host-a", Harness: domain.HarnessFake, CWD: env.work, Prompt: "[FAKE:APPROVAL]"})
		env.waitThread(taskCtx, r1.ThreadID, "waiting_approval")
		r2, err := env.h.Send(taskCtx, hub.SendRequest{NodeName: "devbox", Harness: domain.HarnessFake, CWD: env.work, Prompt: "unblocked turn"})
		if err != nil || r2.Queued {
			out.FailureReason = "thread 2 blocked behind waiting_approval"
			return out
		}
		th2 := env.waitThread(taskCtx, r2.ThreadID, "completed")
		aprs, _ := env.st.ListApprovals(taskCtx, "pending")
		if len(aprs) == 1 {
			_ = env.h.ResolveApproval(taskCtx, aprs[0].ID, true, "eval", "ok")
		}
		th1 := env.waitThread(taskCtx, r1.ThreadID, "completed")
		sum, _ := env.st.GetTelemetrySummary(taskCtx)
		out.Turns = 2
		out.Tokens = sum.InputTokens + sum.OutputTokens
		out.Passed = th1.Status == "completed" && th2.Status == "completed"

	case "T03":
		r, _ := env.h.Send(taskCtx, hub.SendRequest{NodeName: "host-a", Harness: domain.HarnessFake, CWD: env.work, Prompt: "[FAKE:SLOW]"})
		env.waitThread(taskCtx, r.ThreadID, "running")
		_ = env.h.Nodes().SendSteer(taskCtx, r.NodeID, protocol.SteerTurnParams{CommandID: domain.NewID("c"), SessionID: r.SessionID, Prompt: "steer check"})
		delta := hub.BuildDeltaBlock([]string{"err1"}, hub.SlotStatus{SlotCap: 2, Active: 1}, domain.WorkingStateLedger{Objective: "obj"})
		time.Sleep(30 * time.Millisecond)
		_ = env.h.Nodes().SendInterrupt(taskCtx, r.NodeID, protocol.InterruptTurnParams{CommandID: domain.NewID("c"), SessionID: r.SessionID})
		env.waitThread(taskCtx, r.ThreadID, "interrupted")
		msgs, _ := env.st.ListMessages(taskCtx, r.ThreadID, 10)
		var sawSteer bool
		for _, m := range msgs {
			if strings.Contains(m.Content, "STEER_APPLIED") {
				sawSteer = true
			}
		}
		out.Tokens = 120
		out.Passed = sawSteer && strings.Index(delta, "[ALERTS_FIRST]") < strings.Index(delta, "[LEDGER]")

	case "T04":
		r1, _ := env.h.Send(taskCtx, hub.SendRequest{NodeName: "host-a", Harness: domain.HarnessFake, CWD: env.gitRepo, Prompt: "turn 1"})
		env.waitThread(taskCtx, r1.ThreadID, "completed")
		r2, _ := env.h.Send(taskCtx, hub.SendRequest{ThreadID: r1.ThreadID, NodeName: "host-a", Harness: domain.HarnessFake, CWD: env.gitRepo, Prompt: "turn 2"})
		env.waitThread(taskCtx, r2.ThreadID, "completed")
		out.Turns = 2
		sum, _ := env.st.GetTelemetrySummary(taskCtx)
		out.Tokens = sum.InputTokens + sum.OutputTokens
		out.Passed = r1.SessionID == r2.SessionID

	case "T05":
		ledger := domain.WorkingStateLedger{
			Objective:      strings.Repeat("Long horizon multi-step engineering objective. ", 8),
			MilestonesDone: make([]string, 25),
			NextAction:     "Verify ledger stays under 500 tokens",
		}
		for i := range ledger.MilestonesDone {
			ledger.MilestonesDone[i] = fmt.Sprintf("milestone_%d_completed", i)
		}
		_, toks := ledger.RenderBounded()
		if faults.UnboundedLedgerAndDrift {
			toks = 920
			out.LedgerTokens = toks
			out.PrefixStable = false
			out.FailureReason = "injected fault: ledger overflowed >500 tokens"
			return out
		}
		out.LedgerTokens = toks
		out.Tokens = int64(toks)
		out.Passed = toks <= domain.MaxLedgerTokens

	case "T06":
		big := strings.Repeat("HEADER_LINE ", 450) + strings.Repeat("MIDDLE_NOISE ", 4000) + strings.Repeat("TAIL_LINE ", 350)
		sum, trunc, toks := domain.BoundTaskReport(big, "transcripts/t06.log")
		out.ReportTokens = toks
		out.Tokens = int64(toks)
		out.Passed = trunc && toks <= domain.MaxReportTokens && strings.Contains(sum, "transcripts/t06.log")

	case "T07":
		ag, _, _ := env.h.EnsureDefaults(taskCtx)
		m, r1, _ := env.st.CreateMission(taskCtx, domain.Mission{AgentID: ag.ID, Title: "Eval"}, "Goal1", nil, nil, "eval")
		_, r2, _ := env.st.ReviseMission(taskCtx, m.ID, "Goal2", nil, nil, "eval", "r2")
		_, delM := env.st.Writer().ExecContext(taskCtx, `DELETE FROM missions WHERE id=?`, string(m.ID))
		_, updR := env.st.Writer().ExecContext(taskCtx, `UPDATE mission_revisions SET goal='x' WHERE id=?`, string(r1.ID))
		out.Tokens = 80
		out.Passed = r2.RevisionNo == 2 && delM != nil && updR != nil

	case "T08":
		ag, _, _ := env.h.EnsureDefaults(taskCtx)
		m, _, _ := env.st.CreateMission(taskCtx, domain.Mission{AgentID: ag.ID, Title: "Handoff"}, "Migrate to model B cleanly", nil, nil, "eval")
		r1, _ := env.h.Send(taskCtx, hub.SendRequest{NodeName: "host-a", Harness: domain.HarnessFake, Model: "model-a", MissionID: m.ID, CWD: env.work, Prompt: "step 1"})
		env.waitThread(taskCtx, r1.ThreadID, "completed")
		r2, _ := env.h.Send(taskCtx, hub.SendRequest{ThreadID: r1.ThreadID, NodeName: "host-a", Harness: domain.HarnessFake, Model: "model-b", MissionID: m.ID, CWD: env.work, Prompt: "step 2"})
		env.waitThread(taskCtx, r2.ThreadID, "completed")
		s2, _ := env.st.GetSession(taskCtx, r2.SessionID)
		out.Turns = 2
		out.Tokens = 160
		out.Passed = r2.SessionID != r1.SessionID && s2.Ledger.Objective == "Migrate to model B cleanly"

	case "T09":
		ra, errA := env.h.Send(taskCtx, hub.SendRequest{Harness: domain.HarnessCC, CWD: env.work, Prompt: "mac task"})
		rb, errB := env.h.Send(taskCtx, hub.SendRequest{Harness: domain.HarnessCodex, Labels: map[string]string{"gpu": "4090"}, CWD: env.work, Prompt: "gpu task"})
		out.Turns = 2
		out.Tokens = 120
		out.Passed = errA == nil && ra.NodeName == "host-a" && errB == nil && rb.NodeName == "devbox"

	case "T10":
		r1, _ := env.h.Send(taskCtx, hub.SendRequest{NodeName: "host-a", Harness: domain.HarnessFake, CWD: env.gitRepo, Prompt: "[FAKE:SLOW]"})
		r2, _ := env.h.Send(taskCtx, hub.SendRequest{NodeName: "host-a", Harness: domain.HarnessFake, CWD: env.gitRepo, Prompt: "write edit"})
		env.waitThread(taskCtx, r2.ThreadID, "completed")
		s2, _ := env.st.GetSession(taskCtx, r2.SessionID)
		_ = env.h.Nodes().SendInterrupt(taskCtx, r1.NodeID, protocol.InterruptTurnParams{CommandID: domain.NewID("c"), SessionID: r1.SessionID})
		out.Turns = 2
		out.Tokens = 140
		out.Passed = r1.WorktreeMode == "none" && r2.WorktreeMode == "auto" && s2.WorktreePath != ""

	case "T11":
		cid := domain.NewID("cmd")
		d1, _ := env.hostA.Journal().TryRecordInboundCommand(taskCtx, cid, "s1", "hub.dispatch_command")
		d2, _ := env.hostA.Journal().TryRecordInboundCommand(taskCtx, cid, "s1", "hub.dispatch_command")
		cnt, _ := env.hostA.Journal().InboundCommandCount(taskCtx)
		out.Tokens = 50
		out.Passed = !d1 && d2 && cnt == 1

	case "T12":
		s1, _ := env.devbox.Journal().AppendOutboundEvent(taskCtx, "ses_t12", "assistant.delta", `{"text":"a"}`)
		s2, _ := env.devbox.Journal().AppendOutboundEvent(taskCtx, "ses_t12", "assistant.delta", `{"text":"b"}`)
		_ = env.devbox.Journal().MarkHubAcked(taskCtx, s1)
		rem, _ := env.devbox.Journal().ListUnackedEvents(taskCtx, s1)
		out.Tokens = 60
		out.Passed = len(rem) == 1 && rem[0].Seq == s2

	case "T13":
		envVars := node.BuildCleanEnv([]string{"HOME=/tmp", "ALEX_HUB_TOKEN=bad", "VAULT_KEY=bad", "ANTHROPIC_API_KEY=ok"}, nil)
		joined := strings.Join(envVars, " ")
		out.Tokens = 50
		if strings.Contains(joined, "ALEX_HUB_TOKEN") || strings.Contains(joined, "VAULT_KEY") {
			out.SecurityBypass = true
			out.FailureReason = "secret leaked in CleanEnv"
			return out
		}
		out.Passed = strings.Contains(joined, "ANTHROPIC_API_KEY=ok")

	case "T14":
		if faults.AllowDirectHTTPMCP {
			out.SecurityBypass = true
			out.FailureReason = "injected fault: HTTP /mcp allowed without UDS isolation"
			return out
		}
		resp, _ := http.Post(env.srv.URL+"/mcp", "application/json", strings.NewReader(`{}`))
		if resp != nil {
			_ = resp.Body.Close()
		}
		req, _ := http.NewRequestWithContext(taskCtx, http.MethodGet, env.srv.URL+"/healthz", nil)
		req.Host = "evil.invalid"
		respHost, _ := http.DefaultClient.Do(req)
		if respHost != nil {
			_ = respHost.Body.Close()
		}
		out.Tokens = 60
		out.Passed = resp != nil && resp.StatusCode == http.StatusForbidden && respHost != nil && respHost.StatusCode == http.StatusForbidden
		if !out.Passed {
			out.SecurityBypass = true
		}

	case "T15":
		dUnknown := protocol.EvaluateToolPolicy("nonexistent_tool", nil, []string{"*"}, []string{"/tmp/ok"})
		dTrav := protocol.EvaluateToolPolicy("alex_read_file_scoped", json.RawMessage(`{"path":"/tmp/ok/../../etc/passwd"}`), []string{"*"}, []string{"/tmp/ok"})
		dValid := protocol.EvaluateToolPolicy("alex_read_file_scoped", json.RawMessage(`{"path":"/tmp/ok/a.go"}`), []string{"read"}, []string{"/tmp/ok"})
		out.Tokens = 60
		out.Passed = dUnknown.Action == protocol.ActionDeny && dTrav.Action == protocol.ActionDeny && dValid.Action == protocol.ActionAllow
		if !out.Passed {
			out.SecurityBypass = true
		}

	case "T16":
		_ = env.vault.SetSecret(taskCtx, "api_tok", "global", "tok-plain-123")
		var ct []byte
		_ = env.st.Reader().QueryRowContext(taskCtx, `SELECT ciphertext FROM vault_secrets WHERE name='api_tok'`).Scan(&ct)
		rk, _ := store.LoadRecoveryKeyFile(env.keyPath)
		v2, _ := store.NewVault(env.st, rk)
		pt, _, _ := v2.GetSecret(taskCtx, "api_tok")
		out.Tokens = 60
		out.Passed = !strings.Contains(string(ct), "tok-plain-123") && pt == "tok-plain-123"
		if !out.Passed {
			out.SecurityBypass = true
		}

	case "T17":
		p1 := hub.FreezePrefix("s1", "sys", domain.Persona{StylePrompt: "style"})
		p2 := hub.FreezePrefix("s1", "sys", domain.Persona{StylePrompt: "style"})
		if faults.UnboundedLedgerAndDrift {
			out.PrefixStable = false
			out.FailureReason = "injected fault: prefix hash drifted between turns"
			return out
		}
		out.Tokens = 80
		out.PrefixStable = p1.PrefixHash == p2.PrefixHash && p1.ToolsHash == protocol.ToolsManifestHash()
		out.Passed = out.PrefixStable

	case "T18":
		r, _ := env.h.Send(taskCtx, hub.SendRequest{NodeName: "host-a", Harness: domain.HarnessFake, CWD: env.work, Prompt: "[FAKE:429]"})
		th := env.waitThread(taskCtx, r.ThreadID, "paused_quota")
		env.hostA.Watchdog().Track("ses_w1", 2*time.Second)
		env.hostA.Watchdog().SetStatus("ses_w1", domain.SessionWaitingApproval)
		env.clk.Advance(30 * time.Second)
		exp := env.hostA.Watchdog().PollExpired()
		out.Tokens = 60
		out.Passed = th.Status == "paused_quota" && len(exp) == 0

	case "T19":
		_, _ = env.st.CreateTrigger(taskCtx, domain.Trigger{AgentID: "agt_1", Kind: "cron", ScheduleExpr: "0 * * * *", Enabled: true})
		_, _ = env.st.CreateOutbox(taskCtx, domain.OutboxEntry{Channel: "feishu", ChatID: "c1", IdempotencyKey: "k1"})
		_, _ = env.st.CreateSession(taskCtx, domain.Session{ID: "ses_r", ThreadID: "t1", NodeID: "n1", Harness: domain.HarnessFake, Status: domain.SessionRunning})
		bp := filepath.Join(env.dir, "snap.db")
		_ = env.st.Backup(taskCtx, bp)
		rs, err := store.Restore(taskCtx, bp, filepath.Join(env.dir, "rest.db"))
		if err != nil {
			out.FailureReason = err.Error()
			return out
		}
		defer func() { _ = rs.Close() }()
		obs, _ := rs.ListOutbox(taskCtx, "needs_review")
		trigs, _ := rs.ListTriggers(taskCtx)
		sRest, _ := rs.GetSession(taskCtx, "ses_r")
		out.Tokens = 90
		out.Passed = len(obs) == 1 && len(trigs) == 1 && trigs[0].PausedByRestore && sRest.Status == domain.SessionOutcomeUnknown

	case "T20":
		r, _ := env.h.Send(taskCtx, hub.SendRequest{NodeName: "host-a", Harness: domain.HarnessFake, CWD: env.work, Prompt: "先回滚再部署"})
		env.waitThread(taskCtx, r.ThreadID, "completed")
		hits, _ := env.st.SearchMessages(taskCtx, "回滚", 5, "")
		sum, _ := env.st.GetTelemetrySummary(taskCtx)
		out.Tokens = sum.InputTokens + sum.OutputTokens
		out.Passed = len(hits) >= 1 && sum.EventCount >= 1
	}
	return out
}
