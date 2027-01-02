package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// A goal that the owner set with "/goal", or told Alex to see through, is pursued: each time
// a turn in its conversation is over, Alex looks at what is on record for every criterion
// and begins the next round by itself. What the owner says meanwhile is a turn like any
// other and ends nothing. Whatever has to come first (an approval, a question, a release,
// a quota) is waited for. It rests when nothing is missing, when only he can say how it goes
// on, or when he pauses it.
const (
	pursuitKey = "continue-goal:" // and the goal
	goalAuthor = "goal"           // whose instruction a round is, in the mailbox of its goal

	pursuitRounds = 20 // until he is asked
	pursuitLasts  = 12 * time.Hour
	lookPatience  = 10 * time.Second
	quotaUnknown  = 30 * time.Minute
	beginsWithin  = 2 * time.Minute // the turn of his sentence did not come about
)

const (
	goalUnderWay = "pursuing" // a round is under way, or about to be looked at
	goalHeld     = "holding"  // something else comes first, and then it goes on by itself
	goalAsks     = "asking"   // it goes on with whatever he says in the conversation
	goalPaused   = "paused"   // it goes on when he says that it is to
	goalMet      = "reached"  // nothing is missing but his word
)

// pursuitRound is what was there when a turn was over.
type pursuitRound struct {
	decide.Facts
	Command  string           `json:"command_id"`
	Reply    domain.MessageID `json:"reply_id,omitempty"`
	Decision string           `json:"decision,omitempty"` // what the model on this device made of the reply
	Broke    bool             `json:"failed_turn,omitempty"`
	Progress bool             `json:"progress"`
	Missing  []int            `json:"missing,omitempty"` // the criteria that nothing was on record for
	Own      bool             `json:"own,omitempty"`     // Alex had begun it
	Aside    bool             `json:"aside,omitempty"`   // no work came of it, and none was to be expected
	Mark     string           `json:"fingerprint,omitempty"`
}

type pursuit struct {
	ID          string                `json:"id"`
	Mission     domain.MissionID      `json:"mission_id"`
	Thread      domain.ThreadID       `json:"thread_id"`
	Revision    int                   `json:"revision"`
	Word        domain.MessageID      `json:"word"` // of his, that had it begun
	Proved      bool                  `json:"proved,omitempty"`
	Tier        domain.PermissionMode `json:"tier"` // of the conversation when he said so
	Since       time.Time             `json:"since"`
	Until       time.Time             `json:"until"`
	Held        time.Time             `json:"held,omitzero"` // which does not count
	Round       int                   `json:"round"`
	Limit       int                   `json:"limit"`
	Every       int                   `json:"every,omitempty"` // rounds between two questions whether to go on
	State       string                `json:"state"`
	Reason      string                `json:"reason,omitempty"`
	His         bool                  `json:"his,omitempty"`    // what comes first is up to him
	Step        string                `json:"step,omitempty"`   // the round that Alex began last
	Comes       domain.MessageID      `json:"comes,omitempty"`  // the turn of this sentence is about to begin
	Looked      string                `json:"looked,omitempty"` // the turn that was looked at last
	Told        string                `json:"told,omitempty"`
	Spent       string                `json:"spent,omitempty"` // the turn that ran out of quota
	Back        time.Time             `json:"back,omitzero"`   // when there is some again
	Fresh       int                   `json:"fresh,omitempty"` // the rounds from here on count against it
	Rounds      []pursuitRound        `json:"rounds,omitempty"`
	Checks      []goalCheck           `json:"checks,omitempty"` // by another model, see pursue_check.go
	FreshChecks int                   `json:"fresh_checks,omitempty"`
	raw         string
}

func (r *pursuit) active() bool { return r != nil && (r.State == goalUnderWay || r.State == goalHeld) }

func pursuitOf(ctx context.Context, h *Hub, mid domain.MissionID) *pursuit {
	if mid == "" {
		return nil
	}
	raw, err := h.store.GetSystemState(ctx, pursuitKey+string(mid))
	var r pursuit
	if err != nil || json.Unmarshal([]byte(raw), &r) != nil || r.Mission != mid {
		return nil
	}
	r.raw = raw
	return &r
}

