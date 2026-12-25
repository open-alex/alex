package hub

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

const (
	keptWhy = "检查通过了，你说过先别提交，等你看。"
	lostWhy = "检查通过了，但没能弄清你是不是要先看一眼，所以还没有提交。"
)

// understands stands in for a model that knows what some sentences come to. Where there
// are several, the last one he said counts. It gives back every question.
func (s *site) understands(verdicts map[string]string) (asked func() []string) {
	var got []string
	s.mu.Lock()
	defer s.mu.Unlock()
	s.small = func(prompt string) string {
		if !strings.Contains(prompt, "messages_in_order") {
			return ""
		}
		got = append(got, prompt)
		return `{"choice":"` + lastOf(prompt, verdicts) + `","sure":0.95}`
	}
	return func() []string {
		s.mu.Lock()
		defer s.mu.Unlock()
		return slices.Clone(got)
	}
}

func lastOf(prompt string, verdicts map[string]string) string {
	verdict, at := "commit", -1
	for sentence, v := range verdicts {
		if i := strings.LastIndex(prompt, sentence); i > at {
			verdict, at = v, i
		}
	}
	return verdict
}

// asksFor is the owner having something small done, whose turn ends well. It leaves the
// check to come.
func (s *site) asksFor(text string) (domain.ThreadID, domain.MissionID) {
	s.t.Helper()
	tid := atHome(s.t, s.h, text, nil).ThreadID
	s.settle()
	turn := s.running()
	if turn == nil {
		s.t.Fatalf("%q reached nobody", text)
	}
	s.edit("login.go", "2")
	s.ends(turn, "done")
	s.settle()
	return tid, s.about(tid)
}

func (s *site) about(tid domain.ThreadID) domain.MissionID {
	s.t.Helper()
	th, err := s.h.store.GetThread(s.t.Context(), tid)
	if err != nil {
		s.t.Fatal(err)
	}
	return th.MissionID
}

// begins counts the commits that a device was told to make.
func (s *site) begins() (n int) {
	s.mac.mu.Lock()
	defer s.mac.mu.Unlock()
	for _, m := range s.mac.got {
		if m.Method == protocol.MethodProjectJob && strings.Contains(string(m.Params), `"step":"integrate"`) {
			n++
		}
	}
	return n
}

const (
	showFirst = "按钮改大一点，先别提交，我要看看"
	seenIt    = "看过了，可以"
)

