package hub

import (
	"cmp"
	"context"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// Others may go on in a conversation of the owner's or instruct one of his
// goals. In a project that Alex looks after they only read, as nothing they made
// it change there would be checked or committed.

// reading is why a turn may only read there, and what the conversation has when
// the owner goes on with it.
type reading struct {
	why  string
	left domain.PermissionMode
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
// begin under a goal of the owner's does not take the place of his.
func follow(ctx context.Context, h *Hub, req SendRequest, th domain.Thread, sess domain.Session) {
	if th.MissionID != "" && byOthers(ctx, h, req) {
		if c, err := h.store.Control(ctx, th.MissionID); err != nil || c.Thread != "" && c.Thread != th.ID {
			return
		}
	}
	h.trackMissionTurn(ctx, th, sess)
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
	start, workdir, lock, err = workplace(ctx, h, *req, node, cwd, known)
	if err != nil || !byOthers(ctx, h, *req) {
		if req.switchedFrom != "" && prior != nil && asLeft(ctx, h, *prior) != prior.PermissionMode {
			req.reading = &reading{left: asLeft(ctx, h, *prior)} // another executor goes on with what somebody else asked for
		}
		return start, workdir, lock, err
	}
	projects, err := h.store.HostedProjects(ctx)
	if err != nil {
		return "", "", "", err
	}
	if _, hosted := store.MatchProject(projects, node.ID, append([]string{start}, req.ScopeRoots...)); !hosted {
		return start, workdir, lock, nil
	}
	r := &reading{left: req.PermissionMode}
	if prior != nil {
		r.left = asLeft(ctx, h, *prior)
	}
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
	if r == nil || prior != nil || r.why == "" {
		return ""
	}
	text := say.T("%s。", r.why)
	_, _ = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: sid, SenderType: "system", SenderID: "hub", Direction: "internal", Content: text})
	return text
}
