package adapter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// turn runs one turn to its end and returns what the owner gets to see of it.
func turn(t *testing.T, a protocol.HarnessAdapter, req protocol.AdapterStartRequest) (events []protocol.AdapterEvent) {
	t.Helper()
	closeAfter(t, a)
	req.SessionID, req.UserPrompt = "ses", "干活"
	if req.CleanEnv == nil {
		req.CleanEnv = os.Environ()
	}
	if req.CWD == "" {
		req.CWD = t.TempDir()
	}
	if err := a.StartOrResume(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	for ev := range a.Events() {
		events = append(events, ev)
		if ev.Kind == "error" {
			t.Fatalf("the turn failed: %s", ev.ErrorMessage)
		}
		if ev.Kind == "completed" {
			break
		}
	}
	return events
}

func find(events []protocol.AdapterEvent, kind, call string) (found protocol.AdapterEvent) {
	for _, ev := range events {
		if ev.Kind == kind && ev.ToolCallID == call {
			found = ev
		}
	}
	return found
}

// With a model that has no auto mode Claude starts in default and says so in
// its first message. These are the modes 2.1.354 names there.
func TestClaudeSaysWhichTierItWorksIn(t *testing.T) {
	t.Parallel()
	for native, want := range map[string]domain.PermissionMode{
		"auto": domain.PermAuto, "default": domain.PermDefault, "manual": domain.PermDefault, "bypassPermissions": domain.PermBypass, "plan": domain.PermPlan, "": domain.PermDefault,
	} {
		out := `echo '{"type":"system","subtype":"init","session_id":"native","permissionMode":"` + native + `"}'; echo '{"type":"result","result":"完成"}'`
		events := turn(t, NewClaudeAdapter(script(t, out), ""), protocol.AdapterStartRequest{PermissionMode: domain.PermAuto})
		if got := find(events, "started", "").PermissionMode; got != want {
			t.Errorf("%q is taken for %q, want %q", native, got, want)
		}
	}
	if got := claudeSays("acceptEdits", true); got != "" {
		t.Errorf("a device under a grant reports the tier %q", got)
	}
}

func TestClaudeFullAccessReceipt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, field string
		want        domain.PermissionMode
	}{
		{"missing", "", ""},
		{"null", `,"permissionMode":null`, ""},
		{"empty", `,"permissionMode":""`, ""},
		{"invalid", `,"permissionMode":false`, ""},
		{"unknown", `,"permissionMode":"newMode"`, ""},
		{"asks", `,"permissionMode":"default"`, domain.PermDefault},
		{"manual", `,"permissionMode":"manual"`, domain.PermDefault},
		{"reviews", `,"permissionMode":"auto"`, domain.PermAuto},
		{"reads", `,"permissionMode":"plan"`, domain.PermPlan},
		{"confirmed", `,"permissionMode":"bypassPermissions"`, domain.PermBypass},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := `case " $* " in *" --permission-mode bypassPermissions "*) ;; *) exit 1 ;; esac
echo '{"type":"system","subtype":"init","session_id":"native"` + tc.field + `}'
echo '{"type":"result","result":"完成"}'`
			events := turn(t, NewClaudeAdapter(script(t, out), ""), protocol.AdapterStartRequest{PermissionMode: domain.PermBypass})
			start := find(events, "started", "")
			why := ""
			if tc.want == "" {
				why = protocol.TierUnreported
			}
			if start.CLISessionID != "native" || start.PermissionMode != tc.want || start.PermissionWhy != why {
				t.Fatalf("receipt: %q %q, want %q %q", start.PermissionMode, start.PermissionWhy, tc.want, why)
			}
		})
	}
}

