package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// quotaDesk is a conversation on Codex, which nobody in its tier can take over from,
// and a clock that the test moves.
type quotaDesk struct {
	*relay
	mu    sync.Mutex
	start time.Time
	gone  time.Duration
}

func newQuotaDesk(t *testing.T, then ...map[string]any) *quotaDesk {
	t.Helper()
	d := &quotaDesk{relay: newRelay(t, then...), start: time.Now()}
	letHimIn(t, d.h)
	inSettings(t, d.h, "auto")
	d.clocked(d.h)
	return d
}

func (d *quotaDesk) clocked(h *Hub) {
	d.h = h
	h.SetClock(d.now)
	h.circuit.nowFn = d.now
}

func (d *quotaDesk) now() time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.start.Add(d.gone)
}

// later moves the clock to a time after the start, and looks at what waits.
func (d *quotaDesk) later(after time.Duration) {
	d.Helper()
	d.mu.Lock()
	d.gone = after
	d.mu.Unlock()
	sendWaiting(d.Context(), d.h)
}

func (d *quotaDesk) at(after time.Duration) string { return clock(d.now(), d.start.Add(after)) }

// runsOut ends a turn at a limit that is over so long after the start.
func (d *quotaDesk) runsOut(cmd protocol.DispatchCommandParams, back time.Duration) {
	d.Helper()
	d.mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "You've hit your usage limit.", "resets_at": d.start.Add(back).Unix()}))
}

// hits does so where nobody takes over.
func (d *quotaDesk) hits(cmd protocol.DispatchCommandParams, back time.Duration) {
	d.Helper()
	d.runsOut(cmd, back)
	waitForCondition(d.T, 5*time.Second, func() bool { return d.h.AtRest(d.Context(), d.res.ThreadID) }, "the turn to end")
}

func (d *quotaDesk) runs(n int) protocol.DispatchCommandParams {
	d.Helper()
	cmd := d.mac.dispatched(n)
	d.mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-1"})
	return cmd
}

// told is the line at the last failure, in the conversation and in the one line of
// everything, and which button it has.
func (d *quotaDesk) told() stopping {
	d.Helper()
	var v struct {
		Stops    map[domain.MessageID]stopping `json:"stops"`
		Messages []domain.Message              `json:"messages"`
	}
	w := webCall(d.T, d.h, "GET", "/api/v1/threads/"+string(d.res.ThreadID), nil, nil)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		d.Fatalf("%d %s", w.Code, w.Body)
	}
	var here stopping
	for _, m := range v.Messages {
		if s, ok := v.Stops[m.ID]; ok {
			here = s
		}
	}
	rows := timelineOf(d.T, d.h, "").Rows
	k := len(rows) - 1
	for ; k >= 0 && rows[k].Kind != "failed"; k-- {
	}
	if k < 0 {
		d.Fatalf("the line of everything has no failure\n%s", reads(rows))
	}
	if there := *rows[k].Stop; there.Why != here.Why || there.Wait != here.Wait {
		d.Fatalf("the conversation says %+v, the line of everything %+v", here, there)
	}
	return here
}

func (d *quotaDesk) lanes() Progress {
	d.Helper()
	var p Progress
	w := webCall(d.T, d.h, "GET", "/api/v1/progress", nil, viaLocal)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil {
		d.Fatalf("%d %s", w.Code, w.Body)
	}
	return p
}

// noNeed is the button beside the line.
func (d *quotaDesk) noNeed(wait string, via func(*http.Request)) (int, string) {
	d.Helper()
	w := webCall(d.T, d.h, "DELETE", "/api/v1/threads/"+string(d.res.ThreadID)+"/wait/"+wait, nil, via)
	return w.Code, w.Body.String()
}

// Nobody else can do it, so it goes on when the quota is back: in the same
// conversation, with what it had, and as the owner's own work.
func TestAUsedUpQuotaGoesOnByItself(t *testing.T) {
	d := newQuotaDesk(t)
	d.begin(nil)
	d.step("trn_1", "command", "shell", "make part-1", "ok")
	d.hits(d.cmd, 2*time.Hour)

	s := d.told()
	if want := "额度用完了，约 " + d.at(2*time.Hour) + " 恢复，到点自己接着做"; s.Why != want || s.Next != "" || s.Wait == "" {
		t.Fatalf("it says %+v, want %q", s, want)
	}
	p := d.lanes()
	if len(p.Owner) != 0 || len(p.Waiting) != 1 || p.Waiting[0].Thread != d.res.ThreadID || p.Waiting[0].NextCheck == nil || !strings.Contains(p.Waiting[0].Detail, "到点自己接着做") {
		t.Fatalf("on the page of what goes on: %+v / %+v", p.Owner, p.Waiting)
	}
	d.later(119 * time.Minute)
	d.mac.noMore(1)

	d.later(2*time.Hour + time.Second)
	next := d.runs(2)
	if next.SessionID != d.cmd.SessionID || next.ResumeRef != "cli-1" || next.PermissionMode != d.cmd.PermissionMode || next.Harness != domain.HarnessCodex {
		t.Fatalf("went on in %+v", next)
	}
	if next.By != protocol.ByOwner || d.cmd.By != protocol.ByOwner {
		t.Fatalf("it was %q and is %q", d.cmd.By, next.By)
	}
	if !strings.Contains(next.UserPrompt, "整理值班手册") || !strings.Contains(next.UserPrompt, "额度恢复") {
		t.Fatalf("it is asked %q", next.UserPrompt)
	}
	if p := d.lanes(); len(p.Waiting) != 0 || len(p.Doing) != 1 {
		t.Fatalf("while it goes on: %+v / %+v", p.Waiting, p.Doing)
	}
	d.later(3 * time.Hour)
	d.mac.noMore(2)
	d.mac.done(next)
	d.later(4 * time.Hour)
	d.mac.noMore(2)

	v := openThread(t, d.h, d.res.ThreadID)
	if v.Thread.Status != "completed" || strings.Count(v.said(), "user: ") != 1 || !strings.Contains(v.said(), "system: 额度恢复了，接着做。") {
		t.Fatalf("%s\n%s", v.Thread.Status, v.said())
	}
	if rows := reads(timelineOf(t, d.h, "").Rows); strings.Count(rows, "整理值班手册") < 2 || strings.Contains(rows, "没做完") {
		t.Fatalf("its answer is not the answer to what he said\n%s", rows)
	}
}

