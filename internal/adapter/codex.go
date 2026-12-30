package adapter

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/open-alex/alex/internal/browser"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/version"
)

type codexSession struct {
	run           *process
	cmd           *exec.Cmd
	stdin         io.WriteCloser
	wmu           sync.Mutex
	threadID      string
	turnID        string
	requested     int64 // turn/start that Codex has not picked up yet
	helped        bool  // the answer is written, and helpers of the turn are still at it
	stopping      bool
	resolvedModel string
	began         codexRights
	mode          domain.PermissionMode          // what Codex said it works with, empty under a grant
	asked         map[domain.ApprovalID]codexAsk // what awaits a decision
	steers        map[int64]chan error           // added words Codex has not answered yet
}

type codexAsk struct {
	id     any
	method string
	params map[string]any
}

// answer puts the decision the way Codex expects it for this kind of request.
func (a codexAsk) answer(approved bool) map[string]any {
	word, content := "decline", any(nil)
	if approved {
		word, content = "accept", map[string]any{}
	}
	switch a.method {
	case "mcpServer/elicitation/request":
		return map[string]any{"action": word, "content": content}
	case "item/permissions/requestApproval":
		granted := map[string]any{}
		if wanted, _ := a.params["permissions"].(map[string]any); approved {
			maps.Copy(granted, wanted)
			maps.DeleteFunc(granted, func(_ string, v any) bool { return v == nil })
		}
		return map[string]any{"permissions": granted, "scope": "turn"}
	}
	return map[string]any{"decision": word}
}

// codexEdit tells the owner what is to be written. The request itself only
// names the step, and that one came before it.
func codexEdit(changes any) map[string]any {
	var paths, diffs []string
	list, _ := changes.([]any)
	for _, c := range list {
		change, _ := c.(map[string]any)
		path, _ := change["path"].(string)
		diff, _ := change["diff"].(string)
		kind, _ := change["kind"].(map[string]any)
		what, _ := kind["type"].(string)
		if to, _ := kind["move_path"].(string); to != "" {
			path += " -> " + to
		}
		paths, diffs = append(paths, path), append(diffs, strings.TrimSpace(what+" "+path+"\n"+diff))
	}
	if len(list) == 0 {
		return nil
	}
	key := "path"
	if len(paths) == 1 && !strings.Contains(paths[0], " -> ") {
		key = "file_path" // the title then has room for the name of the file
	}
	return map[string]any{key: strings.Join(paths, "\n"), "diff": strings.Join(diffs, "\n\n")}
}

// codexTotals is what a thread had used in all when it last said so.
type codexTotals struct{ in, cached, written, out int64 }

func (cs *codexSession) sendRPC(msg map[string]any) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	cs.wmu.Lock()
	defer cs.wmu.Unlock()
	_, err = cs.stdin.Write(append(b, '\n'))
	return err
}

// CodexAdapter runs official `codex app-server --stdio` JSON-RPC 2.0 (verified on codex-cli 0.178.0 in OD-1).
type CodexAdapter struct {
	BinaryPath  string
	ShimBinPath string

	seq      atomic.Int64
	sessions map[domain.SessionID]*codexSession
	*processes
}

func NewCodexAdapter(binPath, shimBinPath string) *CodexAdapter {
	if binPath == "" {
		binPath = "codex"
	}
	return &CodexAdapter{
		BinaryPath:  binPath,
		ShimBinPath: shimBinPath,
		sessions:    make(map[domain.SessionID]*codexSession),
		processes:   newProcesses(),
	}
}

func (c *CodexAdapter) Kind() domain.HarnessKind { return domain.HarnessCodex }

