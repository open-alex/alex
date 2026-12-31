package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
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

// Alex goes through what the owner handed over, normally once per item.
// Only an explicitly enabled local trial may extend a turn. A turn never
// starts another piece. Record each step before it goes out.

const (
	handoverAuthor = "handover" // whose instruction a step is, in the mailbox of its goal
	handoverTurns  = 2          // at a time
)

var linkInText = regexp.MustCompile(`\[([^\]\n]+)\]\([^)\s]+\)`)

type handoverLine struct{} // key in Hub.lines for changing the list, in Hub.placing for going through it

func lockHandover(h *Hub) (release func()) {
	line, _ := h.lines.LoadOrStore(handoverLine{}, &sync.Mutex{})
	line.(*sync.Mutex).Lock()
	return line.(*sync.Mutex).Unlock
}

// editRun changes the handover if it is still under way and change wants to.
func editRun(ctx context.Context, h *Hub, id string, change func(*coverageRun) bool) (bool, error) {
	defer lockHandover(h)()
	tid, c, on := goingOn(ctx, h)
	if !on || c.Run.ID != id || !change(c.Run) {
		return false, nil
	}
	return true, saveCoverage(ctx, h, tid, c)
}

// editPiece does so for one piece, which may have moved on the list since.
func editPiece(ctx context.Context, h *Hub, id, key string, change func(*coverageRun, *coverageItem) bool) (bool, error) {
	return editRun(ctx, h, id, func(r *coverageRun) bool {
		i := slices.IndexFunc(r.Items, func(it coverageItem) bool { return it.key() == key })
		return i >= 0 && change(r, &r.Items[i])
	})
}

func watchHandover(ctx context.Context, h *Hub) {
	for tick := time.NewTicker(5 * time.Second); ; {
		select {
		case <-ctx.Done():
			tick.Stop()
			return
		case <-tick.C:
			carryOn(ctx, h)
		}
	}
}

// carryOn begins what may begin now, and ends the handover when nothing is left.
func carryOn(ctx context.Context, h *Hub) {
	if _, busy := h.placing.LoadOrStore(handoverLine{}, true); busy {
		return
	}
	defer h.placing.Delete(handoverLine{})
	if h.cfg.ContinueTrial != "" {
		advanceContinuations(ctx, h)
	}
	for ctx.Err() == nil {
		tid, c, on := goingOn(ctx, h)
		if !on || !carryOnce(ctx, h, tid, *c.Run) {
			return
		}
	}
}

// carryOnce reports true when it began something, and it is worth another look.
func carryOnce(ctx context.Context, h *Hub, tid domain.ThreadID, run coverageRun) bool {
	rows, err := rowsOf(ctx, h, run, run.Items)
	if err != nil {
		return false
	}
	// Something may have gone out at the very moment he called it off. What cannot
	// be stopped now is tried again at the next look.
	_, _ = stopPieces(ctx, h, run.ID, rows)
	if heardThere(ctx, h, tid) {
		return false
	}
	if why := whyEnough(ctx, h, run); why != "" && run.Why == "" {
		// What has not gone out never does. What runs comes to its end.
		ok, _ := editRun(ctx, h, run.ID, func(r *coverageRun) bool { r.Why = why; return true })
		dropPending(ctx, h, run, why)
		dropQueued(ctx, h, run.ID, rows)
		return ok
	}
	if seeCopies(ctx, h, run, rows) {
		return true
	}
	doing, away := 0, false // what a device that is not there works on keeps nothing else waiting
	for _, r := range rows {
		if away = away || r.away; r.State == pieceDoing && !r.away {
			doing++
		}
	}
	var waits map[string]string
	stuck := true
	if h.cfg.ContinueTrial != "" && run.Why == "" && doing+otherContinuations(ctx, h, run.ID) >= handoverTurns && slices.ContainsFunc(rows, func(row HandoverRow) bool { return row.State == pieceQueued }) {
		return false
	}
	if run.Why == "" && doing < handoverTurns {
		var i int
		if i, waits, stuck = nextPiece(ctx, h, run, rows); i >= 0 {
			it := run.Items[i]
			it.Todo = cmp.Or(rows[slices.IndexFunc(rows, func(r HandoverRow) bool { return isOf(r, it) })].todo, it.Todo)
			return begin(ctx, h, run.ID, it)
		}
	}
	if away || len(waits) > 0 || !run.Idle.IsZero() {
		// Nobody else ends what stands in the way, so it is not worth all night.
		hopeless := doing == 0 && stuck && (away || len(waits) > 0)
		over := hopeless && !run.Idle.IsZero() && h.now().Sub(run.Idle) >= timeToReturn
		_, _ = editRun(ctx, h, run.ID, func(r *coverageRun) bool {
			was, _ := json.Marshal(r)
			for i := range r.Items {
				if why, ok := waits[r.Items[i].key()]; ok {
					r.Items[i].Wait = why
				}
			}
			if !hopeless {
				r.Idle = time.Time{}
			} else if r.Idle.IsZero() {
				r.Idle = h.now()
			}
			now, _ := json.Marshal(r)
			return string(was) != string(now)
		})
		if over {
			dropQueued(ctx, h, run.ID, rows)
		} else if hopeless || len(waits) > 0 {
			return false
		}
	}
	if doing == 0 && !waitingForTrial(ctx, h, run) {
		endHandover(ctx, h, tid, run.ID)
	}
	return false
}

