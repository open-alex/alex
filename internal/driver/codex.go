package driver

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// CodexDriver drives Codex CLI via `codex exec --json`.
type CodexDriver struct {
	profile InstanceProfile
	wrap    ExecWrapper

	mu             sync.Mutex // guards cancels and probed executable identity
	probedInfo     os.FileInfo
	probedVerified bool
	cancels        map[string]context.CancelFunc
}

// NewCodexDriver creates a HarnessDriver for a Codex CLI instance profile.
func NewCodexDriver(profile InstanceProfile, wrap ExecWrapper) *CodexDriver {
	if profile.Binary == "" {
		profile.Binary = "codex"
	}
	return &CodexDriver{
		profile: profile,
		wrap:    wrap,
		cancels: make(map[string]context.CancelFunc),
	}
}

// Start executes Codex in structured JSONL mode and emits normalized Events.
func (d *CodexDriver) Start(ctx context.Context, spec RunSpec) (Handle, error) {
	model := strings.TrimSpace(spec.Model)
	if model == "" {
		model = strings.TrimSpace(d.profile.DefaultModel)
	}
	if err := domain.ValidateModelName(model); err != nil {
		return nil, fmt.Errorf("codex.invalid_model: %w", err)
	}
	effort := strings.TrimSpace(spec.ReasoningEffort)
	if effort == "" {
		effort = strings.TrimSpace(d.profile.DefaultEffort)
	}
	if err := domain.ValidateReasoningEffort(effort); err != nil {
		return nil, fmt.Errorf("codex.invalid_effort: %w", err)
	}
	if effort == "max" {
		// Codex's highest reasoning tier is xhigh.
		effort = "xhigh"
	}

	args := make([]string, 0, 18+len(d.profile.Args))
	args = append(args, "exec", "--json", "--skip-git-repo-check")
	if model != "" {
		args = append(args, "-m", model)
	}
	if effort != "" {
		args = append(args, "-c", "model_reasoning_effort="+effort)
	}
	if spec.Workdir != "" {
		args = append(args, "-C", spec.Workdir)
	}
	mode := effectivePermissionMode(d.profile.PermissionMode, spec)
	if d.wrap != nil {
		// Alex's outer OS sandbox (Seatbelt/bwrap) already enforces physical path & read-only
		// confinement. Disable Codex's inner Seatbelt to avoid macOS nested sandbox_init EPERM.
		args = append(args, "--dangerously-bypass-approvals-and-sandbox")
	} else {
		switch mode {
		case PermissionReadOnly:
			args = append(args, "-s", "read-only")
		case PermissionAuto, PermissionAsk:
			args = append(args, "-s", "workspace-write")
		case PermissionFullAccess:
			args = append(args, "-s", "danger-full-access")
		}
	}
	if mode == PermissionReadOnly {
		// Disable Codex auto-memory in ReadOnly runs (preventing ReadOnly turns from persisting
		// auto-loaded memories while allowing StateRuntime::init to open its schema and proceed
		// to thread_history_1.sqlite required by `codex exec resume`).
		args = append(args, "-c", "features.memories=false")
	}
	if spec.MCPURL != "" && spec.MCPToken != "" {
		args = append(args,
			"-c", fmt.Sprintf("mcp_servers.alex.url=%q", spec.MCPURL),
			"-c", `mcp_servers.alex.bearer_token_env_var="ALEX_MCP_TOKEN"`,
		)
	}
	if l0 := strings.TrimSpace(spec.StaticContextMarkdown); l0 != "" {
		// Mirror to RunDir/context/alex-l0.md when RunDir is present for clean single-root auditability,
		// and pass natively via Codex's `developer_instructions` TOML config override.
		if strings.TrimSpace(spec.RunDir) != "" {
			ctxDir := filepath.Join(spec.RunDir, "context")
			if mkErr := os.MkdirAll(ctxDir, 0o700); mkErr == nil {
				if wErr := os.WriteFile(filepath.Join(ctxDir, "alex-l0.md"), []byte(l0), 0o600); wErr != nil {
					// Best-effort audit mirror; CLI still receives developer_instructions directly.
					args = append(args, "-c", "developer_instructions="+encodeTOMLBasicString(l0))
					goto afterCodexL0
				}
			}
		}
		args = append(args, "-c", "developer_instructions="+encodeTOMLBasicString(l0))
	}
afterCodexL0:
	promptText := AppendAttachmentManifest(spec.Prompt, spec.Attachments, len(spec.Attachments) > 0)
	imgPaths := stagedImagePaths(spec.Attachments)
	args = append(args, d.profile.Args...)
	if spec.ParkedSessionID != "" {
		args = append(args, "resume")
		for _, img := range imgPaths {
			args = append(args, "-i", img)
		}
		args = append(args, spec.ParkedSessionID, promptText)
	} else {
		for _, img := range imgPaths {
			args = append(args, "-i", img)
		}
		args = append(args, promptText)
	}

	runCtx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(runCtx, d.profile.Binary, args...)
	if spec.Workdir != "" {
		cmd.Dir = spec.Workdir
	}
	cmd.Env = mergeEnv(os.Environ(), d.profile.Env)
	if strings.TrimSpace(spec.PrincipalStateDir) != "" {
		spec.HostCodexHome = resolveHostCodexDir(cmd.Env, spec.PrincipalStateDir)
		pinPlaceholders := d.wrap != nil && runtime.GOOS == "linux"
		codexHome, hErr := preparePrincipalCodexHome(spec.PrincipalStateDir, cmd.Env, pinPlaceholders)
		if hErr != nil {
			cancel()
			return nil, fmt.Errorf("codex.principal_home: %w", hErr)
		}
		if mode == PermissionReadOnly {
			// Purge any stale memories_*.sqlite* strictly via os.OpenRoot before ReadOnly runs so no
			// persisted memory rows can carry across turns even if Codex initializes an empty schema.
			SanitizePrincipalStateDir(spec.PrincipalStateDir, true)
		}
		cmd.Env = mergeEnv(cmd.Env, map[string]string{"CODEX_HOME": codexHome})
	} else if mode == PermissionReadOnly && strings.TrimSpace(spec.RunDir) != "" {
		if ephemeralHome, hErr := stageReadOnlyCodexHome(filepath.Join(spec.RunDir, "tmp"), cmd.Env); hErr == nil && ephemeralHome != "" {
			cmd.Env = mergeEnv(cmd.Env, map[string]string{"CODEX_HOME": ephemeralHome})
		}
	}
	if len(spec.SecretEnv) > 0 {
		cmd.Env = mergeEnv(cmd.Env, spec.SecretEnv)
	}
	if spec.MCPURL != "" && spec.MCPToken != "" {
		cmd.Env = mergeEnv(cmd.Env, map[string]string{"ALEX_MCP_TOKEN": spec.MCPToken})
	}
	if d.wrap != nil {
		var err error
		cmd, err = d.wrap(runCtx, cmd, spec, mode == PermissionReadOnly)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("codex.wrap: %w", err)
		}
	}

	protocol := d.resolveUsageProtocol(ctx)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("codex.stdout_pipe: %w", err)
	}
	stderr := captureStderr(cmd)
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("codex.start(%s): %w", d.profile.Binary, err)
	}

	d.mu.Lock()
	d.cancels[spec.RunID] = cancel
	d.mu.Unlock()

	ch := make(chan Event, 64)
	go func() {
		defer close(ch)
		defer func() {
			d.mu.Lock()
			delete(d.cancels, spec.RunID)
			d.mu.Unlock()
		}()

		ch <- Event{
			Kind:       "started",
			Summary:    fmt.Sprintf("codex instance %q started", d.profile.ID),
			OccurredAt: time.Now().UTC(),
		}

		var sawTerminal bool
		parseCodexStreamWithModel(stdout, spec.Model, func(ev Event) {
			if ev.Terminal {
				sawTerminal = true
				if ev.Kind == "terminal" && ev.TerminalState == domain.RunStateSucceeded {
					ev.UsageProtocol = protocol
				}
			}
			ch <- ev
		})

		waitErr := cmd.Wait()
		errText := stderr.text()
		if !sawTerminal {
			ch <- terminalFromWait(runCtx, waitErr, errText)
		}
	}()
	return &streamHandle{ch: ch}, nil
}

