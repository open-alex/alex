package hub

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// toldAll checks that a turn is to do all of these, and in that order.
func toldAll(t *testing.T, asked string, words ...string) {
	t.Helper()
	rest := asked
	for _, w := range words {
		_, after, found := strings.Cut(rest, w)
		if !found {
			t.Fatalf("没有交代「%s」，或者顺序不对：\n%s", w, asked)
		}
		rest = after
	}
}

// He adds something while a change waits half done, and that runs out of quota too. It goes
// on with both, or half of the first would be committed along with the second.
func TestWhatHeAddsDoesNotReplaceWhatIsHalfDone(t *testing.T) {
	for _, adds := range []string{"另外标题也改短一点", "继续"} {
		t.Run(adds, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, turn := s.takesOn("把登录页改成两列")
			s.edit("login.go", "半截")
			s.hitsLimit(turn, 10*time.Hour)
			turn = s.turn(tid, adds)
			s.edit("title.go", "半截")
			for range limitWaitMost {
				s.hitsLimit(turn, 10*time.Hour)
				s.onlyWaits(tid, adds)
				turn = s.quotaBack(tid, 10*time.Hour+time.Minute)
				toldAll(t, turn.cmd.UserPrompt, "把登录页改成两列", adds)
			}
			s.edit("login.go", "两列")
			s.checks("passed")
			s.ends(turn, "done")
			if left := s.left(); len(left) != 0 || s.inCommit("login.go") != "两列" {
				t.Fatalf("还剩 %v，提交的是 %q", left, s.inCommit("login.go"))
			}
		})
	}
}

