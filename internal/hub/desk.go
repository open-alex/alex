package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// The owner's conversations take turns at the front desk. It handles home page messages
// that have neither an explicit destination nor a confident continuation. It hands work out
// to conversations of their own and hears how that went. Whatever reaches it lies in an inbox until it is settled,
// see store.DeskEvent, and goes to the model as any other words do: a turn is told at its
// start what is open, and is woken for it if nobody says anything.

const (
	deskKey     = "front-desk"
	deskNoteKey = "front-desk-note"
	deskWake    = "desk-wake:" // how the numbers of what Alex says there by itself begin

	deskShown = 6                // events a turn is told of in full
	deskLong  = 10 * time.Second // how long something waits at most for what comes with it
)

// deskPause is how close together things have to come to go into one turn.
var deskPause = 2 * time.Second

type frontDesk struct {
	On     bool            `json:"on"`
	Thread domain.ThreadID `json:"thread_id,omitempty"`
}

func readDesk(ctx context.Context, h *Hub) (d frontDesk) {
	if raw, err := h.store.GetSystemState(ctx, deskKey); err != nil || json.Unmarshal([]byte(raw), &d) != nil {
		return frontDesk{}
	}
	return d
}

// isDesk tells whether a conversation is the front desk and that is in use.
func isDesk(ctx context.Context, h *Hub, tid domain.ThreadID) bool {
	d := readDesk(ctx, h)
	return d.On && tid != "" && d.Thread == tid
}

func switchDesk(ctx context.Context, h *Hub, on bool) error {
	defer meetTurn(h, deskKey)()
	d := readDesk(ctx, h)
	d.On = on
	return writeDesk(ctx, h, d)
}

func writeDesk(ctx context.Context, h *Hub, d frontDesk) error {
	raw, _ := json.Marshal(d)
	return h.store.SetSystemState(ctx, deskKey, string(raw))
}

// deskThread is the conversation, begun if there is none or he has put it away. The inbox
// does not belong to it, so nothing in there is lost with the old one.
func deskThread(ctx context.Context, h *Hub) (domain.ThreadID, error) {
	defer meetTurn(h, deskKey)()
	d := readDesk(ctx, h)
	if d.Thread != "" {
		_, err := h.store.GetThread(ctx, d.Thread)
		away, e := h.store.Archived(ctx, d.Thread)
		if e != nil || err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", cmp.Or(err, e)
		}
		if err == nil && !away {
			return d.Thread, nil
		}
		if err == nil {
			if err := leftSeat(ctx, h, d.Thread); err != nil {
				return "", err
			}
		}
	}
	th, err := openConversation(ctx, h, "web", say.T("总台"), store.ByOwner)
	if err != nil {
		return "", err
	}
	// He gives no single sentence there a tier, so the first one has to find his own.
	if err = h.store.SetSystemState(ctx, tierKey(th.ID), string(h.defaultTier(ctx))); err != nil {
		return "", err
	}
	d.Thread = th.ID
	if err := writeDesk(ctx, h, d); err != nil {
		return "", err
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	return th.ID, nil
}

// deskDevices are those online whose program can give a turn the tools of the desk.
func deskDevices(ctx context.Context, h *Hub) (ids []domain.NodeID) {
	nodes, _ := h.store.ListNodes(ctx)
	for _, n := range nodes {
		if h.nodes.IsOnline(n.ID) && h.nodes.hasDesk(n.ID) {
			ids = append(ids, n.ID)
		}
	}
	return ids
}

// deskFor tells whether a sentence that points nowhere goes to the desk. Without a device
// that can take it there it goes where it went before there was one.
func deskFor(ctx context.Context, h *Hub, req SendRequest) (domain.ThreadID, bool) {
	if !readDesk(ctx, h).On || req.ownerBinding != webOwner || cmp.Or(req.Channel, "web") != "web" || req.feishuRoute != nil || !ownWords(ctx, h, req) ||
		req.quoted != nil || len(req.Mentions) > 0 || req.Recognition != nil || req.MissionID != "" || req.AgentName != "" || req.PersonaName != "" {
		return "", false
	}
	on := deskDevices(ctx, h)
	if len(on) == 0 {
		return "", false
	}
	tid, err := deskThread(ctx, h)
	if err != nil {
		return "", false
	}
	last, err := h.store.GetLatestSessionByThread(ctx, tid)
	if err == nil && seatTaken(ctx, h, req, tid, last) {
		if leaveSeat(ctx, h, tid) != nil {
			return "", false
		}
		if tid, err = deskThread(ctx, h); err != nil {
			return "", false
		}
		_, err = h.store.GetLatestSessionByThread(ctx, tid)
	}
	if errors.Is(err, sql.ErrNoRows) {
		first := SendRequest{ThreadID: tid, Tier: req.Tier, Harness: req.Harness, ownerBinding: req.ownerBinding, by: req.by}
		return tid, deskRuns(ctx, h, &first, on)
	}
	return tid, err == nil
}

// The desk has its own optional tier. The owner's per-message choices
// still travel with the work it hands out.
func deskRuns(ctx context.Context, h *Hub, req *SendRequest, on []domain.NodeID) bool {
	tier := cmp.Or(sharedModels(h.GetModelTiers(ctx)).DeskTier, "default")
	if _, _, _, err := h.resolveTierCandidate(ctx, tier, "", "", nil, domain.Session{PermissionMode: tierOf(ctx, h, *req)}, anyOf(on)); err != nil {
		return false
	}
	req.Tier, req.Harness, req.Nodes = tier, "", on
	return true
}

