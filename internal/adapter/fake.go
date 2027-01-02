package adapter

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

type fakeSessionState struct {
	req             protocol.AdapterStartRequest
	turnCount       int
	prefixHash      string
	answer          chan bool
	told            chan string       // set while it takes in words halfway
	asked           domain.ApprovalID // the request being waited on; answered once, like the real CLIs
	interruptCancel context.CancelFunc
}

// FakeAdapter implements protocol.HarnessAdapter deterministically for fast S-tier E2E & eval runs.
// Prompt directives trigger behaviors:
//   - [FAKE:STREAM]         -> streams words and commands for some seconds; [FAKE:STREAM:HOLD] stays in the first command
//   - [FAKE:APPROVAL]       -> emits approval.requested, waits for ResolveApproval, then completes
//   - [FAKE:429]            -> emits session.error with ErrRateLimit
//   - [FAKE:503]            -> streams half a reply, then emits session.error with ErrAPI5xx
//   - [FAKE:HALF]           -> stops halfway through its answer until it is interrupted or told something, and begins anew then, like Codex
//   - [FAKE:FAIL:<class>:<seconds>:<text>] -> emits session.error of that class; a number other than 0 is how
//     long until the quota is back
//   - [FAKE:LIMIT:<n>:<seconds>] -> has no quota left for this turn and the next ones, n in all, and says each time
//     that it is back in so many seconds
//   - [FAKE:QUOTA:<name>:<percent>:<seconds>] -> reports first how much of a quota is used and when it is back
//   - [FAKE:PUSH]           -> starts a push and never tells how it went
//   - [FAKE:RECALL]         -> repeats every prompt this native session has heard
//   - [FAKE:NOTE]           -> repeats what the Hub handed over along with this prompt
//   - [FAKE:OVERSIZE]       -> emits >4000-token output (tests bounded report truncation)
//   - [FAKE:SLOW]           -> waits for Steer or Interrupt or short timeout, after the tools if it is said behind them
//   - [FAKE:CUT]            -> runs a command that does not end before its device program does, and is done once it goes on
//   - [FAKE:SLOW DRAFT]     -> takes some seconds once it is asked for a draft of the profile
//   - [FAKE:ECHO_ENV]       -> returns CleanEnv keys back as output (tests Zero ENV secret isolation)
//   - [FAKE:PICK:<option>:<sure>] -> answers a one-shot question with that option
//   - [FAKE:TITLE:<title>]  -> answers a one-shot question with that title
//   - [FAKE:SAY:<text>]     -> answers with that text and nothing else
//   - [FAKE:MCP:<tool>:<j>] -> calls UDS mcp-shim socket directly if present (or ShimBinPath subprocess)
//   - [FAKE:TOOL:<tool>:<j>] -> calls the tools like a model that understood the words before them, one after
//     the other, $EVENT being the first one its inbox lists, and answers in words: with a report, that it is done, or why it was refused
type FakeAdapter struct {
	ShimBinPath string

	mu       sync.Mutex
	sessions map[domain.SessionID]*fakeSessionState
	heard    map[string][]string // native session -> prompts, so tests can tell a resume from a fresh start
	*eventStream
}

var (
	fakeFail  = regexp.MustCompile(`\[FAKE:FAIL:(\w+):(-?\d+):([^\]]*)\]`)
	fakeLimit = regexp.MustCompile(`\[FAKE:LIMIT:(\d+):(\d+)\]`)
	fakeQuota = regexp.MustCompile(`\[FAKE:QUOTA:(\w+):(\d+):(\d+)\]`)
	fakePick  = regexp.MustCompile(`\[FAKE:PICK:(\w+):([0-9.]+)\]`)
	fakeKnow  = regexp.MustCompile(`\[FAKE:KNOW:(\w*)\|([^|\]]+)\|([^|\]]+)\|([^|\]]*)(?:\|(\d+))?\]`)
	fakeTitle = regexp.MustCompile(`\[FAKE:TITLE:([^\]]+)\]`)
	fakeEvent = regexp.MustCompile(`evt_\w+`)
	fakeSay   = regexp.MustCompile(`\[FAKE:SAY:([^\]]+)\]`)
)

func NewFakeAdapter(shimBinPath string) *FakeAdapter {
	return &FakeAdapter{
		ShimBinPath: shimBinPath,
		sessions:    make(map[domain.SessionID]*fakeSessionState),
		heard:       make(map[string][]string),
		eventStream: newEventStream(),
	}
}

