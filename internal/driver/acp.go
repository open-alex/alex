package driver

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

// ACPDriver implements the Agent Client Protocol (JSON-RPC 2.0 over stdio),
// supporting `agy acp` and any ACP-compliant coding CLI.
type ACPDriver struct {
	profile InstanceProfile
	wrap    ExecWrapper

	mu     sync.Mutex // guards active
	active map[string]*acpRunState
}

type acpRunState struct {
	cancel      context.CancelFunc
	sessionID   atomic.Value // stores string
	stdin       io.WriteCloser
	closeOnce   sync.Once
	writeMu     sync.Mutex // guards stdin writes
	permMu      sync.Mutex // guards pendingPerm
	pendingPerm map[string]chan string
}

func (s *acpRunState) registerPermWaiter(reqID string) chan string {
	ch := make(chan string, 1)
	s.permMu.Lock()
	if s.pendingPerm == nil {
		s.pendingPerm = make(map[string]chan string)
	}
	s.pendingPerm[reqID] = ch
	s.permMu.Unlock()
	return ch
}

func (s *acpRunState) clearPermWaiter(reqID string) {
	s.permMu.Lock()
	delete(s.pendingPerm, reqID)
	s.permMu.Unlock()
}

func (s *acpRunState) resolvePermWaiter(reqID, optionID string) bool {
	s.permMu.Lock()
	ch, ok := s.pendingPerm[reqID]
	if ok {
		delete(s.pendingPerm, reqID)
	}
	s.permMu.Unlock()
	if ok {
		select {
		case ch <- optionID:
		default:
		}
	}
	return ok
}

func (s *acpRunState) setSessionID(id string) {
	s.sessionID.Store(id)
}

func (s *acpRunState) getSessionID() string {
	v, ok := s.sessionID.Load().(string)
	if !ok {
		return ""
	}
	return v
}

func (s *acpRunState) closeStdin() error {
	var err error
	s.closeOnce.Do(func() {
		if s.stdin != nil {
			err = s.stdin.Close()
		}
	})
	return err
}

// NewACPDriver creates an ACP HarnessDriver (defaults to `agy acp` when Kind == "agy").
func NewACPDriver(profile InstanceProfile, wrap ExecWrapper) *ACPDriver {
	if profile.Binary == "" && profile.Kind == "agy" {
		profile.Binary = "agy"
	}
	if len(profile.Args) == 0 && profile.Kind == "agy" {
		profile.Args = []string{"acp"}
	}
	return &ACPDriver{
		profile: profile,
		wrap:    wrap,
		active:  make(map[string]*acpRunState),
	}
}

