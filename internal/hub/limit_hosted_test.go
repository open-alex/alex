package hub

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

const goesOnThen = "到点自己接着做"

// hitsLimit ends the turn that runs at a limit that is over after so long.
func (s *site) hitsLimit(turn *aTurn, back time.Duration) {
	s.t.Helper()
	s.mu.Lock()
	turn.isOver(s)
	r, at := s.report(turn, s.committed), s.clock.Add(back)
	s.mu.Unlock()
	end := map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "limit", "resets_at": at.Unix()}
	if turn.cmd.ObserveRepo != "" {
		end["project_change"], end["project_files"] = r.Change, r.Files
	}
	s.tells(turn.cmd, protocol.EventSessionError, end)
	s.settle()
}

// takesOn is he saying something in a new conversation, and the model starting on it.
func (s *site) takesOn(text string) (domain.ThreadID, *aTurn) {
	s.t.Helper()
	tid := another(s.t, s.h, text, nil).ThreadID
	s.settle()
	turn := s.running()
	if turn == nil || turn.cmd.ThreadID != tid {
		s.t.Fatalf("「%s」没有交给模型：%+v", text, turn)
	}
	return tid, turn
}

// quotaBack lets the time come at which the quota is back.
func (s *site) quotaBack(tid domain.ThreadID, after time.Duration) *aTurn {
	s.t.Helper()
	s.later(after)
	s.settle()
	turn := s.running()
	if turn == nil || turn.cmd.ThreadID != tid {
		s.t.Fatalf("到点没有接着做：%+v\n%s", turn, openThread(s.t, s.h, tid).said())
	}
	return turn
}

// onlyWaits checks that all he reads of a conversation is that it goes on by itself.
func (s *site) onlyWaits(tid domain.ThreadID, when string) ProgressItem {
	s.t.Helper()
	mid := mustThread(s.t, s.h, tid).MissionID
	lanes, it := placed(s.t, s.h, func(it ProgressItem) bool {
		return it.Phase != "done" && (it.Thread == tid || mid != "" && it.Mission == mid) // what was committed before stays there
	})
	if !slices.Equal(lanes, []string{"等条件"}) || !strings.Contains(it.Detail, goesOnThen) || it.Limit == "" {
		s.t.Fatalf("%s，显示在 %v：%+v", when, lanes, it)
	}
	return it
}

func (s *site) waiting(tid domain.ThreadID) (w limitWait, waits bool) {
	s.t.Helper()
	all, err := limitWaits(s.t.Context(), s.h)
	if err != nil {
		s.t.Fatal(err)
	}
	w, waits = all[tid]
	return w, waits && !w.Over
}

const halfOfIt = "这一轮没做完，login.go 改了还没有检查和提交。"

// What a turn left half done in a project that Alex commits to waits with it. Until it
// goes on there is one thing to read, he is asked nothing, and nothing is committed. One
// thing waits three times at most there too, and then he is asked as after any other
// turn that broke off.
func TestAHalfDoneChangeWaitsForTheQuota(t *testing.T) {
	s := newSite(t)
	tid, turn := s.takesOn("把登录页改成两列")
	s.checks("passed")
	for round, half := range []string{"一成", "一半", "九成"} {
		s.edit("login.go", half)
		s.hitsLimit(turn, 10*time.Hour)
		it := s.onlyWaits(tid, half)
		if !slices.Equal(it.Files, []string{"login.go"}) || it.Title == "" {
			t.Fatalf("%+v", it)
		}
		if told := toldIn(t, s.h, tid); len(told) != 0 {
			t.Fatalf("第 %d 回还另说了 %q", round+1, told)
		}
		s.ticks(20 * time.Minute)
		s.settle()
		if left := s.left(); len(left) != 1 || len(s.took) != 0 || len(s.titles) != 0 {
			t.Fatalf("在等额度，却检查了 %v、提交了 %v", s.titles, s.took)
		}
		s.onlyWaits(tid, "过了二十分钟")
		if turn = s.quotaBack(tid, 10*time.Hour); !strings.Contains(turn.cmd.UserPrompt, "把登录页改成两列") {
			t.Fatalf("第 %d 回要它做的是 %q", round+1, turn.cmd.UserPrompt)
		}
	}
	s.hitsLimit(turn, 10*time.Hour)
	if _, waits := s.waiting(tid); waits {
		t.Fatal("等过三回还在等")
	}
	lanes, it := placed(t, s.h, func(it ProgressItem) bool { return it.Mission == mustThread(t, s.h, tid).MissionID })
	if !slices.Equal(lanes, []string{"等你"}) || !strings.Contains(it.Detail, "已经自己等过 3 回") || !strings.Contains(it.Detail, "login.go") {
		t.Fatalf("显示在 %v：%+v", lanes, it)
	}
	if told := toldIn(t, s.h, tid); len(told) != 1 || !strings.HasPrefix(told[0], halfOfIt) {
		t.Fatalf("说的是 %q", told)
	}
	if len(s.took) != 0 {
		t.Fatalf("提交了 %v", s.took)
	}
}

