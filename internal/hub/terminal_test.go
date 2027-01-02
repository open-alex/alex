package hub

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// terminalDesk is a device that has terminals, and answers as one does.
type terminalDesk struct {
	t    *testing.T
	h    *Hub
	mac  *stopDevice
	mu   sync.Mutex
	have []protocol.TerminalInfo
	lost map[string]string
	got  []protocol.TerminalFrame
}

func newTerminalDesk(t *testing.T, shells bool) *terminalDesk {
	t.Helper()
	h, mac := ownerDesk(t)
	inSettings(t, h, "auto")
	d := &terminalDesk{t: t, h: h, mac: mac}
	mac.answer = func(msg protocol.WireMessage) any {
		switch msg.Method {
		case protocol.MethodTerminalOpen:
			var p protocol.TerminalOpen
			_ = json.Unmarshal(msg.Params, &p)
			p.StartedAt = time.Now()
			d.mu.Lock()
			defer d.mu.Unlock()
			d.have = append(d.have, p.TerminalInfo)
			return p.TerminalInfo
		case protocol.MethodLeaveSession:
			return map[string]bool{"ok": true}
		case protocol.MethodTerminalFrame:
			var f protocol.TerminalFrame
			_ = json.Unmarshal(msg.Params, &f)
			d.mu.Lock()
			d.got = append(d.got, f)
			d.mu.Unlock()
			return laterOn{}
		}
		return nil
	}
	d.signsIn(shells)
	return d
}

// signsIn has the device say what it offers. One from before terminals of their own says nothing of Shells.
func (d *terminalDesk) signsIn(shells bool) {
	d.t.Helper()
	d.mu.Lock()
	have, lost := d.have, d.lost
	d.mu.Unlock()
	d.mac.send(protocol.WireMessage{ID: "again", Method: protocol.MethodNodeRegister}, protocol.NodeRegisterParams{
		ProtocolVersion: 1, Version: "3.0.1", NodeName: "mac", Harnesses: []domain.NodeHarness{{Harness: domain.HarnessCC, Status: "ready"}}, LastNodeEventSeq: d.mac.seq,
		Terminal: protocol.WayOpen, Shells: shells, Terminals: have, LostTerminals: lost,
	})
	waitForCondition(d.t, 3*time.Second, func() bool {
		want := map[bool]string{true: protocol.WayOpen, false: protocol.WayOld}[shells]
		return d.h.nodes.way(d.mac.id, protocol.WayTakeover) == protocol.WayOpen && d.h.nodes.way(d.mac.id, protocol.WayTerminal) == want && len(d.h.nodes.terminals.all()) == len(have)
	}, "the device to say what it offers")
}

func (d *terminalDesk) page(method, path string, body any, want int) (out map[string]any) {
	d.t.Helper()
	w := webCall(d.t, d.h, method, path, body, nil)
	if w.Code != want {
		d.t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out
}

func (d *terminalDesk) list() (out []map[string]any) {
	d.t.Helper()
	if w := webCall(d.t, d.h, "GET", "/api/v1/terminals", nil, nil); json.Unmarshal(w.Body.Bytes(), &out) != nil {
		d.t.Fatal(w.Code, w.Body)
	}
	return out
}

// talked is a conversation that can go on in a terminal.
func (d *terminalDesk) talked() (domain.ThreadID, domain.Session) {
	d.t.Helper()
	tid := chat(d.t, d.h, "写一份说明", withCC(nil)).ThreadID
	cmd := d.mac.dispatched(1)
	d.mac.works(cmd, "cli-1")
	d.mac.answers(cmd, "写好了")
	waitForCondition(d.t, 3*time.Second, func() bool {
		sess, err := d.h.store.GetSession(d.t.Context(), cmd.SessionID)
		return err == nil && sess.Status == domain.SessionCompleted
	}, "the turn to end")
	sess, _ := d.h.store.GetSession(d.t.Context(), cmd.SessionID)
	return tid, sess
}

func (d *terminalDesk) status(sid domain.SessionID) domain.SessionStatus {
	d.t.Helper()
	sess, err := d.h.store.GetSession(d.t.Context(), sid)
	if err != nil {
		d.t.Fatal(err)
	}
	return sess.Status
}

func (d *terminalDesk) ended(sid domain.SessionID, id string, cut bool) {
	d.t.Helper()
	d.mac.event(sid, protocol.EventTerminalEnded, map[string]any{"id": id, "cut": cut})
}

// The page of one that went with the service or the computer is told so, also after the Hub
// has heard it from the device again. Of any other it only says that it is over.
func TestWhyATerminalIsGone(t *testing.T) {
	d := newTerminalDesk(t, true)
	size := map[string]any{"node": d.mac.id, "cols": 80, "rows": 24}
	var ids []string
	for range 3 {
		ids = append(ids, d.page("POST", "/api/v1/terminals", size, 200)["id"].(string))
	}
	d.mu.Lock()
	d.have, d.lost = nil, map[string]string{ids[0]: protocol.LostWithService, ids[1]: protocol.LostWithComputer}
	d.mu.Unlock()
	d.signsIn(true)
	for i, want := range []string{"Alex 服务重启了", "重新开机了", "这个终端已经结束了"} {
		w := webCall(t, d.h, "POST", "/api/v1/terminals/"+ids[i]+"/open", map[string]any{"node": d.mac.id}, nil)
		if w.Code != http.StatusGone || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%d: %d %s, want %q", i, w.Code, w.Body, want)
		}
	}
}