func (f *FakeAdapter) Kind() domain.HarnessKind { return domain.HarnessFake }

func (f *FakeAdapter) StartOrResume(ctx context.Context, req protocol.AdapterStartRequest) error {
	f.mu.Lock()
	st, exists := f.sessions[req.SessionID]
	if !exists {
		st = &fakeSessionState{
			req:        req,
			prefixHash: domain.ComputeHash(req.PrefixBlock),
		}
		f.sessions[req.SessionID] = st
	}
	st.turnCount++
	turnNum := st.turnCount
	prefixReused := turnNum > 1 || req.ResumeRef != ""
	turnCtx, cancel := context.WithCancel(ctx)
	st.interruptCancel = cancel
	cliRef := req.ResumeRef
	if cliRef == "" {
		cliRef = "fake_" + string(req.SessionID)
	}
	if req.Fork != nil && turnNum == 1 {
		before, known := f.heard[req.Fork.Ref]
		if n, err := strconv.Atoi(req.Fork.At); req.Fork.At != "" && err == nil && n <= len(before) {
			before = before[:n]
		} else if req.Fork.At != "" {
			known = false
		}
		if known {
			f.heard[cliRef] = slices.Clone(before)
		} else {
			defer f.emit(notForked(&req))
		}
	}
	if req.Outsider != nil { // like the real ones it finds what was said before in its room
		kept := filepath.Join(req.Outsider.Config, cliRef+".jsonl")
		if raw, err := os.ReadFile(kept); err == nil {
			f.heard[cliRef] = strings.Split(string(raw), "\x00")
		}
		_ = os.WriteFile(kept, []byte(strings.Join(append(f.heard[cliRef], req.UserPrompt), "\x00")), 0o600)
	}
	f.heard[cliRef] = append(f.heard[cliRef], req.UserPrompt)
	turn := strconv.Itoa(len(f.heard[cliRef]))
	heard, limited := strings.Join(f.heard[cliRef], "；"), usedUpFor(f.heard[cliRef])
	f.mu.Unlock()

	mode := NormalizePermissionMode(req.PermissionMode)
	if mode == domain.PermAuto && strings.Contains(req.UserPrompt, "[FAKE:NOAUTO]") {
		mode = domain.PermDefault // as Claude does with a model that has no auto mode
	}
	f.emit(protocol.AdapterEvent{
		SessionID:      req.SessionID,
		Kind:           "started",
		CLISessionID:   cliRef,
		CLIResumeCmd:   fmt.Sprintf("alex fake --resume %s", cliRef),
		PermissionMode: mode,
	})

	if limited != 0 && !req.OneShot {
		f.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "error", ErrorClass: domain.ErrQuotaExhaust, ErrorMessage: "You've hit your limit", ResetsAt: time.Now().Unix() + limited})
		return nil
	}
	go f.runTurn(turnCtx, st, req, turnNum, prefixReused, heard, turn)
	return nil
}

// usedUpFor tells how long there is no quota for the latest of these prompts, or 0.
func usedUpFor(heard []string) int64 {
	for _, p := range slices.Backward(heard) {
		if m := fakeLimit.FindStringSubmatch(p); m != nil {
			first := slices.IndexFunc(heard, func(p string) bool { return strings.Contains(p, m[0]) }) // it is quoted when that is gone on with
			if times, _ := strconv.Atoi(m[1]); len(heard)-first > times {
				return 0
			}
			wait, _ := strconv.ParseInt(m[2], 10, 64)
			return wait
		}
	}
	return 0
}

// fail ends a turn the way every native CLI does: one error, no reply, no completion.
func (f *FakeAdapter) fail(sid domain.SessionID, class domain.ErrorClass, msg string) {
	f.emit(protocol.AdapterEvent{SessionID: sid, Kind: "error", ErrorClass: class, ErrorMessage: msg})
}

