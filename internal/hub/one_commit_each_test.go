package hub

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// books is the project of three conversations that all want something of calc.go. The
// first one has worked in a copy, and its work has just been put back.
func books(t *testing.T) (*copyRig, SendResult) {
	t.Helper()
	r := calcRig(t)
	res, req := r.say("加一个 del 命令", map[string]any{"write_intent": true})
	r.put(req.CWD, "calc.go", calc("del"))
	r.put(req.CWD, "del_test.go", "package app\n\nimport \"testing\"\n\nfunc TestDel(t *testing.T) { del() }\n")
	r.ends(res)
	again, _ := r.say("用例也补一个", map[string]any{"thread_id": string(res.ThreadID)})
	r.ends(again)
	r.calls(res, http.MethodPost, "merge", nil, http.StatusOK, "放回去了 2 个文件")
	all, err := r.h.store.OwnersWords(t.Context(), theOwner, map[domain.ThreadID]domain.MessageID{res.ThreadID: ""})
	if u := r.record(res).Uncommitted; err != nil || len(all) != 2 || u == nil || u.Said != all[0].ID {
		t.Fatalf("it is not known what it began with: %+v %+v %v", all, u, err)
	}
	return r, res
}

// calcRig has a project that Alex checks and commits in.
func calcRig(t *testing.T) *copyRig {
	t.Helper()
	r := newCopyRigWith(t, "go-test")
	r.put(r.repo, "go.mod", "module app\n\ngo 1.23\n")
	r.put(r.repo, "calc.go", calc())
	r.put(r.repo, "calc_test.go", "package app\n\nimport \"testing\"\n\nfunc TestList(t *testing.T) { list() }\n")
	r.git("add go.mod calc.go calc_test.go; git commit -qm app")
	const id = domain.NodeID("nod_studio")
	pid, err := r.h.store.SaveProject(t.Context(), store.Project{Name: "app", Folders: []store.ProjectFolder{{NodeID: id, Path: r.repo, VCS: "git"}}})
	if err == nil {
		err = r.h.store.SetProjectPolicy(t.Context(), pid, &store.ProjectPolicy{NodeID: id, Repository: r.repo, Check: "go-test", Finish: "commit", Branch: "main", Default: true})
	}
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// calc is that file with some more functions in it, one after another.
func calc(more ...string) string {
	text := "package app\n\nfunc list() {}\n"
	for _, name := range more {
		text += "\nfunc " + name + "() {}\n"
	}
	return text
}

// Right after he has ordered one change to be committed, two more conversations go to work
// in the same directory and in the same file, one after the other. Each commit has what
// one of them did, and nobody asks him about the others.
func TestEachCommitIsOfOneConversation(t *testing.T) {
	r, first := books(t)
	head := r.git("rev-parse HEAD")
	r.orders(first, "检查并提交")

	second, req := r.say("list 支持按月份过滤", nil)
	if req.CWD != r.repo {
		t.Fatalf("works in %s", req.CWD)
	}
	r.put(r.repo, "calc.go", calc("del", "month"))
	r.put(r.repo, "month_test.go", "package app\n\nimport \"testing\"\n\nfunc TestMonth(t *testing.T) { month() }\n")
	r.ends(second)
	third, _ := r.say("list 前面加上行号", nil)
	r.put(r.repo, "calc.go", calc("del", "month", "number"))
	r.put(r.repo, "month_test.go", "package app\n\nimport \"testing\"\n\nfunc TestMonth(t *testing.T) { month(); number() }\n")
	r.ends(third)

	for _, res := range []SendResult{first, second, third} {
		r.comesTo(res, "刚完成", "没有推送")
	}
	if log := strings.Fields(r.git("rev-list " + head + "..HEAD")); len(log) != 3 {
		t.Fatalf("%d commits: %s", len(log), r.git("log --stat --format=%s "+head+"..HEAD"))
	}
	for i, want := range []struct {
		calc  []string
		files string
	}{{[]string{"del"}, "calc.go\ndel_test.go"}, {[]string{"del", "month"}, "calc.go\nmonth_test.go"}, {[]string{"del", "month", "number"}, "calc.go\nmonth_test.go"}} {
		at := fmt.Sprintf("HEAD~%d", 2-i)
		if files := r.git("show --name-only --format= " + at); files != want.files {
			t.Errorf("commit %d has %q", i+1, files)
		}
		if text := r.git("show " + at + ":calc.go"); text != strings.TrimSpace(calc(want.calc...)) {
			t.Errorf("commit %d has the work of others in it:\n%s", i+1, text)
		}
	}
	if left := r.git("status --porcelain -uall"); left != "?? draft.txt" {
		t.Errorf("left %q", left)
	}
	for _, res := range []SendResult{second, third} {
		if told := toldIn(t, r.h, res.ThreadID); slices.ContainsFunc(told, func(s string) bool { return strings.Contains(s, "回「检查并提交」") }) {
			t.Errorf("he was asked for nothing: %q", told)
		}
	}
}

// inCommit is what a file is like in the last commit, and holds what it is like now.
func (s *site) inCommit(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.committed[name]
}

func (s *site) holds(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now[name]
}

// What he orders is what lies there when he does. The device is slow to say what that is,
// and another conversation is to go to work in the same directory meanwhile.
func TestATurnWaitsUntilTheFilesAreNoted(t *testing.T) {
	for name, tc := range map[string]struct {
		wrote bool   // he has written to the file himself before that
		never bool   // the device does not answer in time
		want  string // what is committed for him, or nothing if he is asked
	}{
		"设备慢一点":         {wrote: true, want: "本人写完了"},
		"设备一直没答":        {never: true, want: "2"},
		"设备一直没答，本人也写过了": {never: true, wrote: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, mid := underCheck(s)
			s.checks("review")
			s.settle()
			s.wants(mid, "等你", "review", "请核对")
			if tc.wrote {
				s.edit("login.go", "本人写完了")
			}
			s.checks("passed")
			pause, n := make(chan struct{}), s.mac.count(protocol.MethodDispatchCommand)
			s.mu.Lock()
			s.pause = pause
			s.mu.Unlock()
			if s.h.nodes.patience = 10 * time.Second; tc.never {
				s.h.nodes.patience = 300 * time.Millisecond
			}
			looks, said := s.looks(), make(chan int, 2)
			send := func(path string, body map[string]any) {
				said <- webCall(t, s.h, http.MethodPost, path, body, viaLocal).Code
			}
			go send("/api/v1/chat/send", map[string]any{"thread_id": tid, "prompt": "检查并提交"})
			waitForCondition(t, 10*time.Second, func() bool { return s.looks() > looks }, "the device to be asked")
			go send("/api/v1/intake/send", map[string]any{"prompt": "把登录按钮改大", "tier": "workhorse", "force_new_session": true})
			if !tc.never {
				time.Sleep(300 * time.Millisecond)
				if s.mac.count(protocol.MethodDispatchCommand) != n {
					t.Fatal("it went to work before the files were noted")
				}
				close(pause)
			}
			for range 2 {
				if code := <-said; code != 200 {
					t.Fatalf("answered %d", code)
				}
			}
			waitForCondition(t, 10*time.Second, func() bool { return s.mac.count(protocol.MethodDispatchCommand) > n }, "the second one to go to work")
			s.begin()
			turn := s.running()
			s.edit("login.go", s.holds("login.go")+"，按钮大")
			if s.mu.Lock(); tc.never {
				close(pause)
			}
			s.pause = nil
			s.mu.Unlock()
			s.ends(turn, "done")
			s.settle()
			if tc.want == "" {
				s.wants(mid, "等你", "review", "这件事改完以后，login.go（「把登录按钮改大」留下的）又被改过")
				if len(s.took) > 0 {
					t.Fatalf("committed %v", s.took)
				}
				return
			}
			s.wants(mid, "等你", "confirm", "没有推送（login.go）")
			first := domain.ComputeHash(s.control(mid).Job.ID)[:40]
			if got := s.at[first]["login.go"]; got != tc.want {
				t.Errorf("committed %q for him", got)
			}
			if got := s.inCommit("login.go"); got != s.holds("login.go") || len(s.left()) > 0 {
				t.Errorf("the second one has %q, left %v", got, s.left())
			}
		})
	}
}

