package hub

import (
	"context"
	"path/filepath"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
)

// journalHere finds the journal of the device a session ran on, if that is this
// very machine.
func journalHere(ctx context.Context, h *Hub, id domain.SessionID) string {
	sess, err := h.store.GetSession(ctx, id)
	if err != nil {
		return ""
	}
	n, err := h.store.GetNode(ctx, sess.NodeID)
	if err != nil || (n.Name != "local" && n.Labels["local"] != "true") || !filepath.IsLocal(n.Name) || filepath.Base(n.Name) != n.Name || n.Name == "." {
		return ""
	}
	return filepath.Join(h.cfg.HomeDir, "nodes", n.Name, "journal.db")
}

// restoreAnswers puts back the middle that older versions cut out of a long
// answer, if the device that has it is this machine. It looks for each only once:
// going through a long journal takes a while.
func restoreAnswers(ctx context.Context, h *Hub, msgs []domain.Message) {
	cut := map[domain.SessionID][]string{}
	for _, m := range msgs {
		if m.Truncated && m.TranscriptRef != "" && h.cfg.HomeDir != "" {
			cut[m.SessionID] = append(cut[m.SessionID], m.Content)
		}
	}
	if len(cut) == 0 {
		return
	}
	look, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for id, texts := range cut {
		if look.Err() != nil {
			return // the others get their turn next time
		}
		whole, err := node.ReadJournalAnswers(look, journalHere(ctx, h, id), id, texts)
		if err != nil && look.Err() == nil || ctx.Err() != nil {
			continue
		}
		for i, m := range msgs {
			if m.SessionID != id || !slices.Contains(texts, m.Content) {
				continue
			}
			text := whole[m.Content]
			if h.store.RestoreMessage(ctx, m.ID, text) == nil && text != "" {
				msgs[i].Content, msgs[i].Truncated = text, false
			}
		}
	}
}