// save writes it down unless somebody else has done so since it was read.
func (r *pursuit) save(ctx context.Context, h *Hub) bool {
	raw, err := json.Marshal(r)
	if err != nil || string(raw) == r.raw {
		return err == nil
	}
	if r.raw == "" {
		err = h.store.SetSystemState(ctx, pursuitKey+string(r.Mission), string(raw))
	} else if ok, e := h.store.SwapSystemState(ctx, pursuitKey+string(r.Mission), r.raw, string(raw)); e != nil || !ok {
		return false
	}
	if err != nil {
		return false
	}
	r.raw = string(raw)
	h.publishControl(r.Mission)
	h.bus.Publish("thread.updated", map[string]any{"thread_id": r.Thread})
	return true
}

// changePursuit reads, changes and writes it until nobody has come in between.
func changePursuit(ctx context.Context, h *Hub, mid domain.MissionID, change func(*pursuit) bool) *pursuit {
	for range 5 {
		r := pursuitOf(ctx, h, mid)
		if r == nil || !change(r) {
			return r
		}
		if r.save(ctx, h) {
			return r
		}
	}
	return nil
}

// aim is what a goal is pursued with.
type aim struct {
	Mission domain.MissionID
	Thread  domain.ThreadID
	Word    domain.MessageID // of his that says so, if he did not use a button
	Tier    domain.PermissionMode
	Proved  bool
	New     bool             // it counts from here on
	Comes   domain.MessageID // the turn of this sentence is about to begin, and is the first one
}

// beginPursuit has a goal seen through from now on, or once more. One that is being pursued
// goes on as it is, with the room that this sentence gives it.
func beginPursuit(ctx context.Context, h *Hub, a aim) bool {
	m, revs, err := h.store.GetMission(ctx, a.Mission)
	if err != nil || m.Status != domain.MissionActive || len(revs) == 0 || a.Tier == domain.PermPlan || onlyAWait(ctx, h, m.ID, revs) {
		return false
	}
	h.pursuits.Lock()
	defer h.pursuits.Unlock()
	now, r, raw := h.now(), pursuitOf(ctx, h, a.Mission), ""
	every := pursuitRounds
	if r != nil {
		raw, every = r.raw, max(r.Every, 1)
	}
	if r == nil || a.New || r.Thread != a.Thread {
		r = &pursuit{ID: domain.NewID("prs"), Mission: a.Mission, Thread: a.Thread, Since: now, Round: 1, Limit: every, Every: every, raw: raw}
	}
	if !r.active() {
		r.goOn(now)
	}
	// What ended before does not say anything about how it goes on.
	if last, _, err := h.store.LastTurn(ctx, a.Thread); err == nil && h.AtRest(ctx, a.Thread) {
		r.Looked = last.Item.ID
	}
	r.Revision, r.Tier, r.Proved, r.Comes = m.CurrentRevisionNo, a.Tier, a.Proved, a.Comes
	if a.Word != "" {
		r.Word = a.Word
	}
	return r.save(ctx, h)
}

// goOn gives it a full run again after he was asked, or after he had paused it.
func (r *pursuit) goOn(now time.Time) {
	r.State, r.Reason, r.Held, r.Told, r.Fresh, r.FreshChecks = goalUnderWay, "", time.Time{}, "", len(r.Rounds), len(r.Checks)
	if r.Every = max(r.Every, 1); r.Limit-r.Round < 1 {
		r.Limit = r.Round + r.Every
	}
	if r.Until.Sub(now) < pursuitLasts/2 {
		r.Until = now.Add(pursuitLasts)
	}
}

// pausePursuit keeps the next round from being begun. What runs comes to its end.
func pausePursuit(ctx context.Context, h *Hub, mid domain.MissionID, why string) bool {
	done := false
	r := changePursuit(ctx, h, mid, func(r *pursuit) bool {
		if done = r.active() || r.State == goalAsks; done {
			r.State, r.Reason, r.Held = goalPaused, why, time.Time{}
		}
		return done
	})
	if !done || r == nil {
		return false
	}
	if r.Step != "" {
		_ = h.store.CancelStep(ctx, mid, r.Step, why)
	}
	// What it has put off would begin by itself as well. The next round looks at it anew.
	if c, err := h.store.Control(ctx, mid); err == nil && c.WaitID != "" && !c.Reminder && !c.PutOff && c.Thread == r.Thread {
		_, _ = h.answerControl(ctx, mid, ownerAnswer{Generation: c.Generation}, true)
	}
	return true
}

func stopPursuitIn(ctx context.Context, h *Hub, tid domain.ThreadID) bool {
	r := pursuitIn(ctx, h, tid)
	return r.active() && pausePursuit(ctx, h, r.Mission, say.T("你停下了。"))
}

