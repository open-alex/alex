package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// spots are the devices that may do a piece of work, each with the directory it
// would work in there. nil means that any device may, in no particular one.
type spots map[domain.NodeID]spot

type spot struct {
	dir  string
	info *protocol.WorkdirInfo // what the device found there, if it was asked

	spare *spareRepo // it gets a directory of this repository there first
}

func (s spots) has(id domain.NodeID) bool {
	_, ok := s[id]
	return s == nil || ok
}

// anyOf limits work to these devices and leaves the directory open. Nothing
// named limits nothing.
func anyOf(ids []domain.NodeID) spots {
	if len(ids) == 0 {
		return nil
	}
	s := spots{}
	for _, id := range ids {
		s[id] = spot{}
	}
	return s
}

// nodeNamed is the device a request asks for, by its name or its ID.
func nodeNamed(ctx context.Context, h *Hub, name string) domain.NodeID {
	name = strings.TrimSpace(name)
	if strings.EqualFold(name, "auto") {
		return ""
	}
	if n, err := h.store.GetNodeByName(ctx, name); name != "" && err == nil {
		return n.ID
	}
	return domain.NodeID(name)
}

func given(cwd string) string {
	if cwd = strings.TrimSpace(cwd); cwd == "." {
		return ""
	}
	return cwd
}

// placeTurn goes by what is certain about where a turn runs. A conversation
// stays where it is, unless it was told to move. New work goes to a device that
// has the directory it was given, or to one that holds the project it belongs
// to. If there is none it says so here, before anything is sent. What a scheduled
// task says is new work, whatever conversation it goes on in.
func placeTurn(ctx context.Context, h *Hub, req *SendRequest) (spots, error) {
	if req.home != nil && req.home.checked != nil {
		v := req.home.checked
		if req.transfer == nil || req.transfer.ScopeSnapshot == "" || req.transfer.ScopeSnapshot != v.snapshot ||
			req.PermissionMode != domain.PermPlan || req.ProjectID != v.project || req.CWD != v.folder.Path || !h.nodes.IsOnline(v.folder.NodeID) {
			return nil, store.ErrStaleControl
		}
		return spots{v.folder.NodeID: {dir: v.folder.Path, info: &v.info}}, nil
	}
	home := req.home != nil && req.home.project.ID != ""
	if req.ThreadID != "" && req.firing == nil && (req.home == nil || !req.home.begins) {
		if last, err := h.store.GetLatestSessionByThread(ctx, req.ThreadID); err == nil {
			if last, err = goesOnIn(ctx, h, *req, last); err == nil {
				err = moveAlong(ctx, h, req, last)
			}
			if err != nil {
				return nil, err
			}
			if at, e := spareContinuation(ctx, h, req, last); at != nil || e != nil {
				return at, e
			}
			if at, err := mappedDirectory(ctx, h, req, last); at != nil || err != nil {
				return at, err
			}
			return goesOn(ctx, h, req, last)
		}
	}
	may := anyOf(req.Nodes)
	if to := nodeNamed(ctx, h, req.NodeName); to != "" {
		may = anyOf([]domain.NodeID{to})
	}
	if home {
		return req.home.inHosted(ctx, h, may)
	}
	if dir := given(req.CWD); dir != "" {
		return whoHas(ctx, h, may, dir)
	}
	id := req.ProjectID
	if id == "" && req.MissionID != "" {
		w, err := h.store.MissionWorkspace(ctx, req.MissionID, 0)
		if err != nil {
			return nil, err
		}
		if w.CWD != "" && may.has(w.Node) {
			return whoHas(ctx, h, anyOf([]domain.NodeID{w.Node}), w.CWD)
		}
		id = w.ProjectID
	}
	if id == "" && req.Repository != nil && may == nil {
		return req.Repository.among(ctx, h)
	}
	if id == "" && (req.firing == nil || req.ThreadID == "" || req.CWD != "") {
		return may, nil
	}
	if id == "" {
		last, err := h.store.GetLatestSessionByThread(ctx, req.ThreadID)
		if err == nil {
			last, err = goesOnIn(ctx, h, *req, last)
		}
		if err == nil {
			err = moveAlong(ctx, h, req, last)
			if err == nil {
				if at, e := mappedDirectory(ctx, h, req, last); at != nil || e != nil {
					return at, e
				}
			}
		}
		if err != nil || may != nil {
			return may, err
		}
		return successors(ctx, h, last)
	}
	hosted, err := h.store.HostedProjects(ctx)
	if err != nil {
		return nil, err
	}
	// Alex commits what it does in a hosted project, and only on that device.
	k := slices.IndexFunc(hosted, func(p store.HostedProject) bool { return p.ID == id && may.has(p.NodeID) })
	if k < 0 || req.home == nil {
		return inProject(ctx, h, may, id, req.MissionID == "" && req.firing == nil)
	}
	req.home.project, req.home.named = hosted[k], true
	return req.home.inHosted(ctx, h, may)
}

