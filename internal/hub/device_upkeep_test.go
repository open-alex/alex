package hub

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/version"
)

// Every request that takes its time has a name that the owner can read, or he would be
// told that the device does something and not what.
func TestEveryWorkHasAName(t *testing.T) {
	names := workNames()
	for method, class := range protocol.Works {
		if class != protocol.WorkLooks && method != protocol.MethodAskOnce && names[method+" "+class] == "" {
			t.Errorf("%s, which %s, has no name in workNames", method, class)
		}
	}
	for _, purpose := range []domain.SessionID{writingKey, titleKey, classifierKey, archivePurpose, watchPurpose} {
		if kind, _ := workName(protocol.Activity{Kind: protocol.MethodAskOnce, For: purpose}); kind != string(purpose) {
			t.Errorf("a question for %s is shown as %s", purpose, kind)
		}
	}
}

// keptDesk is a device on an older release than the Hub, with the program for it at hand.
type keptDesk struct {
	*testing.T
	h     *Hub
	mac   *stopDevice
	takes func(protocol.DeviceUpdate) any
}

func (d *keptDesk) tells(list ...protocol.Activity) {
	d.Helper()
	raw, _ := json.Marshal(protocol.NodeActivity{Activities: list})
	d.mac.send(protocol.WireMessage{Method: protocol.MethodNodeActivity, Params: raw}, nil)
	waitForCondition(d.T, 4*time.Second, func() bool {
		d.h.nodes.mu.RLock()
		defer d.h.nodes.mu.RUnlock()
		return len(d.h.nodes.conns[d.mac.id].activities) == len(list)
	}, "the device to have told")
}

func (d *keptDesk) asks(what string, body map[string]any, want int) (plan upgradePlan) {
	d.Helper()
	body["action"] = what
	got := webCall(d.T, d.h, "POST", "/api/v1/nodes/"+string(d.mac.id)+"/upgrade", body, viaLocal)
	if got.Code != want {
		d.Fatalf("%s: %d %s", what, got.Code, got.Body.String())
	}
	_ = json.Unmarshal(got.Body.Bytes(), &plan)
	return plan
}

func (d *keptDesk) shows() domain.Node {
	d.Helper()
	n, err := d.h.store.GetNode(d.Context(), d.mac.id)
	if err != nil {
		d.Fatal(err)
	}
	d.h.enrichNode(d.Context(), &n)
	return n
}

func (d *keptDesk) state() string {
	if u := d.shows().Upgrade; u != nil {
		return u.State + " " + u.Step
	}
	return ""
}

func (d *keptDesk) becomes(want string) {
	d.Helper()
	waitForCondition(d.T, 6*time.Second, func() bool { return strings.TrimSpace(d.state()) == want }, want)
}

// updated brings the device back with the program it got.
func (d *keptDesk) updated() {
	d.Helper()
	waitForCondition(d.T, 6*time.Second, func() bool { return !d.h.nodes.IsOnline(d.mac.id) }, "the old program to end")
	d.mac.version, d.mac.commit = version.Version, version.Commit
	d.mac.connect()
	d.tellsIt()
}

func (d *keptDesk) tellsIt() {
	d.h.nodes.mu.Lock()
	c := d.h.nodes.conns[d.mac.id]
	c.updatePlatform, c.tells, c.interrupts, c.restarts = "linux/arm64", true, true, true
	d.h.nodes.mu.Unlock()
}

var (
	turnThere  = protocol.Activity{Kind: protocol.KindTurn, Class: protocol.WorkGoesOn, For: "ses_x"}
	thinks     = protocol.Activity{Kind: protocol.MethodAskOnce, Class: protocol.WorkAgain, For: writingKey}
	commitsNow = protocol.Activity{Kind: protocol.MethodProjectJob, Class: protocol.WorkFinishes}
)

