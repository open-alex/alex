package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/history"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// meetChoices is what the card offers. A device that cannot be looked at says why.
func meetChoices(ctx context.Context, h *Hub) ([]meetDevice, error) {
	nodes, err := h.store.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	out := []meetDevice{}
	for _, n := range nodes {
		d := meetDevice{ID: n.ID, Name: n.Name, State: "waiting"}
		switch {
		case !h.nodes.IsOnline(n.ID):
			d.State, d.Why = "away", say.T("不在线")
		case !h.nodes.oneTool(n.ID):
			d.State, d.Why = "old", say.T("这台设备版本旧，还不能收集")
		case len(readersOn(ctx, h, n)) == 0:
			d.State, d.Why = "failed", say.T("没有能用的执行器")
		}
		out = append(out, d)
	}
	return out, nil
}

// holdsToOne tells whether a program can be held to a single tool. The others
// would run the turn with everything they have.
func holdsToOne(kind domain.HarnessKind) bool {
	return kind == domain.HarnessCodex || kind == domain.HarnessCC || kind == domain.HarnessFake
}

// whoHolds finds an executor for a turn with a single tool, on the device where
// the conversation is if there is one. not is one that has just failed there.
func whoHolds(ctx context.Context, h *Hub, at domain.NodeID, not domain.HarnessKind) (on domain.Node, who domain.ModelCandidate, err error) {
	nodes, err := h.nodes.byLoad(ctx)
	if err != nil {
		return on, who, err
	}
	for _, n := range nodes {
		if !h.nodes.IsOnline(n.ID) || !h.nodes.oneTool(n.ID) || on.ID != "" && n.ID != at {
			continue
		}
		for _, c := range readersOn(ctx, h, n) {
			if n.ID != at || c.Harness != not {
				on, who = n, c
				break
			}
		}
	}
	if on.ID == "" {
		return on, who, say.Errorf("没有能用的执行器")
	}
	return on, who, nil
}

// readersOn lists who can read on a device: the models the owner prefers first,
// and only programs that can be held to a single tool.
func readersOn(ctx context.Context, h *Hub, n domain.Node) (out []domain.ModelCandidate) {
	available, err := h.nodes.availability(ctx)
	if err != nil {
		return nil
	}
	var list []domain.ModelCandidate
	for _, tier := range h.GetModelTiers(ctx) {
		if tier.IsDefault {
			list = append(list, tier.Candidates...)
		}
	}
	for _, kind := range []domain.HarnessKind{domain.HarnessCodex, domain.HarnessCC, domain.HarnessFake} {
		list = append(list, domain.ModelCandidate{Harness: kind})
	}
	for _, c := range list {
		if holdsToOne(c.Harness) && IsHarnessReady(n, c.Harness) && available.allows(n, c) && !slices.ContainsFunc(out, func(o domain.ModelCandidate) bool { return o.Harness == c.Harness }) {
			c.Model = nameOn(n, c.Harness, c.Model)
			out = append(out, c)
		}
	}
	return out
}

func allowReading(ctx context.Context, h *Hub, m *meeting, q meetRequest) error {
	if h.now().After(m.Until) {
		return errMeetMoved
	}
	choices, err := meetChoices(ctx, h)
	if err != nil {
		return err
	}
	if q.Days < 1 || q.Days > 365 {
		return say.Errorf("请选一段时间，最多一年")
	}
	// Those he could not pick are named, so that nobody thinks they were read.
	m.Devices = slices.DeleteFunc(choices, func(d meetDevice) bool { return d.open() && !slices.Contains(q.Devices, d.ID) })
	if !slices.ContainsFunc(m.Devices, meetDevice.open) {
		return say.Errorf("请至少选一台在线的设备")
	}
	m.State, m.Days, m.Until = meetReading, q.Days, h.now().Add(readersHave)
	return nil
}

// An earlier timer may be racing a fresh request, even in the same
// conversation. Report an expiry only for the card that timed out.
func expireMeeting(ctx context.Context, h *Hub, snapshot meeting) {
	defer meetTurn(h, "record")()
	before, err := h.store.GetSystemState(ctx, meetKey)
	if err != nil {
		return
	}
	var m meeting
	if json.Unmarshal([]byte(before), &m) != nil || m.State != meetAsking || m.Thread != snapshot.Thread ||
		!m.Until.Equal(snapshot.Until) || !h.now().After(m.Until) {
		return
	}
	th, err := h.store.GetThread(ctx, m.Thread)
	if err != nil {
		return
	}
	m.State, m.Until = meetTalking, time.Time{}
	after, err := json.Marshal(m)
	if err != nil {
		return
	}
	changed, err := h.store.SwapStateWithNotice(context.WithoutCancel(ctx), meetKey, before, string(after), domain.Message{
		ChatID: th.ChatID, ThreadID: th.ID, SenderType: "system", SenderID: receiptSender, Direction: "internal",
		Content: say.T("看以前对话的卡片放了一天没有点，已经收起，什么都没有看。想看的时候再点「看看以前的对话」。"),
	})
	if err != nil {
		deviceLog.Printf("the expired meeting card of %s was not closed: %v", th.ID, err)
		return
	}
	if changed {
		h.bus.Publish("meet.updated", map[string]any{"thread_id": th.ID})
		h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	}
}