// A device that was updated since opens one without a conversation. An older one is told to
// be updated, and goes on to offer what it did before.
func TestATerminalNeedsNoConversation(t *testing.T) {
	d := newTerminalDesk(t, true)
	size := map[string]any{"node": d.mac.id, "cols": 80, "rows": 24}
	one, two := d.page("POST", "/api/v1/terminals", size, 200), d.page("POST", "/api/v1/terminals", size, 200)
	if one["ticket"] == "" || one["id"] == two["id"] {
		t.Fatal(one, two)
	}
	if list := d.list(); len(list) != 2 || list[0]["thread"] != nil || list[0]["shell"] != true {
		t.Fatal(list)
	}
	id := one["id"].(string)
	d.page("PUT", "/api/v1/terminals/"+id, map[string]string{"name": "  看 \n 日志 "}, 200)
	if got := d.list()[0]["name"]; got != "看 日志" {
		t.Fatalf("it is called %q", got)
	}
	// What the device says of it goes for everybody, and one that is away keeps those it has.
	d.mac.send(protocol.WireMessage{Method: protocol.MethodTerminalFrame}, protocol.TerminalFrame{ID: id, Info: &protocol.TerminalInfo{ID: id, Shell: true, Name: "看 日志", Running: "npm"}})
	waitForCondition(t, 3*time.Second, func() bool { return d.list()[0]["running"] == "npm" }, "the program in front")
	d.mac.drop()
	waitForCondition(t, 3*time.Second, func() bool { list := d.list(); return len(list) == 2 && list[0]["away"] == true }, "the terminals of a device that is away")
	d.page("POST", "/api/v1/terminals/"+id+"/open", nil, http.StatusServiceUnavailable)
	d.mac.connect()
	// The program it is now is older than these.
	d.signsIn(false)
	d.page("POST", "/api/v1/terminals", size, http.StatusConflict)
	if got := d.h.nodes.waysOf(d.mac.id); got[protocol.WayTerminal] != protocol.WayOld || got[protocol.WayTakeover] != protocol.WayOpen {
		t.Fatal(got)
	}
	d.page("POST", "/api/v1/terminals/term_none/open", map[string]any{"node": d.mac.id}, http.StatusGone)
}