// toDesk shares one classification budget between stopping, continuing a
// conversation and handing the whole sentence to the desk.
func toDesk(ctx context.Context, h *Hub, req SendRequest, log store.Route, places []place, tid domain.ThreadID) (SendResult, error) {
	for i := range places { // one that has just left the seat has a name of its own now
		if places[i].ID != tid && places[i].Title == say.T("总台") {
			if th, err := h.store.GetThread(ctx, places[i].ID); err == nil {
				places[i].Thread = th
			}
		}
	}
	log.Classification = &store.Classification{}
	target, before, same := inBreath(ctx, h, req, places)
	verb, v := "", before
	if same {
		*log.Classification = store.Classification{Asked: true, Reason: "direct", Model: v.by.label(), Choice: decide.Say, Sure: v.Sure}
		if verb = decide.Say; isDesk(ctx, h, target.ID) {
			target, verb, log.Classification.Reason = place{}, "", "desk"
		}
	} else {
		target, verb, v = deskShortcut(ctx, h, req, places, log.Classification)
		v.took += before.took
	}
	log.Skipped, log.MS = v.skipped, v.took.Milliseconds()
	if verb != "" {
		log.By, log.Choice, log.Sure = v.by.label(), verb, v.Sure
		if target.ID != "" {
			log.Choice += "_" + string(target.ID)
			if !slices.ContainsFunc(places, func(p place) bool { return p.ID == target.ID }) {
				places = append(places, target)
			}
		}
		res, err := carryOut(ctx, h, req, log, places, say.T("按意思判断"))
		if err == nil && verb == decide.Say && res.ThreadID == target.ID {
			_, _, _ = h.store.AddDeskEvent(ctx, store.DeskEvent{Key: "routed:" + log.Message, Kind: store.DeskRouted,
				Thread: target.ID, Title: feishu.CleanThreadTitle(target.Title), Text: shorten(req.Prompt, 600), At: log.At})
		}
		return res, err
	}
	if err := ctx.Err(); err != nil {
		return SendResult{}, err
	}
	picks, _ := json.Marshal(SendRequest{NodeName: req.NodeName, Harness: req.Harness, Model: req.Model, Effort: req.Effort, Tier: req.Tier, CWD: req.CWD,
		ProjectID: req.ProjectID, FiledIn: req.FiledIn, Isolation: req.Isolation, ScopeRoots: req.ScopeRoots, Repository: req.Repository, Nodes: req.Nodes, PermissionMode: req.PermissionMode, WriteIntent: req.WriteIntent, Labels: req.Labels})
	req.picks = string(picks)
	// They are for the work and not for who hands it out.
	req.NodeName, req.Model, req.Effort, req.CWD, req.ProjectID, req.WriteIntent, req.Labels = "", "", "", "", "", false, nil
	req.FiledIn, req.Repository, req.ScopeRoots = "", nil, nil
	if _, err := h.store.GetLatestSessionByThread(ctx, tid); err == nil {
		req.Tier, req.Harness = "", ""
	}
	log.By, log.Choice, log.Sure = byRule, decide.Say+"_"+string(tid), 0
	return carryOut(ctx, h, req, log, places, say.T("交给总台"))
}

func deskShortcut(ctx context.Context, h *Hub, req SendRequest, places []place, record *store.Classification) (place, string, verdict) {
	c := readClassifier(ctx, h)
	switch {
	case !c.On:
		record.Reason = "off"
	case len(c.Candidates) == 0:
		record.Reason = "empty"
	case len(req.AssetIDs) > 0:
		record.Reason = "attachments"
	case h.classifier.rests(placeKey, h.now()):
		record.Reason = "cooldown"
	}
	if record.Reason != "" {
		return place{}, "", verdict{}
	}
	defer during(ctx, tookJudge)()
	within, cancel := context.WithTimeout(ctx, placePatience)
	defer cancel()
	near := nearest(slices.DeleteFunc(slices.Clone(places), func(p place) bool { return p.shared || p.aside && !p.running }), 8)
	// Preserve the old stop path's preference for a tested endpoint when
	// something is running. Other candidates may only continue a conversation.
	if slices.ContainsFunc(near, func(p place) bool { return p.running }) {
		eligible := func(c ClassifierCandidate) bool { return c.Endpoint != "" && c.mayStop() }
		slices.SortStableFunc(c.Candidates, func(a, b ClassifierCandidate) int {
			if eligible(a) == eligible(b) {
				return 0
			}
			if eligible(a) {
				return -1
			}
			return 1
		})
	}
	said, just := talks(within, h, near)
	words := bothEnds(req.Prompt, 200)
	q := decide.DeskRoute(said, just, words)
	q.Also = append(q.Also, decide.SeenThrough(words))
	cuts := decide.Boundaries(req.Prompt)
	if len(cuts) > 0 {
		q.Also = append(q.Also, decide.Divide(q, req.Prompt, cuts))
	}
	var older []place
	var earlier []decide.Talk
	if len(places) > len(near) {
		older = earlierPlaces(within, h, req, words, near)
		if len(older) > 0 {
			earlier, _ = talks(within, h, older)
			q.Also = append(q.Also, decide.Earlier(earlier, words))
		}
	}
	v, err := choose(within, h, c, q)
	if h.classifier.tooLate(within.Err() != nil && ctx.Err() == nil) {
		h.classifier.rest(placeKey, h.now())
	}
	record.Asked = v.attempted
	if err != nil || within.Err() != nil {
		switch {
		case within.Err() != nil:
			record.Reason = "timeout"
		case !v.attempted:
			record.Reason = "cooldown"
		default:
			record.Reason = "error"
		}
		return place{}, "", v
	}
	verb, talk := decide.Target(v.Choice)
	k := slices.IndexFunc(said, func(t decide.Talk) bool { return t.ID == talk })
	record.Model, record.Choice, record.Sure = v.by.label(), verb, v.Sure
	record.Reason = "desk"
	if !decide.Settled(v.Answer, k >= 0 && near[k].running) {
		record.Reason = "unsure"
	}
	if verb == decide.Stop || verb == decide.StopAll {
		if v.by.Endpoint != "" && v.by.mayStop() && decide.Settled(v.Answer, true) {
			if verb == decide.StopAll {
				record.Reason = "direct"
				return place{}, verb, v
			}
			if k >= 0 && near[k].running {
				record.Reason = "direct"
				return near[k], verb, v
			}
		}
		return place{}, "", v
	}
	if len(decide.Parts(req.Prompt, cuts, v.Also[decide.Split])) > 0 {
		record.Reason = "split"
		return place{}, "", v
	}
	// A goal is mostly a matter of its own, and two of them begin with the same words. So
	// the desk reads it, and passes it on if it is about what another conversation has.
	if decide.Through(v.Also["through"]) {
		record.Reason = "desk"
		return place{}, "", v
	}
	settled := decide.Settled(v.Answer, k >= 0 && near[k].running)
	var target place
	if verb == decide.Say && k >= 0 && settled {
		target = near[k]
	} else if verb == decide.New && !decide.SaysNew(v.Answer) || verb == decide.Chat || verb == decide.Which || verb == decide.Say && !settled {
		old := v.Also["earlier"]
		action, id := decide.Target(old.Choice)
		i := slices.IndexFunc(earlier, func(t decide.Talk) bool { return t.ID == id })
		if action == decide.Say && i >= 0 && old.Sure >= decide.SureEnough {
			target, v.Answer = older[i], old
			record.Choice, record.Sure = action, old.Sure
		}
	}
	if target.ID != "" && !target.aside && !isDesk(ctx, h, target.ID) {
		if away, err := h.store.Archived(ctx, target.ID); err == nil && !away {
			record.Reason = "direct"
			return target, decide.Say, v
		}
	}
	return place{}, "", v
}

