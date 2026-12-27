package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// Continuations are opt-in receipts for individual work already entrusted to
// Alex. Only carryOn advances them. No goal, mailbox or scheduler is copied.
const (
	trialKey     = "continue-goal:"
	maxRounds    = 8
	trialWorking = "working"
	trialReady   = "ready"
	trialStopped = "stopped"
)

type trialEvidence struct {
	decide.Facts
	Command     string           `json:"command_id"`
	Reply       domain.MessageID `json:"reply_id,omitempty"`
	Decision    string           `json:"decision"`
	FailedTurn  bool             `json:"failed_turn,omitempty"`
	Progress    bool             `json:"progress"`
	Fingerprint string           `json:"fingerprint,omitempty"`
}

type continuation struct {
	ID       string           `json:"id"`
	Mission  domain.MissionID `json:"mission_id"`
	Thread   domain.ThreadID  `json:"thread_id"`
	Revision int              `json:"revision"`
	Until    time.Time        `json:"until"`
	Round    int              `json:"round"`
	State    string           `json:"state"`
	Reason   string           `json:"reason,omitempty"`
	Evidence []trialEvidence  `json:"evidence"`
	Grant    domain.MessageID `json:"grant"`
	After    domain.MessageID `json:"after"`
	Judge    string           `json:"judge"`
	Run      string           `json:"run,omitempty"`
	First    string           `json:"first,omitempty"`
	Location string           `json:"location,omitempty"`
	Step     string           `json:"step,omitempty"`
	raw      string
}