// Send is unsupported in codex exec single-turn mode; follow-ups resume via ParkedSessionID.
func (d *CodexDriver) Send(_ context.Context, _, _ string) error {
	return fmt.Errorf("codex exec uses resume via ParkedSessionID: %w", domain.ErrConflict)
}

// Cancel terminates the running Codex process.
func (d *CodexDriver) Cancel(_ context.Context, runID, _ string) error {
	d.mu.Lock()
	cancel, ok := d.cancels[runID]
	d.mu.Unlock()
	if ok {
		cancel()
	}
	return nil
}

// ResolvePermission is a no-op for non-interactive codex exec runs.
func (d *CodexDriver) ResolvePermission(_ context.Context, _, _, _, _ string) error { return nil }

// Probe verifies Codex CLI availability.
func (d *CodexDriver) Probe(ctx context.Context) (ProbeResult, error) {
	res, err := probeBinaryVersion(ctx, d.profile.ID, d.profile.Binary, d.profile.Env, "--version")
	var probedInfo os.FileInfo
	if resolved, rErr := ResolveBinary(d.profile.Binary, nil); rErr == nil {
		if info, statErr := os.Stat(resolved); statErr == nil {
			probedInfo = info
		}
	}
	verified := err == nil && isVerifiedCumulativeCodexVersion(res.Version)
	d.mu.Lock()
	d.probedInfo = probedInfo
	d.probedVerified = verified
	d.mu.Unlock()
	return res, err
}

