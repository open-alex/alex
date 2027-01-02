package hub

import (
	"context"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// throughPatience is all that a turn on its way out waits for that. The model needs 0.3 s.
const throughPatience = 800 * time.Millisecond

const throughNote = "\n\n[负责到底] 本人要你把这件事一直推到有结果。动手或派出去之前，先用 " + ownerRequestTool + ` 的 goal 在这条对话里立成目标，milestones 写能逐条核对的完成标准。Alex 会一轮轮接着推，最后换一个模型逐条核对。这句其实是在说别的对话手上的事，就照那样转过去，不在这里立。`

// seenThrough is what a turn hears beside a sentence that wants something pursued until it
// is reached. That the tool can do so is in its description, and among all else there a
// model went to work without it. He says such things wherever he is, so it does not go by
// the entrance. It is made out on this device only.
func seenThrough(ctx context.Context, h *Hub, p protocol.DispatchCommandParams) string {
	if p.By != protocol.ByOwner || p.PermissionMode == domain.PermPlan || p.OnlyTool != "" || h.classifier.justLate() || pursuitIn(ctx, h, p.ThreadID).active() {
		return ""
	}
	turns, err := h.store.LiveTurns(ctx, p.ThreadID)
	i := slices.IndexFunc(turns, func(d store.Delivery) bool { return d.Item.ID == p.CommandID })
	if err != nil || i < 0 {
		return ""
	}
	id := h.store.CameOf(ctx, turns[i].Item.InputID)
	if entry, err := h.store.OwnerWord(ctx, id); err != nil || entry == "" {
		return ""
	}
	words, err := h.store.Words(ctx, []domain.MessageID{id}, 0)
	said := words[id].Content
	if _, _, called := goalCalled(said); err != nil || said == "" || called {
		return "" // the command has done it already
	}
	if v, ok := inPassing(ctx, h, decide.SeenThrough(bothEnds(said, 600)), onThisDevice, addressPatience); !ok || !decide.Through(v.Answer) {
		return ""
	}
	return throughNote
}