func (f *FakeAdapter) runTurn(ctx context.Context, st *fakeSessionState, req protocol.AdapterStartRequest, turnNum int, prefixReused bool, heard, turn string) {
	p := fakeSaid.ReplaceAllString(req.UserPrompt, "") // what was said elsewhere is material

	if m := fakeQuota.FindStringSubmatch(p); m != nil {
		percent, _ := strconv.ParseFloat(m[2], 64)
		wait, _ := strconv.ParseInt(m[3], 10, 64)
		used := percent / 100
		f.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "quota", Quota: []protocol.QuotaWindow{{Name: m[1], Used: &used, ResetsAt: time.Now().Unix() + wait}}})
	}
	if strings.Contains(p, "[FAKE:STREAM]") {
		f.streamExample(ctx, req.SessionID, 1700)
		return
	}
	if strings.Contains(p, "[FAKE:STREAM:HOLD]") {
		f.streamExample(ctx, req.SessionID, 60_000)
		return
	}
	if strings.Contains(p, "[FAKE:HALF]") {
		f.halfAnswer(ctx, st, req.SessionID)
		return
	}
	if strings.Contains(p, "[FAKE:429]") {
		f.fail(req.SessionID, domain.ErrRateLimit, "429 upstream rate limit reached")
		return
	}
	if strings.Contains(p, "[FAKE:PUSH]") {
		f.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "tool_started", ToolKind: "command", ToolCallID: domain.NewID("trn"), ToolName: "shell", ToolInput: "git push origin main", ToolTarget: "git push origin main", ToolStatus: "running"})
	}
	if m := fakeFail.FindStringSubmatch(p); m != nil {
		ev := protocol.AdapterEvent{SessionID: req.SessionID, Kind: "error", ErrorClass: domain.ErrorClass(m[1]), ErrorMessage: m[3]}
		if wait, _ := strconv.Atoi(m[2]); wait != 0 {
			ev.ResetsAt = time.Now().Unix() + int64(wait)
		}
		f.emit(ev)
		return
	}
	if strings.Contains(p, "[FAKE:CUT]") {
		if strings.Contains(p, "程序重启过") {
			f.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "message", Text: "核对过了，接着做完了。会话 " + req.ResumeRef})
			f.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "completed"})
			return
		}
		f.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "tool_started", ToolKind: "command", ToolCallID: domain.NewID("trn"), ToolName: "shell", ToolInput: "make bench", ToolTarget: "make bench", ToolStatus: "running"})
		<-ctx.Done()
		f.fail(req.SessionID, domain.ErrProtocol, "interrupted")
		return
	}
	if strings.Contains(p, "[FAKE:503]") {
		f.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "delta", Text: "我先看一下"})
		f.fail(req.SessionID, domain.ErrAPI5xx, "503 upstream unavailable")
		return
	}

	if strings.Contains(p, "[FAKE:APPROVAL]") {
		aprID, answer := domain.ApprovalID(domain.NewID("apr")), make(chan bool, 1)
		f.mu.Lock()
		st.asked, st.answer = aprID, answer
		f.mu.Unlock()
		f.emit(protocol.AdapterEvent{
			SessionID:    req.SessionID,
			Kind:         "approval",
			ApprovalID:   aprID,
			ApprovalKind: domain.ApprovalToolPerm,
			ApprovalBody: `{"command":"git push origin main"}`,
		})
		select {
		case ok := <-answer:
			if !ok {
				f.emit(protocol.AdapterEvent{
					SessionID: req.SessionID,
					Kind:      "message",
					Text:      "Action denied by operator.",
				})
				f.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "completed"})
				return
			}
		case <-ctx.Done():
			f.fail(req.SessionID, domain.ErrProtocol, "interrupted")
			return
		}
	}

	slow, tool := strings.Index(p, "[FAKE:SLOW]"), strings.Index(p, "[FAKE:TOOL:")
	lingers := func() (done bool) {
		select {
		case <-time.After(10 * time.Second):
			return true
		case <-ctx.Done():
			f.fail(req.SessionID, domain.ErrProtocol, "interrupted")
			return false
		}
	}
	if slow >= 0 && (tool < 0 || slow < tool) && !lingers() {
		return
	}

	var outText string
	switch pick, title, say := fakePick.FindStringSubmatch(p), fakeTitle.FindStringSubmatch(p), fakeSay.FindStringSubmatch(p); {
	case req.OneShot && pick != nil:
		outText = fmt.Sprintf(`{"choice":%q,"sure":%s}`, pick[1], pick[2])

	case req.OneShot && strings.Contains(p, `{"notes":[`): // see writeKnowledge
		outText = fakeKnowledge(p)

	case req.OneShot && strings.Contains(p, `{"matters":[`): // see watchPrompt
		outText = fakeMatters(p)

	case req.OneShot && title != nil:
		outText = fmt.Sprintf(`{"title":%q}`, title[1])

	case say != nil:
		if tool >= 0 {
			f.useTools(ctx, req, p) // the scripted final reply follows the tool calls
		}
		outText = say[1]

	case strings.Contains(p, "[FAKE:RECALL]"):
		outText = "听到过：" + heard

	case strings.Contains(p, "[FAKE:NOTE]"):
		outText = "带来的记录：" + req.LedgerBlock

	case strings.Contains(p, "[FAKE:TIER]"):
		outText = "收到的档位：" + string(req.PermissionMode)

	case strings.Contains(p, "[FAKE:BLOCKED]"):
		step := protocol.AdapterEvent{SessionID: req.SessionID, Kind: "tool_started", ToolCallID: domain.NewID("call"), ToolKind: "command", ToolName: "Bash", ToolTarget: "rm -rf ../old-data", ToolInput: `{"command":"rm -rf ../old-data"}`, ToolStatus: "running"}
		f.emit(step)
		step.Kind, step.ToolStatus, step.ToolOutput = "tool_completed", "blocked", "[Irreversible Local Destruction] The user did not name this directory."
		f.emit(step)
		outText = "那一步没有执行，其余的都做完了。"

	case strings.Contains(p, "[FAKE:ECHO_ENV]"):
		outText = "CLEAN_ENV=" + strings.Join(req.CleanEnv, ";")

	case strings.Contains(p, "[FAKE:OVERSIZE]"):
		outText = strings.Repeat("HEAD_MARKER ", 450) + strings.Repeat("NOISE_BLOCK ", 4500) + strings.Repeat("TAIL_MARKER ", 350)

	case strings.Contains(p, "[FAKE:MCP:"):
		outText = f.invokeMCPDirective(ctx, req, p)

	case strings.Contains(p, "[FAKE:TOOL:"):
		outText = f.useTools(ctx, req, p)
		if slow > tool && !lingers() {
			return
		}

	case req.OnlyTool != "":
		outText = f.meet(ctx, req, heard)
		if ctx.Err() != nil {
			f.fail(req.SessionID, domain.ErrProtocol, "interrupted")
			return
		}

	default:
		outText = fmt.Sprintf("[fake turn=%d cwd=%s] ack: %s", turnNum, req.CWD, p)
	}

	inTok := int64(domain.EstimateTokens(req.PrefixBlock + req.LedgerBlock + p))
	cachedTok := int64(0)
	if prefixReused {
		cachedTok = inTok * 85 / 100
	}
	f.emit(protocol.AdapterEvent{
		SessionID:     req.SessionID,
		Kind:          "usage",
		InputTokens:   inTok,
		CachedTokens:  cachedTok,
		OutputTokens:  int64(domain.EstimateTokens(outText)),
		CostUSD:       0.001,
		CostReported:  true,
		ContextTokens: inTok,
		ContextWindow: 200_000,
		PrefixReused:  prefixReused,
	})
	f.emit(protocol.AdapterEvent{
		SessionID: req.SessionID,
		Kind:      "message",
		Text:      outText,
		Turn:      turn,
	})
	f.emit(protocol.AdapterEvent{
		SessionID: req.SessionID,
		Kind:      "completed",
	})
}