// seeCopies writes down what the turn of a piece left in a copy, once it is over. It
// reports whether there was one that nobody had looked at.
func seeCopies(ctx context.Context, h *Hub, run coverageRun, rows []HandoverRow) bool {
	over := map[string]domain.ThreadID{} // by the step
	var where []domain.Thread
	for _, it := range run.Items {
		i := slices.IndexFunc(rows, func(r HandoverRow) bool { return isOf(r, it) })
		if it.Step != it.Looked && i >= 0 && rows[i].begun && !rows[i].live {
			over[it.Step], where = rows[i].Thread, append(where, domain.Thread{ID: rows[i].Thread})
		}
	}
	if len(over) == 0 {
		return false
	}
	found := lookInCopies(ctx, h, where)
	ok, _ := editRun(ctx, h, run.ID, func(r *coverageRun) bool {
		for i, it := range r.Items {
			if tid, ok := over[it.Step]; ok {
				r.Items[i].Copy, r.Items[i].Looked = found[tid], it.Step
			}
		}
		return true
	})
	return ok
}

// heardThere tells whether the owner is being answered in the conversation he
// handed the work over in. He may be calling it off.
func heardThere(ctx context.Context, h *Hub, tid domain.ThreadID) bool {
	_, busy, err := underWay(ctx, h, tid)
	if err != nil || !busy {
		return err != nil
	}
	sess, err := h.store.GetLatestSessionByThread(ctx, tid)
	return err != nil || sess.Status != domain.SessionWaitingApproval && h.nodes.IsOnline(sess.NodeID)
}

// whyEnough is what ends a handover before all of it was looked at.
func whyEnough(ctx context.Context, h *Hub, run coverageRun) string {
	if run.Trial != "" && (!run.Proved || run.TrialJudge != trialJudge(h) || !trialAvailable(ctx, h) || !trialGrant(ctx, h, run.Trial)) {
		return say.T("任务或授权有变化，已停止接着做。")
	}
	if paused, reason := h.IsBudgetPaused(ctx); paused {
		return say.T("%s，先停在这里", reason)
	}
	if !h.now().Before(run.Until) {
		return say.T("已经过了 12 小时，先停在这里")
	}
	return ""
}

func dropPending(ctx context.Context, h *Hub, run coverageRun, why string) {
	for _, it := range run.Items {
		if it.Step != "" {
			_ = h.store.CancelStep(ctx, it.Mission, it.Step, why)
		}
	}
}

// dropQueued takes back what waits for a slot on its device, for another time.
func dropQueued(ctx context.Context, h *Hub, run string, rows []HandoverRow) {
	for _, r := range rows {
		if r.Thread == "" || !r.live || r.State != pieceDoing {
			continue
		}
		if turns, _ := h.store.LiveTurns(ctx, r.Thread); slices.ContainsFunc(turns, func(d store.Delivery) bool { return d.State == "queued" }) {
			_ = halt(ctx, h, run, r)
		}
	}
}

func isOf(r HandoverRow, it coverageItem) bool {
	return it.Mission != "" && r.Mission == it.Mission || it.Mission == "" && r.Thread == it.Thread
}

// nextPiece finds the next piece that can begin right now. Of the others it tells what
// they wait for, and whether that is only a device or the owner.
func nextPiece(ctx context.Context, h *Hub, run coverageRun, rows []HandoverRow) (next int, waits map[string]string, stuck bool) {
	waits, stuck = map[string]string{}, true
	busy, err := projectsAtWork(ctx, h)
	for i, it := range run.Items {
		if !slices.ContainsFunc(rows, func(r HandoverRow) bool { return r.State == pieceQueued && isOf(r, it) }) {
			continue
		}
		given := false // it goes out by itself as soon as its conversation is free
		if it.Step != "" {
			_, e := h.store.StepFor(ctx, it.Mission, it.Step)
			given = !errors.Is(e, sql.ErrNoRows)
		}
		holder, e := holderOf(ctx, h, it)
		project, e2 := projectOf(ctx, h, it)
		if err := cmp.Or(err, e, e2); err != nil {
			waits[it.key()], stuck = it.Wait, false
			continue
		}
		nobody := canTake(ctx, h, store.MissionMailboxItem{MissionID: it.Mission, ThreadID: it.Thread, AuthorID: handoverAuthor})
		switch {
		case nobody != nil:
			waits[it.key()] = strings.TrimSuffix(inWords(nobody), "。")
		case holder == domain.SessionWaitingApproval:
			waits[it.key()] = say.T("同一目录里有一件在等你批准")
		case holder != "" || busy[project]:
			waits[it.key()], stuck = say.T("等同一目录里的另一件做完"), false
		case given:
			waits[it.key()], stuck = say.T("等这条对话里的上一轮结束"), false
		default:
			return i, nil, false
		}
	}
	return -1, waits, stuck
}

