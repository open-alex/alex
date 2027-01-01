package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/store"
)

// noteChange puts on record what a turn did to the checkout of its project,
// however the turn ended. After a good end it is checked. The model's last
// sentence never decides whether anything was changed or whether it passed.
func noteChange(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, command, outcome string, raw json.RawMessage) error {
	var did struct {
		Files []protocol.TurnFile `json:"files"`
	}
	_ = json.Unmarshal(raw, &did)
	if err := noteHalfIn(ctx, h, sess, command, outcome, len(did.Files) > 0); err != nil {
		return err
	}
	if err := noteHalfInLine(ctx, h, th.MissionID, sess, command, outcome); err != nil {
		return err
	}
	return insist(func() error { return noteOnce(ctx, h, th, sess, command, outcome, raw) })
}

// insist writes to the record of a goal, though a check may end at the same moment.
func insist(write func() error) (err error) {
	for range 5 {
		if err = write(); !errors.Is(err, store.ErrStaleControl) {
			return err
		}
	}
	return nil // closed meanwhile
}

func noteOnce(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, command, outcome string, raw json.RawMessage) error {
	var r protocol.ProjectReport
	_ = json.Unmarshal(raw, &r)
	var pid, stamp string
	err := h.store.Reader().QueryRowContext(ctx, `SELECT project_id,coalesce(json_extract(item,'$.project_scope'),'') FROM instructions WHERE id=? AND session_id=? AND delivery IN ('sent','needs_review','interrupted')`, command, sess.ID).Scan(&pid, &stamp)
	if err != nil || pid == "" {
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return err
	}
	goal, err := openGoal(ctx, h, th.MissionID)
	if err != nil {
		return err
	}
	if r.Change == nil || r.Change.After == "" {
		return noteUnseen(ctx, h, th, sess, goal, raw)
	}
	project, ok, err := h.projectAt(ctx, sess.NodeID, r.Change.Repository)
	if err != nil || !ok || project.ID != pid {
		return err
	}
	stale := stamp == "" || stamp != h.projectScope(ctx, project, goal.ID)
	return noteReport(ctx, h, th, sess, goal, project, r, command, outcome, "", "", stale)
}

// noteBack puts on record what the owner has just had put back out of a copy. It lies
// in his checkout now as if a turn had made it there, but he may want to look at it
// first, or take it back. Not so with what is his directory's own, see bringBack.
func noteBack(ctx context.Context, h *Hub, sess domain.Session, w backWord) {
	th, goal, project, ok := hostedFor(ctx, h, sess, append([]string{sess.CWD}, sess.ScopeRoots...))
	if !ok {
		return
	}
	defer looksAt(h, sess.NodeID, project.Repository)()
	r, heard := whatLies(ctx, h, th, sess.NodeID, goal, project, sess.ID)
	command, outcome := domain.NewID("cmd"), "put back"
	if w.Own {
		outcome = "brought back"
	}
	_ = insist(func() error {
		if !heard {
			return noteUnseen(ctx, h, th, sess, goal, nil)
		}
		return noteReport(ctx, h, th, sess, goal, project, r, command, outcome, "", w.Commit, false)
	})
}

// noteUndone does so with files that he had put back to before a turn though their
// change is in a commit. The device has nothing on that turn any more, and an older
// one does not say which files those are.
func noteUndone(ctx context.Context, h *Hub, sess domain.Session, undone protocol.TurnUndone) {
	th, goal, project, ok := hostedFor(ctx, h, sess, []string{undone.Dir})
	if !ok || !undone.Committed {
		return
	}
	files := undone.InCommit
	if len(files) == 0 {
		files = slices.Concat(undone.Back, undone.Removed)
	}
	defer looksAt(h, sess.NodeID, project.Repository)()
	r, heard := whatLies(ctx, h, th, sess.NodeID, goal, project, "")
	if !heard || r.Files == nil {
		return
	}
	about, title := th.Title, ""
	if m, _, err := h.store.GetMission(ctx, th.MissionID); err == nil {
		about = m.Title
	}
	if c, err := h.store.Control(ctx, th.MissionID); err == nil && c.Job != nil && c.Job.Title != "" {
		title = say.T("撤销「%s」", c.Job.Title)
	}
	th.MissionID, th.Title = "", say.T("撤销「%s」", plainLabel(about, 48)) // if it becomes a thing of its own
	r.Files.Made = within(files, r.Files.Left)
	command := domain.NewID("cmd")
	_ = insist(func() error {
		return noteReport(ctx, h, th, sess, goal, project, r, command, "undone", title, "", false)
	})
}

// hostedFor finds the project that directories of a session belong to, if what is
// done there goes on record.
func hostedFor(ctx context.Context, h *Hub, sess domain.Session, dirs []string) (th domain.Thread, goal domain.Mission, p store.HostedProject, ok bool) {
	th, err := h.store.GetThread(ctx, sess.ThreadID)
	if err != nil || !h.localProfileAllowed(ctx, th) {
		return th, goal, p, false
	}
	if goal, err = openGoal(ctx, h, th.MissionID); err == nil {
		p = h.hostedAt(ctx, goal.ID, sess.NodeID, dirs)
	}
	return th, goal, p, p.ID != ""
}

// inCheckout is the key of one in the lines.
type inCheckout struct {
	node domain.NodeID
	repo string
}

// looksAt is for whoever has a device note what lies in a checkout, until that is on
// record. A turn that is to begin there waits for it, or else what that writes would be
// taken for part of what lay there. It is busy from then on. Nobody waits for longer than
// a device is given to answer.
func looksAt(h *Hub, node domain.NodeID, repo string) (done func()) {
	line := inLine(h, inCheckout{node, repo})
	line.Lock()
	return line.Unlock
}

// afterLooks waits until nobody looks at the checkout that a turn is to work in.
func afterLooks(ctx context.Context, h *Hub, node domain.NodeID, p protocol.DispatchCommandParams) {
	if p.Copy != "" || p.WorktreeMode == "auto" {
		return
	}
	if project := h.hostedAt(ctx, "", node, append([]string{p.CWD}, p.ScopeRoots...)); project.ID != "" {
		looksAt(h, node, project.Repository)()
	}
}

