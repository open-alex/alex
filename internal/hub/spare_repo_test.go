package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// spareDesk is a project whose repository is on mac only, and a second device that
// may work on it too. steps are what the devices were asked for.
type spareDesk struct {
	h           *Hub
	mac, far    *stopDevice
	id          string
	mu          sync.Mutex
	steps       []string
	commits     int
	dirty       int
	broken      bool
	unreachable bool
	syncResult  *protocol.SpareRepoResult
}

func (d *spareDesk) did() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.steps, " ")
}

func newSpareDesk(t *testing.T) *spareDesk {
	d := &spareDesk{}
	d.h, d.mac, d.far = twoDevices(t)
	for _, dev := range []*stopDevice{d.mac, d.far} {
		dev.drop()
		dev.git, dev.version = true, "3.0.9"
		dev.answer = func(msg protocol.WireMessage) any {
			if msg.Method != protocol.MethodSpareRepo {
				return nil
			}
			var q protocol.SpareRepoRequest
			_ = json.Unmarshal(msg.Params, &q)
			d.mu.Lock()
			defer d.mu.Unlock()
			d.steps = append(d.steps, dev.short()+":"+q.Step)
			head := strings.Repeat("a", 40)
			switch q.Step {
			case protocol.SpareUpdate:
				if d.unreachable && q.Token == "" {
					return &protocol.WireError{Code: -32003, Message: "remote unavailable"}
				}
				return protocol.SpareRepoResult{Head: head, Branch: "main"}
			case protocol.SpareOpen:
				if d.broken {
					return &protocol.WireError{Code: -32003, Message: "disk full"}
				}
				dir := "/spare/" + q.Key + "/todo"
				dev.mu.Lock()
				dev.dirs = append(dev.dirs, dir)
				dev.mu.Unlock()
				return protocol.SpareRepoResult{Head: head, Branch: "alex/" + q.Key, Dir: dir}
			case protocol.SpareSync:
				if d.syncResult != nil {
					return *d.syncResult
				}
				return protocol.SpareRepoResult{Head: head, Problem: "无法确认是私有仓库"}
			case protocol.SparePack:
				if q.Tip {
					return protocol.SpareRepoResult{Head: head, Branch: "main", Commits: 1, Token: "base", Ref: "refs/alex/pack/base", Size: 3}
				}
				if d.commits == 0 {
					return protocol.SpareRepoResult{Head: head, Dirty: d.dirty}
				}
				n := d.commits
				d.commits = 0
				return protocol.SpareRepoResult{Head: strings.Repeat("b", 40), Dirty: d.dirty, Commits: n, Token: "p1", Ref: "refs/alex/pack/p1", Size: 3}
			case protocol.SpareRead:
				return protocol.SpareRepoResult{Data: []byte("abc")}
			case protocol.SpareTake:
				return protocol.SpareRepoResult{Branch: q.Branch}
			}
			return protocol.SpareRepoResult{}
		}
	}
	d.mac.connect()
	d.far.connect()
	remote := "example.com/me/todo"
	d.id = project(t, d.h, "待办", store.ProjectFolder{NodeID: d.mac.id, Path: "/work/near", VCS: "git", GitRoot: "/work/near", Remote: remote, RepositoryID: checkout("/work/near", remote).ID(d.mac.id)})
	onRecord(t, d.h, map[*stopDevice][]protocol.RepositoryIdentity{d.mac: {checkout("/work/near", remote)}})
	return d
}

func (d *stopDevice) short() string {
	if strings.HasSuffix(string(d.id), "mac") {
		return "mac"
	}
	return "far"
}

func (d *spareDesk) project(t *testing.T) store.Project {
	t.Helper()
	all, err := d.h.store.ListProjects(t.Context())
	k := slices.IndexFunc(all, func(p store.Project) bool { return p.ID == d.id })
	if err != nil || k < 0 {
		t.Fatal(k, err)
	}
	return all[k]
}

func (d *spareDesk) repo(t *testing.T) spareRepo {
	t.Helper()
	return spareRepos(d.project(t))[0]
}

func (d *spareDesk) allow(t *testing.T) spareRepo {
	t.Helper()
	if err := saveSpares(t.Context(), d.h, d.repo(t), spareChoice{Nodes: []domain.NodeID{d.far.id}}); err != nil {
		t.Fatal(err)
	}
	s, ok := spareCalled(t.Context(), d.h, func(s spareRepo) bool { return s.Project == d.id })
	if !ok {
		t.Fatal("the project has no repository to spare")
	}
	s.refresh(t.Context(), d.h)
	return s
}