// moveAlong is for a conversation that goes on. Told to go on elsewhere, it
// works in that device's copy of the repository.
func moveAlong(ctx context.Context, h *Hub, req *SendRequest, last domain.Session) error {
	may := anyOf(req.Nodes)
	if may == nil && req.Repository != nil && given(last.CWD) == "" {
		// If those that have it are away, the executor here can say so.
		may, _ = req.Repository.among(ctx, h)
	}
	if !req.PickedNode && !may.has(last.NodeID) && atRest(h, last) {
		n, err := h.nodes.SelectNode(ctx, "", req.Harness, req.Labels, may)
		if err != nil {
			return err
		}
		req.NodeName = string(n.ID)
	}
	return whereItRuns(ctx, h, req, last)
}

// mappedDirectory runs after the spare checkout path has had a chance to
// supply a verified location. A repeated absolute path never identifies a repo.
func mappedDirectory(ctx context.Context, h *Hub, req *SendRequest, last domain.Session) (spots, error) {
	to := nodeNamed(ctx, h, req.NodeName)
	if to == "" || to == last.NodeID || req.CWD == "." || req.switchedFrom != "" {
		return nil, nil
	}
	// A directory typed for the destination is an explicit new binding. Old
	// clients repeat the previous path and do not identify its device.
	if req.CWD != "" && (nodeNamed(ctx, h, req.CWDNode) == to || req.CWDNode == "" && req.CWD != last.CWD && len(req.Nodes) == 0) {
		return nil, nil
	}
	source := cmp.Or(req.CWD, last.CWD)
	if given(source) == "" {
		return nil, nil
	}
	at, different, err := checkoutOn(ctx, h, last, source, to)
	if err != nil {
		return nil, err
	}
	if at.dir == "" {
		none := say.Errorf("%s 上没有找到与 %s 对应的仓库目录。", nameOfDevice(ctx, h, to), source)
		if req.firing == nil {
			return nil, chooseHost(ctx, h, *req, last, none, last.NodeID, to)
		}
		// The owner chose the device when he set the task, and nobody is there to
		// be asked now. What has the same path there is what he meant, unless it
		// is seen to be another repository.
		if at, err = samePathOn(ctx, h, last, source, to); err != nil || at.dir == "" {
			return nil, cmp.Or(err, none)
		}
	}
	if different {
		req.executorSwitchReason = say.T("换了设备，两边的分支、提交或本地改动不一致，未同步工作区")
	}
	req.CWD = at.dir
	return spots{to: at}, nil
}

// The inventory authorizes the mapping. Newer devices can also catch a
// replaced checkout and tell us if a handoff would see different files.
func checkoutOn(ctx context.Context, h *Hub, last domain.Session, source string, to domain.NodeID) (spot, bool, error) {
	dir, err := sameRepository(ctx, h, last.NodeID, source, to)
	if err != nil || dir == "" {
		return spot{}, false, err
	}
	there, err := probeDirectory(ctx, h.nodes, to, dir, true)
	if err != nil || there.Missing() || there.Checkout != nil && there.GitRoot == "" {
		return spot{}, false, nil
	}
	at := spot{dir: dir, info: &there}
	if there.Checkout == nil || !h.nodes.IsOnline(last.NodeID) {
		return at, false, nil
	}
	here, err := probeDirectory(ctx, h.nodes, last.NodeID, source, true)
	if err != nil || here.Missing() {
		return spot{}, false, nil
	}
	a, b := here.Checkout, there.Checkout
	if a == nil {
		return at, false, nil
	}
	if here.GitRoot == "" || a.Remote != b.Remote {
		return spot{}, false, nil
	}
	return at, a.Dirty || b.Dirty || a.Branch != b.Branch || a.Head != b.Head || last.WorktreePath != "", nil
}

