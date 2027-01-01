package hub

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
)

var (
	wentOnBelow = say.Later("额度恢复了，已经接着做，结果在下面一条。")
	waitGivenUp = say.Later("不等额度了，到点不自己接着做。")
)

// overOnCard rewrites the card in Feishu that says when a turn goes on, and has a button
// to call that off, once neither holds any more. What it had answered by then stays. What
// went out as plain words cannot be changed.
func overOnCard(ctx context.Context, h *Hub, w limitWait, state feishu.TurnState, words string) {
	if h.feishuLive == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	h.feishuLive.background(func() { // nobody has to wait for Feishu
		it := w.last.Item
		row, p, err := cardOfTurn(ctx, h, it.ThreadID, it.InputID)
		if err != nil {
			return // it was asked on the page
		}
		_, half, _, _ := answerTo(ctx, h, domain.Message{ID: it.InputID, ThreadID: it.ThreadID})
		r := replyTo(ctx, h, p)
		r.target.ThreadID = string(it.ThreadID)
		rich, ok := r.client.(feishu.RichClient)
		switch {
		case !ok:
		case p.Card != "":
			err = rich.PatchCard(ctx, r.target, p.Card, feishu.TextCard(rich, r.target, underSaid(half, words)))
		case p.Shown.Message != "":
			if utf8.RuneCountInString(half) > feishu.MaxCardMarkdownRunes { // as it was shown there
				half, _ = feishu.TruncateMarkdown(half, 900, say.T("…（完整内容见下方接力卡片）"))
			}
			snap := feishu.TurnCardSnapshot{ThreadID: r.target.ThreadID, Reply: string(row.ID), Title: nameOnCard(h, r.target), State: state,
				Markdown: underSaid(half, words), Elapsed: w.At.Sub(row.CreatedAt), Restricted: r.target.Restricted}
			if !snap.Restricted && r.target.WebBaseURL != "" {
				snap.WebURL = strings.TrimRight(r.target.WebBaseURL, "/") + "/c/" + snap.ThreadID
			}
			if sess, err := h.store.GetSession(ctx, it.SessionID); err == nil {
				snap.NodeName, snap.Harness, snap.Model = nodeLabel(ctx, h, sess.NodeID), string(sess.Harness), sess.Model
			}
			err = rich.ReopenTurnCard(r.target, p.Shown.Card, p.Shown.Message, h.now().Sub(row.CreatedAt)).
				Update(ctx, snap, feishu.TurnCardOptions{WebBaseURL: r.target.WebBaseURL, Brand: rich.Brand(), LinkOpenMode: r.target.LinkOpenMode})
		}
		if err != nil {
			feishu.Log("对话 %s 的卡片还写着在等额度，没改成: %v", it.ThreadID, err)
		}
	})
}

// cardOfTurn finds the row in which a turn was answered under a message from Feishu.
func cardOfTurn(ctx context.Context, h *Hub, tid domain.ThreadID, turn domain.MessageID) (row domain.OutboxEntry, p OutboxPayload, err error) {
	var at string
	if err = h.store.Reader().QueryRowContext(ctx, `SELECT id, payload_json, created_at FROM outbox WHERE channel='feishu' AND status='sent' AND thread_id=?
 AND json_extract(payload_json,'$.shown.turn') IN (?,?) ORDER BY created_at DESC LIMIT 1`, tid, turn, h.store.CameOf(ctx, turn)).Scan(&row.ID, &row.PayloadJSON, &at); err != nil {
		return row, p, err
	}
	row.CreatedAt, _ = time.Parse(time.RFC3339Nano, at)
	return row, p, json.Unmarshal([]byte(row.PayloadJSON), &p)
}
