package adapter

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

func TestEventStreamBackpressure(t *testing.T) {
	for _, a := range []interface {
		protocol.HarnessAdapter
		emit(protocol.AdapterEvent)
	}{NewClaudeAdapter("", ""), NewCodexAdapter("", ""), NewAgyAdapter("", ""), NewFakeAdapter("")} {
		t.Run(string(a.Kind()), func(t *testing.T) {
			defer func() { _ = a.Close(t.Context()) }()
			ready := make(chan struct{})
			const count = 1024
			go func() {
				for i := 0; i < count; i++ {
					if i == cap(a.Events()) {
						close(ready)
					}
					a.emit(protocol.AdapterEvent{Kind: "delta", Text: strconv.Itoa(i)})
				}
				a.emit(protocol.AdapterEvent{Kind: "approval"})
				a.emit(protocol.AdapterEvent{Kind: "completed"})
			}()
			<-ready
			timer := time.NewTimer(3 * time.Second)
			defer timer.Stop()
			for i := 0; i < count+2; i++ {
				want := protocol.AdapterEvent{Kind: "delta", Text: strconv.Itoa(i)}
				switch i {
				case count:
					want = protocol.AdapterEvent{Kind: "approval"}
				case count + 1:
					want = protocol.AdapterEvent{Kind: "completed"}
				}
				select {
				case got := <-a.Events():
					if !reflect.DeepEqual(got, want) {
						t.Fatalf("event %d = %+v", i, got)
					}
				case <-timer.C:
					t.Fatalf("event %d was lost", i)
				}
			}
			for i := 0; i < cap(a.Events()); i++ {
				a.emit(protocol.AdapterEvent{})
			}
			done := make(chan struct{})
			go func() { a.emit(protocol.AdapterEvent{Kind: "delta"}); close(done) }()
			if err := a.Close(t.Context()); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-timer.C:
				t.Fatal("Close did not release a blocked producer")
			}
		})
	}
}

func TestClaudeWorkspaceOnlyEditsVerifiedCheckout(t *testing.T) {
	req := protocol.AdapterStartRequest{CWD: "/tmp/sample", Grant: &protocol.WorkspaceGrant{Checkout: "/tmp/sample", Verification: "go-test"}}
	edit := []string{"--restricted", "--tools", "Read,Glob,Grep,Edit,Write", "--permission-mode", "acceptEdits"}
	plan := []string{"--restricted", "--tools", "Read,Glob,Grep", "--permission-mode", "plan"}
	// Nobody chose to have it only read. Its plan mode would keep the tools of Alex from it too.
	reads := []string{"--restricted", "--tools", "Read,Glob,Grep", "--permission-mode", "default"}
	// Where Claude can only read and nobody asked for that, it hears what helps.
	verify := func(want []string, helps string) {
		t.Helper()
		if got := claudePermissionArgs(req); !reflect.DeepEqual(got, want) {
			t.Fatalf("%v, want %v", got, want)
		}
		if said := claudeOnlyReads(req); (said == "") != (helps == "") || !strings.Contains(said, helps) {
			t.Fatalf("told %q, want %q", said, helps)
		}
	}
	verify(edit, "")
	req.PermissionMode = domain.PermPlan
	verify(plan, "")
	req.PermissionMode = domain.PermBypass
	verify(reads, "换一个执行器")
	req.PermissionMode = domain.PermAuto
	req.CWD = "/tmp"
	verify(reads, "要你改仓库 /tmp/sample 里的文件，请他新开一条对话，目录选这个仓库")
	// A copy of that repository is as good, if the device says that it is one.
	const own = "/tmp/nodes/one/worktrees/ses_1"
	req.CWD = own
	verify(reads, "也不能跑命令")
	for of, want := range map[string][]string{"/tmp/sample": edit, "/tmp/other": reads} {
		req.Copy = &protocol.OwnCopy{Dir: own, Of: of}
		if got := claudePermissionArgs(req); !reflect.DeepEqual(got, want) {
			t.Fatalf("in a copy of %s: %v, want %v", of, got, want)
		}
	}
	req.Copy.Of = req.Grant.Checkout
	verify(edit, "")
	req.PermissionMode = domain.PermPlan
	verify(plan, "")
	req.PermissionMode, req.CWD = domain.PermAuto, filepath.Join(own, "sub") // as in the repository itself
	verify(reads, "目录选这个仓库")
	req.CWD, req.Copy = req.Grant.Checkout, nil
	req.Grant.Verification = ""
	verify(reads, "也不要说等他一句话你就动手")
	if said := claudeOnlyReads(req); strings.Contains(said, "要你改仓库") {
		t.Fatalf("sends the owner where Claude reads only as well: %q", said)
	}
	req.Grant = nil
	verify([]string{"--permission-mode", "auto"}, "")
}

