package hub

import (
	"fmt"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func releaseArgs(commit string) map[string]any {
	return map[string]any{"action": "wait", "until": "release", "commit": commit, "then": "核对上线结果 " + commit}
}

func refuseRenewal(t *testing.T, h *Hub, wake protocol.DispatchCommandParams, args map[string]any) {
	t.Helper()
	if out, why := calls(t, h, wake, ownerRequestTool, args); why == "" {
		t.Fatalf("allowed %v: %v", args, out)
	}
	if c := controlOf(t, h, wake.ThreadID); c.WaitID != "" {
		t.Fatalf("registered despite refusal: %+v", c)
	}
}

func TestReleaseWakeRenewsOnlyItsBatch(t *testing.T) {
	h, cmds := ownerSite(t)
	ctx := t.Context()
	const words = "跟进这批上线，有结果就核对"
	tid := newOnWeb(viaDomain)(t, h, "", words).ThreadID
	cmd := nextDispatch(t, cmds)
	commit := "abcdef0"
	writeBoard(t, h, "site", "", map[string]any{"commit": commit, "state": releaseFailed})
	out := asks(t, h, cmd, releaseArgs(commit))
	has(t, out["note"].(string), "同一批", "until=release")
	first := controlOf(t, h, tid).WaitID
	owner, _, _, err := h.store.WaitAsked(ctx, first)
	if err != nil || owner == "" {
		t.Fatal(owner, err)
	}
	for n := 1; n <= maxReleaseRenewals+1; n++ {
		finishReply(t, h, cmd)
		setTestNow(h, h.now().Add(2*conditionInterval))
		h.tickControls(ctx)
		cmd = nextDispatch(t, cmds)
		has(t, cmd.UserPrompt, "核对上线结果 "+commit)
		has(t, cmd.LedgerBlock, words)
		commit = fmt.Sprintf("abcdef%d", n)
		writeBoard(t, h, "site", "", map[string]any{"commit": commit, "state": releaseLive})
		args := releaseArgs(commit)
		if n > maxReleaseRenewals {
			has(t, cmd.UserPrompt, "本人再说一声")
			if _, why := calls(t, h, cmd, ownerRequestTool, args); !strings.Contains(why, "本人再说一声") {
				t.Fatalf("limit: %q", why)
			}
			if c := controlOf(t, h, tid); c.WaitID != "" {
				t.Fatalf("wait after limit: %+v", c)
			}
			break
		}
		has(t, cmd.UserPrompt, "同一批", "until=release")
		if n == 1 {
			for _, bad := range everyRequest(h, t) {
				refuseRenewal(t, h, cmd, bad)
			}
			refuseRenewal(t, h, cmd, map[string]any{"action": "wait", "until": "ci", "then": "继续检查"})
			writeBoard(t, h, "other", "", map[string]any{"commit": "ddddddd", "state": "queued"})
			refuseRenewal(t, h, cmd, releaseArgs("ddddddd"))
			for field, value := range map[string]any{
				"until": "commit", "answer_only": true, "in_copy": true, "permission": "bypass",
				"times": 20, "goal": "改目标", "then": "核对旧提交 abcdef0", "branch": "main", "directory": "/work/other",
			} {
				bad := releaseArgs(commit)
				bad[field] = value
				refuseRenewal(t, h, cmd, bad)
			}
		}
		out = asks(t, h, cmd, args)
		has(t, out["note"].(string), "同一批", "until=release")
		if again := asks(t, h, cmd, args); again["repeated"] != true || again["wait_id"] != out["wait_id"] {
			t.Fatal(again)
		}
		if shown := receipts(t, h, tid); len(shown) != n+1 || !strings.Contains(shown[n], args["then"].(string)) {
			t.Fatalf("missing or duplicate receipt: %q", shown)
		}
		id := controlOf(t, h, tid).WaitID
		if got, _, _, err := h.store.WaitAsked(ctx, id); err != nil || got != owner {
			t.Fatal(got, err)
		}
		q, err := waitSpec(ctx, h, id)
		if err != nil || q.Nth != n+1 || q.Commit != commit || q.Board != "site" || q.Instruction != args["then"] || q.Permission != domain.PermAuto || q.AnswerOnly || q.InCopy {
			t.Fatal(q, err)
		}
	}
}

func TestCommitWakeKeepsTheTarget(t *testing.T) {
	h, mac := newerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	mac.answer = func(msg protocol.WireMessage) any {
		switch msg.Method {
		case protocol.MethodFindCommit:
			return protocol.CommitPlace{Repository: "/work/site"}
		case protocol.MethodProjectProbe:
			return protocol.ProbeResult{Ready: true}
		}
		return nil
	}
	tid := chat(t, h, "跟进这批提交", map[string]string{"harness": "cc", "cwd": "/work/site"}).ThreadID
	cmd := mac.dispatched(1)
	args := func(commit, branch string) map[string]any {
		return map[string]any{"action": "wait", "until": "commit", "branch": branch, "commit": commit, "then": "核对结果 " + commit}
	}
	asks(t, h, cmd, args("abc1234", "origin/main"))
	mac.answers(cmd, "已登记")
	setTestNow(h, h.now().Add(2*conditionInterval))
	h.tickControls(t.Context())
	wake := mac.dispatched(2)
	has(t, wake.UserPrompt, "until=commit", "refs/remotes/origin/main")
	for _, branch := range []string{"main", "origin/other", "refs/heads/origin/main"} {
		refuseRenewal(t, h, wake, args("def1234", branch))
	}
	other := args("def1234", "origin/main")
	other["directory"] = "/work/other"
	refuseRenewal(t, h, wake, other)
	writeBoard(t, h, "site", "", map[string]any{"commit": "def1234", "state": "queued"})
	refuseRenewal(t, h, wake, releaseArgs("def1234"))
	asks(t, h, wake, args("def1234", "refs/remotes/origin/main"))
	q, err := waitSpec(t.Context(), h, controlOf(t, h, tid).WaitID)
	if err != nil || q.Branch != "refs/remotes/origin/main" || q.Repository != "/work/site" || q.Node != mac.id || q.Commit != "def1234" || q.Nth != 2 {
		t.Fatal(q, err)
	}
}

func TestReleaseWakeNeedsTheOriginalOwnerAndWriteAccess(t *testing.T) {
	for _, name := range []string{"非本人登记", "只读", "飞书换绑"} {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			ctx := t.Context()
			tell := newOnWeb(viaLocal)
			if name == "飞书换绑" {
				tell = sayInFeishu
			}
			id := tell(t, h, "", "跟进上线").ThreadID
			cmd := nextDispatch(t, cmds)
			writeBoard(t, h, "site", "", map[string]any{"commit": "abc1234", "state": releaseLive}, map[string]any{"commit": "def1234", "state": "queued"})
			if name == "非本人登记" {
				asks(t, h, cmd, map[string]any{"action": "goal", "hold": true, "goal": "跟进上线"})
				finishReply(t, h, cmd)
				if _, err := h.registerWait(ctx, mustThread(t, h, id).MissionID, waitRequest{Kind: waitRelease, Commit: "abc1234", Instruction: "核对上线", Thread: id, Entry: "web", Proved: true}); err != nil {
					t.Fatal(err)
				}
			} else {
				args := releaseArgs("abc1234")
				args["answer_only"] = name == "只读"
				asks(t, h, cmd, args)
				finishReply(t, h, cmd)
			}
			setTestNow(h, h.now().Add(2*conditionInterval))
			h.tickControls(ctx)
			wake := nextDispatch(t, cmds)
			if name == "飞书换绑" {
				cfg := h.GetFeishuConfig(ctx)
				cfg.OwnerOpenID = "ou_another"
				if _, err := h.UpdateFeishuConfig(ctx, cfg); err != nil {
					t.Fatal(err)
				}
			}
			if (wake.PermissionMode == domain.PermPlan) != (name == "只读") {
				t.Fatalf("unexpected tier: %s", wake.PermissionMode)
			}
			args := releaseArgs("def1234")
			args["answer_only"] = false
			refuseRenewal(t, h, wake, args)
		})
	}
}

