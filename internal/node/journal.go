// Package node implements the alex node runtime, its local SQLite Execution Journal,
// outbound WSS transport, atomic slot admission, and reconnect reconciliation.
package node

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"

	glebsqlite "github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/internal/domain"
)

const journalSchema = `
CREATE TABLE IF NOT EXISTS journal_runs (
	run_id TEXT PRIMARY KEY,
	matter_id TEXT NOT NULL,
	step_id TEXT NOT NULL,
	state TEXT NOT NULL,
	latest_seq INTEGER NOT NULL DEFAULT 0,
	acked_seq INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS journal_events (
	run_id TEXT NOT NULL,
	seq INTEGER NOT NULL,
	matter_id TEXT NOT NULL,
	step_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	summary TEXT NOT NULL,
	payload_json BLOB,
	terminal INTEGER NOT NULL DEFAULT 0,
	terminal_state TEXT NOT NULL DEFAULT '',
	error_code TEXT NOT NULL DEFAULT '',
	error_message TEXT NOT NULL DEFAULT '',
	tokens_in INTEGER NOT NULL DEFAULT 0,
	tokens_out INTEGER NOT NULL DEFAULT 0,
	cost_usd REAL NOT NULL DEFAULT 0,
	session_id TEXT NOT NULL DEFAULT '',
	checkpoint_ref TEXT NOT NULL DEFAULT '',
	worktree_path TEXT NOT NULL DEFAULT '',
	changed_files_json TEXT NOT NULL DEFAULT '[]',
	occurred_at INTEGER NOT NULL,
	PRIMARY KEY (run_id, seq)
);

CREATE INDEX IF NOT EXISTS idx_journal_runs_gc
	ON journal_runs(state, updated_at);
`

type journalRunRow struct {
	RunID     string `gorm:"column:run_id;primaryKey"`
	MatterID  string `gorm:"column:matter_id"`
	StepID    string `gorm:"column:step_id"`
	State     string `gorm:"column:state"`
	LatestSeq int64  `gorm:"column:latest_seq"`
	AckedSeq  int64  `gorm:"column:acked_seq"`
	CreatedAt int64  `gorm:"column:created_at"`
	UpdatedAt int64  `gorm:"column:updated_at"`
}

func (journalRunRow) TableName() string { return "journal_runs" }

type journalEventRow struct {
	RunID            string `gorm:"column:run_id;primaryKey"`
	Seq              int64  `gorm:"column:seq;primaryKey"`
	MatterID         string `gorm:"column:matter_id"`
	StepID           string `gorm:"column:step_id"`
	Kind             string `gorm:"column:kind"`
	Summary          string `gorm:"column:summary"`
	PayloadJSON      []byte `gorm:"column:payload_json"`
	Terminal         bool   `gorm:"column:terminal"`
	TerminalState    string `gorm:"column:terminal_state"`
	ErrorCode        string `gorm:"column:error_code"`
	ErrorMessage     string `gorm:"column:error_message"`
	UsageProtocol    string
	CostSource       string
	CacheReadTokens  *int64
	CacheWriteTokens *int64
	TokensIn         int64   `gorm:"column:tokens_in"`
	TokensOut        int64   `gorm:"column:tokens_out"`
	CostUSD          float64 `gorm:"column:cost_usd"`
	SessionID        string  `gorm:"column:session_id"`
	CheckpointRef    string  `gorm:"column:checkpoint_ref"`
	WorktreePath     string  `gorm:"column:worktree_path"`
	ChangedFilesJSON string  `gorm:"column:changed_files_json"`
	OccurredAt       int64   `gorm:"column:occurred_at"`
}

func (journalEventRow) TableName() string { return "journal_events" }

// Journal is the Node-local SQLite WAL execution log that survives Hub restarts.
type Journal struct {
	sqlDB *sql.DB
	db    *gorm.DB
}