func TestClaudeWorkspaceFiltersNativeSettingsAndUsesPrivateContext(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	settings := filepath.Join(root, "settings.json")
	if err := os.WriteFile(settings, []byte(`{"permissions":{"additionalDirectories":["/private"],"allow":["Bash"]},"hooks":{"SessionStart":[]},"env":{"MARKER":"config-canary","ANTHROPIC_AUTH_TOKEN":"auth-canary","ANTHROPIC_BASE_URL":"http://127.0.0.1:9999"},"apiKeyHelper":"/usr/bin/true","model":"qa"}`), 0600); err != nil {
		t.Fatal(err)
	}
	skill := protocol.Skill{Name: "example", Description: "sample", Content: "sample", Files: map[string]string{"templates/example.md": "resource-canary"}}
	text, ok := skill.Instructions()
	if !ok || !strings.Contains(text, "resource-canary") {
		t.Fatal("missing resource")
	}
	prefix := "prefix-canary" + text
	args, cleanup, err := claudeWorkspaceContext(protocol.AdapterStartRequest{PrefixBlock: prefix, LedgerBlock: "turn-canary"})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	s := strings.Join(args, " ")
	if strings.Contains(s, "canary") || strings.Contains(s, settings) || !strings.Contains(s, "--settings ") || !strings.Contains(s, "--strict-mcp-config") || strings.Contains(s, "--safe-mode") { // which would leave it without the tools of Alex
		t.Fatal("workspace context was not isolated")
	}
	var provider string
	for i, arg := range args {
		if arg == "--settings" {
			provider = args[i+1]
		}
	}
	cfg, e := os.ReadFile(provider)
	if e != nil || string(cfg) != `{"apiKeyHelper":"/usr/bin/true","model":"qa","env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:9999"}}` {
		t.Fatal("unexpected provider settings, check permissions and auth isolation")
	}
	if f, e := os.Stat(provider); e != nil || f.Mode().Perm()&0077 != 0 {
		t.Fatal("provider config must be private")
	}
	path := args[len(args)-1]
	data, err := os.ReadFile(path)
	if err != nil || string(data) != prefix {
		t.Fatal("wrong context")
	}
	if f, e := os.Stat(path); e != nil || f.Mode().Perm()&0077 != 0 {
		t.Fatal("context must be private")
	}
	once, done, err := claudeWorkspaceContext(protocol.AdapterStartRequest{OneShot: true})
	if err != nil || !strings.Contains(strings.Join(once, " "), "--safe-mode") {
		t.Fatalf("a small question drags along what it has no use for: %v %v", once, err)
	}
	done()
	cleanup()
	if _, e := os.Stat(provider); !os.IsNotExist(e) {
		t.Fatal("provider file remained")
	}
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("temporary file remained")
	}
}

func TestClaudePublicBlocksAndToolIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "blocks.ndjson")
	data := `{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"private-canary"}}}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"先查"}}}
{"type":"assistant","message":{"content":[{"type":"text","text":"先查"},{"type":"tool_use","id":"one","name":"Read","input":{"file_path":"item.go"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"one","content":"ok"}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"再改"},{"type":"tool_use","id":"two","name":"mcp__alex__alex_status"}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"two","content":"internal"}]}}
{"type":"result","result":"结论"}
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	a := NewClaudeAdapter(writeReplayScript(t, path), "")
	defer func() { _ = a.Close(t.Context()) }()
	if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "test", CWD: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	want := []string{"activity thinking", "delta 先查", "tool_started file Read", "tool_completed file Read", "delta 再改", "message 结论", "completed"}
	for _, w := range want {
		select {
		case ev := <-a.Events():
			got := strings.Join(strings.Fields(strings.Join([]string{ev.Kind, ev.ToolKind, ev.ToolName, ev.Text}, " ")), " ")
			if got != w {
				t.Fatalf("got %q want %q", got, w)
			}
		case <-time.After(stopLimit):
			t.Fatal("no event")
		}
	}
}

func TestNativeTerminalReceipts(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want []string
	}{
		{"agy-usage", `{"event":"result","result":{"status":"SUCCESS","response":"ok","usage":{"input_tokens":10}}}`, []string{"usage", "message ok", "completed"}},
		{"agy-final", `{"event":"result","result":{"status":"SUCCESS","response":"ok"}}`, []string{"message ok", "completed"}},
		{"agy-empty", `{"event":"result","result":{"status":"SUCCESS"}}`, []string{"error"}},
		{"cc-incomplete", `{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"partial"}}}`, []string{"delta partial", "error"}},
		{"codex-failed", `{"method":"turn/completed","params":{"turn":{"status":"failed","error":{"message":"failed"}}}}`, []string{"error"}},
		{"codex-retry", `{"method":"error","params":{"willRetry":true,"error":{"message":"Reconnecting... 1/5"}}}
{"method":"error","params":{"willRetry":true,"error":{"message":"Reconnecting... 2/5"}}}
{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"one"}}}
{"method":"error","params":{"willRetry":true,"error":{"message":"Reconnecting... 1/5"}}}
{"method":"item/agentMessage/delta","params":{"delta":"two"}}
{"method":"turn/completed","params":{"turn":{"status":"completed"}}}`, []string{"activity retry 1", "activity retry 2", "delta one", "activity retry 1", "delta two", "message two", "completed"}},
		{"cc-retry", `{"type":"system","subtype":"api_retry","attempt":1,"max_retries":10,"retry_delay_ms":500,"error_status":529,"error":"overloaded"}
{"type":"system","subtype":"api_retry","attempt":2,"max_retries":10,"retry_delay_ms":1000,"error_status":null,"error":"unknown"}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"ok"}}}
{"type":"result","result":"ok"}`, []string{"activity retry 1", "activity retry 2", "delta ok", "message ok", "completed"}},
		{"pi-retry", `{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"529 overloaded"}}
{"type":"agent_end"}
{"type":"auto_retry_start","attempt":1,"maxAttempts":3,"delayMs":2000,"errorMessage":"529 overloaded"}
{"type":"auto_retry_end","success":true,"attempt":1}
{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"ok"}]}}
{"type":"agent_end"}`, []string{"activity retry 1", "message ok", "completed"}},
		// Heard again, it thinks before it says anything.
		{"cc-thinks", `{"type":"system","subtype":"api_retry","attempt":3,"max_retries":10}
{"type":"stream_event","event":{"type":"message_start","message":{"model":"claude"}}}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"private"}}}
{"type":"stream_event","event":{"type":"message_start","message":{"model":"claude"}}}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"ok"}}}
{"type":"result","result":"ok"}`, []string{"activity retry 3", "activity retry 0", "activity thinking", "delta ok", "message ok", "completed"}},
		{"codex-thinks", `{"method":"error","params":{"willRetry":true,"error":{"message":"Reconnecting... 1/5"}}}
{"method":"item/started","params":{"item":{"type":"reasoning","id":"r"}}}
{"method":"item/completed","params":{"item":{"type":"reasoning","id":"r"}}}
{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"ok"}}}
{"method":"turn/completed","params":{"turn":{"status":"completed"}}}`, []string{"activity retry 1", "tool_started thinking", "tool_completed thinking", "delta ok", "message ok", "completed"}},
		{"pi-thinks", `{"type":"auto_retry_start","attempt":1,"maxAttempts":3}
{"type":"message_update","assistantMessageEvent":{"type":"thinking_start"}}
{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","delta":"private"}}
{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"ok"}}
{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"ok"}]}}
{"type":"agent_end"}`, []string{"activity retry 1", "activity retry 0", "delta ok", "message ok", "completed"}},
		{"pi-gave-up", `{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"529 overloaded"}}
{"type":"auto_retry_start","attempt":1,"maxAttempts":1,"delayMs":2000,"errorMessage":"529 overloaded"}
{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"529 overloaded"}}
{"type":"auto_retry_end","success":false,"attempt":1,"finalError":"529 overloaded"}
{"type":"agent_end"}`, []string{"activity retry 1", "error"}},
		{"codex-early-exit", `{"method":"turn/started","params":{"turn":{"id":"t"}}}`, []string{"error"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "reply.ndjson")
			if err := os.WriteFile(path, []byte(tc.raw+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			var a protocol.HarnessAdapter
			switch strings.Split(tc.name, "-")[0] {
			case "cc":
				a = NewClaudeAdapter(writeReplayScript(t, path), "")
			case "agy":
				a = NewAgyAdapter(writeReplayScript(t, path), "")
			case "pi":
				a = NewPiAdapter(writeReplayScript(t, path), "", PiProviderConfig{}, nil)
			default:
				a = NewCodexAdapter(writeCodexReplay(t, path), "")
			}
			defer func() { _ = a.Close(t.Context()) }()
			if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "test", CWD: t.TempDir()}); err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.want {
				select {
				case ev := <-a.Events():
					if got := strings.Join(strings.Fields(ev.Kind+" "+ev.ToolKind+" "+ev.Text), " "); got != want {
						t.Fatalf("got %q want %q", got, want)
					}
				case <-time.After(stopLimit):
					t.Fatal("no event")
				}
			}
		})
	}
}

// Every executor ends an interrupted turn the same way: exactly one error, no
// reply and no completion. The fake must agree, or stop bugs become untestable.
func TestInterruptedTurnContract(t *testing.T) {
	script := func(body string) string {
		file := filepath.Join(t.TempDir(), "cli.sh")
		if err := testprog.WriteFile(file, []byte("#!/bin/sh\n"+body), 0700); err != nil {
			t.Fatal(err)
		}
		return file
	}
	codex := `read -r init