// What comes along is what is not done, however that came about, and nothing else.
func TestWhatComesAlongAfterTheQuota(t *testing.T) {
	const first, second, third = "整理值班手册", "另外标题也改短一点", "再把目录重排一下"
	says := func(d *quotaDesk, text string) protocol.DispatchCommandParams {
		n := d.mac.count(protocol.MethodDispatchCommand)
		tell(d.T, d.h, d.res.ThreadID, text, nil)
		return d.runs(n + 1)
	}
	for name, c := range map[string]struct {
		does  func(d *quotaDesk) // from where the first one waits, until the third is said
		comes []string
		not   []string
	}{
		"第二句又撞上": {func(d *quotaDesk) {
			d.hits(says(d, second), 3*time.Hour)
		}, []string{first, second, third}, nil},
		"第二句自己出了错": {func(d *quotaDesk) {
			cmd := says(d, second)
			d.mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrAPI5xx, "message": "exit 1"}))
			rests(d.T, d.h, d.res.ThreadID)
		}, []string{first, second, third}, nil},
		"第二句停下来问了他": {func(d *quotaDesk) {
			cmd := says(d, second)
			putsQuestion(d.T, d.h, cmd, d.mac.id, threeWays)
			d.mac.done(cmd)
			rests(d.T, d.h, d.res.ThreadID)
		}, []string{first, second, third}, nil},
		"第二句做的时候收窄了权限": {func(d *quotaDesk) {
			cmd, n := says(d, second), d.mac.count(protocol.MethodDispatchCommand)
			tell(d.T, d.h, d.res.ThreadID, "先别动文件", map[string]any{"permission_mode": "plan"})
			d.mac.killed(cmd)
			d.hits(d.runs(n+1), 3*time.Hour)
		}, []string{first, second, "先别动文件", third}, nil},
		"等满了三回": {func(d *quotaDesk) {
			for round := 1; round <= limitWaitMost; round++ {
				d.later(time.Duration(2*round)*time.Hour + time.Minute)
				d.hits(d.runs(round+1), time.Duration(2*round+2)*time.Hour)
			}
			if s := d.told(); !strings.Contains(s.Why, "已经自己等过 3 回") {
				d.Fatalf("%+v", s)
			}
		}, []string{first, third}, []string{"接着做。"}},
		"接着做的时候出了错": {func(d *quotaDesk) {
			d.later(2*time.Hour + time.Minute)
			cmd := d.runs(2)
			d.mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrAPI5xx, "message": "exit 1"}))
			rests(d.T, d.h, d.res.ThreadID)
			d.later(3 * time.Hour)
		}, []string{first, third}, []string{"接着做。"}},
		"第二句做完了": {func(d *quotaDesk) {
			d.mac.done(says(d, second))
			rests(d.T, d.h, d.res.ThreadID)
		}, []string{third}, []string{first, second}},
		"接着做完了": {func(d *quotaDesk) {
			d.hits(says(d, second), 3*time.Hour)
			d.later(3*time.Hour + time.Minute)
			d.mac.done(d.runs(3))
			rests(d.T, d.h, d.res.ThreadID)
		}, []string{third}, []string{first, second}},
		"不用了": {func(d *quotaDesk) {
			d.hits(says(d, second), 3*time.Hour)
			if code, body := d.noNeed(d.told().Wait, viaLocal); code != 200 {
				d.Fatalf("%d %s", code, body)
			}
		}, []string{third}, []string{first, second}},
		"等着的时候停止": {func(d *quotaDesk) {
			d.hits(says(d, second), 3*time.Hour)
			mustStop(d.T, d.h, d.res.ThreadID, "到点不接着做了")
		}, []string{third}, []string{first, second}},
		"第二句做的时候停止": {func(d *quotaDesk) {
			cmd := says(d, second)
			mustStop(d.T, d.h, d.res.ThreadID, "")
			d.mac.killed(cmd)
			rests(d.T, d.h, d.res.ThreadID)
		}, []string{third}, []string{first, second}},
		"归档过": {func(d *quotaDesk) {
			d.hits(says(d, second), 3*time.Hour)
			for _, away := range []bool{true, false} {
				if w := webCall(d.T, d.h, "PATCH", "/api/v1/threads/"+string(d.res.ThreadID), map[string]any{"archived": away}, viaLocal); w.Code != 200 {
					d.Fatalf("%d %s", w.Code, w.Body)
				}
				d.later(time.Minute)
			}
		}, []string{third}, []string{first, second}},
		"第一句撤回了": {func(d *quotaDesk) {
			d.hits(says(d, second), 3*time.Hour)
			if _, err := d.h.store.RecallMessageByExternalID(d.Context(), "om_first"); err != nil {
				d.Fatal(err)
			}
		}, []string{second, third}, []string{first}},
		"满了三回，他看过收起来了": {func(d *quotaDesk) {
			for round := 1; round <= limitWaitMost; round++ {
				d.later(time.Duration(2*round)*time.Hour + time.Minute)
				d.hits(d.runs(round+1), time.Duration(2*round+2)*time.Hour)
			}
			p := d.lanes()
			if len(p.Owner) != 1 {
				d.Fatalf("%+v", p.Owner)
			}
			last, _, err := d.h.store.LastTurn(d.Context(), d.res.ThreadID)
			if err != nil {
				d.Fatal(err)
			}
			if w := webCall(d.T, d.h, "POST", "/api/v1/progress/seen", map[string]any{"message_id": last.Item.InputID}, viaLocal); w.Code != 200 {
				d.Fatalf("%d %s", w.Code, w.Body)
			}
		}, []string{third}, []string{first}},
	} {
		t.Run(name, func(t *testing.T) {
			d := newQuotaDesk(t)
			d.begin(map[string]any{"external_msg_id": "om_first"})
			d.hits(d.cmd, 2*time.Hour)
			c.does(d)
			d.hits(says(d, third), 20*time.Hour)
			if s := d.told(); s.Wait == "" {
				t.Fatalf("%+v", s)
			}
			n := d.mac.count(protocol.MethodDispatchCommand)
			d.later(20*time.Hour + time.Minute)
			asked := d.runs(n + 1).UserPrompt
			toldAll(t, asked, c.comes...)
			for _, w := range c.not {
				if strings.Contains(asked[strings.Index(asked, "以后来说的为准"):], w) {
					t.Errorf("「%s」不该再做：\n%s", w, asked)
				}
			}
		})
	}
}