// Taking a conversation over uses a terminal, on an older device as well. It goes back to
// Alex when the owner leaves the program, and only then.
func TestAConversationGoesBackOnlyFromItsOwnTerminal(t *testing.T) {
	for name, shells := range map[string]bool{"device as it is now": true, "older device": false} {
		t.Run(name, func(t *testing.T) {
			d := newTerminalDesk(t, shells)
			tid, sess := d.talked()
			if !strings.Contains(sess.CLIResumeCmd, " node resume ") {
				if _, err := d.h.store.Writer().Exec(`UPDATE sessions SET cli_resume_cmd='alex node resume '||id`); err != nil {
					t.Fatal(err)
				}
			}
			takeover, size := "/api/v1/threads/"+string(tid)+"/takeover", map[string]int{"cols": 80, "rows": 24}
			// A command line beside it changes nothing about whose the conversation is.
			shell := d.page("POST", "/api/v1/terminals", map[string]any{"thread": tid, "cols": 80, "rows": 24}, 200)["id"].(string)
			if got := d.status(sess.ID); got != domain.SessionCompleted {
				t.Fatalf("a command line took the conversation: %s", got)
			}
			first := d.page("POST", takeover, size, 200)["id"].(string)
			if again := d.page("POST", takeover, size, 200)["id"]; again != first {
				t.Fatal("it is open twice")
			}
			if got := d.status(sess.ID); got != domain.SessionDetachedExternal {
				t.Fatal(got)
			}
			if list := d.list(); len(list) != 2 || list[1]["thread"] != string(tid) {
				t.Fatal(list)
			}
			d.mac.event(sess.ID, protocol.EventTerminalEnded, map[string]any{"id": shell, "shell": true})
			d.ended(sess.ID, first, true) // cut off
			waitForCondition(t, 3*time.Second, func() bool { return len(d.list()) == 0 }, "both to be gone")
			time.Sleep(100 * time.Millisecond)
			if got := d.status(sess.ID); got != domain.SessionDetachedExternal {
				t.Fatalf("one that was cut off gave it back: %s", got)
			}
			// He opened it again, and only then it is heard that an earlier one was left.
			second := d.page("POST", takeover, size, 200)["id"].(string)
			d.ended(sess.ID, first, false)
			time.Sleep(200 * time.Millisecond)
			if got := d.status(sess.ID); got != domain.SessionDetachedExternal {
				t.Fatalf("it went back while he works in another terminal: %s", got)
			}
			d.ended(sess.ID, second, false)
			waitForCondition(t, 3*time.Second, func() bool { return d.status(sess.ID) != domain.SessionDetachedExternal }, "the conversation to go back to Alex")
		})
	}
}

// What is typed and drawn goes through the Hub and stays nowhere.
func TestNothingOfATerminalIsKept(t *testing.T) {
	said, err := os.Create(filepath.Join(t.TempDir(), "log")) // #nosec G304 -- of this test
	if err != nil {
		t.Fatal(err)
	}
	deviceLog.SetOutput(said)
	t.Cleanup(func() { deviceLog.SetOutput(os.Stderr); _ = said.Close() })
	d := newTerminalDesk(t, true)
	got := d.page("POST", "/api/v1/terminals", map[string]any{"node": d.mac.id, "cols": 80, "rows": 24}, 200)
	p, ok := d.h.nodes.relay.enter(got["ticket"].(string), time.Now())
	if !ok {
		t.Fatal("the ticket lets nobody in")
	}
	hear, _, err := terminalWay.meet(t.Context(), d.h, p)
	if err != nil {
		t.Fatal(err)
	}
	const typed, drawn = "TYPED-4242", "DRAWN-4242"
	if hear(true, []byte(`{"cols":80,"rows":24}`)) != nil || hear(false, []byte(typed)) != nil {
		t.Fatal("the device took nothing")
	}
	waitForCondition(t, 3*time.Second, func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return len(d.got) > 1 && string(d.got[len(d.got)-1].Data) == typed
	}, "what was typed")
	d.mac.send(protocol.WireMessage{Method: protocol.MethodTerminalFrame}, protocol.TerminalFrame{ID: got["id"].(string), Viewer: p.viewer, Data: []byte(drawn)})
	waitForCondition(t, 3*time.Second, func() bool { all, _ := p.take(); return len(all) == 1 && string(all[0].raw) == drawn }, "what was drawn")
	var at string
	if err := d.h.store.Writer().QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&at); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(at + "*")
	for _, file := range files {
		raw, err := os.ReadFile(file) // #nosec G304 -- of this test
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(typed)) || bytes.Contains(raw, []byte(drawn)) {
			t.Errorf("%s has it", filepath.Base(file))
		}
	}
	words, _ := os.ReadFile(said.Name())
	if len(files) == 0 || !strings.Contains(string(words), "opened terminal") || strings.Contains(string(words), "-4242") {
		t.Errorf("%d files, and the log says %s", len(files), words)
	}
}
