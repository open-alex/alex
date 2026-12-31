package hub

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func (r *copyRig) established(text string) SendResult {
	res, _ := r.say(text, nil)
	r.hand.events <- protocol.AdapterEvent{SessionID: res.SessionID, Kind: "started", CLISessionID: "native-" + string(res.SessionID)}
	r.ends(res)
	return res
}

func TestDirectoryQueueTwoResumedWriters(t *testing.T) {
	r := newCopyRig(t)
	r.git("add draft.txt; git commit -qm draft")
	a, b := r.established("整理账单"), r.established("核对报表")
	writersReady := make(chan struct{})
	results := make(chan SendResult, 2)
	for _, old := range []SendResult{a, b} {
		go func() {
			<-writersReady
			w := webCall(t, r.h, "POST", "/api/v1/chat/send", map[string]any{"thread_id": old.ThreadID, "prompt": "再加一列"}, nil)
			var res SendResult
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil || res.SessionID != old.SessionID {
				t.Errorf("resume: %d %s", w.Code, w.Body)
			}
			results <- res
		}()
	}
	close(writersReady)
	first, second := <-results, <-results
	if first.WorktreeMode == "auto" {
		first, second = second, first
	}
	if first.WorktreeMode != "none" || second.WorktreeMode != "auto" || second.Queued {
		t.Fatalf("unexpected placements: %+v %+v", first, second)
	}
	var dir string
	for range 2 {
		select {
		case req := <-r.hand.began:
			if req.ResumeRef != "native-"+string(req.SessionID) || (req.CWD == r.repo) != (req.SessionID == first.SessionID) {
				t.Fatalf("wrong resume %s %s %s", req.SessionID, req.ResumeRef, req.CWD)
			}
			if req.SessionID == second.SessionID {
				dir = req.CWD
			}
		case <-time.After(10 * time.Second):
			t.Fatal("writers did not both begin")
		}
	}
	if r.lines(second, "目录正被「"+mustThread(t, r.h, first.ThreadID).Title+"」用着") != 1 || r.lines(second, "应用到原目录") != 1 {
		t.Fatal(messagesIn(t, r.h, second.ThreadID))
	}
	r.ends(first)
	r.ends(second)
	again, req := r.say("再加合计", map[string]any{"thread_id": second.ThreadID})
	if req.CWD != dir || req.ResumeRef != "native-"+string(second.SessionID) {
		t.Fatalf("left copy: %s %s", req.CWD, req.ResumeRef)
	}
	r.put(dir, "合计.txt", "ok")
	r.ends(again)
	r.calls(again, "POST", "merge", nil, 200, "cleaned")
	back, req := r.say("继续", map[string]any{"thread_id": second.ThreadID})
	if req.CWD != r.repo || !r.holds(r.repo, "合计.txt") {
		t.Fatal(req.CWD)
	}
	r.ends(back)
}