func pursuitIn(ctx context.Context, h *Hub, tid domain.ThreadID) *pursuit {
	th, err := h.store.GetThread(ctx, tid)
	if err != nil {
		return nil
	}
	if r := pursuitOf(ctx, h, th.MissionID); r != nil && r.Thread == tid {
		return r
	}
	return nil
}

func pursuits(ctx context.Context, h *Hub) (list []*pursuit) {
	all, err := h.store.SystemStates(ctx, pursuitKey)
	if err != nil {
		return nil
	}
	for _, raw := range all {
		r := pursuit{raw: raw}
		if json.Unmarshal([]byte(raw), &r) == nil && r.ID != "" && r.Mission != "" {
			list = append(list, &r)
		}
	}
	slices.SortFunc(list, func(a, b *pursuit) int { return strings.Compare(a.ID, b.ID) })
	return list
}

func pursue(ctx context.Context, h *Hub) {
	for _, r := range pursuits(ctx, h) {
		if ctx.Err() != nil {
			return
		}
		if r.State != goalPaused {
			r.advance(ctx, h)
		}
	}
}

// outOfQuota has the next round wait for the time that the program has named, and try again
// in a while if it has named none.
func outOfQuota(ctx context.Context, h *Hub, tid domain.ThreadID, turn string, resets int64) {
	r := pursuitIn(ctx, h, tid)
	if !r.active() {
		return
	}
	back := time.Unix(resets, 0).UTC()
	if !back.After(h.now()) {
		back = h.now().Add(quotaUnknown)
	}
	changePursuit(ctx, h, r.Mission, func(r *pursuit) bool { r.Spent, r.Back = turn, back; return r.active() })
}

// due tells whether a round that is on its way out is still wanted.
func (r *pursuit) due(step string) bool { return r.active() && r.Step == step }

func (r *pursuit) hold(ctx context.Context, h *Hub, why string, his bool) {
	if r.State == goalHeld && r.Reason == why && r.His == his {
		return
	}
	if r.State != goalHeld {
		r.Held = h.now()
	}
	r.State, r.Reason, r.His = goalHeld, why, his
	r.save(ctx, h)
}

func (r *pursuit) release(now time.Time) {
	if !r.Held.IsZero() {
		r.Until = r.Until.Add(now.Sub(r.Held))
	}
	r.State, r.Reason, r.His, r.Held = goalUnderWay, "", false, time.Time{}
}