// Whatever he does in the meantime is the end of it.
func TestWhatHeDoesMeanwhileIsTheEndOfTheWait(t *testing.T) {
	for name, does := range map[string]func(d *quotaDesk) (sent int){
		"说了话": func(d *quotaDesk) int {
			tell(d.T, d.h, d.res.ThreadID, "先看看别的", nil)
			d.mac.done(d.mac.dispatched(2))
			return 2
		},
		"停止": func(d *quotaDesk) int {
			mustStop(d.T, d.h, d.res.ThreadID, "到点不接着做了")
			return 1
		},
		"在这条里说「不用了」": func(d *quotaDesk) int { // what that means is up to the model that judges it
			sorted(d.T, d.h).says(decide.Stop, "", 1)
			tell(d.T, d.h, d.res.ThreadID, "不用了", nil)
			return 1
		},
		"在首页说「不用了」": func(d *quotaDesk) int {
			sorted(d.T, d.h).says(decide.Stop, "整理值班手册", 1)
			if res := sayOnWeb(viaLocal)(d.T, d.h, "", "手册那件不用了"); res.RouteAction != "stopped" || !strings.Contains(res.StatusText, "到点不接着做了") {
				d.Fatalf("%+v", res)
			}
			return 1
		},
		"/stop": func(d *quotaDesk) int {
			if res := sayOnWeb(viaLocal)(d.T, d.h, "", "/stop"); res.RouteAction != "stopped" || !strings.Contains(res.StatusText, "到点不接着做了") {
				d.Fatalf("%+v", res)
			}
			return 1
		},
		"不用了": func(d *quotaDesk) int {
			if code, body := d.noNeed(d.told().Wait, viaDomain); code != 200 || !strings.Contains(body, "到点不接着做了") {
				d.Fatalf("%d %s", code, body)
			}
			if s := d.told(); s.Wait != "" || strings.Contains(s.Why, "自己接着做") {
				d.Fatalf("it still says %+v", s)
			}
			if p := d.lanes(); len(p.Owner)+len(p.Waiting) != 0 {
				d.Fatalf("it is still there: %+v / %+v", p.Owner, p.Waiting)
			}
			if code, _ := d.noNeed("cmd_other", viaDomain); code != http.StatusConflict {
				d.Fatalf("something else was called off: %d", code)
			}
			return 1
		},
		"归档": func(d *quotaDesk) int {
			if w := webCall(d.T, d.h, "PATCH", "/api/v1/threads/"+string(d.res.ThreadID), map[string]any{"archived": true}, viaLocal); w.Code != 200 {
				d.Fatalf("%d %s", w.Code, w.Body)
			}
			return 1
		},
		"换别家": func(d *quotaDesk) int {
			tell(d.T, d.h, d.res.ThreadID, "继续", map[string]any{"node": "mac", "harness": "cc"})
			d.mac.done(d.mac.dispatched(2))
			return 2
		},
		"转到终端": func(d *quotaDesk) int {
			inTerminal(d.T, d.h, d.cmd, nil)
			return 1
		},
		"撤销它的改动": func(d *quotaDesk) int {
			d.mac.drop()
			d.mac.version = "test" // an older device cannot
			d.mac.connect()
			if w := webCall(d.T, d.h, "POST", "/api/v1/sessions/"+string(d.cmd.SessionID)+"/undo", map[string]any{"turn": "a1"}, viaLocal); w.Code != 200 {
				d.Fatalf("%d %s", w.Code, w.Body)
			}
			return 1
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newQuotaDesk(t)
			d.begin(nil)
			d.hits(d.cmd, 2*time.Hour)
			sent := does(d)
			d.later(2*time.Hour + time.Minute)
			d.mac.noMore(sent)
			if left, err := d.h.store.SystemStates(t.Context(), limitWaitKey); err != nil || len(left) != 0 {
				t.Fatalf("something is left of it: %v %v", left, err)
			}
		})
	}
}

// The wait is on record, and so is that it was over.
func TestTheWaitOutlastsARestart(t *testing.T) {
	d := newQuotaDesk(t)
	d.begin(nil)
	d.hits(d.cmd, 2*time.Hour)
	before := d.told()
	d.clocked(rebootHub(t, d.h, d.mac))
	if s := d.told(); s != before {
		t.Fatalf("it said %+v and says %+v", before, s)
	}
	d.later(time.Hour)
	d.mac.noMore(1)
	// Two looks at the same time are as good as one.
	d.mu.Lock()
	d.gone = 2*time.Hour + time.Second
	d.mu.Unlock()
	var both sync.WaitGroup
	for range 2 {
		both.Go(func() { goOnAfterLimit(t.Context(), d.h, d.res.ThreadID) })
	}
	both.Wait()
	next := d.runs(2)
	d.clocked(rebootHub(t, d.h, d.mac, next.SessionID))
	d.later(3 * time.Hour)
	d.mac.noMore(2)
	d.mac.done(next)
	d.later(4 * time.Hour)
	d.mac.noMore(2)
	if v := openThread(t, d.h, d.res.ThreadID); v.Thread.Status != "completed" {
		t.Fatalf("%s\n%s", v.Thread.Status, v.said())
	}
}

// Its device has to be there. It goes on as soon as that is back.
func TestTheWaitLastsUntilTheDeviceIsBack(t *testing.T) {
	d := newQuotaDesk(t)
	d.begin(nil)
	d.hits(d.cmd, 2*time.Hour)
	d.mac.drop()
	waitForCondition(t, 3*time.Second, func() bool { return !d.h.nodes.IsOnline(d.mac.id) }, "the device to go")
	d.later(3 * time.Hour)
	if s := d.told(); s.Why != "额度应该已经恢复，等设备 mac 连上就接着做" || s.Wait == "" {
		t.Fatalf("%+v", s)
	}
	d.mac.connect()
	if next := d.runs(2); next.SessionID != d.cmd.SessionID {
		t.Fatalf("went on in %s", next.SessionID)
	}
}

