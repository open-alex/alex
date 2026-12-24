package adapter

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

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
	return c.start(ctx, req.SessionID, func(ctx context.Context, r *process) { c.execTurn(ctx, r, req) })
}

func (c *ClaudeAdapter) execTurn(ctx context.Context, r *process, req protocol.AdapterStartRequest) {
	args := []string{
		"-p",
		"--output-format=stream-json",
		"--verbose",
		"--include-partial-messages",
	}
	if req.Grant != nil {
		managed, cleanup, err := claudeWorkspaceContext(req)
		if err != nil {
			c.emitError(req.SessionID, domain.ErrNotRun, "cannot stage Claude workspace context")
			return
		}
		defer cleanup()
		args = append(args, managed...)
	} else {
		args = append(args, "--system-prompt-snapshot=on")
		if req.PrefixBlock != "" {
			args = append(args, "--append-system-prompt", req.PrefixBlock)
		}
	}
	if req.OneShot {
		args = append(args, "--no-session-persistence")
	}
	if req.Model != "" && req.Model != "default" {
		args = append(args, "--model", req.Model)
	}
	if eff := TranslateEffort(domain.HarnessCC, req.Model, req.Effort); eff.Native != "" {
		args = append(args, "--effort", eff.Native)
	}
	if req.ResumeRef != "" {
		args = append(args, "--resume", req.ResumeRef)
	}
	args = append(args, claudePermissionArgs(req)...)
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

	if c.ShimBinPath != "" && req.MCPSocketPath != "" {
		shim := []string{"mcp-shim", "--socket", req.MCPSocketPath, "--session", string(req.SessionID)}
		servers := map[string]any{"alex": map[string]any{"command": c.ShimBinPath, "args": shim}}
		asks := claudeAsks(req)
		if asks {
			servers[protocol.OwnerServer] = map[string]any{
				"command": c.ShimBinPath, "args": append(slices.Clone(shim), "--ask"), "timeout": askTimeout.Milliseconds(),
			}
		}
		if b, err := json.Marshal(map[string]any{"mcpServers": servers}); err == nil {
			// One file per turn: the turn before may still be removing its own.
			if f, err := os.CreateTemp("", "alex-mcp-*.json"); err == nil {
				defer func() { _ = os.Remove(f.Name()) }()
				_, err = f.Write(b)
				if closeErr := f.Close(); err == nil && closeErr == nil {
					if req.Grant == nil {
						args = append(args, "--strict-mcp-config")
					}
					args = append(args, "--mcp-config", f.Name(), "--allowedTools", "mcp__alex__*")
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
	if req.LedgerBlock != "" && req.Grant == nil {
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
	if len(req.CleanEnv) > 0 {
		cmd.Env = req.CleanEnv
	}
	// Crucial OD-1 fix: pass explicit /dev/null stdin so `-p` never hangs waiting for TTY EOF.
	// Profile materials must never appear in process arguments.
	if req.OneShot {
		cmd.Stdin = strings.NewReader(prompt)
	} else if req.Grant != nil && req.LedgerBlock != "" {
		// No hook runs under a grant. What Claude reads here it adds to the question,
		// and there it stays for the turns to come.
		cmd.Stdin = strings.NewReader("\n" + req.LedgerBlock)
	} else if devNull, err := os.Open(os.DevNull); err == nil {
		cmd.Stdin = devNull
		defer func() { _ = devNull.Close() }()
	}

	var stderrBuf strings.Builder
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		c.emitError(req.SessionID, domain.ErrNotRun, fmt.Sprintf("start claude: %v", err))
		return
	}

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var lastText string
	var streamedText strings.Builder
	tools := map[string]string{}
	var partial bool
	var gotResult, noModel bool
	var spoken numbering
	var given int64                // what the last call had to read
	var answered string            // the model that did
	calls := map[string][4]int64{} // what each call took, by the message it wrote
	var answers []string           // Claude speaks again once a command in the background is done
	behind := newBackground()
	var thinking thinks
	var again bool // it has begun to
	var waits bool // for the model, which is being asked again
	resolvedModel := req.Model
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
						if strings.HasPrefix(name, "mcp__alex__") {
							continue
						}
						c.emit(protocol.AdapterEvent{
							SessionID:  req.SessionID,
							Kind:       "tool_started",
							ToolCallID: id,
							ToolKind:   claudeToolKind(name),
							ToolName:   name,
							ToolStatus: "running",
						})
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
		case "system":
			behind.hears(raw, r.stopped())
			switch raw["subtype"] {
			case "api_retry":
				waits = true
				c.emit(retrying(req.SessionID, int64FromAny(raw["attempt"]), httpStatus(raw, "error_status")))
			case "init":
				again = gotResult
				sid, _ := raw["session_id"].(string)
				if m, _ := raw["model"].(string); m != "" && resolvedModel == "" {
					resolvedModel = m
				}
				c.emit(protocol.AdapterEvent{
					SessionID:    req.SessionID,
					Kind:         "started",
					CLISessionID: sid,
					CLIResumeCmd: fmt.Sprintf("claude --resume %s", sid),
				})
			}
		case "assistant":
			if raw["parent_tool_use_id"] == nil {
				noModel = raw["error"] == "model_not_found"
			}
			if msg, ok := raw["message"].(map[string]any); ok {
				if usage, ok := msg["usage"].(map[string]any); ok {
					id, _ := msg["id"].(string)
					took := claudeTokens(usage)
					calls[id] = took
					if n := took[0] + took[1] + took[2]; parent == "" && n > 0 {
						given = n
						answered, _ = msg["model"].(string)
					}
				}
				if arr, ok := msg["content"].([]any); ok {
					for _, item := range arr {
						m, ok := item.(map[string]any)
						if !ok {
							continue
						}
						switch m["type"] {
						case "text":
							if t, _ := m["text"].(string); t != "" && parent == "" {
								lastText = t
								// Claude Code itself says why it cannot go on. That is no part of the answer.
								if !partial && msg["model"] != "<synthetic>" {
									spoken.cut = true
									c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "delta", Text: t, Part: spoken.now()})
								}
								partial = false
							}
						case "tool_use":
							id, _ := m["id"].(string)
							name, _ := m["name"].(string)
							tools[id] = name
							if strings.HasPrefix(name, "mcp__alex__") {
								continue
							}
							behind.asks(id, m["input"])
							inBytes, _ := json.Marshal(m["input"])
							c.emit(protocol.AdapterEvent{
								SessionID:  req.SessionID,
								Kind:       "tool_started",
								ToolCallID: id,
								ToolKind:   claudeToolKind(name),
								ToolName:   name,
								ToolTarget: extractToolTarget(m["input"]),
								ToolInput:  string(inBytes),
								ToolStatus: "running",
							})
						}
					}
				}
			}
		case "user":
			behind.writes(raw["tool_use_result"])
			if msg, ok := raw["message"].(map[string]any); ok {
				if arr, ok := msg["content"].([]any); ok {
					for _, item := range arr {
						m, ok := item.(map[string]any)
						if !ok || m["type"] != "tool_result" {
							continue
						}
						id, _ := m["tool_use_id"].(string)
						name := tools[id]
						delete(tools, id)
						if strings.HasPrefix(name, "mcp__alex__") {
							continue
						}
						isErr, _ := m["is_error"].(bool)
						status, outStr := "ok", extractToolResultContent(m["content"])
						if isErr {
							status, outStr = c.failedStep(id, outStr)
						}
						c.emit(protocol.AdapterEvent{
							SessionID:  req.SessionID,
							Kind:       "tool_completed",
							ToolKind:   claudeToolKind(name),
							ToolName:   name,
							ToolCallID: id,
							ToolOutput: outStr,
							ToolStatus: status,
						})
					}
				}
			}
		case "result":
			gotResult, again = true, false
			isErr, _ := raw["is_error"].(bool)
			reason, _ := raw["terminal_reason"].(string)
			resText, _ := raw["result"].(string)
			if resText != "" {
				lastText = resText
			}
			if usage, ok := raw["usage"].(map[string]any); ok {
				took := claudeTokens(usage)
				if took == ([4]int64{}) { // stopped halfway, it reports the cost only
					for _, call := range calls {
						for i, n := range call {
							took[i] += n
						}
					}
				}
				clear(calls)
				inTok, ccTok, crTok, outTok := took[0], took[1], took[2], took[3]
				cost, _ := raw["total_cost_usd"].(float64)
				c.emit(protocol.AdapterEvent{
					SessionID:    req.SessionID,
					Kind:         "usage",
					Model:        resolvedModel,
					InputTokens:  inTok,
					CachedTokens: crTok,
					CacheWrite:   ccTok,
					OutputTokens: outTok,
					// Without calls of its own to go by, it was one call.
					ContextTokens: cmp.Or(given, inTok+ccTok+crTok),
					ContextWindow: claudeWindow(raw, answered),
					CostUSD:       cost,
					PrefixReused:  crTok > 0,
				})
			}
			if isErr {
				if resText == "" { // it broke off, and the last text is half of an answer
					lastText = cmp.Or(joinStrings(raw["errors"]), lastText)
				}
				errClass := classifyClaudeError(reason, lastText)
				if noModel {
					errClass = domain.ErrModel
				}
				_ = cmd.Wait()
				if len(answers) > 0 {
					c.emit(allAnswers(req.SessionID, answers))
				}
				c.emitError(req.SessionID, errClass, lastText)
				return
			}
			if lastText != "" {
				answers = append(answers, lastText)
			}
			if names := behind.names(); names != "" {
				c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "activity", ToolKind: protocol.ActivityBackground, Text: names})
			}
		}
	}

	readErr := sc.Err()
	if readErr != nil {
		r.stop()
	}
	err = cmd.Wait()
	if readErr != nil && !gotResult {
		c.emitError(req.SessionID, domain.ErrProtocol, "read claude stream: "+readErr.Error())
		return
	}
	if err != nil && (!gotResult || again || behind.open()) {
		if len(answers) > 0 {
			c.emit(allAnswers(req.SessionID, answers))
		}
		errMsg := strings.TrimSpace(stderrBuf.String())
		if errMsg == "" {
			errMsg = err.Error()
		}
		c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "error", ErrorClass: domain.ErrProtocol, ErrorMessage: errMsg, Cut: behind.cutShort()})
		return
	}
	if lastText == "" {
		lastText = streamedText.String()
	}
	if !gotResult || lastText == "" {
		c.emitError(req.SessionID, domain.ErrProtocol, "Claude stream ended without a complete response")
		return
	}
	if len(answers) == 0 {
		answers = []string{lastText}
	}
	c.emit(allAnswers(req.SessionID, answers))
	c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "completed"})
}

