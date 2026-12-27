package hub

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// A receipt is public to the owner only. In particular, the grant, location,
// judge and execution fingerprints remain part of the internal record.
type continuationReceipt struct {
	ID         string           `json:"id"`
	Mission    domain.MissionID `json:"mission_id"`
	Thread     domain.ThreadID  `json:"thread_id"`
	Revision   int              `json:"revision"`
	Round      int              `json:"round"`
	Limit      int              `json:"limit"`
	Until      time.Time        `json:"until"`
	State      string           `json:"state"`
	Reason     string           `json:"reason,omitempty"`
	Historical bool             `json:"historical,omitempty"`
	CanStop    bool             `json:"can_stop,omitempty"`
	Evidence   []roundReceipt   `json:"evidence"`
}

type roundReceipt struct {
	decide.Facts
	Command    string           `json:"command_id"`
	Reply      domain.MessageID `json:"reply_id,omitempty"`
	Summary    string           `json:"summary,omitempty"`
	Decision   string           `json:"decision"`
	FailedTurn bool             `json:"failed_turn,omitempty"`
	Progress   bool             `json:"progress"`
}

// The execution instructions used by the next round are not an instruction
// the owner wrote. Do not return them, or a reply echoing their preamble.
func displayRounds(items []store.MissionMailboxItem, owner bool) ([]store.MissionMailboxItem, map[domain.MessageID]string) {
	prompts := map[domain.MessageID]string{}
	out := items[:0]
	for _, it := range items {
		if it.BoundedRound > 0 {
			if !owner {
				continue
			}
			first, _, _ := strings.Cut(it.Instruction, "\n")
			if it.ReplyID != "" && first != "" {
				prompts[it.ReplyID] = first
				if strings.Contains(it.Result, first) {
					it.Result = ""
				}
			}
			it.Instruction = say.T("第 %d 轮，接着核对原目标。", it.BoundedRound)
			if it.Error != "" {
				it.Error = say.T("这一轮没有正常结束，请核对。")
			}
		}
		out = append(out, it)
	}
	return out, prompts
}

func continuationForOwner(ctx context.Context, h *Hub, m domain.Mission, prompts map[domain.MessageID]string) *continuationReceipt {
	r := trialOf(ctx, h, m.ID)
	if r == nil {
		return nil
	}
	th, err := h.store.GetThread(ctx, r.Thread)
	if err != nil || th.MissionID != m.ID || !h.localProfileAllowed(ctx, th) {
		return nil
	}
	view := &continuationReceipt{ID: r.ID, Mission: m.ID, Thread: r.Thread, Revision: r.Revision, Round: r.Round, Limit: maxRounds, Until: r.Until, State: r.State, Reason: store.RedactAndBoundPreview(r.Reason, 320), Evidence: []roundReceipt{}}
	view.Historical = m.CurrentRevisionNo != r.Revision || m.Status != domain.MissionActive || spokeSince(ctx, h, coverageItem{Thread: r.Thread, After: r.After})
	view.CanStop = !view.Historical && r.active() && h.cfg.ContinueTrial != ""
	var ids []domain.MessageID
	for _, ev := range r.Evidence {
		if ev.Reply != "" {
			ids = append(ids, ev.Reply)
		}
	}
	// Only the final, visible assistant message can supply a short excerpt.
	// Never read command output, drafts, hidden reasoning or transcripts.
	words, _ := h.store.Words(ctx, ids, 600)
	for _, ev := range r.Evidence {
		part := roundReceipt{Facts: ev.Facts, Command: ev.Command, Decision: ev.Decision, FailedTurn: ev.FailedTurn, Progress: ev.Progress}
		if msg, ok := words[ev.Reply]; ok && msg.ThreadID == r.Thread && msg.SenderType == "assistant" && !msg.Recalled && !msg.Unfinished {
			if first := prompts[ev.Reply]; first == "" || !strings.Contains(msg.Content, first) {
				part.Reply = msg.ID
				part.Summary = conclusion(store.RedactAndBoundPreview(msg.Content, 1200))
			}
		}
		view.Evidence = append(view.Evidence, part)
	}
	return view
}

var stoppedFromMission = say.Later("已停止自动推进，不再安排下一轮。")

// Unlike the conversation-wide stop, a button left open on a mission must
// never cancel later work in the same conversation. Stop the exact grant
// by compare-and-swap and only interrupt its own current command.
func interruptContinuation(h *Hub, w http.ResponseWriter, req *http.Request, tid domain.ThreadID, id string) {
	if !h.ownerWorkspace(req) || !byHisHand(h, req) {
		http.Error(w, say.T("只有本人能选"), http.StatusForbidden)
		return
	}
	ctx := context.WithoutCancel(req.Context())
	for range 4 {
		th, err := h.store.GetThread(ctx, tid)
		if err != nil || th.MissionID == "" || !h.localProfileAllowed(ctx, th) {
			break
		}
		m, _, err := h.store.GetMission(ctx, th.MissionID)
		if err != nil || m.Status != domain.MissionActive || h.cfg.ContinueTrial == "" {
			break
		}
		r := trialOf(ctx, h, m.ID)
		if r == nil || r.ID != id || id == "" || r.Thread != tid || r.Revision != m.CurrentRevisionNo || spokeSince(ctx, h, coverageItem{Thread: tid, After: r.After}) {
			break
		}
		if r.State == trialStopped && say.Is(r.Reason, stoppedFromMission) {
			writeJSON(w, http.StatusOK, map[string]string{"message": r.Reason})
			return
		}
		if !r.active() {
			break
		}
		if !r.finish(ctx, h, trialStopped, say.T(stoppedFromMission)) {
			continue
		}
		turns, err := h.store.LiveTurns(ctx, tid)
		for _, d := range turns {
			if r.Step == "" && d.Item.ID == r.First || r.Step != "" && d.Item.MissionID == m.ID && d.Item.RequestID == r.Step && d.Item.BoundedRound == r.Round {
				_, err = stopTurn(ctx, h, d, "owner")
				break
			}
		}
		if err != nil {
			http.Error(w, say.T("已取消后续轮次，当前执行是否停止请到原对话核对。"), http.StatusBadGateway)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"message": r.Reason})
		return
	}
	http.Error(w, say.T("这次交代已经结束或有变化，请刷新后再看。"), http.StatusConflict)
}