// Once it has gone on, all of it is checked and committed, also if there was nothing left
// to change, or Alex was started again meanwhile.
func TestAHalfDoneChangeIsCommittedOnceItIsDone(t *testing.T) {
	for _, how := range []string{"接着改", "没有再改", "重启过"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, turn := s.takesOn("把登录页改成两列")
			s.edit("login.go", "半截")
			s.hitsLimit(turn, 10*time.Hour)
			if how == "重启过" {
				s.restart()
				s.settle()
			}
			s.onlyWaits(tid, how)
			mid := mustThread(t, s.h, tid).MissionID
			turn = s.quotaBack(tid, 10*time.Hour+time.Minute)
			if lane, _, _, _ := s.shows(mid); lane != "正在做" {
				t.Fatalf("接着做的时候在「%s」", lane)
			}
			if how != "没有再改" {
				s.edit("login.go", "两列")
			}
			s.checks("passed")
			s.ends(turn, "done")
			if left := s.left(); len(left) != 0 || !slices.Contains(s.took, "login.go") {
				t.Fatalf("还剩 %v，提交了 %v：%+v", left, s.took, s.control(mid))
			}
			for _, line := range toldIn(t, s.h, tid) {
				if strings.Contains(line, "没做完") {
					t.Errorf("说了 %q", line)
				}
			}
		})
	}
}

// What he says himself waits as often, whatever became of what was changed before it.
func TestHisNextSentenceWaitsForTheQuotaToo(t *testing.T) {
	for _, before := range []string{"检查没通过", "停下了", "已经提交"} {
		t.Run(before, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, turn := s.takesOn("把登录页改成两列")
			s.edit("login.go", "两列")
			switch before {
			case "检查没通过":
				s.checks("review")
				s.ends(turn, "done")
			case "停下了":
				s.ends(turn, "killed")
			default:
				s.checks("passed")
				s.ends(turn, "done")
			}
			was := toldIn(t, s.h, tid)
			turn = s.turn(tid, "标题也改短一点")
			for range limitWaitMost {
				s.hitsLimit(turn, 10*time.Hour)
				s.onlyWaits(tid, before)
				turn = s.quotaBack(tid, 10*time.Hour+time.Minute)
			}
			if told := toldIn(t, s.h, tid); !slices.Equal(told, was) {
				t.Fatalf("另说了 %q", told[len(was):])
			}
			s.edit("title.go", "短")
			s.checks("passed")
			s.ends(turn, "done")
			if before == "停下了" {
				// Only the request to shorten the title resumed. Quota
				// recovery never approves the earlier stopped login change.
				mid := mustThread(t, s.h, tid).MissionID
				s.wants(mid, "等你", "review", bothHeld)
				if len(s.took) != 0 || len(s.left()) != 2 {
					t.Fatalf("额度恢复后误提交了 %v，剩下 %v", s.took, s.left())
				}
				s.says(tid, "检查并提交", nil)
				s.settle()
				if len(s.took) != 2 {
					t.Fatalf("明确同意后提交了 %v", s.took)
				}
			}
			if left := s.left(); len(left) != 0 {
				t.Fatalf("还剩 %v：%+v", left, s.control(mustThread(t, s.h, tid).MissionID))
			}
		})
	}
}