// What he has said about it counts right before the commit, not what the check says.
func TestAChangeWaitsWhenHeWantsToSeeItFirst(t *testing.T) {
	kept := func(t *testing.T) (*site, domain.ThreadID, domain.MissionID, func() []string) {
		s := newSite(t)
		asked := s.understands(map[string]string{showFirst: "wait", seenIt: "commit", "先放着": "wait"})
		s.checks("passed")
		tid, mid := s.asksFor(showFirst)
		it := s.wants(mid, "等你", "review", keptWhy)
		if it.Recheck != "检查并提交" || !slices.Equal(it.Files, []string{"login.go"}) || s.begins() != 0 {
			t.Fatalf("%+v，让设备提交了 %d 次", it, s.begins())
		}
		return s, tid, mid, asked
	}
	t.Run("一直等着", func(t *testing.T) {
		s, tid, mid, asked := kept(t)
		if told := toldIn(t, s.h, tid); told[len(told)-1] != keptWhy+"想接着做，在这里说一声。不用再改的话，回「检查并提交」。" {
			t.Fatalf("%q", told)
		}
		for range 3 {
			s.later(2 * time.Hour)
			s.restart()
			s.settle()
		}
		s.wants(mid, "等你", "review", keptWhy)
		if n := len(asked()); n != 1 || s.begins() != 0 {
			t.Fatalf("同样的话问了 %d 次，让设备提交了 %d 次", n, s.begins())
		}
		if ask := asked()[0]; !strings.Contains(ask, showFirst) || !strings.Contains(ask, "login.go") {
			t.Fatal(ask)
		}
	})
	for name, press := range map[string]func(s *site, tid domain.ThreadID, mid domain.MissionID){
		"按了按钮": func(s *site, _ domain.ThreadID, mid domain.MissionID) {
			if code, body := s.replies(mid, "检查并提交"); code != 200 {
				t.Fatalf("%d %s", code, body)
			}
		},
		"打了那句话": func(s *site, tid domain.ThreadID, _ domain.MissionID) { s.says(tid, "检查并提交。", nil) },
		"执行器听懂了，替他点的": func(s *site, tid domain.ThreadID, _ domain.MissionID) { // the words are not read a second time
			turn := s.turn(tid, "先放着的那个，就这样交吧")
			asks(t, s.h, turn.cmd, map[string]any{"action": "check"})
			s.ends(turn, "done")
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, tid, mid, asked := kept(t)
			checks := len(s.jobs)
			press(s, tid, mid)
			s.settle()
			s.wants(mid, "刚完成", "done", "已提交到 mac 的 main")
			if n := len(asked()); n != 1 {
				t.Errorf("明说了提交，还问了 %d 次", n-1)
			}
			if len(s.jobs) != checks+1 { // the commit, and no second check of the same files
				t.Errorf("%v", slices.Collect(maps.Keys(s.jobs)))
			}
			if told := toldIn(t, s.h, tid); !slices.ContainsFunc(told, func(line string) bool { return strings.Contains(line, "已提交到 mac 的 main") }) {
				t.Errorf("%q", told)
			}
		})
	}
	t.Run("后来自己说可以了", func(t *testing.T) {
		s, tid, mid, asked := kept(t)
		s.ends(s.turn(tid, seenIt), "done")
		s.settle()
		s.wants(mid, "刚完成", "done", "已提交到 mac 的 main")
		if last := asked()[1]; !strings.Contains(last, showFirst) || strings.Index(last, seenIt) < strings.Index(last, showFirst) {
			t.Fatalf("要按先后给它看全：%s", last)
		}
	})
	t.Run("问了别的，还是等着", func(t *testing.T) {
		s, tid, mid, asked := kept(t)
		s.ends(s.turn(tid, "现在多大了"), "done")
		s.settle()
		s.settle()
		s.wants(mid, "等你", "review", keptWhy)
		if n := len(asked()); n != 2 {
			t.Fatalf("问了 %d 次", n)
		}
	})
	t.Run("又改了一处，还是等着", func(t *testing.T) {
		s, tid, mid, _ := kept(t)
		turn := s.turn(tid, "颜色也换一下")
		s.edit("title.go", "2")
		s.ends(turn, "done")
		s.settle()
		if it := s.wants(mid, "等你", "review", keptWhy); !slices.Equal(it.Files, []string{"login.go", "title.go"}) || s.begins() != 0 {
			t.Fatalf("%+v", it)
		}
	})
	t.Run("等的时候他自己又改了", func(t *testing.T) { // that is what he has seen, so it is checked first
		s, tid, mid, _ := kept(t)
		s.edit("login.go", "他改的")
		s.says(tid, "检查并提交", nil)
		s.settle()
		s.wants(mid, "刚完成", "done", "已提交到 mac 的 main")
		if s.committed["login.go"] != "他改的" {
			t.Fatalf("%v", s.committed)
		}
	})
	t.Run("提交以后又改一处，之前的话不再算", func(t *testing.T) {
		s, tid, _, asked := kept(t)
		s.says(tid, "检查并提交", nil)
		s.settle()
		turn := s.turn(tid, "颜色也换一下")
		s.edit("title.go", "2")
		s.ends(turn, "done")
		s.settle()
		if left := s.left(); len(left) > 0 || strings.Contains(asked()[1], showFirst) {
			t.Fatalf("没提交的 %v：%s", left, asked()[1])
		}
	})
}

// He says it while the check still runs, or while the commit waits for the turn that
// his words began.
func TestHeSaysSoWhileItIsChecked(t *testing.T) {
	s := newSite(t)
	s.understands(map[string]string{"先放着": "wait"})
	tid, mid := s.asksFor("按钮改大一点")
	s.wants(mid, "正在做", "checking", "正在独立检查")
	turn := s.turn(tid, "先放着，我晚点看")
	s.checks("passed")
	s.settle()
	s.ends(turn, "done")
	s.settle()
	s.wants(mid, "等你", "review", keptWhy)
	if s.begins() != 0 {
		t.Fatal("已经让设备提交了")
	}
}

// Nor is a commit begun on an answer that is about less than he has said by then.
func TestHeSaysSoWhileTheModelIsAsked(t *testing.T) {
	s := newSite(t)
	s.understands(map[string]string{"先放着": "wait"})
	tid, mid := s.asksFor("按钮改大一点")
	s.mu.Lock()
	judge, asked := s.small, 0
	s.small = func(prompt string) string {
		answer := judge(prompt)
		if answer != "" {
			if asked++; asked == 1 {
				if _, err := s.h.store.AppendMessage(t.Context(), domain.Message{ThreadID: tid, SenderType: "user", Content: "先放着，我晚点看"}); err != nil {
					t.Error(err)
				}
			}
		}
		return answer
	}
	s.mu.Unlock()
	s.checks("passed")
	s.settle()
	s.wants(mid, "等你", "review", keptWhy)
	if asked != 2 || s.begins() != 0 {
		t.Fatalf("问了 %d 次，让设备提交了 %d 次", asked, s.begins())
	}
}

