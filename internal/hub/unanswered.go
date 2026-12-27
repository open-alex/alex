package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// unanswered is the question Alex asked about a sentence it could not place, as
// long as the owner has not tapped an answer. What to stop has to be tapped.
func unanswered(r store.Route) (q RouteQuestion, ok bool) {
	var kept waiting
	if r.Waiting == "" || r.Picked != "" || json.Unmarshal([]byte(r.Waiting), &kept) != nil {
		return q, false
	}
	return kept.Question, len(kept.Question.Parts) == 0 && !slices.ContainsFunc(kept.Question.Options, func(o RouteOption) bool {
		verb, _ := decide.Target(o.Choice)
		return verb == decide.Stop || verb == decide.StopAll
	})
}

// offered are the answers to a question in their order, in the classifier's words.
func offered(q RouteQuestion, places []place) (out []string) {
	other := map[string]string{decide.Overall: "the overall progress", decide.Recap: "a look back", decide.Chat: "small talk", decide.Say: "another conversation"}
	for _, o := range q.Options {
		verb, id := decide.Target(o.Choice)
		if k := slices.IndexFunc(places, func(p place) bool { return p.ID == domain.ThreadID(id) }); verb == decide.Say && k >= 0 {
			out = append(out, fmt.Sprintf("T%d", k+1))
		} else if other[verb] != "" {
			out = append(out, other[verb])
		}
	}
	return out
}

// lastUnanswered finds the question talks says the next sentence comes after.
func lastUnanswered(ctx context.Context, h *Hub) (r store.Route, q RouteQuestion) {
	routes, _ := h.store.RecentRoutes(ctx, 10)
	for _, r := range routes {
		if q, ok := unanswered(r); ok {
			return r, q
		}
	}
	return r, q
}

// answeredInWords takes a question off the list once the owner went on in one of
// the conversations it named. What he had said is told there, see askedBefore.
func answeredInWords(ctx context.Context, h *Hub, r store.Route, q RouteQuestion, choice string) {
	if !slices.ContainsFunc(q.Options, func(o RouteOption) bool { return o.Choice == choice }) {
		return
	}
	release, err := holdRoute(h, r.ID)
	if err != nil {
		return // he is tapping an answer at this moment
	}
	defer release()
	if now, err := h.store.RouteByID(ctx, r.ID); err != nil || now.Waiting == "" {
		return
	}
	r.Picked, r.Waiting = choice, ""
	if h.store.SaveRoute(ctx, r) == nil {
		h.bus.Publish("intake.asked", map[string]any{"id": r.ID})
	}
}

// askedBefore tells whoever gets a sentence what Alex had just asked: without it
// nobody knows what "not that one" is about.
func askedBefore(q RouteQuestion) string {
	var labels []string
	for _, o := range q.Options {
		labels = append(labels, "「"+o.Label+"」")
	}
	said, _ := json.Marshal(q.Said)
	return "\n\n[Alex] 他上一句是 " + string(said) + "，Alex 没听准说的是哪件事，问了他，选项依次是 " + strings.Join(labels, "、") + "，他还没有点。现在这句可能是在回答那个问题，也可能是另一回事。是在挑其中一个，就连上一句一起办；是说都不对，就问他说的是哪件。"
}