// It is his, and what he decides about it holds. Nobody goes on with what he is done with.
func TestWhatHeDecidesAboutAHalfDoneChange(t *testing.T) {
	for how, c := range map[string]struct {
		does func(s *site, tid domain.ThreadID, mid domain.MissionID)
		lane string // where it is shown then
		left int    // files that are not committed
	}{
		"确认做完": {func(s *site, _ domain.ThreadID, mid domain.MissionID) {
			if code, body := s.confirms(mid, s.control(mid).Generation); code != 200 {
				s.t.Fatalf("%d %s", code, body)
			}
		}, "刚完成", 1},
		"检查并提交": {func(s *site, tid domain.ThreadID, _ domain.MissionID) {
			s.says(tid, "检查并提交", nil)
		}, "刚完成", 0},
		"不用了": {func(s *site, tid domain.ThreadID, mid domain.MissionID) {
			w, _ := s.waiting(tid)
			if r := webCall(s.t, s.h, http.MethodDelete, "/api/v1/threads/"+string(tid)+"/wait/"+w.Turn, nil, viaLocal); r.Code != 200 {
				s.t.Fatalf("%d %s", r.Code, r.Body)
			}
			s.wants(mid, "等你", "review", halfOfIt) // at once
		}, "等你", 1},
		"停止": {func(s *site, tid domain.ThreadID, mid domain.MissionID) {
			mustStop(s.t, s.h, tid, "到点不接着做了")
			s.wants(mid, "等你", "review", halfOfIt)
		}, "等你", 1},
		"归档": {func(s *site, tid domain.ThreadID, _ domain.MissionID) {
			if r := webCall(s.t, s.h, http.MethodPatch, "/api/v1/threads/"+string(tid), map[string]any{"archived": true}, viaLocal); r.Code != 200 {
				s.t.Fatalf("%d %s", r.Code, r.Body)
			}
		}, "", 1}, // it goes off his lists with the conversation
	} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, turn := s.takesOn("把登录页改成两列")
			s.edit("login.go", "半截")
			s.hitsLimit(turn, 10*time.Hour)
			mid := mustThread(t, s.h, tid).MissionID
			s.checks("passed")
			c.does(s, tid, mid)
			s.settle()
			if _, waits := s.waiting(tid); waits {
				t.Error("它还在等")
			}
			lane, _, detail, _ := s.shows(mid)
			if lane != c.lane || c.lane == "等你" && !strings.Contains(detail, halfOfIt) {
				t.Errorf("显示在「%s」：%s", lane, detail)
			}
			if told := strings.Join(toldIn(t, s.h, tid), "\n"); strings.Contains(told, halfOfIt) != (c.lane == "等你" || c.lane == "") {
				t.Errorf("说的是 %q", told)
			}
			s.later(10*time.Hour + time.Minute)
			s.settle()
			if turn := s.running(); turn != nil {
				t.Errorf("到点还是接着做了：%s", turn.cmd.UserPrompt)
			}
			if left := s.left(); len(left) != c.left {
				t.Errorf("没提交的是 %v", left)
			}
			if c.lane != "" {
				return
			}
			// It is not forgotten: with the conversation he gets it back as it was.
			if r := webCall(t, s.h, http.MethodPatch, "/api/v1/threads/"+string(tid), map[string]any{"archived": false}, viaLocal); r.Code != 200 {
				t.Fatalf("%d %s", r.Code, r.Body)
			}
			s.settle()
			s.wants(mid, "等你", "failed", "还有 1 个文件改了没提交：login.go")
			if turn := s.running(); turn != nil {
				t.Errorf("取回来就接着做了：%s", turn.cmd.UserPrompt)
			}
		})
	}
}