// So does one that is to begin while the device is asked for another reason: because it
// has not said what a turn changed, or because he has taken back what was committed.
func TestATurnWaitsForEveryLook(t *testing.T) {
	for name, look := range map[string]func(*site, *aTurn){
		"有一轮没说改了什么": func(s *site, _ *aTurn) { s.clears() },
		"撤销了提交过的":   func(s *site, turn *aTurn) { s.undo(turn) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			s.checks("passed")
			_, _, turn := s.goal("登录页你盯到上线", "登录页上线")
			s.edit("login.go", "2")
			unsaid := name == "有一轮没说改了什么"
			s.mute, s.stuck = unsaid, unsaid
			s.ends(turn, "done")
			if left := s.left(); (len(left) > 0) != unsaid {
				t.Fatalf("left %v", left)
			}
			pause, n, looks := make(chan struct{}), s.mac.count(protocol.MethodDispatchCommand), s.looks()
			s.mu.Lock()
			s.pause = pause
			s.mu.Unlock()
			s.h.nodes.patience = 10 * time.Second
			looked, said := make(chan struct{}), make(chan int, 1)
			go func() {
				defer close(looked)
				look(s, turn)
			}()
			waitForCondition(t, 10*time.Second, func() bool { return s.looks() > looks }, "the device to be asked")
			go func() {
				said <- webCall(t, s.h, http.MethodPost, "/api/v1/intake/send", map[string]any{"prompt": "把登录按钮改大", "tier": "workhorse"}, viaLocal).Code
			}()
			time.Sleep(300 * time.Millisecond)
			if s.mac.count(protocol.MethodDispatchCommand) != n {
				t.Error("it went to work before the files were noted")
			}
			close(pause)
			<-looked
			if code := <-said; code != 200 {
				t.Fatalf("answered %d", code)
			}
			waitForCondition(t, 10*time.Second, func() bool { return s.mac.count(protocol.MethodDispatchCommand) > n }, "it to go to work")
		})
	}
}