func (r *pursuit) advance(ctx context.Context, h *Hub) {
	m, revs, err := h.store.GetMission(ctx, r.Mission)
	if err != nil || len(revs) == 0 || m.Status == domain.MissionCompleted || m.Status == domain.MissionArchived {
		return // it was closed, and its record says how far it had got
	}
	if r.active() && onlyAWait(ctx, h, m.ID, revs) { // begun when the page still offered that
		pausePursuit(ctx, h, r.Mission, say.T("这只是之前登记的等待，不是目标。"))
		return
	}
	th, err := h.store.GetThread(ctx, r.Thread)
	if err != nil {
		return
	}
	if away, err := h.store.Archived(ctx, r.Thread); err != nil {
		return
	} else if said, err := h.store.Words(ctx, []domain.MessageID{r.Word}, 1); err == nil && r.active() && said[r.Word].Recalled {
		pausePursuit(ctx, h, r.Mission, say.T("你撤回了那句话。"))
		return
	} else if away || th.MissionID != r.Mission || !h.localProfileAllowed(ctx, th) {
		if r.active() {
			pausePursuit(ctx, h, r.Mission, say.T("这条对话归档了，或者换了别的目标。"))
		}
		return
	}
	last, status, err := h.store.LastTurn(ctx, r.Thread)
	if err != nil {
		return
	}
	it, revised := last.Item, m.CurrentRevisionNo != r.Revision
	if r.Comes != "" {
		if it.InputID != r.Comes && h.now().Sub(r.Since) < beginsWithin {
			return
		}
		r.Comes = ""
	}
	resting := h.AtRest(ctx, r.Thread)
	// It went down with its device, which is back and says that nothing of it runs any more.
	// Elsewhere he has to look first. Here the next round does, and several that break off in
	// a row stop the goal. After a restore nobody can tell, so that is left to him.
	if r.active() && resting && it.InDoubt() && !it.Restored && settleCut(ctx, h, r.Mission, say.T("中途断了，下一轮先核对做到哪了"), false) == nil {
		if last, status, err = h.store.LastTurn(ctx, r.Thread); err != nil {
			return
		}
		it = last.Item
	}
	if !r.active() {
		switch {
		case !resting || it.ID == r.Looked && !revised:
			return
		case r.State == goalMet && !revised:
			if items := criteriaOf(ctx, h, r.Mission); len(items) == 0 || len(missingOf(items)) == 0 {
				return // he only asked about it
			}
		}
		r.goOn(h.now())
	}
	if r.Revision = m.CurrentRevisionNo; m.Status == MissionPausedStatus {
		r.rest(ctx, h, it, goalAsks, say.T("连续 %d 次没做完，先停下了。说一声怎么办，就接着推。", MissionMaxConsecutiveFailures))
		return
	}
	if !resting {
		switch {
		case status == string(domain.SessionWaitingApproval):
			r.hold(ctx, h, say.T("等你批准这一步"), true)
		case last.State == "queued" && !h.nodes.IsOnline(it.NodeID):
			r.hold(ctx, h, say.T("等设备 %s 连上", nameOfDevice(ctx, h, it.NodeID)), false)
		case r.State == goalHeld:
			r.release(h.now())
			r.save(ctx, h)
		}
		return
	}
	if waiting, err := h.store.Followups(ctx, r.Thread); err != nil || slices.ContainsFunc(waiting, func(f store.Followup) bool { return f.Status != store.FollowupUnsent }) {
		return // he has said something that goes out first
	}
	c, err := h.store.Control(ctx, r.Mission)
	if err != nil {
		return
	}
	if why, first := waitsForHim(ctx, h, r, c); first {
		if why != "" {
			r.hold(ctx, h, why, true)
		}
		return
	}
	if why, first := comesFirst(ctx, h, r, it, status, c); first {
		if why != "" {
			r.hold(ctx, h, why, false)
		}
		return
	}
	if r.State == goalHeld {
		r.release(h.now())
	}
	if going := r.checking(); going != nil && (going.Turn != it.ID || revised) {
		r.dropCheck(ctx, h)
	}
	if r.Looked != it.ID || revised {
		if !r.look(ctx, h, last, c, revs[len(revs)-1], th) {
			return
		}
	}
	if r.checking() != nil && !r.check(ctx, h, it, revs[len(revs)-1]) {
		return
	}
	r.nextRound(ctx, h, revs[len(revs)-1], it, c)
}

// waitsForHim finds what he has to settle before the next round. Each of these asks him
// already, so the goal only waits. Without a reason it could not be read, and is next time.
func waitsForHim(ctx context.Context, h *Hub, r *pursuit, c store.MissionControl) (why string, first bool) {
	if choice, err := openChoice(ctx, h, r.Thread); err == nil {
		return say.T("等你选：%s", plainLabel(choice.Question, 60)), true
	} else if !errors.Is(err, sql.ErrNoRows) {
		return "", true
	}
	if why, first := changeIsHis(c); first {
		return why, true
	}
	items, err := h.store.ListMissionMailbox(ctx, r.Mission)
	if err != nil {
		return "", true
	}
	if slices.ContainsFunc(items, store.MissionMailboxItem.InDoubt) {
		return say.T("有一轮结果不明，等你核对"), true
	}
	return "", false
}

// changeIsHis tells whether what has been changed cannot go further without the owner.
func changeIsHis(c store.MissionControl) (why string, his bool) {
	if u := c.Uncommitted; u.Open() && (u.Hold == store.HoldAsk || u.Hold == store.HoldBlocked) {
		return say.T("改动要你定：%s", plainLabel(u.Why, 120)), true
	}
	if c.Blind != nil || len(c.Unseen) > 0 {
		return say.T("有一轮的改动没能看全，等你核对"), true
	}
	return "", false
}

// changeGoesOn tells whether it is being checked, repaired or committed.
func changeGoesOn(c store.MissionControl) bool {
	return c.Uncommitted.GoesOn() || slices.Contains([]string{"checking", "closing", "repairing"}, c.Phase)
}