// Whoever is asked: the classifier, and if it has no answer, who names conversations.
// Without an answer nothing is committed. Without anybody to ask, it goes as before.
func TestWhoJudgesWhetherItMayBeCommitted(t *testing.T) {
	type world struct {
		classifier string // off, up or down
		executor   string // wait, commit, fails or none
	}
	for at, want := range map[world]string{
		{"up", "commit"}:   keptWhy, // the executor is not asked
		{"down", "wait"}:   keptWhy,
		{"down", "commit"}: "",
		{"down", "fails"}:  lostWhy,
		{"down", "none"}:   lostWhy,
		{"off", "wait"}:    keptWhy,
		{"off", "fails"}:   lostWhy,
		{"off", "none"}:    "",
	} {
		t.Run(at.classifier+"/"+at.executor, func(t *testing.T) {
			s := newSite(t)
			d := newDecider(t)
			if at.classifier != "off" {
				d = sorted(t, s.h)
			}
			d.mu.Lock()
			d.where, d.sure, d.down = map[string]string{showFirst: "yes: in some message"}, .6, at.classifier == "down"
			d.mu.Unlock()
			asked := s.understands(map[string]string{showFirst: at.executor})
			if at.executor == "none" {
				if _, err := s.h.UpdateModelTier(t.Context(), "fast", domain.ModelTier{Candidates: []domain.ModelCandidate{{Harness: domain.HarnessPi}}}); err != nil {
					t.Fatal(err)
				}
			}
			s.checks("passed")
			tid, mid := s.asksFor(showFirst)
			if want == "" {
				s.wants(mid, "刚完成", "done", "已提交到 mac 的 main")
			} else {
				s.wants(mid, "等你", "review", want)
			}
			if n := len(asked()); (n == 0) != (at.classifier == "up" || at.executor == "none") {
				t.Errorf("问了执行器 %d 次", n)
			}
			if want == lostWhy { // the button is the way on
				s.says(tid, "检查并提交", nil)
				s.settle()
				s.wants(mid, "刚完成", "done", "已提交到 mac 的 main")
			}
		})
	}
}

// Only what he himself said counts, and a stop finds a change that is about to be
// committed as long as nobody has begun to.
func TestWhoseWordsKeepAChangeBack(t *testing.T) {
	s := newSite(t)
	asked := s.understands(map[string]string{"先别提交": "wait"})
	tid, mid := s.asksFor("按钮改大一点")
	m, err := s.h.store.AppendMessage(t.Context(), domain.Message{ThreadID: tid, SenderType: "user", Content: "先别提交"})
	if err == nil {
		err = s.h.store.MarkSaidBy(t.Context(), m.ID, "feishu")
	}
	if err != nil {
		t.Fatal(err)
	}
	s.checks("passed")
	s.settle()
	s.wants(mid, "刚完成", "done", "已提交到 mac 的 main")
	if strings.Contains(asked()[0], "先别提交") {
		t.Fatal(asked()[0])
	}
}

func TestAnOrderIsRecognised(t *testing.T) {
	for text, want := range map[string]bool{"检查并提交": true, " 检查并提交。": true, "重新检查！": true, "检查并提交一下": false, "先别检查并提交": false} {
		if ordersCheck(text) != want {
			t.Errorf("%q", text)
		}
	}
	u := &store.Uncommitted{}
	if words, err := saidOfCommit(t.Context(), newTestHub(t), u); err != nil || len(words) > 0 {
		t.Errorf("%v %v", words, err)
	}
}

// Whoever does the work says nothing about the commit. It once answered "looked at it, no
// problem" with "it waits for you to say that it may be committed", and seconds later Alex
// committed it. Where nothing is committed there is nothing to say of it either.
func TestWhoeverWorksDoesNotSpeakOfTheCommit(t *testing.T) {
	const rule = "收尾时不要谈提交：不说还没有提交、在等谁检查或确认，也不说会不会提交。"
	for finish, want := range map[string]bool{"commit": true, "verify": false} {
		s := newSite(t)
		all, err := s.h.store.HostedProjects(t.Context())
		if err != nil || len(all) != 1 {
			t.Fatal(all, err)
		}
		policy := all[0].ProjectPolicy
		policy.Finish = finish
		if err = s.h.store.SetProjectPolicy(t.Context(), all[0].ID, &policy); err != nil {
			t.Fatal(err)
		}
		_, _, turn := s.goal("登录页你盯到上线", "登录页上线")
		if text := turn.cmd.LedgerBlock; !strings.Contains(text, "本项目由 Alex 托管") || strings.Contains(text, rule) != want {
			t.Errorf("%s: %s", finish, text)
		}
	}
}
