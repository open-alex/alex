package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func TestWorkInCopyOnHisWord(t *testing.T) {
	const text = "给台账加一个 count 命令，先改在副本里给我看看，别放回来"
	for _, when := range []string{"第一句", "中途", "等的事已经做完"} {
		t.Run(when, func(t *testing.T) {
			r := newCopyRig(t)
			args := map[string]any{"action": "work_in_copy"}
			more := map[string]any{}
			if when != "第一句" {
				prior, _ := r.say("先看看现在的用法", nil)
				r.ends(prior)
				if when == "中途" {
					more["thread_id"] = prior.ThreadID
				} else {
					args = map[string]any{"action": "wait", "until": "conversation", "thread_id": prior.ThreadID, "then": text, "in_copy": true}
				}
			}
			res, before := r.say(text, more)
			cmd := protocol.DispatchCommandParams{SessionID: res.SessionID}
			out := asks(t, r.h, cmd, args)
			if !strings.Contains(out["note"].(string), "结束") || !strings.Contains(out["note"].(string), "副本") {
				t.Fatalf("what to do now: %+v", out)
			}
			if when != "中途" {
				has(t, before.LedgerBlock, "没有副本", "work_in_copy")
			}
			if before.CWD != r.repo {
				t.Fatalf("not told where it is: %s %s", before.CWD, before.LedgerBlock)
			}
			r.hand.events <- protocol.AdapterEvent{SessionID: res.SessionID, Kind: "completed"}
			select {
			case req := <-r.hand.began:
				if req.CWD == r.repo || req.SessionID == res.SessionID || !strings.Contains(req.UserPrompt, before.UserPrompt) || !strings.Contains(req.LedgerBlock, "你在一份副本里") || req.PermissionMode != before.PermissionMode || strings.Contains(req.LedgerBlock, goesBackItself) {
					t.Fatalf("started in %s, heard %q %s", req.CWD, req.UserPrompt, req.LedgerBlock)
				}
				res.SessionID = req.SessionID
				cmd.SessionID = req.SessionID
				// A model acting on the same words must not start it all over again.
				asks(t, r.h, cmd, args)
				r.put(req.CWD, "count.go", "package app\n")
				r.ends(res)
				if r.holds(r.repo, "count.go") || !r.holds(req.CWD, "count.go") || !choseCopy(t.Context(), r.h, res.ThreadID) || r.lines(res, "你要这件事在副本里改") != 1 {
					t.Fatalf("wrong place or duplicate: %+v", messagesIn(t, r.h, res.ThreadID))
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("no handoff: %+v", messagesIn(t, r.h, res.ThreadID))
			}
		})
	}
}

func TestCopyRequestInPlace(t *testing.T) {
	r := newCopyRig(t)
	res, req := r.say("这份先别放回去", map[string]any{"write_intent": true})
	bringBack(t.Context(), r.h, res.ThreadID, "web")
	out := asks(t, r.h, protocol.DispatchCommandParams{SessionID: res.SessionID}, map[string]any{"action": "work_in_copy"})
	if !strings.Contains(out["note"].(string), "已经在副本里") {
		t.Fatalf("executor told %+v", out)
	}
	r.put(req.CWD, "count.go", "package app\n")
	r.ends(res)
	if r.holds(r.repo, "count.go") || !r.holds(req.CWD, "count.go") {
		t.Fatal("put back despite his word")
	}
}

func TestCannotPromiseACopy(t *testing.T) {
	for _, what := range []string{"不是 Git 仓库", "已经改", "没有选目录"} {
		t.Run(what, func(t *testing.T) {
			r := newCopyRig(t)
			more := map[string]any{}
			switch what {
			case "不是 Git 仓库":
				more["cwd"] = t.TempDir()
			case "没有选目录":
				more["cwd"] = "."
			}
			res, req := r.say("先在副本里做", more)
			if what == "已经改" {
				r.put(req.CWD, "count.go", "package app\n")
				if _, err := r.h.store.UpsertToolRun(t.Context(), domain.ToolRun{ID: "trn_write", SessionID: res.SessionID, ThreadID: res.ThreadID, Kind: "file", Tool: "Write", Target: "count.go", Status: "ok", StartedAt: time.Now()}); err != nil {
					t.Fatal(err)
				}
			}
			_, why := calls(t, r.h, protocol.DispatchCommandParams{SessionID: res.SessionID}, ownerRequestTool, map[string]any{"action": "work_in_copy"})
			if !strings.Contains(why, what) {
				t.Fatalf("refusal: %q", why)
			}
			r.ends(res)
			if r.path(res) != "" || what == "已经改" && !r.holds(r.repo, "count.go") {
				t.Fatal("moved despite refusal")
			}
		})
	}
}

func TestWorkInCopyWhenDue(t *testing.T) {
	r := newCopyRig(t)
	res, _ := r.say("等十分钟再加 count，留在副本里", nil)
	out := asks(t, r.h, protocol.DispatchCommandParams{SessionID: res.SessionID}, map[string]any{"action": "wait", "until": "time", "seconds": 600, "then": "加 count", "in_copy": true})
	r.ends(res)
	r.h.SetClock(func() time.Time { return time.Now().Add(11 * time.Minute) })
	req := r.itsTurn(res)
	if req.CWD == r.repo || !strings.Contains(req.LedgerBlock, "你在一份副本里") || !strings.Contains(out["receipt"].(string), "等你看过") {
		t.Fatalf("starts in %s: %+v", req.CWD, out)
	}
	res.SessionID = req.SessionID
	r.put(req.CWD, "count.go", "package app\n")
	r.ends(res)
	if r.holds(r.repo, "count.go") {
		t.Fatal("put back without asking")
	}
}

// A command can write without a separate Write event. The device still reports
// its effects at the end of the turn, before the handoff starts.
func TestTooLateForACopy(t *testing.T) {
	r := newCopyRig(t)
	res, req := r.say("先在副本里改", nil)
	asks(t, r.h, protocol.DispatchCommandParams{SessionID: res.SessionID}, map[string]any{"action": "work_in_copy"})
	r.put(req.CWD, "count.go", "package app\n")
	r.ends(res)
	if r.lines(res, "没有切换到副本") != 1 || !r.holds(r.repo, "count.go") || len(r.copies(res)) != 0 {
		t.Fatalf("lost the device report: %+v", messagesIn(t, r.h, res.ThreadID))
	}
}

func TestCopyDoesNotAuthorizeADirectory(t *testing.T) {
	r := newCopyRig(t)
	res, _ := r.say("在台账副本里改", map[string]any{"cwd": "."})
	cmd := protocol.DispatchCommandParams{SessionID: res.SessionID}
	location := checkout(r.repo, "")
	location.DiscoveryOnly = true
	here := &stopDevice{id: "nod_studio"}
	onRecord(t, r.h, map[*stopDevice][]protocol.RepositoryIdentity{here: {location}})
	args := map[string]any{"action": "work_in_copy", "name": r.repo}
	if _, why := calls(t, r.h, cmd, ownerRequestTool, args); !strings.Contains(why, "授权") {
		t.Fatalf("unapproved path: %q", why)
	}
	location.DiscoveryOnly = false
	onRecord(t, r.h, map[*stopDevice][]protocol.RepositoryIdentity{here: {location}})
	asks(t, r.h, cmd, args)
	r.hand.events <- protocol.AdapterEvent{SessionID: res.SessionID, Kind: "completed"}
	select {
	case req := <-r.hand.began:
		if req.CWD == r.repo || !strings.Contains(req.LedgerBlock, r.repo) || !r.holds(req.CWD, "draft.txt") {
			t.Fatalf("wrong copy: %s %s", req.CWD, req.LedgerBlock)
		}
		res.SessionID = req.SessionID
		r.ends(res)
	case <-time.After(10 * time.Second):
		t.Fatalf("no handoff: %+v", messagesIn(t, r.h, res.ThreadID))
	}
}

func TestRestartKeepsTheExpectedCopy(t *testing.T) {
	h, mac := knownDesk(t)
	mac.drop()
	mac.dirs, mac.git = []string{"/work/app"}, true
	mac.connect()
	mustSend(t, h, map[string]any{"prompt": "核对说明", "harness": "cc", "cwd": "/work/app", "write_intent": true})
	cmd := mac.dispatched(1)
	const path = "/work/copies/app"
	mac.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"worktree_path": path}))
	h = cutThere(t, h, mac, cmd, true, nil)
	next := mac.dispatched(2)
	if next.PriorCommandID != cmd.CommandID || next.Copy != path {
		t.Fatalf("resumed without its copy: %+v", next)
	}
	mac.done(next)
	settled(t, h, next.ThreadID)
	mac.noMore(2)
}