func (d *spareDesk) say(t *testing.T, words string) {
	t.Helper()
	chat(t, d.h, words, map[string]string{"project_id": d.id})
}

func TestProjectWorkLeavesABusyHome(t *testing.T) {
	d := newSpareDesk(t)
	d.h.slots.cap = 4
	for i := range 2 {
		d.say(t, "占着")
		d.mac.dispatched(i + 1)
	}
	// Nobody else may have it, so all of it stays at home however busy that is.
	d.say(t, "占着")
	d.mac.dispatched(3)
	d.allow(t)
	d.say(t, "改一下")
	cmd := d.far.dispatched(1)
	if !strings.HasPrefix(cmd.CWD, "/spare/") || !strings.Contains(cmd.LedgerBlock, "单独准备的目录") {
		t.Fatalf("%s\n%s", cmd.CWD, cmd.LedgerBlock)
	}
	d.mu.Lock()
	d.commits, d.dirty = 2, 1
	d.mu.Unlock()
	d.far.answers(cmd, "改好了")
	waitForCondition(t, 5*time.Second, func() bool {
		v := openThread(t, d.h, cmd.ThreadID)
		return strings.Contains(v.said(), "2 个提交送回了 mac，在分支 alex/") && strings.Contains(v.said(), "还有 1 个文件没有提交")
	}, "the owner is not told where the commits are")
	// What follows goes on in the same directory.
	chat(t, d.h, "再改一下", map[string]string{"thread_id": string(cmd.ThreadID)})
	if next := d.far.dispatched(2); next.CWD != cmd.CWD {
		t.Fatalf("%s and then %s", cmd.CWD, next.CWD)
	}
}

func TestIdleHomeKeepsItsWork(t *testing.T) {
	d := newSpareDesk(t)
	d.allow(t)
	d.say(t, "改一下")
	if cmd := d.mac.dispatched(1); cmd.CWD != "/work/near" {
		t.Fatal(cmd.CWD)
	}
	d.far.none(t)
}

func TestSpareThatFailsLeavesTheWorkAtHome(t *testing.T) {
	d := newSpareDesk(t)
	d.h.slots.cap = 2
	d.say(t, "占着")
	d.mac.dispatched(1)
	s := d.allow(t)
	d.mu.Lock()
	d.broken = true
	d.mu.Unlock()
	d.say(t, "改一下")
	cmd := d.mac.dispatched(2)
	if v := openThread(t, d.h, cmd.ThreadID); !strings.Contains(v.said(), "macbook-pro 上没能准备好「todo」的代码") {
		t.Fatal(v.said())
	}
	d.far.none(t)
	if len(s.ready(t.Context(), d.h)) != 0 {
		t.Error("it is still taken for ready")
	}
}

func TestSpareWorksWhileTheHomeIsAway(t *testing.T) {
	d := newSpareDesk(t)
	d.allow(t)
	d.mac.drop()
	waitForCondition(t, 5*time.Second, func() bool { return !d.h.nodes.IsOnline(d.mac.id) }, "mac is still there")
	d.say(t, "改一下")
	if cmd := d.far.dispatched(1); !strings.HasPrefix(cmd.CWD, "/spare/") {
		t.Fatal(cmd.CWD)
	}
}

