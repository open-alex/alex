package store

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store/storetest"
)

var openEmptyStore = storetest.NewOpener(Open)

func execFixture(t *testing.T, ctx context.Context, db messageWriter, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(ctx, query, args...); err != nil {
		t.Fatal(err)
	}
}

func openTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	return testStoreUsing(t, openEmptyStore)
}

func testStoreUsing(t *testing.T, open func(context.Context, string) (*Store, error)) (*Store, string) {
	t.Helper()
	return testStoreContext(t.Context(), t, open)
}
func testStoreContext(ctx context.Context, t *testing.T, open func(context.Context, string) (*Store, error)) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "alex.db")
	s, err := open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, dir
}

func TestMissionAppendOnlyAndTriggers(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	m, rev1, err := s.CreateMission(ctx, domain.Mission{
		AgentID: "agt_1",
		Title:   "Ship Alex v0.1",
	}, "Implement Hub and Dual Nodes", []string{"Zero ENV secrets"}, []string{"M1"}, "owner_lpx")
	if err != nil {
		t.Fatalf("CreateMission: %v", err)
	}
	if rev1.RevisionNo != 1 {
		t.Fatalf("want revision_no=1, got %d", rev1.RevisionNo)
	}

	m2, rev2, err := s.ReviseMission(ctx, m.ID, "Implement Hub, Dual Nodes, and Eval Suite", []string{"Zero ENV secrets", "Ledger<=500"}, []string{"M1", "M2"}, "owner_lpx", "added eval scope")
	if err != nil {
		t.Fatalf("ReviseMission: %v", err)
	}
	if m2.CurrentRevisionNo != 2 || rev2.RevisionNo != 2 {
		t.Fatalf("want revision 2, got mission=%d rev=%d", m2.CurrentRevisionNo, rev2.RevisionNo)
	}

	if _, err := s.Writer().ExecContext(ctx, `DELETE FROM missions WHERE id=?`, string(m.ID)); err == nil {
		t.Fatal("expected BEFORE DELETE trigger on missions to reject DELETE")
	}
	if _, err := s.Writer().ExecContext(ctx, `DELETE FROM mission_revisions WHERE id=?`, string(rev1.ID)); err == nil {
		t.Fatal("expected BEFORE DELETE trigger on mission_revisions to reject DELETE")
	}
	if _, err := s.Writer().ExecContext(ctx, `UPDATE mission_revisions SET goal='tampered' WHERE id=?`, string(rev1.ID)); err == nil {
		t.Fatal("expected BEFORE UPDATE trigger on mission_revisions to reject UPDATE")
	}

	gotM, revs, err := s.GetMission(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMission: %v", err)
	}
	if gotM.CurrentRevisionNo != 2 || len(revs) != 2 {
		t.Fatalf("want 2 immutable revisions, got revNo=%d len=%d", gotM.CurrentRevisionNo, len(revs))
	}
}

func TestMessageSearchAcrossThreads(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	if _, err := s.AppendMessage(ctx, domain.Message{
		ThreadID:   "thr_1",
		SenderType: "assistant",
		Direction:  "outbound",
		Content:    "Verified wireguard gateway latency and sqlite synchronous NORMAL throughput.",
	}); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}
	if _, err := s.AppendMessage(ctx, domain.Message{
		ThreadID:   "thr_2",
		SenderType: "user",
		Direction:  "inbound",
		Content:    "Please prepare coffee.",
	}); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}

	hits, err := s.SearchMessages(ctx, "wireguard", 10, "")
	if err != nil {
		t.Fatalf("SearchMessages: %v", err)
	}
	if len(hits) != 1 || hits[0].ThreadID != "thr_1" {
		t.Fatalf("unexpected hits: %+v", hits)
	}
}

