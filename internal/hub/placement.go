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
// to. If there is none it says so here, before anything is sent.
func placeTurn(ctx context.Context, h *Hub, req *SendRequest) (spots, error) {
	if req.ThreadID != "" {
		if last, err := h.store.GetLatestSessionByThread(ctx, req.ThreadID); err == nil {
			return nil, moveAlong(ctx, h, req, last)
		}
	}
	may := anyOf(req.Nodes)
	if to := nodeNamed(ctx, h, req.NodeName); to != "" {
		may = anyOf([]domain.NodeID{to})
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
		id = w.ProjectID
	}
	if id != "" {
		return inProject(ctx, h, may, id)
	}
	if req.Repository != nil && may == nil {
		return req.Repository.among(ctx, h)
	}
	return may, nil
}

// moveAlong is for a conversation that goes on. Told to go on elsewhere, it
// works in that device's copy of the repository.
func moveAlong(ctx context.Context, h *Hub, req *SendRequest, last domain.Session) error {
	moved, err := goElsewhere(ctx, h, req, last)
	if err != nil {
		return err
	}
	if to := nodeNamed(ctx, h, req.NodeName); to == "" || to == last.NodeID {
		if err := noteReturn(ctx, h, req, last); err != nil {
			return err
		}
	}
	may := anyOf(req.Nodes)
	if may == nil && req.Repository != nil && given(last.CWD) == "" {
		// If those that have it are away, the executor here can say so.
		may, _ = req.Repository.among(ctx, h)
	}
	if !moved && !may.has(last.NodeID) && atRest(h, last) {
		n, err := h.nodes.SelectNode(ctx, "", "", nil, may)
		if err != nil {
			return err
		}
		req.NodeName = string(n.ID)
	}
	if err := whereItRuns(ctx, h, req, last); err != nil {
		return err
	}
	to := nodeNamed(ctx, h, req.NodeName)
	if to == "" || to == last.NodeID || given(last.CWD) == "" || req.CWD != "" && req.CWD != last.CWD {
		return nil
	}
	dir, err := sameRepository(ctx, h, last.NodeID, last.CWD, to)
	req.CWD = cmp.Or(dir, last.CWD)
	return err
}

// goElsewhere picks another device for a conversation whose own is away, unless
// the owner names one himself. Whether a device is there counts like any other
// condition: only if nothing but that one will do does the sentence have to wait.
func goElsewhere(ctx context.Context, h *Hub, req *SendRequest, last domain.Session) (moved bool, err error) {
	// The page sends along where the conversation is. That is no choice.
	if to := nodeNamed(ctx, h, req.NodeName); to != "" && to != last.NodeID || len(req.Nodes) > 0 || h.nodes.IsOnline(last.NodeID) || !atRest(h, last) {
		return false, nil
	}
	if err := waitForReturn(ctx, h, req, last.NodeID); err != nil || h.nodes.IsOnline(last.NodeID) {
		return false, err
	}
	th, err := h.store.GetThread(ctx, last.ThreadID)
	if err != nil || th.MissionID != "" { // the checks of a goal look at the device it was worked on
		return false, err
	}
	title, away := plainLabel(cleanThreadTitle(th.Title), 24), nameOfDevice(ctx, h, last.NodeID)
	if last.WorktreePath != "" {
		return false, unfit{say.T("「%s」改到一半的文件只在 %s 上，它现在不在线。等它连上后再发一次，或者新开一条说", title, away)}
	}
	// What it changed there is nowhere else, unless somebody saw to that. The same
	// repository on another device would be worked on as if none of it was done.
	kept, err := wroteThere(ctx, h, last)
	if err != nil {
		return false, err
	}
	if kept {
		return false, unfit{say.T("「%s」改过的文件在 %s 上，它现在不在线。等它连上后再发一次，或者新开一条说", title, away)}
	}
	may, err := successors(ctx, h, last)
	if err == nil && may == nil && req.Repository != nil {
		may, err = req.Repository.among(ctx, h)
	}
	if err != nil {
		return false, err
	}
	delete(may, last.NodeID)
	if may != nil && len(may) == 0 {
		return false, unfit{say.T("「%s」用的目录只在 %s 上，它现在不在线。等它连上后再发一次，或者新开一条说", title, away)}
	}
	n, err := h.nodes.SelectNode(ctx, "", cmp.Or(req.Harness, last.Harness), req.Labels, may)
	if err != nil && req.Harness == "" {
		if n, err = h.nodes.SelectNode(ctx, "", "", req.Labels, may); err == nil && req.Tier == "" {
			req.Harness = chooseDefaultHarness(n.Harnesses)
		}
	}
	if err != nil {
		return false, nil // whoever chooses the device says that none is there
	}
	req.NodeName, req.CWD = string(n.ID), cmp.Or(may[n.ID].dir, req.CWD)
	req.executorSwitchReason = say.T(" %s 不在线，换到了 %s ", away, n.Name)
	return true, noteLeft(ctx, h, last)
}