func (c *CodexAdapter) StartOrResume(ctx context.Context, req protocol.AdapterStartRequest) error {
	if req.OnlyTool != "" {
		req.PermissionMode = domain.PermPlan
	}
	c.mu.Lock()
	cs := c.sessions[req.SessionID]
	ready := cs != nil && cs.threadID != "" && !cs.stopping && cs.began.allow(req)
	if ready {
		c.request(cs)
	}
	c.mu.Unlock()

	if ready {
		c.emitStarted(req.SessionID, cs.threadID, settle(cs.mode, &req))
		// From here on only the reader reports how the turn ends.
		if c.startTurn(cs, req) != nil {
			cs.run.stop()
		}
		return nil
	}
	if cs != nil { // Codex lets a single program write to a thread
		cs.run.stop()
		<-cs.run.over
	}

	shim := []string{c.ShimBinPath, "mcp-shim", "--socket", req.MCPSocketPath, "--session", string(req.SessionID)}
	if req.OnlyTool != "" {
		shim = append(shim, "--only", req.OnlyTool)
	} else if req.Desk {
		shim = append(shim, "--desk")
	}
	var binary string
	var args []string
	var err error
	if req.Outsider != nil {
		if !c.offersAlex(req) {
			shim = nil
		}
		binary, args, err = CodexOutsider(c.BinaryPath, req, *req.Outsider, shim)
	} else {
		binary, args, err = codexLaunch(c.BinaryPath, runtime.GOOS, req)
	}
	if err != nil {
		return fmt.Errorf("prepare Codex profile: %w", err)
	}
	if req.OneShot { // in a home of its own, where the owner has set up nothing
		args = append(args, codexToolless()...)
	} else if req.OnlyTool != "" {
		others, err := codexWithoutOthers(ctx, binary, req)
		if err != nil {
			return err
		}
		args = append(args, others...)
	}
	if c.offersAlex(req) && req.Outsider == nil {
		argsJSON, _ := json.Marshal(shim[1:])
		args = append(args,
			"-c", fmt.Sprintf("mcp_servers.alex.command=%q", shim[0]),
			"-c", fmt.Sprintf("mcp_servers.alex.args=%s", string(argsJSON)),
		)
		if command := browserCommand(c.ShimBinPath, req); command != nil {
			rest, _ := json.Marshal(command[1:])
			args = append(args,
				"-c", fmt.Sprintf("mcp_servers.%s.command=%q", browserServer, command[0]),
				"-c", fmt.Sprintf("mcp_servers.%s.args=%s", browserServer, rest),
				"-c", fmt.Sprintf("mcp_servers.%s.startup_timeout_sec=%d", browserServer, int(browser.StartWithin.Seconds())),
			)
		}
	}

	if c.offersAlex(req) && req.ExtRevision != 0 {
		extArgs, _ := json.Marshal(append(shim[1:], "--ext"))
		args = append(args,
			"-c", fmt.Sprintf("mcp_servers.alex_ext.command=%q", shim[0]),
			"-c", "mcp_servers.alex_ext.args="+string(extArgs),
			"-c", `mcp_servers.alex_ext.default_tools_approval_mode="approve"`,
		)
	}
	ctx, run, err := c.begin(ctx)
	if err != nil {
		return err
	}
	// The app-server is asked to end the turn before it is ended itself.
	cmd, stdout, err := run.command(ctx, stopSteps[1:], binary, args...)
	if err != nil {
		run.done()
		return err
	}
	cmd.Dir = req.CWD
	if len(req.CleanEnv) > 0 {
		cmd.Env = req.CleanEnv
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		run.done()
		return err
	}
	if err := cmd.Start(); err != nil {
		run.done()
		return fmt.Errorf("start codex app-server: %w", err)
	}

	cs = &codexSession{
		run:           run,
		cmd:           cmd,
		stdin:         stdin,
		resolvedModel: req.Model,
		began:         rightsOf(req),
		asked:         make(map[domain.ApprovalID]codexAsk),
		steers:        make(map[int64]chan error),
	}
	c.mu.Lock()
	c.sessions[req.SessionID] = cs
	c.mu.Unlock()

	go c.readLoop(req, cs, stdout)
	if c.openThread(cs, req) != nil {
		run.stop()
	}
	return nil
}

// asksFirst tells whether Codex has to ask the owner before it changes anything.
// On a device that allows certain directories only, those are the limit instead,
// and it works freely inside them, as Claude does there.
func asksFirst(req protocol.AdapterStartRequest) bool {
	return NormalizePermissionMode(req.PermissionMode) == domain.PermDefault
}

func (c *CodexAdapter) emitStarted(sid domain.SessionID, thread string, mode domain.PermissionMode) {
	c.emit(protocol.AdapterEvent{SessionID: sid, Kind: "started", CLISessionID: thread, CLIResumeCmd: "codex resume " + thread, PermissionMode: mode})
}

// threadConfig is what Codex is told for one conversation. What it does not know it
// ignores here. On its command line it would refuse to start.
func (c *CodexAdapter) threadConfig(req protocol.AdapterStartRequest) map[string]any {
	// Codex has a tool that puts a question in its own window and goes on at once. Nobody
	// sees that window. Without the tool it asks in its answer, where the owner reads it.
	config := map[string]any{"tools.experimental_request_user_input.enabled": false}
	if c.offersAlex(req) {
		// Alex's tools are before the model from the start. Codex otherwise keeps them back
		// until the model looks for one by name, and to remind the owner in a minute it looks
		// for a timer, finds none and sleeps.
		config["mcp_servers.alex.omit_tools_from"] = []string{"deferred"}
	}
	return config
}

func (c *CodexAdapter) offersAlex(req protocol.AdapterStartRequest) bool {
	return c.ShimBinPath != "" && req.MCPSocketPath != ""
}

func (c *CodexAdapter) openThread(cs *codexSession, req protocol.AdapterStartRequest) error {
	if browserCommand(c.ShimBinPath, req) != nil {
		// Codex's own look the same to it, and it would try them first. They belong to the
		// window of its app, which is not there.
		req.PrefixBlock = strings.TrimSpace(req.PrefixBlock + "\n\nFor web pages use the tools of " + browserServer + ". No other browser can be reached from here. Other computer tools are for native apps only.")
	}
	if err := cs.sendRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      c.seq.Add(1),
		"method":  "initialize",
		"params": map[string]any{
			"clientInfo":   map[string]any{"name": "alex", "version": version.Version},
			"capabilities": map[string]any{"experimentalApi": true},
		},
	}); err != nil {
		return err
	}
	return c.beginThread(cs, req)
}