// atDesk writes down what is said there before anybody hears it. took has to hear how
// that went. done means that it has been dealt with already.
func atDesk(ctx context.Context, h *Hub, req *SendRequest) (took func(SendResult, error), done bool, err error) {
	took = func(SendResult, error) {}
	if !isDesk(ctx, h, req.ThreadID) {
		return took, false, nil
	}
	if byOthers(ctx, h, *req) {
		return took, false, feishu.RefusalError(say.T("总台只听本人的。要说的事请新开一条对话"))
	}
	if _, err := h.store.GetLatestSessionByThread(ctx, req.ThreadID); errors.Is(err, sql.ErrNoRows) {
		// A manual selection in the main conversation applies to the desk
		// itself. Automatic intake keeps its picks for delegated work.
		if req.picks == "" && (req.Harness != "" || req.Model != "" || req.Tier != "") {
			req.Nodes = deskDevices(ctx, h)
		} else {
			deskRuns(ctx, h, req, deskDevices(ctx, h))
		}
	}
	if !ownWords(ctx, h, *req) {
		return took, false, nil // written down when its turn begins, see deskTurn
	}
	req.ExternalMsgID = cmp.Or(req.ExternalMsgID, domain.NewID("said"))
	e, fresh, err := h.store.AddDeskEvent(ctx, store.DeskEvent{Key: store.DeskSaidKey(req.ExternalMsgID), Kind: store.DeskSaid, Text: req.Prompt, Urgent: req.Urgent, Picks: withFiles(req.picks, req.AssetIDs), At: h.now()})
	if err != nil {
		return took, false, err
	}
	if !fresh && e.Began { // the desk was told of it while his page did not hear back
		return took, true, nil
	}
	return func(_ SendResult, err error) {
		if err != nil {
			_ = h.store.ForgetDeskEvent(context.WithoutCancel(ctx), e.ID)
		}
	}, false, nil
}

func withFiles(picks string, files []string) string {
	var p SendRequest
	_ = json.Unmarshal([]byte(picks), &p)
	p.AssetIDs = files
	raw, _ := json.Marshal(p)
	return string(raw)
}

// pastDesk notes that he began a conversation himself, which the desk is to know of.
func pastDesk(ctx context.Context, h *Hub, req SendRequest, res SendResult) {
	if !req.ForceNewSession || res.ThreadID == "" || req.feishuRoute != nil || !ownWords(ctx, h, req) || !readDesk(ctx, h).On {
		return
	}
	_, _, _ = h.store.AddDeskEvent(ctx, store.DeskEvent{Key: "began:" + string(res.ThreadID), Kind: store.DeskBegan, Thread: res.ThreadID, Title: titleFrom(req.Prompt), Text: shorten(req.Prompt, 600), At: h.now()})
}

// deskOpen lists what a turn is to hear of. Words that still wait on the page go out by
// themselves or when he says so, and what he took back needs nothing any more.
func deskOpen(ctx context.Context, h *Hub) ([]store.DeskEvent, error) {
	list, err := h.store.DeskEvents(ctx, store.DeskOpen)
	return slices.DeleteFunc(list, func(e store.DeskEvent) bool {
		number, said := strings.CutPrefix(e.Key, store.DeskSaidKey(""))
		if !said {
			return false
		}
		gone := e.Input != "" && isRecalled(ctx, h, e.Input)
		if f, err := h.store.FollowupBy(ctx, "", number); err == nil && !gone {
			if gone = f.Status == store.FollowupDropped || f.Status == store.FollowupApart; !gone {
				return f.Status != store.FollowupSent
			}
		}
		if gone {
			_, _ = h.store.SettleDeskEvent(ctx, e.ID, store.DeskDismissed, say.T("本人撤回了，或者挪到别的对话去了"))
		}
		return gone || e.Input == "" && !e.Began
	}), err
}