// Recorded from Claude Code 2.1.354 in auto mode, shortened.
const (
	claudeBlockedStep = `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"Permission for this action was denied by the Claude Code auto mode classifier. Reason: [Greeting Scripts] Running hello-1.sh is hard-blocked.. If you have other tasks that don`
	claudeBlockedRest = `t depend on this action, continue working on those.","is_error":true,"tool_use_id":"toolu_1"}]},"tool_result_meta":[{"id":"toolu_1","non_execution_kind":"automode-blocked","refused_by":"auto_mode","denial_words":{"lead":"Permission for this action was denied by the Claude Code auto mode classifier. Reason: ","advice":" If you have other tasks that dont depend on this action, continue working on those."},"permission_decision":{"decision":"reject","source":"config","reason_type":"classifier"}}]}`
	claudeRefusedStep = `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"本人没有同意，这一步没有执行。","is_error":true,"tool_use_id":"toolu_2"}]},"tool_result_meta":[{"id":"toolu_2","non_execution_kind":"permission-rule","permission_decision":{"decision":"reject","source":"user_reject"}}]}`
	claudeUnsureStep  = `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"auto-mode-classifier is temporarily unavailable","is_error":true,"tool_use_id":"toolu_3"}]},"tool_result_meta":[{"id":"toolu_3","non_execution_kind":"automode-unavailable"}]}`
)

// The owner sees which step auto mode stopped and why, without the advice that
// is meant for the model. A step he refused himself is not such a one.
func TestClaudeShowsWhatItsAutoModeStopped(t *testing.T) {
	t.Parallel()
	lines := []string{`{"type":"system","subtype":"init","session_id":"native","permissionMode":"auto"}`}
	for _, id := range []string{"toolu_1", "toolu_2", "toolu_3"} {
		lines = append(lines, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"`+id+`","name":"Bash","input":{"command":"./hello-1.sh"}}]}}`)
	}
	lines = append(lines, claudeBlockedStep+claudeBlockedRest, claudeRefusedStep, claudeUnsureStep, `{"type":"result","result":"完成"}`)
	file := filepath.Join(t.TempDir(), "stream")
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	events := turn(t, NewClaudeAdapter(script(t, `cat "`+file+`"`), ""), protocol.AdapterStartRequest{PermissionMode: domain.PermAuto})
	for id, want := range map[string][2]string{
		"toolu_1": {"blocked", "[Greeting Scripts] Running hello-1.sh is hard-blocked."},
		"toolu_2": {"error", "本人没有同意，这一步没有执行。"},
		"toolu_3": {"blocked", "Claude 没能判断这一步安不安全，所以没有执行"},
	} {
		if ev := find(events, "tool_completed", id); ev.ToolStatus != want[0] || ev.ToolOutput != want[1] {
			t.Errorf("%s ended as %q: %q", id, ev.ToolStatus, ev.ToolOutput)
		}
	}
}

// Where nothing answers for the reviewer of its auto mode, Claude does none of the
// steps and gives the turn up. The owner is asked instead, in the same conversation.
func TestClaudeAsksWhereItsAutoModeCannotCheck(t *testing.T) {
	t.Parallel()
	const gaveUp = `{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["Auto mode could not check some actions Claude tried, so they did not run: Bash (3 calls)."]}`
	claude := func(step, last, end string) *ClaudeAdapter {
		return NewClaudeAdapter(script(t, `printf '%s\n' "$*" >>"$0.args"