// What is put back out of a copy is noted when nobody else has the device look there.
func TestWhatIsPutBackIsNotedInItsTurn(t *testing.T) {
	r, _ := books(t)
	res, req := r.say("再加一个 max 命令", map[string]any{"write_intent": true})
	r.put(req.CWD, "max.go", "package app\n\nfunc max() {}\n")
	r.ends(res)
	noted, done := looksAt(r.h, "nod_studio", r.repo), make(chan int, 1)
	go func() {
		done <- webCall(t, r.h, http.MethodPost, "/api/v1/sessions/"+string(res.SessionID)+"/worktree/merge", nil, nil).Code
	}()
	waitForCondition(t, 30*time.Second, func() bool { return r.holds(r.repo, "max.go") }, "it to be put back")
	select {
	case <-done:
		t.Fatalf("noted already: %+v", r.record(res).Uncommitted)
	case <-time.After(2 * time.Second):
	}
	noted()
	if code := <-done; code != 200 {
		t.Fatalf("answered %d", code)
	}
	if u := r.record(res).Uncommitted; u == nil || !slices.Equal(u.Files, []string{"max.go"}) {
		t.Fatalf("not noted: %+v", u)
	}
}

// A change is made in a file where that of another conversation is still being checked.
// Nothing is to be asked as long as that goes on, for once it is committed the rest is
// all of this one.
func TestAChangeComesAfterTheOneBeforeIt(t *testing.T) {
	const (
		asked   = "动手之前，login.go（「登录页上线」留下的）里就有没提交的改动。"
		stopped = "已停下检查，login.go 改了还没有提交。想接着做，在这里说一声。不用再改的话，回「检查并提交」。"
	)
	begin := func(t *testing.T) (s *site, first, second domain.MissionID, btid domain.ThreadID) {
		s = newSite(t)
		_, first = underCheck(s)
		btid, second, turn := s.goal("把登录按钮改大，盯到做完", "按钮改大")
		s.edit("login.go", "3")
		s.ends(turn, "done")
		s.settle()
		s.wants(first, "正在做", "checking", "正在独立检查")
		s.wants(second, "正在做", "checking", "login.go（「登录页上线」留下的）里前面的改动还在检查和提交，那边提交完就接着检查这一处。")
		if told := toldIn(t, s.h, btid); len(told) > 0 {
			t.Fatalf("he was told %q", told)
		}
		s.restart()
		s.settle()
		return s, first, second, btid
	}
	t.Run("那边通过了", func(t *testing.T) {
		s, first, second, _ := begin(t)
		s.checks("passed")
		s.settle()
		s.wants(first, "等你", "confirm", "没有推送（login.go）")
		s.wants(second, "等你", "confirm", "没有推送（login.go）")
		if got := s.at[domain.ComputeHash(s.control(first).Job.ID)[:40]]["login.go"]; got != "2" || s.inCommit("login.go") != "3" || len(s.left()) > 0 {
			t.Fatalf("committed %q, then %q, left %v", got, s.inCommit("login.go"), s.left())
		}
	})
	t.Run("那边刚提交，又开始了一条", func(t *testing.T) {
		s, first, second, _ := begin(t)
		s.checks("passed")
		waitForCondition(t, 10*time.Second, func() bool {
			s.h.pollProjectJob(t.Context(), first, s.control(first))
			return s.inCommit("login.go") == "2" && !s.control(first).Uncommitted.Open()
		}, "the first one to be committed")
		ctid, third, turn := s.goal("登录按钮再加个图标，盯到做完", "按钮加图标")
		s.edit("login.go", "4")
		s.ends(turn, "done") // nobody could look at the second one while this was at work
		s.settle()
		for i, mid := range []domain.MissionID{first, second, third} {
			s.wants(mid, "等你", "confirm", "没有推送（login.go）")
			if got := s.at[domain.ComputeHash(s.control(mid).Job.ID)[:40]]["login.go"]; got != fmt.Sprint(i+2) {
				t.Errorf("commit %d has %q", i+1, got)
			}
		}
		if told := toldIn(t, s.h, ctid); slices.ContainsFunc(told, func(s string) bool { return strings.Contains(s, "回「检查并提交」") }) {
			t.Errorf("he was asked for nothing: %q", told)
		}
	})
	t.Run("那边没通过", func(t *testing.T) {
		s, first, second, btid := begin(t)
		s.checks("review")
		s.settle()
		s.wants(first, "等你", "review", "独立检查尚未通过")
		s.wants(second, "等你", "review", asked)
		if told := toldIn(t, s.h, btid); !strings.HasPrefix(told[len(told)-1], asked) {
			t.Fatalf("he was told %q", told)
		}
	})
	t.Run("那边停下了", func(t *testing.T) {
		s, first, second, _ := begin(t)
		mustStop(t, s.h, s.control(first).Thread, stopped)
		s.settle()
		s.wants(second, "等你", "review", asked)
	})
	t.Run("他停下这一处", func(t *testing.T) {
		s, _, second, btid := begin(t)
		mustStop(t, s.h, btid, stopped)
		s.checks("passed")
		s.settle()
		s.wants(second, "等你", "review", "你停下了检查")
		if got := s.inCommit("login.go"); got != "2" {
			t.Fatalf("committed %q", got)
		}
	})
	t.Run("他自己又写了", func(t *testing.T) {
		s, first, second, _ := begin(t)
		s.edit("login.go", "本人写的")
		s.checks("passed")
		s.settle()
		if len(s.took) > 0 {
			t.Fatalf("committed %v", s.took)
		}
		s.wants(first, "等你", "review", "又被改过")
		s.wants(second, "等你", "review", "login.go")
	})
}