// deskTurn tells a turn that is about to leave for its device what is open, and keeps
// that it did. Whatever begins a turn there is in the inbox by then.
func deskTurn(ctx context.Context, h *Hub, node domain.NodeID, p *protocol.DispatchCommandParams) {
	if p.OnlyTool != "" {
		return
	}
	if !isDesk(ctx, h, p.ThreadID) {
		p.Desk = satThere(ctx, h, p.ThreadID) && h.nodes.hasDesk(node) // its tools stay as they were
		return
	}
	defer meetTurn(h, "desk-turn")()
	p.Desk = h.nodes.hasDesk(node)
	if err := h.store.KeepDeskEvents(ctx, p.CommandID); err != nil {
		deviceLog.Printf("front desk: %v", err)
	}
	deskTurnsOver(ctx, h, p.ThreadID)
	with := deskWords(ctx, h, *p)
	if len(with) != 0 {
		if entry, _ := h.store.OwnerWord(ctx, with[0]); entry != "" {
			watchSeat(ctx, h, p.ThreadID, p.SessionID, p.CommandID)
		}
	}
	open, err := deskOpen(ctx, h)
	if err != nil {
		return
	}
	open = slices.DeleteFunc(open, inOtherHands(p.CommandID))
	ids := func(list []store.DeskEvent) (ids []string) {
		for _, e := range list {
			ids = append(ids, e.ID)
		}
		return ids
	}
	var off []store.DeskEvent
	if !slices.ContainsFunc(open, func(e store.DeskEvent) bool { return !e.Quiet() }) {
		off = deskPutOff(ctx, h)
		off = off[:min(len(off), 3)]
	}
	if cmp.Or(h.store.CarryDeskEvents(ctx, p.CommandID, ids(open), false), h.store.CarryDeskEvents(ctx, p.CommandID, ids(off), true)) != nil {
		return
	}
	anew := p.ResumeRef == ""
	p.LedgerBlock = strings.TrimSpace(p.LedgerBlock + "\n\n" + deskBlock(ctx, h, append(open, off...), with, len(off) > 0, anew) + matters(ctx, h, p.ThreadID, anew))
}

// inOtherHands picks what a turn that is still under way has been told of, which is for
// it to deal with: one that has left the seat goes on with what it was asked there.
func inOtherHands(turn string) func(store.DeskEvent) bool {
	return func(e store.DeskEvent) bool { return e.State == store.DeskOpen && e.Turn != "" && e.Turn != turn }
}

// deskWords are the messages a turn is made of. What is not in the inbox yet is put there:
// a time that has come, or what another conversation passes on.
func deskWords(ctx context.Context, h *Hub, p protocol.DispatchCommandParams) (with []domain.MessageID) {
	turns, err := h.store.LiveTurns(ctx, p.ThreadID)
	i := slices.IndexFunc(turns, func(d store.Delivery) bool { return d.Item.ID == p.CommandID })
	if err != nil || i < 0 {
		return nil
	}
	with = append(with, h.store.CameOf(ctx, turns[i].Item.InputID)) // which is in the inbox already, wherever it goes on
	said, _ := h.store.FollowupsOf(ctx, p.CommandID)
	for _, f := range said {
		with = append(with, f.Message)
	}
	words, _ := h.store.Words(ctx, with, 0)
	for _, m := range words {
		if _, err := keepDue(ctx, h, m, p.UserPrompt); err != nil {
			deviceLog.Printf("front desk: %v", err)
		}
	}
	return with
}

func keepDue(ctx context.Context, h *Hub, m domain.Message, words string) (e store.DeskEvent, err error) {
	number, who := "", ""
	_ = h.store.Reader().QueryRowContext(ctx, `SELECT external_msg_id,sender_id FROM messages WHERE id=?`, m.ID).Scan(&number, &who)
	if strings.HasPrefix(number, deskWake) {
		return e, nil
	}
	e = store.DeskEvent{Key: "turn:" + string(m.ID), Kind: store.DeskDue, Title: plainLabel(m.Content, 60), Text: shorten(cmp.Or(words, m.Content), 2000), At: h.now()}
	if m.SenderType == "user" && who != sessionSend && number != "" {
		e.Key, e.Kind, e.Title, e.Text = store.DeskSaidKey(number), store.DeskSaid, "", m.Content
	}
	e, _, err = h.store.AddDeskEvent(ctx, e)
	return e, err
}

// intoDesk is what goes along with words that the running turn of the desk takes in.
func intoDesk(ctx context.Context, h *Hub, f store.Followup) (words, id string) {
	if !isDesk(ctx, h, f.ThreadID) {
		return "", ""
	}
	req := unpack(f)
	e := store.DeskEvent{Key: "turn:" + string(f.Message), Kind: store.DeskDue, Title: plainLabel(req.controlNotice, 60), Text: shorten(cmp.Or(req.modelPrompt, f.Text), 2000), At: h.now()}
	if req.controlNotice == "" && f.Key != "" {
		e = store.DeskEvent{Key: store.DeskSaidKey(f.Key), Kind: store.DeskSaid, Text: f.Text, Urgent: req.Urgent, Picks: withFiles(req.picks, req.AssetIDs), At: h.now()}
	}
	e, _, err := h.store.AddDeskEvent(ctx, e)
	if err != nil {
		return "", ""
	}
	words = "\n\n[总台收件箱] 上面这句是 " + e.ID + "，同样要用 " + protocol.DeskSettleTool + " 写处置，它的结果也要写进最后一条回答。"
	if e.Urgent {
		words += "本人点了插队：先用 " + protocol.DeskNoteTool + " 记下手上做到哪，再办这句，办完由你决定接着做哪件。"
	}
	return words, e.ID
}

