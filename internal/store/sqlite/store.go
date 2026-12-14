// Package sqlite implements domain.Store on pure-Go SQLite WAL + FTS5 using GORM
// strictly as a SQL query proxy (AutoMigrate is disabled; DDL is managed by SQL migrations).
package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	glebsqlite "github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

const (
	defaultBusyTimeoutMS = 5000
	defaultReadConns     = 4
	defaultListLimit     = 100
	maxSafeListRows      = 2000
)

// Store implements domain.Store with a serialized SQLite WAL writer and read-only pool.
type Store struct {
	writerSQL *sql.DB
	readerSQL *sql.DB
	writerDB  *gorm.DB
	readerDB  *gorm.DB
	metrics   *obs.Metrics
}

// Open initializes a SQLite WAL database at dbPath, runs explicit SQL migrations,
// and attaches GORM strictly as a query proxy (no AutoMigrate).
func Open(ctx context.Context, dbPath string, metrics *obs.Metrics) (*Store, error) {
	if metrics == nil {
		metrics = obs.NewMetrics()
	}
	writerDSN := fmt.Sprintf(
		"file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(%d)&_pragma=foreign_keys(ON)&_txlock=immediate",
		dbPath, defaultBusyTimeoutMS,
	)
	writerSQL, err := sql.Open("sqlite", writerDSN)
	if err != nil {
		return nil, fmt.Errorf("sqlite.open_writer(%s): %w", dbPath, err)
	}
	writerSQL.SetMaxOpenConns(1)
	writerSQL.SetMaxIdleConns(1)

	if err := applyMigrations(ctx, writerSQL); err != nil {
		return nil, fmt.Errorf("sqlite.migrate(%s): %w", dbPath, errors.Join(err, writerSQL.Close()))
	}
	if _, err := writerSQL.ExecContext(ctx, "PRAGMA optimize=0x10002"); err != nil {
		obs.Logger(ctx).Warn("sqlite initial pragma optimize failed", "err", err)
	}

	readerDSN := fmt.Sprintf(
		"file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(%d)&_pragma=foreign_keys(ON)&_pragma=query_only(ON)",
		dbPath, defaultBusyTimeoutMS,
	)
	readerSQL, err := sql.Open("sqlite", readerDSN)
	if err != nil {
		return nil, fmt.Errorf("sqlite.open_reader(%s): %w", dbPath, errors.Join(err, writerSQL.Close()))
	}
	readerSQL.SetMaxOpenConns(defaultReadConns)
	readerSQL.SetMaxIdleConns(defaultReadConns)

	gormCfg := &gorm.Config{
		Logger:                                   logger.Default.LogMode(logger.Silent),
		DisableForeignKeyConstraintWhenMigrating: true,
		SkipDefaultTransaction:                   true,
	}
	writerDB, err := gorm.Open(glebsqlite.Dialector{DriverName: "sqlite", Conn: writerSQL}, gormCfg)
	if err != nil {
		return nil, fmt.Errorf("sqlite.gorm_writer: %w", errors.Join(err, readerSQL.Close(), writerSQL.Close()))
	}
	readerDB, err := gorm.Open(glebsqlite.Dialector{DriverName: "sqlite", Conn: readerSQL}, gormCfg)
	if err != nil {
		return nil, fmt.Errorf("sqlite.gorm_reader: %w", errors.Join(err, readerSQL.Close(), writerSQL.Close()))
	}

	s := &Store{
		writerSQL: writerSQL,
		readerSQL: readerSQL,
		writerDB:  writerDB,
		readerDB:  readerDB,
		metrics:   metrics,
	}
	if err := s.Matters().EnsureDefaultTenantAndOwner(ctx); err != nil {
		return nil, fmt.Errorf("sqlite.seed_default: %w", errors.Join(err, s.Close()))
	}
	return s, nil
}

func applyMigrations(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at INTEGER NOT NULL
		)`); err != nil {
		return err
	}
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)

	for _, name := range names {
		var exists int
		err := db.QueryRowContext(ctx, `SELECT 1 FROM schema_migrations WHERE version = ?`, name).Scan(&exists)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		body, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			return err
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			return errors.Join(err, tx.Rollback())
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at) VALUES (?, ?)`, name, time.Now().UTC().UnixNano()); err != nil {
			return errors.Join(err, tx.Rollback())
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Optimize runs SQLite PRAGMA optimize to keep query planner statistics fresh on long-running Hubs.
func (s *Store) Optimize(ctx context.Context) error {
	if s.writerSQL == nil {
		return nil
	}
	if _, err := s.writerSQL.ExecContext(ctx, "PRAGMA optimize"); err != nil {
		return fmt.Errorf("sqlite.optimize: %w", err)
	}
	return nil
}

// Close runs SQLite PRAGMA optimize best-effort and closes both SQLite read and write pools.
func (s *Store) Close() error {
	if s.writerSQL != nil {
		if _, err := s.writerSQL.ExecContext(context.Background(), "PRAGMA optimize"); err != nil {
			obs.Logger(context.Background()).Debug("sqlite close pragma optimize skipped", "err", err)
		}
	}
	return errors.Join(s.readerSQL.Close(), s.writerSQL.Close())
}

// QuickCheck runs SQLite PRAGMA quick_check for offline diagnostics (alex doctor).
func (s *Store) QuickCheck(ctx context.Context) error {
	var res string
	if err := s.readerSQL.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&res); err != nil {
		return fmt.Errorf("sqlite.quick_check: %w", err)
	}
	if res != "ok" {
		return fmt.Errorf("sqlite.quick_check failed: %s", res)
	}
	return nil
}