func TestReleaseWakeCannotLeaveTheCopyOrRegainPermissions(t *testing.T) {
	r := newCopyRig(t)
	h := r.h
	res, _ := r.say("跟进这批上线，改动留在副本", map[string]any{"permission_mode": "auto"})
	writeBoard(t, h, "site", "", map[string]any{"commit": "abc1234", "state": releaseFailed}, map[string]any{"commit": "def1234", "state": "queued"})
	args := releaseArgs("abc1234")
	args["in_copy"] = true
	asks(t, h, protocol.DispatchCommandParams{SessionID: res.SessionID}, args)
	r.ends(res)
	if err := h.store.SetSystemState(t.Context(), tierKey(res.ThreadID), string(domain.PermDefault)); err != nil {
		t.Fatal(err)
	}
	setTestNow(h, h.now().Add(2*conditionInterval))
	req := r.itsTurn(res)
	if req.CWD == r.repo || req.PermissionMode != domain.PermDefault {
		t.Fatalf("woke in %q with tier %s", req.CWD, req.PermissionMode)
	}
	wake := protocol.DispatchCommandParams{SessionID: req.SessionID, ThreadID: res.ThreadID}
	bad := releaseArgs("def1234")
	bad["in_copy"] = false
	refuseRenewal(t, h, wake, bad)
	asks(t, h, wake, releaseArgs("def1234"))
	q, err := waitSpec(t.Context(), h, controlOf(t, h, res.ThreadID).WaitID)
	if err != nil || !q.InCopy || q.Permission != domain.PermDefault {
		t.Fatal(q, err)
	}
}

func TestReleaseWakeBranchNames(t *testing.T) {
	for name, want := range map[string]string{
		"origin": "refs/remotes/origin/main", "origin/main": "refs/remotes/origin/main",
		"originmain": "refs/heads/originmain", "refs/heads/origin/main": "refs/heads/origin/main",
		"main": "refs/heads/main", "": "refs/heads/main",
	} {
		if got := commitBranch(name, "main"); got != want {
			t.Errorf("%q: got %q, want %q", name, got, want)
		}
	}
}

func TestWorkWakeCannotStartAReleaseWait(t *testing.T) {
	r := newAfterRig(t)
	first := r.begins("整理发布清单")
	next := r.after(first.ThreadID, "整理好清单就核对", "核对清单")
	r.finish(first)
	r.polls(2 * conditionInterval)
	wake := nextDispatch(t, r.to)
	if wake.ThreadID != next.ThreadID {
		t.Fatalf("another turn began: %s", wake.ThreadID)
	}
	r.h.cfg.HomeDir = t.TempDir()
	writeBoard(t, r.h, "site", "", map[string]any{"commit": "abc1234", "state": "queued"})
	refuseRenewal(t, r.h, wake, releaseArgs("abc1234"))
}
