package hub

import (
	"context"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// originOf tells whose idea the conversation is that a turn begins, and which
// one it was opened from. What the owner asked Alex to see to is his idea, no
// matter who begins it.
func originOf(ctx context.Context, h *Hub, req SendRequest) store.Origin {
	from := req.begun
	switch {
	case from.By != "":
	case ownWords(ctx, h, req), req.ownerEntry != "", req.coordinator:
		from.By = store.ByOwner.By
	case req.Channel == "trigger":
		from.By = store.BySchedule.By
	default:
		from.By = store.ByOther.By
	}
	if from.From == "" && req.missionItemID != "" { // the goal goes on in a conversation of its own
		if before, err := h.store.ListMissionThreads(ctx, req.MissionID); err == nil && len(before) > 0 {
			from.From = before[0].ID
		}
	}
	return from
}

// openedFrom names the conversation another one was opened from.
type openedFrom struct {
	ID    domain.ThreadID `json:"id"`
	Title string          `json:"title"`
}

func originsOf(ctx context.Context, h *Hub, list []domain.Thread) map[domain.ThreadID]store.Origin {
	ids := make([]domain.ThreadID, len(list))
	for i, th := range list {
		ids[i] = th.ID
	}
	begun, _ := h.store.Origins(ctx, ids)
	return begun
}

// cameFrom says where a conversation was opened from. What others can read
// names no private conversation, not even by its title.
func cameFrom(ctx context.Context, h *Hub, th domain.Thread, begun store.Origin) *openedFrom {
	if begun.From == "" || !h.localProfileAllowed(ctx, th) {
		return nil
	}
	from, err := h.store.GetThread(ctx, begun.From)
	if err != nil {
		return nil
	}
	return &openedFrom{ID: from.ID, Title: cleanThreadTitle(from.Title)}
}
