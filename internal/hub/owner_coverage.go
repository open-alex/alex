package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// A handover is a list of references. It grants no additional permissions and
// holds no transcript. How each piece stands is read from the current records on
// every visit, including after an upgrade or restart.
type ownerCoverage struct {
	At       time.Time          `json:"at"`
	Missions []domain.MissionID `json:"missions"`
	Threads  []domain.ThreadID  `json:"threads"`
	Moved    domain.ThreadID    `json:"moved,omitempty"` // he said it again there, and it goes on there
	Run      *coverageRun       `json:"run,omitempty"`   // a list from before 2026-12-23 has none and is only looked at
}

// coverageRun is Alex going through the list by itself. Each piece gets one
// turn. Whether it is finished then is for the owner to say.
type coverageRun struct {
	ID      string         `json:"id"`
	Until   time.Time      `json:"until"`
	Idle    time.Time      `json:"idle,omitzero"`     // since when nothing could begin
	Why     string         `json:"why,omitempty"`     // nothing more begins, because of this
	Stopped bool           `json:"stopped,omitempty"` // by the owner
	Ended   time.Time      `json:"ended,omitzero"`
	Items   []coverageItem `json:"items"`
}

type coverageItem struct {
	Mission domain.MissionID `json:"mission_id,omitempty"`
	Thread  domain.ThreadID  `json:"thread_id,omitempty"`
	Title   string           `json:"title"`
	Since   time.Time        `json:"since,omitzero"`
	Todo    string           `json:"todo,omitempty"`   // what is open about it, if Alex can do something: see openWork
	Left    string           `json:"left,omitempty"`   // why Alex leaves it alone all the same
	Old     bool             `json:"old,omitempty"`    // the owner is asked whether it is meant
	Wait    string           `json:"wait,omitempty"`   // what keeps it from beginning
	Step    string           `json:"step,omitempty"`   // the number of the one instruction it gets
	Halted  bool             `json:"halted,omitempty"` // it was stopped along with the others, not for itself, so it may be taken up again
	Off     bool             `json:"off,omitempty"`    // he took it out after it had begun
	After   domain.MessageID `json:"after,omitempty"`  // if he says something there after this, it is his again
}

func (it coverageItem) key() string { return cmp.Or(string(it.Mission), string(it.Thread)) }

// What is open about a piece of work, in the order Alex takes it up.
const (
	workBroke    = "broke"    // its last turn did not get done
	workAnswered = "answered" // there is an answer, and nobody said that this was all
	workWaits    = "never"    // it was written down and never begun
)

var howOpen = map[string]string{workBroke: say.Later("上次没做完"), workAnswered: say.Later("已回复，没人确认做完"), workWaits: say.Later("还没开始")}

const (
	oldWork       = 14 * 24 * time.Hour // from here on he is asked whether it still counts
	handoverLasts = 12 * time.Hour
)

// goingOn finds the handover that is under way. There is never more than one.
func goingOn(ctx context.Context, h *Hub) (tid domain.ThreadID, c ownerCoverage, on bool) {
	all, err := h.store.Handovers(ctx)
	if err != nil {
		return
	}
	for id, raw := range all {
		var one ownerCoverage
		if json.Unmarshal(raw, &one) == nil && one.Run != nil && one.Run.Ended.IsZero() && (!on || one.At.After(c.At)) {
			tid, c, on = id, one, true
		}
	}
	return
}

func saveCoverage(ctx context.Context, h *Hub, tid domain.ThreadID, c ownerCoverage) error {
	raw, err := json.Marshal(c)
	if err == nil {
		err = h.store.SetCoverage(ctx, tid, raw)
	}
	if err == nil {
		h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
	}
	return err
}