// One thing waits three times at most. Then he has to know why.
func TestOneThingWaitsThreeTimesAtMost(t *testing.T) {
	d := newQuotaDesk(t)
	d.begin(nil)
	cmd := d.cmd
	for round := 1; round <= 3; round++ {
		back := time.Duration(round) * 2 * time.Hour
		d.hits(cmd, back)
		if s := d.told(); s.Why != "额度用完了，约 "+d.at(back)+" 恢复，到点自己接着做" {
			t.Fatalf("round %d says %+v", round, s)
		}
		d.later(back + time.Second)
		cmd = d.runs(round + 1)
		if !strings.Contains(cmd.UserPrompt, "整理值班手册") || cmd.By != protocol.ByOwner {
			t.Fatalf("round %d asks %q for %q", round, cmd.UserPrompt, cmd.By)
		}
	}
	d.hits(cmd, 8*time.Hour)
	s := d.told()
	if !strings.Contains(s.Why, "已经自己等过 3 回") || s.Wait != "" || !strings.Contains(s.Next, "换个模型") {
		t.Fatalf("%+v", s)
	}
	p := d.lanes()
	if len(p.Waiting) != 0 || len(p.Owner) != 1 || !strings.Contains(p.Owner[0].Detail, "已经自己等过 3 回") {
		t.Fatalf("%+v / %+v", p.Owner, p.Waiting)
	}
	d.later(9 * time.Hour)
	d.mac.noMore(4)
	// What he asks for himself is another matter, and may wait again.
	tell(t, d.h, d.res.ThreadID, "继续", nil)
	d.hits(d.runs(5), 10*time.Hour)
	if s := d.told(); s.Wait == "" {
		t.Fatalf("%+v", s)
	}
}

// Nobody knows whether the push went through, so he is asked first.
func TestAQuotaDoesNotGoOnWithHalfAStep(t *testing.T) {
	for _, tier := range []string{"workhorse", ""} {
		t.Run("档位"+tier, func(t *testing.T) {
			d := newQuotaDesk(t)
			if d.begin(map[string]any{"tier": tier, "harness": "codex", "node": "mac"}); d.cmd.Harness != domain.HarnessCodex {
				t.Fatal(d.cmd.Harness)
			}
			d.step("trn_1", "command", "shell", "git push origin main", "running")
			d.hits(d.cmd, 2*time.Hour)
			if s := d.told(); s.Wait != "" || strings.Contains(s.Why, "自己接着做") {
				t.Fatalf("%+v", s)
			}
			said := openThread(t, d.h, d.res.ThreadID).said()
			if strings.Count(said, "「git push origin main」还没有结果，不知道做没做成。先核对一下，再说「继续」") != 1 {
				t.Fatal(said)
			}
			if p := d.lanes(); len(p.Owner) != 1 || len(p.Waiting) != 0 {
				t.Fatalf("%+v / %+v", p.Owner, p.Waiting)
			}
			d.later(3 * time.Hour)
			d.mac.noMore(1)
		})
	}
}

// It goes on with the narrower of what it had and what he allows by now.
func TestAfterTheQuotaTheNarrowerTierCounts(t *testing.T) {
	for _, c := range []struct{ then, now, want domain.PermissionMode }{
		{domain.PermAuto, domain.PermPlan, domain.PermPlan},
		{domain.PermPlan, domain.PermAuto, domain.PermPlan},
		{domain.PermAuto, domain.PermAuto, domain.PermAuto},
		{domain.PermAuto, domain.PermBypass, domain.PermAuto},
		{domain.PermPlan, domain.PermBypass, domain.PermPlan},
	} {
		t.Run(fmt.Sprintf("%s，现在 %s", c.then, c.now), func(t *testing.T) {
			d := newQuotaDesk(t)
			d.begin(map[string]any{"permission_mode": string(c.then)})
			d.hits(d.cmd, 2*time.Hour)
			if err := d.h.store.SetSystemState(t.Context(), tierKey(d.res.ThreadID), string(c.now)); err != nil {
				t.Fatal(err)
			}
			d.later(3 * time.Hour)
			if next := d.mac.dispatched(2); next.PermissionMode != c.want {
				t.Fatalf("it had %s, it is %s now, and it goes on in %s", c.then, c.now, next.PermissionMode)
			}
		})
	}
}

// Going on proves nothing that was not proved before.
func TestGoingOnIsAsMuchHisAsWhatItGoesOnWith(t *testing.T) {
	d := newQuotaDesk(t)
	d.begin(nil)
	d.hits(d.cmd, 2*time.Hour)
	d.later(3 * time.Hour)
	next := d.runs(2)
	turn, err := d.h.store.SpokenTurn(t.Context(), next.SessionID)
	if err != nil || !turn.Proved || turn.Entry != "web" || turn.Text != "整理值班手册" {
		t.Fatalf("%+v %v", turn, err)
	}
	last, _, err := d.h.store.LastTurn(t.Context(), d.res.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if by, err := d.h.store.SaidBy(t.Context(), last.Item.InputID); err != nil || by != itself {
		t.Fatalf("it is on record that %q said it, %v", by, err)
	}
	if spoke, err := d.h.store.OwnerSpoke(t.Context(), d.res.ThreadID, d.asked()); err != nil || spoke {
		t.Fatalf("it counts as something he said: %v %v", spoke, err)
	}

	d = newQuotaDesk(t)
	res, err := d.h.Send(t.Context(), SendRequest{Channel: "cli", Prompt: "整理值班手册", Tier: "workhorse", NodeName: "mac", by: speaker{Name: "cli"}})
	if err != nil {
		t.Fatal(err)
	}
	d.res, d.cmd = res, d.runs(1)
	if d.cmd.By != "" {
		t.Fatalf("a command counts as %q", d.cmd.By)
	}
	d.hits(d.cmd, 2*time.Hour)
	d.later(3 * time.Hour)
	next = d.runs(2)
	if next.By != "" {
		t.Fatalf("it is his by now: %q", next.By)
	}
	if turn, err := d.h.store.SpokenTurn(t.Context(), next.SessionID); err != nil || turn.Proved || turn.Entry != "" {
		t.Fatalf("%+v %v", turn, err)
	}
	if last, _, err = d.h.store.LastTurn(t.Context(), d.res.ThreadID); err != nil || last.Item.Proved {
		t.Fatalf("%+v %v", last.Item, err)
	}
	if by, err := d.h.store.SaidBy(t.Context(), last.Item.InputID); err != nil || by != "cli" {
		t.Fatalf("it is on record that %q said it, %v", by, err)
	}
}

// asked is the first message of the conversation.
func (d *quotaDesk) asked() domain.MessageID {
	d.Helper()
	return openThread(d.T, d.h, d.res.ThreadID).Messages[0].ID
}

// What he added while it worked waits with it, and comes after it.
func TestWhatHeAddedComesAfterTheQuotaToo(t *testing.T) {
	// Claude hears nothing while it works.
	onClaude := func() *quotaDesk {
		d := newQuotaDesk(t)
		d.res = mustSend(t, d.h, map[string]any{"prompt": "整理值班手册", "harness": "cc", "node": "mac"})
		d.cmd = d.runs(1)
		return d
	}
	d := onClaude()
	tell(t, d.h, d.res.ThreadID, "顺便把标题改短", nil)
	d.hits(d.cmd, 2*time.Hour)
	d.mac.noMore(1)
	wantWaiting(t, d.h, d.res.ThreadID, "held", "", "顺便把标题改短")
	d.later(3 * time.Hour)
	next := d.runs(2)
	if strings.Contains(next.UserPrompt, "标题") {
		t.Fatalf("it is asked %q", next.UserPrompt)
	}
	d.mac.done(next)
	if after := d.mac.dispatched(3); after.UserPrompt != "顺便把标题改短" {
		t.Fatalf("then came %q", after.UserPrompt)
	}

	// Without the wait it is up to him, as ever.
	d = onClaude()
	tell(t, d.h, d.res.ThreadID, "顺便把标题改短", nil)
	d.hits(d.cmd, 2*time.Hour)
	if code, body := d.noNeed(d.told().Wait, viaLocal); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	waitForCondition(t, 5*time.Second, func() bool {
		left := waitingIn(t, d.h, d.res.ThreadID)
		return len(left) == 1 && left[0].Status == store.FollowupUnsent
	}, "it to be given back to him")
	wantWaiting(t, d.h, d.res.ThreadID, store.FollowupUnsent, "", "顺便把标题改短")
	d.mac.noMore(1)
}

// An executor rests for as long as it says, and a minute if it does not say. Where
// only one of its models is used up, the others go on.
func TestAnExecutorRestsUntilItsQuotaIsBack(t *testing.T) {
	d := newQuotaDesk(t)
	rests := func(after time.Duration) bool {
		d.mu.Lock()
		d.gone = after
		d.mu.Unlock()
		return d.h.circuit.IsBlocked(d.mac.id, domain.HarnessCodex)
	}
	d.begin(nil)
	d.hits(d.cmd, 2*time.Hour)
	if !rests(119*time.Minute) || rests(2*time.Hour+time.Second) {
		t.Error("it does not rest until the quota is back")
	}
	rests(0)
	d.mac.drop()
	d.mac.connect()
	if !rests(time.Hour) {
		t.Error("a device that was away for a moment has no more quota than before")
	}
	rests(0)
	d.h.circuit.ResetNode(d.mac.id)
	turns := 1
	for name, p := range map[string]map[string]any{"没报": {}, "只有一个模型": {"resets_at": d.start.Add(2 * time.Hour).Unix(), "resets_for": "Opus"}} {
		res := mustSend(t, d.h, map[string]any{"prompt": name, "tier": "workhorse"})
		turns++
		cmd := d.mac.dispatched(turns)
		p["error_class"], p["message"] = domain.ErrQuotaExhaust, "limit"
		d.mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, p))
		waitForCondition(t, 5*time.Second, func() bool { return d.h.AtRest(t.Context(), res.ThreadID) }, "the turn to end")
		if !rests(59*time.Second) || rests(61*time.Second) {
			t.Errorf("%s: it does not rest for a minute", name)
		}
		rests(0)
		d.h.circuit.ResetNode(d.mac.id)
	}
}