// holderOf is the state of the turn that works in the directory in which a piece is done,
// if another conversation does.
func holderOf(ctx context.Context, h *Hub, it coverageItem) (domain.SessionStatus, error) {
	if it.Thread != "" {
		return h.store.DirectoryHolder(ctx, it.Thread)
	}
	w, err := h.store.MissionWorkspace(ctx, it.Mission, 0)
	at := []store.ProjectFolder{{NodeID: w.Node, Path: w.CWD}}
	if err == nil && w.CWD == "" {
		var projects []store.Project
		projects, err = h.store.ListProjects(ctx)
		if i := slices.IndexFunc(projects, func(p store.Project) bool { return p.ID == w.ProjectID }); i >= 0 {
			at = projects[i].Folders
		}
	}
	if err != nil {
		return "", err
	}
	return h.store.HolderIn(ctx, at)
}

// projectsAtWork are the hosted projects in which something is being done or
// checked. Their changes are committed one after the other. Nobody knows when a device
// that is not there goes on with its own.
func projectsAtWork(ctx context.Context, h *Hub) (map[string]bool, error) {
	hosted, err := h.store.HostedProjects(ctx)
	if err != nil || len(hosted) == 0 {
		return nil, err
	}
	p, err := h.progress(ctx)
	busy := map[string]bool{}
	for _, it := range p.Doing {
		if it.Mission == "" || it.Phase == "offline" {
			continue
		}
		w, err := h.store.MissionWorkspace(ctx, it.Mission, 0)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(hosted, func(p store.HostedProject) bool { return p.ID == w.ProjectID }) {
			busy[w.ProjectID] = true
		}
	}
	return busy, err
}

// projectOf is the hosted project a piece belongs to, or will once it is a goal.
func projectOf(ctx context.Context, h *Hub, it coverageItem) (string, error) {
	if it.Mission != "" {
		w, err := h.store.MissionWorkspace(ctx, it.Mission, 0)
		return w.ProjectID, err
	}
	hosted, err := h.store.HostedProjects(ctx)
	if err != nil {
		return "", err
	}
	sess, err := h.store.GetLatestSessionByThread(ctx, it.Thread)
	if err != nil {
		return "", err
	}
	dirs := slices.DeleteFunc(append([]string{sess.CWD}, sess.ScopeRoots...), func(dir string) bool { return !strings.HasPrefix(dir, "/") })
	if len(dirs) == 0 {
		return "", nil
	}
	p, _ := store.MatchProject(hosted, sess.NodeID, dirs)
	return p.ID, nil
}

// begin gives a piece its one turn. It reports false if the list could not be
// changed, or has changed meanwhile.
func begin(ctx context.Context, h *Hub, run string, it coverageItem) bool {
	key, was := it.key(), it.Step
	left := func(why string) bool {
		ok, _ := editPiece(ctx, h, run, key, func(_ *coverageRun, it *coverageItem) bool {
			it.Step, it.Left = "", why
			return true
		})
		return ok
	}
	leave := func(err error) bool { return left(say.T("没能开始：%s", strings.TrimSuffix(inWords(err), "。"))) }
	th, err := threadOrNone(ctx, h, it.Thread)
	if now := it; err == nil { // he may have it in hand since the list was made
		if err = mayTakeUp(ctx, h, &now, th, ""); now.Left != "" {
			return left(now.Left)
		}
	}
	if err != nil {
		return leave(err)
	}
	if it.Mission == "" {
		if it.Mission, err = asGoal(ctx, h, it); err != nil {
			return leave(err)
		}
	}
	m, revs, err := h.store.GetMission(ctx, it.Mission)
	if err != nil || len(revs) == 0 {
		return leave(cmp.Or(err, sql.ErrNoRows))
	}
	if it.Todo == workCut {
		if err = settleCut(ctx, h, m.ID, say.T("设备中途断了，这一轮没做完。你让 Alex 接着做，下一轮先看清它做到哪了。"), false); err != nil {
			return leave(err)
		}
	}
	it.Copy = lookInCopies(ctx, h, []domain.Thread{{ID: it.Thread}})[it.Thread]
	it.Step, it.Wait, it.Halted = domain.NewID("hnd"), "", false
	var grant domain.MessageID
	var until time.Time
	proved, own := false, ownDoing(ctx, h, revs[len(revs)-1], it.Thread)
	ok, err := editPiece(ctx, h, run, key, func(r *coverageRun, now *coverageItem) bool {
		if r.Why != "" || now.Step != was || now.Left != "" {
			return false
		}
		*now, r.Idle, proved = it, time.Time{}, r.Proved && own
		grant, until = r.Trial, r.Until
		return true
	})
	if !ok || err != nil {
		return false
	}
	key = it.key()
	round := 0
	if grant != "" {
		if !proved || !trialAvailable(ctx, h) || trialOf(ctx, h, m.ID).active() {
			return left(say.T("任务或授权有变化，已停止接着做。"))
		}
		round = 1
	}
	var res MissionInstructResult
	if res, err = h.InstructMission(ctx, m.ID, MissionInstructRequest{boundedRound: round, RequestID: it.Step, AuthorID: handoverAuthor, proved: proved, ThreadID: it.Thread, afterCut: it.Todo == workCut, Instruction: oneRound(revs[len(revs)-1], round > 0, it.Todo, leftBehind(ctx, h, HandoverRow{Mission: it.Mission, Thread: it.Thread}, it.Copy))}); err != nil {
		return leave(err)
	}
	if round > 0 && res.Item.ID != "" {
		startBatchTrial(ctx, h, m, it, grant, until, run, res.Item)
	}
	return true
}

