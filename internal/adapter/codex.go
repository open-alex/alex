package adapter

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/version"
)

type codexSession struct {
	run                 *process
	cmd                 *exec.Cmd
	stdin               io.WriteCloser
	wmu                 sync.Mutex
	threadID            string
	turnID              string
	requested           int64 // turn/start that Codex has not picked up yet
	stopping            bool
	resolvedModel       string
	began               codexRights
	pendingReq          map[domain.ApprovalID]json.RawMessage // request ID awaiting decision
	steers              map[int64]chan error                  // added words Codex has not answered yet
	hasTotalUsage       bool
	prevTotalIn         int64
	prevTotalCached     int64
	prevTotalCacheWrite int64
	prevTotalOut        int64
}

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
	c.mu.Lock()
	cs := c.sessions[req.SessionID]
	ready := cs != nil && cs.threadID != "" && !cs.stopping && cs.began.allow(req)
	if ready {
		c.request(cs)
	}
	c.mu.Unlock()

	if ready {
		c.emitStarted(req.SessionID, cs.threadID)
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

	binary, args, err := codexLaunch(c.BinaryPath, runtime.GOOS, req)
	if err != nil {
		return fmt.Errorf("prepare Codex profile: %w", err)
	}
	if req.OneShot {
		args = append(args, "-c", "features.shell_tool=false", "-c", "web_search=\"disabled\"")
	}
	if c.offersAlex(req) {
		argsJSON, _ := json.Marshal([]string{"mcp-shim", "--socket", req.MCPSocketPath, "--session", string(req.SessionID)})
		args = append(args,
			"-c", fmt.Sprintf("mcp_servers.alex.command=%q", c.ShimBinPath),
			"-c", fmt.Sprintf("mcp_servers.alex.args=%s", string(argsJSON)),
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
		pendingReq:    make(map[domain.ApprovalID]json.RawMessage),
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

func (c *CodexAdapter) emitStarted(sid domain.SessionID, thread string) {
	c.emit(protocol.AdapterEvent{SessionID: sid, Kind: "started", CLISessionID: thread, CLIResumeCmd: "codex resume " + thread})
}

// alexInFull puts Alex's tools before the model from the start. Codex otherwise
// keeps them back until the model looks for one by name, and to remind the owner
// in a minute it looks for a timer, finds none and sleeps. A Codex that does not
// know this ignores it here. On its command line it would refuse to start.
var alexInFull = map[string]any{"mcp_servers.alex.omit_tools_from": []string{"deferred"}}

func (c *CodexAdapter) offersAlex(req protocol.AdapterStartRequest) bool {
	return c.ShimBinPath != "" && req.MCPSocketPath != ""
}

func (c *CodexAdapter) openThread(cs *codexSession, req protocol.AdapterStartRequest) error {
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

	permTr := TranslatePermission(domain.HarnessCodex, req.PermissionMode)
	sandbox := permTr.NativeMode
	approvalPolicy := "on-request"
	if permTr.Canonical == domain.PermBypass {
		approvalPolicy = "never"
	}

	if req.ResumeRef != "" {
		resParams := map[string]any{"threadId": req.ResumeRef, "approvalPolicy": approvalPolicy, "sandbox": sandbox}
		if req.Grant != nil {
			delete(resParams, "sandbox")
			resParams["permissions"] = codexProfile(req)
			resParams["approvalPolicy"] = "on-request"
			resParams["approvalsReviewer"] = "user"
			resParams["cwd"] = req.CWD
		}
		if req.PrefixBlock != "" {
			resParams["developerInstructions"] = req.PrefixBlock
		}
		if req.Model != "" && req.Model != "default" {
			resParams["model"] = req.Model
		}
		if c.offersAlex(req) {
			resParams["config"] = alexInFull
		}
		return cs.sendRPC(map[string]any{
			"jsonrpc": "2.0",
			"id":      c.seq.Add(1),
			"method":  "thread/resume",
			"params":  resParams,
		})
	}
	params := map[string]any{
		"cwd":                   req.CWD,
		"sandbox":               sandbox,
		"approvalPolicy":        approvalPolicy,
		"developerInstructions": req.PrefixBlock,
	}
	if req.Grant != nil {
		delete(params, "sandbox")
		params["permissions"] = codexProfile(req)
		params["approvalPolicy"] = "on-request"
		params["approvalsReviewer"] = "user"
	}
	if req.Model != "" && req.Model != "default" {
		params["model"] = req.Model
	}
	if c.offersAlex(req) {
		params["config"] = alexInFull
	}
	return cs.sendRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      c.seq.Add(1),
		"method":  "thread/start",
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
		params["permissions"] = codexProfile(req)
	case mode == domain.PermPlan:
		params["sandboxPolicy"] = map[string]any{"type": "readOnly", "networkAccess": false}
	case mode == domain.PermBypass:
		params["approvalPolicy"], params["sandboxPolicy"] = "never", map[string]any{"type": "dangerFullAccess"}
	case len(req.ScopeRoots) > 0:
		params["sandboxPolicy"] = map[string]any{
			"type":          "workspaceWrite",
			"writableRoots": req.ScopeRoots,
			"networkAccess": req.ChatNetwork,
		}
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

	// Only this goroutine assembles the public text. A new native turn must
	// not inherit an earlier answer when the next turn fails to produce one.
	var lastText strings.Builder
	var terminal, partial, begun, kept bool
	var retries int64 // since the model was last heard; Codex does not number them
	var spoken numbering
	var writeErr error
	var end []protocol.AdapterEvent
	finish := func(events ...protocol.AdapterEvent) {
		if terminal {
			return
		}
		terminal = true
		c.mu.Lock()
		stopping := cs.stopping
		c.mu.Unlock()
		if stopping {
			// Codex ended the turn, but not the background commands it left
			// running. Report the end only once they are gone as well.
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
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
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

		// Handle response to thread/start or thread/resume.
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
						c.mu.Lock()
						cs.threadID = tid
						c.request(cs)
						c.mu.Unlock()
						c.emitStarted(req.SessionID, tid)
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
				if srvName == "alex" {
					_ = cs.sendRPC(map[string]any{"jsonrpc": "2.0", "id": rawID, "result": map[string]any{"action": "accept", "content": map[string]any{}}})
					continue
				}
			}
			aprID := domain.ApprovalID(domain.NewID("apr"))
			idBytes, _ := json.Marshal(rawID)
			c.mu.Lock()
			cs.pendingReq[aprID] = idBytes
			c.mu.Unlock()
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
		if method == "turn/started" || strings.HasPrefix(method, "item/") {
			retries = 0
		}
		switch method {
		case "turn/started":
			lastText.Reset()
			terminal, partial, begun, kept = false, false, true, false
			if turn, ok := params["turn"].(map[string]any); ok {
				c.mu.Lock()
				cs.turnID, _ = turn["id"].(string)
				cs.requested = 0
				c.mu.Unlock()
			}
		case "item/started":
			if item, ok := params["item"].(map[string]any); ok {
				// The owner cut in. Codex leaves what it was saying at that and begins anew.
				if item["type"] == "userMessage" && lastText.Len() > 0 {
					c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "message", Text: lastText.String(), GoesOn: true, Unfinished: partial})
					lastText.Reset()
					partial, kept, spoken.cut = false, true, true
				}
				if ev := codexItemEvent(req.SessionID, item, true); ev != nil {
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
				} else if ev := codexItemEvent(req.SessionID, item, false); ev != nil {
					c.emit(*ev)
				}
			}
		case "thread/tokenUsage/updated":
			if tu, ok := params["tokenUsage"].(map[string]any); ok {
				// Taken up again, a thread first repeats what it had used before.
				if inTok, cached, cw, outTok, emit := computeCodexUsageDelta(cs, tu); emit && begun {
					usedModel := cs.resolvedModel
					if usedModel == "" {
						usedModel = req.Model
					}
					c.emit(protocol.AdapterEvent{
						SessionID:     req.SessionID,
						Kind:          "usage",
						Model:         usedModel,
						InputTokens:   inTok,
						CachedTokens:  cached,
						CacheWrite:    cw,
						OutputTokens:  outTok,
						PrefixReused:  cached > 0,
						ContextTokens: inTok,
						ContextWindow: int64FromAny(tu["modelContextWindow"]),
					})
				}
			}
		case "thread/compacted":
			c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "compacted"})
		case "turn/completed":
			c.mu.Lock()
			cs.turnID = ""
			c.mu.Unlock()
			if terminal {
				continue
			}
			turn, _ := params["turn"].(map[string]any)
			if status, _ := turn["status"].(string); status != "" && status != "completed" {
				detail, _ := turn["error"].(map[string]any)
				msg, _ := detail["message"].(string)
				fail(codexClass(detail, domain.ErrProtocol), strings.TrimSpace("Codex "+status+" "+msg))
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
			finish(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "message", Text: txt},
				protocol.AdapterEvent{SessionID: req.SessionID, Kind: "completed"})
		case "error":
			if retry, _ := params["willRetry"].(bool); retry {
				retries++
				c.emit(retrying(req.SessionID, retries, codexStatus(params["error"])))
				continue
			}
			msgTxt, _ := params["message"].(string)
			detail, _ := params["error"].(map[string]any)
			if msgTxt == "" {
				msgTxt, _ = detail["message"].(string)
			}
			cls := domain.ErrProtocol
			if strings.Contains(strings.ToLower(msgTxt), "rate") || strings.Contains(msgTxt, "429") {
				cls = domain.ErrRateLimit
			}
			fail(codexClass(detail, cls), msgTxt)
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
	if cs == nil || cs.stopping || (cs.threadID != "" && cs.turnID == "" && cs.requested == 0) {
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

func (c *CodexAdapter) ResolveApproval(_ context.Context, sessionID domain.SessionID, approvalID domain.ApprovalID, approved bool) error {
	c.mu.Lock()
	cs, ok := c.sessions[sessionID]
	var rawID json.RawMessage
	if ok {
		rawID = cs.pendingReq[approvalID]
		delete(cs.pendingReq, approvalID)
	}
	c.mu.Unlock()
	if !ok || len(rawID) == 0 {
		return fmt.Errorf("pending codex approval %s not found", approvalID)
	}
	var idVal any
	_ = json.Unmarshal(rawID, &idVal)
	dec := "decline"
	if approved {
		dec = "accept"
	}
	return cs.sendRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      idVal,
		"result":  map[string]any{"decision": dec},
	})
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
		if srv == "alex" {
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
		if args, exists := item["arguments"]; exists {
			b, _ := json.Marshal(args)
			ev.ToolInput = string(b)
		}
		if res, exists := item["result"]; exists {
			b, _ := json.Marshal(res)
			ev.ToolOutput = string(b)
		}
		if errObj, exists := item["error"]; exists && errObj != nil {
			ev.ToolStatus = "error"
			b, _ := json.Marshal(errObj)
			ev.ToolOutput = string(b)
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

func computeCodexUsageDelta(cs *codexSession, tu map[string]any) (inTok, cached, cw, outTok int64, emit bool) {
	total, hasTotal := tu["total"].(map[string]any)
	var totIn, totCached, totCW, totOut int64
	if hasTotal {
		totIn = int64FromAny(total["inputTokens"])
		totCached = int64FromAny(total["cachedInputTokens"])
		totCW = int64FromAny(total["cacheWriteInputTokens"])
		totOut = int64FromAny(total["outputTokens"])
		if cs.hasTotalUsage &&
			totIn == cs.prevTotalIn &&
			totCached == cs.prevTotalCached &&
			totCW == cs.prevTotalCacheWrite &&
			totOut == cs.prevTotalOut {
			return 0, 0, 0, 0, false
		}
	}

	if last, hasLast := tu["last"].(map[string]any); hasLast {
		inTok = int64FromAny(last["inputTokens"])
		cached = int64FromAny(last["cachedInputTokens"])
		cw = int64FromAny(last["cacheWriteInputTokens"])
		outTok = int64FromAny(last["outputTokens"])
	} else if hasTotal {
		if cs.hasTotalUsage && totIn >= cs.prevTotalIn && totOut >= cs.prevTotalOut && totCached >= cs.prevTotalCached && totCW >= cs.prevTotalCacheWrite {
			inTok = totIn - cs.prevTotalIn
			cached = totCached - cs.prevTotalCached
			cw = totCW - cs.prevTotalCacheWrite
			outTok = totOut - cs.prevTotalOut
		} else {
			// Compaction/reset (tot < prev) or first sample: emit snapshot directly.
			inTok = totIn
			cached = totCached
			cw = totCW
			outTok = totOut
		}
	} else {
		return 0, 0, 0, 0, false
	}

	if hasTotal {
		cs.hasTotalUsage = true
		cs.prevTotalIn = totIn
		cs.prevTotalCached = totCached
		cs.prevTotalCacheWrite = totCW
		cs.prevTotalOut = totOut
	}
	if inTok <= 0 && outTok <= 0 && cached <= 0 && cw <= 0 {
		return 0, 0, 0, 0, false
	}
	return inTok, cached, cw, outTok, true
}

// codexClass goes by the code in a TurnError where Codex gives one that says
// what to do next.
func codexClass(report map[string]any, otherwise domain.ErrorClass) domain.ErrorClass {
	if report["codexErrorInfo"] == "modelNotFound" {
		return domain.ErrModel
	}
	return otherwise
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