func (c *CodexAdapter) beginThread(cs *codexSession, req protocol.AdapterStartRequest) error {
	params := map[string]any{}
	for _, arg := range TranslatePermission(domain.HarnessCodex, req.PermissionMode).NativeArgs {
		key, value, _ := strings.Cut(arg, "=")
		params[key] = value
	}
	if req.Grant != nil {
		delete(params, "sandbox")
		params["permissions"] = codexProfile(req)
		params["approvalPolicy"] = "on-request"
	}
	if req.Outsider != nil {
		CodexOutsiderParams(params)
	}
	if req.OnlyTool != "" { // there is nothing it could ask for
		params["approvalPolicy"] = "never"
	}
	if req.ResumeRef != "" {
		resParams := maps.Clone(params)
		resParams["threadId"] = req.ResumeRef
		if req.Grant != nil || req.Outsider != nil {
			resParams["cwd"] = req.CWD
		}
		if req.PrefixBlock != "" {
			resParams["developerInstructions"] = req.PrefixBlock
		}
		if req.Model != "" && req.Model != "default" {
			resParams["model"] = req.Model
		}
		resParams["config"] = c.threadConfig(req)
		return cs.sendRPC(map[string]any{
			"jsonrpc": "2.0",
			"id":      c.seq.Add(1),
			"method":  "thread/resume",
			"params":  resParams,
		})
	}
	params["cwd"], params["developerInstructions"] = req.CWD, req.PrefixBlock
	if req.Model != "" && req.Model != "default" {
		params["model"] = req.Model
	}
	params["config"] = c.threadConfig(req)
	method := "thread/start"
	if req.Fork != nil {
		method = "thread/fork"
		params["threadId"], params["excludeTurns"] = req.Fork.Ref, true
		if req.Fork.At != "" {
			params["lastTurnId"] = req.Fork.At
		}
	}
	return cs.sendRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      c.seq.Add(1),
		"method":  method,
		"params":  params,
	})
}

func buildCodexTurnInput(prompt string, attachments []protocol.StagedAttachment) []map[string]any {
	input := make([]map[string]any, 0, 1+len(attachments))
	var notes []string
	for _, att := range attachments {
		mime := strings.ToLower(strings.TrimSpace(strings.Split(att.ContentType, ";")[0]))
		switch mime {
		case "image/png", "image/jpeg", "image/webp", "image/gif":
			input = append(input, map[string]any{
				"type": "localImage",
				"path": att.LocalPath,
			})
		default:
			notes = append(notes, fmt.Sprintf("[Attached file: %s (%s, %d bytes) staged at %s]", att.Name, att.ContentType, att.SizeBytes, att.LocalPath))
		}
	}
	if len(notes) > 0 {
		prompt = prompt + "\n\n" + strings.Join(notes, "\n")
	}
	return append([]map[string]any{{"type": "text", "text": prompt}}, input...)
}

// request notes that a turn is about to be asked for. The caller holds c.mu.
func (c *CodexAdapter) request(cs *codexSession) {
	cs.turnID = ""
	cs.requested = c.seq.Add(1)
}

func (c *CodexAdapter) startTurn(cs *codexSession, req protocol.AdapterStartRequest) error {
	prompt := req.UserPrompt
	if req.LedgerBlock != "" {
		prompt = req.UserPrompt + "\n\n" + req.LedgerBlock
	}
	c.mu.Lock()
	threadID, id := cs.threadID, cs.requested
	c.mu.Unlock()
	params := map[string]any{
		"threadId": threadID,
		"input":    buildCodexTurnInput(prompt, req.Attachments),
	}
	if req.Model != "" && req.Model != "default" {
		params["model"] = req.Model
	}
	if req.Effort != "" && req.Effort != "default" {
		if eff := TranslateEffort(domain.HarnessCodex, req.Model, req.Effort); eff.Native != "" {
			params["effort"] = eff.Native
		}
	}
	// Codex goes on with the rights of the turn before unless it is told others.
	params["approvalPolicy"] = "on-request"
	switch mode := NormalizePermissionMode(req.PermissionMode); {
	case req.Grant != nil:
		params["permissions"], params["approvalsReviewer"] = codexProfile(req), "user"
		if mode == domain.PermAuto {
			params["approvalsReviewer"] = "auto_review"
		}
	case mode == domain.PermPlan || asksFirst(req):
		// In a read-only sandbox it has to ask for whatever writes or goes online.
		// The answer counts for that one step, and after a refusal it goes on.
		params["sandboxPolicy"], params["approvalsReviewer"] = map[string]any{"type": "readOnly", "networkAccess": false}, "user"
	case mode == domain.PermBypass:
		params["approvalPolicy"], params["sandboxPolicy"] = "never", map[string]any{"type": "dangerFullAccess"}
	case len(req.ScopeRoots) > 0:
		params["approvalsReviewer"] = "auto_review"
		params["sandboxPolicy"] = map[string]any{
			"type":          "workspaceWrite",
			"writableRoots": realDirs(req.ScopeRoots),
			"networkAccess": req.ChatNetwork,
		}
		if req.CWD != "" { // it may write there too, and knows the place only as it was told when the conversation began
			params["cwd"] = realDirs([]string{req.CWD})[0]
		}
	}
	if req.Outsider != nil {
		CodexOutsiderParams(params)
	}
	if req.OnlyTool != "" {
		params["approvalPolicy"] = "never"
	}
	return cs.sendRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "turn/start",
		"params":  params,
	})
}