// beside are the other changes that lie in a checkout.
func beside(ctx context.Context, h *Hub, mid domain.MissionID, node domain.NodeID, repo string) (others []*store.Uncommitted) {
	all, _ := h.store.Controls(ctx)
	for _, id := range slices.Sorted(maps.Keys(all)) {
		if u := all[id].Uncommitted; id != mid && u.Open() && u.At(node, repo) {
			others = append(others, u)
		}
	}
	return others
}

// whatLies asks the device what is not committed in a project, and with a session what
// that has changed.
func whatLies(ctx context.Context, h *Hub, th domain.Thread, node domain.NodeID, goal domain.Mission, p store.HostedProject, of domain.SessionID) (protocol.ProjectReport, bool) {
	q := protocol.ProjectProbe{Kind: protocol.ProbeChanges, Repository: p.Repository, Session: of}
	if _, u, _ := leftIn(ctx, h, th.ID, goal.ID, node, p.Repository); u != nil {
		q.Since = u.Change.Base
	}
	var got protocol.ProbeResult
	raw, err := h.nodes.callRPC(ctx, node, protocol.MethodProjectProbe, q, h.nodes.patience)
	heard := err == nil && json.Unmarshal(raw, &got) == nil && got.Change != nil
	return got.ProjectReport, heard
}

// changedIn has what may have to be mended later go by the least of the turns that made it.
func changedIn(ctx context.Context, h *Hub, u *store.Uncommitted, sess domain.Session) {
	proved, err := h.store.TurnProved(ctx, sess.ID)
	u.Proved = err == nil && proved && (u.Proved || u.Permission == "")
	u.Permission = least(u.Permission, sess.PermissionMode)
}

// noteReport does it once a device has said what was changed. The title is for the
// commit, if it is known, and commit is the sentence in which he has ordered that.
func noteReport(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, goal domain.Mission, project store.HostedProject, r protocol.ProjectReport, command, outcome, title string, commit domain.MessageID, stale bool) error {
	mid := goal.ID
	c, err := h.store.Control(ctx, mid)
	if err != nil {
		return err
	}
	// The goal goes on when its time comes, and this does not wait for that. Nor
	// is it mixed with what lies on another device.
	apart := c.WaitID != "" || c.Uncommitted != nil && !c.Uncommitted.At(sess.NodeID, project.Repository)
	if apart {
		if mid, c, err = madeApart(ctx, h, th.ID, sess.NodeID, project.Repository); err != nil {
			return err
		}
	}
	if mid != "" && c.Command == command {
		return nil // told twice
	}
	was, blind, unsure := c.Uncommitted, c.Blind != nil, len(c.Unseen) > 0
	c.Blind = nil
	if !r.Changed() && (was == nil || was.GoesOn()) { // a check goes on, and would find out if somebody else changed something
		if was != nil && c.Phase != "repairing" {
			before := was.HalfDone
			noteHalf(ctx, h, &was.HalfDone, sess, command, outcome, false)
			blind = blind || !sameHalf(was.HalfDone, before)
		}
		if blind {
			_, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: h.now()})
		}
		return err
	}
	if r.Files != nil { // the device tells of a turn that broke off together with the one after it
		c.Heard(sess.ID)
	}
	repair, running := c.Phase == "repairing", c.Harness
	q, err := openChoice(ctx, h, th.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	asks := err == nil && outcome == "done" && q.Turn == command // what it made is half of something, and how that goes on is up to him
	made, gone := c.See(sess.NodeID, r, unsure, beside(ctx, h, mid, sess.NodeID, project.Repository)...)
	finished := !repair && c.Uncommitted != nil && noteHalf(ctx, h, &c.Uncommitted.HalfDone, sess, command, outcome, made)
	if u := c.Uncommitted; !made && u != nil && u.Hold == store.HoldChoice && c.Thread == th.ID {
		made = !leftOpen(ctx, h, th.ID) // there may be nothing left to change after his answer
	} else if !made && u != nil && u.Hold == store.HoldLimit { // or once the quota is back
		turn, _ := h.store.BegunWith(ctx, command, sess.ID)
		_, on := wentOnWith(ctx, h, th.ID, turn)
		made = on || finished
	} else if !made && u != nil && u.Hold == store.HoldHalf { // or when he has had the rest of it done
		made = finished
	}
	if mid == "" {
		if c.Uncommitted == nil {
			return nil
		}
		if mid, err = ofItsOwn(ctx, h, th, sess, project.ID, apart); err != nil {
			return err
		}
	}
	m, _, err := h.store.GetMission(ctx, mid)
	if err != nil {
		return err
	}
	c.Revision, c.Command, c.Apart, c.Node, c.CWD = m.CurrentRevisionNo, command, apart, sess.NodeID, project.Repository
	if made {
		c.Thread, c.Harness, c.Word, c.Told, c.Rechecks = th.ID, sess.Harness, "", "", 0
		if !repair {
			c.Attempt = 0
		}
	}
	u := c.Uncommitted
	if u == nil {
		return settleGone(ctx, h, mid, c, was, fateOf(ctx, h, mid, was, gone, r.Files))
	}
	if project.Finish == "verify" { // nothing of anybody's is committed
		u.Ask, u.Change.DirtyStart = nil, false
	}
	again := !made && outcome == "done" && !asks && unseen(u) && u.Heard == "" // he may have had it finished, and is still to say so
	if made {
		u.Heard, u.Only = "", u.Only && repair
		u.Threads = append(slices.DeleteFunc(slices.Clone(u.Threads), func(id domain.ThreadID) bool { return id == th.ID }), th.ID)
		u.Revision = m.CurrentRevisionNo
		changedIn(ctx, h, u, sess)
		u.Title = title
		saidFirst(ctx, h, u, command, outcome, sess)
		half := (outcome == "put back" || outcome == "brought back") && waitsIn(ctx, h, []domain.ThreadID{th.ID})
		if outcome == "brought back" {
			outcome = "done" // as if it had been made there
		}
		if u.Hold != store.HoldAsk { // that has not been answered
			u.Hold, u.Why = "", ""
		}
		switch {
		case outcome == "handed on": // and goes on right now
			c.Harness = running
		case outcome == "waits" || half: // it goes on with it, wherever it lies now
			holdBack(u, store.HoldLimit)
		case unsure:
			doubt(u)
		case commit != "": // but he may have changed his mind since, or wants to see what another conversation did
			if len(u.Half) > 0 { // he takes it as it is, see checkNow
				c.HalfDone = store.HalfDone{}
			}
			past := maps.Clone(u.Past)
			if past == nil {
				past = map[domain.ThreadID]domain.MessageID{}
			}
			past[th.ID] = commit
			u.LetGo(past)
		case outcome == "put back":
			holdBack(u, store.HoldBack)
		case outcome == "undone":
			holdBack(u, store.HoldUndone)
			u.Agreed = slices.Compact(slices.Sorted(slices.Values(slices.Concat(u.Agreed, r.Files.Made)))) // he has just seen which files go
		case outcome == "interrupted":
			u.Hold, u.Why = store.HoldHalf, say.T("你停下了这一轮，%s 改了还没有检查和提交。", u.What())
		case asks:
			u.Hold, u.Why = store.HoldChoice, say.T("这一轮停下来问你了，%s 改了还没有检查和提交。", u.What())
		case outcome != "done":
			leftHalf(u)
		case stale:
			holdBack(u, store.HoldRevised)
		case free(sess):
			holdBack(u, store.HoldFree)
		case r.Files == nil && r.Change.Conflict != "":
			u.Hold, u.Why = store.HoldBlocked, say.T("%s。", r.Change.Conflict)
		}
		if u.Hold == "" && waitsIn(ctx, h, u.Threads[:len(u.Threads)-1]) { // half of it is from another conversation
			holdBack(u, store.HoldLimit)
		}
	} else if outcome == "done" && len(u.Half) > 0 && (u.Hold == store.HoldHalf || u.Hold == store.HoldLimit && !waitsIn(ctx, h, u.Threads)) && !asks && !stale && !free(sess) && !u.Mixed() {
		if u.Only = false; u.Hold == store.HoldHalf {
			u.Heard = u.Why
		}
		u.Hold = "" // he may have had it finished though nothing was left to change, see nothingHalf
	} else if u.Hold == store.HoldLimit && outcome == "done" && !waitsIn(ctx, h, u.Threads) { // he asked for something else instead
		holdBack(u, store.HoldHalf)
	} else if u.Hold == store.HoldLimit && (outcome == "failed" || outcome == "interrupted") && !waitsIn(ctx, h, u.Threads) {
		leftHalf(u)
	} else if repair && outcome == "done" {
		u.Why = say.T("返修没有产生新改动，已停止重复检查。%s", u.Why)
	} else if was != nil && !slices.Equal(u.Files, was.Files) {
		holdBack(u, u.Hold)
	}
	h.checkNext(ctx, mid, &c, project)
	if outcome == "handed on" || !apart && u.Hold != "" && (outcome == "failed" || outcome == "waits") && stepsLeft(ctx, h, mid) {
		c.Phase, c.Asked = "working", false // the next step of the goal goes on from here
	}
	tell := ""
	if !u.GoesOn() && !asks && u.Hold != store.HoldLimit && (made || repair || again || was.Hold != u.Hold || was.Why != u.Why) {
		tell = heldText(ctx, h, c, m)
	}
	if again {
		u.Heard = u.Why
	}
	if err = tellResult(ctx, h, mid, store.ControlChange{State: c, Tell: tell, Now: h.now()}); err == nil && c.Phase == "checking" && c.Job != nil && u.Title == "" && len(u.Half) == 0 && project.Finish != "verify" {
		titleOfCommit(ctx, h, c, 0)
	}
	return err
}