// In Feishu it is the same: the line, the button, and the answer under his message.
func TestFeishuWaitsForTheQuotaToo(t *testing.T) {
	for _, what := range []string{"到点", "不用了", "重启后到点", "重启后不用了"} {
		t.Run(what, func(t *testing.T) {
			h, mac, mock := feishuDesk(t)
			inSettings(t, h, "auto")
			d := &quotaDesk{relay: &relay{T: t, h: h, mac: mac}, start: time.Now()}
			d.clocked(h)
			d.res = tellFeishu(t, h, "om_a", "整理值班手册")
			cmd := mac.dispatched(1)
			mac.works(cmd, "cli-1")
			mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "limit", "resets_at": d.start.Add(2 * time.Hour).Unix()}))
			line := "额度用完了，约 " + d.at(2*time.Hour) + " 恢复，到点自己接着做"
			waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_a"), line) }, "the line to reach Feishu")
			card := mock.under("om_a")
			if strings.Contains(card, "没做完") || strings.Contains(card, "执行失败") || strings.Contains(card, "重试") || !strings.Contains(card, "不用了") {
				t.Fatalf("the card reads\n%s", card)
			}
			waitForCondition(t, 5*time.Second, func() bool { return len(must(h.store.ListOutbox(t.Context(), "sent"))) == 1 }, "that to be on record")
			if strings.HasPrefix(what, "重启后") {
				h = rebootHub(t, h, mac)
				d.clocked(h)
			}
			buttons := mock.buttons("no_need")
			if len(buttons) == 0 {
				t.Fatal("there is no button")
			}
			if strings.HasSuffix(what, "不用了") {
				if said := tap(t, h, "om_card", buttons[0]).Toast.Content; said != "好，到点不接着做了。" {
					t.Fatalf("it says %q", said)
				}
				d.later(3 * time.Hour)
				mac.noMore(1)
				if said := tap(t, h, "om_card", buttons[0]).Toast.Content; said != "它已经不在等额度了。" {
					t.Fatalf("again it says %q", said)
				}
				return
			}
			h.StartOutboxWorker(t.Context()) // sends what is done before its card is there
			t.Cleanup(h.StopOutboxWorker)
			d.later(3 * time.Hour)
			next := mac.dispatched(2)
			if next.SessionID != cmd.SessionID || next.By != cmd.By {
				t.Fatalf("%+v", next)
			}
			waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.shows("card_ck_1"), "已经接着做") }, "the first card to say that it goes on")
			if card = mock.shows("card_ck_1"); strings.Contains(card, "到点自己接着做") || strings.Contains(card, "不用了") {
				t.Fatalf("the first card still reads\n%s", card)
			}
			mac.answers(next, "值班手册理好了")
			waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_a"), "值班手册理好了") }, "the answer to reach Feishu")
			if cards, _ := mock.repliesTo("om_a"); len(cards) != 2 || strings.Contains(mock.shows("card_ck_1"), "值班手册理好了") {
				t.Fatalf("%d cards are under his message, and the answer is to have one of its own", len(cards))
			}
		})
	}
}

