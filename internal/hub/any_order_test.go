package hub

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// aGoal is a goal of the owner's and the conversations about it.
type aGoal struct {
	mid  domain.MissionID
	tids []domain.ThreadID
	told []string // the files he heard would stay uncommitted if he called it done
}

// world is a site that keeps account, apart from Alex, of what is not committed.
type world struct {
	*site
	rnd   *rand.Rand
	steps []string
	goals []*aGoal
	n     int
	said  []string
	taken map[string]domain.ThreadID // sentences that Alex took, and where they were said
	made  map[string]bool            // changed by a turn, and since then neither committed nor put back
	left  map[string]bool            // of these, the ones he said to leave as they are
	lets  map[string]bool            // he has said that these may be committed, whoever wrote them
	his   map[string]string          // what he last wrote there himself
	half  map[string]bool            // he wrote there while it was nobody else's, and has not committed it
	stops map[*aTurn]bool            // turns he has stopped
	owed  []atEnd                    // told of when the device is back
}

// atEnd is what the device found at the end of a turn while it was away.
type atEnd struct {
	did   []string // changed by the turn
	clean []string // changed before, and committed or put back by then. Whoever writes there later is not Alex
}

func newWorld(t *testing.T, seed uint64) *world {
	return &world{site: newSite(t), rnd: rand.New(rand.NewPCG(seed, 1)), made: map[string]bool{}, left: map[string]bool{}, lets: map[string]bool{}, his: map[string]string{}, half: map[string]bool{}, taken: map[string]domain.ThreadID{}, stops: map[*aTurn]bool{}}
}

func (w *world) note(format string, args ...any) {
	at := ""
	for _, g := range w.goals {
		at += "[" + w.state(g.mid) + "] "
	}
	w.steps = append(w.steps, at+strings.TrimSpace(fmt.Sprintf(format, args...)))
}

// state is where a goal stands, in the words of the page.
func (w *world) state(mid domain.MissionID) string {
	lane, phase, _, _ := w.shows(mid)
	if u := w.control(mid).Uncommitted; u != nil && u.Hold != "" {
		phase += "/" + string(u.Hold)
	}
	return lane + " " + phase
}

func (w *world) fail(format string, args ...any) {
	w.t.Helper()
	for _, g := range w.goals {
		lane, phase, detail, _ := w.shows(g.mid)
		c := w.control(g.mid)
		w.t.Logf("%s：%s · %s · %s\n  记录 %+v\n  阶段 %s 做完=%v 停在 %v", g.mid, lane, phase, detail, c.Uncommitted, c.Phase, missionStatus(w.t, w.h, g.mid), c.Unseen)
	}
	rows, err := w.h.store.Reader().QueryContext(w.t.Context(), `SELECT i.source,i.status,i.delivery,coalesce(s.status,''),coalesce(json_extract(i.item,'$.error'),'')
  FROM instructions i LEFT JOIN sessions s ON s.id=i.session_id ORDER BY i.rowid DESC LIMIT 5`)
	for err == nil && rows.Next() {
		var source, status, delivery, session, why string
		_ = rows.Scan(&source, &status, &delivery, &session, &why)
		w.t.Logf("从新到旧的指令：%s %s，派发 %s，会话 %s %s", source, status, delivery, session, why)
	}
	w.t.Logf("工作区没提交的 %v，其中 Alex 改的 %v，本人说留下的 %v", w.site.left(), w.made, w.left)
	w.t.Fatalf("%s\n前面做过：\n  %s", fmt.Sprintf(format, args...), strings.Join(w.steps, "\n  "))
}

func (w *world) text(what string) string {
	w.n++
	text := fmt.Sprintf("%s（第 %d 句）", what, w.n)
	w.said = append(w.said, text)
	return text
}

// speaks says something in a conversation, unless Alex refuses it right away.
func (w *world) speaks(tid domain.ThreadID, text, mode string) *aTurn {
	w.t.Helper()
	res, turn := w.says(tid, text, map[string]any{"permission_mode": mode})
	if res.ThreadID != "" {
		w.taken[text] = tid
	}
	return turn
}

