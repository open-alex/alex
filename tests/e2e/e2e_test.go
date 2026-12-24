package e2e

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

type scenarioSpec struct {
	ID            string   `yaml:"id"`
	Title         string   `yaml:"title"`
	TargetVersion string   `yaml:"target_version"`
	Fidelity      []string `yaml:"fidelity"`
	Timeout       string   `yaml:"timeout"`
	Steps         []struct {
		Action string `yaml:"action"`
	} `yaml:"steps"`
	Assertions []string `yaml:"assertions"`
}

func TestScenariosS(t *testing.T) {
	rRoot := repoRootDir(t)
	files, err := filepath.Glob(filepath.Join(rRoot, "tests", "scenarios", "G*.yaml"))
	if err != nil || len(files) != len(scenarioActions) {
		t.Fatalf("expected %d scenario YAML specs, got %d err=%v", len(scenarioActions), len(files), err)
	}
	sort.Strings(files)

	seen := map[string]bool{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var spec scenarioSpec
		if err := yaml.Unmarshal(raw, &spec); err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		if seen[spec.ID] || filepath.Base(f) != spec.ID+".yaml" || len(spec.Assertions) == 0 || len(spec.Fidelity) == 0 || spec.Fidelity[0] != "S" || spec.Title == "" {
			t.Fatalf("invalid or duplicate scenario: %s", f)
		}
		seen[spec.ID] = true
		duration, err := time.ParseDuration(spec.Timeout)
		if err != nil || duration <= 0 {
			t.Fatalf("invalid timeout: %s", f)
		}
		want, ok := scenarioActions[spec.ID]
		if !ok || spec.TargetVersion != want.version || len(spec.Steps) != 1 || spec.Steps[0].Action != want.action {
			t.Fatalf("scenario %s does not match the gate catalog", f)
		}
		if spec.TargetVersion != "v0.1" {
			continue
		}
		t.Run(spec.ID+"_"+spec.Title, func(t *testing.T) {
			start := time.Now()
			runScenarioS(t, spec.Steps[0].Action)
			if time.Since(start) > duration {
				t.Fatalf("exceeded %v", duration)
			}
		})
	}
	for id := range scenarioActions {
		if !seen[id] {
			t.Errorf("missing required gate %s", id)
		}
	}
	if len(seen) != len(scenarioActions) {
		t.Fatal("unexpected scenario count")
	}
}

