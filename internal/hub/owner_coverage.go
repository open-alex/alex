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
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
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
	Kept     []coverageItem     `json:"kept,omitempty"`  // see keeps
}

func (c ownerCoverage) items() []coverageItem {
	if c.Run == nil {
		return nil
	}
	return c.Run.Items
}

// keeps is what is still to be known of a list when another one takes its place: what he
// took out, and what was only stopped along with the rest.
func (c ownerCoverage) keeps() []coverageItem {
	out := slices.Clone(c.Kept)
	for _, it := range c.items() {
		if out = slices.DeleteFunc(out, it.same); it.Off || it.Halted && it.Step != "" {
			out = append(out, it)
		}
	}
	return out
}

// coverageRun is Alex going through the list by itself. Each piece gets one
// turn. Whether it is finished then is for the owner to say.
type coverageRun struct {
	TrialJudge string           `json:"trial_judge,omitempty"`
	Trial      domain.MessageID `json:"trial,omitempty"`
	ID         string           `json:"id"`
	Until      time.Time        `json:"until"`
	Idle       time.Time        `json:"idle,omitzero"`     // since when nothing could begin
	Why        string           `json:"why,omitempty"`     // nothing more begins, because of this
	Stopped    bool             `json:"stopped,omitempty"` // by the owner
	Proved     bool             `json:"proved,omitempty"`  // whoever had a hand in it, see speaker
	Ended      time.Time        `json:"ended,omitzero"`
	Items      []coverageItem   `json:"items"`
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
	Off     bool             `json:"off,omitempty"`    // he took it out
	Named   bool             `json:"named,omitempty"`  // he asked for this very one
	Copy    string           `json:"copy,omitempty"`   // what its device said of the copy it works in, see lookInCopies
	Looked  string           `json:"looked,omitempty"` // since this step was over
	After   domain.MessageID `json:"after,omitempty"`  // if he says something there after this, it is his again
}

func (it coverageItem) key() string { return cmp.Or(string(it.Mission), string(it.Thread)) }

// same also finds a conversation that has become a goal since.
func (it coverageItem) same(as coverageItem) bool {
	return it.key() == as.key() || it.Thread != "" && it.Thread == as.Thread
}

// What is open about a piece of work, in the order Alex takes it up.
const (
	workBroke    = "broke"    // its last turn did not get done
	workCut      = "cut"      // its last turn broke off with the device, and nobody knows how far it got
	workAnswered = "answered" // there is an answer, and nobody said that this was all
	workWaits    = "never"    // it was written down and never begun
	workStopped  = "stopped"  // he stopped it himself, so it takes his word for that very piece
)

var howOpen = map[string]string{workBroke: say.Later("上次没做完"), workCut: say.Later("上次做到一半断了"), workAnswered: say.Later("已回复，没人确认做完"),
	workWaits: say.Later("还没开始"), workStopped: say.Later("你叫停的")}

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
// go, if he said so. Said again while it goes on, it adds what is new. What he took
// out or goes on with himself stays so.
func takeOver(ctx context.Context, h *Hub, tid domain.ThreadID, since time.Time, proved bool) (string, error) {
	work, err := openWork(ctx, h, tid, since)
	if err != nil {
		return "", err
	}
	defer lockHandover(h)()
	at, was, on := goingOn(ctx, h)
	last, err := listIn(ctx, h, tid)
	if err != nil {
		return "", err
	}
	run, before := newRun(h), was.items()
	if !on && proved && trialAvailable(ctx, h) {
		if last, err := h.store.LastAsked(ctx, tid); err == nil && !last.Unproved && last.By == theOwner {
			run.Trial, run.TrialJudge = last.Message, trialJudge(h)
		}
	}
	if on {
		if run = *was.Run; run.Why != "" {
			return stillEnding(run), nil
		}
	} else if !since.IsZero() { // he answers what the list in this conversation asked him
		before = last.items()
	}
	for _, old := range before {
		his := old.Todo != "" && old.Left == "" && old.Thread != "" && spokeSince(ctx, h, old)
		if !his && !old.Off && (old.Step == "" || !on) {
			continue
		}
		if i := slices.IndexFunc(work, old.same); i >= 0 {
			work[i] = old
		} else if old.Step != "" {
			work = append(work, old)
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
			return slices.Index([]string{workBroke, workCut, workAnswered, workWaits}, it.Todo)
		}
		return cmp.Or(rank(a)-rank(b), a.Since.Compare(b.Since))
	})
	run.Items, run.Idle, run.Proved = work, time.Time{}, run.Proved && proved
	if !slices.ContainsFunc(work, coverageItem.next) && !slices.ContainsFunc(work, func(it coverageItem) bool { return it.Step != "" }) {
		run.Ended = h.now() // there is nothing to go through, and the list says it all
	}
	c := asList(h, run, append(last.keeps(), was.Kept...))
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