// ValidateContinuation requires an explicit model and a literal loopback
// address. No DNS, remote fallback, redirects or authentication for this data.
func ValidateContinuation(endpoint, model string) error {
	if endpoint == "" && model == "" {
		return nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.User != nil || !net.ParseIP(u.Hostname()).IsLoopback() ||
		u.Port() == "" || u.Path != "/v1/systemone" || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery ||
		strings.Contains(endpoint, "#") || strings.TrimSpace(model) == "" {
		return errors.New("--continue-trial requires an HTTP loopback IP, port, /v1/systemone and --continue-model")
	}
	if port, e := strconv.ParseUint(u.Port(), 10, 16); e != nil || port == 0 {
		return errors.New("--continue-trial requires a port in 1..65535")
	}
	return nil
}

func trialJudge(h *Hub) string { return domain.ComputeHash(h.cfg.ContinueTrial, h.cfg.ContinueModel) }

func matchesTrial(h *Hub, c ClassifierCandidate) bool {
	return h.cfg.ContinueTrial != "" && ValidateContinuation(h.cfg.ContinueTrial, h.cfg.ContinueModel) == nil && c.Endpoint == h.cfg.ContinueTrial && c.Model == h.cfg.ContinueModel && !c.HasKey
}

func trialAvailable(ctx context.Context, h *Hub) bool {
	if h.cfg.ContinueTrial == "" {
		return false
	}
	c := readClassifier(ctx, h)
	return c.On && slices.ContainsFunc(c.Candidates, func(c ClassifierCandidate) bool { return matchesTrial(h, c) })
}

func (r *continuation) active() bool {
	return r != nil && (r.State == trialWorking || r.State == trialReady)
}

func trialOf(ctx context.Context, h *Hub, mid domain.MissionID) *continuation {
	if mid == "" {
		return nil
	}
	raw, err := h.store.GetSystemState(ctx, trialKey+string(mid))
	var r continuation
	if err != nil || json.Unmarshal([]byte(raw), &r) != nil || r.Mission != mid {
		return nil
	}
	r.raw = raw
	return &r
}

// A completed receipt is historical as soon as there is a new request or
// revision. Never turn an old verdict into approval of the latest answer.
func recentTrial(ctx context.Context, h *Hub, m domain.Mission) *continuation {
	if h.cfg.ContinueTrial == "" || m.Status != domain.MissionActive {
		return nil
	}
	r := trialOf(ctx, h, m.ID)
	if r == nil || r.Revision != m.CurrentRevisionNo {
		return nil
	}
	if r.active() {
		return r
	}
	if spokeSince(ctx, h, coverageItem{Thread: r.Thread, After: r.After}) {
		return nil
	}
	last, _, err := h.store.LastTurn(ctx, r.Thread)
	if err != nil || (r.Step != "" && last.Item.RequestID != r.Step) || (r.Step == "" && last.Item.ID != r.First) {
		return nil
	}
	return r
}

func (r *continuation) complete() bool { return r != nil && r.State == decide.Done }

func (r *continuation) save(ctx context.Context, h *Hub) bool {
	raw, err := json.Marshal(r)
	if err != nil {
		return false
	}
	key := trialKey + string(r.Mission)
	if r.raw == "" {
		if old := trialOf(ctx, h, r.Mission); old != nil {
			if old.active() || old.Grant == r.Grant && old.Step == r.Step {
				return false
			}
			r.raw = old.raw
		}
	}
	if r.raw == "" {
		res, e := h.store.Writer().ExecContext(ctx, `INSERT OR IGNORE INTO system_state(key,value) VALUES(?,?)`, key, string(raw))
		if e != nil {
			return false
		}
		if written, e := res.RowsAffected(); e != nil || written != 1 {
			return false
		}
	} else if ok, e := h.store.SwapSystemState(ctx, key, r.raw, string(raw)); e != nil || !ok {
		return false
	}
	r.raw = string(raw)
	h.publishControl(r.Mission)
	return true
}

// trialTurn also recognises a late result after the owner stopped the
// trial or the process restarted without its flags.
func trialTurn(ctx context.Context, h *Hub, mid domain.MissionID, command string) bool {
	if mid == "" || command == "" {
		return false
	}
	r := trialOf(ctx, h, mid)
	if r != nil && r.First == command {
		return true
	}
	var bounded bool
	err := h.store.Reader().QueryRowContext(ctx, `SELECT coalesce(json_extract(item,'$.bounded_round'),0)>0 FROM instructions WHERE id=?`, command).Scan(&bounded)
	return err == nil && bounded
}

func startGoalTrial(ctx context.Context, c *ownerCall, mid domain.MissionID) bool {
	h := c.h
	m, revs, err := h.store.GetMission(ctx, mid)
	if err != nil || len(revs) == 0 || revs[len(revs)-1].AuthorID != theOwner || m.Status != domain.MissionActive || c.turn.Entry == "" || c.turn.Command == "" {
		return false
	}
	ctl, e := h.store.Control(ctx, mid)
	if e != nil || ctl.WaitID != "" || ctl.Thread != c.th.ID || ctl.Revision != m.CurrentRevisionNo {
		return false
	}
	r := continuation{ID: domain.NewID("run"), Mission: mid, Thread: c.th.ID, Revision: m.CurrentRevisionNo, Until: h.now().Add(handoverLasts), Round: 1, State: trialWorking, Grant: c.turn.Message, After: c.turn.Message, First: c.turn.Command, Judge: trialJudge(h)}
	return r.save(ctx, h)
}

func startBatchTrial(ctx context.Context, h *Hub, m domain.Mission, it coverageItem, grant domain.MessageID, until time.Time, run string, step store.MissionMailboxItem) {
	tid := it.Thread
	if tid == "" {
		tid = step.ThreadID
	}
	if tid == "" {
		return
	}
	r := continuation{ID: domain.NewID("run"), Mission: m.ID, Thread: tid, Revision: m.CurrentRevisionNo, Until: until, Round: 1, State: trialWorking, Grant: grant, After: it.After, Step: it.Step, Run: run, Judge: trialJudge(h)}
	r.save(ctx, h)
}

func (r *continuation) finish(ctx context.Context, h *Hub, state, why string) bool {
	r.State, r.Reason = state, why
	if !r.save(ctx, h) {
		return false
	}
	if r.Step != "" {
		_ = h.store.CancelStep(ctx, r.Mission, r.Step, why)
	}
	if r.Thread != "" {
		if th, err := h.store.GetThread(ctx, r.Thread); err == nil && th.MissionID == r.Mission {
			_, _ = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: r.Thread, SenderType: "system", SenderID: "hub", Direction: "internal", Content: say.T("第 %d 轮 · %s", r.Round, why)})
			h.bus.Publish("thread.updated", map[string]any{"thread_id": r.Thread})
		}
	}
	return true
}

func stopContinuation(ctx context.Context, h *Hub, tid domain.ThreadID) bool {
	if h.cfg.ContinueTrial == "" {
		return false
	}
	th, err := h.store.GetThread(ctx, tid)
	if err != nil {
		return false
	}
	r := trialOf(ctx, h, th.MissionID)
	if r.active() && r.Thread == tid {
		id := r.ID
		// A verdict may have been recorded in between. Never stop a new grant.
		for range 4 {
			r.finish(ctx, h, trialStopped, say.T("已停止。"))
			r = trialOf(ctx, h, th.MissionID)
			if !r.active() || r.ID != id {
				return true
			}
		}
	}
	return false
}

