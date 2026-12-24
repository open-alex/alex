package e2e

import (
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
	"github.com/open-alex/alex/internal/node"
	"testing"
)

func TestBoundDirectoryConcurrencyAndSnapshots(t *testing.T) {
	sb := NewSandbox(t, 2, false)
	run := func(cwd, prompt string, thread domain.ThreadID) hub.SendResult {
		// A copy can only be made of a repository.
		r, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{NodeName: "host-a", Harness: domain.HarnessFake, CWD: cwd, ThreadID: thread, WriteIntent: cwd == sb.GitRepo, Prompt: prompt})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	plain := t.TempDir()
	a := run(plain, "[FAKE:SLOW] first", "")
	sb.WaitThreadStatus(a.ThreadID, "running")
	b := run(plain+"/.", "second", "")
	if !b.Queued {
		t.Error("second write was not serialized")
	}
	c := run(t.TempDir(), "unrelated", "")
	if c.Queued {
		t.Error("blocked writer consumed a slot")
	}
	sb.WaitThreadStatus(c.ThreadID, "completed")
	if _, err := sb.Hub.InterruptThread(sb.Ctx, a.ThreadID, "test"); err != nil {
		t.Fatal(err)
	}
	sb.WaitThreadStatus(b.ThreadID, "completed")
	x := run(sb.GitRepo, "first git turn", "")
	for i := 1; i <= 2; i++ {
		sb.WaitThreadStatus(x.ThreadID, "completed")
		refs, err := node.ListTurnRefs(sb.Ctx, sb.GitRepo, string(x.SessionID))
		if err != nil || len(refs) != i {
			t.Errorf("turn %d: refs=%v err=%v", i, refs, err)
		}
		if i == 1 {
			y := run(sb.GitRepo, "second git turn", x.ThreadID)
			if y.SessionID != x.SessionID {
				t.Fatal("lost warm session")
			}
		}
	}
}