// Several sentences may be one turn, and then they are all not done.
func TestAllThatATurnWasMadeOfComesAlong(t *testing.T) {
	d := newQuotaDesk(t)
	d.res = mustSend(t, d.h, map[string]any{"prompt": "整理值班手册", "harness": "cc", "node": "mac"})
	cmd := d.runs(1)
	tell(t, d.h, d.res.ThreadID, "标题改短", nil) // Claude hears nothing while it works
	tell(t, d.h, d.res.ThreadID, "目录重排", nil)
	d.mac.done(cmd)
	cmd = d.runs(2)
	if cmd.UserPrompt != "标题改短\n\n目录重排" {
		t.Fatalf("it is asked %q", cmd.UserPrompt)
	}
	d.hits(cmd, 2*time.Hour)
	d.later(3 * time.Hour)
	asked := d.runs(3).UserPrompt
	toldAll(t, asked, "标题改短", "目录重排")
	if strings.Contains(asked, "整理值班手册") {
		t.Fatalf("that is done:\n%s", asked)
	}
}

// What he says while its device is away may be kept until that is back. That is the end of
// the wait too, and takes along what is not done when it runs out of quota in its turn.
func TestWhatIsKeptForTheDeviceTakesAlongWhatIsNotDone(t *testing.T) {
	d := newQuotaDesk(t)
	d.res = mustSend(t, d.h, map[string]any{"prompt": "整理值班手册", "harness": "cc", "node": "mac"})
	d.cmd = d.runs(1)
	tell(t, d.h, d.res.ThreadID, "顺便把标题改短", nil)
	d.hits(d.cmd, 2*time.Hour)
	d.mac.drop()
	waitForCondition(t, 5*time.Second, func() bool { return !d.h.nodes.IsOnline(d.mac.id) }, "the device to go")
	d.later(10 * time.Minute)
	tell(t, d.h, d.res.ThreadID, "目录重排", nil)
	if waits, err := limitWaits(t.Context(), d.h); err != nil || len(waits) != 0 {
		t.Fatalf("it waits although he said something else: %+v %v", waits, err)
	}
	d.later(3 * time.Hour) // nothing else begins, and nothing is forgotten
	d.mac.connect()
	cmd := d.runs(2)
	if cmd.UserPrompt != "目录重排" {
		t.Fatalf("it is asked %q", cmd.UserPrompt)
	}
	d.hits(cmd, 4*time.Hour)
	d.later(5 * time.Hour)
	toldAll(t, d.runs(3).UserPrompt, "整理值班手册", "目录重排")
}

// However many there are, each is there, and all of them are no longer than what a new
// session is told of a conversation.
func TestAllOfThemFitIntoOneTurn(t *testing.T) {
	d := newQuotaDesk(t)
	d.begin(nil)
	d.hits(d.cmd, time.Hour)
	var all []string
	for n := range 12 {
		says := fmt.Sprintf("第 %d 件", n+1)
		all = append(all, says)
		tell(t, d.h, d.res.ThreadID, says+strings.Repeat("长", 3000), nil)
		d.hits(d.runs(n+2), time.Hour)
	}
	d.later(2 * time.Hour)
	asked := d.runs(14).UserPrompt
	toldAll(t, asked, append([]string{"整理值班手册"}, all...)...)
	if n := utf8.RuneCountInString(asked); n > noteLimit+500 {
		t.Fatalf("%d letters", n)
	}
}

// What cannot be sent was not said. It goes on when the quota is back, and the page has
// said so all the time.
func TestWhatCouldNotBeSentIsNotTheEndOfTheWait(t *testing.T) {
	for name, with := range map[string]map[string]any{
		"设备不在线":     {},
		"没装的执行器":    {"harness": "opencode", "node": "mac"},
		"没有这台设备":    {"node": "nobody"},
		"后面还排着他补的话": {"harness": "opencode", "node": "mac"},
	} {
		t.Run(name, func(t *testing.T) {
			d := newQuotaDesk(t)
			more := map[string]any{"prompt": "整理值班手册", "harness": "cc", "node": "mac"}
			d.res = mustSend(t, d.h, more)
			d.cmd = d.runs(1)
			if name == "后面还排着他补的话" {
				tell(t, d.h, d.res.ThreadID, "顺便把标题改短", nil)
			}
			d.hits(d.cmd, 2*time.Hour)
			before := d.told()
			if name == "设备不在线" {
				d.mac.drop()
				waitForCondition(t, 5*time.Second, func() bool { return !d.h.nodes.IsOnline(d.mac.id) }, "the device to go")
				d.later(10 * time.Minute) // it may be back at any moment before
				before = d.told()
			}
			body := map[string]any{"thread_id": d.res.ThreadID, "prompt": "换一台做"}
			for k, v := range with {
				body[k] = v
			}
			w := webCall(t, d.h, "POST", "/api/v1/chat/send", body, viaLocal)
			if refused := w.Code != 200 || strings.Contains(w.Body.String(), "没有装"); !refused {
				t.Fatalf("it was taken: %s", w.Body)
			}
			if now := d.told(); now != before {
				t.Fatalf("it said %+v and says %+v", before, now)
			}
			if name == "设备不在线" {
				d.mac.connect()
			}
			d.later(3 * time.Hour)
			if next := d.runs(2); !strings.Contains(next.UserPrompt, "整理值班手册") || strings.Contains(next.UserPrompt, "换一台做") {
				t.Fatalf("it is asked %q", next.UserPrompt)
			}
		})
	}
}