func TestDirectoryQueueLeaveDraftBehind(t *testing.T) {
	r := newCopyRig(t)
	old := r.established("整理报表")
	guard, _ := r.say("修改账单", nil)
	r.put(r.repo, "a.txt", "staged\n")
	r.git("add a.txt")
	r.put(r.repo, "a.txt", "unstaged\n")
	next := mustSend(t, r.h, map[string]any{"thread_id": old.ThreadID, "prompt": "再加合计"})
	if !next.Queued {
		t.Fatal(next)
	}
	wait, opt := directoryQueue(t.Context(), r.h, mustThread(t, r.h, old.ThreadID))
	if wait == nil || wait.Thread != guard.ThreadID || wait.Command == "" || wait.Fresh || opt == nil {
		t.Fatalf("no choice: %+v", wait)
	}
	path := "/api/v1/threads/" + string(old.ThreadID) + "/use-copy?command=" + wait.Command
	if w := webCall(t, r.h, "POST", path, nil, notThePage); w.Code != 403 {
		t.Fatalf("a program could move the queued turn: %d %s", w.Code, w.Body)
	}
	for _, code := range []int{200, 409} {
		if w := webCall(t, r.h, "POST", path, nil, nil); w.Code != code {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	select {
	case req := <-r.hand.began:
		if req.ResumeRef != "native-"+string(old.SessionID) || req.CWD == r.repo || !strings.Contains(req.UserPrompt, "再加合计") || r.holds(req.CWD, "draft.txt") {
			t.Fatalf("wrong checkout or context: %+v", req)
		}
		if b, e := os.ReadFile(filepath.Join(req.CWD, "a.txt")); e != nil || string(b) != "start\n" {
			t.Fatalf("copied draft %q %v", b, e)
		}
		r.ends(old)
		again, follow := r.say("接着做", map[string]any{"thread_id": old.ThreadID})
		if follow.CWD != req.CWD || r.holds(follow.CWD, "draft.txt") {
			t.Fatal("copy refreshed from dirty original")
		}
		r.ends(again)
	case <-time.After(10 * time.Second):
		t.Fatal(messagesIn(t, r.h, old.ThreadID))
	}
	r.ends(guard)
	if n := strings.Count(openThread(t, r.h, old.ThreadID).said(), "user: 再加合计"); n != 1 {
		t.Fatal("sent twice")
	}
}

func queuedCheckout(t *testing.T, harness, state string) (*Hub, *stopDevice, SendResult, protocol.DispatchCommandParams) {
	t.Helper()
	h := newTestHub(t)
	const root = "/work/ledger"
	mac := newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) {
		d.dirs, d.git = []string{root}, true
		d.answer = func(msg protocol.WireMessage) any {
			if msg.Method == protocol.MethodNodeWorkdirInfo {
				var info protocol.WorkdirInfo
				if json.Unmarshal(msg.Params, &info) == nil && info.CheckCopy {
					info.GitRoot, info.CopyState = root, state
					return info
				}
			}
			return nil
		}
	})
	old := mustSend(t, h, map[string]any{"cwd": root, "harness": harness, "prompt": "整理报表"})
	mac.done(mac.dispatched(1))
	settled(t, h, old.ThreadID)
	mustSend(t, h, map[string]any{"cwd": root, "harness": "cc", "prompt": "核对账单"})
	guard := mac.dispatched(2)
	mac.works(guard, "native-guard")
	return h, mac, old, guard
}