// The card that says when it goes on, with a button against that, says so no longer than
// it is true, however he ended it and whichever kind of card it is.
func TestTheCardOfAWaitThatIsOver(t *testing.T) {
	for name, over := range map[string]struct {
		does func(d *quotaDesk)
		says string
	}{
		"到点":       {func(d *quotaDesk) { d.later(3 * time.Hour); d.mac.dispatched(2) }, "额度恢复了，已经接着做，结果在下面一条。"},
		"在飞书里说了别的": {func(d *quotaDesk) { tellFeishu(d.T, d.h, "om_b", "先看看别的"); d.mac.dispatched(2) }, "不等额度了，到点不自己接着做。"},
		"在网页上点了不用了": {func(d *quotaDesk) {
			if code, body := d.noNeed(d.told().Wait, viaLocal); code != 200 {
				d.Fatalf("%d %s", code, body)
			}
		}, "不等额度了，到点不自己接着做。"},
	} {
		for _, kind := range []string{"有进度的卡片", "建不了卡片实体", "不看过程"} {
			t.Run(name+"，"+kind, func(t *testing.T) {
				mock := newMockFeishuOpenAPI(t)
				if kind == "建不了卡片实体" {
					mock.cardKitCreateCode = 99991672
				}
				h, _ := setupFeishuLiveHub(t, mock, kind != "不看过程")
				inSettings(t, h, "auto")
				t.Cleanup(func() { h.StopFeishu(context.Background()) })
				h.nodes.DisconnectNode("nod_test")
				mac := newStopDevice(t, h, "mac")
				d := &quotaDesk{relay: &relay{T: t, h: h, mac: mac}, start: time.Now()}
				d.clocked(h)
				letHimIn(t, h)
				h.StartOutboxWorker(t.Context())
				t.Cleanup(h.StopOutboxWorker)
				d.res = tellFeishu(t, h, "om_a", "整理值班手册")
				cmd := mac.dispatched(1)
				mac.works(cmd, "cli-1")
				mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "目录理好了，正文还差两章"}))
				d.hits(cmd, 2*time.Hour)
				reads := func() string { // what the first card says by now
					if cards, _ := mock.repliesTo("om_a"); len(cards) == 0 {
						return ""
					} else if kind == "有进度的卡片" {
						return mock.shows("card_ck_1")
					} else if later := mock.rewritten()["om_srv_1"]; len(later) > 0 {
						return later[len(later)-1]
					} else {
						return cardWords(cards[0])
					}
				}
				waitForCondition(t, 5*time.Second, func() bool {
					return strings.Contains(reads(), goesOnThen) && len(must(h.store.ListOutbox(t.Context(), "sent"))) == 1
				}, "the line to reach Feishu")
				if card := reads(); !strings.Contains(card, "不用了") {
					t.Fatalf("it has no button\n%s", card)
				}
				over.does(d)
				waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(reads(), over.says) }, "the card to say so")
				if card := reads(); strings.Contains(card, goesOnThen) || strings.Contains(card, "不用了") || !strings.Contains(card, "目录理好了，正文还差两章") {
					t.Fatalf("it reads\n%s", card)
				}
			})
		}
	}
}

// A conversation may have an answer in Feishu, and go on from the page. That card says
// nothing of the wait, so nothing is changed about it.
func TestTheCardOfAnAnswerStaysAsItIs(t *testing.T) {
	for _, kind := range []string{"有进度的卡片", "不看过程"} {
		t.Run(kind, func(t *testing.T) {
			mock := newMockFeishuOpenAPI(t)
			h, _ := setupFeishuLiveHub(t, mock, kind != "不看过程")
			inSettings(t, h, "auto")
			t.Cleanup(func() { h.StopFeishu(context.Background()) })
			h.nodes.DisconnectNode("nod_test")
			mac := newStopDevice(t, h, "mac")
			d := &quotaDesk{relay: &relay{T: t, h: h, mac: mac}, start: time.Now()}
			d.clocked(h)
			letHimIn(t, h)
			h.StartOutboxWorker(t.Context())
			t.Cleanup(h.StopOutboxWorker)
			d.res = tellFeishu(t, h, "om_a", "值班手册在哪")
			cmd := mac.dispatched(1)
			mac.works(cmd, "cli-1")
			mac.answers(cmd, "在 docs 目录里")
			waitForCondition(t, 5*time.Second, func() bool {
				return strings.Contains(mock.under("om_a"), "在 docs 目录里") && len(must(h.store.ListOutbox(t.Context(), "sent"))) == 1
			}, "the answer to reach Feishu")
			rests(t, h, d.res.ThreadID)
			time.Sleep(300 * time.Millisecond)
			was, calls := mock.under("om_a"), len(mock.snapshotCalls())
			tell(t, h, d.res.ThreadID, "整理一下", nil)
			d.hits(d.runs(2), 2*time.Hour)
			if s := d.told(); s.Wait == "" {
				t.Fatalf("%+v", s)
			}
			tell(t, h, d.res.ThreadID, "先看看别的", nil)
			d.hits(d.runs(3), 3*time.Hour)
			d.later(4 * time.Hour)
			d.mac.dispatched(4)
			time.Sleep(300 * time.Millisecond) // nobody waits for Feishu
			if now := mock.under("om_a"); now != was || len(mock.snapshotCalls()) != calls {
				t.Fatalf("it was\n%s\nand is\n%s", was, now)
			}
		})
	}
}

// Its card may open only after the turn has ended. It looks like that from the first moment.
func TestTheCardOfAWaitNeverSaysThatItFailed(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	inSettings(t, h, "auto")
	open := make(chan struct{})
	mock.mu.Lock()
	mock.slow, mock.until = "/messages/om_a/reactions", open
	mock.mu.Unlock()
	res := tellFeishu(t, h, "om_a", "整理值班手册")
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "limit", "resets_at": time.Now().Add(2 * time.Hour).Unix()}))
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the turn to end")
	close(open)
	waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_a"), "到点自己接着做") }, "the line to reach Feishu")
	for _, c := range mock.snapshotCalls() {
		if strings.Contains(c.Body, "执行失败") || strings.Contains(c.Body, "重试") {
			t.Fatalf("%s %s\n%s", c.Method, c.Path, cardWords(c.Body))
		}
	}
}