// He may order the first one only after another conversation has gone on in its file. What
// that did there is not part of the order either, and no longer a question afterwards.
func TestHeOrdersItAfterTheNextTurn(t *testing.T) {
	s := newSite(t)
	tid, first := underCheck(s)
	s.checks("review")
	s.settle()
	_, second, turn := s.goal("把登录按钮改大，盯到做完", "按钮改大")
	s.edit("login.go", "3")
	s.ends(turn, "done")
	s.settle()
	s.wants(second, "等你", "review", "动手之前，login.go（「登录页上线」留下的）里就有没提交的改动。")
	_, _, before, _ := s.shows(first)
	s.ends(s.turn(tid, "为什么没通过"), "done")
	s.settle()
	s.wants(first, "等你", "review", before) // he has not changed anything himself
	s.checks("passed")
	s.says(tid, "检查并提交", nil)
	s.settle()
	s.wants(first, "等你", "confirm", "没有推送（login.go）")
	s.wants(second, "等你", "confirm", "没有推送（login.go）")
	if got := s.at[domain.ComputeHash(s.control(first).Job.ID)[:40]]["login.go"]; got != "2" || s.inCommit("login.go") != "3" {
		t.Fatalf("committed %q, then %q", got, s.inCommit("login.go"))
	}
}