func TestDirectoryQueueFreshSession(t *testing.T) {
	for _, k := range []string{"agy", "pi"} {
		t.Run(k, func(t *testing.T) {
			h, mac, old, guard := queuedCheckout(t, k, "clean")
			next := mustSend(t, h, map[string]any{"thread_id": old.ThreadID, "prompt": "加一行"})
			wait, _ := directoryQueue(t.Context(), h, mustThread(t, h, old.ThreadID))
			if !next.Queued || wait == nil || !wait.Fresh || wait.Command == "" {
				t.Fatalf("missing fresh-session warning %+v %+v", next, wait)
			}
			path := "/api/v1/threads/" + string(old.ThreadID) + "/use-copy?command=" + wait.Command
			if w := webCall(t, h, "POST", path, nil, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			moved := mac.dispatched(3)
			if moved.SessionID == old.SessionID || moved.ResumeRef != "" || !moved.FromCommit || moved.WorktreeMode != "auto" || !strings.Contains(moved.LedgerBlock, "整理报表") {
				t.Fatalf("bad handoff: %+v", moved)
			}
			mac.event(moved.SessionID, protocol.EventSessionStarted, ending(moved, map[string]any{"worktree_path": "/copies/ledger"}))
			mac.done(moved)
			mac.done(guard)
			settled(t, h, moved.ThreadID)
			settled(t, h, guard.ThreadID)
			sess, err := h.store.GetSession(t.Context(), moved.SessionID)
			if err != nil || forgetCopy(t.Context(), h, sess) != nil {
				t.Fatal("could not remove copy")
			}
			mustSend(t, h, map[string]any{"thread_id": old.ThreadID, "prompt": "回到原目录"})
			back := mac.dispatched(4)
			if back.ResumeRef != "" || back.Copy != "" || back.WorktreeMode != "none" || back.SessionID == moved.SessionID {
				t.Fatal("resumed in removed copy")
			}
			mac.done(back)
			mac.noMore(4)
		})
	}
}

func TestDirectoryQueueOfflineAndRestart(t *testing.T) {
	h, mac, old, guard := queuedCheckout(t, "cc", "dirty")
	req := map[string]any{"thread_id": old.ThreadID, "prompt": "加一行"}
	if !mustSend(t, h, req).Queued {
		t.Fatal("not queued")
	}
	wait, _ := directoryQueue(t.Context(), h, mustThread(t, h, old.ThreadID))
	if wait == nil || wait.Command == "" {
		t.Fatal("no choice")
	}
	path := "/api/v1/threads/" + string(old.ThreadID) + "/use-copy?command=" + wait.Command
	mac.drop()
	if w := webCall(t, h, "POST", path, nil, nil); w.Code != 409 {
		t.Fatal(w.Code, w.Body)
	}
	mac.connect(guard.SessionID)
	mac.noMore(2)
	h = rebootHub(t, h, mac, guard.SessionID)
	sendWaiting(t.Context(), h)
	mac.noMore(2)
	if !h.slots.taken(mac.id, WorkdirLockKey(mac.id, guard.CWD), old.SessionID) {
		t.Fatal("lost the original writer on restart")
	}
	if w := webCall(t, h, "POST", path, nil, nil); w.Code != 409 {
		t.Fatal("stale button", w.Code, w.Body)
	}
	mac.done(guard)
	settled(t, h, guard.ThreadID)
	sendWaiting(t.Context(), h)
	resumed := mac.dispatched(3)
	if resumed.SessionID != old.SessionID || resumed.WorktreeMode != "none" || resumed.ResumeRef == "" {
		t.Fatalf("unexpected restart: %+v", resumed)
	}
	mac.done(resumed)
	mac.noMore(3)
}

func TestDirectoryQueueCancelTransfer(t *testing.T) {
	h, mac, old, guard := queuedCheckout(t, "cc", "dirty")
	if !mustSend(t, h, map[string]any{"thread_id": old.ThreadID, "prompt": "加一行"}).Queued {
		t.Fatal("not queued")
	}
	wait, _ := directoryQueue(t.Context(), h, mustThread(t, h, old.ThreadID))
	if wait == nil || wait.Command == "" {
		t.Fatal("no choice")
	}
	path := "/api/v1/threads/" + string(old.ThreadID) + "/use-copy?command=" + wait.Command
	// No slot is free while the transfer is being made. The new delivery must
	// be stoppable before any executor opens it, also through a stale button.
	if err := setDeviceTurns(t.Context(), h, mac.id, 1); err != nil {
		t.Fatal(err)
	}
	if w := webCall(t, h, "POST", path, nil, nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if _, err := h.InterruptThread(t.Context(), old.ThreadID, "stop"); err != nil {
		t.Fatal(err)
	}
	mac.done(guard)
	settled(t, h, guard.ThreadID)
	if w := webCall(t, h, "POST", path, nil, nil); w.Code != 409 {
		t.Fatal(w.Code, w.Body)
	}
	sendWaiting(t.Context(), h)
	mac.noMore(2)
}

func TestDirectoryQueueReadOnly(t *testing.T) {
	h, mac, old, guard := queuedCheckout(t, "cc", "clean")
	next := mustSend(t, h, map[string]any{"thread_id": old.ThreadID, "prompt": "读一下", "permission_mode": "plan"})
	cmd := mac.dispatched(3)
	if next.Queued || cmd.PermissionMode != domain.PermPlan || cmd.WorktreeMode != "none" || cmd.Copy != "" {
		t.Fatalf("read in copy: %+v", cmd)
	}
	mac.done(cmd)
	mac.done(guard)
}

func TestDirectoryQueueRestartDuringTransfer(t *testing.T) {
	h, mac, old, guard := queuedCheckout(t, "cc", "dirty")
	if err := setDeviceTurns(t.Context(), h, mac.id, 1); err != nil {
		t.Fatal(err)
	}
	if !mustSend(t, h, map[string]any{"thread_id": old.ThreadID, "prompt": "加一行"}).Queued {
		t.Fatal("not queued")
	}
	wait, _ := directoryQueue(t.Context(), h, mustThread(t, h, old.ThreadID))
	if wait == nil || wait.Command == "" {
		t.Fatal("no choice")
	}
	path := "/api/v1/threads/" + string(old.ThreadID) + "/use-copy?command=" + wait.Command
	if w := webCall(t, h, "POST", path, nil, nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	h = rebootHub(t, h, mac, guard.SessionID)
	sendWaiting(t.Context(), h)
	mac.noMore(2)
	mac.done(guard)
	settled(t, h, guard.ThreadID)
	sendWaiting(t.Context(), h)
	next := mac.dispatched(3)
	if !next.FromCommit || next.WorktreeMode != "auto" || next.ResumeRef == "" || next.SessionID != old.SessionID {
		t.Fatalf("lost destination: %+v", next)
	}
	mac.done(next)
	mac.noMore(3)
}

// Files inherited from the original form the baseline, even when another
// conversation finishes writing them while this one is in the copy.
func TestDirectoryQueueIncludesUntrackedFiles(t *testing.T) {
	r := newCopyRig(t)
	old := r.established("整理报表")
	guard, _ := r.say("补写原型", nil)
	r.put(r.repo, "prototype.txt", "sketch")
	next, req := r.say("加一行合计", map[string]any{"thread_id": old.ThreadID})
	if next.Queued || next.WorktreeMode != "auto" || next.SessionID != old.SessionID || req.ResumeRef != "native-"+string(old.SessionID) || req.CWD == r.repo {
		t.Fatalf("wrong placement: %+v in %s", next, req.CWD)
	}
	if !strings.Contains(req.LedgerBlock, "不是你改的不要动") || r.lines(next, "未跟踪的新文件") != 1 || r.lines(next, "不带原目录未提交") != 0 {
		t.Fatal("missing snapshot warning", req.LedgerBlock, messagesIn(t, r.h, next.ThreadID))
	}
	for path, want := range map[string]string{"draft.txt": "half\n", "prototype.txt": "sketch"} {
		if got, err := os.ReadFile(filepath.Join(req.CWD, path)); err != nil || string(got) != want {
			t.Fatalf("snapshot %s: %q %v", path, got, err)
		}
	}
	r.put(r.repo, "prototype.txt", "finished in the original")
	r.put(req.CWD, "total.txt", "42")
	r.ends(next)
	r.ends(guard)
	var diff worktreeDiffResp
	if err := json.Unmarshal(r.calls(next, "GET", "diff", nil, 200, `"isolated":true`), &diff); err != nil || len(diff.Files) != 1 || diff.Files[0].Path != "total.txt" {
		t.Fatalf("unexpected changes: %+v %v", diff.Files, err)
	}
	r.calls(next, "POST", "merge", nil, 200, `"files":["total.txt"]`)
	for path, want := range map[string]string{"draft.txt": "half\n", "prototype.txt": "finished in the original", "total.txt": "42"} {
		if got, err := os.ReadFile(filepath.Join(r.repo, path)); err != nil || string(got) != want {
			t.Fatalf("after merge %s: %q %v", path, got, err)
		}
	}
	if r.path(next) != "" || r.git("diff --cached --name-only") != "" {
		t.Fatal("copy or staged changes left behind")
	}
}
