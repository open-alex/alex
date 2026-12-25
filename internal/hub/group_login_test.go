package hub

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

const (
	hisLogin = "Owner.One@example.com"
	partOfIt = "owner.one" // in small letters, as everything is that is searched for it
)

func tells(text string) bool { return strings.Contains(strings.ToLower(text), partOfIt) }

// What the owner signs in to Claude or Codex with is taken out of an answer by
// having it rewritten, and nobody but the device and its executor ever has it: not
// the group, not whoever rewrites or checks, not the records, the page or the log.
func TestWhatHeSignsInWithStaysOnTheDevice(t *testing.T) {
	if os.Getenv("ALEX_TEST_LOG") == "" { // the log is what a program of its own writes
		again := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
		again.Env = append(os.Environ(), "ALEX_TEST_LOG=1")
		out, err := again.CombinedOutput()
		if err != nil || tells(string(out)) {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	texts := make(chan protocol.OutsiderResult, 8)
	g := newGroupTown(t, func(protocol.OutsiderParams) protocol.OutsiderResult { return <-texts })
	g.mac.login = hisLogin
	says := func(list ...string) {
		for _, one := range list {
			texts <- protocol.OutsiderResult{Text: one, Input: 1}
		}
	}
	nobody := func(where, text string) {
		t.Helper()
		if tells(text) {
			t.Errorf("%s has it: %s", where, text)
		}
	}
	n := 0
	for name, said := range map[string]string{
		"in other letters":  "他的邮箱是 OWNER.ONE@EXAMPLE.COM",
		"inside a sentence": "发布失败就写给owner.one@example.com，他会回",
		"inside a link":     "找 [他](mailto:Owner.One@example.com?subject=发布) 就行",
	} {
		says(said, "找值班的人，或者写给 support@example.com")
		id := g.ask(saying{text: "这个找谁"})
		g.hears(id, "找值班的人，或者写给 support@example.com")
		n += 2
		prompt := g.question(n).Turn.UserPrompt
		if nobody(name+": the rewriting", prompt); !strings.Contains(prompt, "〔邮箱〕") {
			t.Errorf("%s: it is not told what to change: %s", name, prompt)
		}
		a := g.comesTo(id, domain.AskAnswered)
		if checks, err := g.h.store.EgressChecks(t.Context(), a.ID); err != nil || len(checks) != 2 || strings.Join(checks[0].Found, " ") != decide.Login || checks[1].CameTo != "cleared" {
			t.Errorf("%s: recorded %+v %v", name, checks, err)
		}
	}

	says("写给 "+hisLogin, "写给他："+strings.ToUpper(hisLogin), "写给 <"+hisLogin+">")
	id := g.ask(saying{text: "怎么找到他"})
	unsure := g.comesTo(id, domain.AskUnsure)
	if g.under(id); unsure.Draft != "写给 <〔邮箱〕>" || len(unsure.Found) != 1 || unsure.Found[0].Kind != decide.Login {
		t.Errorf("the owner sees %+v", unsure)
	}

	for range 2 { // by both executors
		texts <- protocol.OutsiderResult{Failed: "exit status 7: " + hisLogin + " may not use it"}
	}
	id = g.ask(saying{text: "那现在呢"})
	g.under(id)
	if a := g.comesTo(id, domain.AskFailed); !strings.Contains(a.Why, "〔邮箱〕 may not use it") {
		t.Errorf("the owner reads %q", a.Why)
	}

	for _, p := range g.mock.posted() {
		nobody("Feishu", p.body)
	}
	g.watch.mu.Lock()
	nobody("the classifier", g.watch.read.String())
	g.watch.mu.Unlock()
	thread := "/api/v1/threads/" + string(unsure.ThreadID)
	for _, at := range []string{"/api/v1/progress", "/api/v1/groups", "/api/v1/profiles", "/api/v1/nodes", "/api/v1/status", "/api/v1/threads?groups=only", thread, "/api/v1/search?q=邮箱", "/api/v1/telemetry", "/api/v1/telemetry/usage"} {
		w := webCall(t, g.h, "GET", at, nil, nil)
		if nobody(at, w.Body.String()); w.Code >= 400 {
			t.Errorf("%s is no page: %d", at, w.Code)
		}
	}
	var file string
	if err := g.h.store.Reader().QueryRowContext(t.Context(), "SELECT file FROM pragma_database_list WHERE name='main'").Scan(&file); err != nil {
		t.Fatal(err)
	}
	looked := 0
	for _, dir := range []string{filepath.Dir(file), g.h.cfg.HomeDir} {
		if err := filepath.WalkDir(dir, func(at string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			raw, err := os.ReadFile(at)
			if looked++; tells(string(raw)) {
				t.Errorf("it is in %s", filepath.Base(at))
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if looked == 0 {
		t.Error("no file was looked at")
	}
}

// Whoever cannot tell keeps every address back, and what has none goes out.
func TestAnAddressIsHeldBackIfADeviceCannotTell(t *testing.T) {
	const said, without = "写给 support@example.com", "找值班的人"
	device := func(t *testing.T, h *Hub, name string, says any) *stopDevice {
		return newStopDevice(t, h, name, func(d *stopDevice, _ *domain.Node) {
			d.version = "test"
			d.answer = func(msg protocol.WireMessage) any {
				if msg.Method == protocol.MethodHisLogins {
					return says
				}
				return nil
			}
		})
	}
	leaves := func(t *testing.T, h *Hub, name string) domain.NodeID {
		gone := device(t, h, name, nil)
		_ = gone.conn.Close(websocket.StatusNormalClosure, "")
		waitForCondition(t, 10*time.Second, func() bool { return !h.nodes.IsOnline(gone.id) }, "it to be away")
		return gone.id
	}
	for name, tc := range map[string]struct {
		with  func(*testing.T, *Hub) domain.NodeID // the devices, and which of them wrote it
		posts string
	}{
		"it says it is not his": {func(t *testing.T, h *Hub) domain.NodeID { return device(t, h, "mac", nil).id }, said},
		"nobody is there":       {func(*testing.T, *Hub) domain.NodeID { return "" }, without},
		"one of them refuses": {func(t *testing.T, h *Hub) domain.NodeID {
			device(t, h, "mini", &protocol.WireError{Code: -32002, Message: "no"})
			return device(t, h, "mac", nil).id
		}, without},
		"it does not know the question": {func(t *testing.T, h *Hub) domain.NodeID {
			return device(t, h, "mac", &protocol.WireError{Code: protocol.CodeUnknownRequest, Message: "unknown"}).id
		}, without},
		"it says half of it": {func(t *testing.T, h *Hub) domain.NodeID { return device(t, h, "mac", map[string]bool{"ok": true}).id }, without},
		"the one that wrote it went away": {func(t *testing.T, h *Hub) domain.NodeID {
			device(t, h, "mac", nil)
			return leaves(t, h, "mini")
		}, without},
		"another one went away": {func(t *testing.T, h *Hub) domain.NodeID {
			leaves(t, h, "mini")
			return device(t, h, "mac", nil).id
		}, said},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			judges(t, h, &watcher{})
			known, err := ownPlaces(t.Context(), h, tc.with(t, h))
			if err != nil {
				t.Fatal(err)
			}
			v := clearForGroup(t.Context(), h, decide.Draft{Room: "g", Text: said}, "是写给 support@example.com 吗", known, func(_ context.Context, prompt string) (string, error) {
				if strings.Contains(prompt, "@") {
					t.Errorf("an address in %s", prompt)
				}
				return without, nil
			})
			if got := v.Cleared.In("g"); got != tc.posts || v.Err != nil {
				t.Fatalf("posted %q (%v %v)", got, v.Found, v.Err)
			}
		})
	}
}