var reCodexCLIVersion = regexp.MustCompile(`(?i)\bcodex(?:-cli)?\s+v?(\d+)\.(\d+)\.(\d+)\b`)

// isVerifiedCumulativeCodexVersion checks versions covered by recorded multi-turn
// `codex exec --json` + `resume` wire fixtures where usage accumulates per thread.
func isVerifiedCumulativeCodexVersion(versionLine string) bool {
	m := reCodexCLIVersion.FindStringSubmatch(strings.TrimSpace(versionLine))
	if len(m) != 4 {
		return false
	}
	major, err1 := strconv.Atoi(m[1])
	minor, err2 := strconv.Atoi(m[2])
	patch, err3 := strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return false
	}
	if major != 0 {
		return false
	}
	return minor == 174 && patch >= 0
}

func (d *CodexDriver) resolveUsageProtocol(ctx context.Context) string {
	resolved, err := ResolveBinary(d.profile.Binary, nil)
	if err != nil {
		return "codex-unknown"
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "codex-unknown"
	}
	d.mu.Lock()
	cachedInfo := d.probedInfo
	cachedVerified := d.probedVerified
	d.mu.Unlock()
	if cachedInfo != nil && os.SameFile(cachedInfo, info) && cachedInfo.ModTime().Equal(info.ModTime()) && cachedInfo.Size() == info.Size() {
		if cachedVerified {
			return domain.CodexCumulativeProtocol
		}
		return "codex-unknown"
	}
	// Binary was upgraded at runtime or Start ran before Probe: re-probe once per binary identity.
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	res, pErr := d.Probe(probeCtx)
	if pErr == nil && isVerifiedCumulativeCodexVersion(res.Version) {
		return domain.CodexCumulativeProtocol
	}
	return "codex-unknown"
}