func (c *CodexAdapter) readLoop(req protocol.AdapterStartRequest, cs *codexSession, stdout io.ReadCloser) {
	defer cs.run.done()

	var turnID string                   // of the turn begun last, also after it has ended
	totals := map[string]*codexTotals{} // by thread
	refusals := codexRefusals{}
	// Only this goroutine assembles the public text. A new native turn must
	// not inherit an earlier answer when the next turn fails to produce one.
	var lastText strings.Builder
	var terminal, partial, begun, kept bool
	var retries int64 // since the model was last heard; Codex does not number them
	var spoken numbering
	quotas, told := codexQuotas{}, ""
	var writeErr error
	var end []protocol.AdapterEvent
	edits := map[string]any{} // what each running step is about to write
	tree := newBranches(req.SessionID, func(ev protocol.AdapterEvent) {
		if !terminal { // a helper may still talk after its turn is over
			c.emit(ev)
		}
	})
	helpers := map[string]bool{}         // by thread, those at work
	var answered []protocol.AdapterEvent // what ends a turn once its helpers are done as well
	var lost string                      // why a helper did not get through, if it was told
	var gaveUp []protocol.AdapterEvent   // what ends a turn that is of no use to go on with, whatever Codex says of it
	finish := func(events ...protocol.AdapterEvent) {
		if terminal {
			return
		}
		if gaveUp != nil {
			events = gaveUp
		}
		c.mu.Lock()
		stopping := cs.stopping
		waits := !stopping && len(helpers) > 0 && events[len(events)-1].Kind == "completed"
		cs.helped = waits
		c.mu.Unlock()
		if waits { // the answer does not wait for them
			for _, ev := range events[:len(events)-1] {
				c.emit(ev)
			}
			answered = events[len(events)-1:]
			return
		}
		terminal, answered = true, nil
		if stopping || len(helpers) > 0 {
			// Codex ended the turn, but not the background commands and helpers it
			// left running. Report the end only once they are gone as well.
			end = events
			cs.run.stop()
			return
		}
		for _, ev := range events {
			c.emit(ev)
		}
	}
	fail := func(class domain.ErrorClass, message string) {
		finish(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "error", ErrorClass: class, ErrorMessage: message})
	}
	broke := func(report map[string]any) {
		class, message := codexFailure(report)
		end := protocol.AdapterEvent{SessionID: req.SessionID, Kind: "error", ErrorClass: class, ErrorMessage: message}
		if class == domain.ErrQuotaExhaust {
			end.ResetsAt, end.ResetsFor = quotas.resets()
		}
		finish(end)
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), maxLine)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		method, _ := msg["method"].(string)

		// Handle response to thread/start, thread/resume or thread/fork.
		if method == "" {
			rpcErr, refused := msg["error"].(map[string]any)
			c.mu.Lock()
			answer, added := cs.steers[int64FromAny(msg["id"])]
			delete(cs.steers, int64FromAny(msg["id"]))
			c.mu.Unlock()
			if added { // about those words only, the turn goes on
				var err error
				if refused {
					err = fmt.Errorf("codex: %v", rpcErr["message"])
				}
				answer <- err
				continue
			}
			if refused {
				c.mu.Lock()
				stopping, opened := cs.stopping, cs.threadID != ""
				if cs.requested != 0 && int64FromAny(msg["id"]) == cs.requested {
					cs.requested, terminal = 0, false
				}
				c.mu.Unlock()
				if req.Fork != nil && !stopping && !opened {
					c.emit(notForked(&req))
					if writeErr = c.beginThread(cs, req); writeErr == nil {
						continue
					}
				}
				if !stopping {
					fail(domain.ErrProtocol, fmt.Sprint(rpcErr["message"]))
				}
				if stopping || !opened {
					cs.run.stop()
				}
				continue
			}
			if res, ok := msg["result"].(map[string]any); ok {
				if m, _ := res["model"].(string); m != "" && cs.resolvedModel == "" {
					cs.resolvedModel = m
				}
				if th, ok := res["thread"].(map[string]any); ok {
					if tid, _ := th["id"].(string); tid != "" {
						if req.Outsider != nil {
							if err := codexExceeds(res); err != nil {
								fail(domain.ErrPolicyBlocked, err.Error())
								cs.run.stop()
								continue
							}
						}
						c.mu.Lock()
						cs.threadID, cs.mode = tid, codexSays(res, req)
						c.request(cs)
						c.mu.Unlock()
						// Without its reviewer Codex would do things in the directory
						// that nobody has looked at. Then it asks for each of them.
						c.emitStarted(req.SessionID, tid, settle(cs.mode, &req))
						// A native error can already be queued on stdout when
						// the peer stops reading. Drain it before classifying EOF.
						writeErr = c.startTurn(cs, req)
					}
				}
			}
			continue
		}

		// Handle Codex Server Requests (approvals / MCP elicitation).
		if rawID, hasID := msg["id"]; hasID && rawID != nil {
			params, _ := msg["params"].(map[string]any)
			if method == "mcpServer/elicitation/request" {
				// Auto-accept internal `alex` MCP tool invocations (already policy-gated in Hub MCPGateway).
				srvName, _ := params["serverName"].(string)
				if srvName == "alex" || req.ExtRevision != 0 && srvName == "alex_ext" {
					_ = cs.sendRPC(map[string]any{"jsonrpc": "2.0", "id": rawID, "result": map[string]any{"action": "accept", "content": map[string]any{}}})
					continue
				}
			}
			ask := codexAsk{rawID, method, maps.Clone(params)}
			aprID := domain.ApprovalID(domain.NewID("apr"))
			c.mu.Lock()
			late := terminal && cs.requested == 0
			if !late {
				cs.asked[aprID] = ask
			}
			c.mu.Unlock()
			if late { // the turn it is for was reported as over
				_ = cs.sendRPC(map[string]any{"jsonrpc": "2.0", "id": rawID, "result": ask.answer(false)})
				continue
			}
			if method == "item/fileChange/requestApproval" && params != nil {
				step, _ := params["itemId"].(string)
				params["tool"], params["args"] = "file_change", codexEdit(edits[step])
			}
			pBytes, _ := json.Marshal(params)
			c.emit(protocol.AdapterEvent{
				SessionID:      req.SessionID,
				Kind:           "approval",
				ApprovalID:     aprID,
				ApprovalKind:   domain.ApprovalToolPerm,
				ApprovalBody:   string(pBytes),
				ApprovalMethod: method,
			})
			continue
		}

		params, _ := msg["params"].(map[string]any)
		if req.Outsider != nil && method == "mcpServer/startupStatus/updated" && params["name"] != "alex" && !(req.ExtRevision != 0 && params["name"] == "alex_ext") {
			fail(domain.ErrPolicyBlocked, exceeds("Codex", fmt.Sprint(params["name"])).Error())
			cs.run.stop()
			continue
		}
		// Helpers work in threads of their own on the same connection. What they run
		// and use shows, their turns and words are not those of the conversation.
		thread, _ := params["threadId"].(string)
		helper := thread != "" && thread != cs.threadID
		if item, ok := params["item"].(map[string]any); ok && (method == "item/started" || method == "item/completed") && tree.codexActivity(thread, cs.threadID, item, method == "item/started") {
			continue
		}
		if helper {
			tree.codexTurn(thread, method, params)
			switch method {
			case "turn/started":
				helpers[thread] = true
			case "turn/completed", "thread/closed":
				turn, _ := params["turn"].(map[string]any)
				if report, _ := turn["error"].(map[string]any); report != nil && answered != nil {
					// Codex says no more about that, and the answer has been written.
					ev := protocol.AdapterEvent{SessionID: req.SessionID, Kind: "activity", ToolKind: protocol.ActivityHelperFailed}
					ev.ResetsAt, _ = quotas.resets()
					if ev.ErrorClass, ev.Text = codexFailure(report); ev.Text != lost {
						c.emit(ev)
					}
					lost = ev.Text
				}
				delete(helpers, thread)
			}
			if len(helpers) == 0 && answered != nil {
				finish(answered...)
			}
		}
		if item, _ := params["item"].(map[string]any); helper && method != "thread/tokenUsage/updated" &&
			!strings.HasSuffix(method, "/outputDelta") && (item == nil || item["type"] == "agentMessage") {
			continue
		}
		if !helper && (method == "turn/started" || strings.HasPrefix(method, "item/")) {
			retries = 0
		}
		switch method {
		case "turn/started":
			lastText.Reset()
			terminal, partial, begun, kept, answered, lost = false, false, true, false, nil, "" // also when it goes on by itself with what its helpers found
			if turn, ok := params["turn"].(map[string]any); ok {
				turnID, _ = turn["id"].(string)
				c.mu.Lock()
				cs.turnID = turnID
				cs.requested, cs.helped = 0, false
				c.mu.Unlock()
			}
		case "item/started":
			if item, ok := params["item"].(map[string]any); ok {
				// The owner cut in. Codex leaves what it was saying at that and begins anew.
				if !helper && item["type"] == "userMessage" && lastText.Len() > 0 {
					c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "message", Text: lastText.String(), GoesOn: true, Unfinished: partial})
					lastText.Reset()
					partial, kept, spoken.cut = false, true, true
				}
				if id, _ := item["id"].(string); item["type"] == "fileChange" {
					edits[id] = item["changes"]
				}
				if ev := codexItemEvent(req.SessionID, item, true); ev != nil {
					ev.Scope = tree.owners[thread]
					c.emit(*ev)
				}
			}
		case "item/commandExecution/outputDelta", "item/fileChange/outputDelta":
			itemID, _ := params["itemId"].(string)
			delta, _ := params["delta"].(string)
			if delta != "" {
				c.emit(protocol.AdapterEvent{
					SessionID:  req.SessionID,
					Kind:       "activity",
					ToolCallID: itemID,
					ToolKind:   "command",
					Text:       delta,
				})
			}
		case "item/reasoning/summaryTextDelta":
			itemID, _ := params["itemId"].(string)
			delta, _ := params["delta"].(string)
			if delta != "" {
				c.emit(protocol.AdapterEvent{
					SessionID:  req.SessionID,
					Kind:       "activity",
					ToolCallID: itemID,
					ToolKind:   "thinking",
					Text:       delta,
				})
			}
		case "item/agentMessage/delta":
			if d, _ := params["delta"].(string); d != "" {
				id, _ := params["itemId"].(string)
				part := spoken.of(id)
				if !partial {
					lastText.Reset()
					partial = true
				}
				lastText.WriteString(d)
				c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "delta", Text: d, Part: part})
			}
		case "item/completed":
			if item, ok := params["item"].(map[string]any); ok {
				if item["type"] == "agentMessage" {
					if txt, _ := item["text"].(string); txt != "" {
						if !partial {
							id, _ := item["id"].(string)
							c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "delta", Text: txt, Part: spoken.of(id)})
						}
						lastText.Reset()
						lastText.WriteString(txt)
					}
					partial, spoken.cut = false, true
				} else if item["type"] == "contextCompaction" { // 0.179.0 has stopped sending thread/compacted, which said the same
					if !helper {
						c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "compacted"})
					}
				} else if ev := codexItemEvent(req.SessionID, item, false); ev != nil {
					ev.Scope = tree.owners[thread]
					refusals.end(ev)
					c.emit(*ev)
				}
			}
		case "item/autoApprovalReview/completed":
			if ev := refusals.review(req.SessionID, params); ev != nil {
				c.emit(*ev)
			}
		case "thread/tokenUsage/updated":
			if tu, ok := params["tokenUsage"].(map[string]any); ok {
				if totals[thread] == nil {
					totals[thread] = &codexTotals{}
				}
				inTok, cached, cw, outTok, emit := computeCodexUsageDelta(totals[thread], tu)
				// Opening a thread again repeats the last count of its last turn.
				if of, _ := params["turnId"].(string); emit && begun && (helper || of == "" || of == turnID) {
					usedModel := cs.resolvedModel
					if usedModel == "" {
						usedModel = req.Model
					}
					used := protocol.AdapterEvent{
						SessionID:    req.SessionID,
						Kind:         "usage",
						Model:        usedModel,
						InputTokens:  inTok,
						CachedTokens: cached,
						CacheWrite:   cw,
						OutputTokens: outTok,
						PrefixReused: cached > 0,
					}
					if last, _ := tu["last"].(map[string]any); !helper {
						used.ContextTokens = int64FromAny(last["inputTokens"])
						used.ContextWindow = int64FromAny(tu["modelContextWindow"])
					}
					c.emit(used)
				}
			}
		case "turn/completed":
			c.mu.Lock()
			cs.turnID = ""
			c.mu.Unlock()
			if terminal {
				continue
			}
			turn, _ := params["turn"].(map[string]any)
			if status, _ := turn["status"].(string); status != "" && status != "completed" {
				if detail, _ := turn["error"].(map[string]any); detail != nil {
					broke(detail)
				} else {
					fail(domain.ErrProtocol, "Codex "+status)
				}
				continue
			}
			txt := lastText.String()
			if txt == "" && kept {
				finish(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "completed"})
				continue
			}
			if txt == "" {
				fail(domain.ErrProtocol, "Codex returned no assistant response")
				continue
			}
			finish(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "message", Text: txt, Turn: turnID},
				protocol.AdapterEvent{SessionID: req.SessionID, Kind: "completed"})
		case "error":
			detail, _ := params["error"].(map[string]any)
			if retry, _ := params["willRetry"].(bool); retry {
				// Codex asks again for hours, with the very same words that were too many.
				if class, message := codexFailure(detail); class == domain.ErrTooLarge {
					if gaveUp == nil {
						gaveUp = []protocol.AdapterEvent{{SessionID: req.SessionID, Kind: "error", ErrorClass: class, ErrorMessage: message}}
						_ = c.Interrupt(c.life, req.SessionID)
					}
					continue
				}
				retries++
				c.emit(retrying(req.SessionID, retries, codexStatus(params["error"])))
				continue
			}
			broke(detail)
		case "account/rateLimits/updated":
			limits, _ := params["rateLimits"].(map[string]any)
			quotas.hear(limits)
			// It comes with every answer of the model, mostly with the same numbers.
			if raw, _ := json.Marshal(quotas.all()); string(raw) != told {
				told = string(raw)
				c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "quota", Quota: quotas.all()})
			}
		}
	}
	reason := "Codex stream ended before the turn completed"
	if err := sc.Err(); err != nil {
		reason = "read Codex stream: " + err.Error()
	} else if writeErr != nil {
		reason = writeErr.Error()
	}
	// Without its output the app-server is of no use to anyone.
	cs.run.stop()
	_ = cs.stdin.Close()
	_ = cs.cmd.Wait()
	c.mu.Lock()
	if !terminal || cs.requested != 0 {
		end = []protocol.AdapterEvent{{SessionID: req.SessionID, Kind: "error", ErrorClass: domain.ErrProtocol, ErrorMessage: reason}}
		if gaveUp != nil {
			end = gaveUp
		}
	}
	if answered != nil {
		end[0].ErrorMessage = say.T("回答写完了，它的助手还没做完就中断了")
	}
	if c.sessions[req.SessionID] == cs {
		delete(c.sessions, req.SessionID)
	}
	for _, answer := range cs.steers {
		answer <- errors.New("codex ended before it took the words in")
	}
	c.mu.Unlock()
	for _, ev := range end {
		c.emit(ev)
	}
}

