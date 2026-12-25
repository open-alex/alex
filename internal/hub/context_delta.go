package hub

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// Tied to the native transcript, not to the lifetime of a Hub process.
// Stamps are only a deduplication hint. Authorization is rechecked on each turn.
type contextStamp struct {
	Profile  string `json:"profile,omitempty"`
	Memories string `json:"memories,omitempty"`
	Mission  string `json:"mission,omitempty"`
	Missing  string `json:"missing,omitempty"`
	Named    string `json:"named,omitempty"`
	Revised  string `json:"revised,omitempty"`
}

// The stamps were called turn_context as long as Claude forgot on a device with a
// grant what it had been told, see claudeWorkspaceContext. Those count no more.
func contextKey(sess domain.Session) string {
	return "kept_context:" + string(sess.ID) + ":" + domain.ComputeHash(sess.CLISessionRef)
}

func (h *Hub) turnDelta(ctx context.Context, sess domain.Session, resume bool, owner ownerContext, ledger domain.WorkingStateLedger, note string) (string, string) {
	var previous contextStamp
	if resume && (sess.Status == domain.SessionCompleted || sess.Status == domain.SessionRunning) && sess.CLISessionRef != "" {
		if raw, err := h.store.GetSystemState(ctx, contextKey(sess)); err == nil {
			_ = json.Unmarshal([]byte(raw), &previous)
		}
	}
	next := previous
	var parts []string
	if ledger.MissionID != "" {
		rendered, _ := ledger.RenderBounded()
		if next.Mission = domain.ComputeHash(rendered); next.Mission != previous.Mission {
			parts = append(parts, "[LEDGER] "+rendered)
		}
		if state := goalState(ctx, h, ledger.MissionID); state != "" {
			parts = append(parts, state)
		}
	}
	if note != "" {
		parts = append(parts, note)
	}
	if owner.Whose != "" {
		parts = append(parts, owner.Whose)
	}
	if owner.Named != "" {
		if next.Named = domain.ComputeHash(owner.Named); next.Named != previous.Named {
			parts = append(parts, owner.Named)
		}
	}
	if owner.Revised != "" {
		if next.Revised = domain.ComputeHash(owner.Revised); next.Revised != previous.Revised {
			parts = append(parts, owner.Revised)
		}
	}
	if owner.Profile != "" {
		next.Profile = domain.ComputeHash(string(sess.ID), owner.Profile)
		if next.Profile == previous.Profile {
			owner.Profile = ""
		}
	}
	// Once per session is enough. A turn that was cut off left no stamp, but the
	// transcript has it.
	next.Missing = owner.Missing
	if owner.Missing != "" && owner.Missing != previous.Missing && (!resume || previous.Missing != "") {
		parts = append(parts, "[本人档案] "+owner.Missing+"问到身份或称呼时照实说，不要猜。")
	}
	if len(owner.Memories) > 0 {
		next.Memories = domain.ComputeHash(owner.Memories...)
		if next.Memories == previous.Memories {
			owner.Memories = nil
		}
	}
	if extra := owner.render(); extra != "" {
		parts = append(parts, extra)
	}
	if brief := meetBrief(ctx, h, sess.ThreadID); brief != "" {
		parts = append(parts, brief) // each time: Claude Code keeps no trace of the last one
	}
	if len(parts) == 0 {
		return "", ""
	}
	stamp := ""
	if next != previous {
		raw, _ := json.Marshal(next)
		stamp = string(raw)
	}
	return "<alex_delta>\n" + strings.Join(parts, " ") + "\n</alex_delta>", stamp
}
