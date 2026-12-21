package hub

import (
	"context"
	"path/filepath"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// Only assistant.delta belongs to the transcript. Tool output, internal
// activity and reasoning never become assistant messages or model context.
type draftText struct {
	Session  domain.SessionID
	ID       string
	Text     string
	Revision int
}

func (h *Hub) appendDraft(tid domain.ThreadID, sid domain.SessionID, text string, payload map[string]any) {
	h.draftMu.Lock()
	defer h.draftMu.Unlock()
	d := h.liveDraft[tid]
	if d.Session != sid || d.ID == "" {
		d = draftText{Session: sid, ID: domain.NewID("part")}
	}
	d.Text += text
	d.Revision++
	h.liveDraft[tid] = d
	payload["text"] = text
	payload["draft_id"] = d.ID
	payload["revision"] = d.Revision
}

// A tool start closes the preceding public paragraph. The final paragraph
// remains the canonical assistant message. Attaching the paragraph to its
// following tool keeps the existing reply, copy, usage, and Feishu contracts.
func (h *Hub) startTool(ctx context.Context, run domain.ToolRun) (domain.ToolRun, error) {
	if run.Kind == "thinking" {
		return h.store.UpsertToolRun(ctx, run)
	}
	h.draftMu.Lock()
	defer h.draftMu.Unlock()
	d := h.liveDraft[run.ThreadID]
	if d.Session == run.SessionID {
		run.ProgressBefore = d.Text
	}
	tr, err := h.store.UpsertToolRun(ctx, run)
	if err == nil && run.ProgressBefore != "" {
		delete(h.liveDraft, run.ThreadID)
	}
	return tr, err
}

func (h *Hub) recordGatewayTool(ctx context.Context, run domain.ToolRun) {
	tr, err := h.startTool(ctx, run)
	if err != nil {
		return
	}
	label := protocol.HumanizeTool(tr.Tool)
	h.bus.Publish(protocol.EventToolCompleted, map[string]any{"thread_id": run.ThreadID, "session_id": run.SessionID, "tool_run": tr, "display_name": label.DisplayName, "is_internal": label.IsInternal})
}

// Older Hubs stored only the final assistant message. A local
// node's acknowledged journal can fill the gaps without mutating history.
// Remote and missing journals keep the original tool-only presentation.
func (h *Hub) restorePublicProgress(ctx context.Context, runs []domain.ToolRun) {
	if h.cfg.HomeDir == "" {
		return
	}
	bySession := map[domain.SessionID]map[string]string{}
	for _, run := range runs {
		if !run.LegacyProgress || run.Kind == "thinking" || run.MessageID == "" {
			continue
		}
		if bySession[run.SessionID] == nil {
			bySession[run.SessionID] = map[string]string{}
		}
		bySession[run.SessionID][run.ID] = ""
	}
	if len(bySession) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	byNode := map[string]map[domain.SessionID]map[string]string{}
	for id, calls := range bySession {
		sess, err := h.store.GetSession(ctx, id)
		if err != nil {
			continue
		}
		n, err := h.store.GetNode(ctx, sess.NodeID)
		if err != nil || (n.Name != "local" && n.Labels["local"] != "true") || !filepath.IsLocal(n.Name) || filepath.Base(n.Name) != n.Name || n.Name == "." {
			continue
		}
		if byNode[n.Name] == nil {
			byNode[n.Name] = map[domain.SessionID]map[string]string{}
		}
		byNode[n.Name][id] = calls
	}
	for name, wanted := range byNode {
		if node.ReadJournalProgress(ctx, filepath.Join(h.cfg.HomeDir, "nodes", name, "journal.db"), wanted) != nil {
			continue
		}
		for i, r := range runs {
			if text := wanted[r.SessionID][r.ID]; r.LegacyProgress && text != "" {
				runs[i].ProgressBefore = store.RedactAndBoundPreview(text, 16384)
			}
		}
	}
}
