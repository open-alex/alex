package hub

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// alsoCalled is what else people call an executor.
var alsoCalled = map[domain.HarnessKind][]string{domain.HarnessCC: {"Claude", "cc"}, domain.HarnessAgy: {"agy"}}

// whoToName is the question whether a sentence names another executor to do it.
// Only a classifier that has been tried is asked. With none, or when the owner
// picked the executor on the page, there is no question and nothing to wait for.
func whoToName(ctx context.Context, h *Hub, req SendRequest, tid domain.ThreadID) []decide.Question {
	c := readClassifier(ctx, h)
	if !c.On || !slices.ContainsFunc(c.Candidates, func(c ClassifierCandidate) bool { return c.mayStop() && (tid == "" || c.Endpoint != "") }) {
		return nil
	}
	var now domain.HarnessKind
	var before decide.Said
	if last, err := h.store.GetLatestSessionByThread(ctx, tid); err == nil {
		now = last.Harness
		if th, err := h.store.GetThread(ctx, tid); err == nil {
			said, _ := talks(ctx, h, []place{{Thread: th}})
			before = decide.Said{User: said[0].LastUser, Assistant: said[0].LastAssistant}
		}
	}
	if req.Harness != "" && req.Harness != now {
		return nil
	}
	nodes, err := h.store.ListNodes(ctx)
	open, e := h.store.LiveTurns(ctx, tid)
	if cmp.Or(err, e) != nil {
		return nil
	}
	// A device that is away with a turn ends it when it is back, and can go on
	// there with another executor.
	awaited := func(id domain.NodeID) bool {
		return slices.ContainsFunc(open, func(d store.Delivery) bool { return d.Item.NodeID == id })
	}
	available, err := h.nodes.availability(ctx)
	if err != nil {
		return nil
	}
	var others []decide.Spot
	for _, n := range nodes {
		for _, x := range n.Harnesses {
			id := string(x.Harness)
			if x.Harness != now && !available.removed(x.Harness) && (h.nodes.IsOnline(n.ID) || awaited(n.ID)) && !slices.ContainsFunc(others, func(s decide.Spot) bool { return s.ID == id }) {
				others = append(others, decide.Spot{ID: id, Name: feishu.FriendlyHarnessName(id), Known: alsoCalled[x.Harness]})
			}
		}
	}
	if len(others) == 0 || now == "" && len(others) == 1 {
		return nil
	}
	return []decide.Question{decide.Who(feishu.FriendlyHarnessName(string(now)), others, before, bothEnds(req.Prompt, 200))}
}

// goWith hands a sentence to the executor it names. The settings that came along
// belong to the one before, so it gets what the tier the owner picked has for it,
// or else the default one. Less than sure, it stays where it is and the owner is
// offered the other one. It tells whether the sentence was handed to one.
func goWith(ctx context.Context, h *Hub, req *SendRequest, tid domain.ThreadID, by ClassifierCandidate, a decide.Answer) bool {
	id, sure := decide.Switch(a)
	if id == "" || !by.mayStop() {
		return false
	}
	if !sure {
		req.maybe = domain.HarnessKind(id)
		return false
	}
	picked, selected := req.Tier, ""
	req.Harness, req.Model, req.Effort, req.Tier = domain.HarnessKind(id), "", "", ""
	for _, t := range h.GetModelTiers(ctx) {
		i := slices.IndexFunc(t.Candidates, func(c domain.ModelCandidate) bool { return c.Harness == req.Harness })
		switch here := t.ID == picked; {
		case i < 0 && here && !t.IsDefault:
			req.aside = say.T("「%s」这一档里没有 %s，这次用的是它平时的模型。", say.T(t.Name), feishu.FriendlyHarnessName(id))
		case i >= 0 && (here || t.IsDefault && selected == ""):
			selected = t.ID
			req.Model, req.Effort = t.Candidates[i].Model, t.Candidates[i].Effort
		}
	}
	if last, err := h.store.GetLatestSessionByThread(ctx, tid); err == nil && nodeNamed(ctx, h, req.NodeName) == last.NodeID {
		req.NodeName = "" // the page repeats where the conversation is
	}
	// He named the executor, not its first model. Stay within the chosen
	// tier and executor even if every one of its models was removed.
	available, err := h.nodes.availability(ctx)
	if err != nil || selected == "" || !available.restricted(req.Harness) {
		return true
	}
	stay := domain.Session{PermissionMode: req.PermissionMode}
	node := string(nodeNamed(ctx, h, req.NodeName))
	n, c, _, err := h.resolveTierCandidate(ctx, selected, node, req.Harness, req.Labels, stay, anyOf(req.Nodes))
	if err != nil {
		return true // leave the original choice in place so dispatch tells him why
	}
	if model, err := available.model(n, c.Harness, c.Model); err == nil {
		req.Model, req.Effort = model, c.Effort
	}
	return true
}

// passedOn stops a conversation for a sentence that says in the same breath who
// goes on with it. The stop is not all of it: "stop, let Codex do this" then goes
// to the one it names, like any other sentence that waits for a turn to end.
func passedOn(ctx context.Context, h *Hub, req SendRequest, tid domain.ThreadID) bool {
	last, err := h.store.GetLatestSessionByThread(ctx, tid)
	if err != nil || last.Harness == req.Harness {
		return false
	}
	_, err = h.InterruptThread(ctx, tid, "said")
	return err == nil
}

// offerOther tells the owner how to get the executor they may have meant, and
// what the one they did name goes without.
func offerOther(ctx context.Context, h *Hub, req SendRequest, res SendResult) SendResult {
	if res.ThreadID == "" {
		return res
	}
	if req.aside != "" {
		_, _ = h.store.AppendMessage(ctx, domain.Message{ChatID: res.ChatID, ThreadID: res.ThreadID, SessionID: res.SessionID,
			SenderType: "system", SenderID: "hub", Direction: "internal", Content: req.aside})
		h.bus.Publish("thread.updated", map[string]any{"thread_id": res.ThreadID})
		res.Notice = strings.TrimSpace(res.Notice + "\n\n" + req.aside)
	}
	if req.maybe == "" || req.maybe == res.Harness {
		return res
	}
	res.OfferHarness = req.maybe
	if name := feishu.FriendlyHarnessName(string(req.maybe)); req.feishuRoute != nil {
		res.Notice = strings.TrimSpace(res.Notice + "\n\n" + say.T("没有换执行器。想换成 %s 的话，说一声「用 %s 来做」。", name, name))
	}
	return res
}

// whereItRuns finds the device on which a conversation goes on with another
// executor: the one it is on, or one that has it.
func whereItRuns(ctx context.Context, h *Hub, req *SendRequest, last domain.Session) error {
	if req.Harness == "" || req.Harness == last.Harness || req.Tier != "" || len(req.Nodes) > 0 || nodeNamed(ctx, h, req.NodeName) != "" {
		return nil
	}
	n, err := h.nodes.SelectNode(ctx, last.NodeID, req.Harness, req.Labels, nil)
	if err != nil {
		n, err = selectNow(ctx, h, "", req.Harness, req.Labels, nil)
	}
	req.NodeName = string(n.ID)
	return err
}