// BackupTo creates a consistent online snapshot using SQLite VACUUM INTO.
func (s *Store) BackupTo(ctx context.Context, destPath string) (retErr error) {
	// VACUUM INTO accepts an empty file. Create it privately before SQLite
	// starts writing and publish the complete snapshot without overwriting.
	dir, err := os.OpenRoot(filepath.Dir(destPath))
	if err != nil {
		return fmt.Errorf("sqlite.backup_dir: %w", err)
	}
	defer func() { retErr = errors.Join(retErr, dir.Close()) }()
	tmp := ".alex-snapshot-" + domain.NewID() + ".tmp"
	file, err := dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("sqlite.backup_temp: %w", err)
	}
	defer func() { retErr = errors.Join(retErr, dir.Remove(tmp)) }()
	if _, err := s.writerSQL.ExecContext(ctx, "VACUUM INTO ?", filepath.Join(dir.Name(), tmp)); err != nil {
		return errors.Join(fmt.Errorf("sqlite.backup_to(%s): %w", destPath, s.classifyErr(err)), file.Close())
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return fmt.Errorf("sqlite.backup_sync: %w", err)
	}
	if err := dir.Link(tmp, filepath.Base(destPath)); err != nil {
		return fmt.Errorf("sqlite.backup_publish: %w", err)
	}
	return nil
}

// WithTx executes fn inside an atomic transaction (for Transactional Outbox writes).
func (s *Store) WithTx(ctx context.Context, fn func(ctx context.Context, tx domain.Repos) error) error {
	start := time.Now()
	defer func() {
		s.metrics.DBTxSeconds.WithLabelValues("with_tx").Observe(time.Since(start).Seconds())
	}()

	err := s.writerDB.WithContext(ctx).Transaction(func(txDB *gorm.DB) error {
		txRepos := &repoBundle{
			w:       txDB,
			r:       txDB,
			metrics: s.metrics,
			store:   s,
		}
		return fn(ctx, txRepos)
	})
	return s.classifyErr(err)
}

func (s *Store) rootBundle() *repoBundle {
	return &repoBundle{
		w:       s.writerDB,
		r:       s.readerDB,
		metrics: s.metrics,
		store:   s,
	}
}

// Goals returns the scoped goal history repository.
func (s *Store) Goals() domain.GoalRepo      { return s.rootBundle() }
func (b *repoBundle) Goals() domain.GoalRepo { return b }

// Threads returns the ThreadRepo handle.
func (s *Store) Threads() domain.ThreadRepo { return s.rootBundle() }

// Routing returns the ChannelRoutingRepo handle.
func (s *Store) Routing() domain.ChannelRoutingRepo { return s.rootBundle() }

// Masks returns the ChannelMaskRepo handle.
func (s *Store) Masks() domain.ChannelMaskRepo { return s.rootBundle() }

// Capabilities returns the CapabilityProfileRepo handle.
func (s *Store) Capabilities() domain.CapabilityProfileRepo { return s.rootBundle() }

// Matters returns the MatterRepo handle.
func (s *Store) Matters() domain.MatterRepo { return s.rootBundle() }

// Runs returns the StepRunRepo handle.
func (s *Store) Runs() domain.StepRunRepo { return s.rootBundle() }

// Spaces returns the SpaceRepo handle.
func (s *Store) Spaces() domain.SpaceRepo { return s.rootBundle() }

// Projects returns the ProjectRepo handle.
func (s *Store) Projects() domain.ProjectRepo { return s.rootBundle() }

// Repositories returns the RepositoryRepo handle.
func (s *Store) Repositories() domain.RepositoryRepo { return s.rootBundle() }

// Artifacts returns the ArtifactRepo handle.
func (s *Store) Artifacts() domain.ArtifactRepo { return s.rootBundle() }

// Gates returns the GateRepo handle.
func (s *Store) Gates() domain.GateRepo { return s.rootBundle() }

// Nodes returns the NodeRepo handle.
func (s *Store) Nodes() domain.NodeRepo { return s.rootBundle() }