// ownDoing tells whether a piece is what the owner has set going, or Alex for him: the goal
// as it stands, and what was said last in its conversation. That Alex is to go on is one
// word of his for all that is open, and a program may have written some of it. Where an
// earlier version did not note who it was, it was he, as with everything else of that time.
func ownDoing(ctx context.Context, h *Hub, goal domain.MissionRevision, tid domain.ThreadID) bool {
	his := []string{theOwner, "owner-web", itself, alexAuthor} // the second is how earlier versions signed for his page
	if !slices.Contains(his, goal.AuthorID) {
		return false
	}
	if tid == "" {
		return true
	}
	last, err := h.store.LastAsked(ctx, tid)
	return errors.Is(err, sql.ErrNoRows) || err == nil && (last.Older || slices.Contains(his, last.By) && !last.Unproved)
}

// settleCut closes the books on a run that broke off with its device. The next one is
// told of it and looks first, and nothing is sent a second time. note stays on record. sure
// says that its device need not be asked whether it is still at it.
func settleCut(ctx context.Context, h *Hub, mid domain.MissionID, note string, sure bool) error {
	h.missionMu.Lock()
	defer h.missionMu.Unlock()
	items, err := h.store.ListMissionMailbox(ctx, mid)
	for _, it := range items {
		if !it.InDoubt() {
			continue
		}
		if !sure {
			err = surelyOver(ctx, h, it)
		}
		if err == nil {
			err = h.store.EndMissionReview(ctx, mid, it.ID, note)
		}
		if err != nil {
			return err
		}
	}
	return err
}

// seesTheCut keeps a conversation still while nobody knows how far a step of its goal got.
// It says there that the step broke off, so the owner has seen that when he goes on, and
// need not say so once more on the page of the goal.
func seesTheCut(ctx context.Context, h *Hub, req SendRequest, th domain.Thread) error {
	if th.MissionID == "" || req.missionItemID != "" {
		return nil
	}
	items, err := h.store.ListMissionMailbox(ctx, th.MissionID)
	if err != nil || !slices.ContainsFunc(items, func(it store.MissionMailboxItem) bool { return it.ThreadID == th.ID && it.InDoubt() }) {
		return err
	}
	if !ownWords(ctx, h, req) || saidAt(req) == "" {
		return store.ErrMissionReview
	}
	return settleCut(ctx, h, th.MissionID, say.T("设备中途断了，这一轮没做完。你在对话里接着说了，没有自动重发。"), false)
}

// asGoal writes down as a goal what the owner asked for in a conversation that
// had none, so that it is on record whether he says it is done.
func asGoal(ctx context.Context, h *Hub, it coverageItem) (domain.MissionID, error) {
	th, err := h.store.GetThread(ctx, it.Thread)
	if err != nil {
		return "", err
	}
	if goal, err := openGoal(ctx, h, th.MissionID); err != nil || goal.ID != "" {
		return goal.ID, err
	}
	project, err := projectOf(ctx, h, coverageItem{Thread: th.ID})
	if err != nil {
		return "", err
	}
	last, err := h.store.LastAsked(ctx, th.ID)
	if err != nil {
		return "", err
	}
	var asked string
	if err = h.store.Reader().QueryRowContext(ctx, `SELECT content FROM messages WHERE id=?`, last.Message).Scan(&asked); err != nil {
		return "", err
	}
	by := last.By
	if by == "" || by == itself { // earlier versions did not write it down, and what Alex says is for him
		by = theOwner
	}
	m, _, err := h.store.CreateLinkedMission(ctx, domain.Mission{AgentID: th.AgentID, Title: shorten(feishu.CleanThreadTitle(th.Title), 48)}, asked, nil, nil, by, project, th.ID)
	return m.ID, err
}

// oneRound is what the model is told. It does not ask whether the goal is
// reached: that question is the owner's. By what he tells it, and what he does not
// want, goes along with every turn, see WorkingStateLedger.
func oneRound(rev domain.MissionRevision, trial bool, todo, left string) string {
	var b strings.Builder
	limit := "只做这一轮，做完由本人看。"
	if trial {
		limit = "这是第一轮，由 Alex 判断是否还有下一轮。只用获准的本地文件工具，禁止自行提交。"
	}
	b.WriteString("本人把没完成的事交给 Alex 接着做，这是其中一件。" + limit + "\n\n目标：" + rev.Goal + "\n")
	b.WriteString("现状：" + map[string]string{
		workBroke:    "上一轮中途断了，没有做完。",
		workCut:      "上一轮做到一半，设备断开或者重启了，不知道做到哪。先看清文件改了什么，有没有已经推送、发布、部署或者发出去的，已经做过的不要再做一遍。",
		workStopped:  "上一轮是本人叫停的，没有做完。现在他说接着做。",
		workAnswered: "回复过，但没有人确认做完。",
		workWaits:    "只记下了目标，还没有开始。",
	}[todo])
	if left != "" {
		b.WriteString(left + "。")
	}
	b.WriteString("\n\n")
	b.WriteString(`先看现场和这条对话里已经做过的。做过的不重复，已经做完的只核对，不要重做。剩下的直接动手，不要只给计划。
发布、推送、部署、删除数据、付费和对外发送，这一轮一律不做。准备到只差这一步，写明要做什么，留给本人。
需要本人决定的，写清问题和你的建议，然后结束，不要替他决定。
最后几行写：做成了什么，怎么核对，没做成的和原因。这一轮改不了文件，也照实写。做没做完由本人判断，没有把握的不要说成做成。`)
	return b.String()
}