case "$*" in
*"--permission-mode auto"*) cat <<'EOF'
{"type":"system","subtype":"init","session_id":"native","permissionMode":"auto"}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_3","name":"Bash","input":{"command":"./hello-1.sh"}}]}}
`+step+`
{"type":"assistant","message":{"content":[{"type":"text","text":"没能检查，没有跑。"}]}}
`+last+`
EOF
exit 1 ;;
esac
echo '{"type":"system","subtype":"init","session_id":"native","permissionMode":"default"}'
echo '{"type":"assistant","message":{"content":[{"type":"text","text":"完成"}]}}'
`+end), "/bin/true")
	}
	const done = `echo '{"type":"result","result":"完成"}'`
	a := claude(claudeUnsureStep, gaveUp, done)
	events := turn(t, a, protocol.AdapterStartRequest{PermissionMode: domain.PermAuto, LedgerBlock: "资料", MCPSocketPath: "/tmp/none",
		Attachments: []protocol.StagedAttachment{{Name: "表.csv", LocalPath: "/tmp/staged/表.csv"}}})
	if got := find(events, "started", ""); got.PermissionMode != domain.PermDefault || got.PermissionWhy != protocol.TierUnreviewed {
		t.Errorf("the owner reads that it works in %q, %q", got.PermissionMode, got.PermissionWhy)
	}
	parts := map[string]string{}
	for _, ev := range events {
		if ev.Kind == "delta" {
			parts[ev.Part] += ev.Text
		}
	}
	if len(parts) != 2 {
		t.Errorf("what it said before and after reads as one sentence: %q", parts)
	}
	if got := find(events, "message", "").Text; got != "完成" {
		t.Errorf("answered %q", got)
	}
	args, _ := os.ReadFile(a.BinaryPath + ".args")
	if again := string(args); strings.Count(again, "--permission-mode ") != 2 || !strings.Contains(again, "--resume native") || strings.Count(again, "干活") != 1 || strings.Count(again, "--permission-prompt-tool") != 2 || strings.Count(again, "--add-dir /tmp/staged") != 2 {
		t.Errorf("started with %s", again)
	}
	const limit = `{"type":"result","subtype":"success","is_error":true,"api_error_status":429,"result":"You've hit your session limit"}`
	asks := protocol.AdapterStartRequest{MCPSocketPath: "/tmp/none"}
	for name, one := range map[string]struct {
		step, last, end string
		req             protocol.AdapterStartRequest
		starts          int
	}{
		"一步是它自己拦下的": {claudeBlockedStep + claudeBlockedRest, gaveUp, done, asks, 1},
		"没有地方问本人":   {claudeUnsureStep, gaveUp, done, protocol.AdapterStartRequest{}, 1},
		"额度用完了":     {claudeUnsureStep, limit, done, asks, 1},
		"第二次也没做成":   {claudeUnsureStep, gaveUp, "cat <<'EOF'\n" + claudeUnsureStep + "\n" + gaveUp + "\nEOF\nexit 1", asks, 2},
	} {
		a, req := claude(one.step, one.last, one.end), one.req
		req.PermissionMode = domain.PermAuto
		req.SessionID, req.UserPrompt, req.CleanEnv, req.CWD = "ses", "干活", os.Environ(), t.TempDir()
		closeAfter(t, a)
		if err := a.StartOrResume(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		for ev := range a.Events() {
			if ev.Kind == "completed" {
				t.Errorf("%s：went on all the same", name)
			}
			if ev.Kind == "completed" || ev.Kind == "error" {
				break
			}
		}
		if args, _ := os.ReadFile(a.BinaryPath + ".args"); strings.Count(string(args), "--permission-mode ") != one.starts {
			t.Errorf("%s：started with %s", name, args)
		}
	}
}

// codexPeer answers like Codex 0.179.0 and keeps what it was sent.
func codexPeer(t *testing.T, result, during string) (*CodexAdapter, func(method string) map[string]any) {
	t.Helper()
	a := NewCodexAdapter(script(t, `while read -r line; do
printf '%s\n' "$line" >>"$0.sent"
id=$(expr "$line" : '.*"id":\([0-9]*\)')
case "$line" in
*thread/start*|*thread/resume*) echo '{"id":'$id',"result":{"thread":{"id":"native"}`+result+`}}' ;;
*turn/start*) echo '{"id":'$id',"result":{"turn":{"id":"tu"}}}'
	echo '{"method":"turn/started","params":{"threadId":"native","turn":{"id":"tu"}}}'
	`+during+`
	echo '{"method":"item/completed","params":{"threadId":"native","item":{"type":"agentMessage","text":"完成"}}}'
	`+codexDone+` ;;
