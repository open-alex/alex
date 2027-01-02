package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

const besideMark = "[同时在改]"

// busyDesk is a device with these repositories, on which several turns run at once.
func busyDesk(t *testing.T, shared string, dirs ...string) (*Hub, *stopDevice) {
	t.Helper()
	h, mac := ownerDesk(t)
	mac.drop()
	mac.dirs, mac.git, mac.shared = dirs, true, shared
	mac.connect()
	return h, mac
}

func (d *stopDevice) edits(cmd protocol.DispatchCommandParams, path string) {
	d.t.Helper()
	step := ending(cmd, map[string]any{"id": "trn_" + string(cmd.SessionID) + path, "kind": "file", "tool": "Edit", "target": path, "status": "ok"})
	d.event(cmd.SessionID, protocol.EventToolStarted, step)
	d.event(cmd.SessionID, protocol.EventToolCompleted, step)
}

func (d *stopDevice) isAt(cmd protocol.DispatchCommandParams, command string) {
	d.t.Helper()
	d.event(cmd.SessionID, protocol.EventToolStarted, ending(cmd, map[string]any{"id": "trn_" + command, "kind": "command", "tool": "Bash", "target": command}))
}

// Another conversation that is at work says so wherever it is looked up: the step it is
// at, and what it changed in this turn. Once it is done it does not.
func TestWhatAnotherConversationIsAtCanBeLookedUp(t *testing.T) {
	h, mac := busyDesk(t, "", "/work/site", "/work/notes")
	site := chat(t, h, "改登录页的按钮", map[string]string{"harness": "cc", "cwd": "/work/site"})
	mac.edits(mac.dispatched(1), "/work/site/old.css")
	mac.answers(mac.dispatched(1), "改好了。")
	chat(t, h, "再改一下边框", map[string]string{"harness": "cc", "thread_id": string(site.ThreadID)})
	at := mac.dispatched(2)
	mac.edits(at, "/work/site/css/login.css")
	mac.says(at, "p1", "边框去掉了，现在跑测试。")
	mac.isAt(at, "npm test")
	chat(t, h, "整理笔记", map[string]string{"harness": "cc", "cwd": "/work/notes"})
	here := mac.dispatched(3)

	look := func(cmd protocol.DispatchCommandParams) map[string]string {
		t.Helper()
		all := map[string]string{}
		for name, q := range map[string]struct {
			tool string
			args map[string]any
		}{
			"list":   {recapTool, map[string]any{}},
			"one":    {recapTool, map[string]any{"thread_id": site.ThreadID}},
			"search": {"alex_thread_search", map[string]any{"query": "边框"}},
		} {
			out, refused := calls(t, h, cmd, q.tool, q.args)
			if refused != "" {
				t.Fatal(name, refused)
			}
			raw, _ := json.Marshal(out)
			all[name] = string(raw)
		}
		return all
	}
	k := talk{T: t}
	for name, raw := range look(here) {
		if strings.Count(raw, `"running":{`) != 1 {
			t.Errorf("%s: %s", name, raw)
		}
		_, now, _ := strings.Cut(raw, `"running":{`)
		now, _, _ = strings.Cut(now, "}")
		k.wantIn(now, `"changed_files":["css/login.css"]`, `"step":"运行命令 npm test"`, "现在跑测试", `"directory":"/work/site"`)
		k.wantOut(now, "old.css", "last_step")
	}

	// A program that does not show it is his gets what it got before.
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看别的对话", "harness": "cc"}, noOwner)
	for name, raw := range look(mac.dispatched(4)) {
		if strings.Contains(raw, `"running":{`) {
			t.Errorf("%s: %s", name, raw)
		}
	}

	mac.answers(mac.dispatched(4), "看过了。")
	mac.answers(at, "测试都过了。")
	for name, raw := range look(here) {
		if strings.Contains(raw, `"running":{`) {
			t.Errorf("%s: it is over: %s", name, raw)
		}
	}
}