// What a device tells of its quotas is kept for the page as it was told.
func TestThePageShowsTheQuotasAsTheyWereTold(t *testing.T) {
	d := newQuotaDesk(t)
	type quota struct {
		Harness string `json:"harness"`
		Told    []struct {
			Name     string     `json:"name"`
			Used     *float64   `json:"used"`
			ResetsAt *time.Time `json:"resets_at"`
			At       time.Time  `json:"at"`
		} `json:"told"`
	}
	page := func() map[string]quota {
		var list []quota
		w := webCall(t, d.h, "GET", "/api/v1/telemetry/quotas", nil, viaLocal)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		all := map[string]quota{}
		for _, q := range list {
			all[q.Harness] = q
		}
		return all
	}
	d.begin(nil)
	if q := page()["codex"]; q.Harness == "" || len(q.Told) != 0 {
		t.Fatalf("nothing was told yet: %+v", q)
	}
	tells := func(sid domain.SessionID, windows ...map[string]any) {
		d.mac.event(sid, protocol.EventQuotaReported, map[string]any{"windows": windows})
	}
	back := d.start.Add(3 * time.Hour).Unix()
	tells(d.cmd.SessionID, map[string]any{"name": "primary", "minutes": 300, "used": 0.4, "resets_at": back}, map[string]any{"name": "secondary", "minutes": 10080, "used": 0.1, "resets_at": back + 86400})
	d.mu.Lock()
	d.gone = time.Minute
	d.mu.Unlock()
	tells(d.cmd.SessionID, map[string]any{"name": "primary", "minutes": 300, "used": 0.55, "resets_at": back})
	q := page()["codex"]
	if len(q.Told) != 2 || q.Told[0].Name != "primary" || *q.Told[0].Used != 0.55 || q.Told[0].ResetsAt.Unix() != back || q.Told[0].At.Sub(d.start) < time.Minute || q.Told[1].At.Sub(d.start) >= time.Minute {
		t.Fatalf("%+v", q)
	}
	// Without a ratio it tells no more than that the window is there.
	tells(d.cmd.SessionID, map[string]any{"name": "primary", "minutes": 300, "resets_at": back})
	if q = page()["codex"]; len(q.Told) != 2 || q.Told[0].Used == nil || *q.Told[0].Used != 0.55 {
		t.Fatalf("%+v", q)
	}
	// After that time it is another window, and nobody knows what is used of it.
	tells(d.cmd.SessionID, map[string]any{"name": "primary", "minutes": 300, "resets_at": back + 18000})
	if q = page()["codex"]; q.Told[0].Used != nil || q.Told[0].ResetsAt.Unix() != back+18000 {
		t.Fatalf("%+v", q)
	}
	if all := page(); all["cc"].Harness == "" || len(all["cc"].Told) != 0 {
		t.Fatalf("Claude has told nothing: %+v", all["cc"])
	}
}

// Some turns have rules of their own for what comes after a failure, or nothing to wait for.
func TestOnlyWhatHeAskedForWaits(t *testing.T) {
	limit := map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "limit"}
	for name, c := range map[string]struct {
		sql string // makes the turn one of those
		end map[string]any
	}{
		"别人说的":    {`UPDATE instructions SET item=json_set(item,'$.others',json('true'))`, limit},
		"定时任务的一轮": {`UPDATE instructions SET item=json_set(item,'$.firing',json('{"trigger_id":"trg_1"}'))`, limit},
		"事项的一步":   {`UPDATE instructions SET source='mission'`, limit},
		"限流，几秒就好": {"", map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}},
		"没报几点恢复":  {"", map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "limit", "resets_at": 0}},
	} {
		t.Run(name, func(t *testing.T) {
			d := newQuotaDesk(t)
			newGoal(t, d.h, "写季度总结", viaLocal)
			d.begin(nil)
			if c.sql != "" {
				if _, err := d.h.store.Writer().ExecContext(t.Context(), c.sql); err != nil {
					t.Fatal(err)
				}
			}
			end := map[string]any{"resets_at": d.start.Add(2 * time.Hour).Unix()}
			maps.Copy(end, c.end)
			d.mac.event(d.cmd.SessionID, protocol.EventSessionError, ending(d.cmd, end))
			waitForCondition(t, 5*time.Second, func() bool { return d.h.AtRest(t.Context(), d.res.ThreadID) }, "the turn to end")
			if waits, err := limitWaits(t.Context(), d.h); err != nil || len(waits) != 0 {
				t.Fatalf("it waits: %+v %v", waits, err)
			}
			d.later(3 * time.Hour)
			d.mac.noMore(1)
		})
	}
}

// Without limits nothing begins that he does not look at. It stops and says when the
// quota is back, as before, and he goes on with it himself.
func TestFullAccessDoesNotGoOnAfterALimit(t *testing.T) {
	d := newQuotaDesk(t)
	d.begin(nil)
	d.mac.done(d.cmd)
	rests(t, d.h, d.res.ThreadID)
	tell(t, d.h, d.res.ThreadID, "放开了做", picks(domain.PermBypass))
	cmd := d.runs(2)
	if cmd.PermissionMode != domain.PermBypass {
		t.Fatal(cmd.PermissionMode)
	}
	d.hits(cmd, 2*time.Hour)
	if s := d.told(); s.Wait != "" || s.Why != "额度用完了，约 "+d.at(2*time.Hour)+" 恢复" || !strings.Contains(s.Next, "继续") || !strings.Contains(s.Next, "本轮选择了「完全放开」，不会自动重试") {
		t.Fatalf("%+v", s)
	}
	if p := d.lanes(); len(p.Owner) != 1 || len(p.Waiting) != 0 {
		t.Fatalf("%+v / %+v", p.Owner, p.Waiting)
	}
	d.later(3 * time.Hour)
	d.mac.noMore(2)
}

func TestFullQuotaExplainsTheOwnersChoice(t *testing.T) {
	d := &quotaDesk{relay: newRelay(t), start: time.Now()}
	letHimIn(t, d.h)
	d.clocked(d.h)
	d.begin(nil)
	if d.cmd.PermissionMode != domain.PermBypass || d.cmd.By != protocol.ByOwner {
		t.Fatal("expected a new owner conversation with implicit Full Access")
	}
	d.hits(d.cmd, 2*time.Hour)
	stop := d.told()
	if stop.Wait != "" || strings.Count(stop.Next, "不会自动重试") != 1 || strings.Count(stop.Next, "继续") != 1 {
		t.Fatalf("wrong next step: %s", stop.Next)
	}
	rows := timelineOf(t, d.h, "").Rows
	if got := rows[len(rows)-1].Stop; got == nil || got.Next != stop.Next {
		t.Fatal("the timeline did not show the same next step")
	}
	viewer := webCall(t, d.h, "GET", "/api/v1/threads/"+string(d.res.ThreadID), nil, noOwner)
	if viewer.Code != http.StatusOK || strings.Contains(viewer.Body.String(), "不会自动重试") {
		t.Fatalf("owner advice on the read-only view: HTTP %d", viewer.Code)
	}
	say.Use("en")
	t.Cleanup(func() { say.Use("") })
	if got := d.told(); !strings.Contains(got.Next, "won't retry automatically") || !strings.Contains(got.Next, "continue") {
		t.Fatalf("English next step: %s", got.Next)
	}
	say.Use("")
	d.later(3 * time.Hour)
	d.mac.noMore(1)
	tell(t, d.h, d.res.ThreadID, "继续", nil)
	if cmd := d.runs(2); cmd.ThreadID != d.res.ThreadID || cmd.PermissionMode != domain.PermBypass {
		t.Fatal("manual continuation lost the thread or its tier")
	}
}

