package adapter

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// The Hub records these calls without leaking arguments into adapter events.
func viaHub(name string) bool {
	return strings.HasPrefix(name, "mcp__alex__") || strings.HasPrefix(name, "mcp__alex_ext__")
}

// ClaudeAdapter runs the official `claude` binary in structured stream-json mode
// (verified on Claude Code 2.1.346 in OD-1).
type ClaudeAdapter struct {
	BinaryPath  string
	ShimBinPath string
	*turns
	asked   map[domain.ApprovalID]*question // guarded by turns.mu
	refused map[string]bool                 // too, steps that got no yes, until Claude reports them
	instead map[domain.SessionID]*instead   // too
}

func NewClaudeAdapter(binPath, shimBinPath string) *ClaudeAdapter {
	if binPath == "" {
		binPath = "claude"
	}
	return &ClaudeAdapter{
		BinaryPath:  binPath,
		ShimBinPath: shimBinPath,
		turns:       newTurns(),
		asked:       make(map[domain.ApprovalID]*question),
		refused:     make(map[string]bool),
		instead:     make(map[domain.SessionID]*instead),
	}
}

func (c *ClaudeAdapter) Kind() domain.HarnessKind { return domain.HarnessCC }

func (c *ClaudeAdapter) StartOrResume(ctx context.Context, req protocol.AdapterStartRequest) error {
	return c.start(ctx, req.SessionID, func(ctx context.Context, r *process) { c.execTurn(ctx, r, req, claudeAgain{}) })
}

// askingFromHere is what Claude hears when it goes on asking.
const askingFromHere = "[Alex] 上面没能检查的那几步没有执行，因为自动审查没有响应，不是用户拒绝。从现在起，需要同意的步骤会逐条问用户。接着做刚才的事，不用跟用户解释这一段。"

// claudeAgain is what a turn that is started a second time takes over.
type claudeAgain struct {
	why    string    // it works in another tier than it was asked for
	spoken numbering // what it says goes on from there
}

// Both the turn and any login renewal use the model the Hub cleared for it.
func withClaudeModel(args []string, model string) []string {
	if model == "" || model == "default" {
		return args
	}
	return append(args, "--model", model)
}

// cacheTTL says how long what the main conversation has read stays cached, from Claude
// Code 2.1.242 on. Helpers and compaction keep the default.
const cacheTTL = "CLAUDE_CODE_PROMPT_CACHE_TTL"

// claudeEnv keeps the cache of a conversation for an hour. Signed in with a key Claude
// Code keeps it for five minutes, and after a long command or a wait for the owner the
// whole conversation is written again. Nothing goes on from a single question, and
// writing for an hour costs more, so there it stays as it is, as it does where the owner
// has chosen himself.
func claudeEnv(req protocol.AdapterStartRequest) []string {
	env := slices.Clone(req.CleanEnv)
	if len(env) == 0 {
		env = os.Environ()
	}
	if req.OneShot || slices.ContainsFunc(env, func(pair string) bool { return strings.HasPrefix(pair, cacheTTL+"=") }) {
		return env
	}
	return append(env, cacheTTL+"=1h")
}