// dropStep takes the next step of a goal back if it is not to go out any more:
// the handover was called off, or the owner has gone on with it himself. Called
// with missionMu held, right before the step is claimed.
func dropStep(ctx context.Context, h *Hub, mid domain.MissionID) error {
	items, err := h.store.ListMissionMailbox(ctx, mid)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(items, func(it store.MissionMailboxItem) bool { return it.Status == "pending" })
	if i < 0 || items[i].AuthorID != handoverAuthor {
		return nil
	}
	if step := items[i]; step.BoundedRound > 0 {
		if i == len(items)-1 && currentStep(ctx, h, step) {
			return nil
		}
		return h.store.CancelStep(ctx, mid, step.RequestID, say.T("不再接着做"))
	}
	_, c, on := goingOn(ctx, h)
	why := ""
	if !on || c.Run.Why != "" {
		why = say.T("不再接着做")
	} else if k := slices.IndexFunc(c.Run.Items, func(it coverageItem) bool { return it.Step == items[i].RequestID }); k < 0 {
		why = say.T("不再接着做")
	} else if it := c.Run.Items[k]; i < len(items)-1 || it.Thread != "" && spokeSince(ctx, h, it) {
		why = say.T("你自己接着做了")
	}
	if why == "" {
		return nil
	}
	return h.store.CancelStep(ctx, mid, items[i].RequestID, why)
}

// markForOwner leaves a conversation unread once Alex went on there by itself, so that
// it knows whether he has looked before he hands it over again.
func markForOwner(ctx context.Context, h *Hub, mid domain.MissionID, item string) {
	items, _ := h.store.ListMissionMailbox(ctx, mid)
	for _, it := range items {
		if it.ID == item && it.AuthorID == handoverAuthor {
			_, _ = h.store.SetUnread(ctx, it.ThreadID, true)
			h.bus.Publish("thread.updated", map[string]any{"thread_id": it.ThreadID})
		}
	}
}

// brokeOff tells whether a goal waits only because a turn broke off and left files
// that are not committed. To go on with the goal is to go on with those. If the turn
// was cut off with its device, nobody can tell whose they are. They stay uncommitted
// until he says so, but that keeps nobody from going on.
func brokeOff(c store.MissionControl, cut bool) bool {
	return c.WaitID == "" && c.Blind == nil && c.Uncommitted.Open() && (c.Uncommitted.Hold == store.HoldHalf || cut && c.Uncommitted.Hold == store.HoldAsk)
}

// mends tells whether what failed a check may still be mended for the handover it
// was made in. What is over is over, also for a check that began before.
func mends(ctx context.Context, h *Hub, mid domain.MissionID) bool {
	// An unattended round cannot spawn a less restricted repair.
	if h.cfg.ContinueTrial != "" && trialOf(ctx, h, mid).active() {
		return false
	}
	_, c, on := goingOn(ctx, h)
	if !on {
		return true
	}
	i := slices.IndexFunc(c.Run.Items, func(it coverageItem) bool { return it.Mission == mid && it.Step != "" })
	return i < 0 || !c.Run.Items[i].Off && c.Run.Why == "" && whyEnough(ctx, h, *c.Run) == ""
}

// readsMeanwhile lets the owner be heard in the conversation he handed the work over in
// while a piece has the directory of that conversation to itself. He may want to call it
// off, so this one sentence only gets to read and waits for nobody.
func readsMeanwhile(ctx context.Context, h *Hub, req *SendRequest, last domain.Session, node domain.NodeID, dir string) bool {
	if req.reading != nil || req.missionItemID != "" || req.PermissionMode == domain.PermPlan || !h.slots.taken(node, dir, last.ID) {
		return false
	}
	if at, _, on := goingOn(ctx, h); !on || at != last.ThreadID {
		return false
	}
	req.reading, req.PermissionMode = &reading{busy: true, left: req.PermissionMode}, domain.PermPlan
	req.modelPrompt += "\n\n[Alex] 本人交给 Alex 接着做的还没过完，其中一件正占着这个目录，所以这一轮只读，不用等它。他要停下整批、去掉一件或者点名接着做哪件，照常用 " + ownerRequestTool + "，" + renewAllowed + "。他要改文件的，如实说这一轮改不了：等这批过完再说一次，或者新开一条对话说。"
	return true
}