func TestFullQuotaInPrivateFeishu(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	d := &quotaDesk{relay: &relay{T: t, h: h, mac: mac}, start: time.Now()}
	d.clocked(h)
	d.res = tellFeishu(t, h, "om_full", "整理值班手册")
	cmd := d.runs(1)
	if cmd.PermissionMode != domain.PermBypass || cmd.By != protocol.ByOwner {
		t.Fatal("the private conversation did not use the owner default")
	}
	d.hits(cmd, 2*time.Hour)
	waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_full"), "不会自动重试") }, "the private quota notice")
	if text := mock.under("om_full"); !strings.Contains(text, "说「继续」") || strings.Contains(text, "到点自己接着做") || strings.Contains(text, "不用了") {
		t.Fatal("the private card did not distinguish a manual retry from a wait")
	}
	last, _, err := h.store.LastTurn(t.Context(), d.res.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if replay, _ := howItEnded(t.Context(), h, domain.Message{ID: last.Item.InputID, ThreadID: d.res.ThreadID}); strings.Count(replay, "不会自动重试") != 1 || !strings.Contains(replay, "说「继续」") {
		t.Fatal("reopening the private card lost the advice")
	}
	d.later(3 * time.Hour)
	mac.noMore(1)
}

func TestFullQuotaDoesNotMislabelRestrictedOrMixedWork(t *testing.T) {
	for _, source := range []string{"read-only", "workspace", "mixed", "external"} {
		t.Run(source, func(t *testing.T) {
			d := &quotaDesk{relay: newRelay(t), start: time.Now()}
			d.clocked(d.h)
			d.begin(nil)
			ctx := t.Context()
			switch source {
			case "read-only", "workspace":
				seen := map[string]string{"read-only": "plan", "workspace": ""}
				d.mac.event(d.cmd.SessionID, protocol.EventSessionStarted, ending(d.cmd, map[string]any{"cli_session_ref": "cli-1", "permission_mode": seen[source]}))
			case "mixed":
				th := must(d.h.store.GetThread(ctx, d.res.ThreadID))
				word := must(d.h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: d.cmd.SessionID, SenderType: "user", Direction: "inbound", Content: "一起核对"}))
				if err := d.h.store.MarkSaidBy(ctx, word.ID, "principal:guest"); err != nil {
					t.Fatal(err)
				}
			case "external":
				th := must(d.h.store.GetThread(ctx, d.res.ThreadID))
				if err := d.h.store.SetChatTrustDomain(ctx, th.ChatID, "ext:group", nil); err != nil {
					t.Fatal(err)
				}
			}
			d.hits(d.cmd, 2*time.Hour)
			view := webCall(t, d.h, "GET", "/api/v1/threads/"+string(d.res.ThreadID), nil, nil)
			if view.Code != http.StatusOK || !strings.Contains(view.Body.String(), "额度用完了") || strings.Contains(view.Body.String(), "不会自动重试") {
				t.Fatalf("wrong scope of the quota advice: HTTP %d", view.Code)
			}
		})
	}
}

// What cannot be true counts as nothing said, and the way it was without that is what he
// gets: no wait, a minute of rest for the executor, and pages that open.
func TestATimeThatCannotBeTrueIsNoTime(t *testing.T) {
	now := time.Now()
	for name, at := range map[string]int64{
		"毫秒": now.Add(2 * time.Hour).UnixMilli(), "九天后": now.Add(9 * 24 * time.Hour).Unix(), "二十年后": now.AddDate(20, 0, 0).Unix(),
		"昨天": now.Add(-24 * time.Hour).Unix(), "负数": -1, "最大": 1<<63 - 1,
	} {
		t.Run(name, func(t *testing.T) {
			d := newQuotaDesk(t)
			d.begin(nil)
			d.mac.event(d.cmd.SessionID, protocol.EventSessionError, ending(d.cmd, map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "limit", "resets_at": at}))
			waitForCondition(t, 5*time.Second, func() bool { return d.h.AtRest(t.Context(), d.res.ThreadID) }, "the turn to end")
			d.opens()
			if s := d.told(); s.Wait != "" || s.Why != "额度用完了" || s.Next == "" {
				t.Errorf("it says %+v", s)
			}
			if !d.h.circuit.IsBlocked(d.mac.id, domain.HarnessCodex) {
				t.Error("the executor does not rest at all")
			}
			d.later(61 * time.Second)
			if d.h.circuit.IsBlocked(d.mac.id, domain.HarnessCodex) {
				t.Error("it rests for longer than a minute")
			}
			d.mac.noMore(1)
		})
	}
	// A week is what the longest of their windows takes.
	d := newQuotaDesk(t)
	d.begin(nil)
	d.hits(d.cmd, 7*24*time.Hour)
	if s := d.told(); s.Wait == "" || !strings.Contains(s.Why, d.at(7*24*time.Hour)) {
		t.Fatalf("%+v", s)
	}
}

// opens looks at all that is read of a wait.
func (d *quotaDesk) opens() {
	d.Helper()
	for _, page := range []string{"progress", "timeline", "threads", "nodes", "threads/" + string(d.res.ThreadID), "telemetry/quotas"} {
		if w := webCall(d.T, d.h, "GET", "/api/v1/"+page, nil, viaLocal); w.Code != 200 || w.Body.Len() > 0 && !json.Valid(w.Body.Bytes()) {
			d.Errorf("%s: %d %s", page, w.Code, w.Body)
		}
	}
}