// takeNamed goes on with one piece that Alex left alone, now that the owner asks for this
// very one.
func takeNamed(ctx context.Context, h *Hub, tid domain.ThreadID, id string, proved bool) (string, error) {
	latest, err := h.store.LastMessage(ctx)
	if err != nil {
		return "", err
	}
	meant := func(it coverageItem) bool { return string(it.Mission) == id || string(it.Thread) == id }
	open, err := unlessListed(ctx, h, tid, meant)
	if err != nil {
		return "", err
	}
	defer lockHandover(h)()
	at, c, asked, err := listToAdd(ctx, h, tid)
	if err != nil {
		return "", err
	}
	run := *c.Run
	if run.Why != "" {
		return stillEnding(run), nil
	}
	all := slices.Concat(run.Items, asked, open)
	i := slices.IndexFunc(all, meant)
	if i < 0 {
		return "", feishu.RefusalError(say.T("名单里没有这一件"))
	}
	rows, err := rowsOf(ctx, h, run, all[i:i+1])
	if err != nil {
		return "", err
	}
	row := rows[0]
	it := coverageItem{Mission: row.Mission, Thread: row.Thread, Title: row.Title, Since: all[i].Since, Todo: cmp.Or(row.todo, all[i].Todo), Named: true, Copy: all[i].Copy, After: latest}
	th, err := threadOrNone(ctx, h, it.Thread)
	if err != nil {
		return "", err
	}
	if it.Todo == "" && (th.Status == string(domain.SessionInterrupted) || all[i].Off) {
		it.Todo = workStopped
	}
	if err = mayTakeUp(ctx, h, &it, th, ""); err != nil {
		return "", err
	}
	switch {
	case row.live || row.State == pieceDoing || row.State == pieceQueued:
		return say.T("「%s」已经在名单里接着做了。", plainLabel(it.Title, 48)), nil
	case it.Todo == "" || it.Left != "":
		return "", feishu.RefusalError(say.T("「%s」现在不能接着做：%s", plainLabel(it.Title, 48), cmp.Or(it.Left, row.Note)))
	}
	if k := slices.IndexFunc(run.Items, it.same); k >= 0 {
		run.Items[k] = it
	} else {
		run.Items = append(run.Items, it)
	}
	run.Idle, run.Proved = time.Time{}, run.Proved && proved
	if err = saveCoverage(ctx, h, at, asList(h, run, c.Kept)); err != nil {
		return "", err
	}
	if run.Trial != "" {
		return say.T("「%s」接着做，最多 8 轮，最后等你验收。", plainLabel(it.Title, 48)), nil
	}
	return say.T("「%s」接着做，只做一轮，做完在回执里告诉你。", plainLabel(it.Title, 48)), nil
}

// listToAdd is the list to which he adds something: the one that is gone through, or a new
// one that takes the place of the last one in his conversation. asked is what stands on
// that one.
func listToAdd(ctx context.Context, h *Hub, tid domain.ThreadID) (at domain.ThreadID, c ownerCoverage, asked []coverageItem, err error) {
	last, err := listIn(ctx, h, tid)
	if err != nil {
		return "", c, nil, err
	}
	if at, c, on := goingOn(ctx, h); on {
		return at, c, last.items(), nil
	}
	run := newRun(h)
	return tid, ownerCoverage{Run: &run, Kept: last.keeps()}, last.items(), nil
}