// callOffHandover ends the handover of a conversation, or whichever is under way if none
// is named, and says so. What runs is stopped, and nothing else begins.
func callOffHandover(ctx context.Context, h *Hub, tid domain.ThreadID) (note string, err error) {
	at, c, on := goingOn(ctx, h)
	if !on || tid != "" && at != tid {
		return "", nil
	}
	if c.Run.Stopped {
		return say.T("已经不再接着做了，正在等在跑的停下。"), nil
	}
	ok, err := editRun(ctx, h, c.Run.ID, func(r *coverageRun) bool {
		r.Why, r.Stopped = say.T("你叫停了"), true
		return true
	})
	if err != nil || !ok {
		return "", err
	}
	_, c, _ = goingOn(ctx, h) // with what began up to that moment
	dropPending(ctx, h, *c.Run, c.Run.Why)
	rows, err := rowsOf(ctx, h, *c.Run, c.Run.Items)
	if err != nil {
		return "", err
	}
	n, err := stopPieces(ctx, h, c.Run.ID, rows)
	note = say.T("不再接着做了。")
	if n > 0 {
		note = say.T("不再接着做了，在跑的 %d 件正在停下。", n)
	}
	return note, err
}

// stopPieces stops what runs for a piece he called off: its step, the check of what
// that changed, and what mends it. It tells how many it asked to stop.
func stopPieces(ctx context.Context, h *Hub, run string, rows []HandoverRow) (n int, failed error) {
	for _, r := range rows {
		if !r.off || r.Thread == "" || r.State != pieceDoing && (r.State != pieceOwner || !r.live) {
			continue
		}
		turns, err := h.store.LiveTurns(ctx, r.Thread)
		if err == nil && !slices.ContainsFunc(turns, func(d store.Delivery) bool { return d.Item.StopAt == nil }) && (len(turns) > 0 || !checksThere(ctx, h, r.Thread)) {
			continue
		}
		if err == nil {
			err = halt(ctx, h, run, r)
		}
		if err == nil {
			n++
		}
		failed = cmp.Or(failed, err)
	}
	return n, failed
}

// checksThere tells whether what was changed in a conversation is being checked, and
// a stop still keeps it from being committed.
func checksThere(ctx context.Context, h *Hub, tid domain.ThreadID) bool {
	_, c, err := beingChecked(ctx, h, tid)
	return err == nil && c.Uncommitted != nil && (c.Job == nil || c.Job.Step == "check")
}

// halt stops a piece. If that was not meant for itself, it may be taken up another time.
func halt(ctx context.Context, h *Hub, run string, r HandoverRow) error {
	if _, err := editPiece(ctx, h, run, string(r.Mission), func(_ *coverageRun, it *coverageItem) bool {
		it.Halted = !it.Off
		return true
	}); err != nil {
		return err
	}
	_, err := h.InterruptThread(ctx, r.Thread, "called off")
	return err
}

// leaveOut takes one piece out of the handover. If it runs, it is stopped.
func leaveOut(ctx context.Context, h *Hub, id string) (note string, err error) {
	_, c, on := goingOn(ctx, h)
	i := -1
	if on {
		i = slices.IndexFunc(c.Run.Items, func(it coverageItem) bool { return id != "" && (string(it.Mission) == id || string(it.Thread) == id) })
	}
	if i < 0 {
		return "", feishu.RefusalError(say.T("这一件不在正在接着做的名单里"))
	}
	title := plainLabel(c.Run.Items[i].Title, 48)
	var step store.MissionMailboxItem
	if _, err = editRun(ctx, h, c.Run.ID, func(r *coverageRun) bool {
		it := &r.Items[i]
		if it.Step != "" {
			if step, _ = h.store.StepFor(ctx, it.Mission, it.Step); step.ID != "" && step.Status != "pending" {
				it.Off = true
				return true
			}
			step = store.MissionMailboxItem{}
			_ = h.store.CancelStep(ctx, it.Mission, it.Step, say.T("你说了不做这件"))
		}
		it.Left, it.Step, it.Off = say.T("你说了不做这件"), "", true
		return true
	}); err != nil {
		return "", err
	}
	if step.ID == "" {
		return say.T("「%s」不做了，其余的照旧。", title), nil
	}
	var turns []store.Delivery
	if step.ThreadID != "" {
		turns, err = h.store.LiveTurns(ctx, step.ThreadID)
	}
	switch {
	case err != nil:
		return "", err
	case len(turns) > 0 || checksThere(ctx, h, step.ThreadID):
		note, err = h.InterruptThread(ctx, step.ThreadID, "called off")
	case step.Status == "in_flight": // on its way out, and stopPieces finds it
		note = say.T("正在停止。")
	default:
		return say.T("「%s」这一轮已经结束，不再接着做。", title), nil
	}
	return say.T("「%s」：%s", title, note), err
}

// inHand puts a handover in place of its steps in a list of what runs, as it is
// what the owner would stop.
func inHand(ctx context.Context, h *Hub, running []domain.ThreadID) []domain.ThreadID {
	at, c, on := goingOn(ctx, h)
	if !on || c.Run.Stopped {
		return running
	}
	rows, err := rowsOf(ctx, h, *c.Run, c.Run.Items)
	if err != nil {
		return running
	}
	out := slices.DeleteFunc(slices.Clone(running), func(id domain.ThreadID) bool {
		return id == at || slices.ContainsFunc(rows, func(r HandoverRow) bool { return r.live && r.Thread == id && r.State != pieceYours })
	})
	return append(out, at)
}

