package hub

import (
	"cmp"
	"encoding/json"
	"fmt"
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
		if !strings.Contains(prompt, "messages_in_order") || strings.Contains(prompt, "unfinished_requests") {
			return ""
		}
		got = append(got, prompt)
		// Only the owner's lines are evidence. The question and the
		// assistant's examples can themselves say to defer a commit.
		_, sheet, ok := strings.Cut(prompt, "材料：\n")
		var material struct {
			Messages []struct{ User string } `json:"messages_in_order"`
		}
		if !ok || json.NewDecoder(strings.NewReader(sheet)).Decode(&material) != nil || len(material.Messages) == 0 {
			return "fails"
		}
		var user []string
		for _, m := range material.Messages {
			user = append(user, m.User)
		}
		verdict := lastOf(strings.Join(user, "\n"), verdicts)
		switch {
		case verdict == "breaks" || verdict == "takes too long":
			return verdict
		case strings.Contains(prompt, "state_of_the_change"): // the question is whether he lets it go
			verdict = map[string]string{"commit": "approved", "fails": "fails"}[verdict]
			verdict = cmp.Or(verdict, "not_yet")
		case verdict == "": // of what he said, nothing is known to be about that
			verdict = "commit"
		}
		return `{"choice":"` + verdict + `","sure":0.95}`
	}
	return func() []string {
		s.mu.Lock()
		defer s.mu.Unlock()
		return slices.Clone(got)
	}
}