type codexWireLine struct {
	Type     string `json:"type"`
	ThreadID string `json:"thread_id"`
	Message  string `json:"message"`
	Error    struct {
		Message string `json:"message"`
	} `json:"error"`
	Usage struct {
		InputTokens           int64  `json:"input_tokens"`
		CachedInputTokens     *int64 `json:"cached_input_tokens"`
		CacheWriteInputTokens *int64 `json:"cache_write_input_tokens"`
		OutputTokens          int64  `json:"output_tokens"`
	} `json:"usage"`
	Item struct {
		ID        string `json:"id"`
		Type      string `json:"type"`
		Text      string `json:"text"`
		Command   string `json:"command"`
		Status    string `json:"status"`
		Server    string `json:"server"`
		Tool      string `json:"tool"`
		Arguments any    `json:"arguments"`
		ExitCode  *int   `json:"exit_code"`
		Error     any    `json:"error"`
		Changes   []struct {
			Path string `json:"path"`
			Kind string `json:"kind"`
		} `json:"changes"`
	} `json:"item"`
}

// ParseCodexStream parses Codex `exec --json` JSONL events into normalized Events.
func ParseCodexStream(r io.Reader, emit func(Event)) {
	parseCodexStreamWithModel(r, "", emit)
}

func parseCodexStreamWithModel(r io.Reader, model string, emit func(Event)) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), maxStreamLineBytes)
	var threadID string
	var lastMessage string

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg codexWireLine
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		now := time.Now().UTC()
		if msg.ThreadID != "" {
			threadID = msg.ThreadID
		}
		switch msg.Type {
		case "thread.started":
			emit(Event{
				Kind:        "progress",
				Summary:     "codex thread started: " + threadID,
				SessionID:   threadID,
				PayloadJSON: []byte(line),
				OccurredAt:  now,
			})
		case "item.completed", "item.started":
			isStarted := msg.Type == "item.started"
			switch msg.Item.Type {
			case "agent_message":
				if !isStarted && msg.Item.Text != "" {
					lastMessage = msg.Item.Text
					emit(Event{
						Kind:        "message",
						Summary:     truncateSummary(msg.Item.Text),
						SessionID:   threadID,
						PayloadJSON: []byte(line),
						OccurredAt:  now,
					})
				}
			case "command_execution", "mcp_tool_call", "file_change":
				// Emit lightweight progress on item.started so stall watchdogs observe live heartbeats
				// without double-counting every tool call across item.started + item.completed.
				evKind := "tool_call"
				if isStarted {
					evKind = "progress"
				}
				emit(Event{
					Kind:        evKind,
					Summary:     formatCodexItemSummary(&msg),
					SessionID:   threadID,
					PayloadJSON: []byte(line),
					OccurredAt:  now,
				})
			case "collab_tool_call":
				evKind := "tool_call"
				if isStarted {
					evKind = "progress"
				}
				emit(Event{
					Kind:        evKind,
					Summary:     "subagent: " + msg.Item.Status,
					SessionID:   threadID,
					SubtaskID:   msg.Item.ID,
					PayloadJSON: []byte(line),
					OccurredAt:  now,
				})
			}
		case "turn.completed":
			summary := lastMessage
			if summary == "" {
				summary = "codex turn completed"
			}
			read, write := validCacheParts(msg.Usage.InputTokens, msg.Usage.CachedInputTokens, msg.Usage.CacheWriteInputTokens)
			uncachedIn := msg.Usage.InputTokens - cacheCount(read) - cacheCount(write)
			costUSD, priced := domain.TryEstimateTokenCostUSDWithCache(
				"codex", model,
				uncachedIn, cacheCount(read), cacheCount(write),
				msg.Usage.OutputTokens,
			)
			costSource := domain.CostSourceUnknown
			if priced {
				costSource = domain.CostSourceEstimated
			}
			emit(Event{
				Kind:            "terminal",
				Summary:         truncateSummary(summary),
				SessionID:       threadID,
				PayloadJSON:     []byte(line),
				Terminal:        true,
				TerminalState:   domain.RunStateSucceeded,
				CacheReadTokens: read, CacheWriteTokens: write,
				CostSource: costSource,
				TokensIn:   msg.Usage.InputTokens,
				TokensOut:  msg.Usage.OutputTokens,
				CostUSD:    costUSD,
				OccurredAt: now,
			})
		case "turn.failed", "error":
			errText := msg.Error.Message
			if errText == "" {
				errText = msg.Message
			}
			code, isQuota, isRate := ClassifyFailure(errText)
			state := domain.RunStateFailedFatal
			switch {
			case isQuota:
				state = domain.RunStateFailedQuota
			case isRate:
				state = domain.RunStateFailedTransient
			}
			emit(Event{
				Kind:          "terminal",
				Summary:       truncateSummary(errText),
				SessionID:     threadID,
				PayloadJSON:   []byte(line),
				Terminal:      true,
				TerminalState: state,
				ErrorCode:     code,
				ErrorMessage:  errText,
				OccurredAt:    now,
			})
		}
	}
}

