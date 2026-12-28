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

// The tool has acknowledged the switch but its caller is still in the original
// checkout. Neither a new executor nor a wake-up may resume that checkout.
func TestLimitBeforeSwitchingToCopy(t *testing.T) {
	for _, tc := range []struct {
		name  string
		class domain.ErrorClass
		relay bool
	}{
		{"another executor", domain.ErrQuotaExhaust, true},
		{"rate limit", domain.ErrRateLimit, true},
		{"no credit", domain.ErrNoCredit, true},
		{"quota comes back", domain.ErrQuotaExhaust, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newQuotaDesk(t)
			if tc.relay {
				d.tier(map[string]any{"harness": "cc"})
			}
			const dir, words = "/work/app", "改一下手册，先留在副本里给我看"
			d.mac.drop()
			d.mac.dirs, d.mac.git = []string{dir}, true
			d.mac.connect()
			d.begin(map[string]any{"cwd": dir, "prompt": words})
			first, _, err := d.h.store.LastTurn(t.Context(), d.cmd.ThreadID)
			if err != nil || first.Item.InputID == "" || first.Item.ID != d.cmd.CommandID {
				t.Fatalf("missing original turn: %+v %v", first, err)
			}
			for range 2 {
				if got := asks(t, d.h, d.cmd, map[string]any{"action": "work_in_copy"}); got["note"] != switchToCopy {
					t.Fatalf("did not request a switch: %v", got)
				}
			}
			d.step("trn_copy", "mcp", ownerRequestTool, "work_in_copy", "ok")
			d.mac.event(d.cmd.SessionID, protocol.EventSessionError, ending(d.cmd, map[string]any{
				"error_class": tc.class, "message": "limit", "resets_at": d.start.Add(time.Hour).Unix(),
			}))
			// Compare both views before advancing the Hub clock past the reset.
			s := d.told()
			d.later(2 * time.Hour)
			if d.mac.count(protocol.MethodDispatchCommand) > 1 {
				next := d.mac.dispatched(2)
				t.Fatalf("resumed before switching to a copy: %s cwd=%q mode=%q copy=%q", next.Harness, next.CWD, next.WorktreeMode, next.Copy)
			}
			d.mac.noMore(1)
			if s.Wait != "" || !strings.Contains(s.Next, "在副本里改") || !strings.Contains(s.Next, "原目录") {
				t.Fatalf("no safe way to resume: %+v", s)
			}
			last, _, err := d.h.store.LastTurn(t.Context(), d.cmd.ThreadID)
			v := openThread(t, d.h, d.cmd.ThreadID)
			if err != nil || last.Item.InputID != first.Item.InputID || last.Item.ID != first.Item.ID || strings.Count(v.said(), "user: "+words) != 1 {
				t.Fatalf("lost the original request: %+v %v\n%s", last, err, v.said())
			}
			// Only a fresh owner instruction starts the copy, under the same grant.
			mustSend(t, d.h, map[string]any{"thread_id": d.cmd.ThreadID, "prompt": words, "write_intent": true, "tier": "workhorse"})
			next := d.mac.dispatched(2)
			if next.ThreadID != d.cmd.ThreadID || next.SessionID == d.cmd.SessionID || next.CWD != dir || next.WorktreeMode != "auto" ||
				next.By != protocol.ByOwner || next.PermissionMode != d.cmd.PermissionMode || !strings.Contains(next.UserPrompt, words) {
				t.Fatalf("wrong retry: %+v", next)
			}
			d.mac.done(next)
			d.mac.noMore(2)
		})
	}
}

func TestRestartBeforeSwitchingToCopy(t *testing.T) {
	h, mac := knownDesk(t)
	mac.drop()
	mac.dirs, mac.git = []string{"/work/app"}, true
	mac.connect()
	res := mustSend(t, h, map[string]any{"prompt": "请在副本里改手册", "harness": "cc", "cwd": "/work/app"})
	cmd := mac.dispatched(1)
	mac.works(cmd, "cli-1")
	asks(t, h, cmd, map[string]any{"action": "work_in_copy"})
	h = cutThere(t, h, mac, cmd, true, nil)
	waitForCondition(t, 3*time.Second, func() bool {
		return mac.count(protocol.MethodDispatchCommand) > 1 || h.AtRest(t.Context(), res.ThreadID)
	}, "the interrupted switch to be reconciled")
	mac.noMore(1)
	if text := openThread(t, h, res.ThreadID).said(); !strings.Contains(text, "在副本里改") || !strings.Contains(text, "原目录") {
		t.Fatalf("no recovery instructions: %s", text)
	}
}

// No directory was open in the owner's DM. The named checkout is known, but
// resuming the old session there would still violate the request for a copy.
func TestCopyLimitAnswersTheOriginalFeishuMessage(t *testing.T) {
	h, mac, mock, _ := ownerPhone(t)
	const id, dir, words = "om_copy_limit", "/work/manual", "请在副本里更新手册"
	mac.drop()
	mac.dirs, mac.git = []string{dir}, true
	mac.connect()
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{mac: {checkout(dir, "")}})
	res := tellFeishu(t, h, id, words)
	first := mac.dispatched(1)
	mac.works(first, "cc-1")
	asks(t, h, first, map[string]any{"action": "work_in_copy", "name": dir})
	mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
	waitForCondition(t, 5*time.Second, func() bool {
		return strings.Contains(mock.under(id), "在副本里改")
	}, "safe recovery advice under the original message")
	msg, err := h.store.GetMessageByExternalID(t.Context(), id)
	if err != nil || msg.Content != words || msg.ThreadID != res.ThreadID || first.By != protocol.ByOwner || strings.Contains(mock.under(id), "说「继续」") {
		t.Fatalf("wrong reply or permission: %+v %v %s", msg, err, mock.under(id))
	}
	mac.noMore(1)
}
