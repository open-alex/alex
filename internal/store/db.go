package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"

	"github.com/open-alex/alex/internal/say"
)

// Store wraps a single-writer / multi-reader SQLite WAL connection pool for Hub state.
type Store struct {
	path   string
	writer *sql.DB
	reader *sql.DB
}

// Open opens (or initializes) alex.db at dbPath with WAL + synchronous=NORMAL,
// Writer MaxOpenConns(1), Reader MaxOpenConns(4), and applies schema migrations.
func Open(ctx context.Context, dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, fmt.Errorf("mkdir db dir: %w", err)
	}
	// A transaction that reads before it writes fails at once when another program
	// wrote in between, whatever the timeout. Taking the lock first makes it wait.
	dsn := fmt.Sprintf("file:%s?_txlock=immediate&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)", dbPath)
	writer, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open writer: %w", err)
	}
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)

	readerDSN := fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)", dbPath)
	reader, err := sql.Open("sqlite", readerDSN)
	if err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("open reader: %w", err)
	}
	reader.SetMaxOpenConns(4)
	reader.SetMaxIdleConns(4)

	s := &Store{path: dbPath, writer: writer, reader: reader}
	if err := s.migrate(ctx); err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

// OpenReadOnly opens an existing database without migrating it, so a newer
// program can read the files of a Hub that still runs on an older schema.
func OpenReadOnly(ctx context.Context, dbPath string) (*Store, error) {
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		return nil, say.Errorf("没有找到数据库 %s", dbPath)
	}
	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(5000)", dbPath))
	if err != nil {
		return nil, fmt.Errorf("open reader: %w", err)
	}
	if err := checkSchemaVersion(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{path: dbPath, writer: db, reader: db}, nil
}

func (s *Store) Close() error {
	var firstErr error
	if s.reader != nil {
		if err := s.reader.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if s.writer != nil {
		if err := s.writer.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Writer exposes the single-writer *sql.DB (primarily for controlled transactions/tests).
func (s *Store) Writer() *sql.DB { return s.writer }

// Reader exposes the concurrent reader pool.
func (s *Store) Reader() *sql.DB { return s.reader }

// Path returns the filesystem path of the SQLite database.
func (s *Store) Path() string { return s.path }
