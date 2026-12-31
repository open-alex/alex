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
)

// leftCopy is that a conversation has changed files in its copy that are not in the
// owner's directory yet. Only he can say what becomes of them. The device is asked once
// a turn is over, so that whoever lists what waits for him need not ask.
type leftCopy struct {
	Session  domain.SessionID `json:"session_id"`      // has the copy
	Turn     string           `json:"turn"`            // the last one that changed something there, to put it away by
	First    string           `json:"first,omitempty"` // the first one, of what he has not put away
	At       time.Time        `json:"at"`
	Files    []string         `json:"files"`
	ReadOnly bool             `json:"read_only,omitempty"`
}

const (
	leftCopies = "in-copy:"
	phaseCopy  = "copy"
)

func (l leftCopy) keep(ctx context.Context, h *Hub, tid domain.ThreadID) {
	raw, _ := json.Marshal(l)
	_ = h.store.SetSystemState(ctx, leftCopies+string(tid), string(raw))
	h.bus.Publish("mission.updated", map[string]any{"thread_id": tid})
}

// leftInCopy is what is on record of a conversation, unless the copy it is about is gone.
func leftInCopy(ctx context.Context, h *Hub, tid domain.ThreadID) (left leftCopy, there bool) {
	raw, err := h.store.GetSystemState(ctx, leftCopies+string(tid))
	if err != nil || json.Unmarshal([]byte(raw), &left) != nil {
		return leftCopy{}, false
	}
	sess, err := h.store.GetSession(ctx, left.Session)
	return left, err == nil && sess.WorktreePath != ""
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

// noteCopies looks into the copies of a conversation after a turn, or after some of it
// was put back. wrote is that this turn changed something, so what he has put away
// before counts again. It reports whether the device has said what is in there.
func noteCopies(ctx context.Context, h *Hub, tid domain.ThreadID, turn string, wrote bool) bool {
	copies, err := h.store.CopiesOfThread(ctx, tid)
	if err != nil || len(copies) == 0 {
		return false
	}
	raw, _ := h.store.GetSystemState(ctx, leftCopies+string(tid))
	var had leftCopy
	_ = json.Unmarshal([]byte(raw), &had)
	for _, sess := range copies {
		in, err := changesOf(ctx, h, sess, protocol.AllTurns)
		if err != nil {
			return false // it is as it was, as far as anybody knows
		}
		names := notInHisDirectory(in)
		if len(names) == 0 {
			continue
		}
		now := leftCopy{Session: sess.ID, Turn: turn, First: turn, At: h.now().UTC(), Files: names, ReadOnly: in.ReadOnly}
		if had.Turn != "" && (!wrote || !hasSeen(ctx, h, had.Turn)) {
			now.First = had.First
		}
		if had.Turn != "" && !wrote {
			now.Turn, now.At = had.Turn, had.At
		}
		if now.Turn != "" {
			now.keep(ctx, h, tid)
		}
		return true
	}
	dropCopyNote(ctx, h, tid, raw)
	return true
}

// lookedAfter is the key in placing of the last turn whose copies the device has spoken of,
// so that nobody waits for that any longer.
type lookedAfter domain.ThreadID

// lookAfter does that once a turn is over, and has what only waited for it settled.
func lookAfter(ctx context.Context, h *Hub, th domain.Thread, turn string, wrote bool) {
	if noteCopies(ctx, h, th.ID, turn, wrote) {
		h.placing.Store(lookedAfter(th.ID), turn)
		settleAnswered(ctx, h, th.ID, th.MissionID)
	}
}

// lookedInCopy corrects what is on record by what a device has just said of the copy.
func lookedInCopy(ctx context.Context, h *Hub, sess domain.Session, in node.WorktreeDiff) {
	raw, err := h.store.GetSystemState(ctx, leftCopies+string(sess.ThreadID))
	var had leftCopy
	if err != nil || json.Unmarshal([]byte(raw), &had) != nil {
		return
	}
	if of, err := h.store.GetSession(ctx, had.Session); err == nil && of.WorktreePath != sess.WorktreePath {
		return // it is about another one of its copies
	}
	switch names := notInHisDirectory(in); {
	case len(names) == 0:
		dropCopyNote(ctx, h, sess.ThreadID, raw)
	case !slices.Equal(names, had.Files) || had.ReadOnly != in.ReadOnly:
		had.Files, had.ReadOnly = names, in.ReadOnly
		had.keep(ctx, h, sess.ThreadID)
	}
}

func dropCopyNote(ctx context.Context, h *Hub, tid domain.ThreadID, raw string) {
	if gone, _ := h.store.TakeSystemState(ctx, leftCopies+string(tid), raw); gone {
		h.bus.Publish("mission.updated", map[string]any{"thread_id": tid})
	}
}

// showCopies has him see what is in a copy and not in his directory among what waits for
// him. Something he sees there anyway only says so too.
func showCopies(ctx context.Context, h *Hub, p *Progress) error {
	all, err := h.store.SystemStates(ctx, leftCopies)
	if err != nil || len(all) == 0 {
		return err
	}
	threads, err := h.store.ThreadsWithCopies(ctx) // not those he has archived
	if err != nil {
		return err
	}
	for _, th := range threads {
		var left leftCopy
		if json.Unmarshal([]byte(all[string(th.ID)]), &left) != nil {
			continue
		}
		in := func(it ProgressItem) bool { return it.Thread == th.ID }
		sess, err := h.store.GetSession(ctx, left.Session)
		if err != nil || sess.WorktreePath == "" || backWaits(ctx, h, sess) || slices.ContainsFunc(p.Doing, in) || slices.ContainsFunc(p.Waiting, in) {
			continue // it is not there any more, or goes on by itself
		}
		where := say.T("改动在副本里，还没放回你的目录（%s）", namesOf(left.Files))
		if left.ReadOnly {
			where += " · " + say.T("页面上放不回你的目录，要交付就到这条对话里说一声")
		}
		there := false
		for _, lane := range [][]ProgressItem{p.Owner, p.Interrupted, p.Idle} {
			for i := range lane {
				if in(lane[i]) {
					there = true
					if lane[i].Approval == "" && lane[i].GroupAsk == nil {
						lane[i].bare, lane[i].Copy = lane[i].Detail, left.Session
						lane[i].Detail += " · " + where
					}
				}
			}
		}
		if there || hasSeen(ctx, h, left.Turn) {
			continue
		}
		it := ProgressItem{Thread: th.ID, Title: feishu.CleanThreadTitle(th.Title), Unassigned: true}
		if i := slices.IndexFunc(p.Replied, in); i >= 0 {
			it = p.Replied[i]
			p.Replied = slices.Delete(p.Replied, i, i+1)
		} else if i := slices.IndexFunc(p.Done, func(d ProgressItem) bool { return in(d) && d.Phase == "replied" }); i >= 0 {
			it = p.Done[i]
			p.Done = slices.Delete(p.Done, i, i+1)
		}
		it.bare, it.Phase, it.Since, it.Message, it.Copy = it.Detail, phaseCopy, left.At, left.Turn, left.Session
		it.Detail, it.CopyReadOnly = where, left.ReadOnly
		if !left.ReadOnly {
			it.Detail += say.T("。要的话说一声「放回去」。")
		}
		p.Owner = append(p.Owner, it)
	}
	return nil
}
