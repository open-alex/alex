package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// A change edits just one destination, never the text, the action, or the
// originating request. Revision zero is also the original, unedited preview.
type routePick struct {
	Choice   string `json:"choice"`
	Revision int    `json:"revision"`
	Part     int    `json:"part"`
	To       string `json:"to"`
}

// Only the private web conversations in the original preview can be picked.
// A conversation may have been archived or taken over since that preview.
func splitTarget(ctx context.Context, h *Hub, th domain.Thread) bool {
	if th.Status == string(domain.SessionDetachedExternal) {
		return false
	}
	chat, err := h.store.GetChat(ctx, th.ChatID)
	if err != nil || chat.Channel != "web" || domain.InGroup(chat.ExternalChatID) || domain.IsExternalTrustDomain(chat.TrustDomain) {
		return false
	}
	if away, e := h.store.Archived(ctx, th.ID); e != nil || away {
		return false
	}
	sess, err := h.store.GetLatestSessionByThread(ctx, th.ID)
	return err == nil && sess.Status != domain.SessionDetachedExternal
}

func splitDestinations(ctx context.Context, h *Hub, near []place) []RouteOption {
	out := []RouteOption{{decide.New, say.T("新开一条对话")}}
	for _, p := range near {
		if p.shared || p.aside || !splitTarget(ctx, h, p.Thread) {
			continue
		}
		name := plainLabel(feishu.CleanThreadTitle(p.Title), 48)
		if name != "" {
			out = append(out, RouteOption{decide.Say + "_" + string(p.ID), say.T("接着说「%s」", name)})
		}
	}
	return out
}

// Keep an unavailable choice visible as such, without sending its old
// title to the page or silently choosing a different conversation.
func availableSplit(ctx context.Context, h *Hub, q *RouteQuestion) {
	if len(q.Destinations) == 0 {
		return
	}
	q.Destinations = slices.DeleteFunc(q.Destinations, func(o RouteOption) bool {
		if o.Choice == decide.New {
			return false
		}
		_, id := decide.Target(o.Choice)
		th, err := h.store.GetThread(ctx, domain.ThreadID(id))
		return err != nil || !splitTarget(ctx, h, th)
	})
	unavailable := func(choice string) bool {
		verb, id := decide.Target(choice)
		return id != "" && (verb == decide.Say || verb == decide.Stop) && !slices.ContainsFunc(q.Destinations, func(o RouteOption) bool { return o.Choice == decide.Say+"_"+id })
	}
	for i, part := range q.Parts {
		if unavailable(part.Choice) {
			q.Parts[i].Label = say.T("原来的对话已经变了，请重新确认去处。")
		}
	}
	q.Options = slices.DeleteFunc(q.Options, func(o RouteOption) bool { return unavailable(o.Choice) })
}

// The owner's pick cannot take broader rights from another destination.
// Keep a stricter limit if the owner switches away and then back.
func partTier(ctx context.Context, h *Hub, choice string, limit domain.PermissionMode) domain.PermissionMode {
	if choice == decide.New {
		return least(limit, h.defaultTier(ctx))
	}
	_, id := decide.Target(choice)
	return least(limit, tierOf(ctx, h, SendRequest{ThreadID: domain.ThreadID(id)}))
}

func currentSplitChoice(ctx context.Context, h *Hub, choice string, places []place) bool {
	verb, id := decide.Target(choice)
	return verb == decide.Say && slices.ContainsFunc(places, func(p place) bool {
		return string(p.ID) == id && !p.shared && !p.aside && splitTarget(ctx, h, p.Thread)
	})
}

func changePart(ctx context.Context, h *Hub, log store.Route, w waiting, choice routePick, places []place) (SendResult, error) {
	q := &w.Question
	denied := func() (SendResult, error) { return SendResult{}, feishu.RefusalError(say.T("没有这个选项")) }
	if log.Picked != "" && log.Picked != decide.Split || len(q.Parts) != 2 || choice.Part < 1 || choice.Part > 2 || len(q.Destinations) == 0 {
		return denied()
	}
	i := choice.Part - 1
	part := &q.Parts[i]
	verb, _ := decide.Target(part.Choice)
	if part.Sent || verb == decide.Stop {
		return denied()
	}
	if log.Picked != "" {
		// A child may have arrived before its receipt was saved on the parent.
		child := partID(log.ID, i)
		if _, err := h.store.RouteByID(ctx, child); !errors.Is(err, sql.ErrNoRows) {
			return denied()
		}
		if _, err := h.store.GetMessageByExternalID(ctx, child); !errors.Is(err, sql.ErrNoRows) {
			return denied()
		}
	}
	at := slices.IndexFunc(q.Destinations, func(o RouteOption) bool { return o.Choice == choice.To })
	if at < 0 {
		return denied()
	}
	if choice.To != decide.New {
		target, id := decide.Target(choice.To)
		_, other := decide.Target(q.Parts[1-i].Choice)
		if target != decide.Say || id == other {
			return denied()
		}
		if !currentSplitChoice(ctx, h, choice.To, places) {
			return SendResult{}, feishu.RefusalError(say.T("原来的对话已经变了，请重新确认去处。"))
		}
	}
	part.Choice, part.Label = choice.To, q.Destinations[at].Label
	part.Limit = partTier(ctx, h, part.Choice, part.Limit)
	q.Revision++
	raw, err := json.Marshal(w)
	if err != nil {
		return SendResult{}, err
	}
	log.Waiting = string(raw)
	if err = h.store.SaveRoute(ctx, log); err != nil {
		return SendResult{}, err
	}
	h.bus.Publish("intake.asked", map[string]any{"id": log.ID})
	availableSplit(ctx, h, q)
	return SendResult{RouteAction: "ask", Asking: q}, nil
}