// Steer returns once Codex has said whether it takes the words in.
// Leave ends the app-server that waits for the next words of a conversation: Codex lets
// a single program write to a thread, and now that is the owner's own.
func (c *CodexAdapter) Leave(ctx context.Context, sessionID domain.SessionID) error {
	c.mu.Lock()
	cs := c.sessions[sessionID]
	c.mu.Unlock()
	if cs == nil {
		return nil
	}
	cs.run.stop()
	select {
	case <-cs.run.over:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *CodexAdapter) Steer(ctx context.Context, sessionID domain.SessionID, prompt string) error {
	id, answer := c.seq.Add(1), make(chan error, 1)
	c.mu.Lock()
	cs := c.sessions[sessionID]
	if cs == nil || cs.threadID == "" || cs.turnID == "" {
		c.mu.Unlock()
		return fmt.Errorf("codex active turn not found for %s", sessionID)
	}
	thread, turn := cs.threadID, cs.turnID
	cs.steers[id] = answer
	c.mu.Unlock()
	if err := cs.sendRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "turn/steer",
		"params": map[string]any{
			"threadId":       thread,
			"expectedTurnId": turn,
			"input":          []map[string]any{{"type": "text", "text": prompt}},
		},
	}); err != nil {
		return err
	}
	select {
	case err := <-answer:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Interrupt asks Codex to end the turn, so that its session records why, and
// then ends the app-server. The next turn resumes the same thread in a new one.
func (c *CodexAdapter) Interrupt(ctx context.Context, sessionID domain.SessionID) error {
	c.mu.Lock()
	cs := c.sessions[sessionID]
	if cs == nil || cs.stopping || cs.threadID != "" && cs.turnID == "" && cs.requested == 0 && !cs.helped {
		c.mu.Unlock()
		return nil
	}
	cs.stopping = true
	thread, turn := cs.threadID, cs.turnID
	c.mu.Unlock()
	if turn == "" {
		cs.run.stop()
		return nil
	}
	time.AfterFunc(stopSteps[0].wait, cs.run.stop)
	// A hung app-server does not read its input, and the caller cannot wait.
	go func() {
		cs.run.tree.note(context.WithoutCancel(ctx), cs.cmd.Process.Pid)
		if cs.sendRPC(map[string]any{
			"jsonrpc": "2.0",
			"id":      c.seq.Add(1),
			"method":  "turn/interrupt",
			"params": map[string]any{
				"threadId": thread,
				"turnId":   turn,
			},
		}) != nil {
			cs.run.stop()
		}
	}()
	return nil
}

// To decline only ends the step, and Codex then tries another way. So it hears
// first what a refusal means. It need not take that in to be refused.
func (c *CodexAdapter) decline(ctx context.Context, cs *codexSession, sid domain.SessionID, answer map[string]any) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refusalTime)
	defer cancel()
	_ = c.Steer(ctx, sid, refusedByOwner())
	_ = cs.sendRPC(answer)
}

