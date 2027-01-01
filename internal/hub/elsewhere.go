package hub

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// placing is how far the search for a device has got. One comes first: the one
// where Alex checks and commits for a hosted project, or the one a conversation
// is on. To be there is a condition like any other, so where that one falls
// short, the next that meets what was asked for takes the work.
type placing struct {
	checked *checkedRepository  // one node and directory, already inspected before taking the conversation lock
	project store.HostedProject // whose device comes first
	named   bool                // by the owner, so the work stays within its directories
	begins  bool                // in a conversation that has had no place so far, see onlyLookedBack
	last    *domain.Session     // or what goes on
	tried   int                 // how many kinds of devices fell short: the first, then others with the directory
	why     string              // the first did not take it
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
	if p.named || short.among == nil {
		return first
	}
	may := anyOf(req.Nodes)
	if to := nodeNamed(ctx, h, req.NodeName); to != "" {
		may = anyOf([]domain.NodeID{to})
	}
	return unfit{why: short.among(may, p.first())} // of all of them, not of the last ones that were tried
}

// start begins a turn on the first device that fits.
func start(ctx context.Context, h *Hub, req SendRequest) (res SendResult, err error) {
	ctx = timed(ctx)
	if req, err = asHis(ctx, h, req); err != nil {
		return res, err
	}
	if n := req.notification; n != nil {
		// Snapshot when the notification actually starts, after earlier work has settled.
		th, err := h.store.GetThread(ctx, req.ThreadID)
		if err != nil {
			return res, err
		}
		last, err := h.store.GetLatestSessionByThread(ctx, req.ThreadID)
		if err != nil {
			return res, err
		}
		n.Status, n.Session, n.Slot, n.At = th.Status, last.Status, th.SlotState, th.UpdatedAt
	}
	if err = noteReturn(ctx, h, &req); err != nil {
		return res, err
	}
	err = firstFit(ctx, h, &req, func() error {
		res, err = h.startTurn(ctx, req)
		return err
	})
	if p := req.home; err == nil && p.last != nil && p.tried > 0 {
		noteLeft(ctx, h, *p.last)
	}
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
			return nil, unfit{why: say.T("「%s」的目录在 %s 上，它现在不在线。等它连上后再发一次", p.project.Name, name)}
		case !h.nodes.IsOnline(own):
			return nil, unfit{why: say.T("%s 不在线。等它连上后再发一次", name)}
		case errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil: // a laptop just closed counts as online for a while
			p.why = say.T("%s 没有回应", name)
			return nil, unfit{why: say.T("%s。等它连上后再发一次", p.why)}
		}
		return at, err
	case 1:
		return copies(ctx, h, own, p.project.Repository, p.project.ID, may)
	}
	return besides(ctx, h, own, may)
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
// project or the repository inventory says so. A path alone proves nothing.
func copies(ctx context.Context, h *Hub, from domain.NodeID, dir, pid string, may spots) (spots, error) {
	at, err := besides(ctx, h, from, may)
	if err != nil {
		return nil, err
	}

	for id := range at {
		there, err := sameRepository(ctx, h, from, dir, id)
		if there == "" && err == nil && pid != "" {
			there, err = inSameProject(ctx, h, from, dir, id, pid)
		}
		if err != nil {
			return nil, err
		}
		if there == "" {
			delete(at, id)
			continue
		}
		at[id] = spot{dir: there}
	}
	found, _ := look(ctx, h, at) // one that does not answer cannot take it
	for id, s := range found {
		if s.info.Missing() {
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
// commits. One that began with a look back is told once.
func sayAway(ctx context.Context, h *Hub, req SendRequest, th domain.Thread, sid domain.SessionID, node string) string {
	p := req.home
	if p == nil || p.tried == 0 || p.project.ID == "" {
		return ""
	}
	text := say.T("%s，这条对话改在 %s 上做，不在项目「%s」的目录里，也没有独立检查。", p.why, node, p.project.Name)
	if p.tried == 1 {
		text = say.T("%s，这条对话改在 %s 上的项目「%s」目录里做，没有独立检查，也不会自动提交。", p.why, node, p.project.Name)
	}
	if p.begins {
		if told, err := h.store.ListMessages(ctx, th.ID, 100); err == nil && slices.ContainsFunc(told, func(m domain.Message) bool {
			return m.SessionID == sid && m.SenderType == "system" && m.Content == text
		}) {
			return ""
		}
	}
	_, _ = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: sid, SenderType: "system", SenderID: "hub", Direction: "internal", Content: text})
	return text
}

// goesOn is where a conversation goes on that was not told to go elsewhere. That
// its device is there counts like any other condition: a sentence waits for it only
// if what the conversation did there is nowhere else, or nobody knows whether it is
// still at it.
func goesOn(ctx context.Context, h *Hub, req *SendRequest, last domain.Session) (spots, error) {
	same := asBefore(ctx, h, *req, last)
	if to := nodeNamed(ctx, h, same.NodeName); to != "" && to != last.NodeID || req.switchedFrom != "" {
		return nil, nil
	}
	// firstFit retries placement to consider other devices. We already
	// waited for this session's device on the first pass. A second grace
	// period would double the 30 seconds we promised for this message.
	if req.home == nil || req.home.last == nil || req.home.last.ID != last.ID {
		if err := waitForReturn(ctx, h, req, last.NodeID); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil || h.nodes.IsOnline(last.NodeID) {
		if req.Tier != "" && req.switchedFrom == "" {
			return anyOf([]domain.NodeID{last.NodeID}), err
		}
		return nil, err
	}
	own, dir := anyOf([]domain.NodeID{last.NodeID}), given(same.CWD)
	if same.NodeName != "" || len(req.Nodes) > 0 || !atRest(h, last) || req.home == nil || dir != "" && dir != last.CWD {
		return own, nil
	}
	others, why, err := heirs(ctx, h, last)
	if err == nil && why != "" {
		err = unfit{why: why}
	}
	if err != nil {
		return nil, err
	}
	req.home.last = &last
	if req.home.tried == 0 {
		return own, nil
	}
	*req = same
	if req.Harness == "" && req.Tier == "" && last.Tier == "" { // nobody else has to run the same program
		if _, err := h.nodes.SelectNode(ctx, "", last.Harness, req.Labels, others); err != nil {
			if n, err := h.nodes.SelectNode(ctx, "", "", req.Labels, others); err == nil {
				req.Harness = chooseDefaultHarness(n.Harnesses)
			}
		}
	}
	return others, nil
}

// heirs are the devices a conversation may go on at while its own is away, or why it
// waits for that one. What was changed there is nowhere else, unless somebody saw to
// that: the same repository on another device would be worked on as if none of it was
// done. The checks of a goal look at the device it was worked on.
func heirs(ctx context.Context, h *Hub, last domain.Session) (others spots, why string, err error) {
	th, err := h.store.GetThread(ctx, last.ThreadID)
	kept, e := wroteThere(ctx, h, last)
	dir := given(last.CWD) != ""
	if err = cmp.Or(err, e); err != nil {
		return nil, "", err
	}
	if dir {
		others, err = copies(ctx, h, last.NodeID, last.CWD, "", nil)
	} else {
		others, err = besides(ctx, h, last.NodeID, nil)
	}
	title, away := plainLabel(feishu.CleanThreadTitle(th.Title), 24), nameOfDevice(ctx, h, last.NodeID)
	switch {
	case err != nil:
		return nil, "", err
	case last.WorktreePath != "":
		why = say.T("「%s」改到一半的文件只在 %s 上，它现在不在线", title, away)
	case kept:
		why = say.T("「%s」改过的文件在 %s 上，它现在不在线", title, away)
	case dir && len(others) == 0:
		why = say.T("「%s」用的目录只在 %s 上，它现在不在线", title, away)
	case dir && th.MissionID != "":
		why = say.T("%s 不在线，这件事的检查要在它上面做", away)
	default:
		return others, "", nil
	}
	way := say.T("或者新开一条说")
	if len(others) > 0 && dir {
		var names []string
		for id := range others {
			names = append(names, nameOfDevice(ctx, h, id))
		}
		if way = say.T("也可以在网页上换到 %s 再发", slices.Min(names)); hearsPlaces(ctx, h) {
			way = say.T("也可以说「换到 %s 接着做」", slices.Min(names))
		}
	}
	return nil, say.T("%s。等它连上后再发一次，%s", why, way), nil
}

// hearsPlaces tells whether a device named in a sentence is understood.
func hearsPlaces(ctx context.Context, h *Hub) bool {
	c := readClassifier(ctx, h)
	return c.On && slices.ContainsFunc(c.Candidates, func(c ClassifierCandidate) bool { return c.Endpoint != "" })
}

// movesOn tells whether a conversation goes to another device by itself with
// what is said next. One that dropped off just now gets the time to come back.
func movesOn(ctx context.Context, h *Hub, last domain.Session) bool {
	if h.nodes.IsOnline(last.NodeID) || time.Since(h.startedAt) < 10*time.Second || !atRest(h, last) {
		return false
	}
	if n, err := h.store.GetNode(ctx, last.NodeID); err == nil && h.now().Sub(n.LastSeenAt) < waitsReturn {
		return false
	}
	others, why, err := heirs(ctx, h, last)
	return err == nil && why == "" && len(others) > 0
}

// whyElsewhere says why a conversation goes on on another device by itself.
func (p *placing) whyElsewhere(ctx context.Context, h *Hub, node string) string {
	if p == nil || p.last == nil || p.tried == 0 {
		return ""
	}
	return say.T("原来的设备 %s 不在线，改在 %s 上接着做", nameOfDevice(ctx, h, p.last.NodeID), node)
}