// takeOver makes a conversation the place where the owner handed over all that
// is still open, and has Alex go through it. since is how far back he wants to
// go, if he said so. Said again while it goes on, it adds what is new.
func takeOver(ctx context.Context, h *Hub, tid domain.ThreadID, since time.Time) (string, error) {
	work, err := openWork(ctx, h, tid, since)
	if err != nil {
		return "", err
	}
	defer lockHandover(h)()
	at, was, on := goingOn(ctx, h)
	run := coverageRun{ID: domain.NewID("hnd"), Until: h.now().Add(handoverLasts)}
	if on {
		run = *was.Run
		if run.Why != "" {
			return say.T("上一次的还在收尾：%s。在跑的停下后这里会有一份回执，那时再说一次，就接着做。", run.Why), nil
		}
		for _, old := range run.Items {
			i := slices.IndexFunc(work, func(it coverageItem) bool { return it.key() == old.key() })
			switch his := old.Thread != "" && spokeSince(ctx, h, old); {
			case old.Step == "" || his && i >= 0:
			case i < 0:
				work = append(work, old)
			default:
				work[i] = old
			}
		}
	}
	slices.SortStableFunc(work, func(a, b coverageItem) int {
		rank := func(it coverageItem) int {
			if it.Step != "" {
				return -1
			}
			if it.Left != "" || it.Old || it.Todo == "" {
				return 9
			}
			return slices.Index([]string{workBroke, workAnswered, workWaits}, it.Todo)
		}
		return cmp.Or(rank(a)-rank(b), a.Since.Compare(b.Since))
	})
	run.Items, run.Idle = work, time.Time{}
	if !slices.ContainsFunc(work, coverageItem.next) && !slices.ContainsFunc(work, func(it coverageItem) bool { return it.Step != "" }) {
		run.Ended = h.now() // there is nothing to go through, and the list says it all
	}
	c := ownerCoverage{At: h.now(), Run: &run}
	for _, it := range work {
		if it.Mission != "" {
			c.Missions = append(c.Missions, it.Mission)
		} else {
			c.Threads = append(c.Threads, it.Thread)
		}
	}
	if err = saveCoverage(ctx, h, tid, c); err != nil {
		return "", err
	}
	if on && at != tid {
		if err = saveCoverage(ctx, h, at, ownerCoverage{At: was.At, Moved: tid}); err != nil {
			return "", err
		}
	}
	return whatWasTaken(ctx, h, c)
}

// next tells whether it is Alex's to begin.
func (it coverageItem) next() bool {
	return it.Todo != "" && it.Left == "" && !it.Old && it.Step == ""
}