// What was to come after the turn that ran out is given back to him then, as after any
// other that broke off, and does not go out behind what he says now.
func TestWhatWasToComeAfterItIsGivenBackWhenHeSaysSomethingElse(t *testing.T) {
	d := newQuotaDesk(t)
	d.res = mustSend(t, d.h, map[string]any{"prompt": "整理值班手册", "harness": "cc", "node": "mac"}) // Claude hears nothing while it works
	d.cmd = d.runs(1)
	tell(t, d.h, d.res.ThreadID, "顺便把标题改短", nil)
	d.hits(d.cmd, 2*time.Hour)
	wantWaiting(t, d.h, d.res.ThreadID, store.FollowupHeld, "", "顺便把标题改短")
	tell(t, d.h, d.res.ThreadID, "先看看别的", nil)
	if next := d.runs(2); !strings.Contains(next.UserPrompt, "先看看别的") || strings.Contains(next.UserPrompt, "顺便把标题改短") {
		t.Fatalf("it is asked %q", next.UserPrompt)
	}
	wantWaiting(t, d.h, d.res.ThreadID, store.FollowupUnsent, "", "顺便把标题改短")
}

// halfInCopy has a conversation run out of quota halfway through something in its copy.
func (r *copyRig) halfInCopy(prompt, file, half string) (SendResult, string) {
	r.t.Helper()
	res, req := r.say(prompt, map[string]any{"write_intent": true})
	if req.CWD == r.repo {
		r.t.Fatal("it has no copy")
	}
	r.put(req.CWD, file, half)
	r.atLimit(res)
	return res, req.CWD
}

func (r *copyRig) atLimit(res SendResult) {
	r.t.Helper()
	r.hand.events <- protocol.AdapterEvent{SessionID: res.SessionID, Kind: "started", CLISessionID: "cli-1"}
	r.hand.events <- protocol.AdapterEvent{SessionID: res.SessionID, Kind: "error", ErrorClass: domain.ErrQuotaExhaust, ErrorMessage: "limit", ResetsAt: r.h.now().Add(2 * time.Hour).Unix()}
	waitForCondition(r.t, 30*time.Second, func() bool { return r.h.AtRest(r.t.Context(), res.ThreadID) }, "the turn to end")
	if waits, err := limitWaits(r.t.Context(), r.h); err != nil || len(waits) != 1 {
		r.t.Fatalf("%+v %v", waits, err)
	}
}

func (r *copyRig) goesOn(after time.Duration) protocol.AdapterStartRequest {
	r.t.Helper()
	r.h.SetClock(func() time.Time { return time.Now().Add(after) })
	sendWaiting(r.t.Context(), r.h)
	select {
	case next := <-r.hand.began:
		return next
	case <-time.After(5 * time.Second):
		r.t.Fatal("it did not go on")
	}
	panic("unreachable")
}

const (
	inYours  = "额度恢复后会在你的目录里接着做"
	onInHis  = "额度恢复了，在你的目录里接着做。"
	onAsEver = "额度恢复了，接着做。"
)