// comesFirst finds what goes on by itself and has to be over before the next round. Without
// a reason it is a matter of seconds.
func comesFirst(ctx context.Context, h *Hub, r *pursuit, it store.MissionMailboxItem, status string, c store.MissionControl) (why string, first bool) {
	if wait, err := toCome(ctx, h, r.Mission, c); err != nil {
		return "", true
	} else if wait != "" {
		q, err := waitSpec(ctx, h, wait)
		switch {
		case err != nil || q.Kind != "time" && q.name == "":
			return say.T("等登记好的条件满足"), true
		case q.Kind == "time":
			return say.T("等到 %s 接着推", clock(h.now(), q.At)), true
		}
		return say.T("等「%s」", plainLabel(q.name, 60)), true
	}
	if _, err := activeParallel(ctx, h, r.Thread); err == nil {
		return say.T("等分出去的核查回来"), true
	}
	if why, first := r.handedOutFirst(ctx, h); first {
		return why, true
	}
	if w, waits, err := limitWaitIn(ctx, h, r.Thread); err != nil {
		return "", true
	} else if waits && !w.Over {
		return w.why(ctx, h), true
	}
	if r.Spent == it.ID && h.now().Before(r.Back) {
		return say.T("额度用完了，约 %s 恢复，到时接着推", clock(h.now(), r.Back)), true
	}
	if status == string(domain.SessionDetachedExternal) {
		return say.T("你在终端里接着这条对话，交还以后接着推"), true
	}
	if changeGoesOn(c) {
		return say.T("等这一轮的改动检查完"), true
	}
	items, err := h.store.ListMissionMailbox(ctx, r.Mission)
	if err != nil {
		return "", true
	}
	if slices.ContainsFunc(items, func(it store.MissionMailboxItem) bool { return it.Status == "pending" }) {
		if it.NodeID != "" && !h.nodes.IsOnline(it.NodeID) {
			return say.T("等设备 %s 连上", nameOfDevice(ctx, h, it.NodeID)), true
		}
		return "", true
	}
	if busy, err := h.store.MissionBusy(ctx, r.Mission); err != nil {
		return "", true
	} else if busy {
		return say.T("等同一个事项里的另一条对话做完"), true
	}
	if it.NodeID != "" && !h.nodes.IsOnline(it.NodeID) {
		return say.T("等设备 %s 连上", nameOfDevice(ctx, h, it.NodeID)), true
	}
	if holder, err := h.store.DirectoryHolder(ctx, r.Thread); err != nil {
		return "", true
	} else if holder != "" {
		return say.T("等用着同一个目录的另一条对话做完"), true
	}
	if stop, why := h.IsBudgetPaused(ctx); stop {
		return why, true
	}
	return "", false
}

func criteriaOf(ctx context.Context, h *Hub, mid domain.MissionID) []store.MilestoneItem {
	reports, err := h.store.MilestoneReports(ctx, []domain.MissionID{mid}, alexAuthor)
	if err != nil {
		return nil
	}
	return reports[mid].Items
}

func missingOf(items []store.MilestoneItem) (numbers []int) {
	for _, it := range items {
		if it.Evidence == "" {
			numbers = append(numbers, it.Number)
		}
	}
	return numbers
}