// OpenJournal opens or creates the Node's local SQLite WAL journal.
func OpenJournal(ctx context.Context, dbPath string) (*Journal, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)", dbPath)
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("node.open_journal(%s): %w", dbPath, err)
	}
	sqlDB.SetMaxOpenConns(1)
	if _, err := sqlDB.ExecContext(ctx, journalSchema); err != nil {
		return nil, fmt.Errorf("node.open_journal.schema: %w", errors.Join(err, sqlDB.Close()))
	}
	for _, alter := range []string{
		`ALTER TABLE journal_events ADD COLUMN usage_protocol TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE journal_events ADD COLUMN cost_source TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE journal_events ADD COLUMN cache_read_tokens INTEGER`,
		`ALTER TABLE journal_events ADD COLUMN cache_write_tokens INTEGER`,
		`ALTER TABLE journal_events ADD COLUMN session_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE journal_events ADD COLUMN checkpoint_ref TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE journal_events ADD COLUMN worktree_path TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE journal_events ADD COLUMN changed_files_json TEXT NOT NULL DEFAULT '[]'`,
	} {
		if _, err := sqlDB.ExecContext(ctx, alter); err != nil && !isDuplicateColumnErr(err) {
			return nil, fmt.Errorf("node.open_journal.migrate: %w", errors.Join(err, sqlDB.Close()))
		}
	}
	db, err := gorm.Open(glebsqlite.Dialector{DriverName: "sqlite", Conn: sqlDB}, &gorm.Config{
		Logger:                                   logger.Default.LogMode(logger.Silent),
		DisableForeignKeyConstraintWhenMigrating: true,
		SkipDefaultTransaction:                   true,
	})
	if err != nil {
		return nil, fmt.Errorf("node.open_journal.gorm: %w", errors.Join(err, sqlDB.Close()))
	}
	return &Journal{sqlDB: sqlDB, db: db}, nil
}

// Close closes the local journal database.
func (j *Journal) Close() error {
	return j.sqlDB.Close()
}

// RegisterRun inserts a Run into the local journal. Returns (false, nil) if already present.
func (j *Journal) RegisterRun(ctx context.Context, runID, matterID, stepID string) (bool, error) {
	var existing journalRunRow
	err := j.db.WithContext(ctx).Where("run_id = ?", runID).First(&existing).Error
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, err
	}
	now := time.Now().UTC().UnixNano()
	if err := j.db.WithContext(ctx).Create(&journalRunRow{
		RunID:     runID,
		MatterID:  matterID,
		StepID:    stepID,
		State:     string(domain.RunStateRunning),
		LatestSeq: 0,
		AckedSeq:  0,
		CreatedAt: now,
		UpdatedAt: now,
	}).Error; err != nil {
		return false, err
	}
	return true, nil
}

// DeleteRun removes a pre-registered Run that was rejected before execution began,
// preventing ghost 'running' rows from polluting local reconciliation snapshots.
func (j *Journal) DeleteRun(ctx context.Context, runID string) error {
	return j.db.WithContext(ctx).Where("run_id = ? AND latest_seq = 0", runID).Delete(&journalRunRow{}).Error
}

// FinalizeOrphanRuns marks persisted non-terminal runs that have no live process in activeRunIDs
// as failed_transient by appending a durable synthetic terminal event (with acked_seq left behind
// latest_seq so the next Hub reconnect replays it cleanly through standard journal reconciliation).
func (j *Journal) FinalizeOrphanRuns(ctx context.Context, activeRunIDs map[string]struct{}, reason string) (int, error) {
	var rows []journalRunRow
	if err := j.db.WithContext(ctx).
		Where("state IN ?", []string{string(domain.RunStateRunning), string(domain.RunStateAwaitingApproval)}).
		Order("created_at ASC").
		Find(&rows).Error; err != nil {
		return 0, fmt.Errorf("node.journal.list_orphans: %w", err)
	}
	finalized := 0
	for _, r := range rows {
		if _, alive := activeRunIDs[r.RunID]; alive {
			continue
		}
		ev := &nodepb.RunJournalEvent{
			RunId:            r.RunID,
			MatterId:         r.MatterID,
			StepId:           r.StepID,
			Kind:             "terminal",
			Summary:          reason,
			Terminal:         true,
			TerminalState:    string(domain.RunStateFailedTransient),
			ErrorCode:        "node_restarted",
			ErrorMessage:     reason,
			OccurredAtUnixNs: time.Now().UTC().UnixNano(),
		}
		if _, err := j.AppendEvent(ctx, ev); err != nil {
			return finalized, fmt.Errorf("node.journal.finalize_orphan(%s): %w", r.RunID, err)
		}
		finalized++
	}
	return finalized, nil
}

