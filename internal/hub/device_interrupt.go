package hub

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// interruption is what an upgrade or a restart of a device that is at work would cut off. The owner
// sees it before he agrees, and it is looked at anew before the program is replaced.
type interruption struct {
	Offer  bool      `json:"offer"`         // he can have it now
	Old    bool      `json:"old,omitempty"` // the program there only knows how to be replaced while idle
	Turns  []cutTurn `json:"turns"`
	Queued int       `json:"queued"` // these wait, and begin afterwards
}

type cutTurn struct {
	ID     string          `json:"id"` // of the instruction, or of the session if Alex has none for it
	Thread domain.ThreadID `json:"thread_id,omitempty"`
	Title  string          `json:"title"`
	Steps  []string        `json:"steps,omitempty"` // begun, and without an end so far
	GoesOn bool            `json:"goes_on"`
	Why    string          `json:"why,omitempty"`    // it does not go on by itself
	Asks   string          `json:"asks,omitempty"`   // it waits for his approval, and will ask for it again
	Blocks string          `json:"blocks,omitempty"` // neither an upgrade nor a restart before that is settled
}

func (i interruption) blocked() bool {
	return slices.ContainsFunc(i.Turns, func(t cutTurn) bool { return t.Blocks != "" })
}

// agreedTo tells whether he was shown all of this. agreed has the turns he saw, and
// whether they were to go on by themselves.
func (i interruption) agreedTo(agreed map[string]bool) bool {
	return agreed != nil && !i.blocked() && !slices.ContainsFunc(i.Turns, func(t cutTurn) bool {
		goesOn, shown := agreed[t.ID]
		return !shown || goesOn && !t.GoesOn
	})
}

// interrupts lists what runs on a device. reported is what the device itself says.
func interrupts(ctx context.Context, h *Hub, node domain.NodeID, reported []domain.SessionID) (out interruption, err error) {
	out.Turns = []cutTurn{}
	live, err := h.store.LiveTurns(ctx, "")
	if err != nil {
		return out, err
	}
	open, err := h.store.OpenDeliveries(ctx) // with all that decides whether they go on
	if err != nil {
		return out, err
	}
	choices, err := h.store.OpenChoices(ctx, "")
	if err != nil {
		return out, err
	}
	known := map[domain.SessionID]bool{}
	for _, l := range live {
		if l.Item.NodeID != node {
			continue
		}
		if l.State == "queued" {
			out.Queued++
			continue
		}
		known[l.Item.SessionID] = true
		i := slices.IndexFunc(open, func(d store.Delivery) bool { return d.Item.ID == l.Item.ID })
		if i < 0 {
			continue // it has just ended
		}
		turn, err := cutBy(ctx, h, open[i], choices)
		if err != nil {
			return out, err
		}
		out.Turns = append(out.Turns, turn)
	}
	// What only one side knows of is about to begin, or was given up and still runs.
	holds := h.slots.holds(node)
	for _, sid := range append(slices.Clone(holds), reported...) {
		if known[sid] {
			continue
		}
		known[sid] = true
		turn := cutTurn{ID: string(sid), Why: say.T("刚要开始，或者总台已经不再等它，重启后不会自己接着做")}
		if sess, err := h.store.GetSession(ctx, sid); err == nil {
			ended := sess.Status == domain.SessionCompleted || sess.Status == domain.SessionFailed || sess.Status == domain.SessionInterrupted
			if ended && !slices.Contains(holds, sid) {
				continue // over since the device last told what it runs
			}
			turn.Thread = sess.ThreadID
			if th, err := h.store.GetThread(ctx, sess.ThreadID); err == nil {
				turn.Title = th.Title
			}
		}
		out.Turns = append(out.Turns, turn)
	}
	return out, nil
}

func cutBy(ctx context.Context, h *Hub, d store.Delivery, choices []store.Choice) (turn cutTurn, err error) {
	th, err := h.store.GetThread(ctx, d.Item.ThreadID)
	if err != nil {
		return turn, err
	}
	sess, err := h.store.GetSession(ctx, d.Item.SessionID)
	if err != nil {
		return turn, err
	}
	turn = cutTurn{ID: d.Item.ID, Thread: th.ID, Title: th.Title}
	steps, err := h.store.OpenToolRuns(ctx, sess.ID)
	if err != nil {
		return turn, err
	}
	for _, s := range steps {
		if s.Kind != "thinking" && len(turn.Steps) < 3 {
			turn.Steps = append(turn.Steps, shorten(strings.Join(strings.Fields(stepName(s)), " "), 160))
		}
	}
	if turn.Why, err = staysCutOff(ctx, h, d, th, sess); err != nil {
		return turn, err
	}
	turn.GoesOn = turn.Why == ""
	// The one who goes on is told to finish the work. A question to him must not get lost in that.
	if slices.ContainsFunc(choices, func(c store.Choice) bool {
		return c.Session == sess.ID && (c.Turn == d.Item.ID || c.Message == d.Item.InputID)
	}) {
		turn.Blocks = say.T("正在问你一件事，这一轮还没收尾。等它停下来，或者先答了再来")
	}
	asked, err := h.store.SessionApprovals(ctx, sess.ID)
	if err != nil {
		return turn, err
	}
	for _, a := range asked {
		if a.Status != domain.ApprovalPending || isToolAsk(a.ID) || !turn.GoesOn {
			continue // Alex keeps its own, and one that does not go on does nothing
		}
		a.Payload = protocol.MaskApproval(a.Payload)
		step := stepInWords(a)
		// Only this tier has the device ask him every time. In any other the executor
		// may decide otherwise when it gets there again.
		if domain.NormalizePermissionMode(sess.PermissionMode) != domain.PermDefault {
			turn.Blocks = say.T("正在等你批准「%s」。这一轮不是「询问」档，重启后执行器可能不再问你就放行，先批准或拒绝再来", step)
			break
		}
		turn.Asks = step
	}
	return turn, nil
}

// staysCutOff says why a turn would not go on by itself, or nothing if it would.
func staysCutOff(ctx context.Context, h *Hub, d store.Delivery, th domain.Thread, sess domain.Session) (string, error) {
	switch err := stoppedBefore(ctx, h, sess.ID); {
	case errors.Is(err, store.ErrStopped):
		return say.T("你已经叫停"), nil
	case err != nil:
		return "", err
	}
	would, spoken, err := h.store.WouldContinue(ctx, d)
	if err != nil {
		return "", err
	}
	_, _, why := afterRestart(ctx, h, d, th, sess)
	if would && why == "" {
		return "", nil
	}
	paused, _ := h.IsBudgetPaused(ctx)
	switch {
	case d.Item.BoundedRound != 0 || trialTurn(ctx, h, th.MissionID, d.Item.ID):
		return say.T("是试用或限定轮次"), nil
	case paused:
		return say.T("预算暂停中"), nil
	case sess.Status == domain.SessionPausedQuota:
		return say.T("额度用完，正停着"), nil
	case !d.Reversible || sess.CLISessionRef == "":
		return say.T("还没真正开始，或者接不回原来的会话"), nil
	case spoken || why == orphanSpoken:
		return say.T("你后来又说了新的，会按新的来"), nil
	case why == orphanStuck:
		return say.T("已经自动接着做过几次，都没有进展"), nil
	case why == orphanChanged:
		return say.T("你的全局指令、角色、技能或外部服务和它开始时对不上了"), nil
	case why == orphanCopy:
		return say.T("正在换到单独的副本"), nil
	case !d.Item.Free:
		return say.T("限定了目录，而且已经改过东西或申请过批准"), nil
	}
	return say.T("没法确认能安全地接着做"), nil
}