// deskTurnsOver lets go of what ended turns did not settle, and tells the owner what is
// left lying.
func deskTurnsOver(ctx context.Context, h *Hub, tid domain.ThreadID) {
	over, _ := h.store.DeskTurnsOver(ctx)
	var lying, stuck []string
	for turn, how := range over {
		left, _ := h.store.EndDeskTurn(ctx, turn, how)
		for _, e := range left {
			line := "- " + deskLine(e)
			if e.State == store.DeskWaiting {
				stuck = append(stuck, line+cmp.Or(noteAfter(e.Note), ""))
			} else {
				lying = append(lying, line)
			}
		}
	}
	if len(lying) > 0 {
		tellLeft(ctx, h, tid, say.T("这几件我没处理，还在收件箱里：")+"\n"+strings.Join(lying, "\n"))
	}
	if len(stuck) > 0 {
		tellLeft(ctx, h, tid, say.T("这几件连着两次没有进展，先停在这里等你：")+"\n"+strings.Join(stuck, "\n"))
	}
}

// tellLeft says so in the conversation, as news and not as something that was done.
func tellLeft(ctx context.Context, h *Hub, tid domain.ThreadID, text string) {
	th, err := h.store.GetThread(ctx, tid)
	if err != nil {
		return
	}
	_, _ = h.store.AppendMessage(ctx, domain.Message{ID: domain.MessageID(store.DeskLeftPrefix + domain.NewID("n")), ChatID: th.ChatID, ThreadID: tid,
		SenderType: "system", SenderID: store.NewsSender, Direction: "internal", Content: text})
	h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
}

func noteAfter(note string) string {
	if note == "" {
		return ""
	}
	return say.T("（%s）", plainLabel(note, 120))
}

// deskLine is one of them in the owner's words.
func deskLine(e store.DeskEvent) string {
	name := "[" + plainLabel(cmp.Or(e.Title, e.Text), 60) + "](/c/" + string(e.Thread) + ")"
	if e.Thread == "" {
		name = plainLabel(cmp.Or(e.Title, e.Text), 60)
	}
	switch e.Kind {
	case store.DeskSaid:
		return say.T("你说的「%s」", name)
	case store.DeskDone:
		return say.T("%s 做完了", name)
	case store.DeskFailed:
		return say.T("%s 没做成", name)
	case store.DeskAsks:
		return say.T("%s 在等你", name)
	case store.DeskRouted:
		return say.T("你接着说了 %s", name)
	case store.DeskBegan:
		return say.T("你另开了 %s", name)
	case store.DeskHalted:
		return say.T("你停下了 %s", name)
	}
	return name
}

// workBehind names every event that work under way was handed out for, with those that led
// to it: what failed and is being done once more is still for the first.
func workBehind(ctx context.Context, h *Hub) map[string]bool {
	at := map[string]bool{}
	tasks, _ := h.store.DeskTasksAtWork(ctx)
	for _, t := range tasks {
		for _, id := range deskSources(ctx, h, t.Event) {
			at[id] = true
		}
	}
	return at
}

// deskSources is an event and what led to it, back to what he said.
func deskSources(ctx context.Context, h *Hub, id string) (ids []string) {
	for len(ids) < 50 && !slices.Contains(ids, id) {
		ids = append(ids, id)
		e, err := h.store.DeskEventBy(ctx, id)
		if err != nil || e.Kind == store.DeskSaid || e.Thread == "" {
			break
		}
		t, err := h.store.DeskTaskIn(ctx, e.Thread)
		if err != nil {
			break
		}
		id = t.Event
	}
	return ids
}

// deskPutOff lists what the desk wanted to go on with and nothing is under way for.
func deskPutOff(ctx context.Context, h *Hub) []store.DeskEvent {
	list, _ := h.store.DeskEvents(ctx, store.DeskTodo)
	if len(list) == 0 {
		return nil
	}
	at := workBehind(ctx, h)
	return slices.DeleteFunc(list, func(e store.DeskEvent) bool { return at[e.ID] || deskGoal(ctx, h, e.ID) != nil })
}

var anyDigits = regexp.MustCompile(`\d+`)

// deskNews puts into the inbox what became of the work that was handed out. It goes by
// what is on record, so it finds after a restart what it missed.
func deskNews(ctx context.Context, h *Hub, tid domain.ThreadID) {
	due, _ := h.store.DeskNewsIn(ctx, tid)
	for _, m := range due {
		kind := store.DeskDue
		id, _, _ := strings.Cut(strings.TrimPrefix(string(m.ID), "news-"), ":")
		if tr, err := h.store.GetTrigger(ctx, domain.TriggerID(id)); err == nil && tr.Action == domain.Remind {
			kind = store.DeskTold // what is wrong with a schedule goes by another number, see missID
		}
		_, _, _ = h.store.AddDeskEvent(ctx, store.DeskEvent{Key: "news:" + string(m.ID), Kind: kind, Title: plainLabel(m.Content, 60), Text: "Alex 已经把下面这段显示给本人了：\n" + m.Content, At: h.now()})
	}
	tasks, taskErr := h.store.DeskTasksAtWork(ctx)
	if taskErr == nil {
		deskDelays(ctx, h, tasks)
	}
	for _, t := range tasks {
		if his, _ := h.store.OwnerWord(ctx, t.Input); his != "" { // he sees to it there himself
			if h.AtRest(ctx, t.Thread) {
				_ = h.store.SeeDeskTask(ctx, t.Thread, t.Turn)
			}
			continue
		}
		w, err := workOf(ctx, h, waitRequest{Kind: waitThread, After: t.Thread})
		if err != nil {
			continue
		}
		e := store.DeskEvent{Thread: t.Thread, Title: t.Title, At: h.now(), Text: cmp.Or(w.note, "已经停在这里，没有写明原因")}
		switch {
		case w.done && !w.dropped:
			e.Kind = store.DeskDone
			e.Text, _ = lastAnswerIn(ctx, h, t.Thread)
		case w.broke && t.Halted:
			e.Kind = store.DeskHalted
		case w.broke || w.gone || w.dropped:
			e.Kind = store.DeskFailed
		case w.goesOn && w.note != "":
			e.Kind = store.DeskAsks
		default:
			continue
		}
		if e.Kind != store.DeskAsks && goalHears(ctx, h, t, tid) {
			_ = h.store.SeeDeskTask(ctx, t.Thread, t.Turn)
			continue
		}
		e.Key = "task:" + t.Turn + ":" + string(e.Kind)
		if e.Kind == store.DeskAsks {
			e.Key += ":" + askedIn(ctx, h, t.Thread, w.note)
		}
		if _, _, err = h.store.AddDeskEvent(ctx, e); err == nil && e.Kind != store.DeskAsks {
			_ = h.store.SeeDeskTask(ctx, t.Thread, t.Turn)
		}
	}
}