// useTools acts on every tool the prompt names and puts what came back into words.
func (f *FakeAdapter) useTools(ctx context.Context, req protocol.AdapterStartRequest, prompt string) string {
	var said []string
	// Nobody who writes a test knows the number something will have in the inbox of the desk.
	prompt = strings.ReplaceAll(prompt, "$EVENT", fakeEvent.FindString(req.LedgerBlock))
	for _, call := range strings.Split(prompt, "[FAKE:TOOL:")[1:] {
		tool, rest, _ := strings.Cut(call, ":")
		var args json.RawMessage
		if err := json.NewDecoder(strings.NewReader(rest)).Decode(&args); err != nil {
			said = append(said, "参数写错了："+err.Error())
			continue
		}
		text := f.toolText(ctx, req, tool, string(args))
		var out struct {
			Receipt, Report, Handover, Reason string
			Matters                           []struct {
				Title, Link, State string
				Answer             string `json:"last_answer"`
			}
			Devices []struct {
				Name    string
				Online  bool
				Started string `json:"program_started"`
			}
			Alex struct{ Version, Commit, Started string }
		}
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			said = append(said, text)
			continue
		}
		switch {
		case out.Reason != "":
			said = append(said, "没有办成："+out.Reason)
		case out.Report != "" || out.Handover != "":
			said = append(said, strings.TrimSpace(out.Handover+"\n\n"+out.Report))
		case out.Receipt != "":
			said = append(said, "已经照办。")
		case out.Matters != nil || out.Devices != nil:
			for i, m := range out.Matters {
				said = append(said, fmt.Sprintf("%d. [%s](%s)，%s。%s", i+1, m.Title, m.Link, m.State, m.Answer))
			}
			if a := out.Alex; a.Version != "" {
				said = append(said, fmt.Sprintf("Alex 自己是 %s，提交 %s，%s启动", a.Version, a.Commit, a.Started))
			}
			for _, d := range out.Devices {
				said = append(said, fmt.Sprintf("%s，在线 %t，Alex 程序 %s启动", d.Name, d.Online, d.Started))
			}
		default:
			said = append(said, text)
		}
	}
	return strings.Join(said, "\n\n")
}

