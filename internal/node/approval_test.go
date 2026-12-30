package node

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/mcpshim"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

// The test program also plays the two programs of a turn that asks: Claude, and
// the `alex mcp-shim` that Claude starts.
func TestMain(m *testing.M) {
	var err error
	switch os.Getenv("ALEX_STAND_IN") {
	case "":
		// On a Mac /usr/bin/git looks for the real one each time, which takes as long as
		// what most calls are for. There are thousands of them here.
		if git, err := exec.Command("/usr/bin/xcrun", "-f", "git").Output(); err == nil {
			if at, _ := exec.LookPath("git"); at == "/usr/bin/git" {
				_ = os.Setenv("PATH", filepath.Dir(string(git))+":"+os.Getenv("PATH"))
			}
		}
		// Each parallel checkout starts many Git subprocesses. On a large
		// Mac the default one test per core can exhaust the real ten-second
		// settlement window when the browser and race jobs also run.
		// Set only the default; explicit -parallel is parsed by m.Run.
		if runtime.GOOS == "darwin" && runtime.GOMAXPROCS(0) > 8 {
			if err := flag.Set("test.parallel", "8"); err != nil {
				panic(err)
			}
		}
		os.Exit(m.Run())
	case "claude":
		err = askingClaude(os.Args[1:])
	case "shim":
		fs := flag.NewFlagSet("mcp-shim", flag.ContinueOnError)
		sock, sid, ask := fs.String("socket", "", ""), fs.String("session", "", ""), fs.Bool("ask", false, "")
		if err = fs.Parse(os.Args[2:]); err == nil {
			err = mcpshim.ServeStdio(context.Background(), os.Stdin, os.Stdout, *sock, domain.SessionID(*sid), *ask, false)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func playing(t *testing.T, role string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), role)
	if err := testprog.WriteFile(file, []byte("#!/bin/sh\nALEX_STAND_IN="+role+" exec '"+os.Args[0]+"' \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return file
}

// askingClaude does what the real one does with a command that needs approval:
// it asks the tool it was given, and without one the command does not run.
func askingClaude(args []string) error {
	say := func(v any) { b, _ := json.Marshal(v); fmt.Println(string(b)) }
	value := func(flag string) string {
		if i := slices.Index(args, flag); i >= 0 {
			return args[i+1]
		}
		return ""
	}
	say(map[string]any{"type": "system", "subtype": "init", "session_id": "native"})
	answer := `{"behavior":"deny","message":"没有人能批准"}`
	if tool := strings.Split(value("--permission-prompt-tool"), "__"); len(tool) == 3 {
		b, err := os.ReadFile(value("--mcp-config"))
		if err != nil {
			return err
		}
		var cfg struct {
			Servers map[string]struct {
				Command string
				Args    []string
			} `json:"mcpServers"`
		}
		if err = json.Unmarshal(b, &cfg); err != nil {
			return err
		}
		server := cfg.Servers[tool[1]]
		cmd := exec.CommandContext(context.Background(), server.Command, server.Args...)
		in, err := cmd.StdinPipe()
		if err != nil {
			return err
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		if err = cmd.Start(); err != nil {
			return err
		}
		if answer, err = ask(in, out, tool[2]); err != nil {
			return err
		}
		_ = in.Close()
		if err = cmd.Wait(); err != nil {
			return err
		}
	}
	say(map[string]any{"type": "result", "result": answer})
	return nil
}

func ask(in io.Writer, out io.Reader, tool string) (string, error) {
	sc := bufio.NewScanner(out)
	var got struct {
		Tools   []struct{ Name string }
		Content []struct{ Text string }
	}
	for i, line := range []string{
		`{"id":1,"method":"initialize"}`,
		`{"id":2,"method":"tools/list"}`,
		`{"id":3,"method":"tools/call","params":{"name":"` + tool + `","arguments":{"tool_name":"Bash","input":{"command":"go test ./...","description":"跑测试"},"tool_use_id":"tu"}}}`,
	} {
		if _, err := fmt.Fprintln(in, line); err != nil {
			return "", err
		}
		if !sc.Scan() {
			return "", fmt.Errorf("no answer to %s", line)
		}
		var msg struct{ Result json.RawMessage }
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			return "", err
		}
		if err := json.Unmarshal(msg.Result, &got); err != nil {
			return "", err
		}
		if i == 1 && (len(got.Tools) != 1 || got.Tools[0].Name != tool) {
			return "", fmt.Errorf("the tool that approves is not offered alone: %+v", got.Tools)
		}
	}
	return got.Content[0].Text, nil
}

// waitAsked returns the approval the Hub is asked to put in front of the owner.
func (h *stopHub) waitAsked() (id domain.ApprovalID, shown map[string]any) {
	h.t.Helper()
	_, p := h.event(protocol.EventApprovalRequested)
	if err := json.Unmarshal([]byte(p["payload"].(string)), &shown); err != nil {
		h.t.Fatal(err)
	}
	return domain.ApprovalID(p["approval_id"].(string)), shown
}

func (h *stopHub) answer(id domain.ApprovalID, approved bool) string {
	h.t.Helper()
	return h.send(protocol.MethodResolveApproval, protocol.ResolveApprovalParams{SessionID: "ses", ApprovalID: id, Approved: approved})
}

// The way there and back is the real one: Claude starts the shim, the shim
// reaches the device over its socket, and the device waits for the owner.
func TestClaudeWaitsForTheOwner(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		approve bool
		// Every other call through the shim is cut off after ten seconds.
		wait time.Duration
		want string
	}{
		"approved after a while": {true, 12 * time.Second, `{"behavior":"allow"`},
		"declined":               {false, 0, `{"behavior":"deny","message":"本人没有同意，这一步没有执行。`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d, hub := connectClaude(t, t.Context(), playing(t, "claude"), playing(t, "shim"))
			hub.say("cmd_ask")
			id, shown := hub.waitAsked()
			if args, _ := shown["args"].(map[string]any); shown["tool"] != "Bash" || args["command"] != "go test ./..." || args["description"] != "跑测试" || shown["start_dir"] == "" {
				t.Fatalf("the owner cannot tell what will run: %v", shown)
			}
			if paused(d) != true {
				t.Fatal("waiting for the owner counts as being stuck")
			}
			time.Sleep(tc.wait)
			if msg := hub.reply(hub.answer(id, tc.approve)); msg.Error != nil {
				t.Fatalf("the answer did not reach Claude: %+v", msg.Error)
			}
			if paused(d) {
				t.Fatal("still counted as waiting after the answer")
			}
			if _, said := hub.event(protocol.EventAssistantMessage); !strings.HasPrefix(said["text"].(string), tc.want) {
				t.Fatalf("Claude was told %v, want %s", said["text"], tc.want)
			}
			if msg := hub.reply(hub.answer(id, tc.approve)); msg.Error != nil {
				t.Fatalf("the same answer once more, for its confirmation was lost: %+v", msg.Error)
			}
			if msg := hub.reply(hub.answer("apr_unknown", true)); msg.Error == nil {
				t.Fatal("an answer nobody waits for was reported as delivered")
			}
		})
	}
}

func TestStopWhileClaudeIsAsking(t *testing.T) {
	t.Parallel()
	d, hub := connectClaude(t, t.Context(), playing(t, "claude"), playing(t, "shim"))
	hub.say("cmd_ask")
	id, _ := hub.waitAsked()
	d.mu.Lock()
	socket := d.access["ses"].socket.Path()
	d.mu.Unlock()
	asking := func() string { // the shim has the socket in its arguments
		out, _ := exec.CommandContext(t.Context(), "pgrep", "-f", socket).Output()
		return string(out)
	}
	if asking() == "" {
		t.Fatal("nothing holds the question")
	}
	if msg := hub.reply(hub.stop("ses")); msg.Error != nil {
		t.Fatalf("stop was refused: %+v", msg.Error)
	}
	if kind, end := hub.event(protocol.EventSessionError, protocol.EventSessionCompleted); kind != protocol.EventSessionError || end["stopped"] != true {
		t.Fatalf("the turn did not end as stopped: %s %v", kind, end)
	}
	if msg := hub.reply(hub.answer(id, true)); msg.Error == nil {
		t.Fatal("the stopped turn still waits for the answer")
	}
	if left := asking(); left != "" {
		t.Fatalf("left running: %s", left)
	}
}

// Stopping outranks approving. Whichever comes first, nothing asked in a stopped
// turn is done, and the Hub is told so.
func TestStopOutranksApproval(t *testing.T) {
	t.Parallel()
	for name, stopFirst := range map[string]bool{"stop, then approve": true, "approve, then stop": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for range 3 { // the two are on the wire back to back
				_, hub := connectClaude(t, t.Context(), playing(t, "claude"), playing(t, "shim"))
				hub.say("cmd_ask")
				id, _ := hub.waitAsked()
				var stopped, answered string
				if stopFirst {
					stopped, answered = hub.stop("ses"), hub.answer(id, true)
				} else {
					answered, stopped = hub.answer(id, true), hub.stop("ses")
				}
				replies := map[string]*protocol.WireError{}
				for range 2 {
					msg := hub.wait("an answer", func(msg protocol.WireMessage) bool { return msg.Method == "" })
					replies[msg.ID] = msg.Error
				}
				if replies[stopped] != nil {
					t.Fatalf("stop was refused: %+v", replies[stopped])
				}
				if stopFirst != (replies[answered] != nil) {
					t.Fatalf("the approval was answered with %+v", replies[answered])
				}
				kind, end := hub.event(protocol.EventSessionError, protocol.EventSessionCompleted, protocol.EventAssistantMessage)
				if stopFirst && (kind != protocol.EventSessionError || end["stopped"] != true) {
					t.Fatalf("it was carried out after the stop: %s %v", kind, end)
				}
			}
		})
	}
}