// askedIn tells one question of a turn from the next.
func askedIn(ctx context.Context, h *Hub, tid domain.ThreadID, note string) string {
	if sess, err := h.store.GetLatestSessionByThread(ctx, tid); err == nil {
		if steps := stepsAsked(ctx, h, sess.ID); len(steps) > 0 {
			return string(steps[len(steps)-1].ID)
		}
	}
	asked, _ := h.store.ChoicesIn(ctx, tid)
	for _, c := range asked {
		if c.State == store.ChoiceOpen {
			return c.ID
		}
	}
	return domain.ComputeHash(anyDigits.ReplaceAllString(note, ""))[:12] // the time in it may move
}

// lastAnswerIn is what the latest turn of a conversation said in the end.
func lastAnswerIn(ctx context.Context, h *Hub, tid domain.ThreadID) (string, error) {
	last, _, err := h.store.LastTurn(ctx, tid)
	if err != nil {
		return "", err
	}
	reply := last.Item.ReplyID
	if reply == "" {
		err = h.store.Reader().QueryRowContext(ctx, `SELECT id FROM messages WHERE thread_id=? AND session_id=? AND sender_type='assistant' AND recalled=0
 AND rowid>(SELECT rowid FROM messages WHERE id=?) ORDER BY rowid DESC LIMIT 1`, tid, last.Item.SessionID, last.Item.InputID).Scan(&reply)
		if err != nil {
			return "", err
		}
	}
	words, err := h.store.Words(ctx, []domain.MessageID{reply}, 0)
	text := words[reply].Content
	if n := last.Item.LastAnswer; n > 0 && n < len(text) {
		text = text[len(text)-n:]
	}
	return strings.ToValidUTF8(text, ""), err
}

// tendDesk collects the news and has the desk begin a turn if there is something to do
// and nobody has said anything.
func tendDesk(ctx context.Context, h *Hub) {
	d := readDesk(ctx, h)
	if !d.On || d.Thread == "" {
		return
	}
	if _, busy := h.placing.LoadOrStore(deskKey, true); busy {
		tendSoon(ctx, h, deskPause) // the one at it may have looked before this news was there
		return
	}
	defer h.placing.Delete(deskKey)
	deskNews(ctx, h, d.Thread)
	if away, err := h.store.Archived(ctx, d.Thread); err != nil || away || !h.AtRest(ctx, d.Thread) {
		return
	}
	held, release := hold(ctx, h, d.Thread)
	defer release()
	if !h.AtRest(held, d.Thread) {
		return
	}
	func() {
		defer meetTurn(h, "desk-turn")()
		deskTurnsOver(held, h, d.Thread)
	}()
	open, err := deskOpen(held, h)
	open = slices.DeleteFunc(slices.DeleteFunc(open, inOtherHands("")), func(e store.DeskEvent) bool { return e.Quiet() })
	words := deskNotice(open)
	if err != nil || len(open) == 0 {
		if open = deskPutOff(held, h); err != nil || len(open) == 0 {
			return
		}
		words = say.T("收件箱空了，接着做放着的 %d 件。", len(open))
	} else {
		oldest, newest := open[0].At, open[0].At
		for _, e := range open {
			if e.At.Before(oldest) {
				oldest = e.At
			}
			if e.At.After(newest) {
				newest = e.At
			}
		}
		if now := h.now(); now.Sub(newest) < deskPause && now.Sub(oldest) < deskLong {
			tendSoon(ctx, h, deskPause)
			return
		}
	}
	if !mayWakeDesk(held, h, d.Thread, open) {
		return
	}
	req := SendRequest{by: speaker{Name: itself, Proved: true}, ThreadID: d.Thread, Channel: "web", ExternalMsgID: deskWake + domain.NewID("n"), Prompt: words, controlNotice: words,
		modelPrompt: "[Alex 的记录] " + words + "不是本人刚说的话。照收件箱里列的办。"}
	req.ownerBinding, req.saidAt = whoseConversation(held, h, d.Thread)
	if _, err = h.store.GetLatestSessionByThread(held, d.Thread); errors.Is(err, sql.ErrNoRows) && !deskRuns(held, h, &req, deskDevices(held, h)) {
		return
	}
	_, _ = sendInto(held, h, req)
}

// mayWakeDesk tells whether Alex may begin a turn there by itself. After he stopped one,
// what was in it waits until he says something or something new comes.
func mayWakeDesk(ctx context.Context, h *Hub, tid domain.ThreadID, open []store.DeskEvent) bool {
	if waiting, err := h.store.Followups(ctx, tid); err != nil || slices.ContainsFunc(waiting, func(f store.Followup) bool { return f.Status != store.FollowupUnsent }) {
		return false
	}
	if w, waits, err := limitWaitIn(ctx, h, tid); err != nil || waits && !w.Over {
		return false
	}
	last, err := h.store.GetLatestSessionByThread(ctx, tid)
	if errors.Is(err, sql.ErrNoRows) {
		return len(deskDevices(ctx, h)) > 0
	}
	if err != nil || last.Status == domain.SessionDetachedExternal || awaits(ctx, h, store.Followup{ThreadID: tid, Request: pack(SendRequest{ThreadID: tid, by: speaker{Name: itself}})}) != "" {
		return false
	}
	turn, _, err := h.store.LastTurn(ctx, tid)
	if err != nil {
		return errors.Is(err, sql.ErrNoRows)
	}
	at := turn.Item.StopAt
	return at == nil || slices.ContainsFunc(open, func(e store.DeskEvent) bool { return e.At.After(*at) })
}

