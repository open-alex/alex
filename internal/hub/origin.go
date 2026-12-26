package hub

import (
	"context"
	"strings"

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

// whoseConversation gives a step of a goal what the owner's next sentence there
// would have: his profile, his instructions and with them the same session. It
// is where he last spoke, as each entry may be given something else to know.
func whoseConversation(ctx context.Context, h *Hub, id domain.ThreadID) (binding, said string) {
	if id == "" {
		return webOwner, "web"
	}
	th, err := h.store.GetThread(ctx, id)
	if err != nil || !h.localProfileAllowed(ctx, th) {
		return "", ""
	}
	if entry, account, err := h.store.LastOwnerWord(ctx, id); err == nil && account != "" && h.verifiedOwner(ctx, account) {
		return account, entry
	}
	return webOwner, "web"
}

// whoseTask does the same for a run of a task that is his: by what he lets the page
// or Feishu know, wherever he asked for the task. One that reports to Feishu goes by that:
// it is where its words are read, and where he answers them. It holds for whoever goes on
// with the run as well. He says nothing in it, so nothing else that comes of his word does.
func whoseTask(ctx context.Context, h *Hub, by speaker, th domain.Thread) (binding, said string) {
	chat, err := h.store.GetChat(ctx, th.ChatID)
	if err != nil || chat.Channel != "trigger" || by.Name != itself {
		return "", ""
	}
	tr, err := h.store.GetTrigger(ctx, domain.TriggerID(strings.TrimPrefix(chat.ExternalChatID, "trigger:")))
	if err != nil {
		return "", ""
	}
	if account := feishuOwnerBinding(h.GetFeishuConfig(ctx)); tr.Report == entryFeishu && account != "" {
		return account, entryFeishu
	}
	return whoseConversation(ctx, h, tr.Thread)
}

// openedFrom names the conversation another one was opened from.
type openedFrom struct {
	ID    domain.ThreadID `json:"id"`
	Title string          `json:"title"`
}

func originsOf(ctx context.Context, h *Hub, list []domain.Thread) map[domain.ThreadID]store.Origin {
	begun, _ := h.store.Origins(ctx, numbersOf(list))
	return begun
}

func numbersOf(list []domain.Thread) []domain.ThreadID {
	ids := make([]domain.ThreadID, len(list))
	for i, th := range list {
		ids[i] = th.ID
	}
	return ids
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
