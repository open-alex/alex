package hub

import (
	"cmp"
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
	Sends    bool   `json:"sends,omitempty"`
	HandIn   string `json:"hand_in,omitempty"`
	// How often it had been summed up by then.
	Compacted int `json:"compacted,omitempty"`
}

// The stamps were called turn_context as long as Claude forgot on a device with a
// grant what it had been told, see claudeWorkspaceContext. Those count no more.
func contextKey(sess domain.Session) string {
	return "kept_context:" + string(sess.ID) + ":" + domain.ComputeHash(sess.CLISessionRef)
}

// lastTold is what a native conversation has been told and still knows. It may have
// lost anything that was said before it summed that up, which it did compacted times.
func lastTold(ctx context.Context, h *Hub, sess domain.Session) (told contextStamp, compacted int) {
	if raw, err := h.store.GetSystemState(ctx, contextKey(sess)); err == nil && sess.CLISessionRef != "" {
		_ = json.Unmarshal([]byte(raw), &told)
	}
	compacted, _ = h.store.Compactions(ctx, sess.ID)
	// What is said into a running turn does not begin all over again.
	if sess.Status != domain.SessionRunning && (sess.Status != domain.SessionCompleted || compacted > told.Compacted) {
		told = contextStamp{Compacted: told.Compacted}
	}
	return told, compacted
}

func (h *Hub) turnDelta(ctx context.Context, sess domain.Session, resume bool, owner ownerContext, ledger domain.WorkingStateLedger, note string) (string, string) {
	var previous contextStamp
	compacted := 0
	if resume {
		previous, compacted = lastTold(ctx, h, sess)
		resume = compacted == previous.Compacted
	}
	next := previous
	next.Compacted = compacted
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
	for _, text := range []string{owner.Whose, owner.Asked, owner.Lately} {
		if text != "" {
			parts = append(parts, text)
		}
	}
	if owner.Sends && !previous.Sends {
		next.Sends = true
		parts = append(parts, "[飞书] 要让本人看到图、收到文件，回答里写 ![名字](路径)：图直接显示，别的文件直接发给他，他不用再点。只取得到工作目录和 Alex 另外给你放文件的那个目录里的，它们里面的隐藏目录和别处的临时目录都取不到。只是提到文件时不要这样写。路径里有空格写成 ![名字](<a b.png>)。")
	}
	if owner.HandIn != nil {
		if next.HandIn = ""; *owner.HandIn != "" {
			next.HandIn = domain.ComputeHash(*owner.HandIn)
		}
		if next.HandIn != previous.HandIn {
			parts = append(parts, cmp.Or(*owner.HandIn, handInNowhere))
		}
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
	// Once per session is enough, or until it is summed up. A turn that was cut off
	// left no stamp, but the transcript has it.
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