// saidFirst notes the words that a change began with, and from where on he may have
// said something about it in a conversation that has just changed something.
func saidFirst(ctx context.Context, h *Hub, u *store.Uncommitted, command, outcome string, sess domain.Session) {
	turn, _ := h.store.BegunWith(ctx, command, sess.ID)
	if turn == "" { // a step of a goal, say
		last, _ := h.store.LastSaid(ctx, []domain.ThreadID{sess.ThreadID})
		turn = last[sess.ThreadID]
	}
	if _, known := u.Past[sess.ThreadID]; !known {
		if before, err := h.store.Before(ctx, theOwner, sess.ThreadID, turn, wordsBefore); err == nil { // else it is looked up when it is needed
			u.Past = maps.Clone(u.Past)
			if u.Past == nil {
				u.Past = map[domain.ThreadID]domain.MessageID{}
			}
			u.Past[sess.ThreadID] = before
		}
	}
	if outcome == "put back" || outcome == "brought back" { // it was made in one of the turns before that
		since := map[domain.ThreadID]domain.MessageID{sess.ThreadID: u.Past[sess.ThreadID]}
		if words, err := h.store.OwnersWords(ctx, theOwner, since); err == nil && len(words) > 0 {
			turn = words[0].ID
		}
	}
	u.Said = cmp.Or(u.Said, turn)
}