// withHandover has the conversation he handed the work over in go on in what he is
// told, also between two steps, when nothing runs in it and it looks answered.
func withHandover(ctx context.Context, h *Hub, p Progress) Progress {
	at, c, on := goingOn(ctx, h)
	there := func(it ProgressItem) bool { return it.Unassigned && it.Thread == at }
	if !on || slices.ContainsFunc(p.Doing, there) {
		return p
	}
	th, err := h.store.GetThread(ctx, at)
	if err != nil {
		return p
	}
	p.Done = slices.DeleteFunc(p.Done, there)
	detail := say.T("正在接着做没完成的，名单 %d 件", len(c.Run.Items))
	if c.Run.Why != "" {
		detail = say.T("%s，等在跑的停下", c.Run.Why)
	}
	p.Doing = append([]ProgressItem{{Thread: at, Title: feishu.CleanThreadTitle(th.Title), Detail: detail, Phase: "handover", Since: c.At, Unassigned: true}}, p.Doing...)
	return p
}

func receiptID(run string) domain.MessageID { return domain.MessageID("msg_" + run) }

// endHandover writes down what came of each piece, in the conversation the work
// was handed over in. The same receipt is written once.
func endHandover(ctx context.Context, h *Hub, tid domain.ThreadID, id string) {
	now := h.now()
	_, c, on := goingOn(ctx, h)
	if !on || c.Run.ID != id {
		return
	}
	c.Run.Ended = now
	v, err := viewOf(ctx, h, c)
	if err != nil {
		return
	}
	th, err := h.store.GetThread(ctx, tid)
	if err != nil {
		return
	}
	dropPending(ctx, h, *c.Run, say.T("没轮到"))
	if there, err := h.store.HasMessage(ctx, receiptID(id)); err != nil {
		return
	} else if !there {
		if _, err = h.store.AppendMessage(ctx, domain.Message{ID: receiptID(id), ChatID: th.ChatID, ThreadID: tid, SenderType: "system", SenderID: receiptSender, Direction: "internal", Content: v.receipt()}); err != nil {
			return
		}
	}
	_, _ = editRun(ctx, h, id, func(r *coverageRun) bool { r.Ended = now; return true })
}

// handoverReceipts are the receipts that go to the owner's private chat as well.
// It is one card for all of it, and he gets it wherever he handed the work over.
func handoverReceipts(ctx context.Context, h *Hub, since time.Time) (out []notice, err error) {
	all, err := h.store.Handovers(ctx)
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(webBase(h), "/")
	for tid, raw := range all {
		var c ownerCoverage
		if json.Unmarshal(raw, &c) != nil || c.Run == nil || c.Run.Ended.IsZero() || c.Run.Ended.Before(since) {
			continue
		}
		n := notice{id: "handover-" + c.Run.ID, label: say.T("回执"), thread: tid}
		err := h.store.Reader().QueryRowContext(ctx, `SELECT m.content, t.title FROM messages m JOIN threads t ON t.id=m.thread_id WHERE m.id=?`, receiptID(c.Run.ID)).Scan(&n.text, &n.title)
		if errors.Is(err, sql.ErrNoRows) {
			continue // there was nothing to go through
		}
		if err != nil {
			return nil, err
		}
		n.title = feishu.CleanThreadTitle(n.title)
		n.why, _, _ = strings.Cut(n.text, "\n")
		if base == "" {
			n.text = linkInText.ReplaceAllString(n.text, "$1")
		} else {
			n.text = strings.ReplaceAll(n.text, "](/", "]("+base+"/")
		}
		out = append(out, n)
	}
	return out, nil
}

// askedToTakeOver is the owner saying in a conversation that Alex is to do what is open.
func askedToTakeOver(ctx context.Context, c *ownerCall) (string, error) {
	var since time.Time // how far back he wants to go, if he said so
	switch {
	case c.q.At != "":
		at, err := time.Parse(time.RFC3339, c.q.At)
		if err != nil || at.After(c.h.now()) {
			return "", say.Errorf("at 要写成带时区的过去时刻，现在是 %s", c.h.now().Local().Format(time.RFC3339))
		}
		since = at
	case c.q.Seconds > 0:
		since = c.h.now().Add(-time.Duration(min(c.q.Seconds, int64(100*365*24*time.Hour/time.Second))) * time.Second)
	}
	// A sentence from before the last receipt asked for what that one reports.
	if msg, err := alreadyDone(ctx, c.h, c.turn.Message); err != nil || msg != "" {
		return msg, err
	}
	if c.q.Mission != "" {
		return takeNamed(ctx, c.h, c.th.ID, string(c.q.Mission), c.turn.Proved)
	}
	return takeOver(ctx, c.h, c.th.ID, since, c.turn.Proved)
}

// whatFollows tells the model what is its to do after a request, and what is not.
func whatFollows(action string) string {
	switch action {
	case "take_over":
	case "goal", tellWhenDone:
		return "登记的只是他要什么，事情本身还要你来做：这一轮就接着做，做完把结果写在回答里。"
	case "later":
		return "这件只是记下，现在不要动手做它，也不用再写进长期记忆。"
	default:
		return ""
	}
	return "名单本人已经看到了，不要再列一遍，一句话收尾。名单里的事由 Alex 一件件派下去，你不用动手，也不要自己去做其中任何一件。本人要停下整批，用 cancel_wait 加 everything；只去掉一件，用 cancel_wait 加 mission_id。他点名要接着做「先不动」里的哪几件，再用 take_over 加 mission_id，点了几件就调几次，这份名单换过了也照样点得到。mission_id 写那一行链接末尾的编号，事项或者对话的都行。他答了要算多久以内的，再用 take_over，seconds 写往回多少秒，全部就写 315360000。"
}