// tendSoon looks after the desk in a moment, when what comes together has come.
func tendSoon(ctx context.Context, h *Hub, in time.Duration) {
	ctx = context.WithValue(context.WithoutCancel(ctx), holding{}, nil)
	time.AfterFunc(in, func() { tendDesk(ctx, h) })
}

// deskNotice stands in the conversation where Alex begins a turn.
func deskNotice(open []store.DeskEvent) string {
	n := map[store.DeskKind]int{}
	for _, e := range open {
		if e.Began {
			n[""]++
		} else {
			n[e.Kind]++
		}
	}
	var parts []string
	for _, p := range []struct {
		of   store.DeskKind
		text string
	}{{store.DeskDone, say.T("派出的事做完了 %d 件", n[store.DeskDone])}, {store.DeskFailed, say.T("没做成 %d 件", n[store.DeskFailed])}, {store.DeskAsks, say.T("在等你的 %d 件", n[store.DeskAsks])},
		{store.DeskSaid, say.T("你说的 %d 句", n[store.DeskSaid])}, {store.DeskDue, say.T("到点的 %d 件", n[store.DeskDue])}, {"", say.T("上次没处理完的 %d 件", n[""])}} {
		if n[p.of] > 0 {
			parts = append(parts, p.text)
		}
	}
	return strings.Join(parts, say.T("，")) + say.T("。")
}

const deskBrief = `[总台] 你是本人的总台，现在在接待位：本人在首页说的、没指明对话的话先到你这里。你是一条完整的对话，和别的对话一样能读写文件、跑命令，把事办到底。
- 问一句就能答的，直接答。问进度、问以前做过什么，先用工具查，不凭印象。
- 要动手做的新事，自己做到交付：改完、验证过，该上线的按项目和本人的规则上线并核实，本地提交不算交付。只有删除数据、改密钥或权限、花钱、对外发布（公开仓库、发帖、给别人发消息）要先问本人；他的原话里写明了就算点过头。
- 这句是在补充或追问别的对话手上的事（见下面列的，或用 alex_thread_list 查）：用 ` + protocol.DeskPassTool + ` 带上那条对话的 thread_id 把原话交过去，不复述、不改写、不代答，交完就结束这一轮。这台设备上还没有这个工具时，用 alex_session_send 原样发过去。
- 你手上还有一件没做完的事，这句是不相干的新事：用 ` + protocol.DeskPassTool + ` 且不带 thread_id，原话交给一条新对话接手接待位，你接着做手上的。
- 一句话里有几件互不相干的事，或者要另一台设备、另一种执行器：用 ` + protocol.DeskStartTool + ` 分别派出去，不用先问。派出去以后不等也不轮询，结果 Alex 会送到收件箱叫你；收到先核对结果和证据，再用几句话告诉本人，没做成的看原因决定重派还是说明。
- 他要你负责到底、一直推到有结果的：动手或派出去之前，先用 alex_owner_request 的 goal 在这条对话里立成目标，milestones 写能逐条核对的完成标准。立了以后 Alex 一轮轮叫你接着推，派出去的都做完了也会叫你，最后换一个模型逐条核对。一次就能交付的不用立。
- 到点做、隔一阵做一次、等某件事发生再做的，在这里用 alex_owner_request 登记，到时候会叫你；派出去的任务登记不了。
- 要给别的对话里在做的事补一句你自己的话，用 alex_session_send。
- 本人让停哪件，用 ` + protocol.DeskStopTool + ` 摆按钮请他点一下，拿不准是哪件就把候选都列上，不要用话问。他点了 Alex 才停。
- 收件箱里每一件都要在这一轮结束前用 ` + protocol.DeskSettleTool + ` 写处置（已经用 ` + protocol.DeskPassTool + ` 交出去的不用写），没写的会再送来，两次没写就直接摆给本人看。
- ` + deskUnchanged + `
- 手上的事做到一半要停，先用 ` + protocol.DeskNoteTool + ` 记下做到哪、下一步是什么。`

// deskUnchanged is how a check that found nothing stays off his page.
const deskUnchanged = `Alex 叫醒你、核对后没有新进展的，处置里带 unchanged: true。这一轮每件都带了，首页只更新核对时间，回答留在这条对话里。有结果、失败、新上线、要他定的，或者拿不准的，都不带，照常告诉他。`

// deskHands is the rule a long conversation lets slip, so every turn hears it again.
const deskHands = `这句若是别的对话手上那件事的补充，用 ` + protocol.DeskPassTool + ` 带 thread_id 原话交过去；若你手上那件还没完、这句不相干，用 ` + protocol.DeskPassTool + ` 不带 thread_id。否则自己做到交付，本地提交不算交付；他要你负责到底的，先立 goal 再动手或派。派出去的交了结果，只核对它给的结果和证据，不重做、不整套重跑；不合格就发回去改。派单里不自己加「不推送」「不上线」，本人这么说了才写。`