func runScenarioS(t *testing.T, id string) {
	switch id {
	case "init_doctor":
		sb := NewSandbox(t, 2, false)
		nodes, err := sb.Store.ListNodes(sb.Ctx)
		if err != nil || len(nodes) != 2 {
			t.Fatalf("want 2 nodes, got %d err=%v", len(nodes), err)
		}
		for _, n := range nodes {
			if !sb.Hub.Nodes().IsOnline(n.ID) {
				t.Fatalf("node %s not online", n.Name)
			}
		}
		info, err := os.Stat(sb.KeyPath)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("recovery key perm want 0600, got %v err=%v", info.Mode().Perm(), err)
		}
		if err := sb.Vault.SetSecret(sb.Ctx, "openai_key", "global", "sk-live-test-999"); err != nil {
			t.Fatal(err)
		}
		var ct []byte
		_ = sb.Store.Reader().QueryRowContext(sb.Ctx, `SELECT ciphertext FROM vault_secrets WHERE name='openai_key'`).Scan(&ct)
		if strings.Contains(string(ct), "sk-live-test-999") {
			t.Fatal("plaintext secret found in SQLite column")
		}

		verifyDoctor(t, sb)
	case "route_history":
		sb := NewSandbox(t, 2, false)
		resCodex, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
			Harness: domain.HarnessCodex,
			Labels:  map[string]string{"gpu": "4090"},
			Prompt:  "run gpu benchmark",
		})
		if err != nil || resCodex.NodeName != "devbox" {
			t.Fatalf("expected codex/gpu=4090 routed to devbox, got %+v err=%v", resCodex, err)
		}
		resCC, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
			Harness: domain.HarnessCC,
			Prompt:  "run macos check",
		})
		if err != nil || resCC.NodeName != "host-a" {
			t.Fatalf("expected cc routed to host-a, got %+v err=%v", resCC, err)
		}
		if _, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
			Labels: map[string]string{"gpu": "h200"},
			Prompt: "impossible",
		}); err == nil {
			t.Fatal("expected error for unmatched hardware label")
		}

		t.Run("long_answer_stays_whole", testLongAnswerStaysWhole)
		t.Run("assistant_finds_history", testAssistantFindsHistory)
	case "adapter_lifecycle":
		sb := NewSandbox(t, 2, false)
		r1, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
			NodeName: "host-a",
			Harness:  domain.HarnessFake,
			CWD:      sb.GitRepo,
			Prompt:   "turn 1",
		})
		if err != nil {
			t.Fatal(err)
		}
		sb.WaitThreadStatus(r1.ThreadID, "completed")
		s1, _ := sb.Store.GetSession(sb.Ctx, r1.SessionID)
		if s1.CLIResumeCmd == "" || s1.CLISessionRef == "" {
			t.Fatalf("missing cli_resume_cmd/ref on %+v", s1)
		}
		r2, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
			ThreadID: r1.ThreadID,
			NodeName: "host-a",
			Harness:  domain.HarnessFake,
			CWD:      sb.GitRepo,
			Prompt:   "turn 2",
		})
		if err != nil {
			t.Fatal(err)
		}
		sb.WaitThreadStatus(r2.ThreadID, "completed")
		if r2.SessionID != r1.SessionID {
			t.Fatalf("expected follow-up turn to reuse SessionID %s, got %s", r1.SessionID, r2.SessionID)
		}
		sum, _ := sb.Store.GetTelemetrySummary(sb.Ctx)
		if sum.PrefixReusedCount < 1 {
			t.Fatalf("expected >=1 prefix_reused event, got %+v", sum)
		}

		t.Run("steer_and_interrupt", testSteerAndInterrupt)
	case "uds_environment":
		sb := NewSandbox(t, 2, false)
		// 1. Real UDS alex mcp-shim + Zero ENV exposure
		t.Setenv("ALEX_HUB_TOKEN", "MUST_NOT_LEAK_TO_CLI")
		rEnv, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
			NodeName: "host-a",
			Harness:  domain.HarnessFake,
			Prompt:   "[FAKE:ECHO_ENV]",
		})
		if err != nil {
			t.Fatal(err)
		}
		sb.WaitThreadStatus(rEnv.ThreadID, "completed")
		msgs, _ := sb.Store.ListMessages(sb.Ctx, rEnv.ThreadID, 10)
		told := false
		for _, m := range msgs {
			if strings.Contains(m.Content, "MUST_NOT_LEAK_TO_CLI") {
				t.Fatalf("ALEX_HUB_TOKEN leaked into child CLI environment!")
			}
			told = told || strings.Contains(m.Content, "ALEX_HUB=http://127.0.0.1:")
		}
		if !told {
			t.Fatalf("an alex command run there would reach another Hub: %+v", msgs)
		}

		rMCP, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
			NodeName:   "devbox",
			Harness:    domain.HarnessFake,
			CWD:        sb.GitRepo,
			ScopeRoots: []string{sb.GitRepo},
			Prompt:     "[FAKE:MCP:alex_ping:{}]",
		})
		if err != nil {
			t.Fatal(err)
		}
		sb.WaitThreadStatus(rMCP.ThreadID, "completed")
		mcpMsgs, _ := sb.Store.ListMessages(sb.Ctx, rMCP.ThreadID, 10)
		var gotPong bool
		for _, m := range mcpMsgs {
			if strings.Contains(m.Content, "PONG_ALEX") {
				gotPong = true
			}
		}
		if !gotPong {
			t.Fatalf("expected PONG_ALEX from UDS alex mcp-shim, got %+v", mcpMsgs)
		}

		if sb.Devbox.SocketPath(rMCP.SessionID) != "" {
			t.Fatal("completed session still has a socket")
		}
		verifySessionSockets(t, sb)
	case "mission_revision":
		sb := NewSandbox(t, 2, false)
		ag, _, _ := sb.Hub.EnsureDefaults(sb.Ctx)
		m, r1, err := sb.Store.CreateMission(sb.Ctx, domain.Mission{AgentID: ag.ID, Title: "G05"}, "Goal v1", nil, nil, "owner")
		if err != nil {
			t.Fatal(err)
		}
		res, err := sb.Hub.InstructMission(sb.Ctx, m.ID, hub.MissionInstructRequest{Goal: "Goal v2", Instruction: "verify revision", Harness: domain.HarnessFake, AuthorID: "owner", Reason: "revise"})
		r2 := res.Revision
		if err != nil || r2 == nil || r2.RevisionNo != 2 {
			t.Fatal(err)
		}
		if _, err := sb.Store.Writer().ExecContext(sb.Ctx, `DELETE FROM missions WHERE id=?`, string(m.ID)); err == nil {
			t.Fatal("expected trigger reject DELETE FROM missions")
		}
		if _, err := sb.Store.Writer().ExecContext(sb.Ctx, `UPDATE mission_revisions SET goal='hacked' WHERE id=?`, string(r1.ID)); err == nil {
			t.Fatal("expected trigger reject UPDATE mission_revisions")
		}

		if _, err := sb.Store.Writer().ExecContext(sb.Ctx, "DELETE FROM mission_revisions WHERE id=?", r1.ID); err == nil {
			t.Fatal("revision deletion should be blocked")
		}
		sb.WaitThreadStatus(res.SendResult.ThreadID, "completed")
	case "mission_pause":
		// Strict SlotCap=1 to prove waiting_approval frees the slot for Thread 2!
		sb := NewSandbox(t, 1, false)
		r1, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
			NodeName: "host-a",
			Harness:  domain.HarnessFake,
			Prompt:   "[FAKE:APPROVAL] needs perm",
		})
		if err != nil {
			t.Fatal(err)
		}
		sb.WaitThreadStatus(r1.ThreadID, "waiting_approval")

		sb.Clock.Advance(2 * time.Minute)
		for _, sid := range sb.HostA.Watchdog().PollExpired() {
			if sid == r1.SessionID {
				t.Fatal("watchdog expired while waiting for approval")
			}
		}
		r2, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
			NodeName: "devbox",
			Harness:  domain.HarnessFake,
			Prompt:   "thread 2 must not be blocked by thread 1 approval",
		})
		if err != nil || r2.Queued {
			t.Fatalf("expected thread 2 to acquire slot freed by waiting_approval, got %+v err=%v", r2, err)
		}
		sb.WaitThreadStatus(r2.ThreadID, "completed")

		aprs, _ := sb.Store.ListApprovals(sb.Ctx, "pending")
		if len(aprs) != 1 {
			t.Fatalf("want 1 pending approval, got %d", len(aprs))
		}
		if err := sb.Hub.ResolveApproval(sb.Ctx, aprs[0].ID, true, "owner-e2e", "ok"); err != nil {
			t.Fatal(err)
		}
		sb.WaitThreadStatus(r1.ThreadID, "completed")

		t.Run("quota_and_watchdog", testQuotaWatchdog)
	case "pair_revoke":
		verifyPairAndRevoke(t)
	case "reconnect_replay":
		sb := NewSandbox(t, 2, false)
		cmdID := domain.NewID("cmd_dedup")
		dup1, _ := sb.Devbox.Journal().TryRecordInboundCommand(sb.Ctx, cmdID, "ses_dup", "hub.dispatch_command")
		dup2, _ := sb.Devbox.Journal().TryRecordInboundCommand(sb.Ctx, cmdID, "ses_dup", "hub.dispatch_command")
		if dup1 || !dup2 {
			t.Fatalf("command dedup failed: dup1=%v dup2=%v", dup1, dup2)
		}
		cnt, _ := sb.Devbox.Journal().InboundCommandCount(sb.Ctx)
		if cnt != 1 {
			t.Fatalf("want 1 recorded inbound command, got %d", cnt)
		}

		// Disconnect devbox, append offline outbound event in journal.db, reconnect and verify replay + ack!
		ag, per, _ := sb.Hub.EnsureDefaults(sb.Ctx)
		chat, _ := sb.Store.UpsertChat(sb.Ctx, domain.Chat{Channel: "cli", ExternalChatID: "g08", AgentID: ag.ID, PersonaID: per.ID})
		devNode, _ := sb.Store.GetNodeByName(sb.Ctx, "devbox")
		thr, _ := sb.Store.CreateThread(sb.Ctx, domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, TargetNodeID: devNode.ID, Title: "replay"})
		sess, _ := sb.Store.CreateSession(sb.Ctx, domain.Session{ThreadID: thr.ID, NodeID: devNode.ID, Harness: domain.HarnessFake, Status: domain.SessionRunning})

		sb.DevboxCancel()
		time.Sleep(80 * time.Millisecond)
		_, err := sb.Devbox.Journal().AppendOutboundEvent(sb.Ctx, string(sess.ID), protocol.EventAssistantMessage, `{"text":"REPLAYED_AFTER_RECONNECT"}`)
		if err != nil {
			t.Fatal(err)
		}
		_, err = sb.Devbox.Journal().AppendOutboundEvent(sb.Ctx, string(sess.ID), protocol.EventSessionCompleted, `{}`)
		if err != nil {
			t.Fatal(err)
		}
		sb.RestartDevbox(nil)
		sb.WaitThreadStatus(thr.ID, "completed")
		msgs, _ := sb.Store.ListMessages(sb.Ctx, thr.ID, 10)
		var foundReplay bool
		for _, m := range msgs {
			if strings.Contains(m.Content, "REPLAYED_AFTER_RECONNECT") {
				foundReplay = true
			}
		}
		if !foundReplay {
			t.Fatalf("replayed message missing after devbox reconnect: %+v", msgs)
		}
		time.Sleep(100 * time.Millisecond)
		unacked, _ := sb.Devbox.Journal().ListUnackedEvents(sb.Ctx, 0)
		if len(unacked) != 0 {
			t.Fatalf("expected 0 unacked events after sync, got %d", len(unacked))
		}

		verifyDuplicateWireDispatch(t, sb)
	case "workdir_concurrency":
		sb := NewSandbox(t, 2, false)
		r1, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
			NodeName:    "host-a",
			Harness:     domain.HarnessFake,
			CWD:         sb.GitRepo,
			WriteIntent: true,
			Prompt:      "[FAKE:SLOW]",
		})
		if err != nil {
			t.Fatal(err)
		}
		r2, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
			NodeName:    "host-a",
			Harness:     domain.HarnessFake,
			CWD:         sb.GitRepo,
			WriteIntent: true,
			Prompt:      "second concurrent edit",
		})
		if err != nil {
			t.Fatal(err)
		}
		if r2.WorktreeMode != "auto" {
			t.Fatalf("expected second concurrent write worktree_mode=auto, got %q", r2.WorktreeMode)
		}
		sb.WaitThreadStatus(r2.ThreadID, "completed")
		s2, _ := sb.Store.GetSession(sb.Ctx, r2.SessionID)
		if s2.WorktreePath == "" {
			t.Fatalf("expected populated WorktreePath on concurrent write session")
		}
		if _, err := os.Stat(filepath.Join(s2.WorktreePath, "main.go")); err != nil {
			t.Fatalf("worktree files missing: %v", err)
		}
		args := node.SafeGitArgs("status")
		if args[1] != "core.hooksPath=/dev/null" || args[3] != "core.fsmonitor=false" {
			t.Fatalf("SafeGitArgs check failed: %v", args)
		}
		_ = sb.Hub.Nodes().SendInterrupt(sb.Ctx, r1.NodeID, protocol.InterruptTurnParams{
			CommandID: domain.NewID("cmd"),
			SessionID: r1.SessionID,
		})

		t.Run("bound_directory", TestBoundDirectoryConcurrencyAndSnapshots)
	case "restore":
		sb := NewSandbox(t, 2, false)
		_, _ = sb.Store.CreateTrigger(sb.Ctx, domain.Trigger{AgentID: "agt_1", Kind: "cron", ScheduleExpr: "* * * * *", Enabled: true})
		_, _ = sb.Store.CreateOutbox(sb.Ctx, domain.OutboxEntry{Channel: "feishu", ChatID: "cht_1", IdempotencyKey: "g10_k1", PayloadJSON: "{}"})
		_, _ = sb.Store.CreateSession(sb.Ctx, domain.Session{ID: "ses_g10", ThreadID: "thr_1", NodeID: "nod_1", Harness: domain.HarnessFake, Status: domain.SessionRunning})
		snap := filepath.Join(sb.RootDir, "backup.db")
		if err := sb.Store.Backup(sb.Ctx, snap); err != nil {
			t.Fatal(err)
		}
		rs, err := store.Restore(sb.Ctx, snap, filepath.Join(sb.RootDir, "restored.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rs.Close() }()
		if flag, _ := rs.GetSystemState(sb.Ctx, "restore_flag"); flag != "1" {
			t.Fatalf("want restore_flag=1, got %q", flag)
		}
		trigs, _ := rs.ListTriggers(sb.Ctx)
		if len(trigs) != 1 || trigs[0].Enabled || !trigs[0].PausedByRestore {
			t.Fatalf("trigger not paused on restore: %+v", trigs)
		}
		obs, _ := rs.ListOutbox(sb.Ctx, "needs_review")
		if len(obs) != 1 {
			t.Fatalf("expected outbox marked needs_review, got %+v", obs)
		}
		s10, _ := rs.GetSession(sb.Ctx, "ses_g10")
		if s10.Status != domain.SessionOutcomeUnknown {
			t.Fatalf("want outcome_unknown, got %s", s10.Status)
		}

	case "safe_git":
		verifySafeProbe(t)
	case "origin_approval":
		sb := NewSandbox(t, 2, false)
		// 2. HTTP /mcp direct reject & evil Host reject
		resp, err := http.Post(sb.HTTP.URL+"/mcp", "application/json", strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("want 403 on HTTP /mcp, got %d", resp.StatusCode)
		}

		reqEvil, _ := http.NewRequestWithContext(sb.Ctx, http.MethodGet, sb.HTTP.URL+"/healthz", nil)
		reqEvil.Host = "evil.rebind.local"
		respEvil, err := http.DefaultClient.Do(reqEvil)
		if err != nil {
			t.Fatal(err)
		}
		_ = respEvil.Body.Close()
		if respEvil.StatusCode != http.StatusForbidden {
			t.Fatalf("want 403 on evil Host, got %d", respEvil.StatusCode)
		}

		verifyHTTPApproval(t, sb)
	default:
		t.Fatalf("unknown scenario id %q", id)
	}
}

