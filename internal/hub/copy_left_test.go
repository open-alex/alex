package hub

import (
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// Each workspace has an independent, non-actionable row.
func (r *copyRig) workspaces(res SendResult) (rows []ProgressItem) {
	r.t.Helper()
	for _, it := range board(r.t, r.h).Workspaces {
		if it.Thread == res.ThreadID {
			rows = append(rows, it)
		}
	}
	return rows
}

func (r *copyRig) untilWorkspace(res SendResult, file string) ProgressItem {
	r.t.Helper()
	var rows []ProgressItem
	waitForCondition(r.t, 30*time.Second, func() bool {
		rows = r.workspaces(res)
		return len(rows) == 1 && strings.Contains(rows[0].Detail, file)
	}, "to see "+file+" in the workspace list")
	return rows[0]
}

func (r *copyRig) untilItIsGone(res SendResult) {
	r.t.Helper()
	waitForCondition(r.t, 30*time.Second, func() bool { return len(r.workspaces(res)) == 0 }, "to be through with it")
}

// Two pieces of work go on in one repository, so the second one is done in a copy. What
// it changed is not where he looks for it, and he is told so without opening it.
func TestCopyIsVisibleWithoutAnOwnerDecision(t *testing.T) {
	left := func(t *testing.T) (*copyRig, SendResult, string) {
		r := newCopyRig(t)
		other, _ := r.say("整理台账", nil)
		res, req := r.say("写周报", nil)
		if req.CWD == r.repo {
			t.Fatal("not in a copy")
		}
		r.put(req.CWD, "周报.md", "写好了\n")
		if len(r.workspaces(res)) != 0 {
			t.Fatal("waits for him while it is being done")
		}
		r.ends(res)
		it := r.untilWorkspace(res, "周报.md")
		if it.Phase != phaseCopy || it.Copy != res.SessionID || strings.Contains(it.Detail, "放回去") {
			t.Fatalf("%+v", it)
		}
		for _, done := range board(t, r.h).Owner {
			if done.Thread == res.ThreadID {
				t.Fatalf("unexpected owner decision: %+v", done)
			}
		}
		r.ends(other)
		if len(r.workspaces(other)) != 0 {
			t.Fatal("what is in his directory waits for him")
		}
		return r, res, req.CWD
	}
	for name, over := range map[string]func(r *copyRig, res SendResult){
		"put back": func(r *copyRig, res SendResult) {
			r.calls(res, http.MethodPost, "merge", map[string]any{}, http.StatusOK, `"merged":true`)
		},
		"put back, and the copy stays": func(r *copyRig, res SendResult) {
			r.calls(res, http.MethodPost, "merge", map[string]any{"keep": true}, http.StatusOK, `"merged":true`)
		},
		"dropped": func(r *copyRig, res SendResult) {
			r.calls(res, http.MethodPost, "clean", map[string]any{"force": true, "agreed": "*"}, http.StatusOK, "")
		},
		"put back on his word": func(r *copyRig, res SendResult) {
			res, _ = r.say("放回去", map[string]any{"thread_id": string(res.ThreadID)})
			if refused := r.asksBack(res); refused != "" {
				r.t.Fatal(refused)
			}
			r.ends(res)
		},
		"archived": func(r *copyRig, res SendResult) {
			if w := webCall(r.t, r.h, http.MethodPatch, "/api/v1/threads/"+string(res.ThreadID), map[string]any{"archived": true}, nil); w.Code != http.StatusOK {
				r.t.Fatal(w.Code, w.Body)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, res, _ := left(t)
			over(r, res)
			r.untilItIsGone(res)
		})
	}

	t.Run("put away", func(t *testing.T) {
		r, res, own := left(t)
		if w := webCall(t, r.h, http.MethodPost, "/api/v1/progress/seen", map[string]string{"message_id": r.workspaces(res)[0].Message}, nil); w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body)
		}
		r.untilWorkspace(res, "周报.md")
		again, _ := r.say("写了几条？只看不改", map[string]any{"thread_id": string(res.ThreadID)})
		r.ends(again)
		noteCopies(t.Context(), r.h, res.ThreadID, "", false) // whatever still asks about it is through by then
		if rows := r.workspaces(res); len(rows) != 1 {
			t.Fatalf("lost or duplicated by a read-only turn: %+v", rows)
		}
		again, _ = r.say("再写一份月报", map[string]any{"thread_id": string(res.ThreadID)})
		r.put(own, "月报.md", "也写好了\n")
		r.ends(again)
		if it := r.untilWorkspace(res, "月报.md"); !strings.Contains(it.Detail, "周报.md") {
			t.Fatalf("leaves out what it did before: %q", it.Detail)
		}
	})
}

