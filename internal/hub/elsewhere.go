package hub

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// placing is how far the search for a device has got. One comes first: the one
// where Alex checks and commits for a hosted project, or the one a conversation
// is on. To be there is a condition like any other, so where that one falls
// short, the next that meets what was asked for takes the work.
type placing struct {
	project store.HostedProject // whose device comes first
	named   bool                // by the owner, so the work stays within its directories
	last    *domain.Session     // or what goes on
	tried   int                 // how many kinds of devices fell short: the first, then others with the directory
	why     string              // the first did not take it
	others  bool                // more devices were there, whatever they lack
}

// firstFit has try pick a device until one fits. Nothing is on record before
// that, so trying again leaves nothing behind.
func firstFit(ctx context.Context, h *Hub, req *SendRequest, try func() error) error {
	if req.home == nil {
		req.home = &placing{}
	}
	p := req.home
	first := try()
	err := first
	var short unfit
	for errors.As(err, &short) && p.next(ctx, h) {
		err = try()
	}
	if p.tried == 0 || !errors.As(err, &short) {
		return err
	}
	if p.others && !p.named && !h.nodes.IsOnline(p.first()) {
		return unfit{say.T("%s，别的在线设备也做不了。等它连上后再发一次", p.why)}
	}
	return first
}

// start begins a turn on the first device that fits.
func start(ctx context.Context, h *Hub, req SendRequest) (res SendResult, err error) {
	if req, err = asHis(ctx, h, req); err != nil {
		return res, err
	}
	err = firstFit(ctx, h, &req, func() error {
		res, err = h.startTurn(ctx, req)
		return err
	})
	return res, err
}

func (p *placing) first() domain.NodeID {
	if p.last != nil {
		return p.last.NodeID
	}
	return p.project.NodeID
}

// next moves on to the next kind of devices, if there is one.
func (p *placing) next(ctx context.Context, h *Hub) bool {
	kinds := 2
	if p.last != nil || p.named {
		kinds = 1
	}
	id := p.first()
	if id == "" || p.tried == kinds {
		return false
	}
	p.tried++
	name := nameOfDevice(ctx, h, id)
	switch {
	case !h.nodes.IsOnline(id):
		p.why = say.T("%s 不在线", name)
	case p.why == "":
		p.why = say.T("%s 现在做不了", name)
	}
	return true
}

// inHosted is for new work of a hosted project.
func (p *placing) inHosted(ctx context.Context, h *Hub, may spots) (spots, error) {
	own := p.project.NodeID
	switch p.tried {
	case 0:
		if err := h.waitForWarmNode(ctx, own); err != nil {
			return nil, err
		}
		at, err := whoHas(ctx, h, anyOf([]domain.NodeID{own}), p.project.Repository)
		name := nameOfDevice(ctx, h, own)
		switch {
		case !h.nodes.IsOnline(own) && p.named:
			return nil, unfit{say.T("「%s」的目录在 %s 上，它现在不在线。等它连上后再发一次", p.project.Name, name)}
		case !h.nodes.IsOnline(own):
			return nil, unfit{say.T("%s 不在线。等它连上后再发一次", name)}
		case errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil: // a laptop just closed counts as online for a while
			p.why = say.T("%s 没有回应", name)
			return nil, unfit{say.T("%s。等它连上后再发一次", p.why)}
		}
		return at, err
	case 1:
		return copies(ctx, h, own, p.project.Repository, p.project.ID, may)
	}
	others, err := besides(ctx, h, own, may)
	p.others = len(others) > 0
	return others, err
}

// besides are the devices that are there apart from one.
func besides(ctx context.Context, h *Hub, not domain.NodeID, may spots) (spots, error) {
	nodes, err := h.store.ListNodes(ctx)
	others := spots{}
	for _, n := range nodes {
		if n.ID != not && may.has(n.ID) && h.nodes.IsOnline(n.ID) {
			others[n.ID] = spot{}
		}
	}
	return others, err
}

// copies are those of them that have a directory of that one too: where a
// project says so, or under the same path. pid may name the project to look in.
func copies(ctx context.Context, h *Hub, from domain.NodeID, dir, pid string, may spots) (spots, error) {
	at, err := besides(ctx, h, from, may)
	if err != nil {
		return nil, err
	}
	known := map[domain.NodeID]bool{}
	for id := range at {
		there, err := sameRepository(ctx, h, from, dir, id)
		if there == "" && err == nil {
			there, err = inSameProject(ctx, h, from, dir, id, pid)
		}
		if err != nil {
			return nil, err
		}
		known[id], at[id] = there != "", spot{dir: cmp.Or(there, dir)}
	}
	found, _ := look(ctx, h, at) // one that does not answer cannot take it
	for id, s := range found {
		if s.info.Missing() || s.info.Exists == nil && !known[id] {
			delete(found, id)
		}
	}
	return found, nil
}

