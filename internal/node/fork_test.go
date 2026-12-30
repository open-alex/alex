package node

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// On a device with a grant each session has a home of its own, and an executor finds
// no other there. It gets a copy: the one it is of may go on.
func TestAForkFindsTheRecordOfTheOtherSession(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Join(root, "personal"))
	for _, n := range natives {
		t.Setenv(n.variable, "")
	}
	put := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(root, "node")
	journal, err := OpenJournal(t.Context(), filepath.Join(dir, "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	d := &Daemon{cfg: DaemonConfig{NodeDir: dir}, journal: journal}
	digest := protocol.SkillDigest(nil)
	for kind, file := range map[domain.HarnessKind]string{
		domain.HarnessCodex: "sessions/2026/12/30/rollout-2026-12-30T10-00-00-native-codex.jsonl",
		domain.HarnessCC:    "projects/-work/native-cc.jsonl",
	} {
		sid, ref := domain.SessionID("was-"+kind), "native-"+string(kind)
		for event, payload := range map[string]string{
			protocol.EventSessionStarted: fmt.Sprintf(`{"cli_session_ref":%q}`, ref),
			"session.environment":        fmt.Sprintf(`{"digest":%q,"harness":%q}`, digest, kind),
		} {
			if _, err := journal.AppendOutboundEvent(t.Context(), string(sid), event, payload); err != nil {
				t.Fatal(err)
			}
		}
		state := func(sid domain.SessionID) string {
			_, state, err := managedState(dir, sid, digest, kind)
			if err != nil {
				t.Fatal(err)
			}
			return state
		}
		p := protocol.DispatchCommandParams{SessionID: domain.SessionID("now-" + kind), Harness: kind, SkillDigest: digest, Fork: &protocol.Fork{Session: sid, Ref: ref}}
		if d.bringFork(t.Context(), p) == nil {
			t.Fatalf("%s: there is no record yet", kind)
		}
		put(filepath.Join(state(sid), file), "说过的话")
		if err := d.bringFork(t.Context(), p); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if got, err := os.ReadFile(filepath.Join(state(p.SessionID), file)); err != nil || string(got) != "说过的话" {
			t.Errorf("%s: %q %v", kind, got, err)
		}
		p.Fork.Ref = "another"
		if d.bringFork(t.Context(), p) == nil {
			t.Errorf("%s: forked a session under another name", kind)
		}
	}
	if d.bringFork(t.Context(), protocol.DispatchCommandParams{Harness: domain.HarnessPi, Fork: &protocol.Fork{Session: "was-cc", Ref: "native-cc"}}) == nil {
		t.Error("Pi has no fork")
	}
}
