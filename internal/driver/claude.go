package driver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
)

const maxStreamLineBytes = 4 * 1024 * 1024

// ClaudeDriver drives Claude Code via `claude -p --output-format stream-json --verbose`.
type ClaudeDriver struct {
	profile InstanceProfile
	wrap    ExecWrapper

	mu      sync.Mutex // guards cancels
	cancels map[string]context.CancelFunc
}

// NewClaudeDriver creates a HarnessDriver for a Claude Code instance profile.
func NewClaudeDriver(profile InstanceProfile, wrap ExecWrapper) *ClaudeDriver {
	if profile.Binary == "" {
		profile.Binary = "claude"
	}
	return &ClaudeDriver{
		profile: profile,
		wrap:    wrap,
		cancels: make(map[string]context.CancelFunc),
	}
}

type streamHandle struct {
	ch chan Event
}

func (h *streamHandle) Events() <-chan Event { return h.ch }

// Start spawns Claude Code in structured stream-json mode and streams normalized events.
func (d *ClaudeDriver) Start(ctx context.Context, spec RunSpec) (Handle, error) {
	model := strings.TrimSpace(spec.Model)
	if model == "" {
		model = strings.TrimSpace(d.profile.DefaultModel)
	}
	if err := domain.ValidateModelName(model); err != nil {
		return nil, fmt.Errorf("claude.invalid_model: %w", err)
	}
	effort := strings.TrimSpace(spec.ReasoningEffort)
	if effort == "" {
		effort = strings.TrimSpace(d.profile.DefaultEffort)
	}
	if err := domain.ValidateReasoningEffort(effort); err != nil {
		return nil, fmt.Errorf("claude.invalid_effort: %w", err)
	}

	promptText := AppendAttachmentManifest(spec.Prompt, spec.Attachments, len(spec.Attachments) > 0)
	stdinPayload, useStreamInput := buildClaudeStreamJSONUserLine(promptText, spec.Attachments)
	args := make([]string, 0, 20+len(d.profile.Args))
	if useStreamInput {
		args = append(args, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose")
	} else {
		args = append(args, "-p", promptText, "--output-format", "stream-json", "--verbose")
	}
	if strings.TrimSpace(spec.AttachmentsDir) != "" {
		args = append(args, "--add-dir", spec.AttachmentsDir)
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if effort != "" {
		args = append(args, "--effort", effort)
	}
	if spec.ParkedSessionID != "" {
		args = append(args, "--resume", spec.ParkedSessionID)
	}
	mode := effectivePermissionMode(d.profile.PermissionMode, spec)
	hasMCP := spec.MCPURL != "" && spec.MCPToken != ""
	mcpAlreadyAllowed := false
	isAssistantMCPOnly := spec.ExternalAssistant && strings.EqualFold(strings.TrimSpace(spec.AssistantExecMode), string(domain.AssistantExecModeMCPOnly))
	if isAssistantMCPOnly {
		// A11.2 mcp_only: disable ALL local built-in shell/fs tools (--tools "") and restrict
		// execution strictly to Hub-governed external_safe whitelisted MCP tools.
		args = append(args, "--tools", "", "--permission-mode", "dontAsk")
		if hasMCP {
			args = append(args, "--allowedTools", "mcp__alex__*")
			mcpAlreadyAllowed = true
		}
	} else {
		switch mode {
		case PermissionReadOnly:
			if d.wrap != nil {
				// When Alex's outer OS sandbox (Seatbelt/bwrap) enforces kernel-level read-only
				// confinement, use non-interactive dontAsk with read-only tools + Bash + Hub-guarded
				// MCP tools while explicitly disallowing file-mutating tools. Never pass
				// --dangerously-skip-permissions in ReadOnly mode.
				allowed := "Read,Grep,Glob,Bash,WebFetch,WebSearch"
				if hasMCP {
					allowed += ",mcp__alex__*"
					mcpAlreadyAllowed = true
				}
				args = append(args,
					"--permission-mode", "dontAsk",
					"--allowedTools", allowed,
					"--disallowedTools", "Edit,Write,NotebookEdit",
				)
			} else {
				args = append(args, "--permission-mode", "plan")
			}
		case PermissionAuto:
			if d.wrap != nil {
				// Alex's outer OS sandbox (Seatbelt/bwrap) already confines writes to the Run's
				// worktree, isolated TMPDIR, and toolchain cache while denying Alex/host secrets.
				// Bypass Claude CLI's inner headless approval prompt so Bash & cross-dir Read
				// work consistently with Codex and AGY drivers.
				args = append(args, "--dangerously-skip-permissions")
				mcpAlreadyAllowed = true
			} else {
				args = append(args, "--permission-mode", "acceptEdits")
			}
		case PermissionFullAccess:
			args = append(args, "--dangerously-skip-permissions")
			mcpAlreadyAllowed = true
		case PermissionAsk:
			// Default interactive/plan-safe mode.
		}
	}
	// Always enforce --strict-mcp-config so Claude never executes untrusted stdio mcpServers
	// written into writable $CLAUDE_CONFIG_DIR/.claude.json across turns or concurrent runs.
	args = append(args, "--strict-mcp-config")
	var mcpCfgFile string
	var mcpOwnedByDriver bool
	if hasMCP {
		cfgPath, owned, cfgErr := stageClaudeMCPConfig(spec.RunDir, spec.MCPURL, spec.MCPToken)
		if cfgErr != nil {
			return nil, fmt.Errorf("claude.stage_mcp_config: %w", cfgErr)
		}
		mcpCfgFile = cfgPath
		mcpOwnedByDriver = owned
		args = append(args, "--mcp-config", mcpCfgFile)
		if mode != PermissionAsk && !mcpAlreadyAllowed {
			// Alex's /mcp gateway already enforces physical Space, Visibility, ReadOnly, and AllowedTools
			// isolation on the Hub side; pre-allow mcp__alex__* so headless `claude -p` does not reject
			// Hub-governed MCP tools with interactive permission prompts.
			args = append(args, "--allowedTools", "mcp__alex__*")
		}
	}
	var l0File string
	var l0OwnedByDriver bool
	if strings.TrimSpace(spec.StaticContextMarkdown) != "" {
		ctxPath, owned, ctxErr := stageStaticContextFile(spec.RunDir, spec.StaticContextMarkdown)
		if ctxErr != nil {
			if mcpOwnedByDriver && mcpCfgFile != "" {
				if rmErr := os.Remove(mcpCfgFile); rmErr != nil {
					return nil, fmt.Errorf("claude.stage_static_context: %w (cleanup mcp config: %w)", ctxErr, rmErr)
				}
			}
			return nil, fmt.Errorf("claude.stage_static_context: %w", ctxErr)
		}
		l0File = ctxPath
		l0OwnedByDriver = owned
		args = append(args, "--append-system-prompt-file", l0File)
	}
	args = append(args, d.profile.Args...)

	cleanupStaged := func() {
		if mcpOwnedByDriver {
			removeFileBestEffort(mcpCfgFile)
		}
		if l0OwnedByDriver {
			removeFileBestEffort(l0File)
		}
	}

	runCtx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(runCtx, d.profile.Binary, args...)
	if useStreamInput {
		cmd.Stdin = bytes.NewReader(stdinPayload)
	}
	if spec.Workdir != "" {
		cmd.Dir = spec.Workdir
	}
	cmd.Env = mergeEnv(withoutEnvKeys(os.Environ(), "CLAUDECODE"), d.profile.Env)
	if strings.TrimSpace(spec.PrincipalStateDir) != "" {
		spec.HostClaudeConfigDir = resolveHostClaudeDir(cmd.Env, spec.PrincipalStateDir)
		pinPlaceholders := d.wrap != nil && runtime.GOOS == "linux"
		cfgDir, pErr := preparePrincipalClaudeConfigDir(spec.PrincipalStateDir, cmd.Env, pinPlaceholders)
		if pErr != nil {
			cancel()
			cleanupStaged()
			return nil, fmt.Errorf("claude.principal_config: %w", pErr)
		}
		cmd.Env = mergeEnv(cmd.Env, map[string]string{"CLAUDE_CONFIG_DIR": cfgDir})
	}
	if mode == PermissionReadOnly {
		// Defense-in-depth alongside OS sandbox memory-dir pinning (Seatbelt regex / bwrap --ro-bind).
		cmd.Env = mergeEnv(cmd.Env, map[string]string{"CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1"})
	}
	if len(spec.SecretEnv) > 0 {
		cmd.Env = mergeEnv(cmd.Env, spec.SecretEnv)
	}
	// A headless turn must own its entire lifetime. Detached jobs cannot
	// report back after the process exits or its working directory is released.
	cmd.Env = mergeEnv(cmd.Env, map[string]string{"CLAUDE_CODE_DISABLE_BACKGROUND_TASKS": "1"})
	if d.wrap != nil {
		var err error
		cmd, err = d.wrap(runCtx, cmd, spec, mode == PermissionReadOnly)
		if err != nil {
			cancel()
			cleanupStaged()
			return nil, fmt.Errorf("claude.wrap: %w", err)
		}
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		cleanupStaged()
		return nil, fmt.Errorf("claude.stdout_pipe: %w", err)
	}
	stderr := captureStderr(cmd)
	if err := cmd.Start(); err != nil {
		cancel()
		cleanupStaged()
		return nil, fmt.Errorf("claude.start(%s): %w", d.profile.Binary, err)
	}

	d.mu.Lock()
	d.cancels[spec.RunID] = cancel
	d.mu.Unlock()

	ch := make(chan Event, 64)
	go func() {
		defer close(ch)
		defer cleanupStaged()
		defer func() {
			d.mu.Lock()
			delete(d.cancels, spec.RunID)
			d.mu.Unlock()
		}()

		ch <- Event{
			Kind:       "started",
			Summary:    fmt.Sprintf("claude instance %q started", d.profile.ID),
			OccurredAt: time.Now().UTC(),
		}

		var sawTerminal bool
		ParseClaudeStream(stdout, func(ev Event) {
			if ev.Terminal {
				sawTerminal = true
			}
			ch <- ev
		})

		waitErr := cmd.Wait()
		errText := stderr.text()
		if !sawTerminal {
			if waitErr == nil && runCtx.Err() == nil {
				ch <- Event{Kind: "terminal", Terminal: true, TerminalState: domain.RunStateFailedFatal, ErrorCode: "missing_result", Summary: "执行结束但没有返回结果", ErrorMessage: "执行结束但没有返回结果", OccurredAt: time.Now().UTC()}
				return
			}
			ch <- terminalFromWait(runCtx, waitErr, errText)
		}
	}()
	return &streamHandle{ch: ch}, nil
}

// Send is unsupported in single-turn print mode; follow-ups use ParkedSessionID resume.
func (d *ClaudeDriver) Send(_ context.Context, _, _ string) error {
	return fmt.Errorf("claude print mode uses resume via ParkedSessionID: %w", domain.ErrConflict)
}

// Cancel terminates the running Claude process.
func (d *ClaudeDriver) Cancel(_ context.Context, runID, _ string) error {
	d.mu.Lock()
	cancel, ok := d.cancels[runID]
	d.mu.Unlock()
	if ok {
		cancel()
	}
	return nil
}

// ResolvePermission is a no-op for non-interactive print runs.
func (d *ClaudeDriver) ResolvePermission(_ context.Context, _, _, _, _ string) error { return nil }

// Probe checks whether the Claude binary is installed and reports its version.
func (d *ClaudeDriver) Probe(ctx context.Context) (ProbeResult, error) {
	return probeBinaryVersion(ctx, d.profile.ID, d.profile.Binary, d.profile.Env, "--version")
}

type claudeWireLine struct {
	TaskID       string  `json:"task_id"`
	ToolUseID    string  `json:"tool_use_id"`
	Type         string  `json:"type"`
	Subtype      string  `json:"subtype"`
	SessionID    string  `json:"session_id"`
	Model        string  `json:"model"`
	IsError      bool    `json:"is_error"`
	Result       string  `json:"result"`
	TotalCostUSD float64 `json:"total_cost_usd"`
	Usage        struct {
		InputTokens              int64  `json:"input_tokens"`
		OutputTokens             int64  `json:"output_tokens"`
		CacheReadInputTokens     *int64 `json:"cache_read_input_tokens"`
		CacheCreationInputTokens *int64 `json:"cache_creation_input_tokens"`
	} `json:"usage"`
	Message struct {
		Content []struct {
			Type      string         `json:"type"`
			Text      string         `json:"text"`
			ID        string         `json:"id"`
			Name      string         `json:"name"`
			Input     map[string]any `json:"input"`
			ToolUseID string         `json:"tool_use_id"`
			IsError   bool           `json:"is_error"`
			Content   any            `json:"content"`
		} `json:"content"`
	} `json:"message"`
}

// ParseClaudeStream parses Claude Code `stream-json` NDJSON output into normalized Events.
func ParseClaudeStream(r io.Reader, emit func(Event)) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), maxStreamLineBytes)
	var sessionID string
	var terminal *Event
	pending := make(map[string]struct{})
	detached := make(map[string]struct{})
	toolNameByID := make(map[string]string)
	settled := false
	for scanner.Scan() {
		if settled {
			continue
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg claudeWireLine
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		now := time.Now().UTC()
		if msg.SessionID != "" {
			sessionID = msg.SessionID
		}
		switch msg.Type {
		case "system":
			if msg.TaskID != "" {
				switch msg.Subtype {
				case "task_started":
					if _, background := detached[msg.ToolUseID]; background {
						pending[msg.TaskID] = struct{}{}
					}
				case "task_notification":
					delete(pending, msg.TaskID)
				}
			}
			if msg.Subtype == "" || msg.Subtype == "init" {
				emit(Event{
					Kind:        "progress",
					Summary:     fmt.Sprintf("session %s initialized (model=%s)", sessionID, msg.Model),
					SessionID:   sessionID,
					PayloadJSON: []byte(line),
					OccurredAt:  now,
				})
			}
		case "assistant":
			for _, block := range msg.Message.Content {
				switch block.Type {
				case "text":
					if t := strings.TrimSpace(block.Text); t != "" {
						emit(Event{
							Kind:        "message",
							Summary:     truncateSummary(t),
							SessionID:   sessionID,
							PayloadJSON: []byte(line),
							OccurredAt:  now,
						})
					}
				case "tool_use":
					if block.ID != "" && block.Name != "" {
						toolNameByID[block.ID] = block.Name
					}
					subtaskID := ""
					if block.Name == "Task" || block.Name == "Agent" {
						subtaskID = block.ID
						if background, ok := block.Input["run_in_background"].(bool); ok && background && block.ID != "" {
							detached[block.ID] = struct{}{}
						}
					}
					toolPayload, pErr := json.Marshal(struct {
						Type      string         `json:"type"`
						ID        string         `json:"id,omitempty"`
						Name      string         `json:"name"`
						Input     map[string]any `json:"input,omitempty"`
						SessionID string         `json:"session_id,omitempty"`
					}{
						Type:      "tool_use",
						ID:        block.ID,
						Name:      block.Name,
						Input:     block.Input,
						SessionID: sessionID,
					})
					if pErr != nil {
						toolPayload = []byte(line)
					}
					emit(Event{
						Kind:        "tool_call",
						Summary:     formatClaudeToolSummary(block.Name, block.Input),
						SessionID:   sessionID,
						SubtaskID:   subtaskID,
						PayloadJSON: toolPayload,
						OccurredAt:  now,
					})
				}
			}
		case "user":
			for _, block := range msg.Message.Content {
				if block.Type == "tool_result" && block.IsError {
					name := toolNameByID[block.ToolUseID]
					if name == "" {
						name = "tool"
					}
					errPayload, pErr := json.Marshal(struct {
						Type      string `json:"type"`
						ToolUseID string `json:"tool_use_id,omitempty"`
						ToolName  string `json:"tool_name"`
						IsError   bool   `json:"is_error"`
						Content   any    `json:"content,omitempty"`
						SessionID string `json:"session_id,omitempty"`
					}{
						Type:      "tool_result",
						ToolUseID: block.ToolUseID,
						ToolName:  name,
						IsError:   true,
						Content:   block.Content,
						SessionID: sessionID,
					})
					if pErr != nil {
						errPayload = []byte(line)
					}
					emit(Event{
						Kind:        "tool_error",
						Summary:     formatClaudeToolError(name, block.Content),
						SessionID:   sessionID,
						PayloadJSON: errPayload,
						OccurredAt:  now,
					})
				}
			}
		case "result":
			totalIn := msg.Usage.InputTokens + cacheCount(msg.Usage.CacheReadInputTokens) + cacheCount(msg.Usage.CacheCreationInputTokens)
			read, write := validCacheParts(totalIn, msg.Usage.CacheReadInputTokens, msg.Usage.CacheCreationInputTokens)
			costUSD := msg.TotalCostUSD
			costSource := domain.CostSourceUnknown
			// Claude Code emits per-turn disjoint usage buckets while total_cost_usd may accumulate on --resume.
			// Always mark ClaudeStreamProtocol when usage is present (even if cost==0) so Hub never misclassifies it as legacy.
			usageProto := domain.ClaudeStreamProtocol
			if costUSD > 0 {
				costSource = domain.CostSourceReported
			} else if totalIn > 0 || msg.Usage.OutputTokens > 0 {
				var priced bool
				costUSD, priced = domain.TryEstimateTokenCostUSDWithCache(
					"claude-code", msg.Model,
					totalIn-cacheCount(read)-cacheCount(write), cacheCount(read), cacheCount(write),
					msg.Usage.OutputTokens,
				)
				if priced {
					costSource = domain.CostSourceEstimated
				}
			}
			ev := Event{
				Kind:            "terminal",
				Summary:         truncateSummary(msg.Result),
				SessionID:       sessionID,
				PayloadJSON:     []byte(line),
				Terminal:        true,
				TerminalState:   domain.RunStateSucceeded,
				CacheReadTokens: read, CacheWriteTokens: write,
				UsageProtocol: usageProto,
				CostSource:    costSource,
				TokensIn:      totalIn,
				TokensOut:     msg.Usage.OutputTokens,
				CostUSD:       costUSD,
				OccurredAt:    now,
			}
			if msg.IsError || msg.Subtype == "error" || strings.HasPrefix(msg.Subtype, "error_") {
				code, isQuota, isRate := ClassifyFailure(msg.Result)
				ev.ErrorCode = code
				ev.ErrorMessage = strings.ToValidUTF8(msg.Result, "\uFFFD")
				switch {
				case isQuota:
					ev.TerminalState = domain.RunStateFailedQuota
				case isRate:
					ev.TerminalState = domain.RunStateFailedTransient
				default:
					ev.TerminalState = domain.RunStateFailedFatal
				}
			}
			// Some CLI versions emit an intermediate result before the
			// background notification. Only the final result may close a turn.
			if len(pending) > 0 && ev.TerminalState == domain.RunStateSucceeded {
				ev.TerminalState = domain.RunStateFailedFatal
				ev.ErrorCode = "incomplete_subtask"
				ev.Summary = "子任务尚未回传最终结果，本次执行未完成。"
				ev.ErrorMessage = ev.Summary
				ev.PayloadJSON = nil
				terminal = &ev
				continue
			}
			settled = true
			emit(ev)
		}
	}
	if err := scanner.Err(); err != nil {
		// A child must not block on a full pipe while its owner waits for exit.
		if _, drainErr := io.Copy(io.Discard, r); drainErr != nil && !settled {
			emit(Event{Kind: "progress", Summary: "读取执行输出中断", OccurredAt: time.Now().UTC()})
		}
		if settled {
			return
		}
		emit(Event{Kind: "terminal", Terminal: true, TerminalState: domain.RunStateFailedFatal, SessionID: sessionID, ErrorCode: "incomplete_stream", Summary: "未收到完整的执行结果", ErrorMessage: "读取执行结果失败", OccurredAt: time.Now().UTC()})
		return
	}
	if !settled && terminal != nil {
		emit(*terminal)
	}
}