// AppendEvent durably writes the next monotonically sequenced event for a Run.
func (j *Journal) AppendEvent(ctx context.Context, ev *nodepb.RunJournalEvent) (int64, error) {
	var assignedSeq int64
	changedJSON := "[]"
	if len(ev.ChangedFiles) > 0 {
		if raw, err := json.Marshal(ev.ChangedFiles); err == nil {
			changedJSON = string(raw)
		}
	}
	err := j.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var run journalRunRow
		if err := tx.Where("run_id = ?", ev.RunId).First(&run).Error; err != nil {
			return err
		}
		assignedSeq = run.LatestSeq + 1
		ev.Seq = assignedSeq
		if ev.OccurredAtUnixNs == 0 {
			ev.OccurredAtUnixNs = time.Now().UTC().UnixNano()
		}
		if err := tx.Create(&journalEventRow{
			RunID:            ev.RunId,
			Seq:              assignedSeq,
			MatterID:         ev.MatterId,
			StepID:           ev.StepId,
			Kind:             ev.Kind,
			Summary:          ev.Summary,
			PayloadJSON:      ev.PayloadJson,
			Terminal:         ev.Terminal,
			TerminalState:    ev.TerminalState,
			ErrorCode:        ev.ErrorCode,
			ErrorMessage:     ev.ErrorMessage,
			UsageProtocol:    ev.UsageProtocol,
			CostSource:       ev.CostSource,
			CacheReadTokens:  ev.CacheReadTokens,
			CacheWriteTokens: ev.CacheWriteTokens,
			TokensIn:         ev.TokensIn,
			TokensOut:        ev.TokensOut,
			CostUSD:          ev.CostUsd,
			SessionID:        ev.SessionId,
			CheckpointRef:    ev.CheckpointRef,
			WorktreePath:     ev.WorktreePath,
			ChangedFilesJSON: changedJSON,
			OccurredAt:       ev.OccurredAtUnixNs,
		}).Error; err != nil {
			return err
		}
		updates := map[string]any{
			"latest_seq": assignedSeq,
			"updated_at": time.Now().UTC().UnixNano(),
		}
		if ev.Terminal && ev.TerminalState != "" {
			updates["state"] = ev.TerminalState
		}
		return tx.Model(&journalRunRow{}).Where("run_id = ?", ev.RunId).Updates(updates).Error
	})
	if err != nil {
		return 0, fmt.Errorf("node.journal.append(%s): %w", ev.RunId, err)
	}
	return assignedSeq, nil
}

// MarkAcked advances the Hub-acknowledged sequence cursor for a Run.
func (j *Journal) MarkAcked(ctx context.Context, runID string, ackedSeq int64) error {
	return j.db.WithContext(ctx).Model(&journalRunRow{}).
		Where("run_id = ? AND acked_seq < ?", runID, ackedSeq).
		Updates(map[string]any{
			"acked_seq":  ackedSeq,
			"updated_at": time.Now().UTC().UnixNano(),
		}).Error
}

