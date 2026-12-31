package hub

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// A directory difference is an observation, never a request to write files.
// The first copy retains the old JSON shape. A conversation can have a copy
// in several repositories or on several devices.
type leftCopy struct {
	copyFiles
	Turn  string      `json:"turn"`
	First string      `json:"first,omitempty"`
	At    time.Time   `json:"at"`
	More  []copyFiles `json:"more,omitempty"`
}

type copyFiles struct {
	Session  domain.SessionID `json:"session_id"`
	Files    []string         `json:"files"`
	ReadOnly bool             `json:"read_only,omitempty"`
	State    string           `json:"state,omitempty"`
	Commit   string           `json:"commit,omitempty"`
	Repo     string           `json:"repo,omitempty"`
	Clash    bool             `json:"clash,omitempty"`
}

const (
	leftCopies = "in-copy:"
	phaseCopy  = "copy"
)

func (l leftCopy) keep(ctx context.Context, h *Hub, tid domain.ThreadID, before string) bool {
	raw, _ := json.Marshal(l)
	if before == string(raw) {
		return true
	}
	if err := h.store.SetSystemState(ctx, leftCopies+string(tid), string(raw)); err != nil {
		return false
	}
	h.bus.Publish("mission.updated", map[string]any{"thread_id": tid})
	return true
}

func (l leftCopy) all() []copyFiles {
	return append([]copyFiles{l.copyFiles}, l.More...)
}

func (f copyFiles) session(ctx context.Context, h *Hub, tid domain.ThreadID) (domain.Session, bool) {
	s, err := h.store.GetSession(ctx, f.Session)
	return s, err == nil && s.ThreadID == tid && s.WorktreePath != ""
}

func leftInCopy(ctx context.Context, h *Hub, tid domain.ThreadID) (left leftCopy, there bool) {
	raw, err := h.store.GetSystemState(ctx, leftCopies+string(tid))
	if err != nil || json.Unmarshal([]byte(raw), &left) != nil {
		return leftCopy{}, false
	}
	for _, f := range left.all() {
		if _, ok := f.session(ctx, h, tid); ok {
			return left, true
		}
	}
	return left, false
}