func effectivePermissionMode(profileMode PermissionMode, spec RunSpec) PermissionMode {
	// Invariant: read-only research/diagnostics can NEVER be relaxed.
	if spec.ReadOnly || spec.PermissionMode == PermissionReadOnly || profileMode == PermissionReadOnly {
		return PermissionReadOnly
	}
	if spec.PermissionMode != "" {
		return spec.PermissionMode
	}
	if profileMode != "" {
		return profileMode
	}
	return PermissionAuto
}

func mergeEnv(base []string, extra map[string]string) []string {
	if len(extra) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(extra))
	for _, entry := range base {
		if k, _, ok := strings.Cut(entry, "="); ok {
			if _, override := extra[k]; override {
				continue
			}
		}
		out = append(out, entry)
	}
	for k, v := range extra {
		out = append(out, k+"="+v)
	}
	return out
}

func formatClaudeToolSummary(name string, input map[string]any) string {
	base := "tool_use: " + name
	if len(input) == 0 {
		return base
	}
	const maxHintRunes = 96
	for _, key := range []string{"command", "file_path", "path", "pattern", "query", "url", "skill", "description", "prompt"} {
		raw, ok := input[key]
		if !ok {
			continue
		}
		s, ok := raw.(string)
		if !ok {
			continue
		}
		compact := strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
		if compact == "" {
			continue
		}
		isPath := key == "file_path" || key == "path"
		if isPath && strings.EqualFold(name, "Read") {
			if lineRange := formatReadLineRange(input); lineRange != "" {
				compact += lineRange
			}
		}
		runes := []rune(compact)
		if len(runes) > maxHintRunes {
			if isPath {
				// Keep the trailing repo/file path (and line range) rather than the long workspace root prefix.
				compact = "…" + string(runes[len(runes)-maxHintRunes:])
			} else {
				compact = string(runes[:maxHintRunes]) + "…"
			}
		}
		return base + " — " + compact
	}
	return base
}

