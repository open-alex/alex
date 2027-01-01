package hub

import (
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// Each device reaches a model through a gateway of its own, and its executor lists it
// under that gateway's name: claude-opus-5-6 here, px/claude/claude-opus-5-6 there. The
// owner picks a model. What it is called where the turn runs is looked up in what the
// executor there reported, and nothing is written back to his settings. Only the
// name changes: another executor has other tools and rights, so that stays his choice.

// plainName is what is left of a name without the way to it. Some write a version
// with dots. Everything else, such as [1m] or -high, makes it another model.
func plainName(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	return strings.NewReplacer(".", "-", "_", "-").Replace(id[strings.LastIndexByte(id, '/')+1:])
}

func sameModel(a, b string) bool { return plainName(a) == plainName(b) }

// wayTo is the part of a name that plainName leaves out.
func wayTo(id string) string { return id[:strings.LastIndexByte(id, '/')+1] }

// nameAmong finds a model among those a device lists, and -1 if it is not there. The very
// name comes first. Of several others it takes the way the executor there goes by
// default, and then the shortest one.
func nameAmong(ids []string, usual, model string) int {
	best, rank := -1, 0
	for i, id := range ids {
		if strings.EqualFold(id, strings.TrimSpace(model)) {
			return i
		}
		if !sameModel(id, model) {
			continue
		}
		r := 1 + strings.Count(id, "/")
		if wayTo(id) == wayTo(usual) {
			r = 0
		}
		if best < 0 || r < rank {
			best, rank = i, r
		}
	}
	return best
}

// nameOn is what the model is called on that device. One that is not listed there keeps
// its name: a custom one may still work.
func nameOn(n domain.Node, kind domain.HarnessKind, model string) string {
	if implicitModel(kind, model) {
		return model
	}
	ids, usual := listedOn(n, kind)
	if i := nameAmong(ids, usual, model); i >= 0 {
		return ids[i]
	}
	return model
}

// listedOn reads only the names. Choosing asks for them many times over, and a whole
// catalog of some hundred models takes a millisecond to decode.
func listedOn(n domain.Node, kind domain.HarnessKind) (ids []string, usual string) {
	for _, on := range n.Harnesses {
		if on.Harness != kind {
			continue
		}
		raw, ok := on.Capabilities["catalog"].(map[string]any)
		if !ok {
			break
		}
		usual, _ = raw["default_model"].(string)
		list, _ := raw["models"].([]any)
		for _, m := range list {
			one, _ := m.(map[string]any)
			if id, _ := one["id"].(string); id != "" {
				ids = append(ids, id)
			}
		}
		return ids, usual
	}
	cat := catalogOf(n, kind)
	for _, m := range cat.Models {
		ids = append(ids, m.ID)
	}
	return ids, cat.DefaultModel
}
