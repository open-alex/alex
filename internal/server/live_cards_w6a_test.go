package server

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

func TestFormatPublicProgressLabelSanitizesCommandsAndPaths(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		raw          string
		toolName     string
		wantContains string
		wantAbsent   []string
	}{
		{
			name:         "codex command_execution strips raw psql command and credentials",
			raw:          "command_execution [in_progress]: psql postgres://svc@10.0.0.5/prod -c 'select * from users'",
			wantContains: "command_execution [in_progress]",
			wantAbsent:   []string{"psql", "10.0.0.5", "select * from users"},
		},
		{
			name:         "codex file_change strips local path",
			raw:          "file_change [in_progress]: /Users/alice/.env.production",
			wantContains: "file_change [in_progress]",
			wantAbsent:   []string{"/Users/alice", ".env.production"},
		},
		{
			name:         "agy run_command progress strips curl args",
			raw:          "run_command [running]: curl -s https://internal.local/api?token=abcd1234",
			wantContains: "run_command [running]",
			wantAbsent:   []string{"curl", "internal.local", "abcd1234"},
		},
		{
			name:         "acp tool progress keeps tool name only",
			raw:          "tool: bash -lc 'cat /etc/passwd'",
			toolName:     "bash",
			wantContains: "bash",
			wantAbsent:   []string{"/etc/passwd", "cat"},
		},
		{
			name:         "acp tool progress with raw path title strips filesystem path (Opus P2-7)",
			raw:          "tool: /Users/alice/proj/secrets/prod.env [pending]",
			wantContains: "工具调用",
			wantAbsent:   []string{"/Users/alice", "secrets", "prod.env"},
		},
		{
			name:         "numeric context usage telemetry preserved",
			raw:          "context usage: 42000/200000 tokens",
			wantContains: "context usage: 42000/200000 tokens",
		},
		{
			name:         "plain chinese progress preserved without extra lines",
			raw:          "正在检查构建结果\nsecond line secret",
			wantContains: "正在检查构建结果",
			wantAbsent:   []string{"second line secret"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := formatPublicProgressLabel(tc.raw, tc.toolName)
			if tc.wantContains != "" && !strings.Contains(got, tc.wantContains) {
				t.Fatalf("formatPublicProgressLabel(%q) = %q, want substring %q", tc.raw, got, tc.wantContains)
			}
			for _, bad := range tc.wantAbsent {
				if strings.Contains(got, bad) {
					t.Fatalf("formatPublicProgressLabel(%q) = %q, leaked forbidden %q", tc.raw, got, bad)
				}
			}
		})
	}
}