// The registration itself, its author and any newer instruction all matter.
// Recheck after every asynchronous decision and again before claiming the FIFO.
func (r *continuation) authorised(ctx context.Context, h *Hub) bool {
	if !r.active() || r.Round < 1 || r.Round > maxRounds || !h.now().Before(r.Until) || r.Judge != trialJudge(h) || !trialAvailable(ctx, h) {
		return false
	}
	if !trialGrant(ctx, h, r.Grant) {
		return false
	}
	if paused, _ := h.IsBudgetPaused(ctx); paused {
		return false
	}
	if r.Run != "" {
		_, c, on := goingOn(ctx, h)
		if !on || c.Run.ID != r.Run || !c.Run.Proved || c.Run.Trial != r.Grant || c.Run.Stopped || c.Run.Why != "" || !slices.ContainsFunc(c.Run.Items, func(it coverageItem) bool {
			return it.Mission == r.Mission && it.Step == r.Step && !it.Off && !it.Halted && it.Left == ""
		}) {
			return false
		}
	}
	th, err := h.store.GetThread(ctx, r.Thread)
	if err != nil || th.MissionID != r.Mission || !h.localProfileAllowed(ctx, th) || th.Status == "detached_external" || spokeSince(ctx, h, coverageItem{Thread: r.Thread, After: r.After}) {
		return false
	}
	if archived, e := h.store.Archived(ctx, r.Thread); e != nil || archived {
		return false
	}
	m, revs, e := h.store.GetMission(ctx, r.Mission)
	return e == nil && m.Status == domain.MissionActive && m.CurrentRevisionNo == r.Revision && len(revs) > 0 && ownDoing(ctx, h, revs[len(revs)-1], r.Thread)
}

func trialGrant(ctx context.Context, h *Hub, grant domain.MessageID) bool {
	var entry string
	if err := h.store.Reader().QueryRowContext(ctx, `SELECT s.value FROM messages m JOIN system_state s ON s.key='owner-word:'||m.id WHERE m.id=? AND m.recalled=0`, grant).Scan(&entry); err != nil || entry == "" {
		return false
	}
	_, account, _ := strings.Cut(entry, " ")
	return account == "" || !formerly(ctx, h, account)
}

func trialLocation(s domain.Session) string {
	return domain.ComputeHash(string(s.NodeID), string(s.Harness), s.CWD, s.WorktreePath)
}

// The first batch request may leave before InstructMission returns its
// conversation. Its authority is the frozen handover, even after a restart.
func currentStep(ctx context.Context, h *Hub, it store.MissionMailboxItem) bool {
	if it.AuthorID != handoverAuthor || !it.Proved || it.Others || it.StopAt != nil || it.BoundedRound < 1 {
		return false
	}
	if it.BoundedRound == 1 {
		_, list, on := goingOn(ctx, h)
		return on && list.Run.Trial != "" && list.Run.Why == "" && !list.Run.Stopped && whyEnough(ctx, h, *list.Run) == "" && slices.ContainsFunc(list.Run.Items, func(piece coverageItem) bool {
			return piece.Mission == it.MissionID && piece.Step == it.RequestID && piece.Left == "" && !piece.Off && !piece.Halted && (piece.Thread == "" || !spokeSince(ctx, h, piece))
		})
	}
	return continuationCurrent(ctx, h, it.MissionID, it.RequestID, it.BoundedRound)
}

func continuationCurrent(ctx context.Context, h *Hub, mid domain.MissionID, step string, round int) bool {
	r := trialOf(ctx, h, mid)
	return r.active() && r.State == trialWorking && r.Step == step && r.Round == round && r.authorised(ctx, h)
}

func trials(ctx context.Context, h *Hub) []*continuation {
	all, err := h.store.SystemStates(ctx, trialKey)
	if err != nil {
		return nil
	}
	var active []*continuation
	for _, raw := range all {
		var r continuation
		if json.Unmarshal([]byte(raw), &r) == nil && r.active() {
			r.raw = raw
			active = append(active, &r)
		}
	}
	slices.SortFunc(active, func(a, b *continuation) int { return strings.Compare(a.ID, b.ID) })
	return active
}