// samePathOn is that directory on another device, unless it is not there or both
// are known to be checkouts of different repositories.
func samePathOn(ctx context.Context, h *Hub, last domain.Session, dir string, to domain.NodeID) (spot, error) {
	there, err := probeDirectory(ctx, h.nodes, to, dir, true)
	if err != nil {
		return spot{}, fmt.Errorf("inspect workdir: %w", err)
	}
	if there.Missing() {
		return spot{}, nil
	}
	if there.Checkout != nil && h.nodes.IsOnline(last.NodeID) {
		here, err := probeDirectory(ctx, h.nodes, last.NodeID, dir, true)
		if err == nil && !here.Missing() && here.Checkout != nil && here.Checkout.Remote != there.Checkout.Remote {
			return spot{}, nil
		}
	} else if there.Checkout != nil {
		was := knownRemote(ctx, h, last.NodeID, dir)
		if was != "" && was != there.Checkout.Remote {
			return spot{}, nil
		}
	}
	return spot{dir: dir, info: &there}, nil
}

// knownRemote is where the repository of a directory comes from, as the device that is
// away by now last said.
func knownRemote(ctx context.Context, h *Hub, node domain.NodeID, dir string) (remote string) {
	known, _ := h.repoState(ctx)
	for _, row := range known.Nodes {
		for _, c := range row.Data.Copies {
			if row.Node == node && strings.HasPrefix(dir+"/", c.Path+"/") {
				remote = c.Remote
			}
		}
	}
	return remote
}

// sameRepository finds a directory of one device on another one, if a project
// links both to the same repository or both were found to have a copy of it.
func sameRepository(ctx context.Context, h *Hub, from domain.NodeID, dir string, to domain.NodeID) (string, error) {
	if w, ok := spareWorkAt(ctx, h, from, dir); ok {
		if to != w.Home || w.Handoff != "" {
			return "", nil
		}
		return w.HomeDir + strings.TrimPrefix(dir, w.Dir), nil
	}
	projects, err := h.store.ListProjects(ctx)
	for _, p := range projects {
		for _, f := range p.Folders {
			rest, inside := strings.CutPrefix(dir+"/", f.Path+"/")
			if f.NodeID != from || f.RepositoryID == "" || !inside {
				continue
			}
			for _, g := range p.Folders {
				if g.NodeID == to && g.RepositoryID == f.RepositoryID {
					return strings.TrimSuffix(g.Path+"/"+rest, "/"), nil
				}
			}
		}
	}
	if err != nil {
		return "", err
	}
	known, err := h.repoState(ctx)
	for _, g := range known.groups() {
		for _, f := range g.Locations {
			rest, inside := strings.CutPrefix(dir+"/", f.Path+"/")
			if f.Node != from || !inside {
				continue
			}
			for _, c := range g.Locations {
				if c.Node == to && !c.DiscoveryOnly {
					return strings.TrimSuffix(c.Path+"/"+rest, "/"), nil
				}
			}
		}
	}
	return "", err
}

// look asks devices at once what they find in a directory.
func look(ctx context.Context, h *Hub, at spots) (found spots, failed error) {
	defer during(ctx, tookDirectory)() // once for all of them
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	found = spots{}
	var mu sync.Mutex
	var all sync.WaitGroup
	for id, s := range at {
		all.Go(func() {
			info, err := h.nodes.workdirInfo(ctx, id, s.dir)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed = cmp.Or(failed, err)
				return
			}
			found[id] = spot{dir: s.dir, info: &info}
		})
	}
	all.Wait()
	return found, failed
}