// unlessListed is all that is open by now, if what he means does not stand on a list any
// more. He may have seen it on an earlier one. The devices are asked for that, so it is
// done before anybody else has to wait.
func unlessListed(ctx context.Context, h *Hub, tid domain.ThreadID, meant func(coverageItem) bool) ([]coverageItem, error) {
	_, c, asked, err := listToAdd(ctx, h, tid)
	if err != nil || c.Run.Why != "" || slices.ContainsFunc(c.Run.Items, meant) || slices.ContainsFunc(asked, meant) {
		return nil, err
	}
	return openWork(ctx, h, tid, time.Time{})
}

func newRun(h *Hub) coverageRun {
	return coverageRun{ID: domain.NewID("hnd"), Until: h.now().Add(handoverLasts), Proved: true}
}

func asList(h *Hub, run coverageRun, kept []coverageItem) ownerCoverage {
	c := ownerCoverage{At: h.now(), Run: &run, Kept: kept}
	for _, it := range run.Items {
		if it.Mission != "" {
			c.Missions = append(c.Missions, it.Mission)
		} else {
			c.Threads = append(c.Threads, it.Thread)
		}
	}
	return c
}

func stillEnding(run coverageRun) string {
	return say.T("上一次的还在收尾：%s。在跑的停下后这里会有一份回执，那时再说一次，就接着做。", run.Why)
}

// listIn is the list of a conversation, or an empty one if there is none.
func listIn(ctx context.Context, h *Hub, tid domain.ThreadID) (c ownerCoverage, err error) {
	raw, err := h.store.Coverage(ctx, tid)
	if errors.Is(err, sql.ErrNoRows) {
		return c, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &c)
	}
	return c, err
}