func recoverContinuations(ctx context.Context, h *Hub) {
	for _, r := range trials(ctx, h) {
		if !r.authorised(ctx, h) {
			r.finish(ctx, h, trialStopped, say.T("任务或授权有变化，已停止接着做。"))
		}
	}
}

func otherContinuations(ctx context.Context, h *Hub, except string) int {
	if h.cfg.ContinueTrial == "" {
		return 0
	}
	count := 0
	for _, r := range trials(ctx, h) {
		if r.Run == except || r.State != trialWorking {
			continue
		}
		if busy, err := h.store.MissionBusy(ctx, r.Mission); err != nil || busy || stepsLeft(ctx, h, r.Mission) {
			count++
		}
	}
	return count
}

func waitingForTrial(ctx context.Context, h *Hub, run coverageRun) bool {
	if h.cfg.ContinueTrial == "" || run.Why != "" || run.Trial == "" {
		return false
	}
	return slices.ContainsFunc(trials(ctx, h), func(r *continuation) bool { return r.Run == run.ID })
}

func advanceContinuations(ctx context.Context, h *Hub) {
	active := trials(ctx, h)
	for _, r := range active {
		if ctx.Err() != nil {
			return
		}
		r.advance(ctx, h)
	}
}

func (r *continuation) advance(ctx context.Context, h *Hub) {
	stop := func(why string) { r.finish(ctx, h, trialStopped, why) }
	if !h.now().Before(r.Until) {
		stop(say.T("已经过了 12 小时，先停在这里"))
		return
	}
	if !r.authorised(ctx, h) {
		stop(say.T("任务或授权有变化，已停止接着做。"))
		return
	}
	last, status, err := h.store.LastTurn(ctx, r.Thread)
	if err != nil {
		return
	}
	if status == string(domain.SessionWaitingApproval) {
		stop(say.T("还有等待或待核对的内容，请先处理。"))
		return
	}
	it := last.Item
	if r.Step != "" {
		item, err := h.store.StepFor(ctx, r.Mission, r.Step)
		if err != nil {
			stop(say.T("没有找到执行记录，请核对。"))
			return
		}
		if item.Status == "pending" {
			return
		}
		if it.ID != item.ID {
			stop(say.T("任务或授权有变化，已停止接着做。"))
			return
		}
		it = item
	} else if r.First != it.ID {
		stop(say.T("任务或授权有变化，已停止接着做。"))
		return
	}
	if it.StopAt != nil || it.Others || it.Status == "needs_review" || it.Status == "interrupted" || it.Status == "cancelled" {
		stop(say.T("这一轮没有正常结束，请核对。"))
		return
	}
	if last.State == "sent" || last.State == "queued" || it.Status == "in_flight" || !h.AtRest(ctx, r.Thread) {
		return
	}
	if it.Status != "done" && it.Status != "failed" || it.SessionID == "" || !it.Proved {
		stop(say.T("这一轮没有正常结束，请核对。"))
		return
	}
	sess, e := h.store.GetSession(ctx, it.SessionID)
	if e != nil || !h.nodes.IsOnline(sess.NodeID) || sess.Status == domain.SessionPausedQuota || sess.Status == domain.SessionDetachedExternal {
		stop(say.T("设备或额度暂不可用，已停止接着做。"))
		return
	}
	c, err := h.store.Control(ctx, r.Mission)
	if err != nil {
		return
	}
	if c.Uncommitted.GoesOn() || c.Phase == "checking" || c.Phase == "closing" || c.Phase == "repairing" || c.Phase == "working" {
		return
	}
	if c.Thread != r.Thread || c.Revision != r.Revision || c.WaitID != "" || c.LeftHalf() || c.Held() || c.Blind != nil || len(c.Unseen) > 0 || c.Uncommitted.Open() || c.Asked && !c.VerifiedJob() || waitsIn(ctx, h, []domain.ThreadID{r.Thread}) {
		stop(say.T("还有等待或待核对的内容，请先处理。"))
		return
	}
	if choices, err := h.store.ChoicesIn(ctx, r.Thread); err != nil || slices.ContainsFunc(choices, func(choice store.Choice) bool { return choice.Turn == it.ID }) {
		r.finish(ctx, h, decide.Asks, say.T("请先回答原对话里的问题。"))
		return
	}
	if left, there := leftInCopy(ctx, h, r.Thread); there && left.Turn != "" {
		stop(say.T("还有等待或待核对的内容，请先处理。"))
		return
	}
	if r.Location == "" {
		r.Location = trialLocation(sess)
	}
	if r.Location != trialLocation(sess) {
		stop(say.T("任务或授权有变化，已停止接着做。"))
		return
	}
	if r.State == trialWorking {
		if !r.judge(ctx, h, it, c) {
			return
		}
	}
	if r.State != trialReady || otherContinuations(ctx, h, "-") >= handoverTurns {
		return
	}
	if holder, e := holderOf(ctx, h, coverageItem{Mission: r.Mission, Thread: r.Thread}); e != nil || holder != "" {
		return
	}
	if !supportsBounded(h, sess.NodeID, sess.Harness) {
		stop(say.T("设备不支持受限执行，已停止接着做。"))
		return
	}
	r.dispatch(ctx, h, it)
}