func notInHisDirectory(in node.WorktreeDiff) (names []string) {
	if !in.Isolated {
		return nil
	}
	for _, f := range in.Files {
		names = append(names, f.Path)
	}
	for _, name := range in.Clash {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

func observedCopy(sess domain.Session, in node.WorktreeDiff) copyFiles {
	return copyFiles{Session: sess.ID, Files: notInHisDirectory(in), ReadOnly: in.ReadOnly,
		State: in.CopyState, Commit: in.CopyCommit, Repo: in.RepoRoot, Clash: len(in.Clash) > 0}
}

// The newest answer and the most recent write need not be the same turn.
// A failed read must not discard observations from an offline device.
func noteCopies(ctx context.Context, h *Hub, tid domain.ThreadID, turn string, wrote bool) bool {
	ctx, unlock := once(ctx, h, leftCopies+string(tid))
	defer unlock()
	copies, err := h.store.CopiesOfThread(ctx, tid)
	if err != nil || len(copies) == 0 {
		return false
	}
	raw, _ := h.store.GetSystemState(ctx, leftCopies+string(tid))
	var had leftCopy
	_ = json.Unmarshal([]byte(raw), &had)
	var files []copyFiles
	complete := true
	for _, sess := range copies {
		in, err := readChanges(ctx, h, sess, protocol.AllTurns)
		if err != nil {
			complete = false
			missing := copyFiles{Session: sess.ID, State: "unknown"}
			for _, prior := range had.all() {
				if prior.sameCopy(ctx, h, sess) {
					missing.Files, missing.ReadOnly = prior.Files, prior.ReadOnly
					break
				}
			}
			files = append(files, missing)
			continue
		}
		if f := observedCopy(sess, in); len(f.Files) > 0 {
			files = append(files, f)
		} else if in.Isolated {
			noteApplication(ctx, h, sess, "")
		}
	}
	if len(files) == 0 {
		if complete {
			dropCopyNote(ctx, h, tid, raw)
		}
		return complete
	}
	now := leftCopy{copyFiles: files[0], More: files[1:], Turn: turn, First: turn, At: h.now().UTC()}
	if had.Turn != "" {
		now.First = had.First
		if !wrote {
			now.Turn, now.At = had.Turn, had.At
		}
	}
	return now.Turn != "" && now.keep(ctx, h, tid, raw) && complete
}

type lookedAfter domain.ThreadID
type refreshingCopy domain.ThreadID

// A restarted Hub has no in-memory end-of-turn marker. A failed or lost
// response may be retried, but waiting long enough never counts as success.
// Do not make a synchronous RPC from a device event handler.
func refreshCopy(ctx context.Context, h *Hub, th domain.Thread, turn string) {
	key := refreshingCopy(th.ID)
	if _, busy := h.placing.LoadOrStore(key, true); busy {
		return
	}
	go func() {
		defer h.placing.Delete(key)
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if current, _, err := h.store.LastTurn(ctx, th.ID); err == nil && current.Item.ID == turn && h.AtRest(ctx, th.ID) {
			lookAfter(ctx, h, th, turn, false)
		}
	}()
}

func lookAfter(ctx context.Context, h *Hub, th domain.Thread, turn string, wrote bool) {
	if noteCopies(ctx, h, th.ID, turn, wrote) {
		h.placing.Store(lookedAfter(th.ID), turn)
		settleAnswered(ctx, h, th.ID, th.MissionID)
	}
}

func (f copyFiles) sameCopy(ctx context.Context, h *Hub, sess domain.Session) bool {
	of, ok := f.session(ctx, h, sess.ThreadID)
	return ok && of.NodeID == sess.NodeID && of.WorktreePath == sess.WorktreePath
}

// A drawer read can correct only the copy it observed.
func lookedInCopy(ctx context.Context, h *Hub, sess domain.Session, in node.WorktreeDiff) {
	raw, err := h.store.GetSystemState(ctx, leftCopies+string(sess.ThreadID))
	var had leftCopy
	if err != nil || json.Unmarshal([]byte(raw), &had) != nil {
		return
	}
	list := had.all()
	i := slices.IndexFunc(list, func(f copyFiles) bool { return f.sameCopy(ctx, h, sess) })
	if i < 0 {
		return
	}
	list[i] = observedCopy(sess, in)
	if len(list[i].Files) == 0 {
		noteApplication(ctx, h, sess, "")
		list = slices.Delete(list, i, i+1)
		if len(list) == 0 {
			dropCopyNote(ctx, h, sess.ThreadID, raw)
			return
		}
	}
	had.copyFiles, had.More = list[0], list[1:]
	had.keep(ctx, h, sess.ThreadID, raw)
}

func dropCopyNote(ctx context.Context, h *Hub, tid domain.ThreadID, raw string) {
	if gone, _ := h.store.TakeSystemState(ctx, leftCopies+string(tid), raw); gone {
		h.bus.Publish("mission.updated", map[string]any{"thread_id": tid})
	}
}

// Matching a receipt to a different change in the same conversation would
// wrongly release dependent work. A local commit alone is not a release.
func (f copyFiles) published(ctx context.Context, h *Hub, sess domain.Session) bool {
	if f.State != "committed" || !fullCommitID(f.Commit) || f.Repo == "" {
		return false
	}
	items, err := h.store.ProductsIn(ctx, sess.ThreadID)
	return err == nil && slices.ContainsFunc(items, func(p store.Product) bool {
		return p.Known && p.State == releaseLive && p.Node == sess.NodeID && p.Repo == f.Repo && p.Commit == f.Commit
	})
}

func (f copyFiles) description(ctx context.Context, h *Hub, sess domain.Session) string {
	text := say.T("副本有差异")
	switch f.State {
	case "unknown":
		text = say.T("暂时无法核对副本")
	case "committed":
		text = say.T("副本已提交")
		if f.published(ctx, h, sess) {
			text = say.T("已上线")
		}
		if f.Commit != "" {
			text += " " + shorten(f.Commit, 9)
		}
	case "mixed":
		text = say.T("已提交部分改动")
	case "modified":
		text = say.T("副本有未提交改动")
	}
	if f.ReadOnly {
		text += " · " + say.T("只读")
	} else if f.Clash {
		text += " · " + say.T("应用到原目录时有冲突")
	}
	if !h.nodes.IsOnline(sess.NodeID) {
		text = say.T("设备离线，上次看到") + " · " + text
	}
	if len(f.Files) > 0 {
		text += " · " + namesOf(f.Files)
	}
	return text
}

// Independent from Owner, Doing and Done. Reading or dismissing a notice
// never hides the only route back to an earlier workspace.
func showCopies(ctx context.Context, h *Hub, p *Progress) error {
	all, err := h.store.SystemStates(ctx, leftCopies)
	if err != nil || len(all) == 0 {
		return err
	}
	threads, err := h.store.ThreadsWithCopies(ctx)
	if err != nil {
		return err
	}
	for _, th := range threads {
		var left leftCopy
		if json.Unmarshal([]byte(all[string(th.ID)]), &left) != nil {
			continue
		}
		for _, f := range left.all() {
			sess, ok := f.session(ctx, h, th.ID)
			if !ok || backWaits(ctx, h, sess) {
				continue
			}
			it := ProgressItem{Thread: th.ID, Title: feishu.CleanThreadTitle(th.Title), Phase: phaseCopy, Since: left.At,
				Copy: f.Session, CopyReadOnly: f.ReadOnly, Message: left.Turn, Detail: f.description(ctx, h, sess)}
			p.Workspaces = append(p.Workspaces, it)
			if issue := applyIssue(ctx, h, sess); issue != "" && !hasSeen(ctx, h, issue) {
				in := func(v ProgressItem) bool { return v.Thread == th.ID }
				if slices.ContainsFunc(p.Owner, in) || slices.ContainsFunc(p.Doing, in) || slices.ContainsFunc(p.Waiting, in) || slices.ContainsFunc(p.Interrupted, in) {
					continue
				}
				it.Message, it.Detail = issue, say.T("未能全部应用到原目录，请在对话里查看剩余差异")+" · "+it.Detail
				p.Owner = append(p.Owner, it)
			}
		}
	}
	return nil
}

// Only a failed attempt to apply files creates a decision. Its message is
// distinct from the turn, so acknowledging a failure can't hide another one.
func applyIssueKey(sess domain.Session) string {
	return "apply-issue:" + string(sess.ThreadID) + ":" + string(sess.NodeID) + ":" + sess.WorktreePath
}

func applyIssue(ctx context.Context, h *Hub, sess domain.Session) string {
	id, _ := h.store.GetSystemState(ctx, applyIssueKey(sess))
	return id
}

func noteApplication(ctx context.Context, h *Hub, sess domain.Session, issue domain.MessageID) {
	key := applyIssueKey(sess)
	if issue != "" {
		_ = h.store.SetSystemState(ctx, key, string(issue))
	} else if was := applyIssue(ctx, h, sess); was != "" {
		_, _ = h.store.TakeSystemState(ctx, key, was)
	} else {
		return
	}
	h.bus.Publish("mission.updated", map[string]any{"thread_id": sess.ThreadID})
}
