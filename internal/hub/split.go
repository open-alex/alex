package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

type routePart struct {
	Limit  domain.PermissionMode `json:"limit,omitempty"`
	Text   string                `json:"text"`
	Choice string                `json:"choice"`
	Label  string                `json:"label"`
	Sent   bool                  `json:"sent,omitempty"`
}

// The independent confirmation is available in the owner's home composer.
// Files and quoted material have no unambiguous owner among the two parts.
// Never turn a one-turn permission or an explicit destination into two.
func askSplit(req SendRequest, c Classifier, just decide.Just, q *decide.Question) []int {
	if req.ownerBinding != webOwner || req.Channel != "web" || req.feishuRoute != nil || req.Quote != "" || req.quoted != nil ||
		len(req.AssetIDs) > 0 || req.modelPrompt != "" || req.MissionID != "" || domain.NormalizePermissionMode(req.PermissionMode) == domain.PermBypass ||
		req.Recognition != nil || just.In == decide.Which || slices.ContainsFunc(c.Candidates, func(one ClassifierCandidate) bool { return one.Reach != "here" }) {
		return nil
	}
	cuts := decide.Boundaries(req.Prompt)
	if len(cuts) > 0 {
		q.Also = append(q.Also, decide.Divide(*q, req.Prompt, cuts))
	}
	return cuts
}

// Each part gets the same snapshot of nearby conversations, never the work
// just started by the other. No free-form text from the model is accepted.
func splitPreview(ctx context.Context, h *Hub, req SendRequest, parts []string, v verdict, said []decide.Talk, just decide.Just, near []place) (RouteQuestion, bool) {
	if len(parts) != 2 || v.by.Reach != "here" {
		return RouteQuestion{}, false
	}
	for _, key := range []string{decide.Device, decide.Project, decide.Repository} {
		if len(decide.Named(v.Also[key])) > 0 {
			return RouteQuestion{}, false
		}
	}
	if id, _ := decide.Switch(v.Also[decide.Executor]); id != "" {
		return RouteQuestion{}, false
	}
	q := RouteQuestion{Text: say.T("分成两件做吗？选好后再开始。"), Away: req.by.Away}
	whole := decide.New
	for _, text := range parts {
		part := routePart{Text: text}
		a, err := askRoute(ctx, h, v.by, decide.Route(said, just, text))
		if err != nil || a.Sure < decide.SureEnough {
			return RouteQuestion{}, false
		}
		verb, id := decide.Target(a.Choice)
		switch verb {
		case decide.New:
			part.Choice, part.Label = decide.New, say.T("新开一条对话")
		case decide.Say, decide.Stop:
			k := slices.IndexFunc(said, func(t decide.Talk) bool { return t.ID == id })
			if k < 0 || near[k].shared || near[k].aside || !decide.Settled(a, near[k].running) {
				return RouteQuestion{}, false
			}
			p := near[k]
			if !splitTarget(ctx, h, p.Thread) {
				return RouteQuestion{}, false
			}
			part.Choice = verb + "_" + string(p.ID)
			name := plainLabel(feishu.CleanThreadTitle(p.Title), 48)
			if verb == decide.Stop {
				if !v.by.mayStop() || !p.running {
					return RouteQuestion{}, false
				}
				part.Label = say.T("停掉「%s」", name)
			} else {
				part.Label = say.T("接着说「%s」", name)
				if v.Choice == a.Choice {
					whole = part.Choice
				}
			}
		default:
			return RouteQuestion{}, false
		}
		if verb != decide.Stop {
			part.Limit = partTier(ctx, h, part.Choice, tierOf(ctx, h, req))
		}
		q.Parts = append(q.Parts, part)
	}
	_, first := decide.Target(q.Parts[0].Choice)
	_, second := decide.Target(q.Parts[1].Choice)
	if first != "" && first == second {
		return RouteQuestion{}, false
	}
	q.Destinations = splitDestinations(ctx, h, near)
	q.Options = []RouteOption{{decide.Split, say.T("分开做")}, {whole, say.T("合成一件")}}
	return q, true
}

func partID(id string, i int) string { return fmt.Sprintf("%s.part%d", id, i+1) }