// inSameProject is for repositories that could not be told apart when they were
// added.
func inSameProject(ctx context.Context, h *Hub, from domain.NodeID, dir string, to domain.NodeID, pid string) (string, error) {
	projects, err := h.store.ListProjects(ctx)
	k := slices.IndexFunc(projects, func(p store.Project) bool { return p.ID == pid })
	if err != nil || k < 0 {
		return "", err
	}
	has := func(f store.ProjectFolder) bool { return f.NodeID == from && f.Path == dir && f.RepositoryID == "" }
	if slices.ContainsFunc(projects[k].Folders, has) {
		for _, f := range projects[k].Folders {
			if f.NodeID == to && f.RepositoryID == "" && f.VCS == "git" {
				return f.Path, nil
			}
		}
	}
	return "", nil
}

// sayAway tells in a new conversation that it does not run where Alex checks and
// commits.
func sayAway(ctx context.Context, h *Hub, req SendRequest, th domain.Thread, sid domain.SessionID, node string) string {
	p := req.home
	if p == nil || p.tried == 0 || p.project.ID == "" {
		return ""
	}
	text := say.T("%s，这条对话改在 %s 上做，不在项目「%s」的目录里，也没有独立检查。", p.why, node, p.project.Name)
	if p.tried == 1 {
		text = say.T("%s，这条对话改在 %s 上的项目「%s」目录里做，没有独立检查，也不会自动提交。", p.why, node, p.project.Name)
	}
	_, _ = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: sid, SenderType: "system", SenderID: "hub", Direction: "internal", Content: text})
	return text
}

// goesOn is where a conversation goes on that was not told to go elsewhere. Its
// device keeps it, even while it is away, if files it changed lie there or
// nobody knows whether it is still at it. Any other conversation moves on.
func goesOn(ctx context.Context, h *Hub, req *SendRequest, last domain.Session) (spots, error) {
	same := asBefore(ctx, h, *req, last)
	if to := nodeNamed(ctx, h, same.NodeName); to != "" && to != last.NodeID || req.switchedFrom != "" {
		return nil, nil
	}
	if err := h.waitForWarmNode(ctx, last.NodeID); err != nil || h.nodes.IsOnline(last.NodeID) {
		return nil, err
	}
	own := anyOf([]domain.NodeID{last.NodeID})
	named := same.NodeName != "" || len(req.Nodes) > 0
	switch {
	case named || !atRest(h, last) || req.home == nil:
		return own, nil
	case !movable(h, last):
		others, err := copies(ctx, h, last.NodeID, last.CWD, "", nil)
		if err != nil || len(others) == 0 {
			return own, err
		}
		var names []string
		for id := range others {
			names = append(names, nameOfDevice(ctx, h, id))
		}
		way := say.T("也可以在网页上换到 %s 再发", slices.Min(names))
		if hearsPlaces(ctx, h) {
			way = say.T("也可以说「换到 %s 接着做」", slices.Min(names))
		}
		return nil, unfit{say.T("%s 不在线，这条对话的目录在它上面。等它连上后再发一次，%s", nameOfDevice(ctx, h, last.NodeID), way)}
	case given(req.CWD) != "":
		return own, nil
	}
	req.home.last = &last
	if req.home.tried == 0 {
		return own, nil
	}
	*req = same
	others, err := besides(ctx, h, last.NodeID, nil)
	req.home.others = len(others) > 0
	return others, err
}

// hearsPlaces tells whether a device named in a sentence is understood.
func hearsPlaces(ctx context.Context, h *Hub) bool {
	c := readClassifier(ctx, h)
	return c.On && slices.ContainsFunc(c.Candidates, func(c ClassifierCandidate) bool { return c.Endpoint != "" })
}

// movable tells whether a conversation leaves nothing behind that only its
// device has.
func movable(h *Hub, last domain.Session) bool {
	return atRest(h, last) && given(last.CWD) == "" && last.WorktreePath == ""
}

// movesOn tells whether a conversation goes to another device by itself with
// what is said next.
func movesOn(ctx context.Context, h *Hub, last domain.Session) bool {
	if h.nodes.IsOnline(last.NodeID) || time.Since(h.startedAt) < 10*time.Second || !movable(h, last) {
		return false
	}
	others, _ := besides(ctx, h, last.NodeID, nil)
	return len(others) > 0
}

// whyElsewhere says why a conversation goes on on another device by itself.
func (p *placing) whyElsewhere(ctx context.Context, h *Hub, node string) string {
	if p == nil || p.last == nil || p.tried == 0 {
		return ""
	}
	return say.T("原来的设备 %s 不在线，改在 %s 上接着做", nameOfDevice(ctx, h, p.last.NodeID), node)
}