func supportsBounded(h *Hub, id domain.NodeID, kind domain.HarnessKind) bool {
	h.nodes.mu.RLock()
	defer h.nodes.mu.RUnlock()
	nc := h.nodes.conns[id]
	return nc != nil && nc.boundedWork && (kind == domain.HarnessFake || kind == domain.HarnessCC && nc.managedCodex && nc.managedVersion >= 2)
}

func (r *continuation) judge(ctx context.Context, h *Hub, it store.MissionMailboxItem, c store.MissionControl) bool {
	_, revs, err := h.store.GetMission(ctx, r.Mission)
	if err != nil || len(revs) == 0 {
		return false
	}
	rev := revs[len(revs)-1]
	ev, err := roundEvidence(ctx, h, it, c)
	if err != nil {
		return false
	}
	ev.Round = r.Round
	ev.FailedTurn = it.Status == "failed"
	ev.Progress = ev.Fingerprint != "" && !slices.ContainsFunc(r.Evidence, func(old trialEvidence) bool { return old.Fingerprint == ev.Fingerprint })
	reply := h.store.MissionReply(ctx, it)
	if it.Status == "failed" {
		reply = store.RedactAndBoundPreview(it.Error, 500)
		if reply == "" {
			if current, err := lastTurns(ctx, h, "t.id=? AND i.id=?", r.Thread, it.ID); err == nil && len(current) == 1 {
				reply = store.RedactAndBoundPreview(current[0].failure, 500)
			}
		}
	}
	if reply == "" {
		r.finish(ctx, h, trialStopped, say.T("没有找到执行记录，请核对。"))
		return false
	}
	verdict, ok := inPassing(ctx, h, decide.Stands(decide.Report{Goal: rev.Goal, Limits: rev.Constraints, Wanted: rev.Milestones, Reply: reply, Facts: ev.Facts}), func(candidate ClassifierCandidate) bool { return matchesTrial(h, candidate) }, 10*time.Second)
	if ctx.Err() != nil {
		return false
	}
	if !r.authorised(ctx, h) {
		r.finish(ctx, h, trialStopped, say.T("任务或授权有变化，已停止接着做。"))
		return false
	}
	if ok {
		ev.Decision = decide.Next(verdict.Answer)
	}
	if it.Status == "failed" && ev.Decision == decide.Done {
		ev.Decision = decide.Stuck
	}
	r.Evidence = append(r.Evidence, ev)
	switch ev.Decision {
	case decide.Done:
		r.finish(ctx, h, decide.Done, say.T("已给出结果，请你验收。"))
	case decide.Asks:
		r.finish(ctx, h, decide.Asks, say.T("请先回答原对话里的问题。"))
	case decide.Stuck:
		r.finish(ctx, h, decide.Stuck, say.T("暂时无法继续，原因见原对话。"))
	case decide.GoOn:
		switch {
		case r.failedRepeatedly():
			r.finish(ctx, h, trialStopped, say.T("连续 %d 次没做完，已自动暂停。", MissionMaxConsecutiveFailures))
		case r.Round >= maxRounds:
			r.finish(ctx, h, trialStopped, say.T("已到 8 轮上限，请核对进展。"))
		case len(r.Evidence) >= 2 && !ev.Progress && !r.Evidence[len(r.Evidence)-2].Progress:
			r.finish(ctx, h, trialStopped, say.T("连续两轮没有新的执行证据，请核对进展。"))
		default:
			r.State = trialReady
			return r.save(ctx, h)
		}
	default:
		r.finish(ctx, h, trialStopped, say.T("本机判断模型不可用，已停止接着做。"))
	}
	return false
}