// The number that the list gives is enough to tell another conversation something, with
// no more room than either of them has.
func TestWordsGoToAConversationByItsNumber(t *testing.T) {
	h, mac := busyDesk(t, "", "/work/site", "/work/notes")
	for _, c := range []struct{ from, to, want domain.PermissionMode }{
		{domain.PermAuto, domain.PermDefault, domain.PermDefault},
		{domain.PermDefault, domain.PermAuto, domain.PermDefault},
	} {
		n := len(mac.begun())
		there := chat(t, h, "改登录页", map[string]string{"harness": "cc", "cwd": "/work/site", "permission_mode": string(c.to)})
		mac.answers(mac.dispatched(n+1), "好了。")
		chat(t, h, "整理笔记", map[string]string{"harness": "cc", "cwd": "/work/notes", "permission_mode": string(c.from)})
		here := mac.dispatched(n + 2)
		if out, refused := calls(t, h, here, "alex_session_send", map[string]any{"thread_id": there.ThreadID, "message": "接口改名了"}); refused != "" || out["thread_id"] != string(there.ThreadID) {
			t.Fatalf("%v %s", out, refused)
		}
		got := mac.dispatched(n + 3)
		if got.ThreadID != there.ThreadID || got.UserPrompt != "接口改名了" || got.PermissionMode != c.want {
			t.Fatalf("%s to %s: %q in %s with %s", c.from, c.to, got.UserPrompt, got.ThreadID, got.PermissionMode)
		}
		mac.answers(got, "知道了。")
		mac.answers(here, "说过了。")
	}
}

// Neither a group nor a number that is made up can be written to.
func TestWordsDoNotGoWhereOthersRead(t *testing.T) {
	h, mac := ownerDesk(t)
	mac.answersOthers(func(protocol.OutsiderParams) protocol.OutsiderResult {
		return protocol.OutsiderResult{Text: "在共享盘"}
	})
	_, q := inGroup(t, h, "ou_owner", "值班手册在哪")
	chat(t, h, "整理笔记", map[string]string{"harness": "cc"})
	here := mac.dispatched(1)
	for _, id := range []domain.ThreadID{q.Turn.ThreadID, "thr_none"} {
		if _, refused := calls(t, h, here, "alex_session_send", map[string]any{"thread_id": id, "message": "别用那份"}); !strings.Contains(refused, "没有带过去") {
			t.Errorf("%q: %q", id, refused)
		}
	}
}

// A turn that is about to work in a repository hears who else is changing it, and which
// files. It hears nothing of work elsewhere, nor if it only reads or is not his.
func TestATurnHearsWhoChangesTheSameRepository(t *testing.T) {
	h, mac := busyDesk(t, "", "/work/site", "/work/notes")
	k := talk{T: t}
	site := chat(t, h, "改登录页的按钮", map[string]string{"harness": "cc", "cwd": "/work/site"})
	at := mac.dispatched(1)
	k.wantOut(at.LedgerBlock, besideMark)
	next := func(n int, more map[string]string, change ...string) string {
		t.Helper()
		body := map[string]string{"prompt": "看看首页", "harness": "cc"}
		for key, v := range more {
			body[key] = v
		}
		via := viaLocal
		if len(change) > 0 {
			via = noOwner
		}
		speak(t, h, "/api/v1/chat/send", body, via)
		return mac.dispatched(n).LedgerBlock
	}
	k.wantOut(next(2, map[string]string{"cwd": "/work/site"}), besideMark) // it has changed nothing so far
	for _, name := range []string{"a.css", "b.css", "c.css", "d.css", "e.css", "f.css"} {
		mac.edits(at, "/work/site/css/"+name)
	}
	mac.edits(at, "/tmp/scratch.txt")

	heard := next(3, map[string]string{"cwd": "/work/site"})
	_, heard, _ = strings.Cut(heard, besideMark)
	k.wantIn(heard, "《改登录页的按钮》"+string(site.ThreadID), "css/f.css", "等 6 个文件", recapTool, "alex_session_send")
	k.wantOut(heard, "scratch", "css/a.css", "看看首页")
	if n := len([]rune(heard)); n > besideLimit {
		t.Errorf("%d characters: %s", n, heard)
	}
	k.wantOut(next(4, map[string]string{"cwd": "/work/notes"}), besideMark)
}