func (c *ClaudeAdapter) execTurn(ctx context.Context, r *process, req protocol.AdapterStartRequest, from claudeAgain) {
	if req.OnlyTool != "" {
		req.PermissionMode = domain.PermPlan
	}
	args := []string{
		"-p",
		"--output-format=stream-json",
		"--verbose",
		"--include-partial-messages",
	}
	apart := req.Grant != nil || req.OnlyTool != "" || req.Outsider != nil
	shim := []string{c.ShimBinPath, "mcp-shim", "--socket", req.MCPSocketPath, "--session", string(req.SessionID)}
	if req.OnlyTool != "" {
		shim = append(shim, "--only", req.OnlyTool)
	} else if req.Desk {
		shim = append(shim, "--desk")
	}
	hasShim := c.ShimBinPath != "" && req.MCPSocketPath != ""
	if req.Outsider != nil {
		if !hasShim {
			shim = nil
		}
		limits, cleanup, err := ClaudeOutsider(req, *req.Outsider, shim)
		if err != nil {
			c.emitError(req.SessionID, domain.ErrNotRun, "cannot stage the limits of Claude")
			return
		}
		defer cleanup()
		args = append(args, limits...)
	} else if apart {
		managed, cleanup, err := claudeWorkspaceContext(req)
		if err != nil {
			c.emitError(req.SessionID, domain.ErrNotRun, "cannot stage Claude workspace context")
			return
		}
		defer cleanup()
		args = append(args, managed...)
		if req.CleanEnv, err = claudeSignedIn(req); err != nil {
			c.emitError(req.SessionID, domain.ErrNotRun, "cannot stage Claude workspace context")
			return
		}
	} else {
		args = append(args, "--system-prompt-snapshot=on")
		if req.PrefixBlock != "" {
			args = append(args, "--append-system-prompt", req.PrefixBlock)
		}
	}
	if req.OneShot {
		args = append(args, "--no-session-persistence")
	}
	args = withClaudeModel(args, req.Model)
	if eff := TranslateEffort(domain.HarnessCC, req.Model, req.Effort); eff.Native != "" {
		args = append(args, "--effort", eff.Native)
	}
	if req.ResumeRef != "" {
		args = append(args, "--resume", req.ResumeRef)
	} else if req.Fork != nil {
		args = append(args, "--resume", req.Fork.Ref, "--fork-session")
		if req.Fork.At != "" {
			args = append(args, "--resume-session-at", req.Fork.At)
		}
	}
	if req.Outsider == nil {
		args = append(args, claudePermissionArgs(req)...)
	}
	addedDirs := make(map[string]bool)
	addDir := func(dir string) {
		if dir != "" && dir != req.CWD && !addedDirs[dir] {
			addedDirs[dir] = true
			args = append(args, "--add-dir", dir)
		}
	}
	for _, root := range req.ScopeRoots {
		addDir(root)
	}
	for _, att := range req.Attachments {
		if att.LocalPath != "" {
			addDir(filepath.Dir(att.LocalPath))
		}
	}

	if hasShim && req.Outsider == nil {
		servers := map[string]any{"alex": map[string]any{"command": shim[0], "args": shim[1:]}}
		allowed := "mcp__alex__*"
		if req.ExtRevision != 0 {
			servers["alex_ext"] = map[string]any{"command": shim[0], "args": append(slices.Clone(shim[1:]), "--ext")}
			allowed += ",mcp__alex_ext__*"
		}
		if command := browserCommand(c.ShimBinPath, req); command != nil {
			servers[browserServer] = map[string]any{"command": command[0], "args": command[1:]}
		}
		asks := claudeAsks(req)
		if asks {
			servers[protocol.OwnerServer] = map[string]any{
				"command": shim[0], "args": append(slices.Clone(shim[1:]), "--ask"), "timeout": askTimeout.Milliseconds(),
			}
		}
		if b, err := json.Marshal(map[string]any{"mcpServers": servers}); err == nil {
			// One file per turn: the turn before may still be removing its own.
			if f, err := os.CreateTemp("", "alex-mcp-*.json"); err == nil {
				defer func() { _ = os.Remove(f.Name()) }()
				_, err = f.Write(b)
				if closeErr := f.Close(); err == nil && closeErr == nil {
					if !apart {
						args = append(args, "--strict-mcp-config")
					}
					args = append(args, "--mcp-config", f.Name(), "--allowedTools", allowed)
					if asks {
						// With someone to ask, Claude also gets tools that ask by showing
						// choices or a plan. There is nowhere to show those.
						args = append(args, "--permission-prompt-tool", "mcp__"+protocol.OwnerServer+"__"+protocol.AskOwnerTool,
							"--disallowedTools", "AskUserQuestion,EnterPlanMode,ExitPlanMode")
					}
				}
			}
		}
	}

	defer c.movesOn(req.SessionID, true)
	prompt := req.UserPrompt
	if len(req.Attachments) > 0 {
		var notes []string
		for _, att := range req.Attachments {
			notes = append(notes, fmt.Sprintf("[Attached file: %s (%s, %d bytes) staged at %s]", att.Name, att.ContentType, att.SizeBytes, att.LocalPath))
		}
		prompt = prompt + "\n\n" + strings.Join(notes, "\n")
	}
	if req.LedgerBlock != "" && !apart {
		// UserPromptSubmit keeps private deltas out of the user's transcript
		// text and argv. The settings override exists only for this invocation.
		settings, cleanup, err := claudeTurnContext(req.LedgerBlock)
		if err != nil {
			c.emitError(req.SessionID, domain.ErrNotRun, "cannot stage Claude context")
			return
		}
		defer cleanup()
		args = append(args, "--settings", settings)
	}
	if !req.OneShot {
		args = append(args, "--", prompt)
	}

	cmd, stdout, err := r.command(ctx, stopSteps, c.BinaryPath, args...)
	if err != nil {
		c.emitError(req.SessionID, domain.ErrNotRun, err.Error())
		return
	}
	cmd.Dir = req.CWD
	cmd.Env = claudeEnv(req)
	// Crucial OD-1 fix: pass explicit /dev/null stdin so `-p` never hangs waiting for TTY EOF.
	// Profile materials must never appear in process arguments.
	if req.OneShot {
		cmd.Stdin = strings.NewReader(prompt)
	} else if apart && req.LedgerBlock != "" {
		// No hook runs under a grant, with a single tool or for an outsider. What Claude reads here it adds to the question,
		// and there it stays for the turns to come.
		cmd.Stdin = strings.NewReader("\n" + req.LedgerBlock)
	} else if devNull, err := os.Open(os.DevNull); err == nil {
		cmd.Stdin = devNull
		defer func() { _ = devNull.Close() }()
	}

	var stderrBuf strings.Builder
	cmd.Stderr = &stderrBuf

	if err := r.launch(cmd); err != nil {
		c.emitError(req.SessionID, domain.ErrNotRun, fmt.Sprintf("start claude: %v", err))
		return
	}

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), maxLine)
	var lastText string
	var streamedText strings.Builder
	tools := map[string]string{}
	tasks := newClaudeTasks()
	tree := newClaudeBranches(req.SessionID, c.emit)
	var partial bool
	var gotResult bool
	spoken := from.spoken
	var answers []string // Claude speaks again once a command in the background is done
	behind := newBackground()
	var thinking thinks
	var again bool // it has begun to
	var waits bool // for the model, which is being asked again
	var failed *protocol.AdapterEvent
	var trouble claudeTrouble
	resolvedModel := req.Model
	var native string  // Claude's own name for the conversation
	var turnEnd string // and for the last it said there
	var heard bool     // the model, not just Claude Code itself
	var unchecked bool
	var used claudeUsage
	var boundary *domain.Compaction
	report := func(ev protocol.AdapterEvent, ok bool) {
		if ev.SessionID, ev.Model = req.SessionID, resolvedModel; ok {
			c.emit(ev)
		}
	}
	vetted := req.Outsider == nil // for somebody else nothing is heard before Claude has told what it got
	tooMuch := func(err error) {
		r.stop()
		_ = cmd.Wait()
		c.emitError(req.SessionID, domain.ErrPolicyBlocked, err.Error())
	}
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var raw map[string]any
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			continue
		}
		typ, _ := raw["type"].(string)
		parent, _ := raw["parent_tool_use_id"].(string) // set for what a helper of Claude's does
		// Claude puts its synthetic continuation immediately after the boundary.
		// Keep the two in one replayable event, even if no summary follows.
		if boundary != nil {
			if req.Outsider == nil && parent == "" {
				boundary.Summary = claudeContinuation(raw, native)
			}
			c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "compacted", Compaction: boundary})
			boundary = nil
		}
		trouble.hear(raw)
		used.hear(raw)
		if !vetted && slices.Contains([]string{"stream_event", "assistant", "user", "result"}, typ) {
			tooMuch(tellsNothing("init"))
			return
		}
		switch typ {
		case "stream_event":
			if ev, ok := raw["event"].(map[string]any); ok {
				switch ev["type"] {
				case "message_start":
					if waits {
						waits = false
						c.emit(retrying(req.SessionID, 0, -1))
					}
					spoken.cut = spoken.cut || parent == ""
					if parent == "" {
						c.movesOn(req.SessionID, false)
					}
				case "content_block_start":
					cb, ok := ev["content_block"].(map[string]any)
					spoken.cut = spoken.cut || parent == "" && cb["type"] != "text"
					if ok && cb["type"] == "tool_use" {
						id, _ := cb["id"].(string)
						name, _ := cb["name"].(string)
						tools[id] = name
						if viaHub(name) {
							continue
						}
						tree.start(protocol.AdapterEvent{
							SessionID:  req.SessionID,
							Kind:       "tool_started",
							ToolCallID: id,
							ToolKind:   claudeToolKind(name),
							ToolName:   name,
							ToolStatus: "running",
						}, parent, cb["input"])
					}
				case "content_block_delta":
					if delta, ok := ev["delta"].(map[string]any); ok {
						switch delta["type"] {
						case "thinking_delta":
							thinking.note(req.SessionID, c.emit)
						case "text_delta":
							if txt, _ := delta["text"].(string); txt != "" && parent == "" {
								partial = true
								streamedText.WriteString(txt)
								c.emit(protocol.AdapterEvent{
									SessionID: req.SessionID,
									Kind:      "delta",
									Text:      txt,
									Part:      spoken.now(),
								})
							}
						}
					}
				}
			}
		case "rate_limit_event":
			if info, _ := raw["rate_limit_info"].(map[string]any); info["rateLimitType"] != nil {
				c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "quota", Quota: []protocol.QuotaWindow{claudeQuota(info)}})
			}
		case "system":
			behind.hears(raw, r.stopped())
			tree.system(raw, tasks)
			switch raw["subtype"] {
			case "api_retry":
				waits = true
				c.emit(retrying(req.SessionID, int64FromAny(raw["attempt"]), httpStatus(raw, "error_status")))
			case "compact_boundary": // only once it went well; "status" also tells that it begins, and that it failed
				if parent == "" {
					meta, _ := raw["compact_metadata"].(map[string]any)
					boundary = &domain.Compaction{PreTokens: compactCount(meta["pre_tokens"]), PostTokens: compactCount(meta["post_tokens"])}
				}
			case "init":
				if req.Outsider != nil {
					if err := claudeExceeds(*req.Outsider, raw, req.ExtRevision != 0); err != nil {
						tooMuch(err)
						return
					}
					vetted = true
				}
				again = gotResult
				sid, _ := raw["session_id"].(string)
				native = sid
				if m, _ := raw["model"].(string); m != "" && resolvedModel == "" {
					resolvedModel = m
				}
				// A missing or unfamiliar mode is not a confirmed downgrade.
				// Keep device grants distinct from a missing Full Access receipt.
				mode, _ := raw["permissionMode"].(string)
				reported, why := claudeSays(mode, apart), from.why
				if NormalizePermissionMode(req.PermissionMode) == domain.PermBypass &&
					reported == domain.PermDefault && mode != "default" && mode != "manual" {
					reported, why = "", protocol.TierUnreported
				}
				if why == "" && reported == domain.PermDefault {
					why = claudeOff(NormalizePermissionMode(req.PermissionMode), raw["auto_mode_off_by"], claudeEnv(req), req.CWD)
				}
				c.emit(protocol.AdapterEvent{
					SessionID:      req.SessionID,
					Kind:           "started",
					CLISessionID:   sid,
					CLIResumeCmd:   fmt.Sprintf("claude --resume %s", sid),
					PermissionMode: reported,
					PermissionWhy:  why,
				})
			}
			if id, name, status := tasks.hear(raw); id != "" {
				summary, _ := raw["summary"].(string)
				tree.finish(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "tool_completed", ToolKind: claudeToolKind(name), ToolName: name, ToolCallID: id, ToolOutput: summary, ToolStatus: status, DurationMS: int64FromAny(raw["duration_ms"])}, nil)
			}
		case "assistant":
			if msg, ok := raw["message"].(map[string]any); ok {
				if parent == "" && raw["error"] == nil && msg["model"] != "<synthetic>" {
					turnEnd, _ = raw["uuid"].(string)
					heard = true
				}
				if arr, ok := msg["content"].([]any); ok {
					for _, item := range arr {
						m, ok := item.(map[string]any)
						if !ok {
							continue
						}
						switch m["type"] {
						case "text":
							if parent != "" {
								if text := field(m, "text"); text != "" {
									tree.words(tree.owner(parent), "", "helper_report", "", text)
								}
								continue
							}
							if t, _ := m["text"].(string); t != "" {
								lastText = t
								// Claude Code itself says why it cannot go on. That is no part of the answer.
								if !partial && raw["error"] == nil && msg["model"] != "<synthetic>" {
									spoken.cut = true
									c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "delta", Text: t, Part: spoken.now()})
								}
								partial = false
							}
						case "tool_use":
							id, _ := m["id"].(string)
							name, _ := m["name"].(string)
							tools[id] = name
							if viaHub(name) {
								continue
							}
							behind.asks(id, m["input"])
							inBytes, _ := json.Marshal(m["input"])
							ev := protocol.AdapterEvent{
								SessionID:  req.SessionID,
								Kind:       "tool_started",
								ToolCallID: id,
								ToolKind:   claudeToolKind(name),
								ToolName:   name,
								ToolTarget: extractToolTarget(m["input"]),
								ToolInput:  string(inBytes),
								ToolStatus: "running",
							}
							if tool, ok := strings.CutPrefix(name, "mcp__"+browserServer+"__"); ok {
								browserStep(&ev, tool, m["input"])
							}
							tree.start(ev, parent, m["input"])
						}
					}
				}
			}
		case "user":
			behind.writes(raw["tool_use_result"])
			if msg, ok := raw["message"].(map[string]any); ok {
				blocked := claudeBlocked(raw["tool_result_meta"])
				if arr, ok := msg["content"].([]any); ok {
					for _, item := range arr {
						m, ok := item.(map[string]any)
						if !ok || m["type"] != "tool_result" {
							continue
						}
						id, _ := m["tool_use_id"].(string)
						name := tools[id]
						delete(tools, id)
						if viaHub(name) {
							continue
						}
						isErr, _ := m["is_error"].(bool)
						if !isErr && tasks.goesOn(id, name, raw["tool_use_result"]) {
							if claudeToolKind(name) == "command" {
								s := tree.calls[id]
								s.Background = true
								tree.calls[id] = s
								c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "tool_started", ToolKind: "command", ToolName: name, ToolCallID: id, ToolStatus: "running", Scope: s})
							}
							continue
						}
						content := m["content"]
						var pictures []protocol.Picture
						if parts, ok := content.([]any); ok {
							if content, pictures = apartPictures(parts); len(pictures) > 0 && len(content.([]any)) == 0 {
								content = ""
							}
						}
						status, outStr := "ok", extractToolResultContent(content)
						if isErr {
							status, outStr = c.failedStep(id, outStr)
						}
						if meta := blocked[id]; meta != nil {
							status, outStr = "blocked", meta.reason(outStr)
							unchecked = unchecked || meta.Kind == autoUnavailable
						}
						tree.finish(protocol.AdapterEvent{
							SessionID:  req.SessionID,
							Kind:       "tool_completed",
							ToolKind:   claudeToolKind(name),
							ToolName:   strings.TrimPrefix(name, "mcp__"+browserServer+"__"),
							ToolCallID: id,
							ToolOutput: outStr,
							ToolStatus: status,
							Pictures:   pictures,
						}, raw["tool_use_result"])
					}
				}
			}
		case "result":
			gotResult, again = true, false
			isErr, _ := raw["is_error"].(bool)
			resText, _ := raw["result"].(string)
			if resText != "" {
				lastText = resText
			}
			report(used.result(raw))
			if isErr {
				class, message, resetsAt := trouble.ended(raw, lastText)
				if failed == nil && len(tasks.away) > 0 {
					notice := say.T("出错了，在等后台命令结束。")
					if class.Limited() {
						notice = say.T("额度用完了，在等后台命令结束。")
					}
					c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "activity", ToolKind: protocol.ActivityNotice, Text: notice})
				}
				// Commands in the background go on, and it leaves once they are done.
				// What became of them is still to come.
				failed = &protocol.AdapterEvent{SessionID: req.SessionID, Kind: "error", ErrorClass: class, ErrorMessage: message, ResetsAt: resetsAt}
				if resetsAt != 0 {
					failed.ResetsFor = trouble.only
				}
				lastText = "" // not an answer
				continue
			}
			failed = nil
			if lastText != "" {
				answers = append(answers, lastText)
				lastText = ""
			}
			if names := behind.names(); names != "" {
				c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "activity", ToolKind: protocol.ActivityBackground, Text: names})
			}
		}
	}

	if boundary != nil {
		c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "compacted", Compaction: boundary})
	}
	readErr := sc.Err()
	if readErr != nil {
		r.stop()
	}
	answer := strings.Join(answers, "\n\n")
	if answer != "" { // Claude may take a while to leave
		c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "message", Text: answer, Turn: turnEnd, LastAnswer: len(answers[len(answers)-1])})
	}
	err = cmd.Wait()
	report(used.unfinished())
	unopened := failed != nil && failed.ErrorClass == domain.ErrProtocol || failed == nil && err != nil && !gotResult
	if req.Fork != nil && unopened && !heard && streamedText.Len() == 0 && !r.stopped() {
		c.emit(notForked(&req))
		c.execTurn(ctx, r, req, from)
		return
	}
	if failed != nil && failed.ErrorClass == domain.ErrProtocol && unchecked && native != "" && NormalizePermissionMode(req.PermissionMode) == domain.PermAuto && claudeAsks(req) && c.ShimBinPath != "" && req.MCPSocketPath != "" && !r.stopped() {
		// Nobody answers for the reviewer of its auto mode, so it gave up without
		// doing any of that. The owner can say yes instead.
		req.ScopeRoots = slices.Clone(req.ScopeRoots)
		for _, att := range req.Attachments { // it has been told of them, and may still have to read them
			if att.LocalPath != "" {
				req.ScopeRoots = append(req.ScopeRoots, filepath.Dir(att.LocalPath))
			}
		}
		req.PermissionMode, req.ResumeRef, req.Fork, req.LedgerBlock, req.Attachments = domain.PermDefault, native, nil, "", nil
		req.UserPrompt = askingFromHere
		spoken.cut = true
		c.execTurn(ctx, r, req, claudeAgain{why: protocol.TierUnreviewed, spoken: spoken})
		return
	}
	if failed != nil {
		failed.Cut = behind.cutShort()
		c.emit(*failed)
		return
	}
	if readErr != nil && !gotResult {
		c.emitError(req.SessionID, domain.ErrProtocol, "read claude stream: "+readErr.Error())
		return
	}
	if err != nil && (!gotResult || again || tasks.running() || behind.open()) {
		errMsg := strings.TrimSpace(stderrBuf.String())
		if errMsg == "" {
			errMsg = err.Error()
		}
		c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "error", ErrorClass: domain.ErrProtocol, ErrorMessage: errMsg, Cut: behind.cutShort()})
		return
	}
	if answer == "" {
		if answer = streamedText.String(); !gotResult || answer == "" {
			c.emitError(req.SessionID, domain.ErrProtocol, "Claude stream ended without a complete response")
			return
		}
		c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "message", Text: answer, Turn: turnEnd})
	}
	for id, name := range tasks.away { // Claude ends them together with itself
		tree.finish(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "tool_completed", ToolKind: claudeToolKind(name), ToolName: name, ToolCallID: id, ToolStatus: unclear}, nil)
	}
	c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "completed"})
}