// Events returns the EventRepo handle.
func (s *Store) Events() domain.EventRepo { return s.rootBundle() }

// EventRules returns the EventRuleRepo handle.
func (s *Store) EventRules() domain.EventRuleRepo { return s.rootBundle() }

// Outbox returns the OutboxTimerRepo handle.
func (s *Store) Outbox() domain.OutboxTimerRepo { return s.rootBundle() }

// Auth returns the AuthRepo handle.
func (s *Store) Auth() domain.AuthRepo { return s.rootBundle() }

// MergeQueue returns the persistent MergeQueueRepo handle.
func (s *Store) MergeQueue() domain.MergeQueueRepo { return s.rootBundle() }

// Channels returns the ChannelRepo handle.
func (s *Store) Channels() domain.ChannelRepo { return s.rootBundle() }

// ExternalMCP returns the ExternalMCPRepo handle.
func (s *Store) ExternalMCP() domain.ExternalMCPRepo { return s.rootBundle() }

func (s *Store) classifyErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, sql.ErrNoRows) {
		return domain.ErrNotFound
	}
	msg := err.Error()
	if strings.Contains(msg, "SQLITE_BUSY") || strings.Contains(msg, "database is locked") {
		s.metrics.SQLiteBusy.Inc()
	}
	if strings.Contains(msg, "UNIQUE constraint failed") {
		if strings.Contains(msg, "runs.step_id") || strings.Contains(msg, "runs.turn_id") {
			return fmt.Errorf("%w: %w", domain.ErrActiveRunExists, err)
		}
		return fmt.Errorf("%w: %w", domain.ErrConflict, err)
	}
	if strings.Contains(msg, "FOREIGN KEY constraint failed") {
		return fmt.Errorf("%w: %w", domain.ErrInvalidInput, err)
	}
	return err
}

type repoBundle struct {
	w       *gorm.DB
	r       *gorm.DB
	metrics *obs.Metrics
	store   *Store
}

func (b *repoBundle) Threads() domain.ThreadRepo                 { return b }
func (b *repoBundle) Spaces() domain.SpaceRepo                   { return b }
func (b *repoBundle) Projects() domain.ProjectRepo               { return b }
func (b *repoBundle) Repositories() domain.RepositoryRepo        { return b }
func (b *repoBundle) Artifacts() domain.ArtifactRepo             { return b }
func (b *repoBundle) Routing() domain.ChannelRoutingRepo         { return b }
func (b *repoBundle) Masks() domain.ChannelMaskRepo              { return b }
func (b *repoBundle) Capabilities() domain.CapabilityProfileRepo { return b }
func (b *repoBundle) Matters() domain.MatterRepo                 { return b }
func (b *repoBundle) Runs() domain.StepRunRepo                   { return b }
func (b *repoBundle) Gates() domain.GateRepo                     { return b }
func (b *repoBundle) Nodes() domain.NodeRepo                     { return b }
func (b *repoBundle) Events() domain.EventRepo                   { return b }
func (b *repoBundle) EventRules() domain.EventRuleRepo           { return b }
func (b *repoBundle) Outbox() domain.OutboxTimerRepo             { return b }
func (b *repoBundle) Auth() domain.AuthRepo                      { return b }
func (b *repoBundle) MergeQueue() domain.MergeQueueRepo          { return b }
func (b *repoBundle) Channels() domain.ChannelRepo               { return b }
func (b *repoBundle) ExternalMCP() domain.ExternalMCPRepo        { return b }

func marshalJSONString(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func unmarshalJSONString(raw string, dst any) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return json.Unmarshal([]byte(raw), dst)
}

func int64PtrFromTime(t *time.Time) *int64 {
	if t == nil {
		return nil
	}
	ns := t.UTC().UnixNano()
	return &ns
}

func timePtrFromInt64Ptr(v *int64) *time.Time {
	if v == nil {
		return nil
	}
	t := time.Unix(0, *v).UTC()
	return &t
}

func strPtrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func derefStrPtr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func intPtrFromBoolPtr(v *bool) *int {
	if v == nil {
		return nil
	}
	i := boolToInt(*v)
	return &i
}

func boolPtrFromIntPtr(v *int) *bool {
	if v == nil {
		return nil
	}
	b := *v != 0
	return &b
}

func requireScope(scope domain.AuthScope) (domain.AuthScope, error) {
	if strings.TrimSpace(scope.TenantID) == "" {
		return domain.AuthScope{}, fmt.Errorf("store: tenant_id required: %w", domain.ErrUnauthorized)
	}
	if strings.TrimSpace(scope.UserID) == "" {
		return domain.AuthScope{}, fmt.Errorf("store: user_id required: %w", domain.ErrUnauthorized)
	}
	return scope, nil
}

func normalizeLimit(limit int) int {
	if limit <= 0 {
		return defaultListLimit
	}
	return limit
}