func TestVaultEncryptionAndBackupRestoreSafeLanding(t *testing.T) {
	ctx := context.Background()
	s, dir := testStoreUsing(t, Open)

	key, encoded, err := GenerateRecoveryKey()
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "recovery.key")
	if err := WriteRecoveryKeyFile(keyPath, encoded); err != nil {
		t.Fatal(err)
	}
	loadedKey, err := LoadRecoveryKeyFile(keyPath)
	if err != nil || !bytes.Equal(key, loadedKey) {
		t.Fatalf("recovery key roundtrip mismatch: %v", err)
	}

	vault, err := NewVault(s, loadedKey)
	if err != nil {
		t.Fatal(err)
	}
	secretPlain := "sk-super-secret-plaintext-token-9988"
	if err := vault.SetSecret(ctx, "github_pat", "global", secretPlain); err != nil {
		t.Fatal(err)
	}
	// Verify plaintext is NOT present in SQLite ciphertext column.
	var ct []byte
	if err := s.Reader().QueryRowContext(ctx, `SELECT ciphertext FROM vault_secrets WHERE name='github_pat'`).Scan(&ct); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ct), secretPlain) {
		t.Fatal("plaintext leaked into sqlite ciphertext!")
	}
	gotSecret, scope, err := vault.GetSecret(ctx, "github_pat")
	if err != nil || gotSecret != secretPlain || scope != "global" {
		t.Fatalf("vault decrypt mismatch: %q %q %v", gotSecret, scope, err)
	}

	// Seed active session, enabled trigger, and pending outbox before backup.
	if _, err := s.CreateTrigger(ctx, domain.Trigger{AgentID: "agt_1", Kind: "cron", ScheduleExpr: "0 * * * *", Enabled: true, NextRunAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", ChatID: "cht_1", IdempotencyKey: "k1", PayloadJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSession(ctx, domain.Session{ID: "ses_live", ThreadID: "thr_1", NodeID: "nod_1", Harness: domain.HarnessCC, Status: domain.SessionRunning}); err != nil {
		t.Fatal(err)
	}

	backupPath := filepath.Join(dir, "snapshot.db")
	if err := s.Backup(ctx, backupPath); err != nil {
		t.Fatalf("Backup: %v", err)
	}

	restoredPath := filepath.Join(dir, "restored", "alex.db")
	rs, err := Restore(ctx, backupPath, restoredPath)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	defer func() { _ = rs.Close() }()

	flag, _ := rs.GetSystemState(ctx, "restore_flag")
	if flag != "1" {
		t.Fatalf("want restore_flag=1, got %q", flag)
	}
	var enabled, paused int
	if err := rs.Reader().QueryRowContext(ctx, `SELECT enabled, paused_by_restore FROM triggers LIMIT 1`).Scan(&enabled, &paused); err != nil {
		t.Fatal(err)
	}
	if enabled != 0 || paused != 1 {
		t.Fatalf("trigger not paused safely on restore: enabled=%d paused=%d", enabled, paused)
	}
	var obStatus string
	if err := rs.Reader().QueryRowContext(ctx, `SELECT status FROM outbox WHERE idempotency_key='k1'`).Scan(&obStatus); err != nil {
		t.Fatal(err)
	}
	if obStatus != "needs_review" {
		t.Fatalf("want outbox status=needs_review, got %q", obStatus)
	}
	gotSess, err := rs.GetSession(ctx, "ses_live")
	if err != nil || gotSess.Status != domain.SessionOutcomeUnknown {
		t.Fatalf("want restored running session = outcome_unknown, got %+v err=%v", gotSess.Status, err)
	}
	// Vault secret must remain decryptable with exported recovery key after restore.
	rVault, _ := NewVault(rs, loadedKey)
	gotSecret2, _, err := rVault.GetSecret(ctx, "github_pat")
	if err != nil || gotSecret2 != secretPlain {
		t.Fatalf("restored vault decrypt failed: %v", err)
	}
}

// Run migrations again on a newly opened database to check idempotence.
func migratedStore(t *testing.T, ctx context.Context) *Store {
	t.Helper()
	s, _ := testStoreContext(ctx, t, Open)
	if err := s.migrate(ctx); err != nil {
		t.Fatalf("idempotent migrate: %v", err)
	}
	return s
}