// The sentence did not say what it is about, so the executor asks for the repository.
func TestExecutorGetsTheRepositoryWhereItIs(t *testing.T) {
	d := newSpareDesk(t)
	d.allow(t)
	chat(t, d.h, "这页太丑了，改一下", map[string]string{"node": "macbook-pro"})
	cmd := d.far.dispatched(1)
	out, refused := calls(t, d.h, cmd, goToRepositoryTool, map[string]any{"name": "todo"})
	dir, _ := out["dir"].(string)
	if note, _ := out["note"].(string); !strings.Contains(note, "从 main 的 ") || !strings.Contains(note, "提交送回 mac 的同名分支") || !strings.Contains(note, "要上线时，才先提交") {
		t.Errorf("the executor is not told how its work gets home and live: %s", note)
	}
	if here := devicesFor(t.Context(), d.h, d.far.id)[string(d.far.id)]; !strings.Contains(here, "的代码在这台也备好了") {
		t.Errorf("the list sends it away for what it can have here: %s", here)
	}
	if refused != "" || !strings.HasPrefix(dir, "/spare/") {
		t.Fatalf("%v %s", out, refused)
	}
	if again, _ := calls(t, d.h, cmd, goToRepositoryTool, map[string]any{"name": "todo"}); again["dir"] != dir {
		t.Fatalf("%v and then %v", dir, again)
	}
	// Going home takes the commits along, and nothing that is not committed is left.
	d.mu.Lock()
	d.commits, d.dirty = 1, 1
	d.mu.Unlock()
	home := map[string]any{"name": "todo", "device": "mac"}
	if _, refused = calls(t, d.h, cmd, goToRepositoryTool, home); !strings.Contains(refused, "还有 1 个文件没有提交") {
		t.Fatal(refused)
	}
	d.mu.Lock()
	d.dirty = 0
	d.mu.Unlock()
	if _, refused = calls(t, d.h, cmd, goToRepositoryTool, home); refused != "" {
		t.Fatal(refused)
	}
	d.far.answers(cmd, "提交好了，回去上线")
	if next := d.mac.dispatched(1); next.CWD != "/work/near" || !strings.Contains(next.UserPrompt, "[带回的提交]") {
		t.Fatalf("%s\n%s", next.CWD, next.UserPrompt)
	}
	if !strings.Contains(d.did(), "far:pack far:read mac:write mac:take") {
		t.Error(d.did())
	}
}

func TestBusyProcessorsCount(t *testing.T) {
	a, b := domain.Node{ActiveSlots: 1, SlotCap: 9, Load: 3.7}, domain.Node{ActiveSlots: 2, SlotCap: 5, Load: 0.1}
	if compareNodeLoad(a, b) <= 0 {
		t.Error("a device whose processors are taken is preferred for its free turns")
	}
}