// toolText is what a model would read of a tool's answer.
func (f *FakeAdapter) toolText(ctx context.Context, req protocol.AdapterStartRequest, tool, args string) string {
	raw := f.callTool(ctx, req, tool, args)
	var reply struct {
		ID     int `json:"id"`
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	for _, line := range strings.Split(raw, "\n") {
		if json.Unmarshal([]byte(strings.TrimPrefix(line, "MCP_SHIM_OUT: ")), &reply) == nil && reply.ID == 2 {
			break
		}
	}
	if len(reply.Result.Content) == 0 {
		return "没用上工具：" + raw
	}
	return reply.Result.Content[0].Text
}

func (f *FakeAdapter) invokeMCPDirective(ctx context.Context, req protocol.AdapterStartRequest, prompt string) string {
	idx := strings.Index(prompt, "[FAKE:MCP:")
	rest := prompt[idx+len("[FAKE:MCP:"):]
	end := strings.Index(rest, "]")
	if end >= 0 {
		rest = rest[:end]
	}
	parts := strings.SplitN(rest, ":", 2)
	tool := parts[0]
	args := "{}"
	if len(parts) == 2 && parts[1] != "" {
		args = parts[1]
	}
	return f.callTool(ctx, req, tool, args)
}

func (f *FakeAdapter) callTool(ctx context.Context, req protocol.AdapterStartRequest, tool, args string) string {
	if f.ShimBinPath != "" && req.MCPSocketPath != "" {
		// Execute real `alex mcp-shim` child process under CleanEnv!
		cmd := exec.CommandContext(ctx, f.ShimBinPath, "mcp-shim", "--socket", req.MCPSocketPath, "--session", string(req.SessionID))
		cmd.Env = req.CleanEnv
		stdin := fmt.Sprintf(
			"{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{}}\n"+
				"{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":%q,\"arguments\":%s}}\n",
			tool, args,
		)
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Sprintf("MCP_SHIM_ERR: %v output=%s", err, string(out))
		}
		return "MCP_SHIM_OUT: " + strings.TrimSpace(string(out))
	}

	if req.MCPSocketPath != "" {
		conn, err := net.Dial("unix", req.MCPSocketPath)
		if err != nil {
			return "UDS_ERR: " + err.Error()
		}
		defer func() { _ = conn.Close() }()
		b, _ := json.Marshal(protocol.MCPProxyRequest{
			SessionID: req.SessionID,
			ToolName:  tool,
			Arguments: json.RawMessage(args),
		})
		_, _ = conn.Write(append(b, '\n'))
		sc := bufio.NewScanner(conn)
		if sc.Scan() {
			return "UDS_RESP: " + sc.Text()
		}
	}
	return "MCP_NO_SOCKET"
}

func (f *FakeAdapter) halfAnswer(ctx context.Context, st *fakeSessionState, sid domain.SessionID) {
	const half = "手册分三章，第二"
	told := make(chan string, 1)
	f.mu.Lock()
	st.told = told
	f.mu.Unlock()
	f.emit(protocol.AdapterEvent{SessionID: sid, Kind: "delta", Text: half, Part: "1"})
	select {
	case <-ctx.Done():
		f.fail(sid, domain.ErrProtocol, "interrupted")
	case words := <-told:
		whole := "手册分四章。" + words
		f.emit(protocol.AdapterEvent{SessionID: sid, Kind: "message", Text: half, GoesOn: true, Unfinished: true})
		f.emit(protocol.AdapterEvent{SessionID: sid, Kind: "delta", Text: whole, Part: "2"})
		f.emit(protocol.AdapterEvent{SessionID: sid, Kind: "message", Text: whole})
		f.emit(protocol.AdapterEvent{SessionID: sid, Kind: "completed"})
	}
}

