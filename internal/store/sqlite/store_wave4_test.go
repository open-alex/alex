package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestWave4IndexesAndQueryPlans(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "wave4-plan.db")

	st, err := sqlite.Open(ctx, dbPath, obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}

	// Seed realistic multi-thread / multi-matter rows so query planner sees real cardinality
	// (preventing idx_runs_tenant_created from ever winning over idx_runs_thread / idx_runs_matter).
	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()
	for i := range 6 {
		thID := fmt.Sprintf("th-%d", i)
		if err := st.Threads().CreateThread(ctx, scope, domain.Thread{
			ID: thID, SpaceID: domain.DefaultSpaceID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: thID, LastTurnAt: &now,
		}); err != nil {
			t.Fatalf("CreateThread: %v", err)
		}
		for j := range 10 {
			turn, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{ThreadID: thID, UserText: "hi", Status: domain.TurnStatusSucceeded})
			if err != nil {
				t.Fatalf("CreateTurn: %v", err)
			}
			state := domain.RunStateSucceeded
			if j == 9 {
				state = domain.RunStateRunning
			}
			if err := st.Runs().CreateRun(ctx, scope, domain.Run{
				ID: fmt.Sprintf("run-th-%d-%d", i, j), ThreadID: thID, TurnID: turn.ID, NodeID: "n1", HarnessInstanceID: "codex", State: state,
			}); err != nil {
				t.Fatalf("CreateRun(turn): %v", err)
			}
		}
		mID := fmt.Sprintf("m-%d", i)
		if err := st.Matters().CreateMatter(ctx, scope, domain.Matter{
			ID: mID, SpaceID: domain.DefaultSpaceID, State: domain.MatterStateActive, Title: mID,
		}); err != nil {
			t.Fatalf("CreateMatter: %v", err)
		}
		stepID := fmt.Sprintf("st-%d", i)
		if err := st.Runs().CreateStep(ctx, scope, domain.Step{ID: stepID, TenantID: scope.TenantID, MatterID: mID, Name: "work", State: domain.StepStateSucceeded}); err != nil {
			t.Fatalf("CreateStep: %v", err)
		}
		for j := range 10 {
			if err := st.Runs().CreateRun(ctx, scope, domain.Run{
				ID: fmt.Sprintf("run-m-%d-%d", i, j), MatterID: mID, StepID: stepID, NodeID: "n1", HarnessInstanceID: "codex", State: domain.RunStateSucceeded,
			}); err != nil {
				t.Fatalf("CreateRun(step): %v", err)
			}
		}
	}
	// Close and reopen so PRAGMA optimize runs cleanly on real data.
	if err := st.Close(); err != nil {
		t.Fatalf("st.Close: %v", err)
	}
	st2, err := sqlite.Open(ctx, dbPath, obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open #2: %v", err)
	}
	defer func() { _ = st2.Close() }()

	rawDB, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=query_only(ON)")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer func() { _ = rawDB.Close() }()

	queries := []struct {
		name        string
		sql         string
		wantIndex   string
		forbidIndex string
	}{
		{
			name:        "ListRunsByThread uses idx_runs_thread without tenant scan",
			sql:         `EXPLAIN QUERY PLAN SELECT * FROM runs WHERE tenant_id = 'default' AND thread_id = 'th-1' ORDER BY created_at DESC, id DESC LIMIT 2000`,
			wantIndex:   "idx_runs_thread",
			forbidIndex: "idx_runs_tenant_created",
		},
		{
			name:        "ListRunsByMatter uses idx_runs_matter without tenant scan",
			sql:         `EXPLAIN QUERY PLAN SELECT * FROM runs WHERE tenant_id = 'default' AND matter_id = 'm-1' ORDER BY created_at DESC, id DESC LIMIT 2000`,
			wantIndex:   "idx_runs_matter",
			forbidIndex: "idx_runs_tenant_created",
		},
		{
			name:        "ListRunsByMatters uses idx_runs_matter without tenant scan",
			sql:         `EXPLAIN QUERY PLAN SELECT * FROM runs WHERE tenant_id = 'default' AND matter_id IN ('m-1','m-2') ORDER BY +created_at DESC, id DESC LIMIT 2000`,
			wantIndex:   "idx_runs_matter",
			forbidIndex: "idx_runs_tenant_created",
		},
		{
			name:        "ListActiveRunsByThreads uses idx_runs_thread without tenant scan",
			sql:         `EXPLAIN QUERY PLAN SELECT * FROM runs WHERE tenant_id = 'default' AND thread_id IN ('th-1','th-2') AND state IN ('queued','dispatching','running','awaiting_approval','cancelling','outcome_unknown') LIMIT 2000`,
			wantIndex:   "idx_runs_thread",
			forbidIndex: "idx_runs_tenant_created",
		},
		{
			name:      "runs by tenant and state",
			sql:       `EXPLAIN QUERY PLAN SELECT * FROM runs WHERE tenant_id = 'default' AND state = 'running' ORDER BY updated_at ASC`,
			wantIndex: "idx_runs_tenant_state",
		},
		{
			name:      "runs by tenant and created_at",
			sql:       `EXPLAIN QUERY PLAN SELECT * FROM runs WHERE tenant_id = 'default' AND created_at >= 100 ORDER BY created_at DESC`,
			wantIndex: "idx_runs_tenant_created",
		},
		{
			name:      "gates by tenant matter and state",
			sql:       `EXPLAIN QUERY PLAN SELECT * FROM gates WHERE tenant_id = 'default' AND matter_id = 'm-1' AND state = 'open'`,
			wantIndex: "idx_gates_matter_state",
		},
		{
			name:      "ephemeral access token GC",
			sql:       `EXPLAIN QUERY PLAN SELECT id FROM access_tokens WHERE tenant_id = 'default' AND name LIKE 'run-mcp:%' AND revoked_at <= 100`,
			wantIndex: "idx_access_tokens_ephemeral_gc",
		},
	}

	for _, tc := range queries {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := rawDB.QueryContext(ctx, tc.sql)
			if err != nil {
				t.Fatalf("query plan %s: %v", tc.name, err)
			}
			defer func() { _ = rows.Close() }()

			var details []string
			for rows.Next() {
				var id, parent, notused int
				var detail string
				if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
					t.Fatalf("scan plan: %v", err)
				}
				details = append(details, detail)
			}
			joined := strings.Join(details, " | ")
			if !strings.Contains(joined, tc.wantIndex) {
				t.Fatalf("expected query plan to use %q, got: %s", tc.wantIndex, joined)
			}
			if tc.forbidIndex != "" && strings.Contains(joined, tc.forbidIndex) {
				t.Fatalf("query plan regressed to forbidden index %q: %s", tc.forbidIndex, joined)
			}
		})
	}
}