// look takes stock after a turn. It reports whether there is to be another round. Evidence
// for every criterion settles it, whatever the reply sounds like, and one without any keeps
// it open. What the reply says decides the rest: whether he has to answer first, and, where
// he named no criteria, whether it is done.
func (r *pursuit) look(ctx context.Context, h *Hub, last store.Delivery, c store.MissionControl, rev domain.MissionRevision, th domain.Thread) bool {
	it := last.Item
	if it.StopAt != nil && it.Status == "interrupted" {
		r.Looked, r.State, r.Reason = it.ID, goalPaused, say.T("你停下了。")
		r.save(ctx, h)
		return false
	}
	items := criteriaOf(ctx, h, r.Mission)
	if before, err := r.passed(ctx, h, it); err != nil {
		return false
	} else if before != nil {
		ev, err := r.evidence(ctx, h, *before, c, items)
		if err != nil {
			return false
		}
		ev.Aside = !ev.Progress && !ev.Broke // it was waiting for something, or he had more to say
		r.Rounds = append(r.Rounds, ev)
	}
	ev, err := r.evidence(ctx, h, it, c, items)
	if err != nil {
		return false
	}
	whole := len(items) > 0 && len(ev.Missing) == 0
	done := whole && !ev.Broke
	if !done {
		done = r.judge(ctx, h, it, rev, items, th, &ev) && len(items) == 0 && !ev.Broke
	}
	// The reply took a while to read. He may have paused it meanwhile.
	if now := pursuitOf(ctx, h, r.Mission); now == nil || now.raw != r.raw {
		return false
	}
	ev.Aside = !ev.Progress && !ev.Broke && (last.Source == "chat" || r.Spent == it.ID)
	r.Looked, r.Rounds = it.ID, append(r.Rounds, ev)
	counted := slices.DeleteFunc(slices.Clone(r.Rounds[min(r.Fresh, len(r.Rounds)):]), func(e pursuitRound) bool { return e.Aside })
	n, short := len(counted), missingWords(items, ev.Missing)
	switch {
	case done:
		r.haveChecked(h, it.ID)
		return r.save(ctx, h)
	case ev.Decision == decide.Asks:
		r.rest(ctx, h, it, goalAsks, say.T("它有事问你，答在这条对话里就接着推。"))
	case ev.Decision == decide.Stuck:
		r.rest(ctx, h, it, goalAsks, say.T("它说做不下去了，原因在回答里。说一声怎么办，就接着推。"))
	case n >= MissionMaxConsecutiveFailures && !slices.ContainsFunc(counted[n-MissionMaxConsecutiveFailures:], func(e pursuitRound) bool { return !e.Broke }):
		r.rest(ctx, h, it, goalAsks, say.T("连续 %d 次没做完，先停下了。说一声怎么办，就接着推。", MissionMaxConsecutiveFailures))
	case n >= 2 && !counted[n-1].Progress && !counted[n-2].Progress:
		r.rest(ctx, h, it, goalAsks, say.T("连续两轮没有新进展%s。说一声怎么办，就接着推。", short))
	case r.overdue(h, short) != "":
		r.rest(ctx, h, it, goalAsks, r.overdue(h, short))
	default:
		r.State, r.Reason = goalUnderWay, ""
		return r.save(ctx, h)
	}
	return false
}

// overdue says why he has to be asked before another round begins, if he has.
func (r *pursuit) overdue(h *Hub, short string) string {
	switch {
	case r.Round >= r.Limit:
		return say.T("已经推了 %d 轮%s。要再推 %d 轮，说一声就行。", r.Round, short, r.Every)
	case !h.now().Before(r.Until):
		return say.T("已经推了很久，第 %d 轮%s。要接着推，说一声就行。", r.Round, short)
	}
	return ""
}