// twoAtTheSameGoal has one conversation run out of quota with a change half done, and
// another one of the same goal change something else after that.
func twoAtTheSameGoal(t *testing.T) (s *site, tid, other domain.ThreadID, mid domain.MissionID) {
	t.Helper()
	s = newSite(t)
	other, turn := s.takesOn("登录页还差什么")
	s.ends(turn, "done")
	tid, mid, turn = s.goal("登录页你盯到上线", "登录页上线")
	if code, body := s.onPage(mid, "threads", map[string]any{"thread_id": other}); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	s.edit("login.go", "半截")
	s.hitsLimit(turn, 10*time.Hour)
	s.checks("passed")
	turn = s.turn(other, "标题改短")
	s.edit("title.go", "短")
	s.ends(turn, "done")
	return s, tid, other, mid
}

// Another conversation of the same goal does not finish it, and commits no half of it.
func TestAnotherConversationDoesNotCommitTheHalf(t *testing.T) {
	s, tid, _, mid := twoAtTheSameGoal(t)
	if len(s.took) != 0 || len(s.titles) != 0 || s.control(mid).Uncommitted.Hold != store.HoldLimit {
		t.Fatalf("检查了 %v，提交了 %v：%+v", s.titles, s.took, s.control(mid).Uncommitted)
	}
	turn := s.quotaBack(tid, 10*time.Hour+time.Minute)
	s.edit("login.go", "两列")
	s.ends(turn, "done")
	if left := s.left(); len(left) != 0 {
		t.Fatalf("还剩 %v：%+v", left, s.control(mid))
	}
}

// Unless he says there that he wants all of it as it is. Nobody goes on with it after that.
func TestHeWantsTheHalfCommittedAsItIs(t *testing.T) {
	s, tid, other, mid := twoAtTheSameGoal(t)
	s.says(other, "检查并提交", nil)
	if left := s.left(); len(left) != 0 {
		t.Fatalf("还剩 %v：%+v", left, s.control(mid))
	}
	if _, waits := s.waiting(tid); waits {
		t.Error("它还在等")
	}
	s.later(10*time.Hour + time.Minute)
	s.settle()
	if turn := s.running(); turn != nil {
		t.Fatalf("到点还是接着做了：%s", turn.cmd.UserPrompt)
	}
}

// He asks for something else there instead. What was half done stays so, and is not
// committed with that.
func TestSomethingElseInsteadOfTheHalf(t *testing.T) {
	s := newSite(t)
	tid, turn := s.takesOn("把登录页改成两列")
	s.edit("login.go", "半截")
	s.hitsLimit(turn, 10*time.Hour)
	mid := mustThread(t, s.h, tid).MissionID
	s.checks("passed")
	s.ends(s.turn(tid, "日志在哪"), "done")
	s.wants(mid, "等你", "review", "前面「把登录页改成两列」没做完，login.go 改了还没有检查和提交。")
	if len(s.took) != 0 {
		t.Fatalf("提交了 %v", s.took)
	}
	s.later(10*time.Hour + time.Minute)
	s.settle()
	if turn := s.running(); turn != nil {
		t.Fatalf("到点还是接着做了：%s", turn.cmd.UserPrompt)
	}
}

// The next step of a goal comes after what it has not finished, unless he has given it since.
func TestTheNextStepOfAGoalComesAfterTheWait(t *testing.T) {
	s := newSite(t)
	tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
	s.edit("login.go", "半截")
	step := store.MissionMailboxItem{Instruction: "再写发布说明", ThreadID: tid, NodeName: "mac", Harness: string(domain.HarnessCC), AuthorID: "condition"}
	if _, _, err := s.h.store.EnqueueMissionMailbox(t.Context(), mid, step); err != nil {
		t.Fatal(err)
	}
	s.hitsLimit(turn, 10*time.Hour)
	if next := s.running(); next != nil {
		t.Fatalf("没等额度就开始了：%s", next.cmd.UserPrompt)
	}
	s.onlyWaits(tid, "后面还排着一步")
	s.checks("passed")
	turn = s.quotaBack(tid, 10*time.Hour+time.Minute)
	if !strings.Contains(turn.cmd.UserPrompt, "登录页你盯到上线") || strings.Contains(turn.cmd.UserPrompt, "再写发布说明") {
		t.Fatalf("先做的是 %q", turn.cmd.UserPrompt)
	}
	s.ends(turn, "done")
	if next := s.running(); next == nil || !strings.Contains(next.cmd.UserPrompt, "再写发布说明") {
		t.Fatalf("然后是 %+v", next)
	}
}

