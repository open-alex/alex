package node

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

// stopHub is the far end of one device connection: it accepts the device, sends
// what the owner asks for, and sees what comes back.
type stopHub struct {
	t        *testing.T
	conn     *websocket.Conn
	in       chan protocol.WireMessage
	patience time.Duration
}

// connectStandIn starts a device program whose Claude is the given script.
func connectStandIn(t *testing.T, ctx context.Context, body string, tune ...func(*Daemon)) (*Daemon, *stopHub) {
	t.Helper()
	cli := filepath.Join(t.TempDir(), "claude.sh")
	if err := testprog.WriteFile(cli, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return connectClaude(t, ctx, cli, "", tune...)
}

func connectClaude(t *testing.T, ctx context.Context, cli, shim string, tune ...func(*Daemon)) (*Daemon, *stopHub) {
	t.Helper()
	ready := make(chan *stopHub, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		conn.SetReadLimit(protocol.MaxWSFrameBytes)
		h := &stopHub{t: t, conn: conn, in: make(chan protocol.WireMessage, 256)}
		for {
			var msg protocol.WireMessage
			if wsjson.Read(r.Context(), conn, &msg) != nil {
				return
			}
			if msg.Method == protocol.MethodNodeRegister {
				result, _ := json.Marshal(protocol.NodeRegisterResult{NodeID: "nod_stop"})
				_ = wsjson.Write(r.Context(), conn, protocol.WireMessage{ID: msg.ID, Result: result})
				ready <- h
				continue
			}
			h.in <- msg
		}
	}))
	t.Cleanup(srv.Close)
	d, err := NewDaemon(ctx, DaemonConfig{
		NodeName: "stop", NodeDir: t.TempDir(), HubWSURL: "ws" + strings.TrimPrefix(srv.URL, "http"),
		Adapters: map[domain.HarnessKind]protocol.HarnessAdapter{domain.HarnessCC: adapter.NewClaudeAdapter(cli, shim)},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close(context.WithoutCancel(ctx)) })
	for _, set := range tune {
		set(d)
	}
	t.Cleanup(runTestDaemon(ctx, d))
	select {
	case h := <-ready:
		return d, h
	case <-time.After(10 * time.Second):
		t.Fatal("the device never connected")
		return nil, nil
	}
}

func (h *stopHub) send(method string, params any) string {
	h.t.Helper()
	switch method {
	case protocol.MethodDispatchCommand: // a busy machine takes its time over a turn full of Git
		h.patience = time.Minute
	case protocol.MethodInterruptTurn: // but he who stops one is waiting
		h.patience = 15 * time.Second
	}
	raw, _ := json.Marshal(params)
	id := domain.NewID("rpc")
	if err := wsjson.Write(h.t.Context(), h.conn, protocol.WireMessage{ID: id, Method: method, Params: raw}); err != nil {
		h.t.Fatal(err)
	}
	return id
}

func (h *stopHub) say(command string) {
	h.t.Helper()
	h.send(protocol.MethodDispatchCommand, protocol.DispatchCommandParams{CommandID: command, SessionID: "ses", Harness: domain.HarnessCC, UserPrompt: "干活"})
}

func (h *stopHub) stop(sid domain.SessionID) string {
	h.t.Helper()
	return h.send(protocol.MethodInterruptTurn, protocol.InterruptTurnParams{CommandID: domain.NewID("cmd"), SessionID: sid})
}

func (h *stopHub) wait(what string, match func(protocol.WireMessage) bool) protocol.WireMessage {
	h.t.Helper()
	limit := time.After(cmp.Or(h.patience, time.Minute))
	for {
		select {
		case msg := <-h.in:
			if match(msg) {
				return msg
			}
		case <-limit:
			h.t.Fatalf("no %s within %s", what, cmp.Or(h.patience, time.Minute))
		}
	}
}

func (h *stopHub) reply(id string) protocol.WireMessage {
	h.t.Helper()
	return h.wait("an answer", func(msg protocol.WireMessage) bool { return msg.Method == "" && msg.ID == id })
}

func (h *stopHub) event(types ...string) (string, map[string]any) {
	h.t.Helper()
	var ev protocol.NodeEventParams
	h.wait(strings.Join(types, " or "), func(msg protocol.WireMessage) bool {
		if msg.Method != protocol.MethodNodeEvent || json.Unmarshal(msg.Params, &ev) != nil {
			return false
		}
		for _, want := range types {
			if ev.EventType == want {
				return true
			}
		}
		return false
	})
	var payload map[string]any
	if err := json.Unmarshal(ev.Payload, &payload); err != nil {
		h.t.Fatal(err)
	}
	return ev.EventType, payload
}

func fileSize(name string) int64 {
	info, err := os.Stat(name)
	if err != nil {
		return 0
	}
	return info.Size()
}

func stillWriting(name string) bool {
	before := fileSize(name)
	time.Sleep(400 * time.Millisecond)
	return fileSize(name) > before
}