// Two changes in the same files wait for each other if each has written over the other.
// Then there is something to ask after all.
func TestChangesThatWaitForEachOther(t *testing.T) {
	s := newSite(t)
	atid, first := underCheck(s)
	s.checks("review")
	s.settle()
	btid, second, turn := s.goal("把登录按钮改大，盯到做完", "按钮改大")
	s.edit("login.go", "3")
	s.edit("title.go", "短")
	s.ends(turn, "done")
	turn = s.turn(atid, "标题再改短")
	s.edit("title.go", "更短")
	s.checks("passed")
	s.ends(turn, "done")
	s.settle()
	s.wants(second, "等你", "review", "login.go")
	s.wants(first, "等你", "review", "title.go")
	if len(s.took) > 0 {
		t.Fatalf("committed %v", s.took)
	}
	s.says(atid, "检查并提交", nil)
	s.settle()
	s.says(btid, "检查并提交", nil)
	s.settle()
	if left := s.left(); len(left) > 0 {
		t.Fatalf("still left %v, %v", left, slices.Sorted(maps.Keys(s.at)))
	}
}

// He takes back a turn of the change that he wants to see first. It had not touched the
// file that both have worked on, so whose part of that is whose is known as before.
func TestAnUndoDoesNotMixTwoChanges(t *testing.T) {
	s := newSite(t)
	s.understands(map[string]string{showFirst: "wait"})
	_, first := s.asksFor("登录页你收拾一下") // the check goes on
	tid := another(t, s.h, showFirst, nil).ThreadID
	s.settle()
	turn := s.running()
	s.edit("login.go", "3")
	s.ends(turn, "done")
	s.settle()
	turn = s.turn(tid, "标题也改短")
	s.edit("title.go", "短")
	s.ends(turn, "done")
	s.settle()
	s.undo(turn)
	s.settle()
	s.checks("passed")
	s.settle()
	if s.begins() == 0 {
		t.Fatal("the first one is not committed")
	}
	if got := s.inCommit("login.go"); got == "3" {
		t.Fatal("what he wants to see first went along with the other one")
	}
	if _, phase, detail, _ := s.shows(first); phase == "review" {
		t.Fatalf("%s %s", phase, detail)
	}
}
