package hub

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// branching is a conversation that begins with what another one knew when it gave a
// certain answer. That other one goes on by itself, and neither hears of the other.
type branching struct {
	thread domain.Thread
	at     domain.Message
	from   domain.Session // which gave that answer
	began  int            // with which of the texts that a session gets now, -1 if with none
	side   bool           // he only asks something aside
	forgot bool           // it may still know something that the owner has removed since
	clean  bool           // and this turn may not be told what was said there either
}

var errNoBranch = feishu.RefusalError(say.Later("这条回答不能分支到新对话"))

// branchAt looks up an answer of the owner's own. What others can read, or take part
// in, has rights of its own that a new conversation would not have.
func branchAt(ctx context.Context, h *Hub, id domain.MessageID) (*branching, error) {
	b, err := branchedAt(ctx, h, id)
	if err == nil && b.at.Recalled {
		return nil, errNoBranch
	}
	return b, err
}

// branchedAt is for a branch that is there already. It keeps what was said before it,
// even if the owner has said that anew in the other conversation since.
func branchedAt(ctx context.Context, h *Hub, id domain.MessageID) (*branching, error) {
	found, err := h.store.Words(ctx, []domain.MessageID{id}, 0)
	at, there := found[id]
	if err != nil {
		return nil, err
	}
	if there && at.Recalled {
		list, err := h.store.SaidUpTo(ctx, at.ThreadID, id)
		if err != nil {
			return nil, err
		}
		if n := len(list); n == 0 || list[n-1].Recalled {
			return nil, errNoBranch
		}
	}
	if !there || at.Unfinished || at.SenderType != "assistant" || at.SessionID == "" {
		return nil, errNoBranch
	}
	th, err := h.store.GetThread(ctx, at.ThreadID)
	if err != nil {
		return nil, err
	}
	if notOfAGroup(ctx, h.store, th.ID) != nil || !h.localProfileAllowed(ctx, th) {
		return nil, errNoBranch
	}
	from, err := h.store.GetSession(ctx, at.SessionID)
	return &branching{thread: th, at: at, from: from}, err
}

// branchOff has a new conversation begin at an answer of another. It works where that
// one did and as that one did, unless he says otherwise.
func branchOff(ctx context.Context, h *Hub, req *SendRequest) error {
	if req.Fork == "" {
		return nil
	}
	if req.ownerBinding != webOwner || req.feishuRoute != nil || req.MissionID != "" {
		return errNoBranch
	}
	b, err := branchAt(ctx, h, req.Fork)
	if err != nil {
		return err
	}
	if strings.TrimSpace(req.Tier) == "" && req.NodeName == "" && req.Harness == "" && req.Model == "" {
		req.NodeName, req.Harness, req.Model = string(b.from.NodeID), b.from.Harness, b.from.Model
		if req.Effort == "" {
			req.Effort = b.from.Effort
		}
	}
	if req.CWD == "" {
		req.CWD = given(b.from.CWD)
	}
	if req.PermissionMode == "" {
		req.PermissionMode = conversationTier(ctx, h, b.thread)
	}
	req.begun.From, req.begun.At = b.thread.ID, b.at.ID
	return nil
}

// branchFor is where the conversation of a turn begins that has had none yet.
func branchFor(ctx context.Context, h *Hub, req SendRequest) (*branching, error) {
	at := req.begun.At
	if req.ThreadID != "" {
		begun, err := h.store.Origins(ctx, []domain.ThreadID{req.ThreadID})
		if err != nil {
			return nil, err
		}
		at = begun[req.ThreadID].At
	}
	if at == "" {
		return nil, nil
	}
	b, err := branchedAt(ctx, h, at)
	if b != nil {
		b.side = req.Side
	}
	return b, err
}

// filesIn is where the files are that were spoken of, if the conversation was about no
// directory. Both work there.
func (b *branching) filesIn(now domain.Session) domain.SessionID {
	if b == nil || given(now.CWD) != "" || given(b.from.CWD) != "" || now.NodeID != b.from.NodeID {
		return ""
	}
	return b.from.ID
}