// whoHas limits work to the devices that have the directory. One that cannot
// tell stays in only while none is known to have it.
func whoHas(ctx context.Context, h *Hub, may spots, dir string) (spots, error) {
	nodes, err := h.store.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	at := spots{}
	var without, away []string
	for _, n := range nodes {
		switch {
		case !may.has(n.ID):
		case h.nodes.IsOnline(n.ID):
			at[n.ID] = spot{dir: dir}
			without = append(without, n.Name)
		default:
			away = append(away, n.Name)
		}
	}
	if len(at) == 0 {
		return may, nil // choosing a device tells why there is none
	}
	found, failed := look(ctx, h, at)
	have, maybe := spots{}, spots{}
	for id, s := range found {
		switch {
		case s.info.Exists == nil:
			maybe[id] = s
		case *s.info.Exists:
			s.dir = spelledOut(dir, *s.info)
			have[id] = s
		}
	}
	switch {
	case len(have) > 0:
		return have, nil
	case len(maybe) > 0:
		return maybe, nil
	case failed != nil:
		return nil, fmt.Errorf("inspect workdir: %w", failed)
	}
	return nil, noSuchDir(without, away, dir)
}

func noSuchDir(without, away []string, dir string) error {
	what := say.T("%d 台设备上都没有这个目录：%s", len(without), dir)
	switch len(without) {
	case 1:
		what = say.T("%s 上没有这个目录：%s", without[0], dir)
	case 2:
		what = say.T("两台设备上都没有这个目录：%s", dir)
	}
	if len(away) > 0 {
		return unfit{why: say.T("%s。%s 不在线，没法查。核对一下目录，或者等它连上后再发一次", what, strings.Join(away, say.T("、")))}
	}
	return say.Errorf("%s。核对一下目录再发一次", what)
}

// inProject limits work to the devices that hold a project. If one of its
// repositories is the main one, that counts, and otherwise the first that is
// within reach. A project without directories may be worked on anywhere. With
// spares, the devices count too that the owner lets have a directory of their own.
func inProject(ctx context.Context, h *Hub, may spots, id string, spares bool) (spots, error) {
	projects, err := h.store.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	k := slices.IndexFunc(projects, func(p store.Project) bool { return p.ID == id })
	if k < 0 {
		return nil, say.Errorf("这个项目已经不在了。刷新页面，再发一次")
	}
	p := projects[k]
	folders := p.Folders
	if len(folders) == 0 {
		return may, nil
	}
	var elsewhere []spareRepo
	if spares {
		elsewhere = sparesOf(ctx, h, p)
	}
	for _, r := range p.Repositories {
		main := func(f store.ProjectFolder) bool { return f.RepositoryID == r.ID && may.has(f.NodeID) }
		other := func(s spareRepo) bool { return s.ID != r.ID }
		if r.Primary && (slices.ContainsFunc(folders, main) || slices.ContainsFunc(elsewhere, func(s spareRepo) bool {
			return !other(s) && slices.ContainsFunc(s.ready(ctx, h), may.has)
		})) {
			folders = slices.DeleteFunc(slices.Clone(folders), func(f store.ProjectFolder) bool { return !main(f) })
			elsewhere = slices.DeleteFunc(elsewhere, other)
		}
	}
	at := spots{}
	first := ""
	var held, away []string
	name := func(id domain.NodeID) string {
		if n, err := h.store.GetNode(ctx, id); err == nil {
			return n.Name
		}
		return string(id)
	}
	for _, f := range folders {
		n := name(f.NodeID)
		if !slices.Contains(held, n) {
			held = append(held, n)
		}
		switch {
		case !may.has(f.NodeID):
		case !h.nodes.IsOnline(f.NodeID):
			if !slices.Contains(away, n) {
				away = append(away, n)
			}
		case len(at) == 0:
			first, at[f.NodeID] = f.RepositoryID, spot{dir: f.Path}
		case f.RepositoryID == first && at[f.NodeID].dir == "":
			at[f.NodeID] = spot{dir: f.Path}
		}
	}
	for _, s := range elsewhere {
		if len(at) > 0 && first != s.ID {
			continue
		}
		for _, n := range s.ready(ctx, h) {
			if _, has := at[n]; !has && may.has(n) {
				first, at[n] = s.ID, spot{spare: &s}
			}
		}
	}
	switch {
	case len(at) > 0:
		return at, nil
	case len(away) > 0:
		return nil, unfit{why: say.T("「%s」的目录在 %s 上，它现在不在线。等它连上后再发一次", p.Name, strings.Join(away, say.T("、")))}
	}
	return nil, say.Errorf("你要用的设备上没有「%s」的目录，它在 %s 上。换到那台，或者先在项目里加上目录", p.Name, strings.Join(held, say.T("、")))
}