// PruneAckedTerminalRuns deletes fully Hub-acknowledged terminal runs (and their journal_events)
// older than olderThan in bounded batches so journal.db never grows without bound.
func (j *Journal) PruneAckedTerminalRuns(ctx context.Context, olderThan time.Time, limit int) (int64, error) {
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	terminalStates := []string{
		string(domain.RunStateSucceeded),
		string(domain.RunStateFailedQuota),
		string(domain.RunStateFailedTransient),
		string(domain.RunStateFailedFatal),
		string(domain.RunStateCanceled),
	}
	cutoffNS := olderThan.UTC().UnixNano()
	var pruned int64
	err := j.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var runIDs []string
		if err := tx.Model(&journalRunRow{}).
			Where("acked_seq >= latest_seq AND state IN ? AND updated_at <= ?", terminalStates, cutoffNS).
			Order("updated_at ASC").
			Limit(limit).
			Pluck("run_id", &runIDs).Error; err != nil {
			return err
		}
		if len(runIDs) == 0 {
			return nil
		}
		if err := tx.Where("run_id IN ?", runIDs).Delete(&journalEventRow{}).Error; err != nil {
			return err
		}
		res := tx.Where("run_id IN ?", runIDs).Delete(&journalRunRow{})
		if res.Error != nil {
			return res.Error
		}
		pruned = res.RowsAffected
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("node.journal.prune: %w", err)
	}
	return pruned, nil
}

// ListSnapshots returns all runs that are either active or still have unacked events to reconcile.
func (j *Journal) ListSnapshots(ctx context.Context) ([]*nodepb.RunSnapshot, error) {
	var rows []journalRunRow
	if err := j.db.WithContext(ctx).
		Where("acked_seq < latest_seq OR state IN ?", []string{string(domain.RunStateRunning), string(domain.RunStateAwaitingApproval)}).
		Order("created_at ASC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*nodepb.RunSnapshot, 0, len(rows))
	for _, r := range rows {
		out = append(out, &nodepb.RunSnapshot{
			RunId:     r.RunID,
			MatterId:  r.MatterID,
			StepId:    r.StepID,
			State:     r.State,
			LatestSeq: r.LatestSeq,
		})
	}
	return out, nil
}

// ReplayAfter returns all durable journal events for runID with seq > afterSeq in order.
func (j *Journal) ReplayAfter(ctx context.Context, runID string, afterSeq int64) ([]*nodepb.RunJournalEvent, error) {
	var rows []journalEventRow
	if err := j.db.WithContext(ctx).
		Where("run_id = ? AND seq > ?", runID, afterSeq).
		Order("seq ASC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*nodepb.RunJournalEvent, 0, len(rows))
	for _, r := range rows {
		var changed []string
		if r.ChangedFilesJSON != "" && r.ChangedFilesJSON != "[]" {
			if uErr := json.Unmarshal([]byte(r.ChangedFilesJSON), &changed); uErr != nil {
				changed = nil
			}
		}
		out = append(out, &nodepb.RunJournalEvent{
			RunId:            r.RunID,
			MatterId:         r.MatterID,
			StepId:           r.StepID,
			Seq:              r.Seq,
			Kind:             r.Kind,
			Summary:          r.Summary,
			PayloadJson:      r.PayloadJSON,
			Terminal:         r.Terminal,
			TerminalState:    r.TerminalState,
			ErrorCode:        r.ErrorCode,
			ErrorMessage:     r.ErrorMessage,
			UsageProtocol:    r.UsageProtocol,
			CostSource:       r.CostSource,
			CacheReadTokens:  r.CacheReadTokens,
			CacheWriteTokens: r.CacheWriteTokens,
			TokensIn:         r.TokensIn,
			TokensOut:        r.TokensOut,
			CostUsd:          r.CostUSD,
			SessionId:        r.SessionID,
			CheckpointRef:    r.CheckpointRef,
			WorktreePath:     r.WorktreePath,
			ChangedFiles:     changed,
			OccurredAtUnixNs: r.OccurredAt,
		})
	}
	return out, nil
}

func isDuplicateColumnErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return len(msg) > 0 && (containsFold(msg, "duplicate column") || containsFold(msg, "already exists"))
}

func containsFold(s, sub string) bool {
	if len(sub) > len(s) {
		return false
	}
	for i := 0; i <= len(s)-len(sub); i++ {
		match := true
		for j := range len(sub) {
			a := s[i+j]
			b := sub[j]
			if a >= 'A' && a <= 'Z' {
				a += 'a' - 'A'
			}
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if a != b {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
