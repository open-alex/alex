package adapter

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// ClaudeAdapter runs the official `claude` binary in structured stream-json mode
// (verified on Claude Code 2.1.346 in OD-1).
type ClaudeAdapter struct {
	BinaryPath  string
	ShimBinPath string

	mu    sync.Mutex
	procs map[domain.SessionID]context.CancelFunc
	*eventStream
}

func NewClaudeAdapter(binPath, shimBinPath string) *ClaudeAdapter {
	if binPath == "" {
		binPath = "claude"
	}
	return &ClaudeAdapter{
		BinaryPath:  binPath,
		ShimBinPath: shimBinPath,
		procs:       make(map[domain.SessionID]context.CancelFunc),
		eventStream: newEventStream(),
	}
}

func (c *ClaudeAdapter) Kind() domain.HarnessKind { return domain.HarnessCC }

func (c *ClaudeAdapter) StartOrResume(ctx context.Context, req protocol.AdapterStartRequest) error {
	runCtx, cancel := context.WithCancel(ctx)
	c.mu.Lock()
	c.procs[req.SessionID] = cancel
	c.mu.Unlock()

	go c.execTurn(runCtx, req)
	return nil
}

func (c *ClaudeAdapter) execTurn(ctx context.Context, req protocol.AdapterStartRequest) {
	defer func() {
		c.mu.Lock()
		delete(c.procs, req.SessionID)
		c.mu.Unlock()
	}()

	args := []string{
		"-p",
		"--output-format=stream-json",
		"--verbose",
		"--include-partial-messages",
	}
	if req.Grant != nil {
		managed, cleanup, err := claudeWorkspaceContext(req)
		if err != nil {
			c.emitError(req.SessionID, domain.ErrProtocol, "cannot stage Claude workspace context")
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
	if req.ProfileReview {
		args = append(args, "--tools", "", "--no-session-persistence")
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

	var tmpMCP string
	if c.ShimBinPath != "" && req.MCPSocketPath != "" {
		cfg := map[string]any{
			"mcpServers": map[string]any{
				"alex": map[string]any{
					"command": c.ShimBinPath,
					"args":    []string{"mcp-shim", "--socket", req.MCPSocketPath, "--session", string(req.SessionID)},
				},
			},
		}
		if b, err := json.Marshal(cfg); err == nil {
			tmpMCP = filepath.Join(os.TempDir(), fmt.Sprintf("alex-mcp-%s.json", req.SessionID))
			if err := os.WriteFile(tmpMCP, b, 0o600); err == nil {
				if req.Grant == nil {
					args = append(args, "--strict-mcp-config")
				}
				args = append(args, "--mcp-config", tmpMCP, "--allowedTools", "mcp__alex__*")
				defer func() { _ = os.Remove(tmpMCP) }()
			}
		}
	}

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
			c.emitError(req.SessionID, domain.ErrProtocol, "cannot stage Claude context")
			return
		}
		defer cleanup()
		args = append(args, "--settings", settings)
	}
	if !req.ProfileReview {
		args = append(args, "--", prompt)
	}

	cmd := exec.CommandContext(ctx, c.BinaryPath, args...)
	cmd.Dir = req.CWD
	if len(req.CleanEnv) > 0 {
		cmd.Env = req.CleanEnv
	}
	// Crucial OD-1 fix: pass explicit /dev/null stdin so `-p` never hangs waiting for TTY EOF.
	// Profile materials must never appear in process arguments.
	if req.ProfileReview {
		cmd.Stdin = strings.NewReader(prompt)
	} else if devNull, err := os.Open(os.DevNull); err == nil {
		cmd.Stdin = devNull
		defer func() { _ = devNull.Close() }()
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		c.emitError(req.SessionID, domain.ErrProtocol, err.Error())
		return
	}
	var stderrBuf strings.Builder
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		c.emitError(req.SessionID, domain.ErrProtocol, fmt.Sprintf("start claude: %v", err))
		return
	}

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var lastText string
	var streamedText strings.Builder
	tools := map[string]string{}
	var partial bool
	var gotResult bool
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
		switch typ {
		case "stream_event":
			if ev, ok := raw["event"].(map[string]any); ok {
				switch ev["type"] {
				case "content_block_start":
					if cb, ok := ev["content_block"].(map[string]any); ok && cb["type"] == "tool_use" {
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
						case "text_delta":
							if txt, _ := delta["text"].(string); txt != "" {
								partial = true
								streamedText.WriteString(txt)
								c.emit(protocol.AdapterEvent{
									SessionID: req.SessionID,
									Kind:      "delta",
									Text:      txt,
								})
							}
						}
					}
				}
			}
		case "system":
			if sub, _ := raw["subtype"].(string); sub == "init" {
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
			if msg, ok := raw["message"].(map[string]any); ok {
				if arr, ok := msg["content"].([]any); ok {
					for _, item := range arr {
						m, ok := item.(map[string]any)
						if !ok {
							continue
						}
						switch m["type"] {
						case "text":
							if t, _ := m["text"].(string); t != "" {
								lastText = t
								if !partial {
									c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "delta", Text: t})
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
						status := "ok"
						if isErr {
							status = "error"
						}
						outStr := extractToolResultContent(m["content"])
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
			gotResult = true
			isErr, _ := raw["is_error"].(bool)
			reason, _ := raw["terminal_reason"].(string)
			resText, _ := raw["result"].(string)
			if resText != "" {
				lastText = resText
			}
			if usage, ok := raw["usage"].(map[string]any); ok {
				inTok := int64FromAny(usage["input_tokens"])
				ccTok := int64FromAny(usage["cache_creation_input_tokens"])
				crTok := int64FromAny(usage["cache_read_input_tokens"])
				outTok := int64FromAny(usage["output_tokens"])
				cost, _ := raw["total_cost_usd"].(float64)
				c.emit(protocol.AdapterEvent{
					SessionID:    req.SessionID,
					Kind:         "usage",
					Model:        resolvedModel,
					InputTokens:  inTok,
					CachedTokens: crTok,
					CacheWrite:   ccTok,
					OutputTokens: outTok,
					CostUSD:      cost,
					PrefixReused: crTok > 0,
				})
			}
			if isErr {
				errClass := classifyClaudeError(reason, lastText)
				c.emitError(req.SessionID, errClass, lastText)
				_ = cmd.Wait()
				return
			}
		}
	}

	if err := sc.Err(); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		c.emitError(req.SessionID, domain.ErrProtocol, "read claude stream: "+err.Error())
		return
	}
	if err := cmd.Wait(); err != nil && !gotResult {
		errMsg := strings.TrimSpace(stderrBuf.String())
		if errMsg == "" {
			errMsg = err.Error()
		}
		c.emitError(req.SessionID, domain.ErrProtocol, errMsg)
		return
	}
	if lastText == "" {
		lastText = streamedText.String()
	}
	if !gotResult || lastText == "" {
		c.emitError(req.SessionID, domain.ErrProtocol, "Claude stream ended without a complete response")
		return
	}
	c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "message", Text: lastText})
	c.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "completed"})
}

func (c *ClaudeAdapter) Steer(_ context.Context, sessionID domain.SessionID, prompt string) error {
	return fmt.Errorf("claude -p mid-turn steer queued for next turn (%s: %s)", sessionID, prompt)
}

func (c *ClaudeAdapter) Interrupt(_ context.Context, sessionID domain.SessionID) error {
	c.mu.Lock()
	cancel, ok := c.procs[sessionID]
	c.mu.Unlock()
	if ok && cancel != nil {
		cancel()
	}
	return nil
}

func (c *ClaudeAdapter) ResolveApproval(_ context.Context, _ domain.SessionID, _ domain.ApprovalID, _ bool) error {
	return nil
}

func (c *ClaudeAdapter) Close(_ context.Context) error {
	c.stop()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, cancel := range c.procs {
		cancel()
	}
	return nil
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