func (w *world) one(of ...string) string { return of[w.rnd.IntN(len(of))] }

func (w *world) chance(percent int) bool { return w.rnd.IntN(100) < percent }

func (w *world) touches() {
	w.n++
	w.edit(w.one("login.go", "title.go", "new.go"), fmt.Sprint(w.n))
}

// over ends a turn and enters in the books what it did.
func (w *world) over(turn *aTurn, how string) {
	w.t.Helper()
	w.ends(turn, how)
	w.enters(turn)
}

func (w *world) enters(turn *aTurn) {
	w.t.Helper()
	switch {
	case !canEdit(turn): // so somebody else did it
	case w.up:
		w.enter(turn.did)
	default:
		w.owed = append(w.owed, atEnd{turn.did, without(slices.Collect(maps.Keys(w.made)), w.site.left())})
	}
	w.look()
}

func canEdit(turn *aTurn) bool {
	return turn.cmd.PermissionMode != domain.PermPlan && turn.cmd.CWD == hostedRepo
}

func (w *world) enter(did []string) {
	for _, f := range did {
		w.made[f] = true
		delete(w.left, f)
	}
}

func (w *world) onRecord(file string) bool {
	w.t.Helper()
	controls, err := w.h.store.Controls(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	return slices.ContainsFunc(slices.Collect(maps.Values(controls)), func(c store.MissionControl) bool {
		return c.Uncommitted != nil && slices.Contains(c.Uncommitted.Files, file)
	})
}

// look checks what has to hold at any moment.
func (w *world) look() {
	w.t.Helper()
	lying := w.site.left()
	w.mu.Lock()
	took := w.took
	w.took = nil
	w.mu.Unlock()
	for _, f := range took {
		if !w.lets[f] && (!w.made[f] || w.half[f]) { // no turn ran while it was written
			w.fail("本人自己写的 %s 没问过就提交了", f)
		}
	}
	over := func(f string, _ bool) bool { return !slices.Contains(lying, f) }
	maps.DeleteFunc(w.lets, over)
	maps.DeleteFunc(w.half, over)
	controls, err := w.h.store.Controls(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	for f := range w.made {
		if !slices.Contains(lying, f) {
			// Until Alex has looked, he cannot tell a new change from the old one.
			if w.up && !w.onRecord(f) {
				delete(w.made, f)
				delete(w.left, f)
			}
			continue
		}
		if w.left[f] {
			continue
		}
		known := false
		for mid, c := range controls {
			u := c.Uncommitted
			if len(c.Unseen) > 0 {
				known = true
			}
			if _, his := w.his[f]; !his && u != nil && len(w.goals) == 1 && len(controls) == 1 && u.Doubts[f] == store.DoubtLater {
				w.fail("%s 只有这件事写过，却说又被改过", f)
			}
			if !u.Open() || !u.Unnamed && !slices.Contains(u.Files, f) {
				continue
			}
			known = true
			if status := missionStatus(w.t, w.h, mid); status != domain.MissionActive && status != MissionPausedStatus {
				w.fail("%s 还没提交，%s 却是 %s", f, mid, status)
			}
			if lane, _, _, _ := w.shows(mid); lane != "正在做" && lane != "等你" && lane != "等条件" {
				w.fail("%s 还没提交，%s 却显示在「%s」", f, mid, lane)
			}
		}
		if !known {
			w.fail("%s 是 Alex 改的，还没提交，却没有哪件事记着它", f)
		}
	}
	for _, text := range w.said {
		if n := w.heard(text); n > 1 {
			w.fail("「%s」派了 %d 次", text, n)
		}
	}
	if w.running() != nil || !w.up {
		return
	}
	for _, g := range w.goals {
		w.looksAt(g.mid)
	}
}

// looksAt checks that the page says of a goal at rest what is on record of it.
func (w *world) looksAt(mid domain.MissionID) {
	w.t.Helper()
	lane, phase, detail, it := w.shows(mid)
	c, status := w.control(mid), missionStatus(w.t, w.h, mid)
	u := c.Uncommitted
	switch {
	case len(c.Unseen) > 0 && (phase == "outcome_unknown" || phase == "failed" || phase == "unknown"):
		if lane != "等你" || !strings.Contains(detail, "还不知道它改了哪些文件") {
			w.fail("有一轮没了，却显示 %s · %s", lane, detail)
		}
	case (status == domain.MissionActive || status == MissionPausedStatus) && c.Blind != nil && len(c.Blind.Told) > 0:
		if lane != "等你" || !strings.Contains(detail, c.Blind.Why) {
			w.fail("设备看不清，却显示 %s · %s · %s", lane, phase, detail)
		}
	case status == MissionPausedStatus:
		if lane != "等你" || phase != "paused" || !strings.Contains(detail, "已自动暂停") || !strings.Contains(detail, "接着做") {
			w.fail("自动暂停了，却显示 %s · %s · %s", lane, phase, detail)
		}
	case status != domain.MissionActive || !u.Open():
		return
	case u.Hold == "":
		if !underWayOnPage(lane, phase, detail) {
			w.fail("正在检查或提交，却显示 %s · %s · %s", lane, phase, detail)
		}
		if code, body := w.confirms(mid, ""); code != 409 {
			w.fail("检查还没有结果就能确认做完：%d %s", code, body)
		}
	case c.Phase == "repairing": // the check took so long that he is asked first, and nothing is repaired until he answers
		if lane != "等你" || !strings.HasPrefix(detail, "没有新进展") {
			w.fail("返修在等本人答复，却显示 %s · %s · %s", lane, phase, detail)
		}
	default:
		for _, f := range []string{"login.go", "title.go", "new.go"} {
			if !w.stuck && !slices.Contains(w.site.left(), f) && (slices.Contains(u.Files, f) || strings.Contains(detail, f)) {
				w.fail("%s 已经没有改动了，却还写着它：%s", f, detail)
			}
		}
		if lane != "等你" || it.Recheck == "" || !slices.Equal(it.Files, u.Files) || !strings.Contains(detail, strings.TrimSuffix(u.Why, "。")) && phase != "failed" {
			w.fail("%s 停着，却显示 %s · %s · %s（按钮 %q，文件 %v）", u.Hold, lane, phase, detail, it.Recheck, it.Files)
		}
	}
}

func (w *world) heard(text string) (n int) {
	w.mac.mu.Lock()
	defer w.mac.mu.Unlock()
	for _, m := range w.mac.got {
		if m.Method == protocol.MethodDispatchCommand || m.Method == protocol.MethodSteerTurn {
			var p protocol.DispatchCommandParams
			if err := json.Unmarshal(m.Params, &p); err != nil {
				w.t.Fatal(err)
			}
			if strings.Contains(p.UserPrompt, "独立检查") { // a repair names the thing it is for
				continue
			}
			if strings.Contains(cmp.Or(p.UserPrompt, string(m.Params)), text) {
				n++
			}
		}
	}
	return n
}

// saidLost tells whether the conversation says that a sentence came to nothing. One
// that waits in line with a handover note is not kept over a restart of Alex.
func (w *world) saidLost(text string) (told bool) {
	w.t.Helper()
	if err := w.h.store.Reader().QueryRowContext(w.t.Context(), `SELECT EXISTS(SELECT 1 FROM instructions i JOIN messages said ON said.id=json_extract(i.item,'$.input_message_id') JOIN messages m ON m.session_id=i.session_id
		WHERE said.content=? AND i.delivery='needs_review' AND m.sender_id='hub-interrupted' AND m.rowid>said.rowid)`, text).Scan(&told); err != nil {
		w.t.Fatal(err)
	}
	return told
}

// agrees notes what he says yes to with the word on the button: the files that he
// was asked about. Of more than three the sentence names the first ones only.
func (w *world) agrees(c store.MissionControl) {
	if u := c.Uncommitted; u.Open() && u.Hold == store.HoldAsk {
		for _, f := range u.Ask {
			w.lets[f] = w.lets[f] || strings.Contains(u.Why, f) || len(u.Ask) > 3
		}
	}
}

// finishes lets every turn that runs, and what comes of it, end well.
func (w *world) finishes() {
	w.t.Helper()
	for range 20 {
		turn := w.running()
		if turn == nil {
			return
		}
		w.over(turn, "done")
	}
	w.fail("它自己停不下来")
}

func (w *world) returns() {
	w.t.Helper()
	w.back()
	w.settle()
	for _, o := range w.owed {
		for _, f := range o.clean {
			if !w.onRecord(f) {
				delete(w.made, f)
				delete(w.left, f)
			}
		}
		w.enter(o.did)
	}
	w.owed = nil
}

// goesOn is the way out of any state: he says to go on, and what is changed then
// gets checked and committed.
func (w *world) goesOn(g *aGoal, tid domain.ThreadID) {
	w.t.Helper()
	w.note("—— 从这里说一句「接着做」")
	if !w.up {
		w.returns()
	}
	w.hears()
	w.checks("")
	w.finishes()
	text := w.text("接着做")
	turn := w.speaks(tid, text, "default")
	if turn == nil || !strings.Contains(turn.cmd.UserPrompt, text) {
		w.fail("「接着做」没有交给模型：%+v", turn)
	}
	w.touches()
	mine := within(turn.before.differs(w.now), w.site.left()) // for what an unheard one did before may be committed by now
	w.over(turn, "done")
	if _, held, err := heldIn(w.t.Context(), w.h, tid); err != nil {
		w.t.Fatal(err)
	} else if held.Uncommitted.Open() {
		if held.Uncommitted.Hold != store.HoldAsk {
			w.fail("接着做完还停着：%s %s", held.Uncommitted.Hold, held.Uncommitted.Why)
		}
		w.agrees(held)
		w.says(tid, recheckWord(held), map[string]any{"permission_mode": "default"})
	}
	mid, c, err := beingChecked(w.t.Context(), w.h, tid)
	if err != nil {
		w.t.Fatal(err)
	}
	if mid == "" || len(within(mine, c.Uncommitted.Files)) != len(mine) || c.Phase != "checking" {
		w.fail("说了接着做、改了 %v，却没有在检查：%s %s", mine, mid, c.Phase)
	}
	if lane, phase, detail, _ := w.shows(mid); !underWayOnPage(lane, phase, detail) {
		w.fail("正在检查，却显示 %s %s %s", lane, phase, detail)
	}
	w.checks("passed")
	w.settle()
	w.look()
	if c = w.control(mid); c.Uncommitted.Open() && c.Uncommitted.Hold == store.HoldAsk && slices.Contains(c.Uncommitted.Ask, w.needs) {
		w.note("检查要用到 %s，可以一起提交", w.needs)
		w.agrees(c)
		w.says(tid, recheckWord(c), map[string]any{"permission_mode": "default"})
		w.look()
	}
	if left := within(mine, w.site.left()); len(left) > 0 {
		w.fail("检查通过了，%v 还没提交", left)
	}
	w.finishes()
	for text, tid := range w.taken {
		if w.heard(text) == 0 && !w.saidLost(text) && !slices.ContainsFunc(waitingIn(w.t, w.h, tid), func(f waitingWords) bool { return strings.Contains(f.Text, text) }) {
			w.fail("「%s」收下了，却没有交给模型，也看不到它在等", text)
		}
	}
	w.checks(w.one("", "passed", "failed"))
}

// rests checks that nothing stays under way once the checks have passed, not even
// a small thing that nobody asks about any more.
func (w *world) rests() {
	w.t.Helper()
	w.checks("passed")
	w.settle()
	w.finishes()
	controls, err := w.h.store.Controls(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	for mid, c := range controls {
		if status := missionStatus(w.t, w.h, mid); status == domain.MissionActive && (c.Phase == "checking" || c.Phase == "closing" || c.Phase == "over") {
			w.fail("都检查过了，%s 还停在 %s：%s", mid, c.Phase, c.Detail)
		}
	}
}

// underWayOnPage tells whether the page says that a change is being checked or
// committed. An hour without a result is for the owner, and so is a sentence that
// failed in one of the conversations.
func underWayOnPage(lane, phase, detail string) bool {
	return lane == "正在做" && (phase == "checking" || phase == "closing") ||
		lane == "等你" && (phase == "failed" && strings.Contains(detail, "照常检查") || strings.HasPrefix(detail, "没有新进展"))
}

// tells is a step of the model in a turn that runs.
func (w *world) works(turn *aTurn) {
	w.t.Helper()
	how := "done"
	if w.stops[turn] {
		how = "killed"
	} else if w.chance(25) {
		how = "failed"
	}
	edits := canEdit(turn) && w.chance(60)
	if edits {
		w.touches()
	}
	mid := mustThread(w.t, w.h, turn.cmd.ThreadID).MissionID
	open := mid != "" && missionStatus(w.t, w.h, mid) == domain.MissionActive
	if w.up && how == "done" && w.chance(8) {
		w.note("设备重启，那一轮没了，改了东西=%v", edits)
		w.loses(turn)
		w.enters(turn)
		return
	}
	mute := open && w.chance(10)
	stuck := mute && w.chance(50)
	w.note("那一轮%s，改了东西=%v，没上报=%v，问也问不到=%v", how, edits, mute, stuck)
	w.mu.Lock()
	w.mute, w.stuck = mute, stuck
	w.mu.Unlock()
	w.over(turn, how)
	if w.chance(50) {
		w.hears()
	}
}

// hears has the device answer again.
func (w *world) hears() {
	w.t.Helper()
	w.mu.Lock()
	was := w.stuck
	w.mu.Unlock()
	if was {
		w.clears()
	}
}

// confirms is him calling it done, in the conversation.
func (w *world) calledDone(g *aGoal, tid domain.ThreadID) {
	w.t.Helper()
	w.note("在对话里说做完了")
	turn := w.speaks(tid, w.text("做完了"), "default")
	if turn == nil || turn.cmd.SessionID == "" {
		return // it waits for another turn
	}
	offer := markToConfirm.FindStringSubmatch(turn.cmd.LedgerBlock)
	if offer == nil || !strings.Contains(turn.cmd.UserPrompt, "做完了") {
		return
	}
	before := w.control(g.mid).Uncommitted
	out, refused := calls(w.t, w.h, turn.cmd, ownerRequestTool, map[string]any{"action": "confirm_done", "generation": offer[1]})
	w.note("  回执：%v %s", out, refused)
	edits := w.chance(30)
	if edits {
		w.touches()
		w.note("  同一轮里又改了东西")
	}
	if refused == "" && !edits && before.Open() {
		if len(without(before.Files, g.told)) == 0 { // he knew
			for _, f := range before.Files {
				w.left[f] = true
			}
		}
		g.told = before.Files
	}
	w.over(turn, "done")
}

var markToConfirm = regexp.MustCompile(`confirm_done，generation 填 (\w+)`)

func without(list, set []string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(s string) bool { return slices.Contains(set, s) })
}

func (w *world) step() {
	w.t.Helper()
	i := w.rnd.IntN(len(w.goals))
	if status := missionStatus(w.t, w.h, w.goals[i].mid); w.up && w.running() == nil && status != domain.MissionActive && status != MissionPausedStatus && w.chance(40) {
		w.goals = slices.Delete(w.goals, i, i+1) // that one is over
		w.gives()
		return
	}
	g := w.goals[i]
	tid := g.tids[w.rnd.IntN(len(g.tids))]
	turn, open := w.running(), missionStatus(w.t, w.h, g.mid) == domain.MissionActive
	switch p := w.rnd.IntN(100); {
	case turn != nil && p < 45:
		w.works(turn)
	case p < 12:
		mode := w.one("default", "default", "default", "plan", "bypass")
		w.note("在对话里说一句（%s）", mode)
		w.speaks(tid, w.text(w.one("看看做到哪了", "标题再改短")), mode)
	case p < 22:
		w.stopsWork(tid)
	case p < 30:
		verdict := w.one("", "passed", "failed", "passed", "review", "committing")
		w.mu.Lock()
		w.needs = w.one("", "", "notes.md")
		w.mu.Unlock()
		w.note("检查结果会是 %q，要用到 %q", verdict, w.needs)
		w.checks(verdict)
		w.settle()
	case p < 36 && open:
		w.n++
		w.note("页面调整目标")
		w.revises(g.mid, fmt.Sprintf("登录页上线，第 %d 版", w.n))
		w.settle()
	case p < 46:
		w.repliesOnPage(g)
	case p < 53 && open:
		w.confirmsOnPage(g)
	case p < 60 && open && turn == nil && w.up:
		w.calledDone(g, tid)
	case p < 66:
		if w.up {
			w.note("设备断线")
			w.drop()
		} else {
			w.note("设备回来")
			w.returns()
		}
		w.settle()
	case p < 72:
		d := []time.Duration{65 * time.Minute, 65 * time.Minute, 26 * time.Hour}[w.rnd.IntN(3)]
		w.note("过了 %s", d)
		w.later(d)
		w.settle()
	case p < 77:
		w.note("总台重启")
		w.restart()
		w.settle()
	case p < 81 && turn == nil && w.up:
		w.takesBack()
	case p < 89:
		w.outside()
	case p < 91 && len(g.tids) < 2 && turn == nil && open && w.up:
		w.note("第二条对话说同一件事")
		other := atHome(w.t, w.h, w.text("登录页还差什么"), nil).ThreadID
		w.settle()
		w.finishes()
		if code, body := w.onPage(g.mid, "threads", map[string]any{"thread_id": other}); code == 200 {
			g.tids = append(g.tids, other)
		} else {
			w.note("  没连上：%d %s", code, body)
		}
	case p < 93 && len(w.goals) < 2 && turn == nil && w.up:
		w.gives()
	case p < 96 && len(w.owed) == 0:
		w.goesOn(g, tid)
	case p < 97 && w.up:
		w.breaksDown(tid)
	case p < 99 && w.up:
		w.note("模型服务一直出错")
		for range 4 {
			if turn = w.running(); turn == nil {
				turn = w.speaks(tid, w.text("继续"), "default")
			}
			if turn != nil {
				if canEdit(turn) && w.chance(50) {
					w.touches()
				}
				w.over(turn, "failed")
			}
		}
	}
	w.look()
}

// stopsWork presses stop. The device then ends the turn that runs, sooner or later.
func (w *world) stopsWork(tid domain.ThreadID) (said string) {
	w.t.Helper()
	turn := w.running()
	code, said := pressStop(w.t, w.h, tid)
	w.note("点停止 → %d %s", code, said)
	if turn != nil && code == 200 && turn.cmd.SessionID == latestSession(w.t, w.h, tid) {
		w.stops[turn] = true
	}
	for text, where := range w.taken { // what had not begun is taken back
		if code == 200 && where == tid && w.heard(text) == 0 {
			delete(w.taken, text)
		}
	}
	w.settle()
	return said
}

// breaksDown has three repairs in a row fail, after which Alex stops by itself.
func (w *world) breaksDown(tid domain.ThreadID) {
	w.t.Helper()
	w.note("返修一直出错")
	for range 3 {
		w.finishes()
		if turn := w.speaks(tid, w.text("接着做"), "default"); turn != nil && canEdit(turn) {
			w.checks("failed")
			w.touches()
			w.over(turn, "done")
			if turn = w.running(); turn != nil {
				w.over(turn, "failed")
			}
		}
	}
}

func latestSession(t *testing.T, h *Hub, tid domain.ThreadID) domain.SessionID {
	t.Helper()
	sess, err := h.store.GetLatestSessionByThread(t.Context(), tid)
	if err != nil {
		t.Fatal(err)
	}
	return sess.ID
}

func (w *world) gives() {
	w.t.Helper()
	w.note("交代一件事")
	tid, mid, turn := w.goal(w.text("这页你盯到上线"), "把页面做到上线")
	w.goals = append(w.goals, &aGoal{mid: mid, tids: []domain.ThreadID{tid}})
	w.touches()
	w.over(turn, "done")
}

// repliesOnPage answers there, and at times presses the button twice.
func (w *world) repliesOnPage(g *aGoal) {
	w.t.Helper()
	_, it := placed(w.t, w.h, ofMission(g.mid))
	text := w.one(w.text("接着做"), it.Recheck)
	if text == "" {
		return
	}
	send := func(text string) (int, string) {
		return w.onPage(g.mid, "answer", map[string]any{"generation": it.Generation, "instruction": text})
	}
	if text == it.Recheck {
		w.agrees(w.control(g.mid))
	}
	code, body := send(text)
	w.note("页面答复「%s」→ %d %s", text, code, body)
	if code == 200 && text != it.Recheck {
		w.taken[text] = w.control(g.mid).Thread
	}
	if code == 200 && w.chance(40) {
		if again, body := send(text); again != 200 {
			w.fail("同一条答复再送一次 → %d %s", again, body)
		}
		if other, body := send(text + "，另外标题改短"); other == 200 {
			w.fail("同一编号换了内容也收下了：%s", body)
		}
	}
	w.settle()
}

func (w *world) confirmsOnPage(g *aGoal) {
	w.t.Helper()
	code, body := w.confirms(g.mid, "")
	w.note("页面确认做完 → %d %s", code, body)
	if c := w.control(g.mid); code != 200 && c.Leftover() != "" && w.chance(50) {
		code, body = w.confirms(g.mid, c.Generation)
		w.note("  看到还有没提交的，再确认一次 → %d %s", code, body)
		if code == 200 {
			for f := range w.made { // what a turn did that has not told is among them
				if c.Uncommitted == nil || len(c.Unseen) > 0 || slices.Contains(c.Uncommitted.Files, f) {
					w.left[f] = true
				}
			}
		}
	}
	w.settle()
}

func (w *world) takesBack() {
	w.t.Helper()
	w.mu.Lock()
	i := len(w.turns) - 1
	for i >= 0 && len(w.turns[i].start.differs(w.turns[i].after)) == 0 {
		i--
	}
	w.mu.Unlock()
	if i < 0 {
		return
	}
	w.note("撤销一轮")
	w.undo(w.turns[i])
	w.mu.Lock()
	for _, f := range w.turns[i].did {
		if was, his := w.his[f]; his && w.now[f] == was { // what he wrote is back
			delete(w.made, f)
		}
	}
	for _, f := range within(w.undone.InCommit, w.now.differs(w.committed)) { // and is a change now, by his button
		w.made[f] = true
		delete(w.half, f)
	}
	w.mu.Unlock()
	w.settle()
}

// writes is the owner at a file in his editor.
func (w *world) writes(f string) {
	w.half[f] = w.half[f] || w.running() == nil && !w.made[f] && !w.onRecord(f)
	w.n++
	w.edit(f, fmt.Sprint(w.n))
	w.his[f] = fmt.Sprint(w.n)
}

func (w *world) outside() {
	w.t.Helper()
	switch w.rnd.IntN(5) {
	case 0:
		w.note("本人自己提交了全部")
		w.commitsItself()
	case 1:
		w.note("本人改了别的文件")
		w.writes("notes.md")
	case 2:
		w.note("本人也改了 login.go")
		w.writes("login.go")
	default:
		if all := w.site.left(); len(all) > 0 {
			f := w.one(all...)
			w.note("本人把 %s 改回去了", f)
			w.edit(f, w.committed[f])
			w.his[f] = w.committed[f]
		}
	}
	w.settle()
}

// Whatever happens in whatever order: as long as something that was changed for
// the owner is not committed, Alex knows of it, does not call the thing done and
// does not close it. Nothing he says is carried out twice. And from anywhere, "go
// on" leads back to the check. A run is repeated by its number:
//
//	go test ./internal/hub -run 'TestAnyOrder/17$'
//
// ALEX_ORDERS says how many there are to be. The race detector makes each take a
// minute, so there are few by default.
func TestAnyOrder(t *testing.T) {
	runs, steps := 8, 60
	if n, err := strconv.Atoi(os.Getenv("ALEX_ORDERS")); err == nil {
		runs = n
	}
	for seed := range runs {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, uint64(seed))
			w.gives()
			for range steps {
				w.step()
			}
			for _, g := range w.goals {
				w.goesOn(g, g.tids[0])
			}
			w.rests()
			if testing.Verbose() {
				t.Log(strings.Join(w.steps, "\n"))
			}
		})
	}
}