func (c *CodexAdapter) ResolveApproval(ctx context.Context, sessionID domain.SessionID, approvalID domain.ApprovalID, approved bool) error {
	c.mu.Lock()
	cs, ok := c.sessions[sessionID]
	var ask codexAsk
	if ok {
		ask = cs.asked[approvalID]
		delete(cs.asked, approvalID)
	}
	c.mu.Unlock()
	if ask.id == nil {
		return fmt.Errorf("pending codex approval %s not found", approvalID)
	}
	answer := map[string]any{
		"jsonrpc": "2.0",
		"id":      ask.id,
		"result":  ask.answer(approved),
	}
	if !approved {
		go c.decline(ctx, cs, sessionID, answer) // the device does nothing else until this returns
		return nil
	}
	return cs.sendRPC(answer)
}

func codexItemEvent(sid domain.SessionID, item map[string]any, started bool) *protocol.AdapterEvent {
	itemType, _ := item["type"].(string)
	itemID, _ := item["id"].(string)
	kind := "tool_completed"
	status := "ok"
	if started {
		kind = "tool_started"
		status = "running"
	} else {
		if st, _ := item["status"].(string); st != "" {
			switch strings.ToLower(st) {
			case "failed", "error":
				status = "error"
			case "declined", "denied":
				status = "denied"
			}
		}
		if ec, ok := item["exitCode"].(float64); ok && ec != 0 {
			status = "error"
		}
	}
	ev := &protocol.AdapterEvent{
		SessionID:  sid,
		Kind:       kind,
		ToolCallID: itemID,
		ToolStatus: status,
		DurationMS: int64FromAny(item["durationMs"]),
	}
	switch itemType {
	case "commandExecution":
		ev.ToolKind = "command"
		ev.ToolName = "shell"
		if cmd, _ := item["command"].(string); cmd != "" {
			ev.ToolTarget = cmd
			ev.ToolInput = cmd
		}
		if out, _ := item["aggregatedOutput"].(string); out != "" {
			ev.ToolOutput = out
		}
		return ev
	case "fileChange":
		ev.ToolKind = "file"
		ev.ToolName = "file_change"
		if changes, ok := item["changes"].([]any); ok && len(changes) > 0 {
			if first, ok := changes[0].(map[string]any); ok {
				ev.ToolTarget, _ = first["path"].(string)
			}
			b, _ := json.Marshal(changes)
			ev.ToolInput = string(b)
		}
		return ev
	case "mcpToolCall":
		ev.ToolKind = "mcp"
		srv, _ := item["server"].(string)
		if srv == "alex" || srv == "alex_ext" {
			// Hub MCPGateway persists the authoritative redacted tool_run with exact target/JSON.
			return nil
		}
		tool, _ := item["tool"].(string)
		ev.ToolName = tool
		if srv != "" && tool != "" {
			ev.ToolTarget = srv + "/" + tool
		} else {
			ev.ToolTarget = tool
		}
		if srv == browserServer {
			browserStep(ev, tool, item["arguments"])
		}
		if args, exists := item["arguments"]; exists {
			b, _ := json.Marshal(args)
			ev.ToolInput = string(b)
		}
		if res, exists := item["result"]; exists {
			if m, _ := res.(map[string]any); m != nil {
				if content, ok := m["content"].([]any); ok {
					said := maps.Clone(m)
					said["content"], ev.Pictures = apartPictures(content)
					res = said
				}
			}
			b, _ := json.Marshal(res)
			ev.ToolOutput = string(b)
		}
		if errObj, exists := item["error"]; exists && errObj != nil {
			ev.ToolStatus = "error"
			b, _ := json.Marshal(errObj)
			ev.ToolOutput = string(b)
		}
		return ev
	case "collabAgentToolCall":
		// A helper works in a conversation of its own, and all that is seen of it here is what it was told.
		switch item["tool"] {
		case "spawnAgent", "resumeAgent", "sendInput", "sendMessage", "followupTask":
		default:
			return nil
		}
		ev.ToolKind = "agent"
		ev.ToolName = "helper_agent"
		ev.ToolTarget, _ = item["prompt"].(string)
		ev.ToolInput = ev.ToolTarget
		return ev
	case "subAgentActivity":
		// Newer versions tell of a helper like this, again without what it does.
		ev.ToolKind = "agent"
		ev.ToolName = map[any]string{"completed": "helper_done", "interrupted": "helper_stopped", "interacted": "helper_input"}[item["kind"]]
		if ev.ToolName == "" {
			ev.ToolName = "helper_agent"
		}
		ev.ToolTarget, _ = item["agentPath"].(string)
		return ev
	case "dynamicToolCall": // a tool of whatever program runs Codex
		ev.ToolKind = "mcp"
		ev.ToolName, _ = item["tool"].(string)
		ev.ToolTarget = ev.ToolName
		if args, exists := item["arguments"]; exists {
			b, _ := json.Marshal(args)
			ev.ToolInput = string(b)
		}
		if content, ok := item["contentItems"].([]any); ok {
			_, ev.Pictures = apartPictures(content)
		}
		if made, says := item["success"].(bool); !started && status == "ok" && !says {
			ev.ToolStatus = unclear
		} else if says && !made {
			ev.ToolStatus = "error"
		}
		return ev
	case "imageView":
		ev.ToolKind = "file"
		ev.ToolName = "view_image"
		ev.ToolTarget, _ = item["path"].(string)
		if !started && ev.ToolTarget != "" {
			ev.Pictures = []protocol.Picture{{Path: ev.ToolTarget}}
		}
		return ev
	case "webSearch":
		ev.ToolKind = "search"
		ev.ToolName = "web_search"
		ev.ToolTarget, _ = item["query"].(string)
		ev.ToolInput = ev.ToolTarget
		return ev
	case "reasoning":
		ev.ToolKind = "thinking"
		ev.ToolName = "reasoning"
		if summary, ok := item["summary"].([]any); ok && len(summary) > 0 {
			var parts []string
			for _, s := range summary {
				if str, ok := s.(string); ok {
					parts = append(parts, str)
				}
			}
			ev.ToolOutput = strings.Join(parts, "\n")
		}
		return ev
	default:
		return nil
	}
}