// encodeTOMLBasicString encodes s as an RFC-compliant TOML basic string ("...") safe for `-c key=...`.
func encodeTOMLBasicString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 16)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// stageReadOnlyCodexHome creates an ephemeral writable CODEX_HOME inside RunTmpDir while
// symlinking read-only auth/config files from the host ~/.codex so Linux bwrap ReadOnly runs
// never fail on ~/.codex app-server state writes and never loosen host read-only confinement.
func stageReadOnlyCodexHome(runTmpDir string, env []string) (string, error) {
	dst := filepath.Join(runTmpDir, "codex_home")
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return "", err
	}
	src := ""
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == "CODEX_HOME" && strings.TrimSpace(v) != "" {
			src = strings.TrimSpace(v)
			break
		}
	}
	if src == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			src = filepath.Join(home, ".codex")
		}
	}
	if src != "" {
		for _, name := range []string{"auth.json", "config.toml", "credentials.json", "models_cache.json"} {
			srcFile := filepath.Join(src, name)
			if _, err := os.Stat(srcFile); err == nil {
				dstFile := filepath.Join(dst, name)
				_ = os.Remove(dstFile)           //nolint:errcheck // replace stale symlink if present
				_ = os.Symlink(srcFile, dstFile) //nolint:errcheck // best-effort read-only config link
			}
		}
	}
	return dst, nil
}

func formatCodexItemSummary(msg *codexWireLine) string {
	item := msg.Item
	status := strings.TrimSpace(item.Status)
	if item.ExitCode != nil && *item.ExitCode != 0 {
		status = fmt.Sprintf("failed (exit %d)", *item.ExitCode)
	} else if item.Error != nil && (status == "" || strings.EqualFold(status, "completed")) {
		status = "failed"
	}
	var label string
	switch item.Type {
	case "mcp_tool_call":
		srv := strings.TrimSpace(item.Server)
		tool := strings.TrimSpace(item.Tool)
		switch {
		case srv != "" && tool != "":
			label = "mcp: " + srv + "/" + tool
		case tool != "":
			label = "mcp: " + tool
		case srv != "":
			label = "mcp: " + srv
		default:
			label = "mcp_tool_call"
		}
	default:
		label = item.Type
	}
	summary := label
	if status != "" {
		summary += " [" + status + "]"
	}
	if cmd := strings.TrimSpace(item.Command); cmd != "" {
		summary += ": " + truncateSummary(cmd)
	} else if len(item.Changes) > 0 {
		first := strings.TrimSpace(item.Changes[0].Path)
		if len(item.Changes) == 1 && first != "" {
			summary += ": " + truncateSummary(first)
		} else if first != "" {
			summary += fmt.Sprintf(": %s (+%d)", truncateSummary(first), len(item.Changes)-1)
		}
	}
	return summary
}