func newKeptDesk(t *testing.T) *keptDesk {
	was := version.Current()
	version.Version, version.Commit = "3.0.9", strings.Repeat("c", 40)
	t.Cleanup(func() { version.Version, version.Commit = was.Version, was.Commit })
	h := newTestHub(t)
	path := filepath.Join(t.TempDir(), "alex-linux-arm64")
	if err := os.WriteFile(path, []byte("a program"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.upgrades.programs = func() []resolvedBootstrapTarget {
		sum := sha256.Sum256([]byte("a program"))
		return []resolvedBootstrapTarget{{path: path, meta: domain.BootstrapTarget{GOOS: "linux", GOARCH: "arm64", Version: version.Version, Commit: version.Commit, SHA256: hex.EncodeToString(sum[:]), SizeBytes: 9}}}
	}
	d := &keptDesk{T: t, h: h}
	d.mac = newStopDevice(t, h, "studio", func(m *stopDevice, _ *domain.Node) {
		m.version, m.commit = "3.0.1", upgradeOld
		m.answer = func(msg protocol.WireMessage) any {
			switch msg.Method {
			case protocol.MethodAskOnce:
				return laterOn{}
			case protocol.MethodRestart:
				return map[string]bool{"ok": true}
			case protocol.MethodDeviceUpdate:
				var q protocol.DeviceUpdate
				_ = json.Unmarshal(msg.Params, &q)
				if d.takes != nil {
					if out := d.takes(q); out != nil {
						return out
					}
				}
				return map[string]bool{"ok": true}
			}
			return nil
		}
	})
	d.tellsIt()
	return d
}

// Knowledge is put in order on the device all day long. That is done again, so it keeps no
// upgrade away, now or later, and he sees it on the page.
func TestUpgradeGoesAheadOfWhatIsDoneAgain(t *testing.T) {
	for _, how := range []string{"install", "wait"} {
		d := newKeptDesk(t)
		d.tells(thinks, thinks)
		n := d.shows()
		if len(n.Doing) != 1 || n.Doing[0].Kind != writingKey || n.Doing[0].Count != 2 || n.Doing[0].Holds || n.Partial || !strings.Contains(n.Doing[0].Detail, "次") {
			t.Fatalf("%+v", n.Doing)
		}
		plan := d.asks("plan", map[string]any{}, http.StatusOK)
		if plan.State != "ready" || len(plan.Works) != 1 || !plan.Waits {
			t.Fatalf("%+v", plan)
		}
		d.asks(how, map[string]any{"from": plan.Commit, "sha256": plan.Packages[0].SHA256}, http.StatusAccepted)
		tendUpkeep(t.Context(), d.h)
		d.updated()
		d.becomes("done reconnect")
		tendUpkeep(t.Context(), d.h)
		if keepOf(t.Context(), d.h, d.mac.id).Wait != nil {
			t.Error("it still waits after the upgrade")
		}
	}
}

// Nothing is cut off while it waits: he goes on with his conversations there, the steps of
// missions stay in the queue, and others are chosen before this device.
func TestUpgradeWaitsForWhatRuns(t *testing.T) {
	d := newKeptDesk(t)
	d.tells(turnThere)
	d.asks("wait", map[string]any{}, http.StatusAccepted)
	tendUpkeep(t.Context(), d.h)
	if got := d.shows().Upgrade; got == nil || got.State != domain.UpgradeWaiting || d.mac.count(protocol.MethodDeviceUpdate) != 0 {
		t.Fatalf("%+v", got)
	}
	m := d.h.slots
	if ok, _ := m.TryAcquire(QueuedTurn{NodeID: d.mac.id, SessionID: "his"}); !ok {
		t.Error("his own words have to wait")
	}
	if ok, _ := m.TryAcquire(QueuedTurn{NodeID: d.mac.id, SessionID: "step", Background: true}); ok {
		t.Error("a step of a mission begins, so the device never gets idle")
	}
	if got := d.shows().Upgrade; got.Left != 1 || got.Asks {
		t.Errorf("%+v", got)
	}
	m.ReleaseForApproval(d.mac.id, "his")
	if got := d.shows().Upgrade; !got.Asks {
		t.Errorf("it does not say that he is asked: %+v", got)
	}
	if nodes, _ := d.h.nodes.byLoad(t.Context()); !nodes[slices.IndexFunc(nodes, func(n domain.Node) bool { return n.ID == d.mac.id })].GivesWay {
		t.Error("it is chosen like any other")
	}
	// A Hub that is replaced meanwhile still knows of it.
	d.h.upgrades.keep.mu.Lock()
	d.h.upgrades.keep.loaded, d.h.upgrades.keep.on = false, nil
	d.h.upgrades.keep.mu.Unlock()
	m.setWaits(d.mac.id, false)
	if keepOf(t.Context(), d.h, d.mac.id).Wait == nil || !m.givesWay(d.mac.id) {
		t.Fatal("it is forgotten")
	}
	// It gets idle as far as he is concerned, and the commit that follows is waited for too.
	d.tells(commitsNow)
	m.Complete(d.mac.id, "his")
	tendUpkeep(t.Context(), d.h)
	if d.mac.count(protocol.MethodDeviceUpdate) != 0 || d.shows().Upgrade.Left != 1 {
		t.Fatal("it does not wait for the commit")
	}
	d.tells()
	tendUpkeep(t.Context(), d.h)
	d.updated()
	d.becomes("done reconnect")
	tendUpkeep(t.Context(), d.h)
	if m.givesWay(d.mac.id) || keepOf(t.Context(), d.h, d.mac.id) != (upkeep{}) {
		t.Error("the device is left aside after the upgrade")
	}
}

func TestWaitingUpgradeCalledOff(t *testing.T) {
	d := newKeptDesk(t)
	d.tells(turnThere)
	d.asks("cancel", map[string]any{}, http.StatusConflict)
	d.asks("wait", map[string]any{}, http.StatusAccepted)
	d.asks("cancel", map[string]any{}, http.StatusOK)
	d.tells()
	tendUpkeep(t.Context(), d.h)
	if d.state() != "" || d.mac.count(protocol.MethodDeviceUpdate) != 0 {
		t.Fatal("it goes on: ", d.state())
	}
}

// He wants it now, and a commit runs. The program is sent, the commit comes to its end, and
// only then the program is replaced. The device has the last word on that.
func TestUpgradeNowWaitsForACommit(t *testing.T) {
	d := newKeptDesk(t)
	refusals := 1
	d.takes = func(q protocol.DeviceUpdate) any {
		if !q.Cancel && len(q.Block) == 0 && refusals > 0 {
			refusals--
			return &protocol.WireError{Code: protocol.CodeInUse, Message: "a commit has just begun"}
		}
		return nil
	}
	d.tells(commitsNow)
	plan := d.asks("plan", map[string]any{}, http.StatusOK)
	if plan.State != "busy" || plan.Interrupt == nil || !plan.Interrupt.Offer || len(plan.Works) != 1 || !plan.Works[0].Holds {
		t.Fatalf("%+v", plan)
	}
	d.asks("install", map[string]any{"from": plan.Commit, "sha256": plan.Packages[0].SHA256, "interrupt": map[string]bool{}}, http.StatusAccepted)
	d.becomes("running settle")
	blocks := d.mac.count(protocol.MethodDeviceUpdate)
	if ok, _ := d.h.slots.TryAcquire(QueuedTurn{NodeID: d.mac.id, SessionID: "his"}); ok {
		t.Error("something new begins while the program is being replaced")
	}
	d.tells()
	d.updated()
	d.becomes("done reconnect")
	if n := d.mac.count(protocol.MethodDeviceUpdate); blocks == 0 || n != blocks+2 {
		t.Errorf("%d frames before the commit was over, and %d in all: the program was sent twice", blocks, n)
	}
}

func TestUpgradeStopsWhileItWaitsForACommit(t *testing.T) {
	d := newKeptDesk(t)
	d.tells(commitsNow)
	plan := d.asks("plan", map[string]any{}, http.StatusOK)
	d.asks("install", map[string]any{"from": plan.Commit, "sha256": plan.Packages[0].SHA256, "interrupt": map[string]bool{}}, http.StatusAccepted)
	d.becomes("running settle")
	d.asks("cancel", map[string]any{}, http.StatusOK)
	if d.state() != "cancelled settle" || d.h.slots.givesWay(d.mac.id) {
		t.Fatal(d.state())
	}
}

// A device follows the releases only if he said so, and only once it has been quiet.
func TestDeviceFollowsReleases(t *testing.T) {
	d := newKeptDesk(t)
	at := time.Now()
	tend := func(later time.Duration) {
		at = at.Add(later)
		d.h.mu.Lock()
		now := at
		d.h.nowFn = func() time.Time { return now }
		d.h.mu.Unlock()
		tendUpkeep(t.Context(), d.h)
	}
	sent := func() int { return d.mac.count(protocol.MethodDeviceUpdate) }
	if d.shows().Follow {
		t.Fatal("it is on by itself")
	}
	tend(time.Hour)
	tend(time.Hour)
	if sent() != 0 {
		t.Fatal("it was not asked to")
	}
	d.asks("follow", map[string]any{}, http.StatusOK)
	if !d.shows().Follow {
		t.Fatal("not kept")
	}
	tend(0)
	d.tells(turnThere)
	tend(followQuiet)
	d.tells()
	tend(time.Second)
	if sent() != 0 || d.h.slots.givesWay(d.mac.id) {
		t.Fatal("it does not wait until it is quiet, or keeps work away")
	}
	// He calls this one off. The next release is taken again.
	hold := make(chan struct{})
	d.takes = func(q protocol.DeviceUpdate) any {
		if !q.Cancel && len(q.Block) > 0 {
			<-hold
		}
		return nil
	}
	tend(followQuiet)
	d.becomes("running download")
	if !d.shows().Upgrade.Auto {
		t.Error("the page is not told that it began by itself")
	}
	time.AfterFunc(200*time.Millisecond, func() { close(hold) })
	d.asks("cancel", map[string]any{}, http.StatusOK)
	was := sent()
	tend(followQuiet)
	tend(followQuiet)
	if sent() != was {
		t.Fatal("it takes the one he called off")
	}
	if k := keepOf(t.Context(), d.h, d.mac.id); k.Skip != version.Commit || !k.Follow {
		t.Fatalf("%+v", k)
	}
	if err := changeKeep(t.Context(), d.h, d.mac.id, func(k *upkeep) { k.Skip = upgradeOld }); err != nil {
		t.Fatal(err)
	}
	d.takes = nil
	tend(followQuiet)
	tend(followQuiet)
	d.updated()
}

func TestRestartWaits(t *testing.T) {
	d := newKeptDesk(t)
	d.tells(turnThere)
	if got := webCall(t, d.h, "POST", "/api/v1/nodes/"+string(d.mac.id)+"/restart", map[string]string{"action": "wait"}, viaLocal); got.Code != http.StatusAccepted {
		t.Fatal(got.Code, got.Body.String())
	}
	tendUpkeep(t.Context(), d.h)
	if got := d.shows().Upgrade; got.State != domain.UpgradeWaiting || !got.Restart || d.mac.count(protocol.MethodRestart) != 0 {
		t.Fatalf("%+v", got)
	}
	d.tells()
	tendUpkeep(t.Context(), d.h)
	waitForCondition(t, 6*time.Second, func() bool { return !d.h.nodes.IsOnline(d.mac.id) }, "the program to end")
	if d.mac.count(protocol.MethodRestart) != 1 {
		t.Fatal("not restarted once")
	}
}

// What an older program is at is known only from what the Hub asked of it.
func TestOlderDeviceIsNotAskedWhileItAnswers(t *testing.T) {
	d := newKeptDesk(t)
	d.h.nodes.mu.Lock()
	d.h.nodes.conns[d.mac.id].tells = false
	d.h.nodes.mu.Unlock()
	asked := make(chan error, 1)
	go func() {
		_, err := d.h.nodes.callRPC(t.Context(), d.mac.id, protocol.MethodAskOnce, protocol.AskOnceParams{For: titleKey}, 2*time.Second)
		asked <- err
	}()
	waitForCondition(t, 4*time.Second, func() bool { return len(d.shows().Doing) == 1 }, "the question to be seen")
	if n := d.shows(); !n.Partial || n.Doing[0].Kind != titleKey {
		t.Fatalf("%+v", n)
	}
	d.asks("wait", map[string]any{}, http.StatusAccepted)
	tendUpkeep(t.Context(), d.h)
	if d.mac.count(protocol.MethodDeviceUpdate) != 0 {
		t.Error("the program is sent into a refusal")
	}
	if err := <-asked; err == nil {
		t.Error("nobody has answered it")
	}
	d.updated()
}

// Nobody is at the page for hours. He hears once of it.
func TestLongWaitIsTold(t *testing.T) {
	d := newKeptDesk(t)
	d.tells(turnThere)
	d.asks("wait", map[string]any{}, http.StatusAccepted)
	now := time.Now()
	told := func() []notice {
		out, err := longWaits(t.Context(), d.h, now.Add(-time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if len(told()) != 0 {
		t.Fatal("told at once")
	}
	d.h.mu.Lock()
	d.h.nowFn = func() time.Time { return now.Add(3 * time.Hour) }
	d.h.mu.Unlock()
	one := told()
	d.h.mu.Lock()
	d.h.nowFn = func() time.Time { return now.Add(5 * time.Hour) }
	d.h.mu.Unlock()
	if two := told(); len(one) != 1 || len(two) != 1 || one[0].id != two[0].id || one[0].path() != "/nodes/"+string(d.mac.id) {
		t.Fatalf("%+v, %+v", one, two)
	}
}