// Alex is to do what is open. What is in a copy is for the owner to take, as before.
func TestWhatIsLeftInACopyIsNotTakenUp(t *testing.T) {
	r := newCopyRig(t)
	res, req := r.say("写周报", map[string]any{"write_intent": true})
	r.put(req.CWD, "周报.md", "写好了\n")
	r.ends(res)
	r.untilWorkspace(res, "周报.md")
	self, _ := r.say("把没做完的都做掉", map[string]any{"new_thread": true})
	list, err := openWork(t.Context(), r.h, self.ThreadID, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, it := range list {
		if it.Thread == res.ThreadID {
			if n++; it.next() || !strings.Contains(it.Left, "还没放回你的目录") {
				t.Fatalf("%+v", it)
			}
		}
	}
	if n != 1 {
		t.Fatalf("listed %d times: %+v", n, list)
	}
	r.hand.events <- protocol.AdapterEvent{SessionID: self.SessionID, Kind: "completed"}
}

// The same thread can have a deployed revision and a newer local edit.
// Neither a note nor an earlier live receipt can deliver the second one.
func TestCopyReceiptMatchesOnlyThatWork(t *testing.T) {
	r := newCopyRig(t)
	ctx := t.Context()
	res, req := r.say("提交周报", map[string]any{"write_intent": true})
	r.put(req.CWD, "report.md", "first\n")
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, "git", append([]string{"-C", req.CWD}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v", out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("add", "report.md")
	git("commit", "-qm", "report")
	sha := git("rev-parse", "HEAD")
	r.ends(res)
	row := r.untilWorkspace(res, "report.md")
	if !strings.Contains(row.Detail, sha[:7]) {
		t.Fatal(row.Detail)
	}
	waitForCondition(t, 10*time.Second, func() bool {
		got, _ := r.h.placing.Load(lookedAfter(res.ThreadID))
		return got == row.Message
	}, "the first inspection")
	ready := func() bool {
		return r.h.checkCondition(ctx, "", store.MissionControl{}, waitRequest{Kind: waitThread, After: res.ThreadID}).ready
	}
	if ready() {
		t.Fatal("a local commit opened the gate")
	}
	makeProduct := func(id, commit, repo string) {
		t.Helper()
		if err := r.h.store.SaveProduct(ctx, store.Product{ID: id, Kind: "code", Title: id, Thread: res.ThreadID, Commit: commit,
			Repo: repo, Node: res.NodeID, Known: true, State: releaseLive, At: time.Now()}, ""); err != nil {
			t.Fatal(err)
		}
	}
	makeProduct("other", r.git("rev-parse HEAD"), r.repo)
	if ready() {
		t.Fatal("a different revision opened the gate")
	}
	makeProduct("this", sha, r.repo)
	if !ready() || !strings.Contains(r.workspaces(res)[0].Detail, "已上线") || r.holds(r.repo, "report.md") {
		t.Fatalf("wrong delivery: %+v", r.workspaces(res))
	}
	r.put(req.CWD, "next.md", "draft\n")
	r.calls(res, http.MethodGet, "diff", nil, 200, "mixed")
	if ready() || strings.Contains(r.workspaces(res)[0].Detail, "已上线") {
		t.Fatal("a new draft inherited the preceding release")
	}
	ps, err := r.h.store.ProductsIn(ctx, res.ThreadID)
	if err != nil || len(ps) != 2 || ps[0].State != releaseLive {
		t.Fatalf("lost live receipt: %+v %v", ps, err)
	}
}

// A failed application needs a decision. Once the owner resolves it elsewhere,
// the next ordinary edit must not resurrect that decision.
func TestCopyConflictHasItsOwnDecision(t *testing.T) {
	r := newCopyRig(t)
	res, req := r.say("编辑", map[string]any{"write_intent": true})
	r.put(req.CWD, "a.txt", "change\n")
	r.put(r.repo, "a.txt", "elsewhere\n")
	r.ends(res)
	r.untilWorkspace(res, "a.txt")
	owner := func() int {
		n := 0
		for _, it := range board(t, r.h).Owner {
			if it.Thread == res.ThreadID {
				n++
			}
		}
		return n
	}
	if owner() != 0 {
		t.Fatal("no application was requested")
	}
	r.calls(res, http.MethodPost, "merge", nil, 200, `"merged":false`)
	if owner() != 1 {
		t.Fatal("missing application conflict")
	}
	r.put(r.repo, "a.txt", "change\n")
	r.calls(res, http.MethodGet, "diff", nil, 200, `"files":[]`)
	if owner() != 0 {
		t.Fatal("resolved conflict still listed")
	}
	more, _ := r.say("准备新版", map[string]any{"thread_id": res.ThreadID})
	r.put(req.CWD, "new.md", "new\n")
	r.ends(more)
	r.untilWorkspace(more, "new.md")
	if owner() != 0 {
		t.Fatal("old application request revived")
	}
}

func TestCopyRechecksInsteadOfAssumingAfterRestart(t *testing.T) {
	r := newCopyRig(t)
	ctx := t.Context()
	res, req := r.say("编辑", map[string]any{"write_intent": true})
	r.put(req.CWD, "a.txt", "change\n")
	r.ends(res)
	it := r.untilWorkspace(res, "a.txt")
	// Use exactly the old on-disk shape. Dismissing it cannot lose the file.
	waitForCondition(t, 10*time.Second, func() bool {
		v, _ := r.h.placing.Load(lookedAfter(res.ThreadID))
		return v == it.Message
	}, "first inspection")
	raw := fmt.Sprintf(`{"session_id":%q,"turn":%q,"files":["a.txt"]}`, res.SessionID, it.Message)
	key := leftCopies + string(res.ThreadID)
	if err := r.h.store.SetSystemState(ctx, key, raw); err != nil {
		t.Fatal(err)
	}
	if len(r.workspaces(res)) != 1 || len(board(t, r.h).Owner) != 0 {
		t.Fatal("legacy workspace lost or promoted")
	}
	r.h.placing.Delete(lookedAfter(res.ThreadID))
	if gone, err := r.h.store.TakeSystemState(ctx, key, raw); err != nil || !gone {
		t.Fatal("cannot simulate lost reply")
	}
	r.h.SetClock(func() time.Time { return time.Now().Add(2 * copyLooked) })
	q := waitRequest{Kind: waitThread, After: res.ThreadID}
	if r.h.checkCondition(ctx, "", store.MissionControl{}, q).ready {
		t.Fatal("timeout accepted as proof")
	}
	r.untilWorkspace(res, "a.txt")
	if r.h.checkCondition(ctx, "", store.MissionControl{}, q).ready {
		t.Fatal("pending edit was lost")
	}
}

func TestCopyGitDeliveryDoesNotReplayFiles(t *testing.T) {
	r := newCopyRig(t)
	first, _ := r.say("检查格式", nil)
	next, dir := r.inLine(first, "等格式检查完成，再提交周报")
	r.ends(next)
	r.ends(first)
	next.SessionID = r.itsTurn(next).SessionID
	if w, _ := backWordOf(t.Context(), r.h, next.ThreadID); !w.Own {
		t.Fatal("not an automatic return")
	}
	r.put(dir, "report.md", "report\n")
	r.git("-C '" + dir + "' add report.md; git -C '" + dir + "' commit -qm report")
	head := r.git("rev-parse HEAD")
	r.ends(next)
	it := r.untilWorkspace(next, "report.md")
	if r.holds(r.repo, "report.md") || r.git("rev-parse HEAD") != head || !strings.Contains(it.Detail, "已提交") {
		t.Fatalf("replayed a Git delivery into the caller's checkout: %+v", it)
	}
}