// passed is the round that another turn went out right behind, with something he said or
// what it had been waiting for, so that there was no moment to look at it. Nothing is, if it has been looked at or he stopped it.
func (r *pursuit) passed(ctx context.Context, h *Hub, last store.MissionMailboxItem) (*store.MissionMailboxItem, error) {
	var round *store.MissionMailboxItem
	if r.Step != "" {
		items, err := h.store.ListMissionMailbox(ctx, r.Mission)
		if err != nil {
			return nil, err
		}
		if i := slices.IndexFunc(items, func(it store.MissionMailboxItem) bool { return it.RequestID == r.Step }); i >= 0 {
			round = &items[i]
		}
	} else if first, _, err := h.store.TurnFor(ctx, r.Word); err == nil {
		round = &first.Item
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if round == nil || round.ID == last.ID || round.StopAt != nil || round.ThreadID != r.Thread || !slices.Contains([]string{"done", "failed", "interrupted", "reviewed"}, round.Status) ||
		slices.ContainsFunc(r.Rounds, func(e pursuitRound) bool { return e.Command == round.ID }) {
		return nil, nil
	}
	return round, nil
}

func missingWords(items []store.MilestoneItem, missing []int) string {
	if len(missing) == 0 {
		return ""
	}
	var names []string
	for _, n := range missing {
		names = append(names, fmt.Sprint(n))
	}
	return say.T("，%d 条标准里还差第 %s 条", len(items), strings.Join(names, say.T("、")))
}

// judge asks the model on this device how the reply leaves things. What the turn itself has
// put down as left for him, and as still to be done, counts for more, and is all there is
// where no such model runs.
func (r *pursuit) judge(ctx context.Context, h *Hub, it store.MissionMailboxItem, rev domain.MissionRevision, items []store.MilestoneItem, th domain.Thread, ev *pursuitRound) (done bool) {
	reply := h.store.MissionReply(ctx, it)
	if it.Status != "done" || strings.TrimSpace(reply) == "" {
		return false
	}
	report := decide.Report{Goal: rev.Goal, Limits: rev.Constraints, Wanted: rev.Milestones, Reply: reply, Facts: ev.Facts}
	for _, item := range items {
		if item.Evidence != "" {
			report.Proof = append(report.Proof, fmt.Sprintf("%d. %s", item.Number, item.Evidence))
		}
	}
	wrapped, pending, asks, err := h.store.WrapOf(ctx, it.ID)
	if err == nil && asks > 0 {
		ev.Decision = decide.Asks
		return false
	}
	if v, ok := inPassing(ctx, h, decide.Stands(report), onThisDevice, lookPatience); ok && stillLocal(ctx, h, v, th, false) {
		if ev.Decision = decide.Next(v.Answer); ev.Decision == decide.Asks && wrapped {
			ev.Decision = decide.GoOn
		}
		return ev.Decision == decide.Done
	}
	return err == nil && wrapped && pending == 0
}

// evidence is what Alex has on record of a turn, and not what the turn says of itself. Its
// mark tells whether anything new has come of it.
func (r *pursuit) evidence(ctx context.Context, h *Hub, it store.MissionMailboxItem, c store.MissionControl, items []store.MilestoneItem) (pursuitRound, error) {
	ev := pursuitRound{Command: it.ID, Reply: it.ReplyID, Missing: missingOf(items), Broke: it.Status != "done" && r.Spent != it.ID, Own: it.AuthorID == goalAuthor}
	ev.Round = r.Round
	did, err := h.store.TurnDid(ctx, it)
	if err != nil {
		return ev, err
	}
	ev.Files, ev.OK, ev.Failed = len(did.Files), did.OK, did.Failed
	var proof []string
	if len(items) == 0 { // or it has to show in what was made, changed or put on record
		proof = slices.Clone(did.Marks)
	}
	for _, f := range did.Files {
		proof = append(proof, fmt.Sprintf("%s:%d:%d", f.Path, f.Added, f.Removed))
	}
	if c.VerifiedJob() {
		ev.Check = "passed"
		proof = append(proof, domain.ComputeHash(c.Job.Check, c.Job.Change.After))
	}
	made, err := h.store.MadeFor(ctx, r.Mission)
	if err != nil {
		return ev, err
	}
	for _, item := range items {
		proof = append(proof, domain.ComputeHash("criterion", fmt.Sprint(item.Number), item.Evidence))
	}
	proof = append(proof, made...)
	handed, _, err := r.handedOut(ctx, h)
	if err != nil {
		return ev, err
	}
	for _, t := range handed { // what goes on there is progress here
		proof = append(proof, domain.ComputeHash("handed out", string(t.Thread), t.Turn))
	}
	slices.Sort(proof)
	// Something counts once. Repeating a command, or saying the same again, is no progress.
	seen := map[string]bool{}
	for _, old := range r.Rounds {
		for _, mark := range strings.Fields(old.Mark) {
			seen[mark] = true
		}
	}
	var fresh []string
	for _, p := range slices.Compact(proof) {
		if mark := domain.ComputeHash(p)[:10]; !seen[mark] {
			fresh = append(fresh, mark)
		}
	}
	ev.Mark, ev.Progress = strings.Join(fresh, " "), len(fresh) > 0
	return ev, nil
}

// rest puts the goal down and tells him once, in the conversation and where he reads that in
// Feishu, together with the answer if he was not waiting for it.
func (r *pursuit) rest(ctx context.Context, h *Hub, it store.MissionMailboxItem, state, why string) {
	r.State, r.Reason, r.Held, r.Looked = state, why, time.Time{}, it.ID
	told := fmt.Sprint(state, r.Round, r.Revision)
	again := r.Told == told
	r.Told, r.His = told, false
	if !r.save(ctx, h) || again {
		return
	}
	if state == goalMet {
		r.reachedAtDesk(ctx, h)
	}
	th, err := h.store.GetThread(ctx, r.Thread)
	if err != nil {
		return
	}
	line := say.T("目标 · 第 %d 轮：%s", r.Round, why)
	_, _ = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: r.Thread, SenderType: "system", SenderID: "hub", Direction: "internal", Content: line})
	if it.AuthorID == goalAuthor {
		_, _ = h.store.SetUnread(ctx, r.Thread, true)
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": r.Thread})
	words := OutboxPayload{Text: line}
	if it.AuthorID == goalAuthor {
		words.Woke = it.InputID
		words.Text = strings.TrimSpace(h.store.MissionReply(ctx, it) + "\n\n" + line)
	}
	followUpWith(ctx, h, r.Thread, words, fmt.Sprintf("goal-%s-%s-%d-%s", r.ID, state, r.Round, domain.ComputeHash(it.ID)[:8]))
}

