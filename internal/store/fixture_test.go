package store

import (
	"database/sql"
	"errors"
	"maps"
	"os"
	"testing"
)

// Reuse schema construction only. Connections, data, identity and the
// original open/migration path must stay independent for each test.
func TestEmptyTestStoresAreIndependent(t *testing.T) {
	ctx := t.Context()
	first, _ := openTestStore(t)
	if err := first.SetSystemState(ctx, "private-to-first", "first"); err != nil {
		t.Fatal(err)
	}
	second, _ := openTestStore(t)
	if _, err := second.GetSystemState(ctx, "private-to-first"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("second store inherited first store's data: %v", err)
	}
	if first.Path() == second.Path() || first.Reader() == second.Reader() || first.Writer() == second.Writer() {
		t.Fatal("test stores share a file or a connection")
	}
	if got, err := openEmptyStore(ctx, first.Path()); !errors.Is(err, os.ErrExist) {
		if got != nil {
			_ = got.Close()
		}
		t.Fatalf("fixture must refuse an existing file: %v", err)
	}
	if got, err := first.GetSystemState(ctx, "private-to-first"); err != nil || got != "first" {
		t.Fatal("existing file was changed")
	}
	fresh, _ := testStoreUsing(t, Open)
	expected := parts(t, fresh.Reader())
	seen := map[string]bool{}
	for _, db := range []*Store{fresh, first, second} {
		id, err := db.GetSystemState(ctx, "hub_instance_id")
		if err != nil || id == "" || seen[id] {
			t.Fatalf("missing or reused Hub identity: %v", err)
		}
		seen[id] = true
		if !maps.Equal(expected, parts(t, db.Reader())) {
			t.Fatal("fixture schema differs from a newly opened Hub")
		}
	}
}