// Start launches the ACP stdio server, performs initialize -> session/new -> session/prompt,
// and streams normalized Events until completion.
func (d *ACPDriver) Start(ctx context.Context, spec RunSpec) (Handle, error) {
	if spec.Model == "" {
		spec.Model = strings.TrimSpace(d.profile.DefaultModel)
	}
	if err := domain.ValidateModelName(spec.Model); err != nil {
		return nil, fmt.Errorf("acp.invalid_model: %w", err)
	}
	if spec.ReasoningEffort == "" {
		spec.ReasoningEffort = strings.TrimSpace(d.profile.DefaultEffort)
	}
	if err := domain.ValidateReasoningEffort(spec.ReasoningEffort); err != nil {
		return nil, fmt.Errorf("acp.invalid_effort: %w", err)
	}

	args := make([]string, 0, len(d.profile.Args)+2)
	args = append(args, d.profile.Args...)
	mode := effectivePermissionMode(d.profile.PermissionMode, spec)
	if d.profile.Kind == "agy" && mode == PermissionFullAccess {
		args = append(args, "--dangerously-skip-permissions")
	}

	runCtx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(runCtx, d.profile.Binary, args...)
	if spec.Workdir != "" {
		cmd.Dir = spec.Workdir
	}
	cmd.Env = mergeEnv(os.Environ(), d.profile.Env)
	if len(spec.SecretEnv) > 0 {
		cmd.Env = mergeEnv(cmd.Env, spec.SecretEnv)
	}
	if d.wrap != nil {
		var err error
		cmd, err = d.wrap(runCtx, cmd, spec, mode == PermissionReadOnly)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("acp.wrap: %w", err)
		}
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("acp.stdin_pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("acp.stdout_pipe: %w", err)
	}
	stderr := captureStderr(cmd)
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("acp.start(%s): %w", d.profile.Binary, err)
	}

	state := &acpRunState{
		cancel: cancel,
		stdin:  stdin,
	}
	d.mu.Lock()
	d.active[spec.RunID] = state
	d.mu.Unlock()

	ch := make(chan Event, 64)
	go func() {
		defer close(ch)
		defer func() {
			if closeErr := state.closeStdin(); closeErr != nil {
				obs.Logger(runCtx).Debug("acp stdin close", "err", closeErr)
			}
			d.mu.Lock()
			delete(d.active, spec.RunID)
			d.mu.Unlock()
		}()

		ch <- Event{
			Kind:       "started",
			Summary:    fmt.Sprintf("acp instance %q started", d.profile.ID),
			OccurredAt: time.Now().UTC(),
		}

		err := runACPSession(runCtx, state, stdout, spec, mode, func(ev Event) {
			ch <- ev
		})
		if closeErr := state.closeStdin(); closeErr != nil {
			obs.Logger(runCtx).Debug("acp stdin close after session", "err", closeErr)
		}
		waitErr := cmd.Wait()
		errText := stderr.text()
		if err != nil {
			detail := err.Error()
			if errText != "" {
				detail += " (" + errText + ")"
			}
			ch <- terminalFromWait(runCtx, fmt.Errorf("%s", detail), detail)
		} else if waitErr != nil && runCtx.Err() != nil {
			ch <- terminalFromWait(runCtx, waitErr, errText)
		}
	}()
	return &streamHandle{ch: ch}, nil
}

// Send is reserved for multi-turn ACP prompt injection.
func (d *ACPDriver) Send(_ context.Context, _, _ string) error {
	return fmt.Errorf("acp send not active in single-prompt mode: %w", domain.ErrConflict)
}

// Cancel sends a best-effort ACP `session/cancel` without risking deadlock and cancels the subprocess context.
func (d *ACPDriver) Cancel(ctx context.Context, runID, _ string) error {
	d.mu.Lock()
	st, ok := d.active[runID]
	d.mu.Unlock()
	if !ok {
		return nil
	}
	if sid := st.getSessionID(); sid != "" {
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := sendACPJSON(st, map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/cancel",
				"params":  map[string]any{"sessionId": sid},
			}); err != nil {
				obs.Logger(ctx).Debug("acp cancel notification failed", "err", err)
			}
		}()
		select {
		case <-done:
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
	st.cancel()
	return nil
}

// ResolvePermission delivers a human Gate choice to a paused ACP `session/request_permission` prompt.
func (d *ACPDriver) ResolvePermission(_ context.Context, runID, requestID, option, _ string) error {
	d.mu.Lock()
	st, ok := d.active[runID]
	d.mu.Unlock()
	if !ok {
		return nil
	}
	st.resolvePermWaiter(requestID, option)
	return nil
}

// Probe checks whether the ACP binary (e.g. `agy`) is installed.
func (d *ACPDriver) Probe(ctx context.Context) (ProbeResult, error) {
	return probeBinaryVersion(ctx, d.profile.ID, d.profile.Binary, d.profile.Env, "--version")
}