// holds tells whether a project has a directory on one of these devices.
func holds(ctx context.Context, h *Hub, id string, on []domain.NodeID) bool {
	projects, _ := h.store.ListProjects(ctx)
	return slices.ContainsFunc(projects, func(p store.Project) bool {
		return p.ID == id && slices.ContainsFunc(p.Folders, func(f store.ProjectFolder) bool { return slices.Contains(on, f.NodeID) })
	})
}

// successors are the devices that could go on with a turn: those that have the
// directory it works in.
func successors(ctx context.Context, h *Hub, sess domain.Session) (spots, error) {
	if given(sess.CWD) == "" {
		return nil, nil
	}
	nodes, err := h.store.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	at := spots{}
	for _, n := range nodes {
		if n.ID != sess.NodeID && h.nodes.IsOnline(n.ID) {
			dir, err := sameRepository(ctx, h, sess.NodeID, sess.CWD, n.ID)
			if err != nil {
				return nil, err
			}
			if dir != "" {
				at[n.ID] = spot{dir: dir}
			}
		}
	}
	found, _ := look(ctx, h, at) // one that does not answer cannot take over
	maps.DeleteFunc(found, func(_ domain.NodeID, s spot) bool { return s.info.Missing() })
	found[sess.NodeID] = spot{dir: sess.CWD}
	return found, nil
}

// workplace looks at the directory a turn is about to use and returns where it
// starts. Turns that write outside a repository take a lock on the directory,
// those in one share its root.
func workplace(ctx context.Context, h *Hub, req SendRequest, node domain.Node, cwd string, known spot) (start, workdir, lock string, err error) {
	if cwd == "." {
		return cwd, cwd, "", nil
	}
	reads := req.PermissionMode == domain.PermPlan
	info := protocol.WorkdirInfo{}
	if known.info != nil {
		info = *known.info
	} else if info, err = h.nodes.workdirInfo(ctx, node.ID, cwd); reads {
		err = nil
	}
	if err = cmp.Or(err, stoppedBefore(ctx, h, req.switchedFrom)); err != nil { // the look may have taken seconds
		return "", "", "", fmt.Errorf("inspect workdir: %w", err)
	}
	if info.Missing() {
		return "", "", "", noSuchDir([]string{node.Name}, nil, cwd)
	}
	cwd = spelledOut(cwd, info)
	switch {
	case reads:
		return cwd, cwd, "", nil
	case info.GitRoot == "":
		return cwd, cwd, WorkdirLockKey(node.ID, info.Dir), nil
	}
	return cwd, info.GitRoot, "", nil
}

// spelledOut is a directory the way its device writes it, if it was given with
// a ~. Each device has a home of its own.
func spelledOut(dir string, info protocol.WorkdirInfo) string {
	if strings.HasPrefix(dir, "~") && info.Exists != nil {
		return info.Dir
	}
	return dir
}

// defaultNode is the device the owner picked for work that names none. Work it
// cannot do or has no room for goes to whichever can, unless it is tied to a
// directory that nobody knows to be anywhere else. Half in use, it also leaves
// the work to one that has much less to do.
func defaultNode(ctx context.Context, h *Hub, cwd string, runs domain.HarnessKind, among spots) domain.NodeID {
	nodes, _ := h.nodes.byLoad(ctx)
	return choices{config: h.GetRuntimeConfig(ctx), nodes: nodes}.defaultNode(h, cwd, runs, among)
}