// The request, the record of the step and why a helper failed leave the device with
// their keys covered, and the device keeps no other copy. Claude goes on with its own, untouched input.
func TestRequestLeavesTheDeviceMasked(t *testing.T) {
	t.Parallel()
	const key = "sk-ant-api03-0123456789abcdef"
	d, hub := connectStandIn(t, t.Context(), `echo '{"type":"system","subtype":"init","session_id":"native"}'; sleep 60`)
	hub.say("cmd_key")
	hub.event(protocol.EventSessionStarted)
	const command = "curl -H 'x-api-key: " + key + "' https://example.com"
	d.handleAdapterEvent(t.Context(), protocol.AdapterEvent{SessionID: "ses", Kind: "tool_started", ToolCallID: "toolu", ToolKind: "command", ToolName: "Bash", ToolTarget: command, ToolInput: command})
	d.handleAdapterEvent(t.Context(), protocol.AdapterEvent{SessionID: "ses", Kind: "approval", ApprovalID: "apr_key", ApprovalBody: `{"tool":"Bash","args":{"command":"` + command + `"}}`})
	_, shown := hub.waitAsked()
	if got := shown["args"].(map[string]any)["command"]; got != "curl -H 'x-api-key: [REDACTED]' https://example.com" {
		t.Fatalf("shown: %v", got)
	}
	d.handleAdapterEvent(t.Context(), protocol.AdapterEvent{SessionID: "ses", Kind: "activity", ToolKind: protocol.ActivityHelperFailed, ErrorClass: domain.ErrProtocol, Text: "cannot read /Users/someone/.codex/auth.json with x-api-key: " + key})
	if _, told := hub.event(protocol.EventActivityNote); told["text"] != "cannot read ~/.codex/auth.json with x-api-key: [REDACTED]" {
		t.Fatalf("a helper failed: %v", told)
	}
	kept, err := d.journal.ListUnackedEvents(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range kept {
		if strings.Contains(ev.Payload, key) {
			t.Fatalf("the device keeps the key: %s", ev.Payload)
		}
	}
}

// Where the last answer begins reaches the Hub. Once the text is cut, it is gone.
func TestTheLastAnswerIsTold(t *testing.T) {
	t.Parallel()
	d, hub := connectStandIn(t, t.Context(), `echo '{"type":"system","subtype":"init","session_id":"native"}'; sleep 60`)
	hub.say("cmd")
	hub.event(protocol.EventSessionStarted)
	for _, c := range []struct {
		before string
		want   int
	}{{"测试在跑。", len("好了")}, {strings.Repeat("a", domain.MaxSpokenBytes), 0}} {
		d.handleAdapterEvent(t.Context(), protocol.AdapterEvent{SessionID: "ses", Kind: "message", Text: c.before + "好了", LastAnswer: len("好了")})
		if _, said := hub.event(protocol.EventAssistantMessage); said["last_answer"] != float64(c.want) {
			t.Errorf("after %d bytes the last answer has %v, want %d", len(c.before), said["last_answer"], c.want)
		}
	}
}

// What tells the Hub which words belong together, that the owner cut in and how full
// the context is, reaches it.
func TestWhatTheHubGoesByIsTold(t *testing.T) {
	t.Parallel()
	d, hub := connectStandIn(t, t.Context(), `echo '{"type":"system","subtype":"init","session_id":"native"}'; sleep 60`)
	hub.say("cmd")
	hub.event(protocol.EventSessionStarted)
	for _, c := range []struct {
		ev   protocol.AdapterEvent
		kind string
		want map[string]any
	}{
		{protocol.AdapterEvent{Kind: "delta", Text: "南京", Part: "2"}, protocol.EventAssistantDelta, map[string]any{"text": "南京", "part": "2"}},
		{protocol.AdapterEvent{Kind: "message", Text: "南京", GoesOn: true, Unfinished: true}, protocol.EventAssistantMessage, map[string]any{"goes_on": true, "unfinished": true}},
		{protocol.AdapterEvent{Kind: "message", Text: "南京", GoesOn: true}, protocol.EventAssistantMessage, map[string]any{"goes_on": true, "unfinished": false}},
		{protocol.AdapterEvent{Kind: "message", Text: "南京"}, protocol.EventAssistantMessage, map[string]any{"goes_on": nil}},
		{protocol.AdapterEvent{Kind: "usage", InputTokens: 3, ContextTokens: 61000}, protocol.EventUsageReported, map[string]any{"context_tokens": 61000.0, "cost_usd": 0.0, "cost_reported": false}},
		{protocol.AdapterEvent{Kind: "usage", CostReported: true}, protocol.EventUsageReported, map[string]any{"cost_usd": 0.0, "cost_reported": true}},
		{protocol.AdapterEvent{Kind: "usage", CostUSD: 0.25}, protocol.EventUsageReported, map[string]any{"cost_usd": 0.25, "cost_reported": true}},
		{protocol.AdapterEvent{Kind: "usage", CostUSD: -1, CostReported: true}, protocol.EventUsageReported, map[string]any{"cost_usd": 0.0, "cost_reported": false}},
		{protocol.AdapterEvent{Kind: "error", ErrorClass: domain.ErrAPI5xx, ErrorMessage: noAccount}, protocol.EventSessionError, map[string]any{"error_class": string(domain.ErrQuotaExhaust), "resets_at": 1798000021.0}},
	} {
		c.ev.SessionID = "ses"
		d.handleAdapterEvent(t.Context(), c.ev)
		_, told := hub.event(c.kind)
		for key, want := range c.want {
			if told[key] != want {
				t.Errorf("%s says %s=%v, want %v", c.kind, key, told[key], want)
			}
		}
	}
}

func paused(d *Daemon) bool {
	d.watchdog.mu.Lock()
	defer d.watchdog.mu.Unlock()
	ws := d.watchdog.sessions["ses"]
	return ws != nil && ws.paused
}

// Words added to a running turn used to vanish without a trace.
func TestAddedWordsAreAnswered(t *testing.T) {
	t.Parallel()
	_, hub := connectStandIn(t, t.Context(), `echo '{"type":"system","subtype":"init","session_id":"native"}'; sleep 60`)
	add := func(sid domain.SessionID) *protocol.WireError {
		id := hub.send(protocol.MethodSteerTurn, protocol.SteerTurnParams{CommandID: domain.NewID("cmd"), SessionID: sid, Prompt: "顺便把标题改短"})
		return hub.reply(id).Error
	}
	if err := add("ses"); err == nil || err.Code != protocol.CodeNotRunning {
		t.Fatalf("nothing runs yet, got %+v", err)
	}
	hub.say("cmd_running")
	hub.event(protocol.EventSessionStarted)
	if err := add("ses"); err == nil || err.Code == protocol.CodeNotRunning {
		t.Fatalf("Claude does not hear words added midway, got %+v", err)
	}
	for range 2 { // the same request once more is no more true than the first time
		id := hub.send(protocol.MethodSteerTurn, protocol.SteerTurnParams{CommandID: "cmd_again", SessionID: "ses", Prompt: "顺便把标题改短"})
		if msg := hub.reply(id); msg.Error == nil {
			t.Fatal("words that never arrived were reported as taken in")
		}
	}
}