// two gives the project a second repository, which is on mac as well.
func (d *spareDesk) two(t *testing.T, remote string) spareRepo {
	t.Helper()
	p, dir := d.project(t), "/work/second"
	d.mac.mu.Lock()
	d.mac.dirs = append(d.mac.dirs, dir)
	d.mac.mu.Unlock()
	id := checkout(dir, remote).ID(d.mac.id)
	p.Folders = append(p.Folders, store.ProjectFolder{NodeID: d.mac.id, Path: dir, VCS: "git", GitRoot: dir, Remote: remote, RepositoryID: id})
	p.Repositories = nil
	for k, f := range p.Folders {
		p.Repositories = append(p.Repositories, store.RepositoryLink{ID: f.RepositoryID, Alias: fmt.Sprint("repo", k), Primary: k == 0})
	}
	if _, err := d.h.store.SaveProject(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	onRecord(t, d.h, map[*stopDevice][]protocol.RepositoryIdentity{d.mac: {checkout("/work/near", "example.com/me/todo"), checkout(dir, remote)}})
	list := spareRepos(d.project(t))
	if len(list) != 2 || !list[0].Main || list[1].Main || list[1].ID != id {
		t.Fatalf("%+v", list)
	}
	return list[1]
}

// Each repository has devices and a branch of its own. What was chosen for the project
// before that was about the main one.
func TestEachRepositoryHasItsOwnDevicesAndBranch(t *testing.T) {
	d := newSpareDesk(t)
	ctx := t.Context()
	second := d.two(t, "example.com/me/notes")
	first := d.repo(t)
	old, _ := json.Marshal(map[string]spareChoice{d.id: {Nodes: []domain.NodeID{d.far.id}, Branch: "release/next"}})
	for key, v := range map[string]string{spareKey: string(old), spareStateKey + d.id + ":" + string(d.far.id): `{"head":"aaaa","branch":"release/next"}`} {
		if err := d.h.store.SetSystemState(ctx, key, v); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 { // every start does it, and the second finds nothing to do
		if err := splitSpares(ctx, d.h); err != nil {
			t.Fatal(err)
		}
	}
	list := allSpares(ctx, d.h)
	if len(list) != 1 || list[0].ID != first.ID || list[0].Branch != "release/next" || list[0].state(ctx, d.h, d.far.id).Head != "aaaa" {
		t.Fatalf("%+v", list)
	}
	put := func(body map[string]any, want int) (v struct{ Repositories []spareView }) {
		t.Helper()
		w := webCall(t, d.h, "PUT", "/api/v1/projects/spares", body, viaLocal)
		if w.Code != want {
			t.Fatal(w.Code, w.Body)
		}
		_ = json.Unmarshal(w.Body.Bytes(), &v)
		return v
	}
	put(map[string]any{"project_id": d.id, "nodes": []string{string(d.far.id)}}, 400)
	got := put(map[string]any{"project_id": d.id, "repository_id": second.ID, "nodes": []string{string(d.far.id)}, "branch": "main"}, 200)
	if r := got.Repositories; len(r) != 2 || r[0].Branch != "release/next" || !r[0].Main || r[1].Branch != "main" || !r[1].Devices[0].On {
		t.Fatalf("%+v", got)
	}
	// Turning one off leaves the other as it is.
	got = put(map[string]any{"project_id": d.id, "repository_id": second.ID, "nodes": []string{}}, 200)
	if r := got.Repositories; r[1].Devices[0].On || !r[0].Devices[0].On {
		t.Fatalf("%+v", got)
	}
	// Another main one does not take over the devices and the branch of this one.
	p := d.project(t)
	p.Repositories[0].Primary, p.Repositories[1].Primary = false, true
	if _, err := d.h.store.SaveProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	if list = allSpares(ctx, d.h); len(list) != 1 || list[0].ID != first.ID || list[0].Main {
		t.Fatalf("%+v", list)
	}
}

// Work on the project goes to its main repository. That others can be had on the device
// too must not put it into one of them.
func TestProjectWorkStaysInItsMainRepository(t *testing.T) {
	d := newSpareDesk(t)
	ctx := t.Context()
	second := d.two(t, "example.com/me/notes")
	on := spareChoice{Nodes: []domain.NodeID{d.far.id}}
	may := anyOf([]domain.NodeID{d.far.id})
	if err := saveSpares(ctx, d.h, second, on); err != nil {
		t.Fatal(err)
	}
	at, err := inProject(ctx, d.h, nil, d.id, true)
	if _, far := at[d.far.id]; err != nil || far || at[d.mac.id].dir != "/work/near" {
		t.Fatalf("%+v %v", at, err)
	}
	if at, err = inProject(ctx, d.h, may, d.id, true); err != nil || at[d.far.id].spare == nil || at[d.far.id].spare.ID != second.ID {
		t.Fatalf("%+v %v", at, err)
	}
	if err := saveSpares(ctx, d.h, d.repo(t), on); err != nil {
		t.Fatal(err)
	}
	for _, among := range []spots{nil, may} {
		at, err := inProject(ctx, d.h, among, d.id, true)
		if err != nil || at[d.far.id].spare == nil || !at[d.far.id].spare.Main {
			t.Fatalf("%+v %v", at, err)
		}
	}
}

// Two repositories may go by one name. The executor is asked which one, and not given either.
func TestExecutorChoosesBetweenRepositoriesOfOneName(t *testing.T) {
	d := newSpareDesk(t)
	second := d.two(t, "example.com/them/todo")
	for _, s := range []spareRepo{d.repo(t), second} {
		if err := saveSpares(t.Context(), d.h, s, spareChoice{Nodes: []domain.NodeID{d.far.id}}); err != nil {
			t.Fatal(err)
		}
	}
	chat(t, d.h, "看一下", map[string]string{"node": "macbook-pro"})
	cmd := d.far.dispatched(1)
	if _, refused := calls(t, d.h, cmd, goToRepositoryTool, map[string]any{"name": "todo"}); !strings.Contains(refused, second.ID) || !strings.Contains(refused, "2 个不同的仓库") {
		t.Fatal(refused)
	}
	if out, refused := calls(t, d.h, cmd, goToRepositoryTool, map[string]any{"name": second.ID}); refused != "" || !strings.HasPrefix(fmt.Sprint(out["dir"]), "/spare/") {
		t.Fatal(out, refused)
	}
	if w := spareWorks(t.Context(), d.h, func(spareWork) bool { return true }); len(w) != 1 || w[0].Repository != second.ID {
		t.Fatalf("%+v", w)
	}
}

// Devices that are equally free take turns. It used to be the first by name every time.
func TestEquallyFreeDevicesTakeTurns(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	ready := []domain.NodeHarness{{Harness: domain.HarnessFake, Status: "ready"}}
	for _, id := range []domain.NodeID{"a", "b", "c"} {
		if err := h.store.UpsertNode(ctx, domain.Node{ID: id, Name: string(id), Harnesses: ready, CreatedAt: h.now()}); err != nil {
			t.Fatal(err)
		}
	}
	got := ""
	for i := range 6 {
		nodes, err := h.nodes.byLoad(ctx)
		if err != nil {
			t.Fatal(err)
		}
		n, err := SelectNodeForTask(nodes, nil, SelectionRequest{Among: anyOf([]domain.NodeID{"a", "b", "c"}), Harness: domain.HarnessFake})
		if err != nil {
			t.Fatal(err)
		}
		got += n.Name
		at := time.Date(2027, 1, 2, 12, i, 0, 0, time.UTC)
		if _, err := h.store.CreateSession(ctx, domain.Session{ID: domain.SessionID(fmt.Sprint("ses_", i)), ThreadID: "thr_x", NodeID: n.ID, Harness: domain.HarnessFake, Status: domain.SessionCompleted, CreatedAt: at, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	if got != "abcabc" {
		t.Errorf("the work went to %s", got)
	}
	busy, idle := domain.Node{SlotCap: 4, ActiveSlots: 1}, domain.Node{SlotCap: 4, LastGiven: h.now()}
	if compareNodeLoad(idle, busy) >= 0 {
		t.Error("a busy device goes before an idle one because it has waited longer")
	}
}

func TestSpareOfflineHandoff(t *testing.T) {
	d := newSpareDesk(t)
	ctx := t.Context()
	handoff := strings.Repeat("b", 40)
	var wrong bool
	var requests []protocol.SpareRepoRequest
	dest := newStopDevice(t, d.h, "studio", func(dev *stopDevice, _ *domain.Node) {
		dev.git, dev.version = true, "3.0.9"
		dev.answer = func(msg protocol.WireMessage) any {
			if msg.Method != protocol.MethodSpareRepo {
				return nil
			}
			var q protocol.SpareRepoRequest
			_ = json.Unmarshal(msg.Params, &q)
			d.mu.Lock()
			defer d.mu.Unlock()
			requests = append(requests, q)
			dir := "/studio/" + q.Key + "/todo"
			dev.mu.Lock()
			dev.dirs = append(dev.dirs, dir)
			dev.mu.Unlock()
			head := handoff
			if wrong {
				head = q.Base
			}
			return protocol.SpareRepoResult{Dir: dir, Head: head, Branch: q.Branch}
		}
	})
	if err := saveSpares(ctx, d.h, d.repo(t), spareChoice{Nodes: []domain.NodeID{d.far.id, dest.id}}); err != nil {
		t.Fatal(err)
	}
	// No refresh and no cached head on either spare.
	d.mac.drop()
	waitForCondition(t, 5*time.Second, func() bool { return !d.h.nodes.IsOnline(d.mac.id) }, "home still online")
	chat(t, d.h, "开工", map[string]string{"project_id": d.id, "node": "macbook-pro"})
	cmd := d.far.dispatched(1)
	d.mu.Lock()
	d.syncResult = &protocol.SpareRepoResult{Head: handoff, Verified: handoff}
	d.mu.Unlock()
	d.far.answers(cmd, "提交了")
	waitForCondition(t, 5*time.Second, func() bool {
		return strings.Contains(openThread(t, d.h, cmd.ThreadID).said(), "bbbbbbbbb · 已同步")
	}, "no sync receipt")
	w, ok := spareWorkAt(ctx, d.h, d.far.id, cmd.CWD)
	if !ok || w.Handoff != handoff || w.Owed || w.Sent != "" || d.did() != "far:update far:open far:sync" {
		t.Fatalf("%+v %s", w, d.did())
	}
	d.far.drop()
	waitForCondition(t, 5*time.Second, func() bool { return !d.h.nodes.IsOnline(d.far.id) }, "previous worker still online")
	if note, err := bringAlong(ctx, d.h, domain.Session{ThreadID: cmd.ThreadID, NodeID: d.far.id}); err != nil || !strings.Contains(note, "已同步") {
		t.Fatalf("settled handoff contacted offline worker: %q %v", note, err)
	}
	d.mu.Lock()
	wrong = true
	d.mu.Unlock()
	if why := refusedAt(t, d.h, map[string]any{"prompt": "换设备", "thread_id": cmd.ThreadID, "node": "studio", "harness": "fake"}); !strings.Contains(why, "交接提交") {
		t.Fatal(why)
	}
	dest.none(t)
	d.mu.Lock()
	wrong = false
	d.mu.Unlock()
	chat(t, d.h, "继续", map[string]string{"thread_id": string(cmd.ThreadID)})
	next := dest.dispatched(1)
	now, ok := spareWorkAt(ctx, d.h, dest.id, next.CWD)
	if !ok || now.Base != w.Base || now.Handoff != w.Handoff || now.Key != w.Key || now.Branch != w.Branch || !strings.HasPrefix(next.CWD, "/studio/") {
		t.Fatalf("%+v %s", now, next.CWD)
	}
	if d.mac.count(protocol.MethodSpareRepo) != 0 || d.did() != "far:update far:open far:sync" {
		t.Fatal(d.did())
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("%+v", requests)
	}
	for _, q := range requests {
		if q.Step != protocol.SpareResume || q.Dir != "" || q.Remote != w.Remote || q.Have != handoff || q.Branch != w.Branch {
			t.Fatalf("%+v", q)
		}
	}
}

func TestSpareUnverifiedKeepsFallback(t *testing.T) {
	for _, problem := range []string{"推送失败", ""} {
		d := newSpareDesk(t)
		d.allow(t)
		chat(t, d.h, "开工", map[string]string{"project_id": d.id, "node": "macbook-pro"})
		cmd := d.far.dispatched(1)
		d.mu.Lock()
		d.commits = 1
		d.syncResult = &protocol.SpareRepoResult{Head: strings.Repeat("b", 40), Verified: strings.Repeat("c", 40), Problem: problem}
		d.mu.Unlock()
		d.far.answers(cmd, "改好了")
		waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(openThread(t, d.h, cmd.ThreadID).said(), "1 个提交送回了") }, "missing fallback")
		w, ok := spareWorkAt(t.Context(), d.h, d.far.id, cmd.CWD)
		if !ok || w.Handoff != "" || w.Problem == "" || w.Sent != strings.Repeat("b", 40) || !strings.Contains(d.did(), "far:sync far:pack far:read mac:write mac:take") {
			t.Fatalf("%+v %s", w, d.did())
		}
	}
}

func TestSpareToolMovesSharedBranch(t *testing.T) {
	d := newSpareDesk(t)
	ctx := t.Context()
	dest := newStopDevice(t, d.h, "studio", func(dev *stopDevice, _ *domain.Node) {
		dev.git, dev.version = true, "3.0.9"
		dev.dirs = []string{"/studio/todo"}
		dev.answer = func(msg protocol.WireMessage) any {
			if msg.Method != protocol.MethodSpareRepo {
				return nil
			}
			var q protocol.SpareRepoRequest
			_ = json.Unmarshal(msg.Params, &q)
			if q.Step != protocol.SpareResume || q.Have != strings.Repeat("b", 40) {
				t.Errorf("unexpected handoff: %+v", q)
			}
			return protocol.SpareRepoResult{Dir: dev.dirs[0], Head: q.Have, Branch: q.Branch}
		}
	})
	if err := saveSpares(ctx, d.h, d.repo(t), spareChoice{Nodes: []domain.NodeID{d.far.id, dest.id}}); err != nil {
		t.Fatal(err)
	}
	chat(t, d.h, "处理待办", map[string]string{"node": "macbook-pro"})
	cmd := d.far.dispatched(1)
	if _, why := calls(t, d.h, cmd, goToRepositoryTool, map[string]any{"name": "todo"}); why != "" {
		t.Fatal(why)
	}
	d.mu.Lock()
	d.syncResult = &protocol.SpareRepoResult{Head: strings.Repeat("b", 40), Verified: strings.Repeat("b", 40)}
	d.mu.Unlock()
	if _, why := calls(t, d.h, cmd, goToRepositoryTool, map[string]any{"name": "todo", "device": "studio"}); why != "" {
		t.Fatal(why)
	}
	d.far.answers(cmd, "换设备")
	next := dest.dispatched(1)
	if next.CWD != "/studio/todo" || dest.count(protocol.MethodSpareRepo) != 1 || d.did() != "far:update far:open far:sync" {
		t.Fatalf("%s %s", next.CWD, d.did())
	}
}

func TestSpareRemoteFailureStillStartsNewWork(t *testing.T) {
	for _, cached := range []bool{false, true} {
		name := "pack"
		if cached {
			name = "cached head"
		}
		t.Run(name, func(t *testing.T) {
			d := newSpareDesk(t)
			ctx := t.Context()
			d.mu.Lock()
			d.unreachable = !cached
			d.mu.Unlock()
			s := d.allow(t)
			if cached {
				d.mac.drop()
				waitForCondition(t, 5*time.Second, func() bool { return !d.h.nodes.IsOnline(d.mac.id) }, "home still online")
				d.mu.Lock()
				d.unreachable = true
				d.mu.Unlock()
				s.refresh(ctx, d.h)
				if st := s.state(ctx, d.h, d.far.id); st.Problem == "" || st.Head != strings.Repeat("a", 40) {
					t.Fatalf("failed refresh discarded the prepared head: %+v", st)
				}
			} else if d.did() != "far:update mac:pack mac:read far:write far:update" {
				t.Fatal(d.did())
			}
			before := d.did()
			chat(t, d.h, "开工", map[string]string{"project_id": d.id, "node": "macbook-pro"})
			cmd := d.far.dispatched(1)
			w, ok := spareWorkAt(ctx, d.h, d.far.id, cmd.CWD)
			if !ok || w.Base != strings.Repeat("a", 40) || d.did() != before+" far:update far:open" {
				t.Fatalf("%+v %s", w, d.did())
			}
		})
	}
}

func TestSpareSameDeviceNoFetchOrRepeatedReceipt(t *testing.T) {
	d := newSpareDesk(t)
	ctx := t.Context()
	d.allow(t)
	chat(t, d.h, "开工", map[string]string{"project_id": d.id, "node": "macbook-pro"})
	cmd := d.far.dispatched(1)
	w, ok := spareWorkAt(ctx, d.h, d.far.id, cmd.CWD)
	if !ok {
		t.Fatal(cmd.CWD)
	}
	// Complete a no-op check synchronously so absence of a receipt cannot
	// pass merely because the background worker hasn't started.
	d.mu.Lock()
	d.syncResult = &protocol.SpareRepoResult{Head: w.Base, Dirty: 1}
	d.mu.Unlock()
	commitsHome(ctx, d.h, cmd.SessionID, []spareWork{w})
	if said := openThread(t, d.h, cmd.ThreadID).said(); strings.Contains(said, w.Branch) || strings.Count(said, "没有提交") != 1 {
		t.Fatal("uncommitted files alone are told once, without a receipt:", said)
	}
	w, _ = spareWorkAt(ctx, d.h, d.far.id, cmd.CWD)
	commitsHome(ctx, d.h, cmd.SessionID, []spareWork{w})
	if said := openThread(t, d.h, cmd.ThreadID).said(); strings.Count(said, "没有提交") != 1 {
		t.Fatal("the same files were told again:", said)
	}
	head := strings.Repeat("b", 40)
	d.mu.Lock()
	d.syncResult = &protocol.SpareRepoResult{Head: head, Verified: head}
	d.mu.Unlock()
	d.far.answers(cmd, "提交了")
	waitForCondition(t, 5*time.Second, func() bool {
		return strings.Contains(openThread(t, d.h, cmd.ThreadID).said(), "bbbbbbbbb · 已同步")
	}, "no sync receipt")
	d.mu.Lock()
	d.unreachable = true
	d.syncResult = &protocol.SpareRepoResult{Head: head}
	d.mu.Unlock()
	before := d.did()
	chat(t, d.h, "只看一下", map[string]string{"thread_id": string(cmd.ThreadID)})
	next := d.far.dispatched(2)
	if next.CWD != cmd.CWD || d.did() != before {
		t.Fatalf("fetched on same device: %s %s", next.CWD, d.did())
	}
	commitsHome(ctx, d.h, next.SessionID, []spareWork{w})
	if said := openThread(t, d.h, cmd.ThreadID).said(); strings.Count(said, w.Branch) != 1 {
		t.Fatal(said)
	}
}

func TestSpareFailedHandoffNeverUsesOnlineHome(t *testing.T) {
	d := newSpareDesk(t)
	ctx := t.Context()
	s := d.allow(t)
	chat(t, d.h, "开工", map[string]string{"project_id": d.id, "node": "macbook-pro"})
	cmd := d.far.dispatched(1)
	head := strings.Repeat("b", 40)
	d.mu.Lock()
	d.syncResult = &protocol.SpareRepoResult{Head: head, Verified: head}
	d.mu.Unlock()
	d.far.answers(cmd, "提交了")
	waitForCondition(t, 5*time.Second, func() bool {
		return strings.Contains(openThread(t, d.h, cmd.ThreadID).said(), "bbbbbbbbb · 已同步")
	}, "no sync receipt")
	// Home is online and its original checkout exists. It answers resume
	// without the expected HEAD. Do not retry there as an ordinary turn.
	if why := refusedAt(t, d.h, map[string]any{"prompt": "换到原设备", "thread_id": cmd.ThreadID, "node": "mac", "harness": "fake"}); !strings.Contains(why, "交接提交") {
		t.Fatal(why)
	}
	d.mac.none(t)
	if !strings.HasSuffix(d.did(), "far:sync mac:resume") {
		t.Fatal(d.did())
	}
	// The executor's repository tool has the same stop condition.
	other := newStopDevice(t, d.h, "studio", func(dev *stopDevice, _ *domain.Node) { dev.version = "3.0.9" })
	if err := saveSpares(ctx, d.h, d.repo(t), spareChoice{Nodes: []domain.NodeID{d.far.id, other.id}}); err != nil {
		t.Fatal(err)
	}
	_, err := spareHere(ctx, d.h, domain.Session{ThreadID: cmd.ThreadID, NodeID: other.id}, domain.Thread{}, "todo", "")
	if _, pinned := errors.AsType[spareHandoffError](err); !pinned || s.state(ctx, d.h, other.id).Problem != "" {
		t.Fatalf("failed handoff treated as ordinary failure: %v", err)
	}
}

func TestSpareToolFallsBackForOrdinaryOpenFailure(t *testing.T) {
	d := newSpareDesk(t)
	s := d.allow(t)
	d.mu.Lock()
	d.broken = true
	d.mu.Unlock()
	chat(t, d.h, "找代码", map[string]string{"node": "macbook-pro"})
	cmd := d.far.dispatched(1)
	if _, why := calls(t, d.h, cmd, goToRepositoryTool, map[string]any{"name": "todo"}); why != "" {
		t.Fatal(why)
	}
	d.far.answers(cmd, "换设备")
	if next := d.mac.dispatched(1); next.CWD != "/work/near" || s.state(t.Context(), d.h, d.far.id).Problem == "" {
		t.Fatalf("did not fall back: %s %s", next.CWD, d.did())
	}
}

func TestSpareOrdinaryMoveCanRetryAtHome(t *testing.T) {
	d := newSpareDesk(t)
	d.allow(t)
	first := chat(t, d.h, "先在这里做", map[string]string{"project_id": d.id, "node": "mac"})
	d.mac.rest(1)
	d.mu.Lock()
	d.broken = true
	d.mu.Unlock()
	chat(t, d.h, "换一台做", map[string]string{"thread_id": string(first.ThreadID), "node": "macbook-pro"})
	if next := d.mac.dispatched(2); next.CWD != "/work/near" || strings.Count(d.did(), "far:open") != 1 {
		t.Fatalf("ordinary move was not retried at home: %s %s", next.CWD, d.did())
	}
	d.far.none(t)
}

// A conversation that works in a copy of its own goes to an approved device like any other
// when he names it. What stays behind in the copy is said.
func TestSpareTakesAConversationWithItsOwnCopy(t *testing.T) {
	d := newSpareDesk(t)
	d.allow(t)
	first := chat(t, d.h, "先在这里做", map[string]string{"project_id": d.id, "node": "mac"})
	cmd := d.mac.dispatched(1)
	d.mac.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "native", "worktree_path": "/copies/1"}))
	d.mac.rest(1)
	res := chat(t, d.h, "换一台做", map[string]string{"thread_id": string(first.ThreadID), "node": "macbook-pro"})
	if next := d.far.dispatched(1); !strings.HasPrefix(next.CWD, "/spare/") || next.ThreadID != first.ThreadID || !strings.Contains(res.Notice, "原来的工作副本还在 mac") {
		t.Fatalf("%s %q %s", next.CWD, res.Notice, d.did())
	}
	d.mac.noMore(1)
}