// Putting the copy back does not call the wait off. He reads where it goes on, both when he
// does so and when it does.
func TestACopyThatIsPutBackGoesOnInHisDirectory(t *testing.T) {
	for _, how := range []string{"放回去", "放回去，副本留着"} {
		t.Run(how, func(t *testing.T) {
			r := newCopyRig(t)
			inSettings(t, r.h, "auto")
			letHimIn(t, r.h)
			res, copied := r.halfInCopy("写周报", "周报.md", "半截\n")
			keep := how != "放回去"
			got := r.calls(res, http.MethodPost, "merge", map[string]any{"keep": keep}, http.StatusOK, "放回去了 1 个文件")
			if strings.Contains(string(got), inYours) == keep {
				t.Errorf("the receipt is %s", got)
			}
			if want := "放回去了 1 个文件。" + inYours; !keep {
				r.wantLine(res, want)
			}
			next, said := r.goesOn(3*time.Hour), openThread(t, r.h, res.ThreadID).said()
			if keep && (next.CWD != copied || !strings.Contains(said, onAsEver) || strings.Contains(said, onInHis)) ||
				!keep && (next.CWD != r.repo || !strings.Contains(said, onInHis) || strings.Contains(said, onAsEver)) {
				t.Fatalf("it went on in %s\n%s", next.CWD, said)
			}
			r.atLimit(res)
			next, said = r.goesOn(6*time.Hour), openThread(t, r.h, res.ThreadID).said()
			if !keep && (strings.Count(said, onInHis) != 1 || strings.Count(said, onAsEver) != 1) {
				t.Fatalf("the time after that, in %s\n%s", next.CWD, said)
			}
			r.ends(res)
		})
	}
}

// In a project that Alex commits to, what is put back half done waits there as it did in
// the copy: he is told once when it goes on, is asked nothing, and all of it is committed
// when it is done.
func TestAHalfThatIsPutBackIsNotCommittedBeforeItIsDone(t *testing.T) {
	for _, how := range []string{"他点了放回去", "他早先说过，放回去就提交"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			r, first := stillInCopy(t, false)
			letHimIn(t, r.h)
			res, req := r.say("再写上说明", map[string]any{"thread_id": string(first.ThreadID), "write_intent": true})
			r.put(req.CWD, "answer.go", "package app\n\nconst answer = 42 // half\n")
			r.atLimit(res)
			was := r.git("rev-parse HEAD")
			if how == "他点了放回去" {
				r.calls(res, http.MethodPost, "merge", nil, http.StatusOK, inYours)
			} else { // others were at work in his directory until now
				sess, err := r.h.store.GetSession(t.Context(), res.SessionID)
				if err != nil {
					t.Fatal(err)
				}
				word := backWord{Session: sess.ID, Commit: messagesIn(t, r.h, res.ThreadID)[0].ID}
				if _, _, err = putBack(t.Context(), r.h, sess, protocol.TurnUndoRequest{SessionID: sess.ID}, word); err != nil {
					t.Fatal(err)
				}
			}
			for range 10 {
				r.h.tickControls(t.Context())
				time.Sleep(50 * time.Millisecond)
			}
			if u := r.record(res).Uncommitted; u == nil || u.Hold != store.HoldLimit || !slices.Equal(u.Files, []string{"answer.go", "calc.go"}) {
				t.Fatalf("%+v", u)
			}
			if told := toldIn(t, r.h, res.ThreadID); len(told) != 0 {
				t.Fatalf("it also says %q", told)
			}
			lanes, it := placed(t, r.h, inThread(res.ThreadID))
			if !slices.Equal(lanes, []string{"等条件"}) || !strings.Contains(it.Detail, goesOnThen) || !slices.Equal(it.Files, []string{"answer.go", "calc.go"}) {
				t.Fatalf("%v %+v", lanes, it)
			}
			if now := r.git("rev-parse HEAD"); now != was {
				t.Fatal("half of it was committed")
			}
			if next := r.goesOn(3 * time.Hour); next.CWD != r.repo {
				t.Fatalf("it went on in %s", next.CWD)
			}
			r.put(r.repo, "answer.go", "package app\n\nconst answer = 42 // the result\n")
			r.ends(res)
			r.comesTo(res, "刚完成", "没有推送（answer.go、calc.go）")
			if told := toldIn(t, r.h, res.ThreadID); slices.ContainsFunc(told, func(s string) bool {
				return strings.Contains(s, "没做完") || strings.Contains(s, "在这里说一声")
			}) {
				t.Fatalf("it said %q", told)
			}
		})
	}
}