func (f *FakeAdapter) Steer(_ context.Context, sessionID domain.SessionID, prompt string, files ...protocol.StagedAttachment) error {
	for _, file := range files {
		prompt += "\n[" + file.Name + "]"
	}
	f.mu.Lock()
	var told chan string
	if st := f.sessions[sessionID]; st != nil {
		told, st.told = st.told, nil
	}
	f.mu.Unlock()
	if told != nil {
		told <- prompt
		return nil
	}
	f.emit(protocol.AdapterEvent{
		SessionID: sessionID,
		Kind:      "message",
		Text:      "STEER_APPLIED: " + prompt,
	})
	return nil
}

func (f *FakeAdapter) Interrupt(_ context.Context, sessionID domain.SessionID) error {
	f.mu.Lock()
	st, ok := f.sessions[sessionID]
	f.mu.Unlock()
	if ok && st.interruptCancel != nil {
		st.interruptCancel()
	}
	return nil
}

func (f *FakeAdapter) ResolveApproval(_ context.Context, sessionID domain.SessionID, id domain.ApprovalID, approved bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, ok := f.sessions[sessionID]
	if !ok {
		return fmt.Errorf("fake session %q not found", sessionID)
	}
	if id == "" || id != st.asked {
		return fmt.Errorf("fake session %q is not waiting for approval %q", sessionID, id)
	}
	st.asked = ""
	st.answer <- approved
	return nil
}

func (f *FakeAdapter) Close(_ context.Context) error {
	f.stop()

	return nil
}

// streamExample separates public assistant progress, tool output and the
// canonical reply. The first command stays open long enough to inspect live.
func (f *FakeAdapter) streamExample(ctx context.Context, sid domain.SessionID, reading int) {
	text := func(kind, body string) { f.emit(protocol.AdapterEvent{SessionID: sid, Kind: kind, Text: body}) }
	wait := func(ms int) bool {
		select {
		case <-ctx.Done():
			f.fail(sid, domain.ErrProtocol, "interrupted")
			return false
		case <-time.After(time.Duration(ms) * time.Millisecond):
			return true
		}
	}
	call := func(id, kind, name, out, status string) {
		f.emit(protocol.AdapterEvent{SessionID: sid, Kind: kind, ToolKind: "command", ToolCallID: id, ToolName: "shell", ToolInput: name, ToolTarget: name, ToolOutput: out, ToolStatus: status, Text: out})
	}
	if !wait(350) {
		return
	}
	text("delta", "我先检查")
	if !wait(950) {
		return
	}
	text("delta", "项目目录。")
	if !wait(320) {
		return
	}
	first := domain.NewID("cmd")
	call(first, "tool_started", "git status", "", "running")
	if !wait(420) {
		return
	}
	call(first, "activity", "git status", "正在读取目录", "running")
	if !wait(reading) {
		return
	}
	call(first, "activity", "git status", "，即将完成", "running")
	if !wait(480) {
		return
	}
	call(first, "tool_completed", "git status", "工作区干净", "ok")
	next := domain.NewID("cmd")
	call(next, "tool_started", "git diff", "", "running")
	call(next, "tool_completed", "git diff", "没有差异", "ok")
	if !wait(200) {
		return
	}
	text("delta", "目录已核对。")
	if !wait(100) {
		return
	}
	text("delta", "接下来跑测试。")
	if !wait(270) {
		return
	}
	test := domain.NewID("cmd")
	call(test, "tool_started", "go test ./...", "", "running")
	if !wait(420) {
		return
	}
	call(test, "tool_completed", "go test ./...", "测试通过", "ok")
	text("delta", "检查完成，")
	if !wait(430) {
		return
	}
	text("delta", "可以继续。")
	if !wait(330) {
		return
	}
	text("message", "检查完成，可以继续。")
	text("completed", "")
}

// fakeKnowledge writes the entries that the material asks for: kind, title, text, words
// and the number of the one it replaces.
func fakeKnowledge(p string) string {
	type entry struct {
		Kind  string   `json:"kind"`
		Title string   `json:"title"`
		Text  string   `json:"text"`
		Words []string `json:"words"`
		Over  int      `json:"replaces"`
	}
	if _, said, ok := strings.Cut(p, `"said":`); ok { // the answer before it repeats what was said then
		p = said
	}
	notes := []entry{}
	for _, m := range fakeKnow.FindAllStringSubmatch(p, -1) {
		over, _ := strconv.Atoi(m[5])
		notes = append(notes, entry{m[1], m[2], m[3], strings.Fields(m[4]), over})
	}
	out, _ := json.Marshal(map[string]any{"notes": notes})
	return string(out)
}