echo '{"id":2,"result":{"thread":{"id":"th"}}}'
while read -r line; do case "$line" in
*turn/start*) echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
	echo '{"method":"item/agentMessage/delta","params":{"delta":"partial"}}' ;;
*turn/interrupt*) echo '{"method":"turn/completed","params":{"turn":{"id":"tu","status":"interrupted"}}}'; exit ;;
esac; done
`
	for name, a := range map[string]protocol.HarnessAdapter{
		"fake":  NewFakeAdapter(""),
		"cc":    NewClaudeAdapter(script(`echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"partial"}}}'`+"\nexec sleep 30\n"), ""),
		"agy":   NewAgyAdapter(script(`echo '{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":"partial"}}'`+"\nexec sleep 30\n"), ""),
		"codex": NewCodexAdapter(script(codex), ""),
	} {
		t.Run(name, func(t *testing.T) {
			defer func() { _ = a.Close(t.Context()) }()
			if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "s", CWD: t.TempDir(), UserPrompt: "[FAKE:STREAM]"}); err != nil {
				t.Fatal(err)
			}
			limit := time.After(15 * time.Second)
			errors, settled := 0, (<-chan time.Time)(nil)
			for {
				select {
				case ev := <-a.Events():
					switch ev.Kind {
					case "delta":
						if err := a.Interrupt(t.Context(), "s"); err != nil {
							t.Fatal(err)
						}
					case "error":
						if errors++; ev.ErrorClass != domain.ErrProtocol {
							t.Fatalf("unexpected class %+v", ev)
						}
						settled = time.After(300 * time.Millisecond)
					case "message", "completed":
						t.Fatalf("a stopped turn must not claim a reply: %+v", ev)
					}
				case <-settled:
					if errors != 1 {
						t.Fatalf("terminal events: %d", errors)
					}
					return
				case <-limit:
					t.Fatal("the stopped turn never ended")
				}
			}
		})
	}
}

// The CLI may close its input after sending a terminal failure while the
// adapter still owes a turn/start. Do not replace a queued native error with
// the local write error, and do not emit two terminal receipts.
func TestCodexDrainsNativeFailureAfterClosedInput(t *testing.T) {
	file := filepath.Join(t.TempDir(), "closed.sh")
	body := `#!/bin/sh
read -r init
read -r start
exec 0<&-
echo '{"id":2,"result":{"thread":{"id":"closing"}}}'
echo '{"method":"turn/started","params":{"turn":{"id":"turn"}}}'
echo '{"method":"error","params":{"error":{"message":"slow down","codexErrorInfo":"rateLimitExceeded"}}}'
echo '{"method":"turn/completed","params":{"turn":{"id":"turn","status":"failed"}}}'
`
	if err := testprog.WriteFile(file, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	a := NewCodexAdapter(file, "")
	defer func() { _ = a.Close(t.Context()) }()
	if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "terminal", CWD: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	var got int
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case ev := <-a.Events():
			if ev.Kind == "error" || ev.Kind == "completed" {
				got++
				if ev.ErrorClass != domain.ErrRateLimit || got != 1 {
					t.Fatalf("native failure displaced or duplicated: %+v", ev)
				}
			}
		case <-time.After(10 * time.Millisecond):
			a.mu.Lock()
			left := len(a.sessions)
			a.mu.Unlock()
			if left == 0 && len(a.Events()) == 0 {
				if got != 1 {
					t.Fatalf("terminal event count %d", got)
				}
				return
			}
		case <-deadline.C:
			t.Fatal("native stream did not close")
		}
	}
}

func TestProviderSettingsRefuseInjectedHelper(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	for _, raw := range []string{
		`{"apiKeyHelper":"echo hidden"}`,
		`{"apiKeyHelper":"/usr/bin/true; echo hidden"}`,
		`{"apiKeyHelper":"/usr/bin/true key"}`,
		`{"env":{"ANTHROPIC_BASE_URL":"https://user:secret@example.invalid"}}`,
		`{"env":{"ANTHROPIC_BASE_URL":"https://example.invalid/?secret=data"}}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, e := claudeProviderConfig(protocol.AdapterStartRequest{}); e == nil || strings.Contains(e.Error(), "hidden") || strings.Contains(e.Error(), "secret") {
			t.Fatal("unsafe provider data was accepted or echoed")
		}
	}
}