// deskBlock is what a turn is told. It is part of that turn and not of what a session
// begins with, which stays the same. A new session also hears what lies there.
func deskBlock(ctx context.Context, h *Hub, open []store.DeskEvent, with []domain.MessageID, woken, anew bool) string {
	var b strings.Builder
	if anew {
		b.WriteString(deskBrief + "\n\n")
	} else {
		b.WriteString("[总台] " + deskHands + "\n\n")
	}
	again := woken
	switch {
	case len(open) == 0:
		b.WriteString("[总台收件箱] 没有要处置的。")
	case woken:
		b.WriteString("[总台收件箱] 空了。下面是你放着没做完的，现在接着做。做完或者做不下去都写处置；连着两次没有进展，Alex 就不再叫你，转给本人。")
	default:
		fmt.Fprintf(&b, "[总台收件箱] 这一轮有 %d 件，逐件用 %s 写处置：", len(open), protocol.DeskSettleTool)
	}
	for i, e := range open {
		if i == deskShown {
			fmt.Fprintf(&b, "\n还有 %d 件没有列出，用 %s 看。", len(open)-i, protocol.DeskInboxTool)
			break
		}
		again = again || e.Began
		b.WriteString("\n" + deskRow(e, slices.Contains(with, e.Input) && e.Input != "", 700))
	}
	rest := map[store.DeskState]string{store.DeskTodo: "放着待办", store.DeskWaiting: "在等本人", store.DeskUnhandled: "你没处理、本人已经看到"}
	for _, state := range []store.DeskState{store.DeskTodo, store.DeskWaiting, store.DeskUnhandled} {
		list, _ := h.store.DeskEvents(ctx, state)
		if len(list) == 0 || woken && state == store.DeskTodo {
			continue
		}
		fmt.Fprintf(&b, "\n%s的 %d 件", rest[state], len(list))
		if anew {
			b.WriteString("：")
			for _, e := range list[:min(len(list), 8)] {
				b.WriteString("\n" + deskRow(e, false, 200))
			}
		} else {
			b.WriteString("。")
		}
	}
	if tasks, _ := h.store.DeskTasksAtWork(ctx); len(tasks) > 0 {
		fmt.Fprintf(&b, "\n派出去还在做的 %d 件", len(tasks))
		if anew {
			for _, t := range tasks[:min(len(tasks), 8)] {
				b.WriteString("\n- " + plainLabel(t.Title, 60) + "（thread_id " + string(t.Thread) + "，为 " + t.Event + " 派的）")
			}
		}
	}
	if !anew && len(open) > 0 && !slices.ContainsFunc(open, func(e store.DeskEvent) bool { return e.Kind == store.DeskSaid && e.State == store.DeskOpen }) {
		b.WriteString("\n" + deskUnchanged)
	}
	if len(open) > 1 { // what is said on the way is not kept
		b.WriteString("\n本人过后只看得到你的最后一条回答，中途说的不留。把这一轮每一件的结果都写进最后一条，中途说过的也再写上。")
	}
	if note := readDeskNote(ctx, h); note.Text != "" && (anew || again) {
		b.WriteString("\n你 " + note.At.Local().Format("01-02 15:04") + " 记的做到哪：\n" + note.Text)
	}
	return b.String()
}

// deskRow is one event for the model. here says that its words are what the turn is asked.
func deskRow(e store.DeskEvent, here bool, most int) string {
	what := map[store.DeskKind]string{store.DeskSaid: "本人说的", store.DeskDone: "派出的任务做完了", store.DeskFailed: "派出的任务没做成", store.DeskAsks: "派出的任务在等本人",
		store.DeskDelay:  "派出的任务暂时没有进展，知道就行，不用处置，不要停下或重派",
		store.DeskRouted: "本人从首页直接接着这条对话说了，知道就行，不用写处置，也不要重派",
		store.DeskDue:    "到点的，或别的对话带来的", store.DeskBegan: "本人自己另开了一条对话，知道就行，不用写处置", store.DeskTold: "提醒到点了，Alex 已经告诉本人，知道就行，不用写处置，也不要再说一遍", store.DeskHalted: "本人让这件停下了，知道就行，不用写处置，也不要重派"}[e.Kind]
	row := "- " + e.ID + " " + what
	if e.Urgent {
		row = "- " + e.ID + "【插队，最先办】" + what
	}
	if e.Thread != "" {
		row += "《" + plainLabel(e.Title, 60) + "》（thread_id " + string(e.Thread) + "）"
	}
	if e.Began && e.State == store.DeskOpen {
		row += "（送来过，上次没写处置或中途停了，先核对做到哪，别重做）"
	}
	if e.Note != "" {
		row += "。你写的：" + shorten(e.Note, 500)
	}
	if picked := pickedFor(e); picked != "" {
		row += "（本人为这句选了" + picked + "：你这条对话不合这些就用 " + protocol.DeskStartTool + " 派出去，会带上）"
	}
	if here {
		return row + "：就是这一轮的这句「" + plainLabel(e.Text, 40) + "」"
	}
	text := shorten(e.Text, most)
	if text != strings.TrimSpace(e.Text) {
		text += "（没有列全，用 " + protocol.DeskInboxTool + " 传 event_id 看全文）"
	}
	return row + "：\n" + text
}

// pickedFor is where or with what he chose to have a sentence done.
func pickedFor(e store.DeskEvent) string {
	var p SendRequest
	if e.Kind != store.DeskSaid || json.Unmarshal([]byte(e.Picks), &p) != nil {
		return ""
	}
	var parts []string
	for _, pick := range [][2]string{{"设备", p.NodeName}, {"执行器", string(p.Harness)}, {"模型", p.Model}, {"项目", p.ProjectID}, {"目录", p.CWD}} {
		if pick[1] != "" && pick[1] != "auto" {
			parts = append(parts, pick[0]+" "+plainLabel(pick[1], 60))
		}
	}
	return strings.Join(parts, "、")
}

type deskNote struct {
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

func readDeskNote(ctx context.Context, h *Hub) (n deskNote) {
	raw, _ := h.store.GetSystemState(ctx, deskNoteKey)
	_ = json.Unmarshal([]byte(raw), &n)
	return n
}