esac; done`), "")
	return a, func(method string) map[string]any {
		t.Helper()
		all := asked(t, a, method)
		if len(all) == 0 {
			t.Fatalf("no %s", method)
		}
		return all[0]
	}
}

// asked is everything a codexPeer was sent by that name.
func asked(t *testing.T, a *CodexAdapter, method string) (all []map[string]any) {
	t.Helper()
	raw, err := os.ReadFile(a.BinaryPath + ".sent")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(raw)) {
		var msg struct {
			Method string
			Params map[string]any
		}
		if json.Unmarshal([]byte(line), &msg) == nil && msg.Method == method {
			all = append(all, msg.Params)
		}
	}
	return all
}

const codexAsAsked = `,"approvalsReviewer":"auto_review","approvalPolicy":"on-request","sandbox":{"type":"workspaceWrite"}`

func TestCodexStartsInTheTierItWasGiven(t *testing.T) {
	t.Parallel()
	full := `,"approvalsReviewer":"user","approvalPolicy":"never","sandbox":{"type":"dangerFullAccess"}`
	for name, tc := range map[string]struct {
		mode   domain.PermissionMode
		says   string
		thread [3]string // sandbox, approvalPolicy, approvalsReviewer
		works  domain.PermissionMode
		asks   bool // every step that changes something, for the turn as well
	}{
		"ask":                    {domain.PermDefault, codexAsAsked, [3]string{"read-only", "on-request", "user"}, domain.PermDefault, true},
		"auto":                   {domain.PermAuto, codexAsAsked, [3]string{"workspace-write", "on-request", "auto_review"}, domain.PermAuto, false},
		"full access":            {domain.PermBypass, full, [3]string{"danger-full-access", "never", "user"}, domain.PermBypass, false},
		"read-only":              {domain.PermPlan, codexAsAsked, [3]string{"read-only", "on-request", "user"}, domain.PermPlan, true},
		"auto it does not have":  {domain.PermAuto, `,"approvalsReviewer":"user","approvalPolicy":"on-request","sandbox":{"type":"workspaceWrite"}`, [3]string{"workspace-write", "on-request", "auto_review"}, domain.PermDefault, true},
		"auto, too old to say":   {domain.PermAuto, ``, [3]string{"workspace-write", "on-request", "auto_review"}, domain.PermDefault, true},
		"full access it refuses": {domain.PermBypass, codexAsAsked, [3]string{"danger-full-access", "never", "user"}, domain.PermDefault, true},
	} {
		for _, resume := range []string{"", "native"} {
			t.Run(name+" "+resume, func(t *testing.T) {
				t.Parallel()
				a, sent := codexPeer(t, tc.says, "")
				events := turn(t, a, protocol.AdapterStartRequest{PermissionMode: tc.mode, ResumeRef: resume, ScopeRoots: []string{"/work"}, ChatNetwork: true})
				if got := find(events, "started", "").PermissionMode; got != tc.works {
					t.Errorf("reports %q, want %q", got, tc.works)
				}
				method := "thread/start"
				if resume != "" {
					method = "thread/resume"
				}
				opened := sent(method)
				if got := [3]string{opened["sandbox"].(string), opened["approvalPolicy"].(string), opened["approvalsReviewer"].(string)}; got != tc.thread {
					t.Errorf("opened with %v, want %v", got, tc.thread)
				}
				begun := sent("turn/start")
				policy, _ := begun["sandboxPolicy"].(map[string]any)
				if asks := policy["type"] == "readOnly" && policy["networkAccess"] == false && begun["approvalsReviewer"] == "user"; asks != tc.asks {
					t.Errorf("the turn began with %v", begun)
				}
				if (policy["type"] == "workspaceWrite") != (tc.works == domain.PermAuto) {
					t.Errorf("may write without asking: %v", policy)
				}
			})
		}
	}
}

// Codex stays up between the turns of a conversation. What it said when that
// began holds for every one of them, not what the Hub goes on asking for.
func TestCodexStaysInTheTierItSaid(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		says     string
		works    domain.PermissionMode
		sandbox  string
		reviewer string
	}{
		"auto": {codexAsAsked, domain.PermAuto, "workspaceWrite", "auto_review"},
		"asks": {`,"approvalsReviewer":"user","approvalPolicy":"on-request","sandbox":{"type":"workspaceWrite"}`, domain.PermDefault, "readOnly", "user"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, _ := codexPeer(t, tc.says, "")
			req := protocol.AdapterStartRequest{PermissionMode: domain.PermAuto, ScopeRoots: []string{"/work"}, ChatNetwork: true, CWD: t.TempDir()}
			for n := 1; n <= 3; n++ {
				if got := find(turn(t, a, req), "started", "").PermissionMode; got != tc.works {
					t.Errorf("turn %d reports %q, want %q", n, got, tc.works)
				}
			}
			begun := asked(t, a, "turn/start")
			if len(begun) != 3 || len(asked(t, a, "thread/start")) != 1 {
				t.Fatalf("%d turns, and the conversation was opened %d times", len(begun), len(asked(t, a, "thread/start")))
			}
			for n, params := range begun {
				if policy, _ := params["sandboxPolicy"].(map[string]any); policy["type"] != tc.sandbox || params["approvalsReviewer"] != tc.reviewer {
					t.Errorf("turn %d began with %v", n+1, params)
				}
			}
		})
	}
}

// Directories a device was given have rights of their own. What both programs
// are started with there is written out, so that no change of the tiers can
// move it. The tier only settles who lets Codex out of them.
func TestGrantedDevicesStayAsTheyWere(t *testing.T) {
	t.Parallel()
	for mode, reviewer := range map[domain.PermissionMode]string{domain.PermDefault: "user", domain.PermAuto: "auto_review", domain.PermPlan: "user"} {
		checkout := t.TempDir()
		grant := &protocol.WorkspaceGrant{Checkout: checkout, Work: checkout, Scratch: t.TempDir(), Verification: "go-test"}
		req := protocol.AdapterStartRequest{PermissionMode: mode, Grant: grant, CWD: checkout, ScopeRoots: []string{checkout}}
		want, profile := []string{"--restricted", "--tools", "Read,Glob,Grep,Edit,Write", "--permission-mode", "acceptEdits"}, codexWorkspace
		if mode == domain.PermPlan {
			profile = codexReading
			want = []string{"--restricted", "--tools", "Read,Glob,Grep", "--permission-mode", "plan"}
		}
		if got := claudePermissionArgs(req); !reflect.DeepEqual(got, want) {
			t.Errorf("Claude in %s starts with %v", mode, got)
		}

		a, sent := codexPeer(t, codexAsAsked, "")
		cs, buf := &codexSession{}, &turnBuffer{}
		cs.stdin = buf
		if err := a.openThread(cs, req); err != nil {
			t.Fatal(err)
		}
		_ = sent
		var opened struct{ Params map[string]any }
		lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
		if err := json.Unmarshal([]byte(lines[len(lines)-1]), &opened); err != nil {
			t.Fatal(err)
		}
		if want := (map[string]any{"cwd": checkout, "developerInstructions": "", "permissions": profile, "approvalPolicy": "on-request", "approvalsReviewer": reviewer, "config": map[string]any{"tools.experimental_request_user_input.enabled": false}}); !reflect.DeepEqual(opened.Params, want) {
			t.Errorf("Codex in %s opens with %v", mode, opened.Params)
		}
		buf.Reset()
		cs.threadID = "native"
		if err := a.startTurn(cs, req); err != nil {
			t.Fatal(err)
		}
		var begun struct{ Params map[string]any }
		if err := json.Unmarshal(buf.Bytes(), &begun); err != nil {
			t.Fatal(err)
		}
		delete(begun.Params, "input")
		if want := (map[string]any{"threadId": "native", "permissions": profile, "approvalPolicy": "on-request", "approvalsReviewer": reviewer}); !reflect.DeepEqual(begun.Params, want) {
			t.Errorf("Codex in %s begins with %v", mode, begun.Params)
		}
	}

	// Without its word that it reviews its own steps they go to the owner.
	granted := protocol.AdapterStartRequest{PermissionMode: domain.PermAuto, Grant: &protocol.WorkspaceGrant{}}
	for reviewer, want := range map[string][2]domain.PermissionMode{"auto_review": {domain.PermAuto, domain.PermAuto}, "user": {"", domain.PermDefault}, "": {"", domain.PermDefault}} {
		req := granted
		if said := settle(codexSays(map[string]any{"approvalsReviewer": reviewer}, req), &req); said != want[0] || req.PermissionMode != want[1] {
			t.Errorf("reviewed by %q it reports %q and goes on in %q", reviewer, said, req.PermissionMode)
		}
	}
	granted.PermissionMode = domain.PermDefault
	if said := settle(domain.PermAuto, &granted); said != "" || granted.PermissionMode != domain.PermDefault {
		t.Errorf("a turn that asks, in a program that need not, reports %q and goes on in %q", said, granted.PermissionMode)
	}
}

// Recorded from Codex 0.179.0, shortened. A step its reviewer stops ends as
// declined, just like one the owner refuses.
func TestCodexShowsWhatItsReviewerStopped(t *testing.T) {
	t.Parallel()
	item := func(id, status string) string {
		return `echo '{"method":"item/completed","params":{"threadId":"native","item":{"type":"commandExecution","id":"` + id + `","command":"curl -sI https://example.com","status":"` + status + `"}}}'`
	}
	review := func(target, action, status, why string) string {
		return `echo '{"method":"item/autoApprovalReview/completed","params":{"threadId":"native","turnId":"tu","reviewId":"review-` + target + `","targetItemId":"` + target + `","review":{"status":"` + status + `","rationale":"` + why + `"},"action":` + action + `}}'`
	}
	command := `{"type":"command","source":"unifiedExec","command":"curl -sI https://example.com","cwd":"/work"}`
	a, _ := codexPeer(t, codexAsAsked, strings.Join([]string{
		review("one", command, "denied", "用户明确未授权联网"), item("one", "declined"),
		review("two", command, "approved", "风险低"), item("two", "completed"),
		item("three", "declined"),
		review("four", command, "timedOut", ""), item("four", "declined"),
		review("five", `{"type":"networkAccess","host":"example.com","port":443,"protocol":"https","target":"https://example.com:443"}`, "denied", "没有让它联网"), item("five", "completed"),
	}, "\n"))
	events := turn(t, a, protocol.AdapterStartRequest{PermissionMode: domain.PermAuto})
	for id, want := range map[string][2]string{
		"one": {"blocked", "用户明确未授权联网"}, "two": {"ok", ""}, "three": {"denied", ""}, "four": {"blocked", "Codex 没能及时判断这一步，所以没有执行"},
		"five": {"ok", ""}, "review-five": {"blocked", "没有让它联网"},
	} {
		if ev := find(events, "tool_completed", id); ev.ToolStatus != want[0] || ev.ToolOutput != want[1] {
			t.Errorf("%s ended as %q: %q", id, ev.ToolStatus, ev.ToolOutput)
		}
	}
	if ev := find(events, "tool_completed", "review-five"); ev.ToolTarget != "https://example.com:443" {
		t.Errorf("does not say what was stopped: %+v", ev)
	}
}

// agy names one mode for ask and auto alike. All it can tell is that it did not
// take full access.
func TestAgyReportsNoMoreThanItKnows(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		asked       domain.PermissionMode
		native, got string
	}{
		"ask":                  {domain.PermDefault, "request-review", "default"},
		"auto":                 {domain.PermAuto, "request-review", "auto"},
		"full access":          {domain.PermBypass, "always-proceed", "bypass"},
		"full access it drops": {domain.PermBypass, "request-review", "default"},
		"no acknowledgement":   {domain.PermBypass, "", ""},
	} {
		out := `echo '{"event":"init","conversation_id":"native","init":{"permission_mode":"` + tc.native + `"}}'; echo '{"event":"result","result":{"status":"SUCCESS","response":"完成"}}'`
		events := turn(t, NewAgyAdapter(script(t, out), ""), protocol.AdapterStartRequest{PermissionMode: tc.asked})
		start := find(events, "started", "")
		if got := start.PermissionMode; string(got) != tc.got {
			t.Errorf("%s: %q, want %q", name, got, tc.got)
		}
		if (start.PermissionWhy == protocol.TierUnreported) != (tc.native == "") {
			t.Errorf("%s: missing permission report not distinguished from a workspace grant", name)
		}
	}
}

// Claude 2.1.358 says auto_mode_off_by when its settings forbid auto, but not which file, and nothing where they
// forbid full access. The device looks for the file, so that the owner reads where to change it.
func TestClaudeTellsWhichSettingsForbidTheTier(t *testing.T) {
	t.Parallel()
	const reported = `,"auto_mode_off_by":"auto_mode_settings"`
	for name, tc := range map[string]struct {
		asked         domain.PermissionMode
		mode, field   string
		user, project string // what stands in the settings of the owner, and of the repository
		want          []string
	}{
		"auto, by the owner":      {domain.PermAuto, "default", reported, `{"disableAutoMode":"disable"}`, "", []string{"off", "~/.claude/settings.json"}},
		"auto, under permissions": {domain.PermAuto, "default", reported, `{"permissions":{"disableAutoMode":"disable"}}`, "", []string{"off", "~/.claude/settings.json"}},
		"auto, by both":           {domain.PermAuto, "default", reported, `{"disableAutoMode":"disable"}`, `{"disableAutoMode":"disable"}`, []string{"off", "~/.claude/settings.json", "~/repo/.claude/settings.json"}},
		"auto, by who knows whom": {domain.PermAuto, "default", reported, `{}`, "", []string{"off"}},
		"auto, before it said so": {domain.PermAuto, "default", "", `{"disableAutoMode":"disable"}`, "", []string{"off", "~/.claude/settings.json"}},
		"auto, no such model":     {domain.PermAuto, "default", "", `{"disableAutoMode":"no"}`, "", []string{""}},
		"auto it has":             {domain.PermAuto, "auto", "", `{"disableAutoMode":"disable"}`, "", []string{""}},
		"full access":             {domain.PermBypass, "default", "", `{"permissions":{"disableBypassPermissionsMode":"disable"}}`, "", []string{"off", "~/.claude/settings.json"}},
		"full, auto alone is off": {domain.PermBypass, "default", "", `{"disableAutoMode":"disable"}`, "", []string{""}},
		"asked to ask":            {domain.PermDefault, "default", "", `{"disableAutoMode":"disable"}`, "", []string{""}},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			write := func(file, text string) {
				if text == "" {
					return
				}
				if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			repo := filepath.Join(home, "repo")
			write(filepath.Join(home, ".claude", "settings.json"), tc.user)
			write(filepath.Join(repo, ".claude", "settings.json"), tc.project)
			write(filepath.Join(repo, ".git", "HEAD"), "ref: refs/heads/main")
			write(filepath.Join(repo, "web", "a.ts"), "1")
			out := `echo '{"type":"system","subtype":"init","session_id":"native","permissionMode":"` + tc.mode + `"` + tc.field + `}'; echo '{"type":"result","result":"完成"}'`
			events := turn(t, NewClaudeAdapter(script(t, out), ""), protocol.AdapterStartRequest{PermissionMode: tc.asked, CWD: filepath.Join(repo, "web"), CleanEnv: []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}})
			if got, want := find(events, "started", "").PermissionWhy, strings.Join(tc.want, "\n"); got != want {
				t.Errorf("%q, want %q", got, want)
			}
		})
	}
}
