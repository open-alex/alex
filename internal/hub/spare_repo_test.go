package hub

import (
	"encoding/json"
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
	h        *Hub
	mac, far *stopDevice
	id       string
	mu       sync.Mutex
	steps    []string
	commits  int
	dirty    int
	broken   bool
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
			case protocol.SparePack:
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

func (d *spareDesk) allow(t *testing.T) spareRepo {
	t.Helper()
	if err := saveSpares(t.Context(), d.h, d.id, spareChoice{Nodes: []domain.NodeID{d.far.id}}); err != nil {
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
