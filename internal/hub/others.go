package hub

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// Others may go on in a conversation of the owner's or instruct one of his
// goals. In a project that Alex looks after they only read, as nothing they made
// it change there would be checked or committed.

// reading is what a turn of theirs leaves the owner's conversation with when he
// goes on, and why it may only read, where it may not do more.
type reading struct {
	why  string
	left domain.PermissionMode // what he left it with
	his  domain.SessionID      // the session he goes on in
}

// byOthers tells whether somebody goes on with work of the owner's who is not
// known to be him. A schedule is his, and so is every step Alex takes for a goal.
func byOthers(ctx context.Context, h *Hub, req SendRequest) bool {
	by := whoSays(ctx, h, req)
	if by.Name == theOwner || by.Name == itself || req.adding != nil && by.Helps {
		return false
	}
	goal := req.MissionID
	if req.ThreadID != "" {
		th, err := h.store.GetThread(ctx, req.ThreadID)
		if err != nil || may(ctx, h, by, thing{"thread", string(th.ID)}) != changes {
			return true
		}
		goal = th.MissionID
	}
	return goal != "" && may(ctx, h, by, thing{"goal", string(goal)}) != changes
}

// follow has a goal go on in the conversation that works for it now. What others
// say under a goal of the owner's changes nothing about it: neither where it goes
// on, nor how far it is, nor what it asks him.
func follow(ctx context.Context, h *Hub, req SendRequest, th domain.Thread, sess domain.Session) {
	if th.MissionID != "" && !byOthers(ctx, h, req) {
		h.trackMissionTurn(ctx, th, sess)
	}
}

// asHis leaves out of what the owner says the settings of the session that others
// were answered in, which the page repeats.
func asHis(ctx context.Context, h *Hub, req SendRequest) (SendRequest, error) {
	last, err := h.store.GetLatestSessionByThread(ctx, req.ThreadID)
	if errors.Is(err, sql.ErrNoRows) {
		return req, nil
	}
	if err != nil {
		return req, err
	}
	own, err := goesOnIn(ctx, h, req, last)
	if err == nil && own.ID != last.ID {
		req = asBefore(ctx, h, req, last)
	}
	return req, err
}

// goesOnIn is the session a sentence goes on in, when last is the one that its
// conversation was in last. After others asked something the owner goes back to his
// own, also where nobody knows yet how theirs ended. The conversation is at theirs
// until his turn is on record: if that does not come about, it has to hear how
// theirs ends.
func goesOnIn(ctx context.Context, h *Hub, req SendRequest, last domain.Session) (domain.Session, error) {
	his, err := h.store.AsideFrom(ctx, last.ID)
	if err != nil || his == "" || byOthers(ctx, h, req) {
		return last, err
	}
	return h.store.GetSession(ctx, his)
}

// goesPast tells whether the turn a conversation is at is nothing a sentence has to
// wait for. The owner's does not wait for a device that is away because somebody
// else asked something there: he goes on in his own session, and theirs still
// answers once the device is back.
func goesPast(ctx context.Context, h *Hub, req SendRequest, turns []store.Delivery) bool {
	if len(turns) == 0 {
		return false
	}
	it := turns[len(turns)-1].Item
	his, err := h.store.AsideFrom(ctx, it.SessionID)
	return err == nil && his != "" && cutOff(h, it) && !byOthers(ctx, h, req)
}

// ahead is what a sentence really has to wait for, out of the turns its
// conversation is at and of what was said there before and has not gone out.
func ahead(ctx context.Context, h *Hub, req SendRequest, tid domain.ThreadID, turns []store.Delivery, waiting []store.Followup) ([]store.Delivery, bool, []store.Followup) {
	if goesPast(ctx, h, req, turns) && awaits(ctx, h, store.Followup{ThreadID: tid, Request: pack(req)}) == "" {
		turns = nil
	}
	if len(turns) == 0 && !byOthers(ctx, h, req) { // theirs may wait for a device that is away
		waiting = slices.DeleteFunc(waiting, func(f store.Followup) bool { return byOthers(ctx, h, unpack(f)) })
	}
	return turns, len(turns) > 0 || isEnding(h, tid), waiting
}

// mayStop tells whether a sentence can leave the turns of a conversation behind,
// which then get stopped. Nobody but the owner does that to one of his, or gets in
// that way before something he has said there.
func mayStop(ctx context.Context, h *Hub, req SendRequest, tid domain.ThreadID, turns []store.Delivery) bool {
	if !byOthers(ctx, h, req) {
		return true
	}
	waiting, err := h.store.Followups(ctx, tid)
	return err == nil && (len(turns) == 0 || turns[len(turns)-1].Item.Others) && !slices.ContainsFunc(waiting, func(f store.Followup) bool {
		return f.Status != store.FollowupUnsent && !byOthers(ctx, h, unpack(f))
	})
}