// begin gives the first session of the new conversation what was said up to there: as a
// fork of the session that answered, which knows all of it, or else as a note.
func (b *branching) begin(ctx context.Context, h *Hub, m handoff, topicStamp string, network bool) (fork *protocol.Fork, note string, files []protocol.AttachmentRef, err error) {
	tell := func(text string) error {
		_, err := h.store.AppendMessage(ctx, domain.Message{ChatID: m.thread.ChatID, ThreadID: m.thread.ID, SessionID: m.to.ID,
			SenderType: "system", SenderID: "hub", Direction: "internal", Content: text})
		return err
	}
	if b.clean || !m.allowed {
		if err = h.store.SetSystemState(ctx, freshKey(m.to.ID), "1"); err == nil {
			err = tell(say.T("你改过记忆或个人档案，原对话里可能还留着删掉的内容，前面的内容没有带过来。"))
		}
		return nil, "", nil, err
	}
	to := m.thread
	m.thread, m.from, m.upto, m.forgot = b.thread, b.from, b.at.ID, b.forgot
	if note, err = handoffNote(ctx, h, m); err != nil {
		return nil, "", nil, err
	}
	about := "[分支] 本人从对话《" + scrub(feishu.CleanThreadTitle(b.thread.Title)) + "》的上一条回答分出了这条新对话。原对话可能还在继续，那边之后说的和做的这里不知道。文件以工作目录现状为准。"
	if b.side {
		about += "这是旁支提问：前面的内容只作参考，不接着做那边没做完的事，也不替它收尾，只答本人在这里问的。那边可能正在改同一个目录，本人没有在这里明确要求时，不改文件，也不做别的有副作用的操作。"
	}
	if copied := b.from.WorktreePath; copied != "" {
		about += "前面的改动是在副本 " + copied + " 里做的，没有放回去的这里没有。"
	}
	if given(b.from.CWD) != given(m.to.CWD) {
		about += "之前在 " + whereabouts(ctx, h, b.from) + "，现在在 " + whereabouts(ctx, h, m.to) + "。"
	}
	why, err := b.whyNoted(ctx, h, m, topicStamp, network)
	if err != nil {
		return nil, "", nil, err
	}
	if why == "" {
		if fork, _, err = forkAfter(ctx, h, b.at.ID); err != nil {
			return nil, "", nil, err
		}
		if fork != nil {
			fork.Note = note
			return fork, about, nil, nil
		}
		why = say.T("那一轮没有留下可以接上的位置")
	}
	if note != "" {
		if files, _, err = carriedFiles(ctx, h, m); err != nil {
			return nil, "", nil, err
		}
	}
	m.thread = to
	return nil, strings.TrimSpace(about + "\n" + note), files, tell(say.T("前面的内容按记录带过来：最初的要求、改过的文件和最近几轮对话。没有原样接上，原因是%s。", why))
}

// whyNoted says what keeps the new session from knowing all that the other one knew. It
// is what would keep a next turn out of that one, see whyMoved and sameTalk, but for the
// permission and the directory.
func (b *branching) whyNoted(ctx context.Context, h *Hub, m handoff, topicStamp string, network bool) (string, error) {
	if b.forgot {
		return say.T("你改过记忆或个人档案，旧会话里可能还留着删掉的内容"), nil
	}
	was := b.from
	was.PermissionMode, was.CWD = m.to.PermissionMode, m.to.CWD // a fork is opened with its own
	if why := whyOther(was, m.to); why != "" {
		return why, nil
	}
	if b.began < 0 {
		return say.T("全局指令、角色或技能和上一轮不同"), nil
	}
	if had, err := online(ctx, h, b.from.ID); err != nil || had != network && b.from.Harness == domain.HarnessCodex {
		return say.T("联网权限变了"), err
	}
	var personal, others, summed bool
	err := h.store.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM system_state WHERE key='personalized:'||?1), EXISTS(SELECT 1 FROM system_state WHERE key='aside:'||?1),
 EXISTS(SELECT 1 FROM messages WHERE session_id=?1 AND sender_id=?2 AND rowid>(SELECT rowid FROM messages WHERE id=?3))`, b.from.ID, store.CompactedSender, b.at.ID).Scan(&personal, &others, &summed)
	if err != nil {
		return "", err
	}
	same, err := topicStampMatches(ctx, h, b.from.ID, topicStamp)
	switch {
	case err != nil:
		return "", err
	case personal && !m.shared || !same:
		return say.T("原会话里有你的个人档案，这一轮不能用"), nil
	case others:
		return say.T("上一轮是别人来问的，只能看"), nil
	case summed: // what it wrote before that is not in its record as it was
		return say.T("原会话在那之后压缩过"), nil
	}
	return "", nil
}

// roundsBefore is what was said before a conversation began, where it was branched off.
func roundsBefore(ctx context.Context, h *Hub, m handoff) ([]noteRound, error) {
	begun, err := h.store.Origins(ctx, []domain.ThreadID{m.thread.ID})
	if err != nil || begun[m.thread.ID].At == "" {
		return nil, err
	}
	var left bool // behind, by the owner's wish or because something in it is to be forgotten
	if err = h.store.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sessions s JOIN system_state f ON f.key='fresh:'||s.id WHERE s.thread_id=? AND NOT EXISTS(SELECT 1 FROM system_state WHERE key='aside:'||s.id))`, m.thread.ID).Scan(&left); err != nil || left {
		return nil, err
	}
	b, err := branchedAt(ctx, h, begun[m.thread.ID].At)
	if err != nil {
		return nil, nil //nolint:nilerr // taken back since, or not his alone any more
	}
	m.thread, m.from, m.upto, m.said = b.thread, b.from, b.at.ID, ""
	known, err := knownSessions(ctx, h, m)
	if err != nil {
		return nil, err
	}
	return knownRounds(ctx, h, m, known)
}