// The owner stops a turn, sends the next message at once, and lets that one
// finish. Only the first may reach the Hub as stopped, with what it used until then,
// and a stop that cannot reach anything says so.
func TestStopIsReportedOnTheTurnItEnded(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	first, out := filepath.Join(dir, "first"), filepath.Join(dir, "out")
	_, hub := connectStandIn(t, t.Context(), `echo '{"type":"system","subtype":"init","session_id":"native"}'
if [ -e "`+first+`" ]; then echo '{"type":"result","result":"完成"}'; exit; fi
echo x >"`+first+`"
trap 'echo "{\"type\":\"result\",\"subtype\":\"error_during_execution\",\"is_error\":true,\"terminal_reason\":\"aborted_tools\",\"total_cost_usd\":0.0742214,\"usage\":{\"input_tokens\":4,\"cache_read_input_tokens\":26660}}"; kill $!; exit 1' INT TERM
sh -c '`+onAndOn+`echo x >>"`+out+`"; sleep 0.05; done' &
wait`)

	hub.say("cmd_first")
	hub.event(protocol.EventSessionStarted)
	soon(t, "the turn never wrote", written(dir, "out"))
	if msg := hub.reply(hub.stop("ses_elsewhere")); msg.Error == nil {
		t.Fatal("a stop that reached nothing was reported as fine")
	}
	if msg := hub.reply(hub.stop("ses")); msg.Error != nil {
		t.Fatalf("stop was refused: %+v", msg.Error)
	}
	kind, end := hub.event(protocol.EventUsageReported, protocol.EventSessionError, protocol.EventSessionCompleted)
	if kind != protocol.EventUsageReported || end["cost_usd"] != 0.0742214 || end["cached_tokens"] != 26660.0 || end["command_id"] != "cmd_first" {
		t.Fatalf("what the stopped turn used got lost: %s %v", kind, end)
	}
	kind, end = hub.event(protocol.EventSessionError, protocol.EventSessionCompleted)
	if kind != protocol.EventSessionError || end["stopped"] != true || end["command_id"] != "cmd_first" {
		t.Fatalf("the Hub cannot tell that this turn was stopped: %s %v", kind, end)
	}
	if stillWriting(out) {
		t.Fatal("still writing after the turn was reported as stopped")
	}

	hub.say("cmd_second")
	kind, end = hub.event(protocol.EventSessionError, protocol.EventSessionCompleted)
	if _, stopped := end["stopped"]; kind != protocol.EventSessionCompleted || stopped || end["command_id"] != "cmd_second" {
		t.Fatalf("the next turn inherited the stop: %s %v", kind, end)
	}
}

// Closing the device program is all the service manager does before it kills it.
func TestDeviceProgramLeavesNothingRunning(t *testing.T) {
	t.Parallel()
	out := filepath.Join(t.TempDir(), "out")
	ctx, leave := context.WithCancel(t.Context())
	d, hub := connectStandIn(t, ctx, `trap '' INT TERM; sh -c '`+onAndOn+`echo x >>"`+out+`"; sleep 0.05; done'`)
	hub.say("cmd_running")
	for limit := time.Now().Add(10 * time.Second); fileSize(out) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatal("the task never started")
		}
	}
	leave()
	began := time.Now()
	limit, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = d.Close(limit)
	if took := time.Since(began); took >= 5*time.Second || stillWriting(out) {
		t.Fatalf("the task outlived the device program that started it, after %s", took)
	}
}

// The independent check of a change is a build of its own, with children the
// device program never sees. It ends with the device program too, and the
// next start finds it recorded as interrupted rather than as still running.
func TestDeviceProgramTakesTheCheckAlong(t *testing.T) {
	d, repo := testCheckRepo(t)
	d.grant.AcceptanceTests = ""
	out := filepath.Join(t.TempDir(), "out")
	body := `package check
import ("os/exec"; "testing")
func TestSlow(t *testing.T) { _ = exec.Command("sh", "-c", ` + "`" + onAndOn + "echo x >>\"" + out + "\"; sleep 0.05; done`" + `).Run() }
`
	if err := os.WriteFile(filepath.Join(repo, "slow_test.go"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, leave := context.WithCancel(t.Context())
	defer leave()
	_, commit, err := SnapshotTurnRef(ctx, repo, "agent", 0)
	if err != nil {
		t.Fatal(err)
	}
	change, err := beginChange(ctx, repo, commit)
	if err != nil {
		t.Fatal(err)
	}
	if change.After, err = captureTree(ctx, repo, "agent"); err != nil {
		t.Fatal(err)
	}
	job := protocol.ProjectJob{ID: domain.NewID("job"), Step: "check", Check: "go-test", Finish: "commit", Change: *change}
	if r := d.startOrPollJob(ctx, job); r.Status != "running" {
		t.Fatal(r)
	}
	for limit := time.Now().Add(60 * time.Second); fileSize(out) == 0; time.Sleep(20 * time.Millisecond) {
		if r := d.startOrPollJob(ctx, job); r.Status != "running" || time.Now().After(limit) {
			t.Fatalf("the check never got to work: %+v", r)
		}
	}
	leave()
	limit, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = d.Close(limit)
	if stillWriting(out) {
		t.Fatal("the check outlived the device program")
	}
	again, err := NewDaemon(t.Context(), DaemonConfig{NodeDir: d.cfg.NodeDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Close(context.Background()) })
	if r := again.startOrPollJob(t.Context(), job); r.Status != "interrupted" {
		t.Fatalf("the interrupted check reads as %+v", r)
	}
}

// What the program said when it failed leaves the device without its keys, and
// without the name of who uses the device.
func TestAFailureLeavesNoSecretsWithTheHub(t *testing.T) {
	t.Parallel()
	_, hub := connectStandIn(t, t.Context(), `echo '{"type":"system","subtype":"init","session_id":"native"}'
echo '{"type":"result","is_error":true,"result":"cannot read /Users/lin/work/key.txt, password=made-up-hunter2"}'`)
	hub.say("cmd_first")
	kind, end := hub.event(protocol.EventSessionError, protocol.EventSessionCompleted)
	if said, _ := end["message"].(string); kind != protocol.EventSessionError || strings.Contains(said, "hunter2") || strings.Contains(said, "lin") || !strings.Contains(said, "cannot read ~/work/key.txt") {
		t.Fatalf("%s %v", kind, end)
	}
}
