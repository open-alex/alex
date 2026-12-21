//go:build litestream

package hub

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/store"
)

// Run against a real, external Litestream process. Recover a snapshot first,
// then a later commit from the same replica while the source remains open.
func TestLitestreamRestoreWAL(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "alex.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	h := New(st, nil, Config{HomeDir: dir})
	status, err := h.SaveLitestreamConfig(ctx, LitestreamConfig{
		Enabled: true, ReplicaURL: "file://" + filepath.Join(dir, "replica"), SyncInterval: "200ms",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !status.BinaryAvailable {
		t.Fatal("litestream required on PATH")
	}
	if err := st.SetSystemState(ctx, "probe", "initial"); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	cmd := exec.CommandContext(ctx, status.BinaryPath, "replicate", "-config", status.ConfigPath)
	cmd.Dir, cmd.Env = dir, []string{"HOME=" + dir}
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Signal(os.Interrupt)
		if err := cmd.Wait(); err != nil {
			t.Errorf("replicator: %v", err)
		}
		if t.Failed() {
			t.Log(log.String())
		}
	}()
	for _, want := range []string{"initial", "incremental"} {
		if want == "incremental" {
			if err := st.SetSystemState(ctx, "probe", want); err != nil {
				t.Fatal(err)
			}
		}
		for attempt := 0; ; attempt++ {
			dst := filepath.Join(dir, fmt.Sprintf("%s-%d.db", want, attempt))
			restore := exec.CommandContext(ctx, status.BinaryPath, "restore", "-config", status.ConfigPath, "-o", dst, st.Path())
			restore.Dir, restore.Env = dir, cmd.Env
			out, err := restore.CombinedOutput()
			if err == nil {
				db, err := sql.Open("sqlite", "file:"+dst+"?mode=ro")
				if err != nil {
					t.Fatal(err)
				}
				var got, check string
				err = db.QueryRowContext(ctx, "SELECT value FROM system_state WHERE key='probe'").Scan(&got)
				if err == nil {
					err = db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&check)
				}
				_ = db.Close()
				if err != nil || check != "ok" {
					t.Fatalf("restored database: %q %v", check, err)
				}
				if got == want {
					t.Logf("recovered %s, integrity_check=ok", want)
					break
				}
			}
			select {
			case <-time.After(300 * time.Millisecond):
			case <-ctx.Done():
				t.Fatalf("waiting for %s: %v %s", want, err, out)
			}
		}
	}
}