// What he has Alex remind him of is not a goal that he waits for.
func TestAReminderDoesNotKeepHisWordsFromWaiting(t *testing.T) {
	d := newQuotaDesk(t)
	d.begin(nil)
	asks(t, d.h, d.cmd, map[string]any{"action": "wait", "until": "time", "seconds": 3600, "then": "看一眼依赖告警", "answer_only": true})
	d.mac.done(d.cmd)
	rests(t, d.h, d.res.ThreadID)
	tell(t, d.h, d.res.ThreadID, "顺便把值班手册的目录重排一下", nil)
	cmd := d.runs(2)
	d.hits(cmd, 2*time.Hour)
	if p := d.lanes(); len(p.Owner) != 0 || len(p.Waiting) != 2 {
		t.Fatalf("%+v / %+v", p.Owner, p.Waiting)
	}
	// It is due before. He is told, and the wait goes on.
	d.later(70 * time.Minute)
	d.h.tickControls(t.Context())
	d.mac.noMore(2)
	if said := openThread(t, d.h, d.res.ThreadID).said(); !strings.Contains(said, "到点了：看一眼依赖告警") {
		t.Fatal(said)
	}
	d.later(2*time.Hour + time.Second)
	next := d.runs(3)
	if !strings.Contains(next.UserPrompt, "目录重排") {
		t.Fatalf("it is asked %q", next.UserPrompt)
	}
	d.mac.done(next)
	rests(t, d.h, d.res.ThreadID)
	d.h.tickControls(t.Context())
	if wake := d.mac.dispatched(4); !strings.Contains(wake.UserPrompt, "看一眼依赖告警") {
		t.Fatalf("then came %q", wake.UserPrompt)
	}
}

// What is to begin after that work goes on waiting while that waits, and he reads why.
// He is asked once nobody goes on with it any more.
func TestWorkWaitsForWorkThatWaitsForItsQuota(t *testing.T) {
	const next = "发新版"
	const usedUp = "《依赖升级》额度用完了，约 " // the day comes next if it is another one, which may happen while this runs
	limit := func(r *afterRig, at SendResult) (says string) {
		back := r.h.now().Add(2 * time.Hour)
		r.device(at, protocol.EventSessionError, map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "limit", "resets_at": back.Unix()})
		return clock(back, back) + " 恢复，" + goesOnThen
	}
	goesOn := func(r *afterRig, first SendResult) SendResult {
		r.Helper()
		r.forward(2 * time.Hour)
		sendWaiting(r.Context(), r.h)
		cmd := nextDispatch(r.T, r.to)
		if cmd.ThreadID != first.ThreadID {
			r.Fatalf("%s went on", cmd.ThreadID)
		}
		at := SendResult{ThreadID: cmd.ThreadID, SessionID: cmd.SessionID}
		r.device(at, protocol.EventSessionStarted, map[string]any{"cli_session_ref": "native-1", "checkpoint_ready": true})
		return at
	}
	begin := func(t *testing.T) (*afterRig, SendResult, SendResult) {
		r := newAfterRig(t)
		inSettings(t, r.h, "auto")
		letHimIn(t, r.h)
		first := r.begins("依赖升级")
		return r, first, r.after(first.ThreadID, "等依赖升级那条做完再发新版", next)
	}
	t.Run("到点做完", func(t *testing.T) {
		r, first, at := begin(t)
		r.waits(at, usedUp, limit(r, first))
		again := goesOn(r, first)
		r.waits(at, "在等《依赖升级》那条做完")
		r.finish(again)
		r.begun(at, "《依赖升级》那条做完了，现在开始这一件。", next)
	})
	t.Run("已经在等额度的时候才说", func(t *testing.T) {
		r := newAfterRig(t)
		inSettings(t, r.h, "auto")
		letHimIn(t, r.h)
		first := r.begins("依赖升级")
		says := limit(r, first)
		at := r.after(first.ThreadID, "等依赖升级那条做完再发新版", next)
		r.waits(at, usedUp, says)
		r.finish(goesOn(r, first))
		r.begun(at, "《依赖升级》那条做完了，现在开始这一件。", next)
	})
	t.Run("等满三回", func(t *testing.T) {
		r, first, at := begin(t)
		for range limitWaitMost {
			r.waits(at, usedUp, limit(r, first))
			first = goesOn(r, first)
		}
		limit(r, first)
		r.asked(at, "《依赖升级》没做完：", "已经自己等过 3 回")
	})
	t.Run("不用了", func(t *testing.T) {
		r, first, at := begin(t)
		r.waits(at, usedUp, limit(r, first))
		if asked, err := callOffLimitWait(t.Context(), r.h, first.ThreadID, ""); err != nil || asked == "" {
			t.Fatal(asked, err)
		}
		r.asked(at, "《依赖升级》没做完：额度用完了")
	})
}

