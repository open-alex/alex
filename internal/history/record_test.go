package history

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func pack(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path+packed, enc.EncodeAll(raw, nil), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Codex packs a record after about a week. It is listed, read and counted as
// before, also from the archive, and once if both copies are there.
func TestCodexPacksOldRecords(t *testing.T) {
	_, codex := home(t)
	t.Setenv("XDG_DATA_HOME", "")
	archive := filepath.Join(os.Getenv("HOME"), ".codex", "archived_sessions")
	old, both, put := filepath.Join(codex, "rollout-old.jsonl"), filepath.Join(codex, "rollout-both.jsonl"), filepath.Join(archive, "rollout-put.jsonl")
	write(t, old, meta("old", nil), asked("a", "上周说的", "user", noon))
	write(t, both, meta("both", nil), asked("b", "正在压缩", "user", noon.Add(time.Minute)))
	write(t, put, meta("put", nil), asked("c", "归档了的", "user", noon))
	for _, path := range []string{old, both, put} {
		pack(t, path)
	}
	for _, path := range []string{old, put} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	got := indexed(t, Index(t.Context()))
	if len(got) != 2 || got["codex/old"].Title != "上周说的" || got["codex/both"].Title != "正在压缩" {
		t.Errorf("listed: %+v", got)
	}
	for id, want := range map[string]string{"old": "我：上周说的", "both": "我：正在压缩", "put": "我：归档了的"} {
		if lines, _, err := Words(t.Context(), "codex", id); err != nil || spoken(lines) != want {
			t.Errorf("%s: %q, %v", id, spoken(lines), err)
		}
	}
	if found := Read(t.Context(), time.Time{}); len(found.Lines) != 2 || found.Unread != 0 {
		t.Errorf("read: %+v", found)
	}
	// One that is cut off is counted as unread, not taken for an empty one.
	if err := os.WriteFile(filepath.Join(codex, "rollout-half.jsonl.zst"), []byte("\x28\xb5\x2f\xfdxx"), 0o600); err != nil {
		t.Fatal(err)
	}
	if found := Read(t.Context(), time.Time{}); len(found.Lines) != 2 || found.Unread != 1 {
		t.Errorf("broken: %+v", found)
	}
}