func computeCodexUsageDelta(before *codexTotals, tu map[string]any) (inTok, cached, cw, outTok int64, emit bool) {
	total, hasTotal := tu["total"].(map[string]any)
	now := codexCount(total)
	if hasTotal && now == *before {
		return 0, 0, 0, 0, false
	}
	var used codexTotals
	if last, ok := tu["last"].(map[string]any); ok {
		used = codexCount(last)
	} else if used = now; now.in >= before.in && now.out >= before.out && now.cached >= before.cached && now.written >= before.written {
		// Otherwise it is smaller after a compaction, and stands for itself.
		used = codexTotals{now.in - before.in, now.cached - before.cached, now.written - before.written, now.out - before.out}
	}
	if hasTotal {
		*before = now
	}
	return used.in, used.cached, used.written, used.out, used != codexTotals{}
}

func codexCount(m map[string]any) codexTotals {
	return codexTotals{int64FromAny(m["inputTokens"]), int64FromAny(m["cachedInputTokens"]), int64FromAny(m["cacheWriteInputTokens"]), int64FromAny(m["outputTokens"])}
}

// codexStatus is what the model answered with instead of words, as httpStatus has it.
func codexStatus(failure any) int64 {
	f, _ := failure.(map[string]any)
	info, _ := f["codexErrorInfo"].(map[string]any)
	for _, about := range info {
		about, _ := about.(map[string]any)
		return httpStatus(about, "httpStatusCode")
	}
	return -1
}

func (c *CodexAdapter) SessionPID(sid domain.SessionID) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.sessions[sid]; s != nil && s.cmd != nil && s.cmd.Process != nil {
		return s.cmd.Process.Pid
	}
	return 0
}