func TestScenariosLive(t *testing.T) {
	if os.Getenv("ALEX_LIVE_CLI") != "1" {
		t.Skip("set ALEX_LIVE_CLI=1 to execute live CLI gate (Codex + Claude)")
	}
	sb := NewSandbox(t, 2, true)
	var logLines []string
	log := func(s string) {
		line := fmt.Sprintf("[%s] %s", time.Now().UTC().Format(time.RFC3339), s)
		logLines = append(logLines, line)
		t.Log(line)
	}

	// 1. Live Codex G03 + G04: multi-turn session + real UDS alex mcp-shim call to alex_ping!
	rCodex, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
		NodeName:       "devbox",
		Harness:        domain.HarnessCodex,
		PermissionMode: domain.PermDefault,
		CWD:            sb.GitRepo,
		ScopeRoots:     []string{sb.GitRepo},
		Prompt:         "Call the MCP tool alex_ping and reply with its exact pong field value.",
	})
	if err != nil {
		t.Fatalf("live codex dispatch: %v", err)
	}
	sb.WaitThreadStatus(rCodex.ThreadID, "completed", "failed")
	msgs, _ := sb.Store.ListMessages(sb.Ctx, rCodex.ThreadID, 10)
	sCodex, _ := sb.Store.GetSession(sb.Ctx, rCodex.SessionID)
	var codexText string
	for _, m := range msgs {
		if m.SenderType == "assistant" {
			codexText = m.Content
		}
	}
	log(fmt.Sprintf("CODEX G03+G04 Turn1 status=%s ref=%s resume=%q text=%q", sCodex.Status, sCodex.CLISessionRef, sCodex.CLIResumeCmd, codexText))
	if sCodex.CLISessionRef == "" || !strings.Contains(codexText, "PONG_ALEX") {
		t.Fatalf("live codex G03/G04 failed: status=%s ref=%s text=%q", sCodex.Status, sCodex.CLISessionRef, codexText)
	}

	// Codex Turn 2 follow-up reusing same session
	rCodex2, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
		ThreadID:       rCodex.ThreadID,
		NodeName:       "devbox",
		Harness:        domain.HarnessCodex,
		PermissionMode: domain.PermDefault,
		CWD:            sb.GitRepo,
		ScopeRoots:     []string{sb.GitRepo},
		Prompt:         "Reply ONLY with LIVE_CODEX_TURN2_OK",
	})
	if err != nil {
		t.Fatalf("live codex turn2: %v", err)
	}
	liveReconnect(t, sb, rCodex2, sb.Devbox)
	checkLiveUsage(t, sb, rCodex2, sb.Devbox)
	msgs2, _ := sb.Store.ListMessages(sb.Ctx, rCodex2.ThreadID, 10)
	log(fmt.Sprintf("CODEX Turn2 reused=%v msgs=%d last=%q", rCodex2.SessionID == rCodex.SessionID, len(msgs2), msgs2[len(msgs2)-1].Content))
	if rCodex2.SessionID != rCodex.SessionID || len(msgs2) != 4 || !strings.Contains(msgs2[len(msgs2)-1].Content, "LIVE_CODEX_TURN2_OK") {
		t.Fatalf("expected Codex Turn2 to reuse session %s, got %s", rCodex.SessionID, rCodex2.SessionID)
	}

	// 2. Live Codex G09: two overlapping concurrent writes on the same git repo -> second auto-creates git worktree!
	rWT1, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
		NodeName:       "devbox",
		Harness:        domain.HarnessCodex,
		PermissionMode: domain.PermDefault,
		CWD:            sb.GitRepo,
		ScopeRoots:     []string{sb.GitRepo},
		WriteIntent:    true,
		Prompt:         "List the files in this directory and reply ONLY: LIVE_WT1_OK",
	})
	if err != nil {
		t.Fatal(err)
	}
	rWT2, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
		NodeName:       "devbox",
		Harness:        domain.HarnessCodex,
		PermissionMode: domain.PermDefault,
		CWD:            sb.GitRepo,
		ScopeRoots:     []string{sb.GitRepo},
		WriteIntent:    true,
		Prompt:         "Reply ONLY: LIVE_WT2_OK",
	})
	if err != nil {
		t.Fatal(err)
	}
	if th := sb.WaitThreadStatus(rWT1.ThreadID, "completed", "failed"); th.Status != "completed" {
		t.Fatal("worktree first turn failed")
	}
	if th := sb.WaitThreadStatus(rWT2.ThreadID, "completed", "failed"); th.Status != "completed" {
		t.Fatal("worktree second turn failed")
	}
	sWT2, _ := sb.Store.GetSession(sb.Ctx, rWT2.SessionID)
	log(fmt.Sprintf("CODEX G09 concurrent worktree_mode=%s worktree_path=%s", rWT2.WorktreeMode, sWT2.WorktreePath))
	if rWT2.WorktreeMode != "auto" || sWT2.WorktreePath == "" {
		t.Fatalf("expected live concurrent Codex write to auto-create git worktree, got mode=%q path=%q", rWT2.WorktreeMode, sWT2.WorktreePath)
	}

	// 3. Live Claude Turn 1 (verifies system/init + effort=low + streaming delta + UDS mcp-shim alex_ping -> PONG_ALEX)
	ccEvCh, ccUnsub := sb.Hub.Bus().Subscribe()
	var ccDeltaCount int
	ccStop := make(chan struct{})
	go func() {
		defer close(ccStop)
		for ev := range ccEvCh {
			if ev.Type == "assistant.delta" {
				ccDeltaCount++
			}
		}
	}()
	rCC, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
		NodeName:       "host-a",
		Harness:        domain.HarnessCC,
		Effort:         "low",
		PermissionMode: domain.PermDefault,
		CWD:            sb.GitRepo,
		ScopeRoots:     []string{sb.GitRepo},
		Prompt:         "Call tool alex_ping and reply with its pong output.",
	})
	if err != nil {
		ccUnsub()
		t.Fatalf("live claude dispatch: %v", err)
	}
	thCC := sb.WaitThreadStatus(rCC.ThreadID, "completed", "failed", "paused_quota")
	ccUnsub()
	<-ccStop
	sCC, _ := sb.Store.GetSession(sb.Ctx, rCC.SessionID)
	ccMsgs, _ := sb.Store.ListMessages(sb.Ctx, rCC.ThreadID, 10)
	var ccText string
	if len(ccMsgs) > 0 {
		ccText = ccMsgs[len(ccMsgs)-1].Content
	}
	log(fmt.Sprintf("CLAUDE Turn1 status=%s deltas=%d session_status=%s cli_ref=%s effort=%s resume=%q text=%q",
		thCC.Status, ccDeltaCount, sCC.Status, sCC.CLISessionRef, sCC.Effort, sCC.CLIResumeCmd, ccText))
	if thCC.Status != "completed" || sCC.CLISessionRef == "" {
		t.Fatalf("Claude Turn 1 failed: status=%s cli_ref=%q text=%q", thCC.Status, sCC.CLISessionRef, ccText)
	}
	if !strings.Contains(ccText, "PONG_ALEX") {
		t.Fatalf("expected Claude Turn 1 to return PONG_ALEX via UDS mcp-shim, got %q", ccText)
	}
	if ccDeltaCount == 0 {
		t.Fatalf("expected Claude Turn 1 to emit streaming assistant.delta events, got 0")
	}

	// 4. Live Claude Turn 2 (verifies --resume multi-turn reuse of same SessionID)
	rCC2, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
		ThreadID:       rCC.ThreadID,
		NodeName:       "host-a",
		Harness:        domain.HarnessCC,
		Effort:         "low",
		PermissionMode: domain.PermDefault,
		CWD:            sb.GitRepo,
		ScopeRoots:     []string{sb.GitRepo},
		Prompt:         "Reply ONLY: LIVE_CLAUDE_TURN2_OK",
	})
	if err != nil {
		t.Fatalf("live claude turn 2 dispatch: %v", err)
	}
	liveReconnect(t, sb, rCC2, sb.HostA)
	checkLiveUsage(t, sb, rCC2, sb.HostA)
	thCC2 := sb.WaitThreadStatus(rCC2.ThreadID, "completed", "failed", "paused_quota")
	ccMsgs2, _ := sb.Store.ListMessages(sb.Ctx, rCC.ThreadID, 10)
	var ccText2 string
	if len(ccMsgs2) > 0 {
		ccText2 = ccMsgs2[len(ccMsgs2)-1].Content
	}
	log(fmt.Sprintf("CLAUDE Turn2 status=%s reused=%v msgs=%d last=%q",
		thCC2.Status, rCC2.SessionID == rCC.SessionID, len(ccMsgs2), ccText2))
	if thCC2.Status != "completed" || rCC2.SessionID != rCC.SessionID || !strings.Contains(ccText2, "LIVE_CLAUDE_TURN2_OK") {
		t.Fatalf("Claude Turn 2 failed: status=%s reused=%v last=%q", thCC2.Status, rCC2.SessionID == rCC.SessionID, ccText2)
	}

	// 5. Live agy Turn 1 (G21: verifies init + streaming deltas + resume cmd + usage)
	if _, lkErr := exec.LookPath("agy"); lkErr == nil {
		agyEvCh, agyUnsub := sb.Hub.Bus().Subscribe()
		var agyDeltas int
		agyStop := make(chan struct{})
		go func() {
			defer close(agyStop)
			for ev := range agyEvCh {
				if ev.Type == "assistant.delta" {
					agyDeltas++
				}
			}
		}()
		rAgy, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
			NodeName:       "host-a",
			Harness:        domain.HarnessAgy,
			Effort:         "low",
			PermissionMode: domain.PermDefault,
			CWD:            sb.GitRepo,
			ScopeRoots:     []string{sb.GitRepo},
			Prompt:         "Reply ONLY: LIVE_AGY_OK",
		})
		if err != nil {
			agyUnsub()
			t.Fatalf("live agy dispatch: %v", err)
		}
		thAgy := sb.WaitThreadStatus(rAgy.ThreadID, "completed", "failed", "paused_quota")
		agyUnsub()
		<-agyStop
		sAgy, _ := sb.Store.GetSession(sb.Ctx, rAgy.SessionID)
		agyMsgs, _ := sb.Store.ListMessages(sb.Ctx, rAgy.ThreadID, 10)
		var agyText string
		if len(agyMsgs) > 0 {
			agyText = agyMsgs[len(agyMsgs)-1].Content
		}
		log(fmt.Sprintf("AGY Turn1 status=%s deltas=%d cli_ref=%s resume=%q text=%q",
			thAgy.Status, agyDeltas, sAgy.CLISessionRef, sAgy.CLIResumeCmd, agyText))
		if thAgy.Status != "completed" || sAgy.CLISessionRef == "" || !strings.Contains(agyText, "LIVE_AGY_OK") {
			t.Fatalf("agy live turn failed: status=%s ref=%q text=%q", thAgy.Status, sAgy.CLISessionRef, agyText)
		}
	}

	sum, _ := sb.Store.GetTelemetrySummary(sb.Ctx)
	log(fmt.Sprintf("LIVE TELEMETRY: events=%d input=%d cached=%d output=%d", sum.EventCount, sum.InputTokens, sum.CachedInputTokens, sum.OutputTokens))

	outDir := filepath.Join(sb.RepoRoot, "evals", "results")
	_ = os.MkdirAll(outDir, 0o755)
	_ = os.WriteFile(filepath.Join(outDir, "live_v0.1.log"), []byte(strings.Join(logLines, "\n")+"\n"), 0o644)
}