// pursuitNow is how a goal is being pursued, as long as that says how it stands: he has not
// taken it up in another way since.
func pursuitNow(ctx context.Context, h *Hub, m domain.Mission) *pursuit {
	if m.Status != domain.MissionActive {
		return nil
	}
	r := pursuitOf(ctx, h, m.ID)
	if r == nil || r.active() || r.State == goalPaused {
		return r
	}
	if last, _, err := h.store.LastTurn(ctx, r.Thread); err != nil || last.Item.ID != r.Looked || r.Revision != m.CurrentRevisionNo {
		return nil
	}
	return r
}

// words is how far it has got, for a list.
func (r *pursuit) words(items []store.MilestoneItem) string {
	text := say.T("第 %d 轮", r.Round)
	if n := len(items); n > 0 {
		text += say.T("，完成标准 %d/%d", n-len(missingOf(items)), n)
	}
	if why, _, _ := strings.Cut(r.Reason, "\n"); why != "" {
		text += " · " + why
	}
	return text
}

// nextRound begins the next round. It is on record before it goes out, so that a restart neither
// loses nor repeats it.
func (r *pursuit) nextRound(ctx context.Context, h *Hub, rev domain.MissionRevision, prior store.MissionMailboxItem, c store.MissionControl) {
	items := criteriaOf(ctx, h, r.Mission)
	missing := missingOf(items)
	r.Step, r.State, r.Reason = domain.NewID("rnd"), goalUnderWay, ""
	r.Round++
	if !r.save(ctx, h) {
		return
	}
	var short []string
	for _, n := range missing {
		short = append(short, fmt.Sprintf("%d. %s", n, strings.TrimRight(inOneLine(items[n-1].Text), "。；;")))
	}
	_, err := h.InstructMission(ctx, r.Mission, MissionInstructRequest{goalRound: r.Round, tier: r.Tier, RequestID: r.Step, ThreadID: r.Thread, AuthorID: goalAuthor, proved: r.Proved,
		Reason: shorten(strings.Join(short, "；"), 300), Instruction: roundWords(r, rev, items, prior, c) + r.handedOutWords(ctx, h)})
	if err != nil {
		if now := pursuitOf(ctx, h, r.Mission); now.active() && now.Step == r.Step {
			now.rest(ctx, h, prior, goalAsks, say.T("没能开始下一轮：%s", inWords(err)))
		}
	}
}

// roundWords is what the model is told at the beginning of a round that nobody has asked for
// in words. What the owner wants in general goes along with every turn anyway.
func roundWords(r *pursuit, rev domain.MissionRevision, items []store.MilestoneItem, prior store.MissionMailboxItem, c store.MissionControl) string {
	var b strings.Builder
	fmt.Fprintf(&b, "接着推进本人交给你的目标，这是第 %d 轮。他不一定在看，不用等他说话。\n\n目标：%s\n", r.Round, rev.Goal)
	if len(rev.Constraints) > 0 {
		b.WriteString("限制：" + strings.Join(rev.Constraints, "；") + "\n")
	}
	if len(items) == 0 {
		b.WriteString("还没有列完成标准。先用 " + ownerRequestTool + " 的 goal 填 milestones，把「怎样算做完」列成能逐条核对的几条，然后接着做。\n")
	} else {
		b.WriteString("完成标准：\n")
		for _, it := range items {
			state := "还没有证据"
			switch {
			case it.Evidence != "":
				state = "已有证据"
			case it.Lost:
				state = "登记过的东西已换掉、作废或没上线，要重新拿出证据"
			case it.Reason != "":
				state = "没做到：" + inOneLine(it.Reason)
			}
			fmt.Fprintf(&b, "%d. %s（%s）\n", it.Number, inOneLine(it.Text), state)
		}
	}
	switch prior.Status {
	case "done":
	case "interrupted", "reviewed":
		b.WriteString("上一轮中途断了。先看清文件和现场做到哪了，做过的不要重复。\n")
	default:
		b.WriteString("上一轮没做完，出错了。先看清原因，不要原样再来一遍。\n")
	}
	b.WriteString(r.refusal(prior.ID, items))
	if u := c.Uncommitted; u.Open() && u.Hold == store.HoldFailed && u.Why != "" {
		b.WriteString("上一轮的改动没通过检查：" + inOneLine(u.Why) + "\n")
	}
	b.WriteString(`
先核对上一轮的结果和现场，只做还差的，直接动手，不要只给计划。
` + goalRules)
	return b.String()
}
