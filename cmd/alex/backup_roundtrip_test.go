package main

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestBackupCLIRoundTrip(t *testing.T) {
	t.Parallel()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hub, err := home.OpenHub("source", false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := hub.Close(); err != nil {
			t.Error(err)
		}
	})
	scope := domain.DefaultAuthScope()
	db, err := sqlite.Open(t.Context(), hub.DBPath(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Threads().CreateThread(t.Context(), scope, domain.Thread{ID: "conversation", SpaceID: domain.SeedDefaultSpaceID, Title: "sample"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Threads().CreateTurn(t.Context(), scope, domain.Turn{ThreadID: "conversation", Status: domain.TurnStatusSucceeded, AssistantText: "preserved"}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"brain/note.md", "blobs/artifacts/report", "blobs/transcripts/activity", "logs/private", "runtime/private", "cache/private"} {
		if err := hub.WriteAtomic(path, []byte("sample "+path), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, file string
		history    bool
	}{
		{"core", "core.tar.gz", false}, {"history", "history.tar.gz", true}, {"database", "data.db", false}, {"incompatible", "invalid.db", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), tc.file)
			cmd := newRootCmd()
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs([]string{"--home", home.Path, "backup", "--hub-id", "source", "--dest", dest, "--include-history=" + strconv.FormatBool(tc.history)})
			err := cmd.ExecuteContext(t.Context())
			if tc.history && filepath.Ext(dest) == ".db" {
				if !errors.Is(err, domain.ErrInvalidInput) {
					t.Fatalf("expected incompatible options error: %v", err)
				}
				if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("unexpected file: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			fi, err := os.Stat(dest)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != 0o600 {
				t.Fatalf("unsafe backup mode: %s", fi.Mode())
			}
			if err := cmd.ExecuteContext(t.Context()); !errors.Is(err, os.ErrExist) {
				t.Fatalf("existing destination should be preserved: %v", err)
			}
			if filepath.Ext(dest) != ".db" {
				dest = extractSampleBackup(t, dest, tc.history)
			}
			restored, err := sqlite.Open(t.Context(), dest, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := restored.Close(); err != nil {
					t.Error(err)
				}
			}()
			if err := restored.QuickCheck(t.Context()); err != nil {
				t.Fatal(err)
			}
			turns, err := restored.Threads().ListTurnsByThread(t.Context(), scope, "conversation", 10)
			if err != nil || len(turns) != 1 || turns[0].AssistantText != "preserved" {
				t.Fatalf("restored turns = %+v, err = %v", turns, err)
			}
		})
	}
}

func extractSampleBackup(t *testing.T, dest string, history bool) string {
	t.Helper()
	dir := t.TempDir()
	f, err := os.Open(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := gz.Close(); err != nil {
			t.Error(err)
		}
	}()
	want := map[string]bool{"db/alex.db": true, "brain/note.md": true}
	if history {
		want["blobs/artifacts/report"] = true
		want["blobs/transcripts/activity"] = true
	}
	tr := tar.NewReader(gz)
	db := filepath.Join(dir, "restored.db")
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if !want[h.Name] || h.Typeflag != tar.TypeReg {
			t.Fatalf("unexpected entry %s", h.Name)
		}
		delete(want, h.Name)
		data, err := io.ReadAll(io.LimitReader(tr, 16<<20))
		if err != nil || int64(len(data)) != h.Size {
			t.Fatalf("incomplete %s: %v", h.Name, err)
		}
		if h.Name == "db/alex.db" {
			if err := os.WriteFile(db, data, 0o600); err != nil {
				t.Fatal(err)
			}
		} else if string(data) != "sample "+h.Name {
			t.Fatalf("incorrect content: %s", h.Name)
		}
	}
	if len(want) > 0 {
		t.Fatalf("missing entries: %v", want)
	}
	return db
}