func TestV2MigrationRecallAndTriggerCRUD(t *testing.T) {
	ctx := context.Background()
	s := migratedStore(t, ctx)
	ver, _ := s.GetSystemState(ctx, "schema_version")
	if ver != "6" {
		t.Fatalf("want schema_version=6, got %q", ver)
	}

	// Session tier + handoff link roundtrip.
	sess, err := s.CreateSession(ctx, domain.Session{
		ID:                   "ses_v2",
		ThreadID:             "thr_v2",
		NodeID:               "nod_1",
		Harness:              domain.HarnessAgy,
		Tier:                 "workhorse",
		HandoffFromSessionID: "ses_prev",
		Status:               domain.SessionDetachedExternal,
	})
	if err != nil {
		t.Fatal(err)
	}
	gotS, err := s.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotS.Tier != "workhorse" || gotS.HandoffFromSessionID != "ses_prev" || gotS.Status != domain.SessionDetachedExternal {
		t.Fatalf("unexpected v2 session fields: %+v", gotS)
	}

	byNode, err := s.ListSessionsByNode(ctx, sess.NodeID, 0)
	if err != nil || len(byNode) != 1 || !reflect.DeepEqual(byNode[0], gotS) {
		t.Fatalf("list by node disagrees with session: %+v %v", byNode, err)
	}
	byStatus, err := s.ListSessionsByStatus(ctx, sess.Status)
	if err != nil || !reflect.DeepEqual(byStatus, byNode) {
		t.Fatalf("list by status disagrees with node: %+v %v", byStatus, err)
	}

	// External message dedup + recall clears content & hides it from search.
	if _, err := s.AppendMessage(ctx, domain.Message{
		ThreadID:      "thr_v2",
		SenderType:    "user",
		SenderID:      "feishu",
		Direction:     "inbound",
		Content:       "sensitive feishu recalltoken123 临时口令",
		ExternalMsgID: "om_abc123",
	}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SearchMessages(ctx, "recalltoken123", 5, "")
	if err != nil || len(hits) != 1 {
		t.Fatalf("expected a hit before recall, got %v err=%v", hits, err)
	}
	recalled, err := s.RecallMessageByExternalID(ctx, "om_abc123")
	if err != nil || !recalled.Recalled || recalled.Content != "" {
		t.Fatalf("unexpected recalled message: %+v err=%v", recalled, err)
	}
	hits, err = s.SearchMessages(ctx, "recalltoken123 口令", 5, "")
	if err != nil || len(hits) != 0 {
		t.Fatalf("expected no hits after recall, got %v err=%v", hits, err)
	}
	msgs, err := s.ListMessages(ctx, "thr_v2", 10)
	if err != nil || len(msgs) != 1 || !msgs[0].Recalled || msgs[0].Content != "" {
		t.Fatalf("expected recalled message masked in ListMessages, got %+v err=%v", msgs, err)
	}

	// Trigger CRUD.
	tr, err := s.CreateTrigger(ctx, domain.Trigger{
		AgentID:      "agt_1",
		Name:         "Daily Digest",
		Kind:         "cron",
		ScheduleExpr: "0 9 * * *",
		Prompt:       "Summarize active threads",
		Tier:         "fast",
		Mode:         "new_session",
		CoalesceKey:  "digest",
		Enabled:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	gotTr, err := s.GetTrigger(ctx, tr.ID)
	if err != nil || gotTr.Name != "Daily Digest" || gotTr.Tier != "fast" || gotTr.CoalesceKey != "digest" {
		t.Fatalf("unexpected trigger: %+v err=%v", gotTr, err)
	}
	if err := s.RecordTriggerExecution(ctx, tr.ID, time.Now().UTC().Add(time.Hour), "", 1, 2); err != nil {
		t.Fatal(err)
	}
	gotTr, _ = s.GetTrigger(ctx, tr.ID)
	if gotTr.RunCount != 1 || gotTr.CoalescedCount != 2 {
		t.Fatalf("expected run=1 coalesced=2, got %+v", gotTr)
	}
	if err := s.DeleteTrigger(ctx, tr.ID); err != nil {
		t.Fatal(err)
	}
}

func TestV4MigrationTrustDomainIsolationAndVisibility(t *testing.T) {
	ctx := context.Background()
	s := migratedStore(t, ctx)
	chat, err := s.UpsertChat(ctx, domain.Chat{Channel: "feishu", ExternalChatID: "oc_ext_1", AgentID: "agt_1", PersonaID: "per_ext"})
	if err != nil {
		t.Fatal(err)
	}
	extTD := domain.ExternalTrustDomain("oc_ext_1")
	if err := s.SetChatTrustDomain(ctx, chat.ID, extTD, []string{"read"}); err != nil {
		t.Fatal(err)
	}
	// Immutable: promoting ext:* back to owner MUST fail.
	if err := s.SetChatTrustDomain(ctx, chat.ID, domain.TrustDomainOwner, []string{"*"}); err == nil {
		t.Fatal("expected external trust_domain promotion to fail")
	}
	gotChat, err := s.GetChat(ctx, chat.ID)
	if err != nil || gotChat.TrustDomain != extTD || len(gotChat.PersonaTools) != 1 || gotChat.PersonaTools[0] != "read" {
		t.Fatalf("unexpected v4 chat: %+v err=%v", gotChat, err)
	}

	// Node isolation defaults to L0 and persists L1.
	if err := s.UpsertNode(ctx, domain.Node{ID: "nod_iso", Name: "iso-box", AuthTokenHash: "h"}); err != nil {
		t.Fatal(err)
	}
	gotN, err := s.GetNode(ctx, "nod_iso")
	if err != nil || gotN.Isolation != domain.IsolationL0 {
		t.Fatalf("expected default isolation L0, got %+v err=%v", gotN.Isolation, err)
	}
	if err := s.SetNodeIsolation(ctx, "nod_iso", domain.IsolationL1); err != nil {
		t.Fatal(err)
	}
	gotN, _ = s.GetNode(ctx, "nod_iso")
	if gotN.Isolation != domain.IsolationL1 {
		t.Fatalf("expected L1 after update, got %q", gotN.Isolation)
	}

	// Knowledge visibility filtering (Fail-Closed).
	_, _ = s.UpsertKnowledgeItem(ctx, domain.KnowledgeItem{ID: "k_pub", AgentID: "agt_1", Title: "FAQ", Content: "alpha public", VisibilityRank: domain.VisibilityExternalSafe})
	_, _ = s.UpsertKnowledgeItem(ctx, domain.KnowledgeItem{ID: "k_int", AgentID: "agt_1", Title: "Runbook", Content: "alpha internal", VisibilityRank: domain.VisibilityInternal})
	_, _ = s.UpsertKnowledgeItem(ctx, domain.KnowledgeItem{ID: "k_prv", AgentID: "agt_1", Title: "Key Note", Content: "alpha private", VisibilityRank: domain.VisibilityPrivate})
	_, _ = s.UpsertKnowledgeItem(ctx, domain.KnowledgeItem{ID: "k_bad", AgentID: "agt_1", Title: "Unknown Rank", Content: "alpha badrank", VisibilityRank: 99})

	extHits, err := s.SearchKnowledgeItems(ctx, "agt_1", "alpha", domain.VisibilityExternalSafe, 10)
	if err != nil || len(extHits) != 1 || extHits[0].ID != "k_pub" {
		t.Fatalf("expected only k_pub for external_safe, got %+v err=%v", extHits, err)
	}
	// Invalid max rank fails closed to external_safe.
	badMaxHits, err := s.SearchKnowledgeItems(ctx, "agt_1", "alpha", 42, 10)
	if err != nil || len(badMaxHits) != 1 || badMaxHits[0].ID != "k_pub" {
		t.Fatalf("expected fail-closed external_safe for invalid max rank, got %+v err=%v", badMaxHits, err)
	}
	prvHits, err := s.SearchKnowledgeItems(ctx, "agt_1", "alpha", domain.VisibilityPrivate, 10)
	if err != nil || len(prvHits) != 4 {
		t.Fatalf("expected all 4 items for private, got %d err=%v", len(prvHits), err)
	}
}

func TestV5ToolRunsConsumedGrantsAndResolvedAt(t *testing.T) {
	ctx := context.Background()
	s := migratedStore(t, ctx)

	// ToolRun upsert/merge + secret redaction + attach to message.
	now := time.Now().UTC()
	_, err := s.UpsertToolRun(ctx, domain.ToolRun{
		ID:           "trn_1",
		SessionID:    "ses_1",
		ThreadID:     "thr_1",
		Kind:         "command",
		Tool:         "shell",
		Target:       "go test ./...",
		InputPreview: "Bearer sk-1234567890abcdefghijklmnop",
		Status:       "running",
		StartedAt:    now,
	})
	if err != nil {
		t.Fatal(err)
	}
	doneAt := now.Add(25 * time.Millisecond)
	completion, err := s.UpsertToolRun(ctx, domain.ToolRun{
		ID:            "trn_1",
		SessionID:     "ses_1",
		ThreadID:      "thr_1",
		Status:        "ok",
		OutputPreview: "PASS token=sk-supersecretvalue987654",
		DurationMS:    25,
		CompletedAt:   &doneAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	if completion.Kind != "command" || completion.Tool != "shell" || completion.Target != "go test ./..." || !completion.StartedAt.Equal(now) {
		t.Fatalf("completion lost original tool identity: %+v", completion)
	}
	if _, err := s.UpsertToolRun(ctx, domain.ToolRun{ID: "trn_1", SessionID: "other", ThreadID: "thr_1", Kind: "file", Status: "running"}); err == nil {
		t.Fatal("another session replaced a tool call")
	}
	if err := s.AttachToolRunsToMessage(ctx, "ses_1", "msg_1"); err != nil {
		t.Fatal(err)
	}
	runs, err := s.ListToolRunsByThread(ctx, "thr_1", 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("expected 1 tool run, got %+v err=%v", runs, err)
	}
	if runs[0].MessageID != "msg_1" || runs[0].Status != "ok" || runs[0].DurationMS != 25 || runs[0].CompletedAt == nil {
		t.Fatalf("unexpected merged tool run: %+v", runs[0])
	}
	if strings.Contains(runs[0].InputPreview, "1234567890") || strings.Contains(runs[0].OutputPreview, "supersecretvalue") {
		t.Fatalf("secret leaked in tool_run preview: in=%q out=%q", runs[0].InputPreview, runs[0].OutputPreview)
	}

	// Restart-safe consumed_grants atomic one-shot.
	first, err := s.TryConsumeGrant(ctx, "apr_once")
	if err != nil || !first {
		t.Fatalf("expected first TryConsumeGrant=true, got %v err=%v", first, err)
	}
	second, err := s.TryConsumeGrant(ctx, "apr_once")
	if err != nil || second {
		t.Fatalf("expected second TryConsumeGrant=false, got %v err=%v", second, err)
	}

	// Approval.ResolvedAt persisted and scanned cleanly.
	apr, err := s.CreateApproval(ctx, domain.Approval{
		ID:        "apr_res",
		SessionID: "ses_1",
		ThreadID:  "thr_1",
		NodeID:    "nod_1",
		Kind:      domain.ApprovalToolPerm,
		Payload:   "{}",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ResolveApproval(ctx, apr.ID, domain.ApprovalApproved, "owner"); err != nil {
		t.Fatal(err)
	}
	aprs, err := s.ListApprovals(ctx, string(domain.ApprovalApproved))
	if err != nil || len(aprs) == 0 {
		t.Fatalf("expected resolved approval, got %+v err=%v", aprs, err)
	}
	if aprs[0].ResolvedAt == nil || aprs[0].ResolvedAt.IsZero() {
		t.Fatalf("expected non-nil ResolvedAt after resolve, got %+v", aprs[0])
	}
}

func TestV6MessageAttachmentsRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := migratedStore(t, ctx)
	atts := []domain.MessageAttachment{
		{ID: "ast_1", Name: "shot.png", ContentType: "image/png", SizeBytes: 1234, URL: "/api/v1/assets/ast_1"},
		{ID: "ast_2", Name: "clip.mp4", ContentType: "video/mp4", SizeBytes: 5678, URL: "/api/v1/assets/ast_2"},
	}
	if _, err := s.AppendMessage(ctx, domain.Message{
		ThreadID:    "thr_att",
		SenderType:  "user",
		Direction:   "inbound",
		Content:     "See attached",
		Attachments: atts,
	}); err != nil {
		t.Fatal(err)
	}
	msgs, err := s.ListMessages(ctx, "thr_att", 10)
	if err != nil || len(msgs) != 1 || len(msgs[0].Attachments) != 2 {
		t.Fatalf("expected 2 attachments round-tripped, got %+v err=%v", msgs, err)
	}
	if msgs[0].Attachments[0].ID != "ast_1" || msgs[0].Attachments[1].ContentType != "video/mp4" {
		t.Fatalf("attachment mismatch: %+v", msgs[0].Attachments)
	}
}

func TestRejectFutureSchemaWithoutDowngrade(t *testing.T) {
	ctx := t.Context()
	st, _ := openTestStore(t)
	if err := st.SetSystemState(ctx, "schema_version", "999"); err != nil {
		t.Fatal(err)
	}
	if other, err := Open(ctx, st.Path()); err == nil {
		_ = other.Close()
		t.Fatal("future schema opened")
	}
	if got, _ := st.GetSystemState(ctx, "schema_version"); got != "999" {
		t.Fatalf("version overwritten: %s", got)
	}
}

func TestAlexCredentialPreviews(t *testing.T) {
	for _, kind := range []string{"node", "boot", "pair", "tok", "ses"} {
		raw := "alex_" + kind + "_example-token-value-never-emit"
		if got := RedactAndBoundPreview("value "+raw+" tail", 200); got != "value [REDACTED] tail" {
			t.Errorf("unredacted credential class %s", kind)
		}
	}
}

// `alex` commands open the database of a Hub that is running and writing.
func TestAChangeWaitsForTheOtherProgramsChange(t *testing.T) {
	ctx, path := t.Context(), filepath.Join(t.TempDir(), "alex.db")
	hub, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hub.Close() }()
	command, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = command.Close() }()

	tx, err := command.writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var n int
	if err = tx.QueryRow(`SELECT COUNT(*) FROM nodes`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	written := make(chan error, 1)
	go func() { written <- hub.SetSystemState(ctx, "a", "b") }()
	select {
	case err = <-written:
		written <- err
	case <-time.After(300 * time.Millisecond):
	}
	if _, err = tx.Exec(`UPDATE nodes SET status='offline'`); err != nil {
		t.Fatalf("lost its change to the other program: %v", err)
	}
	if err = errors.Join(tx.Commit(), <-written); err != nil {
		t.Fatal(err)
	}
}

func TestPairingAKnownDeviceKeepsWhatTheOwnerSetOnIt(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "alex.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err = errors.Join(
		s.UpsertNode(ctx, domain.Node{ID: "nod_a", Name: "study", Labels: map[string]string{"alias": "书房"}, Isolation: domain.IsolationL1}),
		s.UpsertNode(ctx, domain.Node{Name: "study"}),
	); err != nil {
		t.Fatal(err)
	}
	if n, err := s.GetNode(ctx, "nod_a"); err != nil || n.Labels["alias"] != "书房" || n.Isolation != domain.IsolationL1 {
		t.Fatalf("%+v %v", n, err)
	}
}

// owner_bindings was made for several people sharing one Alex and never filled.
func TestAnUnusedTableGoesUnlessItHoldsSomething(t *testing.T) {
	ctx, path := t.Context(), filepath.Join(t.TempDir(), "alex.db")
	reopen := func(change string) (left int) {
		t.Helper()
		st, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = st.Close() }()
		if err := st.writer.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name='owner_bindings'`).Scan(&left); err != nil {
			t.Fatal(err)
		}
		execFixture(t, ctx, st.writer, change)
		return left
	}
	const table = `CREATE TABLE owner_bindings (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL);`
	if reopen(table) != 0 {
		t.Fatal("a new database still gets the table")
	}
	if reopen(table+`INSERT INTO owner_bindings VALUES('own_1','me')`) != 0 {
		t.Fatal("the empty table of an older database is still there")
	}
	for range 2 {
		if reopen(`UPDATE owner_bindings SET owner_id='still me' WHERE id='own_1'`) != 1 {
			t.Fatal("a table with rows in it was dropped")
		}
	}
}