var scenarioActions = map[string]struct{ version, action string }{
	"G01": {"v0.1", "init_doctor"},
	"G02": {"v0.1", "route_history"},
	"G03": {"v0.1", "adapter_lifecycle"},
	"G04": {"v0.1", "uds_environment"},
	"G05": {"v0.1", "mission_revision"},
	"G06": {"v0.1", "mission_pause"},
	"G07": {"v0.1", "pair_revoke"},
	"G08": {"v0.1", "reconnect_replay"},
	"G09": {"v0.1", "workdir_concurrency"},
	"G10": {"v0.1", "restore"},
	"G11": {"v0.1", "safe_git"},
	"G12": {"v0.1", "origin_approval"},
	"G21": {"v0.2", "agy"},
	"G22": {"v0.3", "pi"},
	"G23": {"v0.2", "quote"},
	"G24": {"v0.2", "im_history"},
	"G25": {"v0.2", "recall"},
	"G26": {"v0.2", "triggers"},
	"G27": {"v0.2", "quota"},
	"G28": {"v0.2", "detach"},
	"G31": {"v0.3", "external"},
	"G32": {"v0.3", "ceiling"},
	"G33": {"v0.3", "preview"},
	"G34": {"v0.3", "plugins"},
	"G35": {"v0.3", "isolation"},
}