func (c *ClaudeAdapter) emitError(sid domain.SessionID, cls domain.ErrorClass, msg string) {
	c.emit(protocol.AdapterEvent{
		SessionID:    sid,
		Kind:         "error",
		ErrorClass:   cls,
		ErrorMessage: msg,
	})
}

func claudeContinuation(raw map[string]any, native string) string {
	if raw["type"] != "user" || raw["isSynthetic"] != true || raw["session_id"] != nil && raw["session_id"] != native {
		return ""
	}
	msg, _ := raw["message"].(map[string]any)
	blocks, _ := msg["content"].([]any)
	var lines []string
	for _, block := range blocks {
		part, _ := block.(map[string]any)
		if text, _ := part["text"].(string); part["type"] == "text" && text != "" {
			lines = append(lines, text)
		}
	}
	return protocol.Scrub(strings.Join(lines, "\n"))
}

func compactCount(v any) *int64 {
	if n, ok := v.(float64); ok && n >= 0 && n == float64(int64(n)) {
		return new(int64(n))
	}
	return nil
}

func int64FromAny(v any) int64 {
	if f, ok := v.(float64); ok {
		return int64(f)
	}
	return 0
}

func claudeToolKind(name string) string {
	low := strings.ToLower(name)
	switch {
	case low == "":
		return ""
	case strings.HasPrefix(low, "mcp__") || strings.HasPrefix(low, "alex_"):
		return "mcp"
	case slices.Contains([]string{"agent", "task", "sendmessage", "workflow"}, low) || strings.HasSuffix(low, "_subagent"):
		return "agent" // it works out of sight
	case strings.Contains(low, "bash") || strings.Contains(low, "shell") || strings.Contains(low, "command"):
		return "command"
	case strings.Contains(low, "read") || strings.Contains(low, "write") || strings.Contains(low, "edit") || strings.Contains(low, "glob"):
		return "file"
	case strings.Contains(low, "search") || strings.Contains(low, "grep") || strings.Contains(low, "web"):
		return "search"
	default:
		return "mcp"
	}
}