// cancelsHandover stops the handover, or takes one piece out of it, if that is
// what there is to call off and not a wait of this conversation's own.
func cancelsHandover(ctx context.Context, c *ownerCall) (done store.OwnerRequest, meant bool, err error) {
	at, _, on := goingOn(ctx, c.h)
	if c.q.Everything {
		if !on {
			return done, true, feishu.RefusalError(say.T("现在没有在接着做的一批，什么都没有停"))
		}
		done.Mission = c.th.MissionID
		done.Receipt, err = callOffHandover(ctx, c.h, "")
		return done, true, err
	}
	if !on {
		return done, false, nil
	}
	if done.Mission = c.q.Mission; done.Mission != "" && done.Mission != c.th.MissionID {
		done.Receipt, err = leaveOut(ctx, c.h, string(done.Mission))
		return done, true, err
	}
	own, err := c.h.store.Control(ctx, c.th.MissionID)
	if err != nil || c.th.MissionID != "" && (at != c.th.ID || own.WaitID != "") {
		return done, false, err
	}
	done.Mission = c.th.MissionID
	done.Receipt, err = callOffHandover(ctx, c.h, "")
	return done, true, err
}

// alreadyDone returns the last receipt if a sentence is older than it. He had not
// read it yet, so he did not ask for another round.
func alreadyDone(ctx context.Context, h *Hub, said domain.MessageID) (string, error) {
	all, err := h.store.Handovers(ctx)
	if err != nil {
		return "", err
	}
	for tid, raw := range all {
		var c ownerCoverage
		if json.Unmarshal(raw, &c) != nil || c.Run == nil || c.Run.Ended.IsZero() {
			continue
		}
		if older, err := h.store.SaidBefore(ctx, said, receiptID(c.Run.ID)); err != nil || !older {
			if err != nil {
				return "", err
			}
			continue
		}
		report, err := h.coverageReport(ctx, tid)
		return say.T("刚刚过完一遍，没有再做第二遍。\n\n%s", report), err
	}
	return "", nil
}

func (v HandoverView) receipt() string {
	n := 0
	for _, r := range v.Items {
		if r.begun {
			n++
		}
	}
	head := say.T("交给我的 %d 件过了一遍，接着做了 %d 件，每件一轮。", len(v.Items), n)
	if v.trial {
		head = say.T("交给我的 %d 件里，接着做了 %d 件。请查看各项结果。", len(v.Items), n)
		if v.Note != "" {
			head = v.Note + "。" + head
		}
	} else if v.Note != "" {
		head = say.T("%s。交给我的 %d 件里接着做了 %d 件，每件一轮。", v.Note, len(v.Items), n)
	}
	return head + "\n" + strings.TrimRight(v.sorted(nil), "\n")
}

// handoverHTTP is for the buttons on the list. All of it is stopped like any
// other conversation.
func handoverHTTP(h *Hub, w http.ResponseWriter, r *http.Request, tid domain.ThreadID) {
	if !h.ownerBrowserRequest(r) {
		http.Error(w, say.T("请在本人网页处理"), http.StatusForbidden)
		return
	}
	var q struct {
		Action  string           `json:"action"` // drop or take
		Mission domain.MissionID `json:"mission_id"`
		Thread  domain.ThreadID  `json:"thread_id"`
		Days    int              `json:"days"` // how far back, for take
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q) != nil {
		http.Error(w, say.T("参数不对"), http.StatusBadRequest)
		return
	}
	var note string
	var err error
	switch ctx := context.WithoutCancel(r.Context()); q.Action {
	case "drop":
		note, err = leaveOut(ctx, h, cmp.Or(string(q.Mission), string(q.Thread)))
	case "take":
		if q.Days <= 0 {
			http.Error(w, say.T("请写明多久以内的"), http.StatusBadRequest)
			return
		}
		if note, err = takeOld(ctx, h, tid, h.now().AddDate(0, 0, -q.Days), byHisHand(h, r)); err == nil {
			err = tellThere(ctx, h, tid, note)
		}
	default:
		err = feishu.RefusalError(say.T("没有这个动作"))
	}
	var no feishu.RefusalError
	var wire *protocol.WireError
	switch {
	case errors.As(err, &no):
		http.Error(w, err.Error(), http.StatusConflict)
	case err != nil && errors.As(err, &wire):
		http.Error(w, err.Error(), http.StatusBadGateway)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		writeJSON(w, http.StatusOK, map[string]string{"message": note})
	}
}

func tellThere(ctx context.Context, h *Hub, tid domain.ThreadID, text string) error {
	th, err := h.store.GetThread(ctx, tid)
	if err != nil {
		return err
	}
	_, err = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: tid, SenderType: "system", SenderID: receiptSender, Direction: "internal", Content: text})
	h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
	return err
}
