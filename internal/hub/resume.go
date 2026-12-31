package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// atRest reports whether a session's last turn is over, so that the next one
// can go on in the executor's own conversation. How it ended does not matter,
// only that its program is gone: two of them must never write one conversation.
func atRest(h *Hub, last domain.Session) bool {
	switch last.Status {
	case domain.SessionCompleted, domain.SessionInterrupted, domain.SessionFailed, domain.SessionPausedQuota:
		return true
	case domain.SessionOutcomeUnknown:
		return h.nodes.confirmsIdle(last.NodeID, last.ID)
	}
	return false
}

// saidAt names the entry whose owner rights a turn has. They shape what a session
// starts with, so a turn handed to another executor needs the ones it was said
// with, or the owner's next word there would have to start yet another session.
func saidAt(req SendRequest) string {
	if req.saidAt == "" && (req.Channel == "web" || req.feishuRoute != nil && req.feishuRoute.ChatType == "p2p") {
		return req.Channel
	}
	return req.saidAt
}

// openedNot marks a session whose program did not get as far as opening the
// conversation it was handed. Any other value under the key is the reason why
// the session is never used again.
const openedNot = "1"

func noResumeKey(id domain.SessionID) string { return "no-resume:" + string(id) }

func givenUp(ctx context.Context, h *Hub, id domain.SessionID) (string, error) {
	why, err := h.store.GetSystemState(ctx, noResumeKey(id))
	if errors.Is(err, sql.ErrNoRows) || why == openedNot {
		return "", nil
	}
	return say.T(why), err
}

// takeOpening keeps what an executor calls a conversation, and where it works.
func takeOpening(ctx context.Context, h *Hub, ev protocol.NodeEventParams, sess domain.Session, meta turnMeta) error {
	var p struct {
		CLISessionRef  string                 `json:"cli_session_ref"`
		Checkpoint     bool                   `json:"checkpoint_ready"`
		Free           bool                   `json:"unrestricted"`
		CLIResumeCmd   string                 `json:"cli_resume_cmd"`
		WorktreePath   string                 `json:"worktree_path"`
		WorkDir        string                 `json:"work_dir"`
		PermissionMode *domain.PermissionMode `json:"permission_mode"`
		Notice         string                 `json:"notice"` // for the owner, about the files there
		PermissionWhy  string                 `json:"permission_why"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	if p.Notice != "" {
		sayFiles(ctx, h, sess, p.Notice)
	}
	if err := h.store.SessionOpened(ctx, sess.ID, p.CLISessionRef, p.CLIResumeCmd, p.WorktreePath); err != nil || p.CLISessionRef == "" {
		return err
	}
	noteOpened(h, sess.ID)
	if err := noteTier(ctx, h, sess, p.PermissionMode, p.PermissionWhy); err != nil {
		return err
	}
	h.feishuLive.OnTier(ctx, sess.ID)
	if p.WorkDir != "" {
		if err := h.store.SetSystemState(ctx, dirKey(sess.ID), p.WorkDir); err != nil {
			return err
		}
	}
	if p.Checkpoint && meta.Command != "" {
		return h.store.EnableContinuation(ctx, meta.Command, sess.ID, p.Free)
	}
	return nil
}

func noteOpened(h *Hub, id domain.SessionID) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if turn := h.turnPrompt[id]; turn.unopened {
		turn.unopened = false
		h.turnPrompt[id] = turn
	}
}

// noteOpening gives a session up once it failed to open twice in a row, so that
// the next sentence starts a new one. Otherwise a lost or damaged conversation
// file would fail every "continue" for good. A limit, a refused login, a program
// that is not installed or the owner's stop say nothing about the file. One that
// got too large for the model is given up at once.
func noteOpening(ctx context.Context, h *Hub, id domain.SessionID, opened bool, class domain.ErrorClass) error {
	was, err := h.store.GetSystemState(ctx, noResumeKey(id))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	now := openedNot
	switch {
	case class == domain.ErrTooLarge || class == domain.ErrImageTooLarge: // it would be sent whole again, and refused again
		now = say.Later("原会话太大，模型收不下")
	case opened:
		now = ""
	case class != domain.ErrProtocol:
		return nil
	case was != "":
		now = say.Later("原会话连着两次打不开")
	}
	if now == was {
		return nil
	}
	return h.store.SetSystemState(ctx, noResumeKey(id), now)
}

// pageConversation tells whether a conversation the owner began on the page is
// going on in the owner's private chat. Stopping it there brought it along.
func pageConversation(ctx context.Context, h *Hub, req SendRequest, th domain.Thread) bool {
	if req.feishuRoute == nil || req.feishuRoute.ChatType != "p2p" || !h.verifiedOwner(ctx, req.ownerBinding) || !h.localProfileAllowed(ctx, th) {
		return false
	}
	chat, err := h.store.GetChat(ctx, th.ChatID)
	return err == nil && chat.Channel != "feishu"
}

// asItWas goes on with the device and program a conversation has. The home page
// and Feishu send their own defaults along with every sentence. Those would start
// a new session without its memory. The permission is up to turnTier.
func asItWas(ctx context.Context, h *Hub, req *SendRequest) error {
	th, err := h.store.GetThread(ctx, req.ThreadID)
	home := req.feishuRoute == nil && req.ownerBinding == webOwner
	if err != nil {
		return err
	}
	last, err := h.store.GetLatestSessionByThread(ctx, th.ID)
	if !home && !pageConversation(ctx, h, *req, th) {
		if err == nil && last.Tier == "" { // the owner asked for this executor
			req.Tier = ""
		}
		return nil
	}
	if home && errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !home || req.Tier == "default" || slices.ContainsFunc(h.GetModelTiers(ctx), func(t domain.ModelTier) bool { return t.IsDefault && t.ID == req.Tier }) {
		req.Tier = ""
	}
	return nil
}