func lastOf(prompt string, verdicts map[string]string) string {
	verdict, at := "", -1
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

// It asks for the check before it has ended, which is too early. It hears what comes
// next, or it tells the owner that no change was found right above the commit.
func TestWhatATurnHasJustChangedIsNotSaidToBeMissing(t *testing.T) {
	s := newSite(t)
	s.understands(map[string]string{"加一行用法，做完检查并提交": "commit"})
	s.checks("passed")
	tid := atHome(t, s.h, "加一行用法，做完检查并提交", nil).ThreadID
	s.settle()
	turn := s.running()
	s.edit("login.go", "2")
	if _, refused := calls(t, s.h, turn.cmd, ownerRequestTool, map[string]any{"action": "check"}); !strings.Contains(refused, "这一轮刚改的，等你答完 Alex 会自己检查") {
		t.Fatal(refused)
	}
	s.ends(turn, "done")
	s.settle()
	s.wants(s.about(tid), "刚完成", "done", "已提交到 mac 的 main")
}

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
		if last := asked()[1]; strings.Contains(last, showFirst) || !strings.Contains(last, "state_of_the_change") {
			t.Fatalf("只该问他后来这句是不是说可以了，也要告诉它在等什么：%s", last)
		}
		turn := s.turn(tid, "颜色也换一下") // and it stays let go
		s.edit("title.go", "2")
		s.ends(turn, "done")
		s.settle()
		if left := s.left(); len(left) > 0 || len(asked()) != 3 || strings.Contains(asked()[2], showFirst) {
			t.Fatalf("没提交的 %v，问了 %d 次", left, len(asked()))
		}
	})
	t.Run("问了别的，还是等着，也告诉他", func(t *testing.T) {
		s, tid, mid, asked := kept(t)
		before := len(toldIn(t, s.h, tid))
		s.ends(s.turn(tid, "现在多大了"), "done")
		s.settle()
		s.settle()
		s.wants(mid, "等你", "review", keptWhy)
		if n, told := len(asked()), toldIn(t, s.h, tid)[before:]; n != 2 || !slices.Equal(told, []string{"还没提交。要提交，回「检查并提交」。"}) {
			t.Fatalf("问了 %d 次，说了 %q", n, told)
		}
	})
	t.Run("说可以的时候问不到模型，也告诉他", func(t *testing.T) {
		for _, how := range []string{"fails", "breaks", "takes too long"} {
			s, tid, mid, _ := kept(t)
			s.understands(map[string]string{showFirst: "wait", seenIt: how})
			before := len(toldIn(t, s.h, tid))
			s.ends(s.turn(tid, seenIt), "done")
			s.settle()
			s.wants(mid, "等你", "review", keptWhy)
			if told := toldIn(t, s.h, tid)[before:]; !slices.Equal(told, []string{"没能弄清你是不是说可以提交了，所以还没提交。要提交，回「检查并提交」。"}) || s.begins() != 0 {
				t.Errorf("%s：%q", how, told)
			}
		}
	})
	t.Run("说没问题，同一句里又要改一处，改完一起提交", func(t *testing.T) {
		const next = "没问题，下一个把页脚也改了"
		s, tid, mid, _ := kept(t)
		asked := s.understands(map[string]string{showFirst: "wait", next: "commit"})
		turn := s.turn(tid, next)
		s.edit("title.go", "2")
		s.ends(turn, "done")
		s.settle()
		s.wants(mid, "刚完成", "done", "已提交到 mac 的 main")
		if left := s.left(); len(left) > 0 || len(asked()) != 1 || strings.Contains(asked()[0], showFirst) {
			t.Fatalf("没提交的 %v：%q", left, asked())
		}
	})
	t.Run("目标改了以后再说可以", func(t *testing.T) {
		s := newSite(t)
		s.understands(map[string]string{showFirst: "wait", seenIt: "commit"})
		s.checks("passed")
		tid, mid, turn := s.goal(showFirst, "登录页上线")
		s.edit("login.go", "2")
		s.ends(turn, "done")
		s.settle()
		s.wants(mid, "等你", "review", keptWhy)
		s.revises(mid, "登录页和首页上线")
		s.ends(s.turn(tid, seenIt), "done")
		s.settle()
		if s.begins() != 1 || len(s.left()) > 0 {
			t.Fatalf("让设备提交了 %d 次，没提交的 %v", s.begins(), s.left())
		}
	})
	t.Run("说重新检查只是再查一遍", func(t *testing.T) {
		s, tid, mid, asked := kept(t)
		checks := len(s.jobs)
		if res, _ := s.says(tid, "重新检查", nil); res.StatusText != "好，再查一遍。" {
			t.Fatalf("%q", res.StatusText)
		}
		s.settle()
		s.wants(mid, "等你", "review", keptWhy)
		if s.begins() != 0 || len(s.jobs) != checks+1 || len(asked()) != 1 {
			t.Fatalf("让设备提交了 %d 次，查了 %d 次，问了 %d 次", s.begins(), len(s.jobs)-checks, len(asked())-1)
		}
		s.ends(s.turn(tid, seenIt), "done")
		s.settle()
		s.wants(mid, "刚完成", "done", "已提交到 mac 的 main")
	})
	t.Run("让执行器再查一遍也一样", func(t *testing.T) {
		s, tid, mid, _ := kept(t)
		turn := s.turn(tid, "再查一遍看看")
		if out := asks(t, s.h, turn.cmd, map[string]any{"action": "recheck"}); out["receipt"] != "好，再查一遍。" {
			t.Fatalf("%v", out)
		}
		s.ends(turn, "done")
		s.settle()
		s.wants(mid, "等你", "review", keptWhy)
		if s.begins() != 0 {
			t.Fatalf("让设备提交了 %d 次", s.begins())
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

// He has looked and is fine with it before the check is over. The judge answers as the
// local model does: asked whether he wants it held it goes by his first sentence, asked
// whether he has let it go it understands the second one.
func TestHeIsFineWithItBeforeTheCheckEnds(t *testing.T) {
	for later, want := range map[string]int{"没问题": 1, "标题也改短": 0} {
		t.Run(later, func(t *testing.T) {
			s := newSite(t)
			s.mu.Lock()
			s.small = func(prompt string) string {
				switch {
				case !strings.Contains(prompt, "messages_in_order"):
					return ""
				case strings.Contains(prompt, "state_of_the_change") && strings.Contains(prompt, "没问题"):
					return `{"choice":"approved","sure":0.98}`
				case strings.Contains(prompt, "state_of_the_change"):
					return `{"choice":"not_yet","sure":0.98}`
				}
				return `{"choice":"wait","sure":0.98}`
			}
			s.mu.Unlock()
			tid, _ := s.asksFor(showFirst) // the check goes on
			s.ends(s.turn(tid, later), "done")
			s.checks("passed")
			s.settle()
			if got := s.begins(); got != want {
				t.Fatalf("committed %d times, and says %q", got, toldIn(t, s.h, tid))
			}
		})
	}
}

// Nor is a commit begun on an answer that is about less than he has said by then.
func TestHeSaysSoWhileTheModelIsAsked(t *testing.T) {
	for verdict, why := range map[string]string{"wait": keptWhy, "breaks": lostWhy} {
		t.Run(verdict, func(t *testing.T) {
			s := newSite(t)
			s.understands(map[string]string{"先放着": verdict})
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
			s.wants(mid, "等你", "review", why)
			times := map[string]int{"wait": 3, "breaks": 2}[verdict] // kept back, and more was said: did he let it go?
			if asked != times || s.begins() != 0 {
				t.Fatalf("问了 %d 次，让设备提交了 %d 次", asked, s.begins())
			}
		})
	}
}

// Whoever is asked: the classifier, and if it has no answer, who names conversations.
// Without an answer nothing is committed. Without anybody to ask, it goes as before.
func TestWhoJudgesWhetherItMayBeCommitted(t *testing.T) {
	type world struct {
		classifier string // off, up, unsure or down
		executor   string // wait, commit, fails or none
	}
	for at, want := range map[world]string{
		{"up", "commit"}:          keptWhy, // the executor is not asked
		{"unsure", "commit"}:      lostWhy, // and nobody says of him what may not be so
		{"down", "wait"}:          keptWhy,
		{"down", "commit"}:        "",
		{"down", "fails"}:         lostWhy,
		{"down", "none"}:          lostWhy,
		{"off", "wait"}:           keptWhy,
		{"off", "fails"}:          lostWhy,
		{"off", "breaks"}:         lostWhy,
		{"off", "takes too long"}: lostWhy,
		{"off", "away"}:           lostWhy, // it sleeps, and may be asked another time
		{"off", "none"}:           "",
	} {
		t.Run(at.classifier+"/"+at.executor, func(t *testing.T) {
			s := newSite(t)
			d := newDecider(t)
			if at.classifier != "off" {
				d = sorted(t, s.h)
			}
			d.mu.Lock()
			d.where, d.sure, d.down = map[string]string{showFirst: "yes: in the user's own words"}, .95, at.classifier == "down"
			if at.classifier == "unsure" {
				d.sure = .6
			}
			d.mu.Unlock()
			asked := s.understands(map[string]string{showFirst: at.executor})
			names := domain.ModelCandidate{Harness: domain.HarnessPi}
			if at.executor == "away" {
				far := newStopDevice(t, s.h, "macbook-pro")
				names = domain.ModelCandidate{Harness: domain.HarnessCC, AllowedNodeIDs: []domain.NodeID{far.id}}
				far.drop()
				waitForCondition(t, 5*time.Second, func() bool { return !s.h.nodes.IsOnline(far.id) }, "the other device to be gone")
			}
			nobody := at.executor == "none" || at.executor == "away"
			if nobody {
				if _, err := s.h.UpdateModelTier(t.Context(), "fast", domain.ModelTier{Candidates: []domain.ModelCandidate{names}}); err != nil {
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
			if n := len(asked()); (n == 0) != (at.classifier == "up" || at.classifier == "unsure" || nobody) {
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
	if ordersCommit("重新检查") || !ordersCommit("检查并提交。") {
		t.Error("重新检查不是说可以提交")
	}
	if words, _, err := saidOfCommit(t.Context(), newTestHub(t), &store.Uncommitted{}); err != nil || len(words) > 0 {
		t.Errorf("%v %v", words, err)
	}
}

// He need not say it in the sentence that a turn carries out. All counts that he has
// said since the last change from there was committed.
func TestWhatHeSaidBeforeTheChangeCounts(t *testing.T) {
	hold := func(t *testing.T, s *site, tid domain.ThreadID) {
		t.Helper()
		s.settle()
		s.wants(s.about(tid), "等你", "review", keptWhy)
		if s.begins() != 0 {
			t.Fatalf("让设备提交了 %d 次", s.begins())
		}
	}
	fresh := func(t *testing.T) *site {
		s := newSite(t)
		s.understands(map[string]string{showFirst: "wait"})
		s.checks("passed")
		return s
	}
	t.Run("连着打的两句分轮执行", func(t *testing.T) {
		s := fresh(t)
		tid := atHome(t, s.h, "登录页现在有哪些按钮", nil).ThreadID
		s.settle()
		first := s.running()
		s.says(tid, showFirst, nil)
		s.says(tid, "颜色也换成绿的", nil)
		s.ends(first, "done")
		turn := s.running()
		if turn == nil || turn.cmd.UserPrompt != showFirst {
			t.Fatalf("第一句有误：%+v", turn)
		}
		s.ends(turn, "done")
		if turn = s.running(); turn == nil || turn.cmd.UserPrompt != "颜色也换成绿的" {
			t.Fatalf("第二句有误：%+v", turn)
		}
		s.edit("login.go", "2")
		s.ends(turn, "done")
		hold(t, s, tid)
	})
	t.Run("反问以后他再答", func(t *testing.T) {
		s := fresh(t)
		tid := atHome(t, s.h, showFirst, nil).ThreadID
		s.settle()
		s.ends(s.running(), "done") // it only asks how much
		turn := s.turn(tid, "大一倍")
		s.edit("login.go", "2")
		s.ends(turn, "done")
		hold(t, s, tid)
	})
	t.Run("换到有仓库的设备接着做", func(t *testing.T) {
		s := fresh(t)
		far := newStopDevice(t, s.h, "macbook-pro", func(d *stopDevice, _ *domain.Node) {
			d.dirs, d.version = []string{"/work/far"}, "test"
			d.answer = func(m protocol.WireMessage) any { // either of them may be asked what he meant
				if m.Method == protocol.MethodAskOnce {
					return s.answer(m)
				}
				return nil
			}
		})
		onRecord(t, s.h, map[*stopDevice][]protocol.RepositoryIdentity{s.mac: {checkout(hostedRepo, "")}, far: {checkout("/work/far", "")}})
		if w := webCall(t, s.h, "POST", "/api/v1/chat/send", map[string]any{"prompt": showFirst, "harness": "cc", "node": "macbook-pro"}, viaLocal); w.Code != 200 {
			t.Fatal(w.Body)
		}
		first := far.dispatched(1)
		if to := goesTo(t, s.h, first, "repo"); to != "mac" {
			t.Fatal(to)
		}
		far.answers(first, "换到 mac 上接着做。")
		s.settle()
		turn := s.running()
		if turn == nil || turn.cmd.ObserveRepo != hostedRepo {
			t.Fatalf("%+v", turn)
		}
		s.edit("login.go", "2")
		s.ends(turn, "done")
		hold(t, s, first.ThreadID)
	})
	t.Run("改回原样了，换个做法再改", func(t *testing.T) {
		s := fresh(t)
		tid, _ := s.asksFor(showFirst)
		hold(t, s, tid)
		turn := s.turn(tid, "不要这样改，先改回去")
		s.edit("login.go", "1")
		s.ends(turn, "done")
		turn = s.turn(tid, "改成把字号调大")
		s.edit("title.go", "2")
		s.ends(turn, "done")
		hold(t, s, tid)
	})
	t.Run("同一个目标的另一条对话", func(t *testing.T) {
		s := fresh(t)
		one, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
		first, err := s.h.store.GetThread(t.Context(), one)
		if err != nil {
			t.Fatal(err)
		}
		other, err := s.h.store.CreateThread(t.Context(), domain.Thread{ChatID: first.ChatID, AgentID: first.AgentID, PersonaID: first.PersonaID, MissionID: mid, Title: "标题"}, store.ByOwner)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.h.store.AppendMessage(t.Context(), domain.Message{ThreadID: other.ID, ChatID: other.ChatID, SenderType: "user", Content: showFirst}); err != nil {
			t.Fatal(err)
		}
		s.checks("") // it runs on until the other one has changed something too
		s.says(one, "按钮改大一点", nil)
		s.edit("login.go", "2")
		s.ends(turn, "done")
		if next := s.running(); next != nil {
			s.ends(next, "done")
		}
		u := s.control(mid).Uncommitted
		words := func() (out []string) {
			all, _, err := saidOfCommit(t.Context(), s.h, u)
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range all {
				out = append(out, w.Text)
			}
			return out
		}
		if got := words(); slices.Contains(got, showFirst) || !slices.Contains(got, "登录页你盯到上线") {
			t.Fatalf("那条对话还没改过什么：%q", got)
		}
		u.Threads = append(u.Threads, other.ID) // now it has
		saidFirst(t.Context(), s.h, u, "", "", domain.Session{ThreadID: other.ID})
		if got := words(); !slices.Contains(got, showFirst) {
			t.Fatalf("它先说的话也算：%q", got)
		}
	})
	t.Run("很久以前的不读，动手以后的都读", func(t *testing.T) {
		s := fresh(t)
		tid := atHome(t, s.h, "登录页现在有哪些按钮", nil).ThreadID
		s.settle()
		s.ends(s.running(), "done")
		chat := func(text string, n int) {
			for i := range n {
				if _, err := s.h.store.AppendMessage(t.Context(), domain.Message{ThreadID: tid, SenderType: "user", Content: fmt.Sprintf("%s %d", text, i)}); err != nil {
					t.Fatal(err)
				}
			}
		}
		chat("说点别的", wordsBefore)
		u := &store.Uncommitted{Threads: []domain.ThreadID{tid}}
		saidFirst(t.Context(), s.h, u, "", "", domain.Session{ThreadID: tid})
		read := func() (n int, lost bool) {
			words, _, err := saidOfCommit(t.Context(), s.h, u)
			if err != nil {
				t.Fatal(err)
			}
			return len(words), readWords(t.Context(), s.h, nil, words, false).lost
		}
		if n, lost := read(); n != wordsBefore || lost {
			t.Fatalf("读了 %d 句，%v", n, lost)
		}
		chat("又说一句", wordsBefore)
		if n, lost := read(); n != wordsAtOnce || lost {
			t.Fatalf("动手以后说的也要读：%d 句，%v", n, lost)
		}
		chat("再说一句", 1)
		if _, lost := read(); !lost {
			t.Fatal("太多了，读不全，不能当没说过")
		}
	})
}

// "重新检查" is what the page offers after a failed check, and that says nothing of a
// commit either.
func TestCheckingAgainDoesNotCommitWhatHeWantsToSee(t *testing.T) {
	s := newSite(t)
	s.understands(map[string]string{showFirst: "wait"})
	s.checks("failed")
	tid, mid := s.asksFor(showFirst)
	for range 3 { // the repairs change nothing
		if turn := s.running(); turn != nil {
			s.ends(turn, "done")
		}
		s.settle()
	}
	if _, _, _, it := s.shows(mid); it.Recheck != "重新检查" {
		t.Fatalf("%+v", it)
	}
	s.checks("passed")
	if code, body := s.replies(mid, "重新检查"); code != 200 || !strings.Contains(body, "好，再查一遍。") {
		t.Fatalf("%d %s", code, body)
	}
	s.settle()
	s.wants(mid, "等你", "review", keptWhy)
	if s.begins() != 0 {
		t.Fatal("已经让设备提交了")
	}
	s.says(tid, "检查并提交", nil)
	s.settle()
	s.wants(mid, "刚完成", "done", "已提交到 mac 的 main")

	// Nor does it agree to what he was asked about.
	s = newSite(t)
	s.checks("passed")
	s.edit("login.go", "他先写的")
	tid = atHome(t, s.h, "按钮改大一点", nil).ThreadID
	s.settle()
	turn := s.running()
	s.edit("login.go", "他先写的，又改大了")
	s.ends(turn, "done")
	s.settle()
	mid = s.about(tid)
	_, _, why, it := s.shows(mid)
	if it.Recheck != "检查并提交" || !strings.Contains(why, "动手之前，login.go 里就有没提交的改动。") {
		t.Fatalf("%s %+v", why, it)
	}
	s.says(tid, "重新检查", nil)
	s.settle()
	if _, _, again, _ := s.shows(mid); again != why || s.begins() != 0 {
		t.Fatalf("%s，让设备提交了 %d 次", again, s.begins())
	}
}

// A long message is read from both ends. If that leaves something out, it is not taken
// for having said nothing.
func TestALongMessageIsNotTakenForLess(t *testing.T) {
	const line = "login.go:42: runtime error: invalid memory address or nil pointer dereference\n"
	key := "sk-" + "ant-" + strings.Repeat("Ab3dE6gH", 6)
	for name, c := range map[string]struct{ text, why string }{
		"中间那句":      {"登录页按下面这些改。" + strings.Repeat("一、按钮高度和首页的保持一致，左右留白也要对齐，窄屏上不能换行。", 8) + showFirst + strings.Repeat("二、错误提示放在输入框下面，颜色沿用现在的变量，不要新加颜色。", 8), keptWhy},
		"贴完日志以后那句":  {"登录页报这个错，修一下：\n" + strings.Repeat(line, 60) + showFirst, keptWhy},
		"省掉的那段里":    {"登录页报这个错，修一下：\n" + strings.Repeat(line, 30) + showFirst + strings.Repeat(line, 30), lostWhy},
		"没说过，可是没读全": {"登录页报这个错，修一下：\n" + strings.Repeat(line, 60), lostWhy},
		"断在密钥中间":    {strings.Repeat("字", wordEnd-10) + " " + key + " " + strings.Repeat("字", wordEnd+100) + showFirst, keptWhy},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			asked := s.understands(map[string]string{showFirst: "wait"})
			s.checks("passed")
			tid, mid := s.asksFor(c.text)
			s.wants(mid, "等你", "review", c.why)
			if s.begins() != 0 || strings.Contains(strings.Join(asked(), ""), key[:9]) {
				t.Fatalf("让设备提交了 %d 次：%q", s.begins(), asked())
			}
			s.says(tid, "检查并提交", nil)
			s.settle()
			s.wants(mid, "刚完成", "done", "已提交到 mac 的 main")
		})
	}
}

// Two changes from one conversation: what he orders for one of them says nothing of the
// other.
func TestAnOrderIsForOneChange(t *testing.T) {
	h := newTestHub(t)
	th, err := h.store.CreateThread(t.Context(), domain.Thread{ID: "thr_two"}, store.ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	said := func(text string) {
		if _, err := h.store.AppendMessage(t.Context(), domain.Message{ThreadID: th.ID, SenderType: "user", Content: text}); err != nil {
			t.Fatal(err)
		}
	}
	both := []string{"甲仓库按钮改大，先别提交", "乙仓库也改，也先别提交"}
	said(both[0])
	said(both[1])
	read := func() (out []string) {
		words, _, err := saidOfCommit(t.Context(), h, &store.Uncommitted{Threads: []domain.ThreadID{th.ID}, Past: map[domain.ThreadID]domain.MessageID{th.ID: ""}})
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range words {
			out = append(out, w.Text)
		}
		return out
	}
	if _, err = h.receipt(t.Context(), SendRequest{ThreadID: th.ID, Prompt: "检查并提交"}, "", "好，检查通过就提交。"); err != nil {
		t.Fatal(err)
	}
	if got := read(); !slices.Equal(got, both) {
		t.Fatalf("%q", got)
	}
	said("检查并提交") // which an executor got, for nothing was held then
	if got := read(); len(got) > 0 {
		t.Fatalf("%q", got)
	}
}

// The conversation may be about something that waits for a condition, and the change is a
// thing of its own then. He hears which one still lies there, and having it checked again
// from its own page does not commit it either.
func TestWhatHeWantsToSeeBesideAGoalThatWaits(t *testing.T) {
	s := newSite(t)
	s.understands(map[string]string{showFirst: "wait"})
	tid, goal, turn := s.goal(showFirst, "登录页上线")
	s.edit("login.go", "2")
	asks(t, s.h, turn.cmd, map[string]any{"action": "wait", "until": "mission", "mission_id": addMission(t, s.h, "支付改造"), "then": "接着做"})
	s.ends(turn, "done")
	s.checks("passed")
	s.settle()
	mid, c, err := madeApart(t.Context(), s.h, tid, s.control(goal).Node, hostedRepo)
	if err != nil || mid == "" || mid == goal {
		t.Fatalf("not a thing of its own: %q %+v %v", mid, c, err)
	}
	s.wants(mid, "等你", "review", keptWhy)
	if code, body := s.replies(mid, "重新检查"); code != 200 || !strings.Contains(body, "好，再查一遍。") {
		t.Fatalf("%d %s", code, body)
	}
	s.settle()
	s.wants(mid, "等你", "review", keptWhy)
	s.ends(s.turn(tid, "改了几处"), "done")
	s.settle()
	if told := toldIn(t, s.h, tid); told[len(told)-1] != "「"+showFirst+"」还没提交。要提交，回「检查并提交」。" {
		t.Fatalf("他听到的是 %q", told)
	}
	if s.begins() != 0 {
		t.Fatal("已经让设备提交了")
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
