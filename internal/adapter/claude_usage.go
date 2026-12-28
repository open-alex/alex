package adapter

import "github.com/open-alex/alex/internal/protocol"

// claudeUsage makes the usage reports of a turn. A result sums up the requests of the
// main conversation, next to a cost that runs on over the whole session, see turnUsage in
// the store. A stopped turn has one like any other. Each request also comes with its own
// input. That is how full the context is, and all there is to count of a turn that was
// killed before its result: the output count of a request is a placeholder, and no later
// total contains what it cost (Claude 2.1.354).
type claudeUsage struct {
	model string                 // that answered the last request
	steps map[string]claudeInput // by message, which comes once for every block it has
	last  claudeInput
}

type claudeInput struct{ fresh, written, read int64 }

func inputOf(usage map[string]any) claudeInput {
	return claudeInput{int64FromAny(usage["input_tokens"]), int64FromAny(usage["cache_creation_input_tokens"]), int64FromAny(usage["cache_read_input_tokens"])}
}

func (u *claudeUsage) hear(raw map[string]any) {
	msg, _ := raw["message"].(map[string]any)
	usage, ok := msg["usage"].(map[string]any)
	if raw["type"] != "assistant" || raw["parent_tool_use_id"] != nil || !ok {
		return
	}
	in := inputOf(usage)
	if in == (claudeInput{}) { // it wrote this message itself, about an error
		return
	}
	id, _ := msg["id"].(string)
	if u.steps == nil {
		u.steps = map[string]claudeInput{}
	}
	u.steps[id], u.last = in, in
	u.model, _ = msg["model"].(string)
}

// result is what a result says the turn used.
func (u *claudeUsage) result(raw map[string]any) (protocol.AdapterEvent, bool) {
	usage, ok := raw["usage"].(map[string]any)
	if !ok {
		return protocol.AdapterEvent{}, false
	}
	in := inputOf(usage)
	output := int64FromAny(usage["output_tokens"])
	// A failed invocation can return all-zero placeholders even though
	// we observed input earlier. That zero is not a new cumulative total.
	failed, _ := raw["is_error"].(bool)
	placeholder := failed && in == (claudeInput{}) && output == 0
	if in == (claudeInput{}) { // all zero after a crash, or if there was nothing to resume
		in = u.sum()
	}
	u.steps = nil
	ev := u.report(in)
	ev.OutputTokens = output
	ev.CostUSD, ev.CostReported = protocol.UsageCost(raw["total_cost_usd"], !placeholder)
	models, _ := raw["modelUsage"].(map[string]any)
	ev.ContextWindow = u.window(models)
	return ev, in != (claudeInput{}) || output > 0 || ev.CostReported
}

// window is the limit of the model whose request filled the context last. Helpers and
// models used before have entries of their own, and an entry may go by another name.
func (u *claudeUsage) window(models map[string]any) (limit int64) {
	for name, v := range models {
		m, _ := v.(map[string]any)
		if u.model == "" || name != u.model && m["canonicalModel"] != u.model {
			continue
		}
		n := int64FromAny(m["contextWindow"])
		if limit != 0 && limit != n { // which of them?
			return 0
		}
		limit = n
	}
	return limit
}

// unfinished is what no result has summed up.
func (u *claudeUsage) unfinished() (protocol.AdapterEvent, bool) {
	return u.report(u.sum()), len(u.steps) > 0
}

func (u *claudeUsage) sum() (all claudeInput) {
	for _, in := range u.steps {
		all.fresh, all.written, all.read = all.fresh+in.fresh, all.written+in.written, all.read+in.read
	}
	return all
}

func (u *claudeUsage) report(in claudeInput) protocol.AdapterEvent {
	return protocol.AdapterEvent{
		Kind:          "usage",
		InputTokens:   in.fresh,
		CachedTokens:  in.read,
		CacheWrite:    in.written,
		ContextTokens: u.last.fresh + u.last.written + u.last.read,
		PrefixReused:  in.read > 0,
	}
}
