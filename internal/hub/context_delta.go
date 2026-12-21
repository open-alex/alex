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
}

func contextKey(sess domain.Session) string {
	return "turn_context:" + string(sess.ID) + ":" + domain.ComputeHash(sess.CLISessionRef)
}

func (h *Hub) turnDelta(ctx context.Context, sess domain.Session, resume bool, owner ownerContext, ledger domain.WorkingStateLedger, answer string, handoff bool) (string, string) {
	var previous contextStamp
	if resume && (sess.Status == domain.SessionCompleted || sess.Status == domain.SessionRunning) && sess.CLISessionRef != "" {
		if raw, err := h.store.GetSystemState(ctx, contextKey(sess)); err == nil {
			_ = json.Unmarshal([]byte(raw), &previous)
		}
	}
	next := previous
	var parts []string
	if ledger.MissionID != "" || handoff || answer != "" {
		// ActiveTask for a normal handoff is already the current user message.
		if ledger.MissionID == "" {
			ledger.ActiveTask = ""
		}
		rendered, _ := ledger.RenderBounded()
		if ledger.MissionID != "" {
			next.Mission = domain.ComputeHash(rendered)
		}
		if handoff || answer != "" || next.Mission != previous.Mission {
			parts = append(parts, "[LEDGER] "+rendered)
		}
	}
	if answer != "" {
		parts = append(parts, answer)
	}
	if owner.Profile != "" {
		next.Profile = domain.ComputeHash(string(sess.ID), owner.Profile)
		if next.Profile == previous.Profile {
			owner.Profile = ""
		}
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