func TestWhoDoesNotHearOfWorkBeside(t *testing.T) {
	for name, c := range map[string]struct {
		mode string
		via  []string
	}{"it only reads": {mode: string(domain.PermPlan)}, "it is not his": {via: []string{"x"}}} {
		t.Run(name, func(t *testing.T) {
			h, mac := busyDesk(t, "", "/work/site")
			chat(t, h, "改登录页的按钮", map[string]string{"harness": "cc", "cwd": "/work/site"})
			mac.edits(mac.dispatched(1), "/work/site/a.css")
			body, via := map[string]string{"prompt": "看看首页", "harness": "cc", "cwd": "/work/site"}, viaLocal
			if c.mode != "" {
				body["permission_mode"] = c.mode
			}
			if c.via != nil {
				via = noOwner
			}
			speak(t, h, "/api/v1/chat/send", body, via)
			k := talk{T: t}
			k.wantOut(mac.dispatched(2).LedgerBlock, besideMark, "a.css")
		})
	}
}

// Worktrees of one repository are told apart by where they are. A turn that had to wait
// hears how things stand when it begins, not when it was asked for.
func TestATurnHearsOfOtherWorktreesWhenItBegins(t *testing.T) {
	h, mac := busyDesk(t, "/work/site/.git", "/work/site", "/work/site-fix")
	k := talk{T: t}
	chat(t, h, "改登录页的按钮", map[string]string{"harness": "cc", "cwd": "/work/site"})
	first := mac.dispatched(1)
	chat(t, h, "修首页的链接", map[string]string{"harness": "cc", "cwd": "/work/site-fix"})
	fix := mac.dispatched(2)
	mac.edits(first, "/work/site/a.css")
	oneAtATime(t, h)
	res := chat(t, h, "改页脚", map[string]string{"harness": "cc", "cwd": "/work/site"})
	if !res.Queued {
		t.Fatalf("%+v", res)
	}
	mac.edits(fix, "/work/site-fix/index.html")
	mac.answers(first, "好了。")
	h.slots.SetCaps(map[domain.NodeID]int{mac.id: 4})
	for _, turn := range h.slots.Next(mac.id) {
		h.dispatchPromoted(t.Context(), turn)
	}
	_, heard, _ := strings.Cut(mac.dispatched(3).LedgerBlock, besideMark)
	k.wantIn(heard, "《修首页的链接》", "在 /work/site-fix", "index.html")
	k.wantOut(heard, "登录页", "a.css")
}

// What others have in worktrees of their own is heard of however they changed it, also when
// their turn is over and nothing is in yet. Nobody hears of his own.
func TestATurnHearsWhatIsNotInYet(t *testing.T) {
	h, mac := busyDesk(t, "", "/work/site")
	k := talk{T: t}
	mac.open = []protocol.OpenChange{
		{Dir: "/work/wt/login-page", Branch: "fix/login", Commits: 2, Subject: "按钮对齐", Files: []string{"a.css", "b.css"}, Total: 2, At: h.now()},
		{Dir: "/work/wt/by-hand", Files: []string{"c.css"}, Total: 9, At: h.now().Add(-time.Hour)},
	}
	login := chat(t, h, "改登录页的按钮", map[string]string{"harness": "cc", "cwd": "/work/site"})
	cmd := mac.dispatched(1)
	mac.isAt(cmd, "git worktree add -b fix/login ~/wt/login-page && cd ~/wt/login-page && python3 fix.py && ls ~/wt/by-hand")
	mac.answers(cmd, "提交了，还没上线。")
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), login.ThreadID) }, "the turn to end")

	chat(t, h, "看看首页", map[string]string{"harness": "cc", "cwd": "/work/site"})
	other := mac.dispatched(2)
	_, heard, _ := strings.Cut(other.LedgerBlock, besideMark)
	k.wantIn(heard, "《改登录页的按钮》"+string(login.ThreadID), "在 /work/wt/login-page", "分支 fix/login", "已提交 2 个：按钮对齐", "a.css、b.css", "在 /work/wt/by-hand：c.css 等 9 个文件")

	mac.answers(other, "看过了。")
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), other.ThreadID) }, "the other turn to end")
	chat(t, h, "接着改", map[string]string{"harness": "cc", "thread_id": string(login.ThreadID)})
	_, heard, _ = strings.Cut(mac.dispatched(3).LedgerBlock, besideMark)
	k.wantIn(heard, "by-hand")
	k.wantOut(heard, "login-page")
}