// A second tap, a lost HTTP response and a restart all find the same child
// request IDs. The parent keeps the exact original until both have a route.
// Once sending starts only the unsent work may be retried or dropped.
func sendParts(ctx context.Context, h *Hub, req SendRequest, log store.Route, w waiting, places []place) (SendResult, error) {
	q := &w.Question
	if len(q.Parts) != 2 || q.Parts[0].Text+q.Parts[1].Text != req.Prompt || req.ownerBinding != webOwner || req.feishuRoute != nil {
		return SendResult{}, feishu.RefusalError(say.T("没有这个选项"))
	}
	for _, part := range q.Parts {
		if part.Sent {
			continue
		}
		verb, id := decide.Target(part.Choice)
		if verb == decide.New {
			continue
		}
		i := slices.IndexFunc(places, func(p place) bool { return string(p.ID) == id && !p.shared && !p.aside })
		if i < 0 || !splitTarget(ctx, h, places[i].Thread) {
			return SendResult{}, feishu.RefusalError(say.T("原来的对话已经变了，请重新确认去处。"))
		}
		if verb == decide.Stop {
			live, err := h.store.LiveTurns(ctx, places[i].ID)
			if err != nil {
				return SendResult{}, err
			}
			again, err := goesOnByItself(ctx, h, places[i].ID)
			if err != nil {
				return SendResult{}, err
			}
			places[i].running = len(meant(ctx, h, w, log.At, append(live, again...))) > 0
		}
	}
	save := func() error {
		raw, err := json.Marshal(w)
		if err != nil {
			return err
		}
		log.Waiting = string(raw)
		return h.store.SaveRoute(ctx, log)
	}
	log.Picked = decide.Split
	q.Options = []RouteOption{{decide.Split, say.T("继续发送未完成的部分")}}
	q.Text = say.T("正在分开发送。已发出的不会再发。")
	if err := save(); err != nil {
		return SendResult{}, err
	}
	res := SendResult{ThreadID: log.ThreadID}
	for i, part := range q.Parts {
		if part.Sent {
			continue
		}
		child := partID(log.ID, i)
		one := store.Route{ID: child, At: log.At, Channel: log.Channel, Message: child, By: byOwner, Choice: part.Choice, Permission: log.Permission, Sure: 1}
		sub := req
		if verb, _ := decide.Target(part.Choice); verb != decide.Stop {
			sub.PermissionMode = partTier(ctx, h, part.Choice, least(part.Limit, req.PermissionMode, h.defaultTier(ctx)))
			// This is the preview's ceiling, not a separate permission pick.
			sub.placed = true
			one.Permission = sub.PermissionMode
		}
		sub.Prompt, sub.ExternalMsgID = part.Text, child
		sub.modelPrompt = partPrompt(part.Text, req.Prompt)
		// A child that was committed just before a crash needs only the parent
		// receipt. Send also deduplicates by ExternalMsgID before launching.
		prior, err := h.store.RouteByID(ctx, child)
		if verb, _ := decide.Target(part.Choice); verb == decide.Stop && errors.Is(err, sql.ErrNoRows) {
			// Unlike Send, a stop acts directly. If it was already recorded, the
			// safe recovery is to acknowledge it, never to stop a later turn.
			if m, e := h.store.GetMessageByExternalID(ctx, child); e == nil {
				one.ThreadID = m.ThreadID
				prior, err = one, h.store.SaveRoute(ctx, one)
			} else if !errors.Is(e, sql.ErrNoRows) {
				return res, e
			}
		}
		switch {
		case err == nil && prior.ThreadID != "":
			res = SendResult{ThreadID: prior.ThreadID}
		case errors.Is(err, sql.ErrNoRows):
			res, err = carryOut(ctx, h, sub, one, places, say.T("你选的"))
			if err == nil {
				one.ThreadID = res.ThreadID
				err = h.store.SaveRoute(ctx, one)
			}
		}
		if err != nil {
			return res, err
		}
		q.Parts[i].Sent = true
		log.ThreadID = res.ThreadID
		if i == 0 {
			if err := save(); err != nil {
				return res, err
			}
		}
	}
	log.Waiting = ""
	res.RouteAction = decide.Split
	return res, h.store.SaveRoute(ctx, log)
}

