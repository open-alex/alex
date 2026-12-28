package hub

import (
	"context"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// A result must still be readable by the owner after an account change or
// message recall. The same test applies at creation, search and direct read.
func (h *Hub) archiveReply(ctx context.Context, agent domain.AgentID, mid domain.MissionID, rid string, reply domain.MessageID) (store.MissionMailboxItem, error) {
	it, err := h.store.ArchiveReply(ctx, agent, mid, rid, reply)
	if err != nil || it.ReplyID == "" {
		return store.MissionMailboxItem{}, err
	}
	th, err := h.store.GetThread(ctx, it.ThreadID)
	if err != nil {
		return store.MissionMailboxItem{}, err
	}
	binding, err := h.store.AskedBy(ctx, it.ID)
	if err != nil || formerly(ctx, h, binding) || !h.localProfileAllowed(ctx, th) {
		return store.MissionMailboxItem{}, err
	}
	visible, _ := displayRounds([]store.MissionMailboxItem{it}, true)
	if len(visible) == 0 || strings.TrimSpace(visible[0].Result) == "" {
		return store.MissionMailboxItem{}, nil
	}
	return visible[0], nil
}

// Old archives only reference a goal revision; new ones may additionally
// identify an actual conversation and reply. References are never URLs.
func (h *Hub) visibleArchive(ctx context.Context, agent domain.AgentID, ref string) bool {
	source, ok := strings.CutPrefix(ref, "mission:")
	if !ok {
		return false
	}
	mid, tail, ok := strings.Cut(source, "#")
	if !ok || mid == "" || tail == "" {
		return false
	}
	parts := strings.Split(tail, "/")
	if len(parts) == 1 {
		var n int
		err := h.store.Reader().QueryRowContext(ctx, `SELECT 1 FROM missions m JOIN mission_revisions r ON r.mission_id=m.id WHERE m.id=? AND m.agent_id=? AND r.id=? AND r.author_id='owner'`, mid, agent, tail).Scan(&n)
		return err == nil
	}
	if len(parts) != 3 || parts[2] == "" {
		return false
	}
	it, err := h.archiveReply(ctx, agent, domain.MissionID(mid), parts[0], domain.MessageID(parts[2]))
	return err == nil && string(it.ThreadID) == parts[1] && string(it.ReplyID) == parts[2]
}

func (g *MCPGateway) maySearchArchive(ctx context.Context, sess domain.Session, th domain.Thread, trust string) bool {
	if g.hub == nil || trust != domain.TrustDomainOwner || sess.ThreadID != th.ID || !g.hub.localProfileAllowed(ctx, th) {
		return false
	}
	by := worksFor(ctx, g.hub, sess)
	return by.Name == theOwner && by.Proved
}