// meetGoesOn takes the next step that is up to Alex. Everything it goes by is on
// record, so it may be called at any time and after a restart.
func meetGoesOn(ctx context.Context, h *Hub) {
	defer meetTurn(h, "steps")()
	m, err := meetingNow(ctx, h)
	if err != nil || !m.going() {
		return
	}
	switch {
	case m.State == meetAsking && h.now().After(m.Until): // no answer is no consent
		expireMeeting(ctx, h, m)
	case m.State == meetReading:
		for _, d := range m.Devices {
			if d.open() {
				lookAt(ctx, h, m, d)
			}
		}
	case m.State == meetWriting && m.Note == "" && h.AtRest(ctx, m.Thread): // the turn is over and there is no draft
		_, _ = changeMeeting(ctx, h, func(m *meeting) error {
			if m.State == meetWriting {
				m.State = meetStuck // whether to ask again is up to him
			}
			return nil
		})
	}
	if m, err = meetingNow(ctx, h); err != nil || m.Note == "" || !h.AtRest(ctx, m.Thread) {
		return
	}
	err = passOn(ctx, h, m)
	_, _ = changeMeeting(ctx, h, func(now *meeting) error {
		if now.Note = ""; err != nil && now.State == meetWriting {
			now.State = meetStuck
		}
		return nil
	})
}

// changeDevice records how a device stands. Once all are through, the draft is next.
func changeDevice(ctx context.Context, h *Hub, id domain.NodeID, change func(*meetDevice)) {
	_, _ = changeMeeting(ctx, h, func(m *meeting) error {
		i := slices.IndexFunc(m.Devices, func(d meetDevice) bool { return d.ID == id })
		if m.State != meetReading || i < 0 {
			return errMeetMoved
		}
		change(&m.Devices[i])
		if !slices.ContainsFunc(m.Devices, meetDevice.open) {
			m.State, m.Note = meetWriting, "write"
		}
		return nil
	})
}

// lookAt starts the conversation on a device, or sees what became of it.
func lookAt(ctx context.Context, h *Hub, m meeting, d meetDevice) {
	end := func(state, why string) {
		changeDevice(ctx, h, d.ID, func(d *meetDevice) { d.State, d.Why = state, why })
	}
	late := !h.now().Before(m.Until)
	switch {
	case d.State == "waiting" && late:
		end("late", say.T("没等到它"))
	case d.State == "waiting":
		startReading(ctx, h, m, d)
	case !h.AtRest(ctx, d.Thread):
		if late {
			// First the reason: whoever sees the turn stopped takes it for the owner's doing.
			end("late", say.T("到时间还没看完"))
			_, _ = h.InterruptThread(ctx, d.Thread, "meeting goes on")
		}
	default:
		sess, err := h.store.GetLatestSessionByThread(ctx, d.Thread)
		msgs, _ := h.store.ListMessages(ctx, d.Thread, 20)
		var last, trouble string
		for _, msg := range msgs {
			if msg.SessionID == sess.ID && msg.SenderType == "assistant" {
				last = msg.Content
			} else if msg.SessionID == sess.ID && msg.SenderType == "system" {
				trouble = msg.Content
			}
		}
		switch {
		case err == nil && sess.Status == domain.SessionCompleted && strings.TrimSpace(last) != "":
			changeDevice(ctx, h, d.ID, func(d *meetDevice) { d.State, d.Why, d.Report = "done", "", cutRunes(last, 16000) })
		case err == nil && sess.Status == domain.SessionInterrupted:
			end("stopped", say.T("你停掉了"))
		default:
			why, _, _ := stopWords(string(sess.Status), trouble)
			changeDevice(ctx, h, d.ID, func(d *meetDevice) { d.State, d.Why = "waiting", why }) // the next program may do it
			startReading(ctx, h, m, d)
		}
	}
}

func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func historyThread(id domain.ThreadID) string { return "history-thread:" + string(id) }