func partPrompt(text, whole string) string {
	return "本人已经选了分开做。你只负责下面这一段，另一段另有安排，不要执行。保留整句中对本段适用的共同条件。\n本段原话：\n" + text + "\n\n完整原话（仅作上下文）：\n" + whole
}

// splitReceipt is for a resend of the original request, whose two pieces
// have external message IDs of their own.
func splitReceipt(ctx context.Context, h *Hub, req SendRequest) (SendResult, bool, error) {
	if req.ownerBinding != webOwner || req.ThreadID != "" || req.ExternalMsgID == "" {
		return SendResult{}, false, nil
	}
	log, err := h.store.RouteFor(ctx, req.ExternalMsgID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return SendResult{}, false, err
	}
	if log.Picked != decide.Split {
		return SendResult{}, false, nil
	}
	if log.Waiting != "" {
		var w waiting
		if err = json.Unmarshal([]byte(log.Waiting), &w); err != nil {
			return SendResult{}, true, err
		}
		availableSplit(ctx, h, &w.Question)
		return SendResult{RouteAction: "ask", Asking: &w.Question}, true, nil
	}
	return SendResult{RouteAction: decide.Split, ThreadID: log.ThreadID}, true, nil
}

// Corrections retain the original child key, not another copy of the message.
func originalPart(id string) (parent, part string) {
	if _, from, moved := strings.Cut(id, ".from."); moved {
		id = from
	}
	parent, part, ok := strings.Cut(id, ".part")
	if !ok || (part != "1" && part != "2") {
		return "", ""
	}
	return parent, part
}

// Only combine two complete, visible, owner-authored rows from this page.
// Keep the route and message ID of each current copy. Never fetch a sibling
// from another page, a filtered topic, or a recalled or superseded message.
func togetherOnTimeline(rows []*timelineRow) []*timelineRow {
	seen := map[string]int{}
	for i, r := range rows {
		if r.Kind != "said" || r.Route == nil || r.Words != "" || r.More || r.line.Gone || !r.Route.Movable || r.Route.MovedTo != "" || len(r.Attachments) != 0 || strings.Contains(r.Route.ID, ".with.") {
			continue
		}
		parent, part := originalPart(r.Route.ID)
		if parent == "" {
			continue
		}
		j, found := seen[parent]
		if !found {
			seen[parent] = i
			continue
		}
		first, second := rows[j], r
		if _, other := originalPart(first.Route.ID); first.Also != nil || part == other {
			continue
		}
		if part == "1" {
			// The first piece moved after the second one had an answer.
			// Keep the question where it was, above both answers.
			first, second = r, rows[j]
			first.At, first.From = second.At, second.From
		}
		first.Text += second.Text
		first.Also = &alsoSent{ID: second.ID, Thread: second.Thread, Route: second.Route}
		rows[j], rows[i] = first, nil
	}
	return slices.DeleteFunc(rows, func(r *timelineRow) bool { return r == nil })
}

// A correction can move just one part. Keep its shared conditions even
// across repeated moves, without retaining an extra copy of either message.
// Only Hub-issued route IDs have a part suffix. Recheck both the author and
// the audience before reading the other half back into a model prompt.
func movedPart(ctx context.Context, h *Hub, log store.Route, text string) (origin, prompt string) {
	parent, part := originalPart(log.ID)
	if parent == "" {
		return "", ""
	}
	origin = parent + ".part" + part
	sibling := partID(parent, 0)
	if part == "1" {
		sibling = partID(parent, 1)
	}
	r, err := h.store.ActivePartRoute(ctx, sibling)
	if err != nil || strings.Contains(r.ID, ".with.") {
		return "", ""
	}
	m, err := h.store.GetMessageByExternalID(ctx, r.Message)
	if err != nil || m.ThreadID != r.ThreadID || m.Recalled || m.Truncated || m.SenderType != "user" {
		return "", ""
	}
	if his, err := h.store.IsOwnerWord(ctx, m.ID); err != nil || !his {
		return "", ""
	}
	if th, err := h.store.GetThread(ctx, m.ThreadID); err != nil || !h.localProfileAllowed(ctx, th) {
		return "", ""
	}
	whole := text + m.Content
	if part == "2" {
		whole = m.Content + text
	}
	return origin, partPrompt(text, whole)
}
