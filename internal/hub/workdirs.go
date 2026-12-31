package hub

import (
	"context"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// A conversation about no directory in particular has "." for one. Its device
// finds it a place, and says where.

func dirKey(id domain.SessionID) string { return "workdir:" + string(id) }

// dirOf is where a session works, or "" if nobody said.
func dirOf(ctx context.Context, h *Hub, sess domain.Session) string {
	if sess.WorktreePath != "" {
		return sess.WorktreePath
	}
	if given(sess.CWD) != "" {
		return sess.CWD
	}
	at, _ := h.store.GetSystemState(ctx, dirKey(sess.ID))
	return at
}

// earlierHere is where to look for a conversation's files when it goes on with
// another session on the same device. One that never opened made none.
func earlierHere(ctx context.Context, h *Hub, now domain.Session) (id domain.SessionID) {
	if given(now.CWD) == "" {
		_ = h.store.Reader().QueryRowContext(ctx, `SELECT id FROM sessions WHERE thread_id=? AND node_id=? AND cwd=? AND id<>? AND cli_session_ref<>''
  ORDER BY rtrim(created_at,'Z') DESC,rowid DESC LIMIT 1`, now.ThreadID, now.NodeID, now.CWD, now.ID).Scan(&id)
	}
	return id
}

// quotedFrom is madeIn for words that were quoted into another conversation.
func quotedFrom(ctx context.Context, h *Hub, req SendRequest, to domain.ThreadID) string {
	if req.quoted.Words() == "" || !ownWords(ctx, h, req) {
		return ""
	}
	return madeIn(ctx, h, req.quoted.Message, to)
}

// madeIn tells another conversation where the files are that were spoken of when
// id was said. It works elsewhere, and "./report.md" says nothing there.
func madeIn(ctx context.Context, h *Hub, id domain.MessageID, to domain.ThreadID) string {
	var by domain.SessionID
	err := h.store.Reader().QueryRowContext(ctx, `SELECT coalesce(nullif(m.session_id,''), i.session_id, '') FROM messages m
  LEFT JOIN instructions i ON json_extract(i.item,'$.input_message_id')=m.id WHERE m.id=? AND m.thread_id<>?`, id, to).Scan(&by)
	if err != nil {
		return ""
	}
	sess, err := h.store.GetSession(ctx, by)
	if err != nil {
		return ""
	}
	dir := dirOf(ctx, h, sess)
	if dir == "" {
		return ""
	}
	return "\n（那条对话在 " + nameOfDevice(ctx, h, sess.NodeID) + " 上的 " + dir + " 里做，提到的文件在那里。）"
}

// workDirOf is for the page, which has nothing but "." to show otherwise.
func workDirOf(ctx context.Context, h *Hub, sess *domain.Session) string {
	if sess == nil || given(sess.CWD) != "" {
		return ""
	}
	return dirOf(ctx, h, *sess)
}

// whereabouts is for the executor that goes on with a conversation.
func whereabouts(ctx context.Context, h *Hub, sess domain.Session) string {
	dir := dirOf(ctx, h, sess)
	if dir == "" {
		dir = "这条对话自己的目录"
	}
	return nameOfDevice(ctx, h, sess.NodeID) + " 上的 " + dir
}

func nameOfDevice(ctx context.Context, h *Hub, id domain.NodeID) string {
	if node, err := h.store.GetNode(ctx, id); err == nil && node.Name != "" {
		return node.Name
	}
	return say.T("原来的设备")
}