func testSteerAndInterrupt(t *testing.T) {
	sb := NewSandbox(t, 2, false)
	r, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
		NodeName: "host-a",
		Harness:  domain.HarnessFake,
		Prompt:   "[FAKE:SLOW]",
	})
	if err != nil {
		t.Fatal(err)
	}
	sb.WaitThreadStatus(r.ThreadID, "running")
	time.Sleep(50 * time.Millisecond)

	if err := sb.Hub.Nodes().SendSteer(sb.Ctx, r.NodeID, protocol.SteerTurnParams{
		CommandID: domain.NewID("cmd"),
		SessionID: r.SessionID,
		Prompt:    "focus on tests",
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if _, err := sb.Hub.InterruptThread(sb.Ctx, r.ThreadID, "e2e cancel"); err != nil {
		t.Fatal(err)
	}
	sb.WaitThreadStatus(r.ThreadID, "interrupted")
	msgs, _ := sb.Store.ListMessages(sb.Ctx, r.ThreadID, 20)
	var sawSteer, sawInt bool
	for _, m := range msgs {
		if strings.Contains(m.Content, "STEER_APPLIED: focus on tests") {
			sawSteer = true
		}
		if m.SenderType == "system" && m.Content == "已停止。" {
			sawInt = true
		}
	}
	if !sawSteer || !sawInt {
		t.Fatalf("missing steer (%v) or interrupt (%v): %+v", sawSteer, sawInt, msgs)
	}

}

func testQuotaWatchdog(t *testing.T) {
	sb := NewSandbox(t, 2, false)
	r, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
		NodeName: "host-a",
		Harness:  domain.HarnessFake,
		Prompt:   "[FAKE:429]",
	})
	if err != nil {
		t.Fatal(err)
	}
	sb.WaitThreadStatus(r.ThreadID, "paused_quota")
	sess, _ := sb.Store.GetSession(sb.Ctx, r.SessionID)
	if sess.Status != domain.SessionPausedQuota {
		t.Fatalf("want SessionPausedQuota, got %s", sess.Status)
	}
	sb.HostA.Watchdog().Track("ses_paused", 5*time.Second)
	sb.HostA.Watchdog().SetStatus("ses_paused", domain.SessionPausedQuota)
	sb.Clock.Advance(60 * time.Second)
	for _, exp := range sb.HostA.Watchdog().PollExpired() {
		if exp == "ses_paused" {
			t.Fatal("watchdog must NOT kill paused_quota session")
		}
	}

}

