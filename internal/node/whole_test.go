package node

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// wantOf asks for the changes of all turns, or of the last one.
func (r *changesRig) wantOf(of string, want ...string) WorktreeDiff {
	r.t.Helper()
	msg := r.reply(r.send(protocol.MethodTurnChanges, protocol.TurnUndoRequest{SessionID: "ses", Of: of}))
	var diff WorktreeDiff
	if msg.Error != nil {
		r.t.Fatalf("refused: %v", msg.Error)
	} else if err := json.Unmarshal(msg.Result, &diff); err != nil {
		r.t.Fatal(err)
	}
	var got []string
	for _, f := range diff.Files {
		got = append(got, fmt.Sprintf("%s %s +%d -%d", f.Status, f.Path, f.Added, f.Removed))
	}
	if slices.Sort(got); !slices.Equal(got, want) || diff.Whole != (of == protocol.AllTurns) {
		r.t.Fatalf("shows %q of %q (whole: %v), want %q", got, of, diff.Whole, want)
	}
	return diff
}

func TestChangesOfAllTurns(t *testing.T) {
	t.Parallel()
	r, git := newChangesRig(t)
	r.wantOf(protocol.AllTurns)
	put(t, r.repo, "mine.txt", "one\nby hand\n")

	r.turn("printf '1\\n2\\n3\\n' > rename.go; echo 口径二 > 账单.md; echo usage >> mine.txt")
	r.turn("printf 'one\\nby hand\\n' > mine.txt") // that one back, please
	r.wantOf(protocol.LastTurn, "modified mine.txt +0 -1")
	r.wantOf(protocol.AllTurns, "added rename.go +3 -0", "modified 账单.md +1 -1")

	// What the owner or another conversation did in between is not the work of this one.
	put(t, r.repo, "theirs.txt", "x\n")
	git("add", "-A")
	git("commit", "-qm", "by hand")
	r.turn("echo 4 >> rename.go")
	if diff := r.wantOf(protocol.AllTurns, "added rename.go +4 -0", "modified 账单.md +1 -1"); !diff.CanUndo || diff.Shared {
		t.Fatalf("shows %+v", diff)
	}
	r.wantOf(protocol.LastTurn, "modified rename.go +1 -0")
	r.wantUndone("rename.go")
	r.wantOf(protocol.AllTurns, "added rename.go +3 -0", "modified 账单.md +1 -1")

	// Everything put back by the executor comes to nothing.
	r.turn("rm rename.go; echo 口径一 > 账单.md")
	r.wantOf(protocol.AllTurns)
}

func TestNothingIsShownAfterItWasUndone(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.turn("echo x > new.txt; echo 口径二 > 账单.md")
	r.wantOf(protocol.AllTurns, "added new.txt +1 -0", "modified 账单.md +1 -1")
	r.wantUndone("new.txt", "账单.md")
	r.wantOf(protocol.AllTurns)
	r.wantOf(protocol.LastTurn)
}

func TestALookWaitsForAnUndoUnderWay(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	for range 3 {
		r.turn("echo x > new.txt")
		plan, refused := r.askUndo("")
		if refused != "" {
			t.Fatal(refused)
		}
		undo := r.send(protocol.MethodTurnUndo, protocol.TurnUndoRequest{SessionID: "ses", Turn: plan.Turn})
		for limit := time.Now().Add(time.Minute); ; time.Sleep(time.Millisecond) {
			if _, err := os.Stat(filepath.Join(r.repo, "new.txt")); os.IsNotExist(err) {
				break
			} else if time.Now().After(limit) {
				t.Fatal("nothing was undone")
			}
		}
		waits := map[string]string{undo: "undo"}
		for _, of := range []string{protocol.AllTurns, protocol.LastTurn} {
			waits[r.send(protocol.MethodTurnChanges, protocol.TurnUndoRequest{SessionID: "ses", Of: of})] = of
		}
		for len(waits) > 0 {
			msg := r.wait("an answer", func(msg protocol.WireMessage) bool { return msg.Method == "" && waits[msg.ID] != "" })
			var diff WorktreeDiff
			if msg.Error != nil {
				t.Fatal(msg.Error)
			} else if err := json.Unmarshal(msg.Result, &diff); err != nil {
				t.Fatal(err)
			}
			if len(diff.Files) > 0 {
				t.Fatalf("shows %q of %q while it is undone", diff.Files[0].Path, waits[msg.ID])
			}
			delete(waits, msg.ID)
		}
	}
}

func TestOthersInTheSameDirectoryAreMentioned(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.begin("echo x > new.txt; while [ ! -e go ]; do sleep .05; done; rm go")
	r.event(protocol.EventSessionStarted)
	if err := r.d.arrive(t.Context(), "ses_other", r.repo); err != nil {
		t.Fatal(err)
	}
	put(t, r.repo, "theirs.txt", "x\n")
	put(t, r.repo, "go", "")
	r.event(protocol.EventSessionCompleted)
	r.d.leaves(t.Context(), "ses_other")
	if diff := r.wantOf(protocol.AllTurns, "added new.txt +1 -0", "added theirs.txt +1 -0"); !diff.Shared || diff.CanUndo {
		t.Fatalf("takes it all for its own: %+v", diff)
	}
	r.turn("echo y > more.txt")
	if diff := r.wantOf(protocol.AllTurns, "added more.txt +1 -0", "added new.txt +1 -0", "added theirs.txt +1 -0"); !diff.Shared || !diff.CanUndo {
		t.Fatalf("forgets that it was not alone: %+v", diff)
	}
}

func TestChangesOfAllTurnsWhileOneRuns(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.turn("echo x > new.txt")
	r.begin("echo y > now.txt; while [ ! -e go ]; do sleep .05; done; rm go now.txt")
	for fileSize(r.repo+"/now.txt") == 0 {
		if t.Context().Err() != nil {
			t.Fatal("the turn never wrote")
		}
	}
	r.wantOf(protocol.AllTurns, "added new.txt +1 -0", "added now.txt +1 -0")
	put(t, r.repo, "go", "")
	r.event(protocol.EventSessionCompleted)
	r.wantOf(protocol.AllTurns, "added new.txt +1 -0")
}

// A version before this one has kept the last turn only.
func TestChangesOfAllTurnsAfterAnUpdate(t *testing.T) {
	t.Parallel()
	r, _ := newChangesRig(t)
	r.turn("echo x > new.txt")
	if _, err := r.d.journal.db.ExecContext(t.Context(), `DELETE FROM whole_changes`); err != nil {
		t.Fatal(err)
	}
	r.wantOf("", "added new.txt +1 -0")
	r.turn("echo y > more.txt")
	r.wantOf(protocol.AllTurns, "added more.txt +1 -0", "added new.txt +1 -0")
}