// takeOld is his answer to how far back the old work on a list still counts. It is
// only about that: whatever else is on the list stays as it is.
func takeOld(ctx context.Context, h *Hub, tid domain.ThreadID, since time.Time, proved bool) (string, error) {
	old := func(it coverageItem) bool { return it.Old }
	open, err := unlessListed(ctx, h, tid, old)
	if err != nil {
		return "", err
	}
	defer lockHandover(h)()
	at, c, asked, err := listToAdd(ctx, h, tid)
	if err != nil {
		return "", err
	}
	run := *c.Run
	if run.Why != "" {
		return stillEnding(run), nil
	}
	var meant []coverageItem
	for _, it := range slices.Concat(asked, open) {
		if !it.Old {
			continue
		}
		if it.Old = false; it.Since.Before(since) {
			it.Left = say.T("不在你说的时间范围里")
		} else if it.Left, err = whyArchived(ctx, h, it); err != nil {
			return "", err
		} else if it.Left == "" {
			meant = append(meant, it)
		}
		if i := slices.IndexFunc(run.Items, it.same); i >= 0 {
			run.Items[i] = it
		} else {
			run.Items = append(run.Items, it)
		}
	}
	if len(meant) == 0 {
		return say.T("放了很久的那几件都不在这个范围里，名单没有变。"), nil
	}
	run.Idle, run.Proved = time.Time{}, run.Proved && proved
	if err = saveCoverage(ctx, h, at, asList(h, run, c.Kept)); err != nil {
		return "", err
	}
	rows, err := rowsOf(ctx, h, run, meant)
	if err != nil {
		return "", err
	}
	text := say.T("放了很久的里，这 %d 件也接着做，每件只做一轮：", len(meant)) + "\n"
	if run.Trial != "" {
		text = say.T("放了很久的里，这 %d 件也接着做，每件最多 8 轮。", len(meant)) + "\n"
	}
	for _, r := range rows {
		text += r.line()
	}
	return text, nil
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
	halted, dropped, err := earlierLists(ctx, h)
	if err != nil {
		return nil, err
	}
	copies, err := h.store.ThreadsWithCopies(ctx)
	if err != nil {
		return nil, err
	}
	inCopy := lookInCopies(ctx, h, copies)
	seen := map[string]bool{"": true, string(self): true}
	add := func(p ProgressItem, left string) error { // left is why Alex does not take it up by itself
		it := coverageItem{Mission: p.Mission, Thread: p.Thread, Title: p.name(), Since: p.Since, Left: left, After: latest}
		if seen[it.key()] {
			return nil
		}
		seen[it.key()], seen[string(it.Thread)] = true, true
		if own, err := ofMeeting(ctx, h, p); err != nil || own {
			return err
		}
		if it.Todo, err = whatIsOpen(ctx, h, p); err != nil {
			return err
		}
		if it.Todo == workStopped {
			it.Left = cmp.Or(it.Left, say.T("你叫停的"))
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
		it.Copy = inCopy[it.Thread]
		if err := mayTakeUp(ctx, h, &it, th, halted[it.Mission]); err != nil {
			return err
		}
		if i := slices.IndexFunc(dropped, it.same); i >= 0 && it.Todo != "" && it.Left == "" && !spokeSince(ctx, h, coverageItem{Thread: it.Thread, After: dropped[i].After}) {
			it.Left, it.Off = say.T("你说了不做这件"), true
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
			if err := add(it, ""); err != nil {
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
		if err := add(failedItem(c, 1), ""); err != nil {
			return nil, err
		}
	}
	// The page has nothing to say of what he stopped, or of what he has not taken from
	// a copy yet. He is reminded of both, and Alex leaves them to him.
	stopped, err := lastTurns(ctx, h, `t.status='interrupted' AND rtrim(i.updated_at, 'Z')>=?`, sqlTime(h.now().Add(-oldWork)))
	if err != nil {
		return nil, err
	}
	for _, c := range stopped {
		if c.mission != "" || c.settled || c.job != "" {
			continue
		}
		left := say.T("你叫停的")
		if copy := inCopy[c.thread]; copy != "" {
			left += " · " + copy
		}
		if err := add(ProgressItem{Thread: c.thread, Title: c.title, Since: c.ended, Phase: "stopped"}, left); err != nil {
			return nil, err
		}
	}
	for _, th := range copies {
		if inCopy[th.ID] == "" {
			continue
		}
		if err := add(ProgressItem{Thread: th.ID, Title: feishu.CleanThreadTitle(th.Title), Since: th.UpdatedAt, Phase: "replied"}, inCopy[th.ID]); err != nil {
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
	case "stopped":
		return workStopped, nil
	case "outcome_unknown", "review": // reviewed is what it may have done to the files
		return whyCut(ctx, h, it)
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

// whyCut is for a piece whose last turn broke off with its device. If he had stopped it
// before that, it is not for Alex to go on with, whether or not the device ever heard of
// it. A goal that waits for him says so by itself, see mayTakeUp.
func whyCut(ctx context.Context, h *Hub, it ProgressItem) (string, error) {
	last, err := h.store.GetLatestSessionByThread(ctx, it.Thread)
	if errors.Is(err, sql.ErrNoRows) || err == nil && last.Status != domain.SessionOutcomeUnknown {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if it.Mission == "" {
		his, err := h.store.StoppedLast(ctx, last.ID)
		if his {
			return workStopped, err
		}
		return workCut, err
	}
	c, err := h.store.Control(ctx, it.Mission)
	if err != nil || it.Phase == "review" && !brokeOff(c, true) {
		return "", err
	}
	return workCut, nil
}

// whyArchived says so of a piece whose conversation he has archived, for which a list has no
// button: he is done with it unless he asks for this very one.
func whyArchived(ctx context.Context, h *Hub, it coverageItem) (string, error) {
	if it.Thread == "" || it.Named {
		return "", nil
	}
	if away, err := h.store.Archived(ctx, it.Thread); err != nil || !away {
		return "", err
	}
	return say.T("这条对话你归档了"), nil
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
	if it.Todo == "" || it.Left != "" {
		return nil
	}
	away, err := whyArchived(ctx, h, *it)
	if it.Left = away; err != nil || away != "" {
		return err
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
		if c, err := h.store.Control(ctx, it.Mission); err != nil || controlHeld(h, c) && !brokeOff(c, it.Todo == workCut) {
			it.Left = say.T("在等你决定")
		} else if last.AuthorID == handoverAuthor && last.Status == "done" && !it.Named {
			his, err := h.store.OwnerSpoke(ctx, last.ThreadID, last.InputID)
			if err != nil {
				return err
			}
			if !his && th.Unread {
				it.Left = say.T("已经接着做过一轮，你还没看")
			}
		}
	}
	return nil
}

// earlierLists tells which pieces stopped only because he stopped everything, by the
// step that did, and which he took out the last time they were on a list.
func earlierLists(ctx context.Context, h *Hub) (halted map[domain.MissionID]string, dropped []coverageItem, err error) {
	all, err := h.store.Handovers(ctx)
	var lists []ownerCoverage
	for _, raw := range all {
		var c ownerCoverage
		if json.Unmarshal(raw, &c) == nil && c.Run != nil {
			lists = append(lists, c)
		}
	}
	slices.SortFunc(lists, func(a, b ownerCoverage) int { return a.At.Compare(b.At) })
	halted = map[domain.MissionID]string{}
	for _, c := range lists {
		for _, it := range slices.Concat(c.Kept, c.Run.Items) {
			if it.Halted && it.Step != "" {
				halted[it.Mission] = it.Step
			}
			if dropped = slices.DeleteFunc(dropped, it.same); it.Off {
				dropped = append(dropped, it)
			}
		}
	}
	return halted, dropped, err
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
	trial bool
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
	begun   bool             // Alex really gave it a turn
	live    bool             // its step has gone out and is not over
	away    bool             // the device it runs on is not there, and nobody knows how far it got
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
		title := feishu.CleanThreadTitle(th.Title)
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
	v = HandoverView{State: "list", at: c.At, trial: run.Trial != ""}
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
		for _, r := range v.Items {
			if r.begun && !r.live && r.State != pieceDoing {
				done++
			}
		}
		v.State, v.Note = "going", say.T("做过 %d 件，正在做 %d 件，还排着 %d 件", done, doing, n[pieceQueued])
	}
	return v, nil
}

type lane struct {
	id, name string
	items    []ProgressItem
}

// unfinished is everything the page lists that is not done, in its order. Whoever takes
// the work up asks the devices himself what is in the copies, see lookInCopies, so here a
// piece that waits for the owner only because of that is one that was answered.
func (p Progress) unfinished() []lane {
	bare := func(list []ProgressItem) (out []ProgressItem) {
		for _, it := range list {
			if it.Copy != "" {
				it.Detail = it.bare
			}
			if it.Phase != phaseCopy {
				out = append(out, it)
			}
		}
		return out
	}
	replied := slices.Clone(p.Replied)
	for _, it := range p.Owner {
		if it.Phase == phaseCopy && it.Mission != "" {
			it.Phase, it.Detail, it.Message = "replied", it.bare, ""
			replied = append(replied, it)
		}
	}
	return []lane{{"doing", say.T("正在做"), p.Doing}, {"waiting", say.T("等条件"), p.Waiting}, {"owner", say.T("等你"), bare(p.Owner)},
		{"replied", say.T("已回复"), replied}, {"idle", say.T("待开始"), bare(p.Idle)}, {"interrupted", say.T("已中断"), bare(p.Interrupted)}}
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
		row := HandoverRow{Mission: it.Mission, Thread: cmp.Or(it.Thread, at.Thread), Title: cmp.Or(it.Title, at.ProgressItem.name(), feishu.CleanThreadTitle(th.Title))}
		if row.State, row.Note, err = standingOf(ctx, h, run, it, at, th, &row); err != nil {
			return nil, err
		}
		if run.ID != "" {
			row.Label = say.T(pieceNames[row.rank()].name)
			if run.Trial != "" && (row.State == pieceAnswered || row.State == pieceConfirm) {
				row.Label = say.T("等你验收")
			}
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
	row.begun = begun && step.SessionID != ""
	open, err := whatIsOpen(ctx, h, at.ProgressItem)
	if err != nil {
		return "", "", err
	}
	if row.todo = open; row.todo == "" && (it.Halted || it.Named || at.lane == "" && it.Mission == "" && th.Status == string(domain.SessionFailed)) {
		row.todo = it.Todo
	}
	left := leftBehind(ctx, h, *row, it.Copy)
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
		if away := offline(ctx, h, step.NodeID); step.NodeID != "" && away != "" {
			if row.away = true; !run.Ended.IsZero() {
				return pieceUnknown, with(say.T("%s，结果不明", away)), nil
			}
			return pieceDoing, say.T("%s，还不知道做到哪了", away), nil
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
			row.passed = f.small && (f.control.Phase == "done" || f.control.Phase == "over")
			return plainLabel(f.completionDetail(), 120), nil
		}
		return say.T("已标记完成，暂时无法核对交付记录"), nil
	case domain.MissionArchived:
		return say.T("已归档"), nil
	}
	return say.T("当前结果待核对"), nil
}

// leftBehind is what a piece has changed that is not committed, or not in his
// directory yet. No answer may pass for more than it is. copy is what was found in the
// copy it works in, and holds for as long as there is one.
func leftBehind(ctx context.Context, h *Hub, r HandoverRow, copy string) string {
	if c, err := h.store.Control(ctx, r.Mission); err == nil && c.Leftover() != "" {
		return c.Leftover()
	}
	if copy != "" {
		if copies, err := h.store.CopiesOfThread(ctx, r.Thread); err != nil || len(copies) > 0 {
			return copy
		}
	}
	return ""
}

// lookInCopies asks the devices what the copies of these conversations have that is not
// in his directory. It says nothing of those that have nothing. Asked are only so many at
// a time, and no longer than he waits for an answer.
func lookInCopies(ctx context.Context, h *Hub, of []domain.Thread) map[domain.ThreadID]string {
	ctx, cancel := context.WithTimeout(ctx, h.nodes.patience)
	defer cancel()
	found := map[domain.ThreadID]string{}
	var mu sync.Mutex
	var all sync.WaitGroup
	room := make(chan struct{}, 6)
	for _, th := range of {
		all.Go(func() {
			room <- struct{}{}
			defer func() { <-room }()
			if has := inCopies(ctx, h, th.ID); has != "" {
				mu.Lock()
				found[th.ID] = has
				mu.Unlock()
			}
		})
	}
	all.Wait()
	return found
}

func inCopies(ctx context.Context, h *Hub, tid domain.ThreadID) (unsure string) {
	copies, err := h.store.CopiesOfThread(ctx, tid)
	if err != nil {
		return say.T("在副本里做的，现在看不到有没有改动")
	}
	for _, sess := range copies {
		in, err := changesOf(ctx, h, sess, protocol.AllTurns)
		away := offline(ctx, h, sess.NodeID)
		switch {
		case err != nil && away != "":
			unsure = say.T("在副本里做的，%s，看不到有没有改动", away)
		case err != nil:
			unsure = say.T("在副本里做的，现在看不到有没有改动")
		case in.Isolated && (len(in.Files) > 0 || in.AheadCommits > 0 || len(in.Clash) > 0):
			return say.T("改动在副本里，还没放回你的目录")
		}
	}
	return unsure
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
	if mine > 0 && c.Run.Trial != "" {
		head += say.T("我接着做其中 %d 件，同时最多两件，每件最多 8 轮，最后等你验收。", mine)
	} else if mine > 0 {
		head += say.T("我接着做其中 %d 件，同时最多做两件，每件只做一轮，做完停下等你看，要你批准的也停下等你。发布、推送、部署、删除、付费和对外发送都不做，留给你。", mine)
	} else {
		head += say.T("没有我能接着做的。")
	}
	text := head + "\n" + v.sorted(map[string]string{pieceQueued: say.T("接着做"), pieceLeft: say.T("先不动")})
	if old := n[pieceAsk]; old > 0 {
		text += "\n" + say.T("有 %d 件放了两周以上，拿不准你还要不要。多久以内的还算？说一个范围就行，比如「三个月内的都做」。不说就不动。", old) + "\n"
	}
	if slices.ContainsFunc(c.Run.Items, func(it coverageItem) bool { return it.Left != "" && it.Todo != "" }) {
		text += "\n" + say.T("要接着做哪件，说一声。") + "\n"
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
