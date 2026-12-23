package release

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/testprog"
)

type testDriver struct {
	root   string
	busy   bool
	reject bool
	starts int
	stops  int
}

func (d *testDriver) Idle(context.Context) (bool, error) { return !d.busy, nil }
func (d *testDriver) Stop(context.Context) error         { d.stops++; return nil }
func (d *testDriver) Start(ctx context.Context) error {
	d.starts++
	link, _ := os.Readlink(filepath.Join(d.root, "current"))
	db, err := sql.Open("sqlite", filepath.Join(d.root, "home/alex.db"))
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if link != "releases/abcdef0" {
		_, err = db.ExecContext(ctx, `PRAGMA user_version=999; ALTER TABLE example ADD COLUMN future TEXT; UPDATE example SET note='candidate'`)
		return err
	}
	var version int
	if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != 6 {
		return fmt.Errorf("old binary opened a future database: %d", version)
	}
	return nil
}
func (d *testDriver) Healthy(_ context.Context, commit string) error {
	target, _ := os.Readlink(filepath.Join(d.root, "current"))
	if !strings.HasPrefix(target, "releases/"+commit) || d.reject && commit != "abcdef0" {
		return fmt.Errorf("unhealthy")
	}
	return nil
}
func stagingFixture(t *testing.T) (Supervisor, Intent, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".alex-staging")
	for _, sub := range []string{"home", "releases/abcdef0/bin", "build"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"releases/abcdef0/bin/alex", "build/candidate"} {
		if err = testprog.WriteFile(filepath.Join(root, f), []byte(f), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.Symlink("releases/abcdef0", filepath.Join(root, "current")); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "home/alex.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(t.Context(), `PRAGMA journal_mode=WAL; PRAGMA user_version=6; CREATE TABLE example(note TEXT);INSERT INTO example VALUES ('initial')`); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "build/candidate")
	sum, err := FileHash(file)
	if err != nil {
		t.Fatal(err)
	}
	req := Intent{Job: "job_" + strings.Repeat("A", 26), Commit: strings.Repeat("b", 40), SHA256: sum}
	return Supervisor{Root: root, Services: &testDriver{root: root}, Timeout: time.Second}, req, file
}
func TestUpgradeAndRollbackOfNewerDatabase(t *testing.T) {
	for _, reject := range []bool{false, true} {
		t.Run(fmt.Sprintf("reject_%v", reject), func(t *testing.T) {
			s, q, bin := stagingFixture(t)
			d := s.Services.(*testDriver)
			d.reject = reject
			for range 2 {
				if err := Submit(s.Root, bin, q); err != nil {
					t.Fatal(err)
				}
			}
			d.busy = true
			if err := s.Tick(t.Context()); err != nil || d.stops != 0 {
				t.Fatalf("busy switch %v %+v", err, d)
			}
			d.busy = false
			if err := s.Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
			result, err := ReadResult(s.Root, q.Job)
			if err != nil || result.Passed == reject || result.RolledBack != reject {
				t.Fatal(result, err)
			}
			starts := d.starts
			if err = s.Tick(t.Context()); err != nil || starts != d.starts {
				t.Fatal("repeated switch")
			}
			file := filepath.Join(s.Root, "home/alex.db")
			db, err := sql.Open("sqlite", file)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			var note string
			if err = db.QueryRowContext(t.Context(), "SELECT note FROM example").Scan(&note); err != nil {
				t.Fatal(err)
			}
			want := "candidate"
			if reject {
				want = "initial"
			}
			if note != want {
				t.Fatal("wrong database after recovery")
			}
			if reject {
				files, _ := filepath.Glob(filepath.Join(s.Root, "upgrades", q.Job, "unverified-*", "alex.db"))
				if len(files) != 1 {
					t.Fatal("unverified data lost")
				}
			}
		})
	}
}

// The watcher is a program of its own. Its result is shown on the page.
func TestUpgradeReportsInTheLanguageItWasAskedIn(t *testing.T) {
	defer say.Use("")
	s, q, bin := stagingFixture(t)
	say.Use("en")
	if err := Submit(s.Root, bin, q); err != nil {
		t.Fatal(err)
	}
	say.Use("")
	if err := s.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	result, err := ReadResult(s.Root, q.Job)
	if err != nil || !strings.HasPrefix(result.Detail, "The staging site was switched to ") {
		t.Fatal(result.Detail, err)
	}
}

func TestUpgradeRejectsDifferentBinaryAndPaths(t *testing.T) {
	s, q, bin := stagingFixture(t)
	if err := Submit(s.Root, bin, q); err != nil {
		t.Fatal(err)
	}
	if err := testprog.WriteFile(filepath.Join(s.Root, "releases", q.Commit, "bin/alex"), []byte("changed"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	r, err := ReadResult(s.Root, q.Job)
	if err != nil || r.Passed || s.Services.(*testDriver).stops > 0 {
		t.Fatal("tamper accepted", r, err)
	}
	if Submit(filepath.Dir(s.Root), bin, q) == nil {
		t.Fatal("accepted different home")
	}
	q.Job = "../bad"
	if Submit(s.Root, bin, q) == nil {
		t.Fatal("unsafe job accepted")
	}
}