func (r *continuation) failedRepeatedly() bool {
	n := len(r.Evidence)
	return n >= MissionMaxConsecutiveFailures && !slices.ContainsFunc(r.Evidence[n-MissionMaxConsecutiveFailures:], func(step trialEvidence) bool { return !step.FailedTurn })
}

func roundEvidence(ctx context.Context, h *Hub, it store.MissionMailboxItem, c store.MissionControl) (trialEvidence, error) {
	ev := trialEvidence{Command: it.ID, Reply: it.ReplyID}
	var files string
	if err := h.store.Reader().QueryRowContext(ctx, `SELECT coalesce(files,'') FROM instructions WHERE id=? AND session_id=?`, it.ID, it.SessionID).Scan(&files); err != nil {
		return ev, err
	}
	var changed []protocol.TurnFile
	if files != "" {
		if err := json.Unmarshal([]byte(files), &changed); err != nil {
			return ev, err
		}
	}
	ev.Files = len(changed)
	var proof []string
	for _, file := range changed {
		proof = append(proof, fmt.Sprintf("%s:%d:%d", file.Path, file.Added, file.Removed))
	}
	if c.VerifiedJob() {
		ev.Check = "passed"
		proof = append(proof, domain.ComputeHash(c.Job.Check, c.Job.Change.After))
	}
	if it.ReplyID != "" {
		rows, err := h.store.Reader().QueryContext(ctx, `SELECT status,tool,target,input_preview,output_preview FROM tool_runs WHERE thread_id=? AND session_id=? AND message_id=? AND kind='command' ORDER BY id`, it.ThreadID, it.SessionID, it.ReplyID)
		if err != nil {
			return ev, err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var status, tool, target, in, out string
			if err := rows.Scan(&status, &tool, &target, &in, &out); err != nil {
				return ev, err
			}
			if status == "ok" {
				ev.OK++
				proof = append(proof, domain.ComputeHash(tool, target, in, out))
			} else {
				ev.Failed++
			}
		}
		if err := rows.Err(); err != nil {
			return ev, err
		}
	}
	if len(proof) > 0 {
		slices.Sort(proof)
		ev.Fingerprint = domain.ComputeHash(slices.Compact(proof)...)
	}
	return ev, nil
}

func (r *continuation) dispatch(ctx context.Context, h *Hub, prior store.MissionMailboxItem) {
	if !r.authorised(ctx, h) {
		return
	}
	_, revs, err := h.store.GetMission(ctx, r.Mission)
	if err != nil || len(revs) == 0 {
		return
	}
	last, _, err := h.store.LastTurn(ctx, r.Thread)
	if err != nil || last.Item.ID != prior.ID || last.Item.StopAt != nil || last.Item.Others || stepsLeft(ctx, h, r.Mission) {
		r.finish(ctx, h, trialStopped, say.T("任务或授权有变化，已停止接着做。"))
		return
	}
	rev := revs[len(revs)-1]
	was := r.Step
	r.Step, r.Round, r.State = domain.NewID("cnt"), r.Round+1, trialWorking
	if !r.save(ctx, h) {
		return
	}
	if r.Run != "" {
		changed, err := editPiece(ctx, h, r.Run, string(r.Mission), func(run *coverageRun, it *coverageItem) bool {
			if run.Stopped || run.Why != "" || it.Step != was || it.Off {
				return false
			}
			it.Step, it.Looked = r.Step, ""
			return true
		})
		if err != nil || !changed {
			r.finish(ctx, h, trialStopped, say.T("不再接着做"))
			return
		}
	}
	text := fmt.Sprintf("这是你负责的同一个目标，第 %d 轮，最多 8 轮。\n目标：%s\n完成标准：%s\n先核对上一轮结果和当前工作区，只做仍缺的部分，不重复已做的事。只用获准的本地文件工具。不得发布、推送、部署、删除、付费或对外发送。需要本人决定就列明问题并停下；最后按目标逐项说明结果和依据。", r.Round, rev.Goal, strings.Join(rev.Milestones, "；"))
	_, err = h.InstructMission(ctx, r.Mission, MissionInstructRequest{RequestID: r.Step, ThreadID: r.Thread, AuthorID: handoverAuthor, proved: true, boundedRound: r.Round, Instruction: text})
	if err != nil {
		r.finish(ctx, h, trialStopped, say.T("没能开始：%s", inWords(err)))
	}
}