func TestChannelLiveCardsHTTPUpsertPatchAndReconcile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	now := time.Now().UTC().Truncate(time.Second)

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "live-cards.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	metrics := obs.NewMetrics()
	auth := vault.NewAuthService(st.Auth())
	eng := engine.NewService(st, metrics)
	srv := New(Config{HubID: "test"}, nil, st, eng, auth, metrics, obs.NewLocalTracer(32))
	defer srv.Close()

	tok, err := auth.IssueAccessToken(ctx, scope, "owner", []string{vault.ScopeAPIFull}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	doReq := func(method, path string, body any, wantStatus int) []byte {
		t.Helper()
		var rdr *bytes.Reader
		if body != nil {
			raw, mErr := json.Marshal(body)
			if mErr != nil {
				t.Fatalf("marshal %s %s: %v", method, path, mErr)
			}
			rdr = bytes.NewReader(raw)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, rErr := http.NewRequestWithContext(ctx, method, ts.URL+path, rdr)
		if rErr != nil {
			t.Fatalf("NewRequest: %v", rErr)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatalf("Do %s %s: %v", method, path, dErr)
		}
		defer func() { _ = resp.Body.Close() }()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		if resp.StatusCode != wantStatus {
			t.Fatalf("%s %s status = %d, want %d: %s", method, path, resp.StatusCode, wantStatus, buf.String())
		}
		return buf.Bytes()
	}

	// Seed a completed turn, a running matter, and a waiting-decision matter with open gate.
	thTurn := domain.Thread{
		ID: domain.NewID(), TenantID: scope.TenantID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID,
		Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "Chat", CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Threads().CreateThread(ctx, scope, thTurn); err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	turnDone := domain.Turn{
		ID: domain.NewID(), TenantID: scope.TenantID, ThreadID: thTurn.ID, Seq: 1,
		Origin: "channel", UserText: "hi", Status: domain.TurnStatusRunning, CreatedAt: now, UpdatedAt: now,
	}
	if _, err := st.Threads().CreateTurn(ctx, scope, turnDone); err != nil {
		t.Fatalf("CreateTurn: %v", err)
	}
	doneAt := now.Add(90 * time.Second)
	if err := st.Threads().CompleteTurn(ctx, scope, turnDone.ID, domain.TurnStatusSucceeded, "最终回复内容", doneAt); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	runDone := domain.Run{
		ID: domain.NewID(), TenantID: scope.TenantID, ThreadID: thTurn.ID, TurnID: turnDone.ID,
		NodeID: "local-workstation", HarnessInstanceID: "agy", Model: "gemini-4",
		State: domain.RunStateSucceeded, TokensIn: 4500, TokensOut: 320, CostUSD: 0.02,
		CreatedAt: now, FinishedAt: &doneAt, UpdatedAt: doneAt,
	}
	if err := st.Runs().CreateRun(ctx, scope, runDone); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	// Matter with open Gate -> reconcile phase must be waiting_decision.
	mGate := domain.Matter{
		ID: domain.NewID(), TenantID: scope.TenantID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID,
		Title: "Need Auth", State: domain.MatterStateActive, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Matters().CreateMatter(ctx, scope, mGate); err != nil {
		t.Fatalf("CreateMatter: %v", err)
	}
	if err := st.Gates().CreateGate(ctx, scope, domain.Gate{
		ID: domain.NewID(), TenantID: scope.TenantID, MatterID: mGate.ID,
		Kind: domain.GateKindPermissionRequest, Priority: domain.GatePriorityUrgent,
		State: domain.GateStateOpen, Title: "Approve doc write", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateGate: %v", err)
	}

	// Upsert both live cards via HTTP.
	showTrue := true
	rawTurnCard := doReq(http.MethodPost, "/api/v1/channels/live-cards", map[string]any{
		"channel":           "feishu:work",
		"session_key":       "oc_chat1",
		"chat_id":           "oc_chat1",
		"chat_type":         "p2p",
		"subject_kind":      "turn",
		"thread_id":         thTurn.ID,
		"turn_id":           turnDone.ID,
		"origin_message_id": "om_u1",
		"current_run_id":    runDone.ID,
		"show_process":      showTrue,
		"render_state_json": `{"mode":"cardkit","card_id":"ck_1","message_id":"om_c1","seq_high_water":256}`,
		"started_at":        now,
	}, http.StatusOK)
	var turnCardDTO openapi.ChannelLiveCardDTO
	if err := json.Unmarshal(rawTurnCard, &turnCardDTO); err != nil {
		t.Fatalf("unmarshal turnCardDTO: %v", err)
	}
	if turnCardDTO.Id == "" || !turnCardDTO.ShowProcess {
		t.Fatalf("unexpected turnCardDTO: %+v", turnCardDTO)
	}

	doReq(http.MethodPost, "/api/v1/channels/live-cards", map[string]any{
		"channel":           "feishu:work",
		"session_key":       "oc_chat1",
		"chat_id":           "oc_chat1",
		"subject_kind":      "matter",
		"matter_id":         mGate.ID,
		"origin_message_id": "om_u2",
		"show_process":      showTrue,
		"title":             "Need Auth",
		"render_state_json": `{"mode":"cardkit","card_id":"ck_2","message_id":"om_c2","seq_high_water":256}`,
		"started_at":        now,
	}, http.StatusOK)

	// Reconcile endpoint hydrates authoritative phases + final_text + usage.
	rawRec := doReq(http.MethodGet, "/api/v1/channels/live-cards/reconcile?channel=feishu:work", nil, http.StatusOK)
	var recResp openapi.ReconcileChannelLiveCardsResponse
	if err := json.Unmarshal(rawRec, &recResp); err != nil {
		t.Fatalf("unmarshal reconcile resp: %v", err)
	}
	if len(recResp.Cards) != 2 {
		t.Fatalf("expected 2 active cards from reconcile, got %d", len(recResp.Cards))
	}
	var gotTurn, gotMatter *openapi.ReconciledChannelLiveCardDTO
	for i := range recResp.Cards {
		c := &recResp.Cards[i]
		if c.Card.SubjectKind == openapi.ChannelLiveCardDTOSubjectKindTurn {
			gotTurn = c
		} else {
			gotMatter = c
		}
	}
	if gotTurn == nil || gotTurn.Phase != openapi.ReconciledChannelLiveCardDTOPhaseCompleted || gotTurn.FinalText == nil || *gotTurn.FinalText != "最终回复内容" || gotTurn.TokensIn == nil || *gotTurn.TokensIn != 4500 {
		t.Fatalf("unexpected reconciled turn card: %+v", gotTurn)
	}
	if gotMatter == nil || gotMatter.Phase != openapi.ReconciledChannelLiveCardDTOPhaseWaitingDecision {
		t.Fatalf("expected open-gate matter card phase waiting_decision, got %+v", gotMatter)
	}

	// PATCH settle the turn card -> reconcile now returns only the remaining unsettled matter card.
	doReq(http.MethodPatch, "/api/v1/channels/live-cards/"+turnCardDTO.Id, map[string]any{
		"last_rendered_version": 4,
		"settled":               true,
	}, http.StatusOK)
	rawRec2 := doReq(http.MethodGet, "/api/v1/channels/live-cards/reconcile?channel=feishu:work", nil, http.StatusOK)
	var recResp2 openapi.ReconcileChannelLiveCardsResponse
	if err := json.Unmarshal(rawRec2, &recResp2); err != nil {
		t.Fatalf("unmarshal reconcile resp 2: %v", err)
	}
	if len(recResp2.Cards) != 1 || recResp2.Cards[0].Card.SubjectKind != openapi.ChannelLiveCardDTOSubjectKindMatter {
		t.Fatalf("expected 1 remaining unsettled matter card after settling turn card, got %+v", recResp2.Cards)
	}

	// Opus P2-4: Active matter whose latest run succeeded (awaiting OnRunTerminal milestone) MUST
	// stay phase="running" so reconcile never emits a premature duplicate completion reply.
	mPendingThread := domain.Thread{
		ID: domain.NewID(), TenantID: scope.TenantID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID,
		Kind: domain.ThreadKindMatter, State: domain.ThreadStateOpen, Title: "Awaiting Milestone", CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Threads().CreateThread(ctx, scope, mPendingThread); err != nil {
		t.Fatalf("CreateThread active matter: %v", err)
	}
	mPendingTurn, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID: domain.NewID(), TenantID: scope.TenantID, ThreadID: mPendingThread.ID, Seq: 1,
		Origin: "channel", UserText: "run", Status: domain.TurnStatusSucceeded, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("CreateTurn active matter: %v", err)
	}
	mPendingMilestone := domain.Matter{
		ID: domain.NewID(), TenantID: scope.TenantID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID,
		ThreadID: mPendingThread.ID, Title: "Awaiting Milestone", State: domain.MatterStateActive, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Matters().CreateMatter(ctx, scope, mPendingMilestone); err != nil {
		t.Fatalf("CreateMatter active: %v", err)
	}
	if err := st.Runs().CreateRun(ctx, scope, domain.Run{
		ID: domain.NewID(), TenantID: scope.TenantID, MatterID: mPendingMilestone.ID, ThreadID: mPendingThread.ID, TurnID: mPendingTurn.ID,
		NodeID: "devbox", HarnessInstanceID: "codex", State: domain.RunStateSucceeded,
		Summary: "done text", CreatedAt: now, FinishedAt: &doneAt, UpdatedAt: doneAt,
	}); err != nil {
		t.Fatalf("CreateRun active matter: %v", err)
	}
	doReq(http.MethodPost, "/api/v1/channels/live-cards", map[string]any{
		"channel":           "feishu:p24",
		"session_key":       "oc_chat1",
		"chat_id":           "oc_chat1",
		"subject_kind":      "matter",
		"matter_id":         mPendingMilestone.ID,
		"show_process":      true,
		"title":             "Awaiting Milestone",
		"render_state_json": `{}`,
		"started_at":        now,
	}, http.StatusOK)
	rawRecP24 := doReq(http.MethodGet, "/api/v1/channels/live-cards/reconcile?channel=feishu:p24", nil, http.StatusOK)
	var recP24 openapi.ReconcileChannelLiveCardsResponse
	if err := json.Unmarshal(rawRecP24, &recP24); err != nil {
		t.Fatalf("unmarshal recP24: %v", err)
	}
	if len(recP24.Cards) != 1 || recP24.Cards[0].Phase != openapi.ReconciledChannelLiveCardDTOPhaseRunning {
		t.Fatalf("P2-4: active matter awaiting milestone must reconcile as running, got %+v", recP24.Cards)
	}

	// Opus P2-5: Cross-user UpsertChannelLiveCard referencing another owner's thread/turn must return ErrForbidden.
	otherScope := domain.AuthScope{TenantID: scope.TenantID, UserID: "other-user"}
	if _, err := st.Routing().UpsertChannelLiveCard(ctx, otherScope, domain.ChannelLiveCard{
		Channel:     "feishu:work",
		SessionKey:  "oc_other",
		SubjectKind: domain.LiveCardSubjectTurn,
		ThreadID:    thTurn.ID,
		TurnID:      turnDone.ID,
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("P2-5: cross-owner UpsertChannelLiveCard expected ErrForbidden, got %v", err)
	}
}

type failingBatchThreadsRepo struct {
	domain.ThreadRepo
	err error
}

func (f failingBatchThreadsRepo) ListTurnsByIDs(context.Context, domain.AuthScope, []string) (map[string]domain.Turn, error) {
	return nil, f.err
}

type failingBatchStore struct {
	domain.Store
	threads domain.ThreadRepo
}

func (f failingBatchStore) Threads() domain.ThreadRepo { return f.threads }

// TestChannelLiveCardsReconcilePropagatesStoreError covers Opus Recheck 1 P2-C:
// any DB error during reconcile batch hydration MUST return HTTP 500 instead of fabricating phase="canceled".
func TestChannelLiveCardsReconcilePropagatesStoreError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	now := time.Now().UTC().Truncate(time.Second)

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "live-cards-err.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	th := domain.Thread{
		ID: domain.NewID(), TenantID: scope.TenantID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID,
		Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "Err Test", CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Threads().CreateThread(ctx, scope, th); err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	turn, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID: domain.NewID(), TenantID: scope.TenantID, ThreadID: th.ID, Seq: 1,
		Origin: "channel", UserText: "hi", Status: domain.TurnStatusRunning, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("CreateTurn: %v", err)
	}
	if _, err := st.Routing().UpsertChannelLiveCard(ctx, scope, domain.ChannelLiveCard{
		Channel:         "feishu:err",
		SessionKey:      "oc_err",
		ChatID:          "oc_err",
		SubjectKind:     domain.LiveCardSubjectTurn,
		ThreadID:        th.ID,
		TurnID:          turn.ID,
		ShowProcess:     true,
		RenderStateJSON: "{}",
		StartedAt:       now,
	}); err != nil {
		t.Fatalf("UpsertChannelLiveCard: %v", err)
	}

	wrapped := failingBatchStore{
		Store:   st,
		threads: failingBatchThreadsRepo{ThreadRepo: st.Threads(), err: errors.New("sqlite busy")},
	}
	metrics := obs.NewMetrics()
	auth := vault.NewAuthService(st.Auth())
	eng := engine.NewService(wrapped, metrics)
	srv := New(Config{HubID: "test"}, nil, wrapped, eng, auth, metrics, obs.NewLocalTracer(32))
	defer srv.Close()

	tok, err := auth.IssueAccessToken(ctx, scope, "owner", []string{vault.ScopeAPIFull}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/channels/live-cards/reconcile?channel=feishu:err", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("P2-C: expected HTTP 500 when batch hydration fails, got %d", resp.StatusCode)
	}
}