func formatClaudeToolError(name string, rawContent any) string {
	detail := extractClaudeToolResultText(rawContent)
	base := fmt.Sprintf("tool_error: %s [error]", strings.TrimSpace(name))
	if detail == "" {
		return base
	}
	compact := strings.Join(strings.Fields(detail), " ")
	runes := []rune(compact)
	if len(runes) > 120 {
		compact = string(runes[:120]) + "…"
	}
	return base + " — " + compact
}

func extractClaudeToolResultText(raw any) string {
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v)
	case []any:
		var parts []string
		for _, elem := range v {
			m, ok := elem.(map[string]any)
			if !ok {
				continue
			}
			if txt, ok := m["text"].(string); ok && strings.TrimSpace(txt) != "" {
				parts = append(parts, strings.TrimSpace(txt))
			}
		}
		return strings.Join(parts, " ")
	default:
		return ""
	}
}

func formatReadLineRange(input map[string]any) string {
	offset, hasOffset := asPositiveInt(input["offset"])
	limit, hasLimit := asPositiveInt(input["limit"])
	switch {
	case hasOffset && hasLimit:
		return fmt.Sprintf(":L%d+%d", offset, limit)
	case hasOffset:
		return fmt.Sprintf(":L%d", offset)
	case hasLimit:
		return fmt.Sprintf(":+%d", limit)
	default:
		return ""
	}
}

func asPositiveInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, n > 0
	case int64:
		return int(n), n > 0
	case float64:
		iv := int(n)
		return iv, iv > 0
	default:
		return 0, false
	}
}

func terminalFromWait(ctx context.Context, waitErr error, stderr string) Event {
	now := time.Now().UTC()
	if ctx.Err() != nil {
		return Event{
			Kind:          "terminal",
			Summary:       "harness canceled",
			Terminal:      true,
			TerminalState: domain.RunStateCanceled,
			OccurredAt:    now,
		}
	}
	if waitErr == nil {
		return Event{
			Kind:          "terminal",
			Summary:       "harness process exited cleanly",
			Terminal:      true,
			TerminalState: domain.RunStateSucceeded,
			OccurredAt:    now,
		}
	}
	detail := strings.TrimSpace(stderr)
	if detail == "" {
		detail = waitErr.Error()
	}
	code, isQuota, isRate := ClassifyFailure(detail)
	state := domain.RunStateFailedFatal
	switch {
	case isQuota:
		state = domain.RunStateFailedQuota
	case isRate:
		state = domain.RunStateFailedTransient
	}
	summary := summarizeFailureDetail(detail)
	errMsg := strings.ToValidUTF8(detail, "\uFFFD")
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(errMsg)), "warning:") && summary != "" {
		errMsg = summary
	}
	return Event{
		Kind:          "terminal",
		Summary:       summary,
		Terminal:      true,
		TerminalState: state,
		ErrorCode:     code,
		ErrorMessage:  errMsg,
		OccurredAt:    now,
	}
}

