package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/contract"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestSQLiteStoreContract(t *testing.T) {
	t.Parallel()
	contract.RunStoreContractSuite(t, func(t *testing.T) domain.Store {
		t.Helper()
		dbPath := filepath.Join(t.TempDir(), "alex.db")
		st, err := sqlite.Open(context.Background(), dbPath, obs.NewMetrics())
		if err != nil {
			t.Fatalf("sqlite.Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		return st
	})
}

func TestSQLiteQuickCheckAndBackup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := sqlite.Open(context.Background(), filepath.Join(dir, "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	if err := st.QuickCheck(context.Background()); err != nil {
		t.Fatalf("QuickCheck: %v", err)
	}
	backupPath := filepath.Join(dir, "backup.db")
	if err := st.BackupTo(context.Background(), backupPath); err != nil {
		t.Fatalf("BackupTo: %v", err)
	}
	reopened, err := sqlite.Open(context.Background(), backupPath, obs.NewMetrics())
	if err != nil {
		t.Fatalf("reopen backup: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	if err := reopened.QuickCheck(context.Background()); err != nil {
		t.Fatalf("backup QuickCheck: %v", err)
	}
}