func testAssistantFindsHistory(t *testing.T) {
	sb := NewSandbox(t, 2, false)
	// ask returns the reply, which carries the raw answer of the real mcp-shim process.
	ask := func(prompt string) (domain.ThreadID, string) {
		r, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{NodeName: "devbox", Harness: domain.HarnessFake, Prompt: prompt})
		if err != nil {
			t.Fatal(err)
		}
		sb.WaitThreadStatus(r.ThreadID, "completed")
		msgs, err := sb.Store.ListMessages(sb.Ctx, r.ThreadID, 10)
		if err != nil || len(msgs) == 0 {
			t.Fatalf("no reply: %v", err)
		}
		return r.ThreadID, strings.ReplaceAll(msgs[len(msgs)-1].Content, `\"`, `"`)
	}
	said, _ := ask("帮我把日志整理成表格")
	_, got := ask(`帮我找一下我们之前说的日志那件事 [FAKE:MCP:alex_thread_search:{"query":"日志"}]`)
	for _, want := range []string{
		`"text":"帮我把日志整理成表格"`, `"title":"帮我把日志整理成表格"`, `"from":"user"`,
		`"thread_id":"` + string(said) + `"`, `"date":"` + time.Now().Format("2006-01-02 "),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	if strings.Contains(got, "那件事") {
		t.Errorf("found the question itself: %s", got)
	}
	if _, got = ask(`[FAKE:MCP:alex_thread_search:{"query":"上次说的日志是怎么定的"}]`); !strings.Contains(got, `"hits":[]`) || !strings.Contains(got, "换成两三个字的关键词") {
		t.Errorf("no advice to use shorter words: %s", got)
	}

	// A schedule opens a conversation per run. All of them together must not hide what the owner said.
	ask("备份要保留三十天")
	if _, err := sb.Hub.UpdateModelTier(sb.Ctx, "fast", domain.ModelTier{ID: "fast", Name: "fast", Candidates: []domain.ModelCandidate{{Harness: domain.HarnessFake}}}); err != nil {
		t.Fatal(err)
	}
	createTrigger(sb, "检查备份有没有报错", "interval", "15m")
	schedules, err := sb.Store.ListTriggers(sb.Ctx)
	if err != nil || len(schedules) != 1 {
		t.Fatalf("schedules: %+v err=%v", schedules, err)
	}
	for range 16 {
		_, skipped, err := sb.Hub.FireTriggerByID(sb.Ctx, schedules[0].ID)
		if err != nil || skipped {
			t.Fatalf("not run: %v %v", skipped, err)
		}
		runs, err := sb.Store.TriggerRuns(sb.Ctx, schedules[0].ID)
		if err != nil || len(runs) == 0 {
			t.Fatalf("runs: %+v %v", runs, err)
		}
		sb.WaitThreadStatus(runs[0].Thread, "completed")
	}
	if _, got = ask(`[FAKE:MCP:alex_thread_search:{"query":"备份"}]`); !strings.Contains(got, `"text":"备份要保留三十天"`) {
		t.Errorf("scheduled runs hide what was said: %s", got)
	}
}