// shownBefore is how much of the other conversation stands above a branch.
const shownBefore = 40

// branchView is what the page shows of the conversation that a branch comes from.
type branchView struct {
	From     openedFrom       `json:"from"`
	Message  domain.MessageID `json:"message"`
	Messages []domain.Message `json:"messages"` // the latest of what both have in common
	Older    bool             `json:"older_messages,omitempty"`
}

func (b *branching) view(ctx context.Context, h *Hub) (branchView, error) {
	v := branchView{From: openedFrom{ID: b.thread.ID, Title: feishu.CleanThreadTitle(b.thread.Title)}, Message: b.at.ID}
	for b != nil && len(v.Messages) < shownBefore {
		list, err := h.store.SaidUpTo(ctx, b.thread.ID, b.at.ID)
		if err != nil {
			return v, err
		}
		said := slices.DeleteFunc(list, func(x domain.Message) bool {
			return x.Recalled || x.SenderType != "user" && x.SenderType != "assistant"
		})
		v.Messages = append(said, v.Messages...)
		begun, err := h.store.Origins(ctx, []domain.ThreadID{b.thread.ID})
		if err != nil {
			return v, err
		}
		if at := begun[b.thread.ID].At; at == "" {
			b = nil
		} else if b, err = branchedAt(ctx, h, at); err != nil {
			b = nil
		}
	}
	if n := len(v.Messages) - shownBefore; n > 0 {
		v.Messages, v.Older = v.Messages[n:], true
	}
	restoreAnswers(ctx, h, v.Messages)
	showCarried(v.Messages)
	return v, nil
}

// beforeBranch is what stands above a conversation that was branched off, if any does.
func beforeBranch(ctx context.Context, h *Hub, at domain.MessageID) *branchView {
	if at == "" {
		return nil
	}
	b, err := branchedAt(ctx, h, at)
	if err != nil {
		return nil
	}
	v, err := b.view(ctx, h)
	if err != nil {
		return nil
	}
	return &v
}

// branchPage is the page on which he writes the first sentence of a branch. Nothing
// is begun before he sends that.
func branchPage(h *Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.ownerWorkspace(r) {
			http.Error(w, say.T("请在本人网页查看"), http.StatusForbidden)
			return
		}
		b, err := branchAt(r.Context(), h, domain.MessageID(r.PathValue("message")))
		if err != nil {
			http.Error(w, errNoBranch.Error(), http.StatusNotFound)
			return
		}
		v, err := b.view(r.Context(), h)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		b.from.PermissionMode = asLeft(r.Context(), h, b.from)
		writeJSON(w, http.StatusOK, map[string]any{"branch": v, "session": b.from, "work_dir": workDirOf(r.Context(), h, &b.from),
			"permission_mode": conversationTier(r.Context(), h, b.thread)})
	}
}