func TestWave4StoreDurabilityAndGC(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "wave4-durability.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	scope := domain.DefaultAuthScope()
	now := time.Now().UTC().Truncate(time.Second)

	// 1. Timer retry & dead-letter after exhausting max_attempts.
	tm := domain.Timer{
		ID:          domain.NewID(),
		Kind:        "thread.wakeup",
		Key:         "tm-dlq-test",
		FireAt:      now.Add(-time.Second),
		MaxAttempts: 2,
	}
	if err := st.Outbox().ScheduleTimer(ctx, scope, tm); err != nil {
		t.Fatalf("ScheduleTimer: %v", err)
	}
	leased, err := st.Outbox().LeaseDueTimers(ctx, now, 30*time.Second, 10)
	if err != nil || len(leased) != 1 || leased[0].Attempts != 1 {
		t.Fatalf("first lease got %+v err=%v", leased, err)
	}
	// Stale lease token must be rejected with ErrConflict (P2-11 lease ownership check).
	staleLease := now.Add(99 * time.Second)
	if _, err := st.Outbox().RetryOrDeadLetterTimer(ctx, tm.ID, &staleLease, now.Add(time.Second), "stale", now); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict on mismatched lease, got %v", err)
	}
	nextState, err := st.Outbox().RetryOrDeadLetterTimer(ctx, tm.ID, leased[0].LeasedUntil, now.Add(time.Second), "boom-1", now)
	if err != nil || nextState != domain.TimerStateScheduled {
		t.Fatalf("first retry got state=%s err=%v", nextState, err)
	}
	leased, err = st.Outbox().LeaseDueTimers(ctx, now.Add(2*time.Second), 30*time.Second, 10)
	if err != nil || len(leased) != 1 || leased[0].Attempts != 2 {
		t.Fatalf("second lease got %+v err=%v", leased, err)
	}
	nextState, err = st.Outbox().RetryOrDeadLetterTimer(ctx, tm.ID, leased[0].LeasedUntil, now.Add(5*time.Second), "boom-2", now.Add(2*time.Second))
	if err != nil || nextState != domain.TimerStateDeadLetter {
		t.Fatalf("second retry expected dead_letter, got state=%s err=%v", nextState, err)
	}
	deadCnt, err := st.Outbox().CountDeadLetterTimers(ctx, scope)
	if err != nil || deadCnt != 1 {
		t.Fatalf("CountDeadLetterTimers got %d err=%v", deadCnt, err)
	}
	// Dead-lettered timer must never be leased again.
	leased, err = st.Outbox().LeaseDueTimers(ctx, now.Add(time.Hour), 30*time.Second, 10)
	if err != nil || len(leased) != 0 {
		t.Fatalf("expected 0 leased after dead_letter, got %d err=%v", len(leased), err)
	}

	// 2. Lease expiry on exhausted attempts dead-letters automatically.
	tmExpired := domain.Timer{
		ID:          domain.NewID(),
		Kind:        "thread.wakeup",
		Key:         "tm-lease-expire",
		FireAt:      now,
		MaxAttempts: 1,
	}
	if err := st.Outbox().ScheduleTimer(ctx, scope, tmExpired); err != nil {
		t.Fatalf("ScheduleTimer(expired): %v", err)
	}
	if _, err := st.Outbox().LeaseDueTimers(ctx, now, 10*time.Second, 10); err != nil {
		t.Fatalf("LeaseDueTimers(expired): %v", err)
	}
	if leased2, err := st.Outbox().LeaseDueTimers(ctx, now.Add(20*time.Second), 10*time.Second, 10); err != nil || len(leased2) != 0 {
		t.Fatalf("expected expired exhausted lease to dead-letter, got %+v err=%v", leased2, err)
	}
	if deadCnt, err := st.Outbox().CountDeadLetterTimers(ctx, scope); err != nil || deadCnt != 2 {
		t.Fatalf("CountDeadLetterTimers expected 2, got %d err=%v", deadCnt, err)
	}
	// Step 0 expired-lease dead-letter must also append a structured decision.timer.dead_letter audit event (P2-c).
	dlqEvents, err := st.Events().QueryEvents(ctx, scope, domain.EventQuery{Limit: 20})
	if err != nil {
		t.Fatalf("QueryEvents: %v", err)
	}
	foundExpiredAudit := false
	for _, ev := range dlqEvents {
		if ev.Kind == "decision.timer.dead_letter" && strings.Contains(string(ev.PayloadJSON), tmExpired.ID) {
			foundExpiredAudit = true
			break
		}
	}
	if !foundExpiredAudit {
		t.Fatalf("expected decision.timer.dead_letter event for expired lease timer %s, got %+v", tmExpired.ID, dlqEvents)
	}

	// 2b. Transient deferral exceeding 24h maxDeferWindow moves to dead_letter (P2-b).
	tmDeferCap := domain.Timer{ID: domain.NewID(), Kind: "thread.wakeup", Key: "tm-defer-cap", FireAt: now, MaxAttempts: 5}
	if err := st.Outbox().ScheduleTimer(ctx, scope, tmDeferCap); err != nil {
		t.Fatalf("ScheduleTimer(defer-cap): %v", err)
	}
	leasedDef1, err := st.Outbox().LeaseDueTimers(ctx, now, 30*time.Second, 10)
	if err != nil || len(leasedDef1) != 1 {
		t.Fatalf("LeaseDueTimers(defer-cap #1): %+v err=%v", leasedDef1, err)
	}
	if st1, err := st.Outbox().DeferTimerWithoutAttempt(ctx, tmDeferCap.ID, leasedDef1[0].LeasedUntil, now.Add(time.Minute), 24*time.Hour, "no node", now); err != nil || st1 != domain.TimerStateScheduled {
		t.Fatalf("DeferTimerWithoutAttempt #1: state=%s err=%v", st1, err)
	}
	leasedDef2, err := st.Outbox().LeaseDueTimers(ctx, now.Add(25*time.Hour), 30*time.Second, 10)
	if err != nil || len(leasedDef2) != 1 {
		t.Fatalf("LeaseDueTimers(defer-cap #2): %+v err=%v", leasedDef2, err)
	}
	if st2, err := st.Outbox().DeferTimerWithoutAttempt(ctx, tmDeferCap.ID, leasedDef2[0].LeasedUntil, now.Add(25*time.Hour+time.Minute), 24*time.Hour, "still no node", now.Add(25*time.Hour)); err != nil || st2 != domain.TimerStateDeadLetter {
		t.Fatalf("DeferTimerWithoutAttempt after 24h expected dead_letter, got state=%s err=%v", st2, err)
	}

	// 3. External MCP persistence & tenant isolation.
	srv := domain.ExternalMCPServer{
		ID:              domain.NewID(),
		TenantID:        scope.TenantID,
		OwnerUserID:     scope.UserID,
		Name:            "linear",
		PolicyKey:       "mcp:stable-key-1",
		URL:             "https://mcp.example.test/sse",
		BearerSecretRef: domain.MCPSecretName("linear-1"),
		ExternalSafe:    false,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := st.ExternalMCP().UpsertExternalMCPServer(ctx, scope, srv); err != nil {
		t.Fatalf("UpsertExternalMCPServer: %v", err)
	}
	gotSrv, err := st.ExternalMCP().GetExternalMCPServer(ctx, scope, "linear")
	if err != nil || gotSrv.PolicyKey != "mcp:stable-key-1" || gotSrv.BearerSecretRef != srv.BearerSecretRef {
		t.Fatalf("GetExternalMCPServer got %+v err=%v", gotSrv, err)
	}
	if err := st.Capabilities().SaveToolPolicy(ctx, scope, domain.DefaultSpaceID, domain.ToolPolicy{
		Key: "mcp:stable-key-1", Enabled: true, Nodes: []string{"node-1"}, Version: 0,
	}); err != nil {
		t.Fatalf("SaveToolPolicy: %v", err)
	}
	otherScope := domain.AuthScope{TenantID: "other-tenant", UserID: "other-user"}
	if _, err := st.ExternalMCP().GetExternalMCPServer(ctx, otherScope, "linear"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected tenant isolation on GetExternalMCPServer, got err=%v", err)
	}
	if err := st.ExternalMCP().DeleteExternalMCPServer(ctx, scope, "linear"); err != nil {
		t.Fatalf("DeleteExternalMCPServer: %v", err)
	}
	if pols, err := st.Capabilities().ToolPolicies(ctx, scope, domain.DefaultSpaceID); err != nil || len(pols) != 0 {
		t.Fatalf("expected orphaned tool_policies cleaned up on external MCP delete, got %+v err=%v", pols, err)
	}

	// 4. Ephemeral token O(1) lookup, SQL filtering, and retention GC.
	oldRevoked := now.Add(-48 * time.Hour)
	recentRevoked := now.Add(-1 * time.Hour)
	oldExpired := now.Add(-36 * time.Hour)
	futureExp := now.Add(2 * time.Hour)

	ownerTok := domain.AccessTokenRecord{
		ID:        domain.NewID(),
		TenantID:  scope.TenantID,
		UserID:    scope.UserID,
		Name:      "owner-cli",
		TokenHash: "hash-owner",
		Scopes:    []string{"*"},
		CreatedAt: now.Add(-72 * time.Hour),
	}
	oldEphRevoked := domain.AccessTokenRecord{
		ID:        domain.NewID(),
		TenantID:  scope.TenantID,
		UserID:    scope.UserID,
		Name:      "run-mcp:r-old-revoked",
		TokenHash: "hash-eph-1",
		Scopes:    []string{"mcp:private"},
		RevokedAt: &oldRevoked,
		CreatedAt: oldRevoked,
	}
	oldEphExpired := domain.AccessTokenRecord{
		ID:        domain.NewID(),
		TenantID:  scope.TenantID,
		UserID:    scope.UserID,
		Name:      "run-mcp:r-old-expired",
		TokenHash: "hash-eph-2",
		Scopes:    []string{"mcp:private"},
		ExpiresAt: &oldExpired,
		CreatedAt: oldExpired.Add(-time.Hour),
	}
	recentEph := domain.AccessTokenRecord{
		ID:        domain.NewID(),
		TenantID:  scope.TenantID,
		UserID:    scope.UserID,
		Name:      "run-mcp:r-recent",
		TokenHash: "hash-eph-3",
		Scopes:    []string{"mcp:private"},
		RevokedAt: &recentRevoked,
		ExpiresAt: &futureExp,
		CreatedAt: recentRevoked,
	}
	for _, rec := range []domain.AccessTokenRecord{ownerTok, oldEphRevoked, oldEphExpired, recentEph} {
		if err := st.Auth().CreateAccessToken(ctx, rec); err != nil {
			t.Fatalf("CreateAccessToken(%s): %v", rec.Name, err)
		}
	}
	gotByID, err := st.Auth().GetAccessTokenByID(ctx, scope, ownerTok.ID)
	if err != nil || gotByID.Name != "owner-cli" {
		t.Fatalf("GetAccessTokenByID got %+v err=%v", gotByID, err)
	}
	nonEph, err := st.Auth().ListAccessTokens(ctx, scope, false, 100)
	if err != nil || len(nonEph) != 1 || nonEph[0].ID != ownerTok.ID {
		t.Fatalf("ListAccessTokens(includeEphemeral=false) got %+v err=%v", nonEph, err)
	}
	purged, err := st.Auth().PurgeExpiredEphemeralAccessTokens(ctx, scope, now.Add(-24*time.Hour), 100)
	if err != nil || purged != 2 {
		t.Fatalf("PurgeExpiredEphemeralAccessTokens expected 2, got %d err=%v", purged, err)
	}
	remaining, err := st.Auth().ListAccessTokens(ctx, scope, true, 100)
	if err != nil || len(remaining) != 2 {
		t.Fatalf("expected 2 tokens left (owner + recent ephemeral), got %d err=%v", len(remaining), err)
	}
}