func probeBinaryVersion(ctx context.Context, id, binary string, extraEnv map[string]string, args ...string) (ProbeResult, error) {
	path, err := ResolveBinary(binary, nil)
	if err != nil {
		return ProbeResult{HarnessInstanceID: id, Available: false}, nil
	}
	pCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pCtx, path, args...)
	if len(extraEnv) > 0 {
		cmd.Env = mergeEnv(os.Environ(), extraEnv)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return ProbeResult{HarnessInstanceID: id, Available: true, Version: "unknown"}, nil
	}
	return ProbeResult{
		HarnessInstanceID: id,
		Available:         true,
		Version:           strings.TrimSpace(strings.Split(string(out), "\n")[0]),
	}, nil
}

// summarizeFailureDetail extracts a concise (<= 240 rune) failure summary from CLI stderr.
// When stderr opens with a long warning banner before the fatal error line (e.g. Codex's
// untrusted project config warning followed by `Error: ...`), it prefers the fatal error line
// or trailing diagnostic lines instead of truncating away the actual root cause.
func summarizeFailureDetail(detail string) string {
	clean := strings.ToValidUTF8(strings.TrimSpace(detail), "\uFFFD")
	if utf8.RuneCountInString(clean) <= 240 {
		return clean
	}
	lines := strings.Split(clean, "\n")
	var primaryErrors []string
	var secondaryErrors []string
	var nonEmpty []string
	for _, raw := range lines {
		ln := strings.TrimSpace(raw)
		if ln == "" {
			continue
		}
		nonEmpty = append(nonEmpty, ln)
		lower := strings.ToLower(ln)
		switch {
		case strings.HasPrefix(lower, "error:") ||
			strings.HasPrefix(lower, "fatal:") ||
			strings.HasPrefix(lower, "panic:") ||
			strings.HasPrefix(lower, "bwrap:"):
			primaryErrors = append(primaryErrors, ln)
		case strings.Contains(lower, "read-only file system") ||
			strings.Contains(lower, "permission denied"):
			secondaryErrors = append(secondaryErrors, ln)
		}
	}
	if len(primaryErrors) > 0 {
		return truncateSummary(strings.Join(primaryErrors, " | "))
	}
	if len(secondaryErrors) > 0 {
		return truncateSummary(strings.Join(secondaryErrors, " | "))
	}
	if len(nonEmpty) > 1 {
		tail := nonEmpty[len(nonEmpty)-1]
		if len(nonEmpty) >= 2 && utf8.RuneCountInString(tail) < 120 {
			tail = nonEmpty[len(nonEmpty)-2] + " | " + tail
		}
		return truncateSummary(tail)
	}
	return truncateSummary(clean)
}