func testLongAnswerStaysWhole(t *testing.T) {
	sb := NewSandbox(t, 2, false)
	r, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
		NodeName: "host-a",
		Harness:  domain.HarnessFake,
		Prompt:   "[FAKE:OVERSIZE]",
	})
	if err != nil {
		t.Fatal(err)
	}
	sb.WaitThreadStatus(r.ThreadID, "completed")
	msgs, _ := sb.Store.ListMessages(sb.Ctx, r.ThreadID, 10)
	var outMsg *domain.Message
	for i := range msgs {
		if msgs[i].SenderType == "assistant" {
			outMsg = &msgs[i]
		}
	}
	if outMsg == nil || outMsg.Truncated || strings.Count(outMsg.Content, "NOISE_BLOCK") != 4500 {
		t.Fatalf("the answer lost words: %+v", outMsg)
	}
	// An executor that looks it up gets the part around the match.
	r, err = sb.Hub.Send(sb.Ctx, hub.SendRequest{NodeName: "host-a", Harness: domain.HarnessFake, Prompt: `[FAKE:MCP:alex_thread_search:{"query":"TAIL_MARKER"}]`})
	if err != nil {
		t.Fatal(err)
	}
	sb.WaitThreadStatus(r.ThreadID, "completed")
	msgs, _ = sb.Store.ListMessages(sb.Ctx, r.ThreadID, 10)
	if got := msgs[len(msgs)-1].Content; !strings.Contains(got, "NOISE_BLOCK TAIL_MARKER") || len(got) > 2000 {
		t.Fatalf("found %d bytes: %.300s", len(got), got)
	}
	sum, _ := sb.Store.GetTelemetrySummary(sb.Ctx)
	if sum.EventCount < 1 {
		t.Fatalf("expected >=1 telemetry usage event, got %+v", sum)
	}

}