// noteUnseen remembers a turn whose changes nobody told of, to ask the device once it
// can be asked. A turn that never began on the device changed nothing.
func noteUnseen(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, goal domain.Mission, raw json.RawMessage) error {
	var p struct {
		Unsent bool              `json:"unsent"`
		Class  domain.ErrorClass `json:"error_class"`
		Why    string            `json:"project_error"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.Unsent || p.Class == domain.ErrNotRun || p.Class == domain.ErrNotReady || p.Class == domain.ErrNoWorkdir {
		return nil
	}
	all, err := h.store.HostedProjects(ctx)
	if err != nil {
		return err
	}
	at, hosted := store.MatchProject(all, sess.NodeID, []string{sess.CWD})
	c, err := h.store.Control(ctx, goal.ID)
	mid, apart := goal.ID, c.WaitID != ""
	if err == nil && apart {
		mid, c, err = madeApart(ctx, h, th.ID, sess.NodeID, at.Repository)
	}
	if err == nil && mid == "" {
		if !hosted || raw != nil && p.Why == "" { // the device does not look after this folder
			return nil
		}
		mid, err = ofItsOwn(ctx, h, th, sess, at.ID, apart)
	}
	if err != nil {
		return err
	}
	m, _, err := h.store.GetMission(ctx, mid)
	if err != nil {
		return err
	}
	c.Heard(sess.ID)
	c.Revision, c.Unseen, c.Apart = m.CurrentRevisionNo, append(c.Unseen, sess.ID), apart
	if c.CWD == "" { // nothing was done for it yet
		c.Node, c.CWD = sess.NodeID, at.Repository
	}
	c.Thread, c.Node = cmp.Or(c.Thread, sess.ThreadID), cmp.Or(c.Node, sess.NodeID)
	_, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: h.now()})
	return err
}

// noteLost does so for a turn that its device came back without, or that nobody
// waits for any more.
func noteLost(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session) {
	var hosted bool
	if err := h.store.Reader().QueryRowContext(ctx, `SELECT project_id<>'' FROM instructions WHERE session_id=? AND delivery IN ('sent','needs_review') ORDER BY rowid DESC LIMIT 1`, sess.ID).Scan(&hosted); err != nil || !hosted {
		return
	}
	_ = insist(func() error {
		goal, err := openGoal(ctx, h, th.MissionID)
		if err != nil {
			return err
		}
		return noteUnseen(ctx, h, th, sess, goal, nil)
	})
}

func within(list, set []string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(s string) bool { return !slices.Contains(set, s) })
}

// ofItsOwn opens a small thing for a change that was made for no goal.
func ofItsOwn(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, project string, apart bool) (domain.MissionID, error) {
	about, link := th.Title, th.ID
	back, err := lookedBack(ctx, h, th.ID)
	if err != nil {
		return "", err
	}
	said := about
	if turn, err := h.store.SpokenTurn(ctx, sess.ID); err == nil {
		named, err := h.store.NamedAfter(ctx, th.ID, turn.Message)
		if err != nil {
			return "", err
		}
		if !turn.Picked && (back || th.MissionID != "" || named) { // the conversation goes by something else, and what he picked names no work
			said = cmp.Or(turn.Text, about)
		}
	}
	if th.MissionID != "" { // or else nameThread names both of them
		about = said
	}
	if apart {
		link = ""
	}
	title, goal := shorten(feishu.CleanThreadTitle(about), 70), shorten(feishu.CleanThreadTitle(said), 70)
	m, _, err := h.store.CreateLinkedMission(ctx, domain.Mission{AgentID: th.AgentID, Title: title}, goal, nil, nil, alexAuthor, project, link)
	return m.ID, err
}

func stepsLeft(ctx context.Context, h *Hub, mid domain.MissionID) bool {
	items, _ := h.store.ListMissionMailbox(ctx, mid)
	return slices.ContainsFunc(items, func(it store.MissionMailboxItem) bool { return it.Status == "pending" })
}

// projectAt is the hosted project with this very checkout.
func (h *Hub) projectAt(ctx context.Context, node domain.NodeID, repo string) (store.HostedProject, bool, error) {
	all, err := h.store.HostedProjects(ctx)
	p, ok := store.MatchProject(all, node, []string{repo})
	return p, ok && p.Repository == repo, err
}

// checkNext has a change checked that nothing holds, or finds what does.
func (h *Hub) checkNext(ctx context.Context, mid domain.MissionID, c *store.MissionControl, p store.HostedProject) {
	u, now := c.Uncommitted, h.now()
	switch {
	case !u.GoesOn() && u.Hold != store.HoldAsk:
	case u.ComesAfter(beside(ctx, h, mid, u.Node, u.Change.Repository)):
		u.Hold, u.Why, c.Job, c.Evidence = store.HoldAfter, closeUp(say.T("%s 里前面的改动还在检查和提交，那边提交完就接着检查这一处。", namesWithOwner(ctx, h, mid, u, u.Ask))), nil, nil
	case u.Mixed():
		if u.Hold != store.HoldAsk || u.Why == "" {
			u.Hold, u.Why = store.HoldAsk, askWhy(ctx, h, mid, u)
		}
	case p.Finish != "verify" && u.Change.Branch != p.Branch:
		u.Hold, u.Why = store.HoldBlocked, say.T("工作分支与登记的收尾分支不同，请先核对。")
	default:
		u.Hold, u.Why = "", ""
		change := u.Change
		change.Conflict, change.DirtyStart = "", false
		c.Job = &protocol.ProjectJob{ID: domain.NewID("job"), Step: "check", Check: p.Check, Finish: p.Finish, Change: change, Paths: u.Files, Agreed: u.Agreed, Title: u.Title}
		c.Evidence = nil
	}
	c.Rest(now, now.Add(stallInterval))
}

// holdBack keeps files from being checked. Where the reason names them, it names those
// that are left.
func holdBack(u *store.Uncommitted, why store.Hold) {
	u.Hold = why
	switch why {
	case store.HoldHalf:
		u.Why = say.T("有一轮没做完，%s 改了还没有检查和提交。", u.What())
	case store.HoldLimit:
		u.Why = say.T("额度用完停下了，%s 改了还没有检查和提交。", u.What())
	case store.HoldBack:
		u.Why = say.T("副本里的改动放回来了，%s 还没有检查和提交。", u.What())
	case store.HoldUndone:
		u.Why = say.T("撤销改回来的 %s 还没有检查和提交。", u.What())
	case store.HoldStopped:
		u.Why = say.T("你停下了检查，%s 改了还没有提交。", u.What())
	case store.HoldRevised:
		u.Why = say.T("执行期间目标或托管范围变了，%s 改了还没有检查和提交。", u.What())
	case store.HoldFree:
		u.Why = say.T("这一轮完全放开，改了 %d 个文件，没有检查和提交：%s。", len(u.Files), store.Names(u.Files))
	}
}

func leftHalf(u *store.Uncommitted) {
	u.Hold, u.Why = store.HoldHalf, say.T("这一轮没做完，%s 改了还没有检查和提交。", u.What())
}

// doubt keeps back what a turn left that nobody saw from start to end.
func doubt(u *store.Uncommitted) {
	if !u.Mixed() { // for the project commits nothing
		holdBack(u, store.HoldHalf)
		return
	}
	u.Hold, u.Why = store.HoldAsk, say.T("有一轮没能从头看到尾，分不清 %s 是谁改的，先不检查也不提交。", store.Names(u.Ask))
}

// unseen tells whether that is all he is asked about.
func unseen(u *store.Uncommitted) bool {
	return u.Hold == store.HoldAsk && len(u.Ask) > 0 && len(u.Doubts) == 0 && !u.Raised && !u.Change.DirtyStart
}

// free tells whether nothing was to stop a turn, so that it is not checked either.
func free(sess domain.Session) bool {
	return domain.NormalizePermissionMode(sess.PermissionMode) == domain.PermBypass
}

// askWhy says why the owner has to agree before anything is checked.
func askWhy(ctx context.Context, h *Hub, mid domain.MissionID, u *store.Uncommitted) (why string) {
	if len(u.Ask) == 0 {
		return say.T("本轮开始前已有未提交的文件。请核对范围后决定如何处理。")
	}
	by := map[store.Doubt][]string{}
	for _, name := range u.Ask {
		by[u.Doubts[name]] = append(by[u.Doubts[name]], name)
	}
	for _, one := range []struct {
		store.Doubt
		zh string
	}{
		{store.DoubtFound, say.Later("动手之前，%s 里就有没提交的改动。")},
		{store.DoubtLater, say.Later("这件事改完以后，%s 又被改过，那部分不是这件事改的。")},
		{store.DoubtTaken, say.Later("%s 中间被提交过，现在里面又有新的改动。")},
		{store.DoubtStaged, say.Later("%s 只暂存了一部分。")},
		{"", say.Later("没有记清 %s 是谁改的。")},
	} {
		if files := by[one.Doubt]; len(files) > 0 {
			why = then(why, closeUp(say.T(one.zh, namesWithOwner(ctx, h, mid, u, files))))
		}
	}
	return why
}

// closeUp closes up a sentence behind a full-width bracket, which leaves room by itself.
func closeUp(text string) string { return strings.ReplaceAll(text, "） ", "）") }

// namesWithOwner adds the other goal that left the files there, if that is on record.
func namesWithOwner(ctx context.Context, h *Hub, mid domain.MissionID, u *store.Uncommitted, files []string) string {
	text := store.Names(files)
	if from := h.store.LeftBy(ctx, mid, u.Node, u.Change.Repository, files); from != "" {
		text += say.T("（「%s」留下的）", plainLabel(from, 48))
	}
	return text
}

// wayOn says what the owner can do about files that wait.
func wayOn(c store.MissionControl) string {
	u := c.Uncommitted
	command := say.T(recheckWord(c))
	switch u.Hold {
	case store.HoldAsk:
		return say.T("要一起提交，回「%s」；不要的话，说说怎么处理它们。", command)
	case store.HoldFailed:
		return say.T("想接着做，在这里说一声。想原样再查一次，回「%s」。", command)
	}
	return say.T("想接着做，在这里说一声。不用再改的话，回「%s」。", command)
}

// The two commands that Alex tells the owner to send. The second is for files that were
// checked before, or that the project does not want committed. It does not let go what
// he wants to see first.
var checkAndCommit, checkAgain = say.Later("检查并提交"), say.Later("重新检查")

func recheckWord(c store.MissionControl) string {
	if c.Uncommitted.Hold == store.HoldFailed || c.Job != nil && c.Job.Finish == "verify" {
		return checkAgain
	}
	return checkAndCommit
}

// isRecheck knows them.
func isRecheck(c store.MissionControl, text string) bool { return c.Held() && ordersCheck(text) }

func ordersCheck(text string) bool {
	return ordersCommit(text) || say.Is(command(text), checkAgain)
}

func ordersCommit(text string) bool { return say.Is(command(text), checkAndCommit) }

func command(text string) string { return strings.TrimRight(strings.TrimSpace(text), "。！!.") }

// then puts one sentence after another, with a space where the language has one.
func then(said, next string) string {
	if said == "" || next == "" || strings.HasSuffix(said, "。") {
		return said + next
	}
	return said + " " + next
}

// heldText says in a conversation why a change that was made there is not
// committed.
func heldText(ctx context.Context, h *Hub, c store.MissionControl, m domain.Mission) string {
	way := wayOn(c)
	if u := c.Uncommitted; slices.Contains([]store.Hold{store.HoldFailed, store.HoldHalf, store.HoldRevised}, u.Hold) && pursuitOf(ctx, h, m.ID).active() {
		way = say.T("下一轮接着做。")
	}
	return nameApart(c, m, then(c.Uncommitted.Why, way))
}

// nameApart says what a change is for that the conversation is not about.
func nameApart(c store.MissionControl, m domain.Mission, text string) string {
	if c.Apart {
		return "「" + plainLabel(m.Title, 48) + "」" + text
	}
	return text
}

// fateOf says what became of files that nobody has to check any more. Alex may have
// committed them itself, together with something else the owner has agreed to.
func fateOf(ctx context.Context, h *Hub, mid domain.MissionID, was *store.Uncommitted, how string, f *protocol.ProjectFiles) store.Fate {
	switch {
	case how == "restored":
		return store.Fate{How: how, Text: say.T("改动已经回到原样，没有要提交的了。")}
	case how == "checked":
		return store.Fate{How: how, Text: say.T("改动已经提交，也通过了独立检查。")}
	case was == nil || f == nil:
		return store.Fate{How: how, Text: say.T("改动已经提交，不是 Alex 提交的，没有独立检查过。")}
	}
	with := map[string][]string{} // by the job that committed them, or nothing
	for _, name := range was.Files {
		if job, committed := f.Later[name]; committed {
			with[job] = append(with[job], name)
		}
	}
	text, aside := "", len(with) > 0
	for _, job := range slices.Sorted(maps.Keys(with)) {
		files := store.Names(with[job])
		other, _ := h.store.GetSystemState(ctx, jobKey(job))
		m, _, err := h.store.GetMission(ctx, domain.MissionID(other))
		switch {
		case job == "":
			aside = false
		case other == string(mid):
			aside = false
			text = then(text, say.T("%s 已经提交，也通过了独立检查。", files))
		case err != nil:
			text = then(text, say.T("%s 的改动已经在另一次提交里了。", files))
		default:
			text = then(text, say.T("%s 的改动已经在「%s」那次提交里了。", files, plainLabel(m.Title, 48)))
		}
	}
	switch rest := with[""]; {
	case text == "":
		text = say.T("改动已经提交，不是 Alex 提交的，没有独立检查过。")
	case len(rest) > 0:
		text = then(text, say.T("%s 也已经提交，不是 Alex 提交的，没有独立检查过。", store.Names(rest)))
	}
	return store.Fate{How: how, Text: text, Aside: aside}
}

// jobKey is where a job is put on record that may commit something, so that what it
// was for is known also when that has long gone on.
func jobKey(job string) string { return "project_job:" + job }

// settleGone ends the record of a change that is not in the checkout any more,
// or not only there. A small thing is over then. A goal is where it was before.
// One commit may settle several. The timeline has that commit already, so only their own
// conversations say so then.
func settleGone(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl, was *store.Uncommitted, gone store.Fate) error {
	m, revs, err := h.store.GetMission(ctx, mid)
	if err != nil {
		return err
	}
	text, status := gone.Text, domain.MissionCompleted
	if gone.How == "restored" {
		status = domain.MissionArchived
	}
	op := store.ControlChange{Now: h.now(), Aside: gone.Aside}
	if was != nil && !was.Open() { // they were checked, and no commit was wanted
		c.Uncommitted = nil
		c.Rest(op.Now, op.Now.Add(stallInterval))
		op.State = c
		return tellResult(ctx, h, mid, op)
	}
	if was != nil {
		op.Also = was.Threads
		if gone.How != "restored" { // or he may do it another way now, and still wants to see that first
			last, _ := h.store.LastSaid(ctx, was.Threads)
			_ = h.store.Committed(ctx, last)
		}
	}
	c.Uncommitted, c.Job, c.Evidence, c.Attempt = nil, nil, nil, 0
	left, err := openTasks(ctx, h, mid)
	if err != nil {
		return err
	}
	if left > 0 {
		text = then(text, say.T("还有 %d 个子任务未完成，请核对范围。", left))
	}
	if revs[len(revs)-1].AuthorID == alexAuthor && left == 0 {
		c.Phase, c.Detail, c.Asked, c.AskAt = "over", text, false, time.Time{}
		op.State, op.Close, op.Tell = c, status, text
		op.Unlink = was == nil && c.Gone == nil // there never was a file, and the page still has to show that no answer came
		if c.Apart {
			op.Tell = "「" + plainLabel(m.Title, 48) + "」" + text
		}
		if err = tellResult(ctx, h, mid, op); !errors.Is(err, store.ErrStaleControl) || c.Gone != nil {
			return err
		}
		op.Close, op.Tell = "", "" // its turn is still being wound up, so the next round does it
		c.Gone = &gone
	} else {
		op.Tell, c.Gone = text, nil
		if gone.How == "committed" { // so what was checked before is not all there is
			c.Reached = nil
		}
		if !c.Return() {
			c.Phase, c.Detail, c.Asked, c.AskAt = "review", text, true, time.Time{}
		}
	}
	op.State = c
	return tellResult(ctx, h, mid, op)
}

// seeAgain asks the device what lies in the checkout now. It does so before a
// check that the owner wants, after something was undone, and about a turn that
// never said what it did. It reports whether the record is another one now.
func seeAgain(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) bool {
	node, repo, was := c.Node, c.CWD, c.Uncommitted
	if was != nil {
		node, repo = was.Node, was.Change.Repository
	}
	var turn domain.Session
	if len(c.Unseen) > 0 {
		sess, err := h.store.GetSession(ctx, c.Unseen[0])
		if err != nil {
			return false
		}
		if turn = sess; was == nil {
			node = sess.NodeID
		}
	}
	if c.Blind != nil && !c.Blind.Due(h.now()) {
		return false
	}
	if !h.nodes.IsOnline(node) || turn.ID != "" && turn.NodeID == node && !h.nodes.confirmsIdle(node, turn.ID) {
		return false
	}
	defer looksAt(h, node, repo)()
	if checkoutBusy(ctx, h, mid, node, repo) {
		return false
	}
	now := h.now()
	project, ok, err := h.projectAt(ctx, node, repo)
	if err != nil {
		return false
	}
	save := func(op store.ControlChange) bool {
		op.State, op.Now = c, now
		return tellResult(ctx, h, mid, op) == nil
	}
	if !ok || turn.ID != "" && turn.NodeID != node { // not hosted there any more, and the device would not say
		if c.Heard(turn.ID); was.Open() && !ok {
			was.Look, was.Hold, was.Why = false, store.HoldBlocked, say.T("项目策略已变化，请核对收尾范围。")
			c.Rest(now, now.Add(stallInterval))
		}
		return save(store.ControlChange{})
	}
	q := protocol.ProjectProbe{Kind: protocol.ProbeChanges, Repository: repo, Session: turn.ID}
	if was != nil {
		q.Since = was.Change.Base
	}
	raw, err := h.nodes.callRPC(ctx, node, protocol.MethodProjectProbe, q, h.nodes.patience)
	var refused *protocol.WireError
	var got protocol.ProbeResult
	if err == nil {
		err = json.Unmarshal(raw, &got)
	}
	if no := errors.As(err, &refused) && refused.Ours || errors.Is(err, errOldDevice); err != nil && !no {
		return h.nodes.IsOnline(node) && cannotLook(ctx, h, mid, c, turn.ThreadID, refused) // git did not get through with it, say
	}
	m, revs, err := h.store.GetMission(ctx, mid)
	if err != nil {
		return false
	}
	gone, made := "", false
	c.Blind = nil
	c.Heard(turn.ID)
	if got.Change != nil {
		made, gone = c.See(node, got.ProjectReport, turn.ID != "", beside(ctx, h, mid, node, repo)...)
		reviewRepair(ctx, h, mid, turn.ID)
	}
	u := c.Uncommitted
	if u == nil && was == nil {
		if revs[len(revs)-1].AuthorID == alexAuthor && !c.PutOff && c.Gone == nil && c.Reached == nil && len(c.Unseen) == 0 { // it was only for that turn
			return settleGone(ctx, h, mid, c, nil, store.Fate{How: "restored", Text: say.T("看过了，这一轮没有留下没提交的改动。")}) == nil
		}
		return save(store.ControlChange{})
	}
	if u == nil {
		return settleGone(ctx, h, mid, c, was, fateOf(ctx, h, mid, was, gone, got.Files)) == nil
	}
	u.Look = false
	if turn.ID != "" { // and what it was to do is not done
		noteHalf(ctx, h, &u.HalfDone, turn, "", "failed", false)
	}
	if project.Finish == "verify" {
		u.Ask, u.Change.DirtyStart = nil, false
	}
	if made {
		if !slices.Contains(u.Threads, turn.ThreadID) {
			u.Threads = append(u.Threads, turn.ThreadID)
		}
		u.Revision, u.Title = m.CurrentRevisionNo, ""
		changedIn(ctx, h, u, turn)
		saidFirst(ctx, h, u, "", "", turn)
	}
	more := was == nil || !slices.Equal(u.Files, was.Files)
	if made {
		doubt(u)
	} else if more {
		holdBack(u, u.Hold)
	}
	if more || was.Hold != "" || u.Hold != "" || was.Look || c.Job == nil || u.Change.After != was.Change.After { // otherwise the check that is running is of just that
		h.checkNext(ctx, mid, &c, project)
	} else if c.Phase == "working" { // by a turn that is no more
		c.Rest(now, now.Add(stallInterval))
	}
	op := store.ControlChange{Also: u.Threads}
	if !u.GoesOn() && u.Hold != store.HoldLimit && (was == nil || was.Hold != u.Hold || was.Why != u.Why) {
		op.Tell = heldText(ctx, h, c, m)
	}
	return save(op)
}

// cannotLook keeps the reason why a device cannot tell what lies in the checkout, and
// says so if it is not over in a minute.
func cannotLook(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl, tid domain.ThreadID, refused *protocol.WireError) bool {
	now, was := h.now(), c.Blind
	why := say.T("设备没有按时回答")
	if refused != nil {
		why = refused.Message
	}
	next := store.Blind{Why: why, Since: now}
	if was != nil {
		next.Since, next.Told = was.Since, was.Told
	}
	op := store.ControlChange{Now: now, Also: []domain.ThreadID{tid}}
	if c.Uncommitted != nil {
		op.Also = append(op.Also, c.Uncommitted.Threads...)
	}
	c.Blind = &next
	if now.Sub(next.Since) >= time.Minute && !slices.Contains(next.Told, why) {
		next.Told = append(slices.Clone(next.Told), why)
		op.Tell = blindText(ctx, h, c)
	} else if was != nil && was.Why == why {
		return false
	}
	op.State = c
	return tellResult(ctx, h, mid, op) == nil
}

func blindText(ctx context.Context, h *Hub, c store.MissionControl) string {
	return say.T("%s 看不清项目目录里有哪些改动，原因是「%s」。处理好以后会自动接着看，在那之前不检查，也不提交。", nameOfDevice(ctx, h, c.Node), c.Blind.Why)
}

// reviewRepair settles a repair of Alex's own that a device lost, once it is known
// what that did to the files. There is nothing else about it to ask the owner.
func reviewRepair(ctx context.Context, h *Hub, mid domain.MissionID, sid domain.SessionID) {
	items, _ := h.store.ListMissionMailbox(ctx, mid)
	for _, it := range items {
		if sid != "" && it.SessionID == sid && it.Status == "needs_review" && it.AuthorID == alexAuthor {
			_ = h.store.EndMissionReview(ctx, mid, it.ID, say.T("设备中途断了，这一轮没做完。它改了哪些文件已经查清，没有自动重发。"))
		}
	}
}

// lookAfterUndo has every change in a checkout looked at again of which a turn was
// undone.
func lookAfterUndo(ctx context.Context, h *Hub, sess domain.Session, dir string) {
	ctx = context.WithoutCancel(ctx) // the files are back, whoever still waits for the answer
	all, _ := h.store.Controls(ctx)
	his := func(id domain.MissionID) bool {
		u := all[id].Uncommitted
		return u != nil && slices.Contains(u.Threads, sess.ThreadID)
	}
	ids := slices.Collect(maps.Keys(all))
	slices.SortFunc(ids, func(a, b domain.MissionID) int { // the others go by what that one is now
		switch {
		case his(a) == his(b):
			return cmp.Compare(a, b)
		case his(a):
			return -1
		}
		return 1
	})
	for _, mid := range ids {
		c := all[mid]
		u := c.Uncommitted
		if u == nil || u.Node != sess.NodeID || !strings.HasPrefix(dir+"/", u.Change.Repository+"/") {
			continue
		}
		if u.Look = true; his(mid) {
			u.Marks = nil // for that was the owner by way of Alex
		}
		if c, err := h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: h.now()}); err == nil {
			seeAgain(ctx, h, mid, c)
		}
	}
}

// watchHeld notices when files that wait are committed or put back by somebody
// else, or when what was in their way is gone. It costs the device a git status.
func watchHeld(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) bool {
	u := c.Uncommitted
	if u.Unnamed || c.Blind != nil && !c.Blind.Due(h.now()) || !h.nodes.IsOnline(u.Node) {
		return false
	}
	raw, err := h.nodes.callRPC(ctx, u.Node, protocol.MethodProjectProbe, protocol.ProjectProbe{Kind: protocol.ProbeStatus, Repository: u.Change.Repository}, h.nodes.patience)
	var got protocol.ProbeResult
	if err != nil || json.Unmarshal(raw, &got) != nil || got.Files == nil {
		return false
	}
	missing := func(files []string) bool {
		return slices.ContainsFunc(files, func(f string) bool { return !slices.Contains(got.Files.Left, f) })
	}
	if c.Blind == nil && got.Files.Head == u.Change.Base && !missing(u.Files) && (u.Hold != store.HoldAsk && u.Hold != store.HoldAfter || !missing(u.Ask)) {
		return false
	}
	return seeAgain(ctx, h, mid, c)
}

// checkNow has the files checked as they are, because the owner says so. If he wants
// them committed too, what he was asked about goes along, and nothing that he said
// before keeps them back. If he does not say so, what is only half done in them does.
func checkNow(ctx context.Context, h *Hub, mid domain.MissionID, commit bool) (string, error) {
	c, err := h.store.Control(ctx, mid)
	if err != nil {
		return "", err
	}
	u := c.Uncommitted
	if u.Open() && c.Held() {
		defer looksAt(h, u.Node, u.Change.Repository)()
		if c, err = h.store.Control(ctx, mid); err != nil { // somebody else may have looked meanwhile
			return "", err
		}
		u = c.Uncommitted
	}
	if !u.Open() {
		return "", say.Errorf("没有等着检查的改动")
	}
	if !c.Held() {
		return say.T("已经在检查了，结果出来会告诉你。"), nil
	}
	// A device that is away again was back in between, or nobody would know of these files.
	if err = settleCut(ctx, h, mid, say.T("设备中途断了，这一轮没做完。你让 Alex 照现在的样子检查。"), !h.nodes.IsOnline(u.Node)); err != nil {
		return "", err
	}
	verify := c.Job != nil && c.Job.Finish == "verify"
	switch {
	case commit:
		if len(u.Half) > 0 || unseen(u) { // he has been told, and takes it as it is
			c.HalfDone = store.HalfDone{}
		}
		u.Agree()
		last, err := h.store.LastSaid(ctx, u.Threads)
		if err != nil {
			return "", err
		}
		u.LetGo(last)
	case verify:
		u.HalfDone = store.HalfDone{} // he has read what is not done in them, and that is all he can say
	default:
		u.Only = len(u.Half) > 0
	}
	u.Heard = ""
	// As they are, and not when more is done to them.
	for _, tid := range u.Threads {
		asItIs(ctx, h, tid)
	}
	passed := commit && passedCheck(c) && c.Blind == nil
	commit = commit && !verify
	if h.nodes.IsOnline(u.Node) && !checkoutBusy(ctx, h, mid, u.Node, u.Change.Repository) && noteNow(ctx, h, mid, u) {
		passed = false
	}
	u.Look, u.Hold, u.Why, c.Told, c.Rechecks, c.Blind = !passed, "", "", "", 0, nil
	now, working := h.now(), c.Phase == "working" || c.Phase == "repairing"
	if c.Job != nil && !passed { // so the page shows what is to be checked until the device was asked
		resetCheck(&c)
		c.Job.Step = "check"
	}
	if working { // after that turn
		c.Phase, c.Detail, c.Asked = "working", say.T("正在执行当前指令"), false
	} else {
		c.Rest(now, now.Add(stallInterval))
	}
	if _, err := h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Override: true, Now: now}); err != nil {
		return "", err
	}
	failed, _ := failedTurns(ctx, h)
	for _, f := range failed { // it is up to the check now
		if slices.Contains(u.Threads, f.Thread) {
			_ = h.store.SetSystemState(ctx, seenKey+f.Message, now.UTC().Format(time.RFC3339Nano))
		}
	}
	h.publishControl(mid)
	h.checkSoon(mid, c)
	switch away := offline(ctx, h, u.Node); {
	case away != "" && commit:
		return say.T("已记下。%s，等它回来就检查，通过就提交。", away), nil
	case away != "":
		return say.T("已记下。%s，等它回来就再查一遍。", away), nil
	case passed && !working: // the device looks once more whether it is still that
		return say.T("检查已经通过，这就提交。提交完会告诉你。"), nil
	case commit:
		return say.T("好，检查通过就提交。"), nil
	}
	return say.T("好，再查一遍。"), nil
}

// noteNow has the device say at once what is in the files of a change, for that is what
// he means. What is written there later is not of it, and if the device does not answer
// he is asked about whatever is different by then. What turns of other conversations have
// gone on to make of them is not of it already. It reports whether something is different.
func noteNow(ctx context.Context, h *Hub, mid domain.MissionID, u *store.Uncommitted) (other bool) {
	if u.Unnamed || len(u.WrittenOver(beside(ctx, h, mid, u.Node, u.Change.Repository))) > 0 {
		return false
	}
	raw, err := h.nodes.callRPC(ctx, u.Node, protocol.MethodProjectProbe, protocol.ProjectProbe{Kind: protocol.ProbeChanges, Repository: u.Change.Repository}, h.nodes.patience)
	var got protocol.ProbeResult
	if err != nil || json.Unmarshal(raw, &got) != nil || got.Change == nil || got.Files == nil {
		return false
	}
	return u.Note(got.Change.After, got.Files)
}

// heldIn finds the change that waits for the owner in a conversation: that of its
// goal, or one that was made there while the goal waits for something. If there
// are both, it is the one he heard of last.
func heldIn(ctx context.Context, h *Hub, tid domain.ThreadID) (domain.MissionID, store.MissionControl, error) {
	return changeFrom(ctx, h, tid, store.MissionControl.Held)
}

// beingChecked is the one that nothing holds.
func beingChecked(ctx context.Context, h *Hub, tid domain.ThreadID) (domain.MissionID, store.MissionControl, error) {
	return changeFrom(ctx, h, tid, func(c store.MissionControl) bool { return c.Uncommitted.GoesOn() })
}

func changeFrom(ctx context.Context, h *Hub, tid domain.ThreadID, which func(store.MissionControl) bool) (own domain.MissionID, found store.MissionControl, err error) {
	all, err := h.store.Controls(ctx)
	for mid, c := range all {
		if u := c.Uncommitted; u.Open() && which(c) && (c.Thread == tid || slices.Contains(u.Threads, tid)) && c.Generation > found.Generation {
			own, found = mid, c
		}
	}
	return own, found, err
}

// stopCheck ends the check of what was changed in a conversation, if one is
// running. The files stay as they are.
func stopCheck(ctx context.Context, h *Hub, tid domain.ThreadID) (string, error) {
	mid, c, err := beingChecked(ctx, h, tid)
	if err != nil || mid == "" {
		return "", err
	}
	line := inLine(h, projectSend(mid))
	line.Lock()
	defer line.Unlock()
	u, now := c.Uncommitted, h.now()
	if c.Job != nil && c.Job.Step != "check" && commitBegun(ctx, h, c.Job) {
		return say.T("检查已经通过，正在提交，停不下来。提交完会告诉你。"), nil
	}
	job := c.Job
	holdBack(u, store.HoldStopped)
	c.Rest(now, now)
	if _, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: now}); err != nil {
		return "", err
	}
	h.publishControl(mid)
	if job != nil { // without an answer the device just finds out for nothing
		job.Step = "stop"
		_, _ = h.nodes.callRPC(ctx, u.Node, protocol.MethodProjectJob, *job, 2*time.Second)
	}
	return then(say.T("已停下检查，%s 改了还没有提交。", u.What()), wayOn(c)), nil
}

// askAt is when the owner is asked about work that goes on without a result. A
// check only counts while its device, and Alex itself, is there to do it.
func askAt(h *Hub, c store.MissionControl) time.Time {
	at, u := c.AskAt, c.Uncommitted
	if at.IsZero() || !u.Open() || u.Hold != "" || c.Phase != "checking" && c.Phase != "closing" {
		return at
	}
	since, there := h.nodes.since(u.Node)
	if !there {
		return time.Time{}
	}
	if t := since.Add(stallInterval); t.After(at) {
		return t
	}
	return at
}

func stalled(h *Hub, c store.MissionControl) bool {
	at := askAt(h, c)
	return !at.IsZero() && !h.now().Before(at)
}