// allAnswers is one message. Where the last answer begins stays known.
func allAnswers(session domain.SessionID, answers []string) protocol.AdapterEvent {
	return protocol.AdapterEvent{SessionID: session, Kind: "message", Text: strings.Join(answers, "\n\n"), LastAnswer: len(answers[len(answers)-1])}
}

func (c *ClaudeAdapter) emitError(sid domain.SessionID, cls domain.ErrorClass, msg string) {
	c.emit(protocol.AdapterEvent{
		SessionID:    sid,
		Kind:         "error",
		ErrorClass:   cls,
		ErrorMessage: msg,
	})
}

func classifyClaudeError(reason, text string) domain.ErrorClass {
	low := strings.ToLower(reason + " " + text)
	switch {
	case strings.Contains(low, "safeguards flagged") || strings.Contains(low, "policy_blocked"):
		return domain.ErrPolicyBlocked
	case strings.Contains(low, "429") || strings.Contains(low, "rate_limit"):
		return domain.ErrRateLimit
	case strings.Contains(low, "401") || strings.Contains(low, "unauthorized") || strings.Contains(low, "auth") || strings.Contains(low, "not logged in"):
		return domain.ErrAuthInvalid
	case strings.Contains(low, "503") || strings.Contains(low, "502") || strings.Contains(low, "500") || reason == "api_error":
		return domain.ErrAPI5xx
	default:
		return domain.ErrProtocol
	}
}

func joinStrings(v any) string {
	list, _ := v.([]any)
	var out []string
	for _, item := range list {
		if s, _ := item.(string); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, "; ")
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
	for _, k := range []string{"command", "file_path", "path", "pattern", "query", "url"} {
		if v, _ := m[k].(string); v != "" {
			return v
		}
	}
	return ""
}

// claudeTokens are the tokens read afresh, written to the cache, read from it, and
// written as an answer.
func claudeTokens(usage map[string]any) [4]int64 {
	return [4]int64{int64FromAny(usage["input_tokens"]), int64FromAny(usage["cache_creation_input_tokens"]), int64FromAny(usage["cache_read_input_tokens"]), int64FromAny(usage["output_tokens"])}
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