func startReading(ctx context.Context, h *Hub, m meeting, d meetDevice) {
	fail := func(state, why string) {
		changeDevice(ctx, h, d.ID, func(d *meetDevice) { d.State, d.Why = state, cmp.Or(why, d.Why, say.T("没有能用的执行器")) })
	}
	n, err := h.store.GetNode(ctx, d.ID)
	if err != nil || !h.nodes.IsOnline(d.ID) {
		fail("away", say.T("不在线"))
		return
	}
	// The record comes first: the program may ask for the history right away.
	if d.Thread == "" {
		th, err := openConversation(ctx, h, "trigger", say.T("看看「%s」上的历史对话", d.Name), store.Origin{By: store.ByOwner.By, From: m.Thread})
		if err == nil {
			err = h.store.SetSystemState(ctx, historyThread(th.ID), "1")
		}
		if err == nil { // it reads and never does more, whoever says something there
			err = h.store.SetSystemState(ctx, tierKey(th.ID), string(domain.PermPlan))
		}
		if err != nil {
			fail("failed", err.Error())
			return
		}
		d.Thread = th.ID
	}
	for _, c := range readersOn(ctx, h, n) {
		if slices.Contains(d.Tried, c.Harness) {
			continue
		}
		d.Tried = append(d.Tried, c.Harness)
		changeDevice(ctx, h, d.ID, func(now *meetDevice) { now.State, now.Thread, now.Tried = "reading", d.Thread, d.Tried })
		notice := say.T("看看最近 %d 天你在这台设备上对编程工具说过的话。只看，不改任何东西，也不联网。看完写一份小结交给主助理。", m.Days)
		_, err := h.Send(ctx, SendRequest{by: speaker{Name: itself}, placed: true, ThreadID: d.Thread, Channel: "trigger", NodeName: string(d.ID), Harness: c.Harness, Model: c.Model, Effort: c.Effort,
			PermissionMode: domain.PermPlan, Prompt: notice, controlNotice: notice, modelPrompt: fmt.Sprintf(readingWords, m.Days, facets(false)), onlyTool: protocol.HistoryTool})
		if err == nil {
			return
		}
		d.Why = err.Error()
	}
	fail("failed", d.Why)
}

// readersLimit holds a conversation that was begun to read the history to that,
// also when the owner says something in it later.
func readersLimit(ctx context.Context, h *Hub, p protocol.DispatchCommandParams) (string, int) {
	if v, _ := h.store.GetSystemState(ctx, historyThread(p.ThreadID)); v == "" {
		return p.OnlyTool, 0
	}
	m, _ := meetingNow(ctx, h)
	if slices.ContainsFunc(m.Devices, func(d meetDevice) bool { return d.Thread == p.ThreadID }) {
		return protocol.HistoryTool, max(1, m.Days)
	}
	return protocol.HistoryTool, 1
}

// singleTool is what a turn is held to that goes on once its device is back.
func singleTool(ctx context.Context, h *Hub, tid domain.ThreadID, sid domain.SessionID) string {
	h.mu.Lock()
	only := h.turnPrompt[sid].onlyTool
	h.mu.Unlock()
	if m, _ := meetingNow(ctx, h); only == "" && m.Thread == tid && m.State == meetWriting && m.Note == "" {
		only = protocol.MeetTool // the Hub started again as well
	}
	return only
}

// historyAsked is called by the device before it hands out a page. It says
// whether the owner still agrees, and takes down how much there was.
func historyAsked(ctx context.Context, h *Hub, th domain.Thread, raw json.RawMessage) (any, error) {
	var seen history.Seen
	if err := json.Unmarshal(raw, &seen); err != nil {
		return nil, err
	}
	_, err := changeMeeting(ctx, h, func(m *meeting) error {
		i := slices.IndexFunc(m.Devices, func(d meetDevice) bool { return d.Thread == th.ID && d.State == "reading" })
		if m.State != meetReading || i < 0 || h.now().After(m.Until) {
			return say.Errorf("看历史对话的时间已经过了，不能再看")
		}
		m.Devices[i].Seen = &seen
		return nil
	})
	return "ok", err
}

// watchMeeting looks after what a finished turn does not tell: time that ran out
// and a restart.
func watchMeeting(ctx context.Context, h *Hub) {
	if m, err := meetingNow(ctx, h); err == nil && m.going() {
		meetGoesOn(ctx, h)
	}
}

// ofMeeting tells whether nothing but getting to know the owner is open in a
// conversation. How that goes on is up to him, on its card. What he asked for in
// between is work like any other.
func ofMeeting(ctx context.Context, h *Hub, it ProgressItem) (bool, error) {
	if it.Mission != "" || it.Thread == "" {
		return false, nil
	}
	if v, err := h.store.GetSystemState(ctx, historyThread(it.Thread)); v != "" || err != nil && !errors.Is(err, sql.ErrNoRows) {
		return v != "", err
	}
	m, err := meetingNow(ctx, h)
	if err != nil || m.Thread != it.Thread || m.under() {
		return m.Thread == it.Thread, err
	}
	last, _, err := h.store.LastTurn(ctx, it.Thread)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	by, err := h.store.SaidBy(ctx, last.Item.InputID)
	return by == itself, err
}