func (c choices) defaultNode(h *Hub, cwd string, runs domain.HarnessKind, among spots) domain.NodeID {
	id, nodes := domain.NodeID(c.config.DefaultNode), c.nodes
	k := slices.IndexFunc(nodes, func(n domain.Node) bool { return n.ID == id || n.Name == string(id) })
	if k >= 0 {
		id = nodes[k].ID
	}
	if id == "" || !among.has(id) {
		return ""
	}
	s := among[id]
	if given(cwd) != "" && (s.info == nil || s.info.Exists == nil) {
		return id
	}
	if k < 0 || !h.nodes.IsOnline(id) || runs != "" && !IsHarnessReady(nodes[k], runs) || !h.slots.spare(id) {
		return ""
	}
	if pressure(nodes[k]) < 0.5 {
		return id
	}
	if slices.ContainsFunc(nodes, func(n domain.Node) bool {
		return n.ID != id && among.has(n.ID) && h.nodes.IsOnline(n.ID) && (runs == "" || IsHarnessReady(n, runs)) && pressure(n) <= pressure(nodes[k])/2
	}) {
		return ""
	}
	return id
}

// whereAt says where the turn of a conversation is that has not ended yet, in
// words the owner sees wherever the task is shown.
func whereAt(ctx context.Context, h *Hub, th domain.Thread) (state, text string) {
	sess, err := h.store.GetLatestSessionByThread(ctx, th.ID)
	if err != nil {
		return "running", say.T("正在执行")
	}
	if sess.Status == domain.SessionDetachedExternal && !stillAtIt(ctx, h, sess) {
		return "in_terminal", say.T(untilHandedBack)
	}
	n, held := h.slots.place(sess.NodeID, sess.ID)
	away, started := offline(ctx, h, sess.NodeID), th.Status != "queued" && n == 0
	switch {
	case away != "" && started:
		return "offline", say.T("%s，还不知道做到哪了", away)
	case away != "":
		return "offline", say.T("%s，回来后再开始", away)
	case held:
		return "queued", say.T("等同一目录里的另一件做完")
	case n > 0:
		return "queued", say.T("排队中，第 %d 个", n)
	}
	if owed, err := h.store.OwedAnswers(ctx, sess.ID); err == nil && len(owed) > 0 {
		switch owed[0].Status {
		case domain.ApprovalApproved:
			return "answered", say.T("已批准，等设备确认")
		case domain.ApprovalExpired:
			return "answered", say.T("请求已过期，等设备确认")
		}
		return "answered", say.T("已拒绝，等设备确认")
	}
	return "running", say.T("正在执行")
}

const deviceTurnsKey = "device_turns"

// deviceTurns is how many turns the owner lets each device run at once. Devices
// left at the usual number are not in it.
func deviceTurns(ctx context.Context, h *Hub) map[domain.NodeID]int {
	caps := map[domain.NodeID]int{}
	raw, _ := h.store.GetSystemState(ctx, deviceTurnsKey)
	if json.Unmarshal([]byte(raw), &caps) != nil || caps == nil {
		return map[domain.NodeID]int{}
	}
	return caps
}

func setDeviceTurns(ctx context.Context, h *Hub, node domain.NodeID, turns int) error {
	if turns < 0 || turns > maxTurnsPerDevice {
		return say.Errorf("同时做几件要在 1 到 %d 之间", maxTurnsPerDevice)
	}
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	caps := deviceTurns(ctx, h)
	if turns == 0 {
		delete(caps, node)
	} else {
		caps[node] = turns
	}
	raw, err := json.Marshal(caps)
	if err == nil {
		err = h.store.SetSystemState(ctx, deviceTurnsKey, string(raw))
	}
	if err != nil {
		return err
	}
	h.slots.SetCaps(caps)
	if h.nodes.IsOnline(node) {
		for _, turn := range h.slots.Next(node) {
			h.dispatchPromoted(context.WithoutCancel(ctx), turn)
		}
	}
	return nil
}
