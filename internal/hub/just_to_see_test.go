package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// justToSee is where an executor leaves what he only wants to look at: the directory it was
// told of for that, or else the one it works in.
func justToSee(req protocol.AdapterStartRequest) string {
	for _, dir := range req.ScopeRoots {
		if dir != req.CWD && strings.Contains(req.LedgerBlock, "[只给用户看的]") && strings.Contains(req.LedgerBlock, dir) {
			return dir
		}
	}
	return req.CWD
}

// sees is what the page gets of a file that an answer names.
func (r *copyRig) sees(res SendResult, path, want string) {
	r.t.Helper()
	if w := getFile(r.t, r.h, res.SessionID, path, nil); w.Code != http.StatusOK || w.Body.String() != want {
		r.t.Errorf("he does not see %s: %d %s", path, w.Code, w.Body)
	}
}

// untouched is that nothing came of a turn for the project, once Alex has looked.
func (r *copyRig) untouched(res SendResult, head string, left ...string) {
	r.t.Helper()
	r.comesTo(res, "刚完成", "")
	if now := r.git("rev-parse HEAD"); now != head {
		r.t.Errorf("it is in the project:\n%s", r.git("-c core.quotepath=off log --stat --format=%s "+head+"..HEAD"))
	}
	if now := r.git("-c core.quotepath=off status --porcelain -uall"); now != strings.Join(left, "\n") {
		r.t.Errorf("left %s", now)
	}
	if told := toldIn(r.t, r.h, res.ThreadID); len(told) > 0 {
		r.t.Errorf("he hears of a change: %q", told)
	}
}

const chart = "\x89PNG\r\n\x1a\nmonths"

// "Draw a chart and let me see it." That is no work on the project: nothing of it is
// checked, committed or told as such, and he sees it.
func TestWhatHeOnlyWantsToSeeIsNoWorkOnTheProject(t *testing.T) {
	r := calcRig(t)
	head := r.git("rev-parse HEAD")
	res, req := r.say("用示例数据画一张每月支出的柱状图给我看看", nil)
	path := filepath.Join(justToSee(req), "每月支出.png")
	r.put(filepath.Dir(path), filepath.Base(path), chart)
	r.answers(res, "画好了：\n\n![每月支出]("+path+")")
	r.untouched(res, head, "?? draft.txt")
	r.sees(res, path, chart)

	// He asks about it in a turn that only looks, and in one that may write. It stays there.
	for _, mode := range []string{"plan", "auto"} {
		next, _ := r.say("七月为什么这么高", map[string]any{"thread_id": string(res.ThreadID), "permission_mode": mode})
		r.answers(next, "搬家")
		r.sees(res, path, chart)
	}
}

// One turn does both, and one makes a picture that belongs to the project.
func TestOnlyWhatBelongsToTheProjectIsCommitted(t *testing.T) {
	r := calcRig(t)
	both, req := r.say("加一个按月汇总的函数，再画张图给我看看效果", nil)
	r.put(r.repo, "calc.go", calc("month"))
	r.put(r.repo, "month_test.go", "package app\n\nimport \"testing\"\n\nfunc TestMonth(t *testing.T) { month() }\n")
	path := filepath.Join(justToSee(req), "效果.png")
	r.put(filepath.Dir(path), filepath.Base(path), chart)
	r.answers(both, "加好了，效果：\n\n![效果]("+path+")")
	r.comesTo(both, "刚完成", "没有推送")
	if files := r.git("-c core.quotepath=off show --name-only --format="); files != "calc.go\nmonth_test.go" {
		t.Errorf("committed %s", files)
	}
	r.sees(both, path, chart)

	its, _ := r.say("给 README 配张架构图，放到 docs", nil)
	if err := os.Mkdir(filepath.Join(r.repo, "docs"), 0o700); err != nil {
		t.Fatal(err)
	}
	r.put(r.repo, "docs/arch.png", chart)
	r.put(r.repo, "README.md", "![架构](docs/arch.png)\n")
	r.answers(its, "配好了：\n\n![架构](docs/arch.png)")
	r.comesTo(its, "刚完成", "没有推送（README.md、docs/arch.png）")
	r.sees(its, "docs/arch.png", chart)
	if left := r.git("status --porcelain -uall"); left != "?? draft.txt" {
		t.Errorf("left %s", left)
	}
}