// It would go on in his own directory once the copy is gone, and he wants no more of it.
func TestACopyThatIsThrownAwayDoesNotGoOn(t *testing.T) {
	r := newCopyRig(t)
	inSettings(t, r.h, "auto")
	letHimIn(t, r.h)
	first, _ := r.say("整理台账", nil)
	second, req := r.say("写周报", nil)
	if req.CWD == r.repo {
		t.Fatal("it has no copy")
	}
	r.put(req.CWD, "周报.md", "半截\n")
	r.hand.events <- protocol.AdapterEvent{SessionID: second.SessionID, Kind: "started", CLISessionID: "cli-1"}
	r.hand.events <- protocol.AdapterEvent{SessionID: second.SessionID, Kind: "error", ErrorClass: domain.ErrQuotaExhaust, ErrorMessage: "limit", ResetsAt: time.Now().Add(2 * time.Hour).Unix()}
	waitForCondition(t, 30*time.Second, func() bool { return r.h.AtRest(t.Context(), second.ThreadID) }, "the turn to end")
	r.ends(first)
	if waits, err := limitWaits(t.Context(), r.h); err != nil || len(waits) != 1 {
		t.Fatalf("%+v %v", waits, err)
	}
	r.calls(second, http.MethodPost, "clean", nil, http.StatusConflict, "周报.md") // which he has not agreed to yet
	if waits, err := limitWaits(t.Context(), r.h); err != nil || len(waits) != 1 {
		t.Fatalf("a look at it was the end of the wait: %+v %v", waits, err)
	}
	r.calls(second, http.MethodPost, "clean", map[string]any{"force": true, "agreed": "*"}, http.StatusOK, `"cleaned":true`)
	r.wantLine(second, "副本丢掉了，里面没放回去的改动也一起没了。额度恢复后也不接着做了")
	r.h.SetClock(func() time.Time { return time.Now().Add(3 * time.Hour) })
	sendWaiting(t.Context(), r.h)
	select {
	case next := <-r.hand.began:
		t.Fatalf("it went on in %s", next.CWD)
	case <-time.After(300 * time.Millisecond):
	}
}

// He wants to hear of it when it is done, and not that it has stopped for a while.
func TestAWaitForTheQuotaIsNoResult(t *testing.T) {
	r := newAfterRig(t)
	inSettings(t, r.h, "auto")
	letHimIn(t, r.h)
	at := r.begins("把导出功能发出去，好了告诉我")
	r.awayRig.asks(at, map[string]any{"action": "tell_when_done"})
	r.device(at, protocol.EventSessionError, map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "limit", "resets_at": r.h.now().Add(2 * time.Hour).Unix()})
	r.later(3, time.Minute)
	r.want(0)
	r.forward(2 * time.Hour)
	sendWaiting(t.Context(), r.h)
	if cmd := nextDispatch(t, r.to); cmd.SessionID != at.SessionID {
		t.Fatalf("%+v", cmd)
	}
	r.device(at, protocol.EventSessionStarted, map[string]any{"cli_session_ref": "native-1", "checkpoint_ready": true})
	r.answers(at, "已经发出去了。")
	r.later(3, time.Minute)
	r.want(1, "已经发出去了。")
}