// One record that nobody can read is no reason to show nothing at all. The others count,
// and it is gone without him saying anything.
func TestARecordOfAWaitThatNobodyCanRead(t *testing.T) {
	for name, raw := range map[string]string{
		"写坏了": `{"turn":"cmd_`, "时间太远": `{"turn":"%s","until":"58957-03-01T00:00:00Z","round":1}`, "不是对象": `[]`, "空的": ``,
	} {
		t.Run(name, func(t *testing.T) {
			d := newQuotaDesk(t)
			d.begin(nil)
			d.mac.event(d.cmd.SessionID, protocol.EventSessionError, ending(d.cmd, map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "limit"}))
			waitForCondition(t, 5*time.Second, func() bool { return d.h.AtRest(t.Context(), d.res.ThreadID) }, "the turn to end")
			other := mustSend(t, d.h, map[string]any{"prompt": "写周报", "harness": "codex", "node": "mac"})
			d.hits(d.runs(2), 2*time.Hour)
			waitForCondition(t, 5*time.Second, func() bool { return d.h.AtRest(t.Context(), other.ThreadID) }, "the other one to end")
			for id, raw := range map[domain.ThreadID]string{d.res.ThreadID: strings.ReplaceAll(raw, "%s", d.cmd.CommandID), "thr_gone": `{"turn":"cmd_gone"}`} {
				if err := d.h.store.SetSystemState(t.Context(), limitWaitKey+string(id), raw); err != nil {
					t.Fatal(err)
				}
			}
			d.opens()
			if p := d.lanes(); len(p.Waiting) != 1 || p.Waiting[0].Thread != other.ThreadID {
				t.Fatalf("%+v", p.Waiting)
			}
			d.later(time.Second)
			if left, err := d.h.store.SystemStates(t.Context(), limitWaitKey); err != nil || len(left) != 1 || left[string(other.ThreadID)] == "" {
				t.Fatalf("%v %v", left, err)
			}
			d.mac.noMore(2)
		})
	}
}

// It has asked him before it ran out. His answer comes first, and what is done with it may
// wait like anything else.
func TestAnOpenQuestionComesBeforeTheWait(t *testing.T) {
	d := newQuotaDesk(t)
	d.begin(nil)
	putsQuestion(t, d.h, d.cmd, d.mac.id, threeWays)
	d.hits(d.cmd, 2*time.Hour)
	if s := d.told(); s.Wait != "" || strings.Contains(s.Why, "自己接着做") {
		t.Fatalf("%+v", s)
	}
	if p := d.lanes(); len(p.Waiting) != 0 || len(p.Owner) != 1 || p.Owner[0].Choice == nil {
		t.Fatalf("%+v / %+v", p.Owner, p.Waiting)
	}
	d.later(3 * time.Hour)
	d.mac.noMore(1)
	c, err := openChoice(t.Context(), d.h, d.res.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if w := webCall(t, d.h, "POST", "/api/v1/choices/"+c.ID+"/pick", map[string]any{"option": 1}, viaLocal); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	cmd := d.runs(2)
	if !strings.Contains(cmd.UserPrompt, "先发一版") {
		t.Fatalf("it is told %q", cmd.UserPrompt)
	}
	d.hits(cmd, 5*time.Hour)
	if s := d.told(); s.Wait == "" {
		t.Fatalf("%+v", s)
	}

	// He has put the question off. That holds for what depends on it.
	d = newQuotaDesk(t)
	d.begin(nil)
	putsQuestion(t, d.h, d.cmd, d.mac.id, threeWays)
	if c, err = openChoice(t.Context(), d.h, d.res.ThreadID); err != nil {
		t.Fatal(err)
	}
	if w := webCall(t, d.h, "POST", "/api/v1/choices/"+c.ID+"/dismiss", nil, viaLocal); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	d.hits(d.cmd, 2*time.Hour)
	if s := d.told(); s.Wait != "" {
		t.Fatalf("%+v", s)
	}
}

// Another executor may take over what went on by itself. That is the same round.
func TestTheWaitsCountWhoeverTakesOver(t *testing.T) {
	d := newQuotaDesk(t, map[string]any{"harness": "cc"})
	d.begin(nil)
	back, sent, on := time.Duration(0), 1, d.cmd
	for round := 1; round <= limitWaitMost+1; round++ {
		back += 2 * time.Hour
		first := on.Harness
		d.runsOut(on, back)
		sent++
		if on = d.runs(sent); on.Harness == first || !strings.Contains(on.UserPrompt, "整理值班手册") {
			t.Fatalf("round %d: %s took over from %s and is asked %q", round, on.Harness, first, on.UserPrompt)
		}
		d.hits(on, back)
		s := d.told()
		if round > limitWaitMost {
			if s.Wait != "" || !strings.Contains(s.Why, "已经自己等过 3 回") {
				t.Fatalf("%+v", s)
			}
			break
		}
		if s.Wait == "" {
			t.Fatalf("round %d: %+v", round, s)
		}
		d.later(back + time.Second)
		sent++
		if on = d.runs(sent); !strings.Contains(on.UserPrompt, "整理值班手册") || on.By != protocol.ByOwner {
			t.Fatalf("round %d goes on with %q for %q", round, on.UserPrompt, on.By)
		}
	}
	d.later(back + 3*time.Hour)
	d.mac.noMore(sent)
}

// Where a sentence went to the device that has its repository, Alex said it there anew. It
// is his sentence still, and is answered where he said it.
func TestAWaitIsAboutHisSentenceWhereverItWent(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	inSettings(t, h, "auto")
	far := newStopDevice(t, h, "far", func(d *stopDevice, _ *domain.Node) { d.dirs = []string{"/work/todo-cli"} })
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{far: {checkout("/work/todo-cli", "")}})
	if _, err := h.UpdateRuntimeConfig(t.Context(), domain.RuntimeConfig{DefaultNode: "mac"}); err != nil {
		t.Fatal(err)
	}
	d := &quotaDesk{relay: &relay{T: t, h: h, mac: far}, start: time.Now()}
	d.clocked(h)
	h.StartOutboxWorker(t.Context())
	t.Cleanup(h.StopOutboxWorker)
	d.res = tellFeishu(t, h, "om_work", "todo-cli 里最大的文件是哪个")
	first := mac.dispatched(1)
	goesTo(t, h, first, "todo-cli")
	mac.answers(first, "换到 far 上接着做。")
	cmd := far.dispatched(1)
	far.works(cmd, "cli-1")
	d.hits(cmd, 2*time.Hour)
	waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_work"), goesOnThen) }, "the line to reach Feishu")
	waitForCondition(t, 5*time.Second, func() bool { return len(must(h.store.ListOutbox(t.Context(), "sent"))) == 1 }, "that to be on record")
	d.later(3 * time.Hour)
	next := far.dispatched(2)
	if next.SessionID != cmd.SessionID || !strings.Contains(next.UserPrompt, "最大的文件是哪个") {
		t.Fatalf("%+v", next)
	}
	waitForCondition(t, 5*time.Second, func() bool { return !strings.Contains(mock.under("om_work"), goesOnThen) }, "the first card to be rewritten")
	far.answers(next, "是 store.go")
	waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_work"), "是 store.go") }, "the answer to reach Feishu")
}