// It is there for good, whatever becomes of the copy it was made beside. Where Alex checks
// and commits, what may be written to goes by the directory that is a copy of.
func TestWhatHeWasShownOutlivesTheCopy(t *testing.T) {
	drop := map[string]any{"force": true, "agreed": "*"}
	for name, c := range map[string]struct {
		rig    func(*testing.T) *copyRig
		what   string
		agreed map[string]any
	}{"put back": {newCopyRig, "merge", nil}, "dropped": {newCopyRig, "clean", drop}, "hosted, put back": {calcRig, "merge", nil}, "hosted, dropped": {calcRig, "clean", drop}} {
		t.Run(name, func(t *testing.T) {
			r := c.rig(t)
			res, req := r.say("加个命令，画张图给我看看", map[string]any{"write_intent": true})
			if req.CWD == r.repo {
				t.Fatal("it is in no copy")
			}
			r.put(req.CWD, "cmd.txt", "new\n")
			if justToSee(req) == req.CWD {
				t.Fatalf("it has no place for it: %s", req.LedgerBlock)
			}
			path := filepath.Join(justToSee(req), "效果.png")
			r.put(filepath.Dir(path), filepath.Base(path), chart)
			r.answers(res, "![效果]("+path+")")
			r.calls(res, http.MethodPost, c.what, c.agreed, http.StatusOK, "")
			if r.holds(req.CWD, "") || r.holds(r.repo, "效果.png") || r.holds(r.repo, "cmd.txt") != (c.what == "merge") {
				t.Errorf("in his directory: %s", r.git("status --porcelain -uall"))
			}
			r.sees(res, path, chart)
		})
	}
}

// The same from the phone, where Alex says in the chat what it committed. A page made of
// one of the project's own files is no more a part of it than a chart is.
func TestWhatIsMadeForThePhoneIsNoWorkOnTheProject(t *testing.T) {
	var repo string
	d := newPhoneDesk(t, false, func(cfg *node.DaemonConfig) {
		top, err := filepath.EvalSymlinks(t.TempDir())
		repo = filepath.Join(top, "repo")
		grant, _ := json.Marshal(protocol.WorkspaceGrant{Work: repo, Scratch: filepath.Join(top, "scratch"), Checkout: repo, Verification: "go-test", TargetBranch: "main"})
		if err = errors.Join(err, os.Mkdir(repo, 0o700), os.Mkdir(filepath.Join(top, "scratch"), 0o700), os.WriteFile(filepath.Join(cfg.NodeDir, "workspace-grant.json"), grant, 0o600)); err != nil {
			t.Fatal(err)
		}
	})
	d.work = repo
	inSettings(t, d.h, "auto")
	r := &copyRig{t: t, h: d.h, repo: repo}
	d.makes("go.mod", "module app\n\ngo 1.23\n")
	d.makes("calc.go", calc())
	d.makes("README.md", "# 账本\n")
	r.git("init -q -b main; git config user.name t; git config user.email t@t; git add .; git commit -qm app")
	id, err := d.h.store.SaveProject(t.Context(), store.Project{Name: "app", Folders: []store.ProjectFolder{{NodeID: "nod_mac", Path: repo, VCS: "git"}}})
	if err = errors.Join(err, d.h.store.SetProjectPolicy(t.Context(), id, &store.ProjectPolicy{NodeID: "nod_mac", Repository: repo, Check: "go-test", Finish: "commit", Branch: "main", Default: true})); err != nil {
		t.Fatal(err)
	}
	head := r.git("rev-parse HEAD")
	feishuOnline(t, d.h)
	at := "" // an executor is told once, and remembers
	for _, c := range []struct{ id, asks, name, holds string }{
		{"om_a", "用示例数据画一张每月支出的柱状图，发我看看", "每月支出.png", chart},
		{"om_b", "把 ledger 的 README 导成一份 html 发给我，我手机上看", "使用指南.html", "<h1>账本</h1>"},
	} {
		res := tellFeishu(t, d.h, c.id, c.asks)
		req := d.starts()
		if req.CWD != repo {
			t.Fatalf("works in %s", req.CWD)
		}
		if at == "" {
			at = justToSee(req)
		}
		path := filepath.Join(at, c.name)
		r.put(at, c.name, c.holds)
		d.answers(req.SessionID, "做好了：\n\n![给你的]("+path+")")
		waitForCondition(t, 20*time.Second, func() bool { return d.mock.mark(c.id) == "DONE" }, "the answer in Feishu")
		var files []string
		if c.holds != chart {
			files = []string{c.name}
		}
		d.gets(c.id, files...)
		r.untouched(res, head)
		up := d.mock.took()
		if len(up) == 0 || up[len(up)-1].Data != c.holds {
			t.Errorf("%s did not come", c.name)
		} else if under := d.mock.under(c.id); strings.Contains(under, "![给你的]("+up[len(up)-1].Key+")") != (c.holds == chart) || strings.Contains(under, "检查通过") {
			t.Errorf("he reads %s", under)
		}
		r.sees(res, path, c.holds)
	}
}