// openWork lists everything that is not finished, and says of each piece whether
// Alex may take it up.
func openWork(ctx context.Context, h *Hub, self domain.ThreadID, since time.Time) (out []coverageItem, err error) {
	p, err := h.progress(ctx)
	if err != nil {
		return nil, err
	}
	latest, err := h.store.LastMessage(ctx)
	if err != nil {
		return nil, err
	}
	here, err := h.store.GetThread(ctx, self)
	if err != nil {
		return nil, err
	}
	halted, err := haltedSteps(ctx, h)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{"": true, string(self): true}
	add := func(p ProgressItem) error {
		it := coverageItem{Mission: p.Mission, Thread: p.Thread, Title: p.name(), Since: p.Since, After: latest}
		if seen[it.key()] {
			return nil
		}
		seen[it.key()] = true
		if own, err := ofMeeting(ctx, h, p); err != nil || own {
			return err
		}
		if it.Todo, err = whatIsOpen(ctx, h, p); err != nil {
			return err
		}
		if p.Trigger != "" { // its page says how it goes on
			it.Todo = ""
		}
		if it.Mission != "" && it.Mission == here.MissionID {
			it.Todo, it.Left = "", say.T("就是这条对话里的事，在这里直接说")
		}
		var th domain.Thread
		if it.Thread != "" {
			if th, err = threadOrNone(ctx, h, it.Thread); err != nil {
				return err
			}
			if it.Thread = th.ID; th.ID != "" && !h.localProfileAllowed(ctx, th) {
				return nil // what was said with others is not his alone to have done
			}
		}
		if err := mayTakeUp(ctx, h, &it, th, halted[it.Mission]); err != nil {
			return err
		}
		switch {
		case it.Todo == "" || it.Left != "":
		case !since.IsZero() && it.Since.Before(since):
			it.Left = say.T("不在你说的时间范围里")
		case since.IsZero():
			it.Old = h.now().Sub(it.Since) > oldWork
		}
		out = append(out, it)
		return nil
	}
	for _, lane := range p.unfinished() {
		for _, it := range lane.items {
			if err := add(it); err != nil {
				return nil, err
			}
		}
	}
	// The page forgets a failure outside any goal after a week.
	before, err := lastTurns(ctx, h, `t.status='failed' AND t.mission_id='' AND rtrim(i.updated_at, 'Z')<?`, sqlTime(failuresSince(ctx, h)))
	if err != nil {
		return nil, err
	}
	for _, c := range before {
		if c.seen || c.job != "" {
			continue
		}
		if err := add(failedItem(c, 1)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// whatIsOpen says what is open about a piece of work that nobody has in hand and
// nothing stands in the way of. Only this judges it: whatever else is said of a
// piece is what the progress page says. An answer alone never means it is done.
func whatIsOpen(ctx context.Context, h *Hub, it ProgressItem) (string, error) {
	switch it.Phase {
	case "failed":
		return workBroke, nil
	case "replied":
		return workAnswered, nil
	case "idle":
	default:
		return "", nil
	}
	m, _, err := h.store.GetMission(ctx, it.Mission)
	if err != nil {
		return "", err
	}
	box, err := h.store.MissionMailboxProgress(ctx, m)
	last, step := lastStatus(ctx, h, it.Thread), box.Latest
	switch {
	case err != nil:
	case last == string(domain.SessionFailed) || last == string(domain.SessionPausedQuota) || step != nil && step.Status == "failed" && step.SessionID == "":
		return workBroke, nil
	case last == "" && step == nil && (m.CurrentRevisionNo > 1 || !say.Is(m.Ledger.Objective, projectSetupGoal)):
		return workWaits, nil
	}
	return "", err
}

// mayTakeUp adds why Alex leaves a piece alone that looks as if nobody had it.
func mayTakeUp(ctx context.Context, h *Hub, it *coverageItem, th domain.Thread, halted string) error {
	var last store.MissionMailboxItem
	if it.Mission != "" {
		items, err := h.store.ListMissionMailbox(ctx, it.Mission)
		if err != nil {
			return err
		}
		if len(items) > 0 {
			last = items[len(items)-1]
		}
		if it.Todo == "" && it.Left == "" && halted != "" && last.RequestID == halted && last.Status == "interrupted" {
			it.Todo, it.Halted = workBroke, true
		}
	}
	if it.Todo == "" {
		return nil
	}
	if th.ID != "" {
		chat, err := h.store.GetChat(ctx, th.ChatID)
		if err != nil {
			return err
		}
		sess, err := h.store.GetLatestSessionByThread(ctx, th.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		switch {
		case chat.Channel == "trigger":
			it.Left = say.T("定时任务，到点会自己再跑")
		case sess.Status == domain.SessionDetachedExternal:
			it.Left = say.T("你在终端里接着做")
		}
	}
	if it.Mission != "" && it.Left == "" {
		if c, err := h.store.Control(ctx, it.Mission); err != nil || controlHeld(h, c) && !brokeOff(c) {
			it.Left = say.T("在等你决定")
		} else if last.AuthorID == handoverAuthor && last.Status == "done" {
			his, err := h.store.OwnerSpoke(ctx, last.ThreadID, last.InputID)
			if err != nil {
				return err
			}
			if !his {
				it.Left = say.T("已经接着做过一轮，你还没看")
			}
		}
	}
	return nil
}

// haltedSteps are the pieces that stopped only because he stopped everything.
func haltedSteps(ctx context.Context, h *Hub) (map[domain.MissionID]string, error) {
	all, err := h.store.Handovers(ctx)
	halted := map[domain.MissionID]string{}
	for _, raw := range all {
		var c ownerCoverage
		if json.Unmarshal(raw, &c) != nil || c.Run == nil {
			continue
		}
		for _, it := range c.Run.Items {
			if it.Halted && it.Step != "" {
				halted[it.Mission] = it.Step
			}
		}
	}
	return halted, err
}

func threadOrNone(ctx context.Context, h *Hub, id domain.ThreadID) (domain.Thread, error) {
	th, err := h.store.GetThread(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Thread{}, nil
	}
	return th, err
}

func spokeSince(ctx context.Context, h *Hub, it coverageItem) bool {
	his, err := h.store.OwnerSpoke(ctx, it.Thread, it.After)
	return err != nil || his
}

// How a piece of the list stands. A receipt has them in this order.
const (
	pieceDoing    = "doing"
	pieceQueued   = "queued"
	pieceConfirm  = "confirm"
	pieceAnswered = "answered"
	pieceOwner    = "owner"
	pieceFailed   = "failed"
	pieceUnknown  = "unknown"
	pieceStopped  = "stopped"
	pieceMissed   = "missed"
	pieceAsk      = "ask"
	pieceYours    = "yours"
	pieceClosed   = "closed"
	pieceLeft     = "left"
)

var pieceNames = []struct{ state, name string }{
	{pieceDoing, say.Later("正在做")}, {pieceQueued, say.Later("排着")}, {pieceConfirm, say.Later("检查通过，等你确认")},
	{pieceAnswered, say.Later("做了一轮，等你看")}, {pieceOwner, say.Later("等你")}, {pieceFailed, say.Later("没做成")},
	{pieceUnknown, say.Later("结果不明")}, {pieceStopped, say.Later("停下了")}, {pieceMissed, say.Later("没轮到")},
	{pieceAsk, say.Later("放了很久，等你说还做不做")}, {pieceYours, say.Later("你自己接着做")}, {pieceClosed, say.Later("你已经收尾")}, {pieceLeft, say.Later("没动")},
}

// HandoverView is the list as the page shows it, and as every text about it is
// written.
type HandoverView struct {
	State string        `json:"state"` // going, ending, ended, moved, or list for one that nobody goes through
	Note  string        `json:"note,omitempty"`
	Moved *openedFrom   `json:"moved_to,omitempty"`
	Items []HandoverRow `json:"items"`
	at    time.Time
}

type HandoverRow struct {
	Mission domain.MissionID `json:"mission_id,omitempty"`
	Thread  domain.ThreadID  `json:"thread_id,omitempty"`
	Title   string           `json:"title"`
	State   string           `json:"state"`
	Label   string           `json:"label,omitempty"` // the state in words
	Note    string           `json:"note,omitempty"`
	To      string           `json:"to"` // where to look at it
	live    bool             // its step has gone out and is not over
	off     bool             // he called it off, so nothing may run for it
	todo    string           // what is open about it by now
	passed  bool             // Alex closed it itself, once what was changed had passed its checks
}

func handoverView(ctx context.Context, h *Hub, id domain.ThreadID) (v HandoverView, err error) {
	if id == "" {
		return v, nil
	}
	raw, err := h.store.Coverage(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return v, nil
	}
	var c ownerCoverage
	if err == nil {
		err = json.Unmarshal([]byte(raw), &c)
	}
	if err != nil {
		return v, err
	}
	return viewOf(ctx, h, c)
}

func viewOf(ctx context.Context, h *Hub, c ownerCoverage) (v HandoverView, err error) {
	if c.Moved != "" {
		th, err := h.store.GetThread(ctx, c.Moved)
		title := cleanThreadTitle(th.Title)
		return HandoverView{State: "moved", Note: say.T("在「%s」里接着做", plainLabel(title, 48)), Moved: &openedFrom{c.Moved, title}, Items: []HandoverRow{}, at: c.At}, err
	}
	run := cmp.Or(c.Run, &coverageRun{})
	items := run.Items
	if c.Run == nil {
		for _, id := range c.Threads {
			items = append(items, coverageItem{Thread: id})
		}
		for _, id := range c.Missions {
			items = append(items, coverageItem{Mission: id})
		}
	}
	if len(items) == 0 {
		return v, nil
	}
	v = HandoverView{State: "list", at: c.At}
	if v.Items, err = rowsOf(ctx, h, *run, items); err != nil || c.Run == nil {
		return v, err
	}
	n := map[string]int{}
	for _, r := range v.Items {
		n[r.State]++
	}
	switch doing := n[pieceDoing]; {
	case !run.Ended.IsZero():
		v.State, v.Note = "ended", run.Why
	case run.Why != "":
		v.State, v.Note = "ending", say.T("%s。在跑的 %d 件结束后给你回执", run.Why, doing)
	default:
		done := 0
		for _, it := range run.Items {
			if it.Step != "" {
				done++
			}
		}
		v.State, v.Note = "going", say.T("做过 %d 件，正在做 %d 件，还排着 %d 件", max(0, done-doing), doing, n[pieceQueued])
	}
	return v, nil
}

type lane struct {
	id, name string
	items    []ProgressItem
}

// unfinished is everything the page lists that is not done, in its order.
func (p Progress) unfinished() []lane {
	return []lane{{"doing", say.T("正在做"), p.Doing}, {"waiting", say.T("等条件"), p.Waiting}, {"owner", say.T("等你"), p.Owner},
		{"replied", say.T("已回复"), p.Replied}, {"idle", say.T("待开始"), p.Idle}, {"interrupted", say.T("已中断"), p.Interrupted}}
}

// name keeps two waits with the same title and target apart.
func (it ProgressItem) name() string {
	if it.Phase == "replied" && it.WaitID != "" && !it.Since.IsZero() {
		return plainLabel(it.Title, 34) + " · " + it.Since.Local().Format("01-02 15:04")
	}
	return it.Title
}

type standsAt struct {
	ProgressItem
	lane, name string
}

func rowsOf(ctx context.Context, h *Hub, run coverageRun, items []coverageItem) ([]HandoverRow, error) {
	p, err := h.progress(ctx)
	if err != nil {
		return nil, err
	}
	now := map[string]standsAt{}
	for _, lane := range p.unfinished() {
		for _, it := range lane.items {
			for _, key := range []string{string(it.Mission), string(it.Thread)} {
				if _, there := now[key]; !there {
					now[key] = standsAt{it, lane.id, lane.name}
				}
			}
		}
	}
	rows, seen := []HandoverRow{}, map[string]bool{}
	for _, it := range items {
		var th domain.Thread
		if it.Thread != "" {
			if th, err = threadOrNone(ctx, h, it.Thread); err != nil {
				return nil, err
			}
			if goal, _ := openGoal(ctx, h, th.MissionID); run.ID == "" || goal.ID != "" {
				it.Mission = cmp.Or(it.Mission, th.MissionID)
			}
		}
		if seen[it.key()] {
			continue
		}
		seen[it.key()] = true
		at := now[it.key()]
		row := HandoverRow{Mission: it.Mission, Thread: cmp.Or(it.Thread, at.Thread), Title: cmp.Or(it.Title, at.ProgressItem.name(), cleanThreadTitle(th.Title))}
		if row.State, row.Note, err = standingOf(ctx, h, run, it, at, th, &row); err != nil {
			return nil, err
		}
		if run.ID != "" {
			row.Label = say.T(pieceNames[row.rank()].name)
		}
		row.To = "/c/" + string(row.Thread)
		if row.Mission != "" && (row.Thread == "" || row.State == pieceLeft || row.State == pieceQueued) {
			row.To = "/missions/" + string(row.Mission)
		}
		rows = append(rows, row)
	}
	slices.SortStableFunc(rows, func(a, b HandoverRow) int { return a.rank() - b.rank() })
	return rows, nil
}

func (r HandoverRow) rank() int {
	return slices.IndexFunc(pieceNames, func(k struct{ state, name string }) bool { return k.state == r.State })
}

// standingOf says how one piece stands. What the owner did about it himself
// comes before what Alex did.
func standingOf(ctx context.Context, h *Hub, run coverageRun, it coverageItem, at standsAt, th domain.Thread, row *HandoverRow) (state, note string, err error) {
	here := at.name + " · " + plainLabel(at.Detail, 100)
	if at.lane == "" {
		if here, err = offThePage(ctx, h, it, th, row); err != nil {
			return "", "", err
		}
	}
	var step store.MissionMailboxItem
	if it.Step != "" {
		step, err = h.store.StepFor(ctx, it.Mission, it.Step)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", "", err
		}
		row.Thread = cmp.Or(row.Thread, step.ThreadID)
	}
	row.live, row.off = step.Status == "in_flight", run.Stopped || it.Off
	begun := step.ID != "" && step.Status != "pending" && step.Status != "cancelled"
	open, err := whatIsOpen(ctx, h, at.ProgressItem)
	if err != nil {
		return "", "", err
	}
	if row.todo = open; row.todo == "" && (it.Halted || at.lane == "" && it.Mission == "" && th.Status == string(domain.SessionFailed)) {
		row.todo = it.Todo
	}
	left := leftBehind(ctx, h, *row)
	with := func(note string) string {
		if note != "" && left != "" {
			return note + " · " + left
		}
		return note + left
	}
	switch {
	case it.Left != "":
		return pieceLeft, it.Left, nil
	case it.Todo == "":
		return pieceLeft, here, nil
	case row.Thread != "" && spokeSince(ctx, h, coverageItem{Thread: row.Thread, After: it.After}):
		return pieceYours, here, nil
	case step.Status == "cancelled" && run.Why == "" && run.Ended.IsZero():
		return pieceYours, here, nil
	case it.Step == "" && row.todo == "": // it went on without Alex
		return pieceLeft, here, nil
	case it.Old:
		return pieceAsk, say.T("停在 %s", it.Since.Local().Format("2006-01-02")), nil
	case !begun && (run.Why != "" || !run.Ended.IsZero()):
		return pieceMissed, cmp.Or(it.Wait, step.Error), nil
	case !begun:
		return pieceQueued, cmp.Or(it.Wait, with(say.T(howOpen[cmp.Or(row.todo, it.Todo)]))), nil
	}
	switch step.Status {
	case "in_flight":
		if at.Phase == "approval" || at.Phase == "waiting_approval" {
			return pieceOwner, plainLabel(at.Detail, 160), nil
		}
		return pieceDoing, cmp.Or(at.Step, at.Detail), nil
	case "needs_review":
		return pieceUnknown, with(step.Error), nil
	case "interrupted":
		if it.Halted && !run.Stopped {
			return pieceMissed, left, nil
		}
		return pieceStopped, left, nil
	case "failed":
		if step.SessionID == "" {
			return pieceFailed, with(say.T("没能开始：%s", strings.TrimSuffix(step.Error, "。"))), nil
		}
		if at.Phase != "failed" {
			why, next, _ := stopWords(string(domain.SessionFailed), step.Error)
			return pieceFailed, with(didNotGetDone(why, next, 1)), nil
		}
		return pieceFailed, plainLabel(at.Detail, 160), nil
	}
	reply := lastLine(h.store.MissionReply(ctx, step))
	switch {
	case at.lane == "" && !row.passed:
		return pieceClosed, here, nil
	case at.lane == "": // that was one change, and whether it is all he wanted is his to say
		return pieceAnswered, here, nil
	case at.lane != "doing" && lastStatus(ctx, h, row.Thread) == string(domain.SessionInterrupted): // a turn after the step
		return pieceStopped, with(say.T("检查没过，返修没有做完")), nil
	case at.Phase == "confirm":
		return pieceConfirm, plainLabel(at.Detail, 160), nil
	case open == workAnswered:
		return pieceAnswered, with(reply), nil
	case at.lane == "doing": // its turn is over, and what it made is being checked
		return pieceDoing, plainLabel(at.Detail, 100), nil
	}
	return pieceOwner, here, nil
}

// offThePage is for what the progress page does not list any more.
func offThePage(ctx context.Context, h *Hub, it coverageItem, th domain.Thread, row *HandoverRow) (string, error) {
	if it.Mission == "" {
		switch th.Status {
		case "completed":
			return say.T("对话已回复，未核验交付"), nil
		case "failed":
			return say.T("对话没做完"), nil
		case "interrupted":
			return say.T("对话已停止"), nil
		}
		return say.T("执行结果待核对"), nil
	}
	m, _, err := h.store.GetMission(ctx, it.Mission)
	if err != nil {
		return "", err
	}
	row.Title = cmp.Or(row.Title, m.Title)
	switch m.Status {
	case domain.MissionCompleted:
		if f, err := h.deliveryFacts(ctx, m); err == nil {
			row.passed = f.small && f.control.Phase == "done"
			return plainLabel(f.completionDetail(), 120), nil
		}
		return say.T("已标记完成，暂时无法核对交付记录"), nil
	case domain.MissionArchived:
		return say.T("已归档"), nil
	}
	return say.T("当前结果待核对"), nil
}

// leftBehind is what a piece has changed that is not committed, or not in his
// directory yet. No answer may pass for more than it is.
func leftBehind(ctx context.Context, h *Hub, r HandoverRow) string {
	if c, err := h.store.Control(ctx, r.Mission); err == nil && c.Leftover() != "" {
		return c.Leftover()
	}
	if copies, _ := h.store.CopiesOfThread(ctx, r.Thread); len(copies) > 0 {
		return say.T("改动在副本里，还没放回你的目录")
	}
	return ""
}

func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return plainLabel(lines[len(lines)-1], 100)
}

// line is one row as it is written in a conversation.
func (r HandoverRow) line() string {
	text := fmt.Sprintf("- [%s](%s)", plainLabel(r.Title, 52), r.To)
	if r.Note != "" {
		text += " · " + r.Note
	}
	return text + "\n"
}

const rowsInText = 10

// sorted writes the rows of a list under what they have in common, by the names
// given for that or the usual ones.
func (v HandoverView) sorted(names map[string]string) string {
	var b strings.Builder
	for rest := v.Items; len(rest) > 0; {
		n := slices.IndexFunc(rest, func(r HandoverRow) bool { return r.State != rest[0].State })
		if n < 0 {
			n = len(rest)
		}
		fmt.Fprintf(&b, "\n**%s · %d**\n", cmp.Or(names[rest[0].State], rest[0].Label), n)
		for _, r := range rest[:min(n, rowsInText)] {
			b.WriteString(r.line())
		}
		if n > rowsInText {
			b.WriteString(say.T("- 还有 %d 件，打开这条对话可以看全\n", n-rowsInText))
		}
		rest = rest[n:]
	}
	return b.String()
}

// whatWasTaken is what he is told when he hands work over.
func whatWasTaken(ctx context.Context, h *Hub, c ownerCoverage) (string, error) {
	if len(c.Run.Items) == 0 {
		return say.T("没有没完成的事：没有未完成的事项，没有在跑的对话，也没有等你批准的。"), nil
	}
	v, err := viewOf(ctx, h, c)
	if err != nil {
		return "", err
	}
	n := map[string]int{}
	for _, r := range v.Items {
		n[r.State]++
	}
	head := say.T("没完成的有 %d 件。", len(v.Items))
	mine := n[pieceQueued] + n[pieceDoing]
	if mine > 0 {
		head += say.T("我接着做其中 %d 件，同时最多做两件，每件只做一轮。做完停下等你看，要批准、花钱或对外发的也停下等你。", mine)
	} else {
		head += say.T("没有我能接着做的。")
	}
	text := head + "\n" + v.sorted(map[string]string{pieceQueued: say.T("接着做"), pieceLeft: say.T("先不动")})
	if old := n[pieceAsk]; old > 0 {
		text += "\n" + say.T("有 %d 件放了两周以上，拿不准你还要不要。多久以内的还算？说一个范围就行，比如「三个月内的都做」。不说就不动。", old) + "\n"
	}
	if mine > 0 {
		text += "\n" + say.T("都过一遍后在这里给你一份回执。要停就点停止，或者说一声。")
	}
	return strings.TrimSpace(text), nil
}

func (h *Hub) coverageReport(ctx context.Context, id domain.ThreadID) (string, error) {
	v, err := handoverView(ctx, h, id)
	if err != nil || v.State == "" {
		return "", err
	}
	var b strings.Builder
	b.WriteString(say.T("交接于 %s · 核对至 %s\n\n", v.at.Local().Format("01-02 15:04"), h.now().Local().Format("01-02 15:04")))
	if v.State == "moved" {
		return b.String() + v.Note + fmt.Sprintf("：[%s](/c/%s)", plainLabel(v.Moved.Title, 52), v.Moved.ID), nil
	}
	if v.Note != "" {
		b.WriteString(v.Note + "\n\n")
	}
	for _, r := range v.Items {
		if r.State != pieceLeft {
			r.Note = strings.TrimSuffix(r.Label+" · "+r.Note, " · ")
		}
		b.WriteString(r.line())
	}
	return strings.TrimSpace(b.String()), nil
}