func extractToolTarget(input any) string {
	m, ok := input.(map[string]any)
	if !ok {
		return ""
	}
	for _, k := range []string{"command", "file_path", "path", "pattern", "query", "url", "description"} {
		if v, _ := m[k].(string); v != "" {
			return v
		}
	}
	return ""
}

func extractToolResultContent(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var parts []string
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				if txt, _ := m["text"].(string); txt != "" {
					parts = append(parts, txt)
				}
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	b, _ := json.Marshal(content)
	return string(b)
}

// claudeTurnContext uses the native additionalContext channel. Only a quoted,
// app-generated filename is passed to the shell. Context is inert JSON data.
// The CLI can retain its own hook metadata in the native session history.
func claudeTurnContext(delta string) (string, func(), error) {
	file, err := os.CreateTemp("", "alex-context-*.json")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.Remove(file.Name()) }
	err = json.NewEncoder(file).Encode(map[string]any{
		"hookSpecificOutput": map[string]string{"hookEventName": "UserPromptSubmit", "additionalContext": delta},
	})
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		cleanup()
		return "", nil, err
	}
	path, err := filepath.Abs(file.Name())
	if err != nil {
		cleanup()
		return "", nil, err
	}
	quoted := "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'"
	hook := map[string]any{"type": "command", "command": "/bin/cat " + quoted, "timeout": 5}
	settings, err := json.Marshal(map[string]any{"hooks": map[string]any{
		"UserPromptSubmit": []any{map[string]any{"hooks": []any{hook}}},
	}})
	if err != nil {
		cleanup()
		return "", nil, err
	}
	return string(settings), cleanup, nil
}