// inATerminal refuses what is said in a conversation that its owner goes on with in
// a terminal, until he takes it back on the page. That is for him alone to say: a
// session begun for somebody else would hide from him that he has it there.
func inATerminal(ctx context.Context, h *Hub, req SendRequest, last domain.Session) error {
	switch {
	case last.Status != domain.SessionDetachedExternal:
		return nil
	case byOthers(ctx, h, req):
		return refusal(say.T("本人正在终端里接着做这条对话，等他接回来再说。急用就新开一条对话"))
	case !req.ForceNewSession:
		return refusal(say.T("这条对话已经转到终端里继续。要在这里接着说，先在网页上打开它，点「强制开启新会话」再发一次"))
	}
	return nil
}

// joins tells whether a sentence may go into the turn that a session is at. What
// the owner says does not go into one of theirs, but to his own session after it.
func joins(ctx context.Context, h *Hub, req SendRequest, last domain.Session) bool {
	his, err := h.store.AsideFrom(ctx, last.ID)
	return err == nil && (his == "" || byOthers(ctx, h, req))
}

// aModel is one that says something in another conversation. While it carries out
// what the owner said, it may add to a turn of his that is under way. What comes
// of it is checked and committed with that turn. For anybody else it speaks in
// his name.
func aModel(ctx context.Context, h *Hub, from domain.Session) speaker {
	switch by := worksFor(ctx, h, from); by.Name {
	case theOwner:
		return speaker{Name: "model", Helps: true}
	case itself, "":
		return speaker{Name: "model"}
	default:
		return by
	}
}

// workplaceFor is workplace for whoever speaks.
func workplaceFor(ctx context.Context, h *Hub, req *SendRequest, th domain.Thread, prior *domain.Session, node domain.Node, cwd string, known spot) (start, workdir, lock string, err error) {
	private := req.ThreadID == "" || h.localProfileAllowed(ctx, th)
	if req.ownerBinding == webOwner && !private {
		req.by, req.ownerBinding = speaker{}, ""
	}
	others := byOthers(ctx, h, *req)
	if others && private && prior != nil {
		his, err := h.store.AsideFrom(ctx, prior.ID)
		if err != nil {
			return "", "", "", err
		}
		req.reading = &reading{left: asLeft(ctx, h, *prior), his: cmp.Or(his, prior.ID)}
		if narrower(req.reading.left, req.PermissionMode) { // he took room away while the words waited
			req.PermissionMode = req.reading.left
		}
	}
	start, workdir, lock, err = workplace(ctx, h, *req, node, cwd, known)
	if err != nil || !others {
		return start, workdir, lock, err
	}
	projects, err := h.store.HostedProjects(ctx)
	if err != nil {
		return "", "", "", err
	}
	if _, hosted := store.MatchProject(projects, node.ID, append([]string{start}, req.ScopeRoots...)); !hosted {
		return start, workdir, lock, nil
	}
	r := cmp.Or(req.reading, &reading{left: req.PermissionMode})
	if req.PermissionMode != domain.PermPlan {
		r.why = say.T("这一句不能确认是你本人说的，在 Alex 托管的项目目录里只能看，不能改")
	}
	if !private { // it stays like that for him too, so the page shows it
		r.left = ""
		if r.why != "" {
			r.why = say.T("这条对话别人也能看到，在 Alex 托管的项目目录里只能看，不能改，要改请新开一条对话")
		}
	}
	req.reading, req.PermissionMode = r, domain.PermPlan
	return start, start, "", nil
}

// first is the reason for a conversation that could write so far.
func (r *reading) first(prior *domain.Session) string {
	if r == nil || prior == nil || prior.PermissionMode == domain.PermPlan {
		return ""
	}
	return r.why
}

func leftKey(id domain.SessionID) string { return "left-permission:" + string(id) }

// asLeft is the permission the owner left a conversation with.
func asLeft(ctx context.Context, h *Hub, last domain.Session) domain.PermissionMode {
	left, _ := h.store.GetSystemState(ctx, leftKey(last.ID))
	return cmp.Or(domain.PermissionMode(left), last.PermissionMode)
}

// note keeps what the owner left, until he says something himself. A
// conversation that begins like this is told why.
func (r *reading) note(ctx context.Context, h *Hub, th domain.Thread, sid domain.SessionID, prior *domain.Session) (told string) {
	was, _ := h.store.GetSystemState(ctx, leftKey(sid))
	left := ""
	if r != nil {
		left = string(r.left)
	}
	if left != was {
		_ = h.store.SetSystemState(ctx, leftKey(sid), left)
	}
	if r != nil && r.his != "" && sid != prior.ID {
		_ = h.store.SetAside(ctx, sid, r.his)
	}
	if r == nil || prior != nil || r.why == "" {
		return ""
	}
	text := say.T("%s。", r.why)
	_, _ = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: sid, SenderType: "system", SenderID: "hub", Direction: "internal", Content: text})
	return text
}