type acpWireMessage struct {
	JSONRPC string         `json:"jsonrpc"`
	ID      any            `json:"id,omitempty"`
	Method  string         `json:"method,omitempty"`
	Params  map[string]any `json:"params,omitempty"`
	Result  map[string]any `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func runACPSession(
	ctx context.Context,
	st *acpRunState,
	stdout io.Reader,
	spec RunSpec,
	mode PermissionMode,
	emit func(Event),
) error {
	var nextID atomic.Int64
	sendReq := func(method string, params map[string]any) (int64, error) {
		id := nextID.Add(1)
		err := sendACPJSON(st, map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  method,
			"params":  params,
		})
		return id, err
	}

	initID, err := sendReq("initialize", map[string]any{
		"protocolVersion": 1,
		"clientInfo":      map[string]any{"name": "alex", "version": "0.1.0"},
	})
	if err != nil {
		return fmt.Errorf("acp.initialize: %w", err)
	}

	var (
		newSessID  int64
		setModelID int64
		promptID   int64
		sessionID  string
		fullOutput strings.Builder
		lastInTok  int64
		lastOutTok int64
	)
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), maxStreamLineBytes)

	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg acpWireMessage
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}

		// Handle server-initiated notifications and permission requests.
		if msg.Method != "" {
			switch msg.Method {
			case "session/update":
				if ev, ok := ParseACPNotification(sessionID, msg.Params, []byte(line)); ok {
					if ev.Kind == "message" && ev.Summary != "" {
						fullOutput.WriteString(ev.Summary)
					}
					if ev.TokensIn > 0 || ev.TokensOut > 0 {
						// usage_update can repeat a snapshot. Only the prompt result settles usage.
						lastInTok, lastOutTok = ev.TokensIn, ev.TokensOut
						ev.TokensIn, ev.TokensOut, ev.CostUSD = 0, 0, 0
					}
					emit(ev)
				}
			case "session/request_permission":
				var optionID string
				if mode == PermissionAsk {
					reqID := fmt.Sprintf("acp-perm-%v", msg.ID)
					waitCh := st.registerPermWaiter(reqID)
					emit(Event{
						Kind:      "permission_request",
						Summary:   extractACPPermissionSummary(msg.Params),
						SessionID: sessionID,
						PermissionRequest: &PermissionPrompt{
							RequestID: reqID,
							ToolName:  extractACPPermissionTool(msg.Params),
							Summary:   extractACPPermissionSummary(msg.Params),
							Options:   extractACPPermissionOptions(msg.Params),
						},
						PayloadJSON: []byte(line),
						OccurredAt:  time.Now().UTC(),
					})
					select {
					case chosen := <-waitCh:
						optionID = chosen
					case <-ctx.Done():
						st.clearPermWaiter(reqID)
						return ctx.Err()
					}
					if optionID == "" {
						optionID = SelectACPPermissionOption(msg.Params, false)
					}
				} else {
					allow := mode == PermissionFullAccess || mode == PermissionAuto
					optionID = SelectACPPermissionOption(msg.Params, allow)
				}
				if sendErr := sendACPJSON(st, map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result":  map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": optionID}},
				}); sendErr != nil {
					return fmt.Errorf("acp.reply_permission: %w", sendErr)
				}
			}
			continue
		}

		// Match responses to our outstanding RPC IDs.
		respID := numericID(msg.ID)
		if msg.Error != nil {
			// Best-effort optional model selection: if the ACP server rejects session/set_model,
			// proceed with the default session model rather than aborting the run.
			if setModelID != 0 && respID == setModelID {
				obs.Logger(ctx).Warn("acp session/set_model unsupported or rejected; continuing with default model", "model", spec.Model, "err", msg.Error.Message)
				promptID, err = sendReq("session/prompt", map[string]any{
					"sessionId": sessionID,
					"prompt":    []map[string]any{{"type": "text", "text": buildACPPromptText(spec)}},
				})
				if err != nil {
					return fmt.Errorf("acp.session_prompt: %w", err)
				}
				continue
			}
			code, isQuota, isRate := ClassifyFailure(msg.Error.Message)
			state := domain.RunStateFailedFatal
			switch {
			case isQuota:
				state = domain.RunStateFailedQuota
			case isRate:
				state = domain.RunStateFailedTransient
			}
			emit(Event{
				Kind:          "terminal",
				Summary:       truncateSummary(msg.Error.Message),
				SessionID:     sessionID,
				PayloadJSON:   []byte(line),
				Terminal:      true,
				TerminalState: state,
				ErrorCode:     code,
				ErrorMessage:  msg.Error.Message,
				OccurredAt:    time.Now().UTC(),
			})
			return nil
		}

		switch respID {
		case initID:
			cwd := spec.Workdir
			if cwd == "" {
				if wd, wdErr := os.Getwd(); wdErr == nil {
					cwd = wd
				}
			}
			mcpServers := []any{}
			if spec.MCPURL != "" && spec.MCPToken != "" {
				mcpServers = []any{
					map[string]any{
						"type": "http",
						"name": "alex",
						"url":  spec.MCPURL,
						"headers": []map[string]string{
							{"name": "Authorization", "value": "Bearer " + spec.MCPToken},
						},
					},
				}
			}
			newSessID, err = sendReq("session/new", map[string]any{
				"cwd":        cwd,
				"mcpServers": mcpServers,
			})
			if err != nil {
				return fmt.Errorf("acp.session_new: %w", err)
			}
		case newSessID:
			if sid, ok := msg.Result["sessionId"].(string); ok {
				sessionID = sid
				st.setSessionID(sid)
			}
			emit(Event{
				Kind:       "progress",
				Summary:    "acp session created: " + sessionID,
				SessionID:  sessionID,
				OccurredAt: time.Now().UTC(),
			})
			targetModel := resolveACPModelID(spec.Model, spec.ReasoningEffort)
			if targetModel != "" {
				setModelID, err = sendReq("session/set_model", map[string]any{
					"sessionId": sessionID,
					"modelId":   targetModel,
				})
				if err != nil {
					return fmt.Errorf("acp.session_set_model: %w", err)
				}
			} else {
				promptID, err = sendReq("session/prompt", map[string]any{
					"sessionId": sessionID,
					"prompt":    []map[string]any{{"type": "text", "text": buildACPPromptText(spec)}},
				})
				if err != nil {
					return fmt.Errorf("acp.session_prompt: %w", err)
				}
			}
		case setModelID:
			if setModelID != 0 {
				promptID, err = sendReq("session/prompt", map[string]any{
					"sessionId": sessionID,
					"prompt":    []map[string]any{{"type": "text", "text": buildACPPromptText(spec)}},
				})
				if err != nil {
					return fmt.Errorf("acp.session_prompt: %w", err)
				}
			}
		case promptID:
			summary := strings.TrimSpace(fullOutput.String())
			if summary == "" {
				summary = "acp prompt completed"
			}
			inTok, outTok, rawRead, rawWrite := parseACPPromptUsageDetailed(msg.Result)
			if usage, ok := msg.Result["usage"].(map[string]any); !ok || usage["inputTokens"] == nil && usage["outputTokens"] == nil {
				inTok, outTok = lastInTok, lastOutTok
			}
			read, write := validCacheParts(inTok, rawRead, rawWrite)
			uncachedIn := inTok - cacheCount(read) - cacheCount(write)
			costUSD, priced := domain.TryEstimateTokenCostUSDWithCache("acp", spec.Model, uncachedIn, cacheCount(read), cacheCount(write), outTok)
			costSource := domain.CostSourceUnknown
			if priced {
				costSource = domain.CostSourceEstimated
			}
			emit(Event{
				Kind:             "terminal",
				Summary:          truncateSummary(summary),
				SessionID:        sessionID,
				PayloadJSON:      []byte(line),
				Terminal:         true,
				TerminalState:    domain.RunStateSucceeded,
				UsageProtocol:    "prompt",
				CostSource:       costSource,
				CacheReadTokens:  read,
				CacheWriteTokens: write,
				TokensIn:         inTok,
				TokensOut:        outTok,
				CostUSD:          costUSD,
				OccurredAt:       time.Now().UTC(),
			})
			return nil
		}
	}
	return scanner.Err()
}

// SelectACPPermissionOption picks the concrete optionId from an ACP `session/request_permission`
// params payload by matching its declared `kind` (e.g. agy sends optionId="allow" with kind="allow_once").
func SelectACPPermissionOption(params map[string]any, allow bool) string {
	fallback := "reject_once"
	if allow {
		fallback = "allow_once"
	}
	rawOpts, ok := params["options"].([]any)
	if !ok || len(rawOpts) == 0 {
		return fallback
	}
	wantKinds := []string{"reject_once", "reject_always"}
	wantSub := "deny"
	if allow {
		wantKinds = []string{"allow_once", "allow_always"}
		wantSub = "allow"
	}
	for _, item := range rawOpts {
		opt, ok := item.(map[string]any)
		if !ok {
			continue
		}
		optID := strField(opt, "optionId")
		kind := strField(opt, "kind")
		if optID == "" {
			continue
		}
		if slices.Contains(wantKinds, kind) {
			return optID
		}
	}
	for _, item := range rawOpts {
		opt, ok := item.(map[string]any)
		if !ok {
			continue
		}
		optID := strField(opt, "optionId")
		if optID != "" && strings.Contains(strings.ToLower(optID), wantSub) {
			return optID
		}
	}
	return fallback
}

func extractACPPermissionOptions(params map[string]any) []PermissionOption {
	rawOpts, ok := params["options"].([]any)
	if !ok || len(rawOpts) == 0 {
		return []PermissionOption{
			{ID: "allow_once", Label: "Allow Once", Kind: "allow_once"},
			{ID: "reject_once", Label: "Deny", Kind: "reject_once"},
		}
	}
	out := make([]PermissionOption, 0, len(rawOpts))
	for _, item := range rawOpts {
		opt, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id := strField(opt, "optionId")
		if id == "" {
			continue
		}
		label := strField(opt, "name")
		if label == "" {
			label = id
		}
		out = append(out, PermissionOption{
			ID:    id,
			Label: label,
			Kind:  strField(opt, "kind"),
		})
	}
	return out
}

func extractACPPermissionTool(params map[string]any) string {
	if tc, ok := params["toolCall"].(map[string]any); ok {
		if title := strField(tc, "title"); title != "" {
			return title
		}
		if id := strField(tc, "toolCallId"); id != "" {
			return id
		}
	}
	return "tool_permission"
}

func extractACPPermissionSummary(params map[string]any) string {
	tool := extractACPPermissionTool(params)
	if tc, ok := params["toolCall"].(map[string]any); ok {
		if raw, ok := tc["rawInput"].(map[string]any); ok && len(raw) > 0 {
			if encoded, err := json.Marshal(raw); err == nil {
				return fmt.Sprintf("Approve %s: %s", tool, truncateSummary(string(encoded)))
			}
		}
	}
	return "Approve tool execution: " + tool
}

// ParseACPPromptUsage extracts (inputTokens, outputTokens) from an ACP `session/prompt` result map.
func ParseACPPromptUsage(result map[string]any) (int64, int64) {
	inTok, outTok, _, _ := parseACPPromptUsageDetailed(result)
	return inTok, outTok
}

func buildACPPromptText(spec RunSpec) string {
	promptText := AppendAttachmentManifest(spec.Prompt, spec.Attachments, len(spec.Attachments) > 0)
	if l0 := strings.TrimSpace(spec.StaticContextMarkdown); l0 != "" {
		return l0 + "\n\n---\n\n" + promptText
	}
	return promptText
}

func parseACPPromptUsageDetailed(result map[string]any) (int64, int64, *int64, *int64) {
	if result == nil {
		return 0, 0, nil, nil
	}
	usage, ok := result["usage"].(map[string]any)
	if !ok {
		return 0, 0, nil, nil
	}
	var inTok, outTok int64
	if v, ok := usage["inputTokens"].(float64); ok {
		inTok = int64(v)
	}
	if v, ok := usage["outputTokens"].(float64); ok {
		outTok = int64(v)
	}
	var read, write *int64
	for _, k := range []string{"cacheReadTokens", "cache_read_tokens", "cacheReadInputTokens", "cachedInputTokens"} {
		if v, ok := usage[k].(float64); ok {
			val := int64(v)
			read = &val
			break
		}
	}
	for _, k := range []string{"cacheWriteTokens", "cache_write_tokens", "cacheCreationInputTokens"} {
		if v, ok := usage[k].(float64); ok {
			val := int64(v)
			write = &val
			break
		}
	}
	return inTok, outTok, read, write
}

// ParseACPNotification converts an ACP `session/update` params map into a normalized Event.
func ParseACPNotification(sessionID string, params map[string]any, raw []byte) (Event, bool) {
	if params == nil {
		return Event{}, false
	}
	if sid, ok := params["sessionId"].(string); ok && sid != "" {
		sessionID = sid
	}
	upd, ok := params["update"].(map[string]any)
	if !ok {
		return Event{}, false
	}
	kind := strField(upd, "sessionUpdate")
	now := time.Now().UTC()

	switch kind {
	case "agent_message_chunk":
		text := extractACPContentText(upd)
		if text == "" {
			return Event{}, false
		}
		return Event{
			Kind:        "message",
			Summary:     truncateSummary(text),
			SessionID:   sessionID,
			PayloadJSON: raw,
			OccurredAt:  now,
		}, true
	case "tool_call":
		title := strField(upd, "title")
		if title == "" {
			title = strField(upd, "toolCallId")
		}
		subtaskID := strField(upd, "subagentId")
		return Event{
			Kind:        "tool_call",
			Summary:     "tool: " + truncateSummary(title),
			SessionID:   sessionID,
			SubtaskID:   subtaskID,
			PayloadJSON: raw,
			OccurredAt:  now,
		}, true
	case "tool_call_update":
		title := strField(upd, "title")
		if title == "" {
			title = strField(upd, "toolCallId")
		}
		subtaskID := strField(upd, "subagentId")
		status := strings.ToLower(strField(upd, "status"))
		evKind := "progress"
		summary := "tool: " + truncateSummary(title)
		if status == "failed" || status == "error" {
			evKind = "tool_error"
			summary = "tool_error: " + truncateSummary(title) + " [error]"
		} else if status != "" {
			summary = fmt.Sprintf("tool: %s [%s]", truncateSummary(title), status)
		}
		return Event{
			Kind:        evKind,
			Summary:     summary,
			SessionID:   sessionID,
			SubtaskID:   subtaskID,
			PayloadJSON: raw,
			OccurredAt:  now,
		}, true
	case "usage_update":
		var inTok, outTok, used, size int64
		if v, ok := upd["inputTokens"].(float64); ok {
			inTok = int64(v)
		}
		if v, ok := upd["outputTokens"].(float64); ok {
			outTok = int64(v)
		}
		if v, ok := upd["used"].(float64); ok {
			used = int64(v)
		}
		if v, ok := upd["size"].(float64); ok {
			size = int64(v)
		}
		if inTok == 0 && outTok == 0 {
			if used == 0 {
				return Event{}, false
			}
			return Event{
				Kind:        "progress",
				Summary:     fmt.Sprintf("context usage: %d/%d tokens", used, size),
				SessionID:   sessionID,
				PayloadJSON: raw,
				OccurredAt:  now,
			}, true
		}
		return Event{
			Kind:        "progress",
			Summary:     fmt.Sprintf("usage update: in=%d out=%d", inTok, outTok),
			SessionID:   sessionID,
			TokensIn:    inTok,
			TokensOut:   outTok,
			PayloadJSON: raw,
			OccurredAt:  now,
		}, true
	default:
		return Event{}, false
	}
}

func extractACPContentText(upd map[string]any) string {
	content, ok := upd["content"].(map[string]any)
	if !ok {
		return ""
	}
	return strings.TrimSpace(strField(content, "text"))
}

func strField(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return s
}

func sendACPJSON(st *acpRunState, msg any) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	_, err = st.stdin.Write(raw)
	return err
}

func resolveACPModelID(model, _ string) string {
	return strings.TrimSpace(model)
}

func numericID(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	default:
		return -1
	}
}