func truncateSummary(s string) string {
	s = strings.ToValidUTF8(strings.TrimSpace(s), "\uFFFD")
	if utf8.RuneCountInString(s) <= 240 {
		return s
	}
	var b strings.Builder
	b.Grow(244)
	n := 0
	for _, r := range s {
		if n >= 240 {
			break
		}
		b.WriteRune(r)
		n++
	}
	b.WriteString("...")
	return b.String()
}

func stageClaudeMCPConfig(runDir, mcpURL, mcpToken string) (string, bool, error) {
	payload, err := json.Marshal(map[string]any{
		"mcpServers": map[string]any{
			"alex": map[string]any{
				"type": "http",
				"url":  mcpURL,
				"headers": map[string]string{
					"Authorization": "Bearer " + mcpToken,
				},
			},
		},
	})
	if err != nil {
		return "", false, err
	}
	if strings.TrimSpace(runDir) != "" {
		dir := filepath.Join(runDir, "mcp")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", false, err
		}
		target := filepath.Join(dir, "mcp-config.json")
		if err := os.WriteFile(target, payload, 0o600); err != nil {
			return "", false, err
		}
		return target, false, nil
	}
	f, err := os.CreateTemp("", "alex-mcp-*.json")
	if err != nil {
		return "", false, err
	}
	name := f.Name()
	if err := f.Chmod(0o600); err != nil {
		return "", false, errors.Join(err, f.Close(), os.Remove(name))
	}
	if _, err := f.Write(payload); err != nil {
		return "", false, errors.Join(err, f.Close(), os.Remove(name))
	}
	if err := f.Close(); err != nil {
		return "", false, errors.Join(err, os.Remove(name))
	}
	return name, true, nil
}

func stageStaticContextFile(runDir, content string) (string, bool, error) {
	if strings.TrimSpace(runDir) != "" {
		dir := filepath.Join(runDir, "context")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", false, err
		}
		target := filepath.Join(dir, "alex-l0.md")
		if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
			return "", false, err
		}
		return target, false, nil
	}
	f, err := os.CreateTemp("", "alex-l0-*.md")
	if err != nil {
		return "", false, err
	}
	name := f.Name()
	if err := f.Chmod(0o600); err != nil {
		return "", false, errors.Join(err, f.Close(), os.Remove(name))
	}
	if _, err := f.WriteString(content); err != nil {
		return "", false, errors.Join(err, f.Close(), os.Remove(name))
	}
	if err := f.Close(); err != nil {
		return "", false, errors.Join(err, os.Remove(name))
	}
	return name, true, nil
}

func removeFileBestEffort(path string) {
	if path == "" {
		return
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return
	}
}