// sameRepository finds a directory of one device on another one, if a project
// links both to the same repository or both were found to have a copy of it.
func sameRepository(ctx context.Context, h *Hub, from domain.NodeID, dir string, to domain.NodeID) (string, error) {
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
			found[id] = spot{s.dir, &info}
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
		return unfit{say.T("%s。%s 不在线，没法查。核对一下目录，或者等它连上后再发一次", what, strings.Join(away, say.T("、")))}
	}
	return say.Errorf("%s。核对一下目录再发一次", what)
}

// inProject limits work to the devices that hold a project. If one of its
// repositories is the main one, that counts, and otherwise the first that is
// within reach. A project without directories may be worked on anywhere.
func inProject(ctx context.Context, h *Hub, may spots, id string) (spots, error) {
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
	// Alex commits what it does in a hosted project, and only on that device.
	hosted, err := h.store.HostedProjects(ctx)
	if err != nil {
		return nil, err
	}
	for _, o := range hosted {
		if o.ID == id && may.has(o.NodeID) {
			folders = []store.ProjectFolder{{NodeID: o.NodeID, Path: o.Repository}}
		}
	}
	for _, r := range p.Repositories {
		main := func(f store.ProjectFolder) bool { return f.RepositoryID == r.ID && may.has(f.NodeID) }
		if r.Primary && slices.ContainsFunc(folders, main) {
			folders = slices.DeleteFunc(slices.Clone(folders), func(f store.ProjectFolder) bool { return !main(f) })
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
	switch {
	case len(at) > 0:
		return at, nil
	case len(away) > 0:
		return nil, unfit{say.T("「%s」的目录在 %s 上，它现在不在线。等它连上后再发一次", p.Name, strings.Join(away, say.T("、")))}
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
			at[n.ID] = spot{dir: cmp.Or(dir, sess.CWD)}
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
// directory that nobody knows to be anywhere else.
func defaultNode(ctx context.Context, h *Hub, cwd string, runs domain.HarnessKind, among spots) domain.NodeID {
	id := nodeNamed(ctx, h, h.GetRuntimeConfig(ctx).DefaultNode)
	if id == "" || !among.has(id) {
		return ""
	}
	s := among[id]
	if given(cwd) != "" && (s.info == nil || s.info.Exists == nil) {
		return id
	}
	n, err := h.store.GetNode(ctx, id)
	if err != nil || !h.nodes.IsOnline(id) || runs != "" && !IsHarnessReady(n, runs) || !h.slots.spare(id) {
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
	return "running", say.T("正在执行")
}

const deviceTurnsKey = "device_turns"

// deviceTurns is how many turns the owner lets each device run at once. Devices
// left at the usual number are not in it.
func deviceTurns(ctx context.Context, h *Hub) map[domain.NodeID]int {
	caps := map[domain.NodeID]int{}
	raw, _ := h.store.GetSystemState(ctx, deviceTurnsKey)
	_ = json.Unmarshal([]byte(raw), &caps)
	return caps
}

func setDeviceTurns(ctx context.Context, h *Hub, node domain.NodeID, turns int) error {
	if turns < 1 || turns > maxTurnsPerDevice {
		return say.Errorf("同时做几件要在 1 到 %d 之间", maxTurnsPerDevice)
	}
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	caps := deviceTurns(ctx, h)
	caps[node] = turns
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
