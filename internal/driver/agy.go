package driver

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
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

// AGYDriver executes Antigravity CLI (`agy -p --output-format stream-json`),
// streaming normalized step updates, token/cache usage, and session resume IDs.
// Generic ACP harnesses remain served by ACPDriver (`kind: "acp"`).
type AGYDriver struct {
	profile InstanceProfile
	wrap    ExecWrapper

	mu             sync.Mutex // guards cancels and probed executable identity
	probedInfo     os.FileInfo
	probedVerified bool
	cancels        map[string]context.CancelFunc
}

// NewAGYDriver constructs a native Antigravity CLI driver bound to profile.
func NewAGYDriver(profile InstanceProfile, wrap ExecWrapper) *AGYDriver {
	if profile.Binary == "" {
		profile.Binary = "agy"
	}
	return &AGYDriver{
		profile: profile,
		wrap:    wrap,
		cancels: make(map[string]context.CancelFunc),
	}
}

// Start launches `agy -p --output-format stream-json` inside the configured OS sandbox.
func (d *AGYDriver) Start(ctx context.Context, spec RunSpec) (Handle, error) {
	model := strings.TrimSpace(spec.Model)
	if model == "" {
		model = strings.TrimSpace(d.profile.DefaultModel)
	}
	if err := domain.ValidateModelName(model); err != nil {
		return nil, fmt.Errorf("agy.start: %w", err)
	}
	effort := strings.TrimSpace(spec.ReasoningEffort)
	if effort == "" && !domain.ModelHasEffortSuffix(model) {
		effort = strings.TrimSpace(d.profile.DefaultEffort)
	}
	if err := domain.ValidateReasoningEffort(effort); err != nil {
		return nil, fmt.Errorf("agy.start: %w", err)
	}
	binPath, err := ResolveBinary(d.profile.Binary, nil)
	if err != nil {
		return nil, fmt.Errorf("agy.start: %w", err)
	}

	promptText := AppendAttachmentManifest(spec.Prompt, spec.Attachments, len(spec.Attachments) > 0)
	args := append([]string(nil), d.profile.Args...)
	args = append(args, "-p", promptText, "--output-format", "stream-json")
	if strings.TrimSpace(spec.AttachmentsDir) != "" {
		args = append(args, "--add-dir", spec.AttachmentsDir)
	}

	var mcpPluginDir string
	var mcpOwnedByDriver bool
	if spec.MCPURL != "" && spec.MCPToken != "" {
		dir, owned, pErr := stageAGYMCPPluginDir(spec.RunDir, spec.MCPURL, spec.MCPToken)
		if pErr != nil {
			return nil, fmt.Errorf("agy.stage_mcp_plugin: %w", pErr)
		}
		mcpPluginDir = dir
		mcpOwnedByDriver = owned
		args = append(args, "--add-dir", mcpPluginDir)
	}

	var rulesDir string
	var rulesOwnedByDriver bool
	if strings.TrimSpace(spec.StaticContextMarkdown) != "" {
		var (
			dir   string
			owned bool
			rErr  error
		)
		if strings.TrimSpace(spec.StaticRulesRoot) != "" {
			dir, rErr = StageContentAddressedAGYRules(spec.StaticRulesRoot, spec.StaticContextMarkdown)
			if rErr == nil {
				spec.StaticRulesDir = dir
			}
		} else {
			dir, owned, rErr = stageAGYStaticRulesDir(spec.RunDir, spec.StaticContextMarkdown)
		}
		if rErr != nil {
			if mcpOwnedByDriver && mcpPluginDir != "" {
				if rmErr := os.RemoveAll(mcpPluginDir); rmErr != nil {
					return nil, fmt.Errorf("agy.stage_static_rules: %w (cleanup mcp plugin dir: %w)", rErr, rmErr)
				}
			}
			return nil, fmt.Errorf("agy.stage_static_rules: %w", rErr)
		}
		rulesDir = dir
		rulesOwnedByDriver = owned
		args = append(args, "--add-dir", rulesDir)
	}

	mode := effectivePermissionMode(d.profile.PermissionMode, spec)
	switch mode {
	case PermissionReadOnly:
		if d.wrap != nil {
			// When Alex's outer OS sandbox (Seatbelt/bwrap) enforces kernel-level read-only
			// filesystem confinement, allow shell commands (and Alex's own Hub-guarded MCP gateway)
			// via session-scoped settings so headless `agy -p` never stalls on interactive prompts.
			// Disable agy's redundant nested terminal sandbox when Alex's outer OS sandbox
			// (Seatbelt/bwrap) already enforces kernel-level read-only filesystem confinement;
			// otherwise agy >=1.5.7 defaults to agentMode="auto" and attempts to chmod
			// ~/.gemini/sandbox/profiles inside the read-only outer sandbox.
			if mcpPluginDir != "" {
				args = append(args, "--settings", `{"agentMode":"","enableTerminalSandbox":false,"permissions":{"allow":["command(*)","mcp(alex_hub/*)"]}}`)
			} else {
				args = append(args, "--settings", `{"agentMode":"","enableTerminalSandbox":false,"permissions":{"allow":["command(*)"]}}`)
			}
		} else {
			args = append(args, "--mode", "plan")
		}
	case PermissionAuto, PermissionFullAccess:
		args = append(args, "--mode", "auto", "--dangerously-skip-permissions")
	case PermissionAsk:
		args = append(args, "--mode", "plan")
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

	runCtx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(runCtx, binPath, args...)
	if spec.Workdir != "" {
		cmd.Dir = spec.Workdir
	}
	envExtra := make(map[string]string, len(d.profile.Env)+len(spec.SecretEnv)+2)
	maps.Copy(envExtra, d.profile.Env)
	maps.Copy(envExtra, spec.SecretEnv)
	if spec.MCPURL != "" {
		envExtra["ALEX_MCP_URL"] = spec.MCPURL
	}
	if spec.MCPToken != "" {
		envExtra["ALEX_MCP_TOKEN"] = spec.MCPToken
	}
	baseEnv := withoutEnvKeys(os.Environ(),
		"ANTIGRAVITY_AGENT",
		"ANTIGRAVITY_TRAJECTORY_ID",
		"ANTIGRAVITY_CONVERSATION_ID",
		"ANTIGRAVITY_ROOT_CONVERSATION_ID",
		"ANTIGRAVITY_LS_ADDRESS",
		"ANTIGRAVITY_CSRF_TOKEN",
		"ANTIGRAVITY_APP_DATA_DIR",
	)
	if strings.TrimSpace(spec.PrincipalStateDir) != "" {
		pinPlaceholders := d.wrap != nil && runtime.GOOS == "linux"
		agyHome, pErr := preparePrincipalAGYHome(spec.PrincipalStateDir, pinPlaceholders)
		if pErr != nil {
			cancel()
			if mcpOwnedByDriver {
				removeAllBestEffort(mcpPluginDir)
			}
			if rulesOwnedByDriver {
				removeAllBestEffort(rulesDir)
			}
			return nil, fmt.Errorf("agy.principal_home: %w", pErr)
		}
		envExtra["HOME"] = agyHome
	}
	cmd.Env = mergeEnv(baseEnv, envExtra)

	cleanupStaged := func() {
		if mcpOwnedByDriver {
			removeAllBestEffort(mcpPluginDir)
		}
		if rulesOwnedByDriver {
			removeAllBestEffort(rulesDir)
		}
	}

	if d.wrap != nil {
		cmd, err = d.wrap(runCtx, cmd, spec, mode == PermissionReadOnly)
		if err != nil {
			cancel()
			cleanupStaged()
			return nil, fmt.Errorf("agy.sandbox: %w", err)
		}
	}
	protocol := d.resolveUsageProtocol(ctx, binPath)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		cleanupStaged()
		return nil, fmt.Errorf("agy.stdout_pipe: %w", err)
	}
	stderr := captureStderr(cmd)
	if err := cmd.Start(); err != nil {
		cancel()
		cleanupStaged()
		return nil, fmt.Errorf("agy.exec_start: %w", err)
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
			Summary:    fmt.Sprintf("agy instance %q started", d.profile.ID),
			OccurredAt: time.Now().UTC(),
		}

		var sawTerminal bool
		parseAGYStreamWithModel(stdout, model, func(ev Event) {
			if ev.Terminal {
				sawTerminal = true
				if ev.Kind == "terminal" && ev.TerminalState == domain.RunStateSucceeded && ev.UsageProtocol != "" {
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

// Send is unsupported in non-interactive `agy -p` mode; follow-ups resume via ParkedSessionID.
func (d *AGYDriver) Send(_ context.Context, _, _ string) error {
	return fmt.Errorf("agy print mode uses resume via ParkedSessionID: %w", domain.ErrConflict)
}

// Cancel terminates the running AGY process.
func (d *AGYDriver) Cancel(_ context.Context, runID, _ string) error {
	d.mu.Lock()
	cancel, ok := d.cancels[runID]
	d.mu.Unlock()
	if ok {
		cancel()
	}
	return nil
}

// ResolvePermission is a no-op for non-interactive `agy -p` runs.
func (d *AGYDriver) ResolvePermission(_ context.Context, _, _, _, _ string) error { return nil }

// Probe verifies AGY CLI availability.
func (d *AGYDriver) Probe(ctx context.Context) (ProbeResult, error) {
	res, err := probeBinaryVersion(ctx, d.profile.ID, d.profile.Binary, d.profile.Env, "--version")
	var probedInfo os.FileInfo
	if resolved, rErr := ResolveBinary(d.profile.Binary, nil); rErr == nil {
		if info, statErr := os.Stat(resolved); statErr == nil {
			probedInfo = info
		}
	}
	verified := err == nil && isVerifiedCumulativeAGYVersion(res.Version)
	d.mu.Lock()
	d.probedInfo = probedInfo
	d.probedVerified = verified
	d.mu.Unlock()
	return res, err
}

var reAGYCLIVersion = regexp.MustCompile(`(?i)\bv?(\d+)\.(\d+)\.(\d+)\b`)

// isVerifiedCumulativeAGYVersion checks AGY CLI versions covered by recorded multi-turn
// stream-json + --resume wire fixtures (agy 1.5.30 recorded: disjoint input/cache_read + cumulative across resume).
func isVerifiedCumulativeAGYVersion(versionLine string) bool {
	m := reAGYCLIVersion.FindStringSubmatch(strings.TrimSpace(versionLine))
	if len(m) != 4 {
		return false
	}
	major, err1 := strconv.Atoi(m[1])
	minor, err2 := strconv.Atoi(m[2])
	patch, err3 := strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return false
	}
	return major == 1 && minor == 5 && patch >= 0
}

func (d *AGYDriver) resolveUsageProtocol(ctx context.Context, binPath string) string {
	info, err := os.Stat(binPath)
	if err != nil {
		return "agy-unknown"
	}
	d.mu.Lock()
	cachedInfo := d.probedInfo
	cachedVerified := d.probedVerified
	d.mu.Unlock()
	if cachedInfo != nil && os.SameFile(cachedInfo, info) && cachedInfo.ModTime().Equal(info.ModTime()) && cachedInfo.Size() == info.Size() {
		if cachedVerified {
			return domain.AGYCumulativeProtocol
		}
		return "agy-unknown"
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	res, pErr := d.Probe(probeCtx)
	if pErr == nil && isVerifiedCumulativeAGYVersion(res.Version) {
		return domain.AGYCumulativeProtocol
	}
	return "agy-unknown"
}

// stageAGYMCPPluginDir stages a session-only Antigravity plugin directory under spec.RunDir/mcp
// (falling back to os.TempDir only in standalone unit tests without a Node RunDir) so `agy --add-dir`
// discovers Alex's Streamable HTTP /mcp endpoint without mutating ~/.gemini or user workspaces.
func stageAGYMCPPluginDir(runDir, mcpURL, mcpToken string) (string, bool, error) {
	var (
		root  string
		owned bool
		err   error
	)
	if strings.TrimSpace(runDir) != "" {
		root = filepath.Join(runDir, "mcp")
		if err = os.MkdirAll(root, 0o700); err != nil {
			return "", false, err
		}
	} else {
		root, err = os.MkdirTemp("", "alex-agy-mcp-*")
		if err != nil {
			return "", false, err
		}
		owned = true
	}
	pluginDir := filepath.Join(root, ".agents", "plugins", "alex")
	if err := os.MkdirAll(pluginDir, 0o700); err != nil {
		if owned {
			return "", false, errors.Join(err, os.RemoveAll(root))
		}
		return "", false, err
	}
	manifest := []byte(`{"name":"alex","version":"1.0.0","description":"Alex Hub MCP Gateway"}`)
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), manifest, 0o600); err != nil {
		if owned {
			return "", false, errors.Join(err, os.RemoveAll(root))
		}
		return "", false, err
	}
	cfgPayload, err := json.Marshal(map[string]any{
		"mcpServers": map[string]any{
			"hub": map[string]any{
				"url": mcpURL,
				"headers": map[string]string{
					"Authorization": "Bearer " + mcpToken,
				},
			},
		},
	})
	if err != nil {
		if owned {
			return "", false, errors.Join(err, os.RemoveAll(root))
		}
		return "", false, err
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "mcp_config.json"), cfgPayload, 0o600); err != nil {
		if owned {
			return "", false, errors.Join(err, os.RemoveAll(root))
		}
		return "", false, err
	}
	return root, owned, nil
}

// stageAGYStaticRulesDir projects byte-stable L0 context into <RunDir>/rules/.agents/rules/alex-context.md
// so Antigravity loads it natively via `--add-dir` without polluting user repos or ~/.gemini.
func stageAGYStaticRulesDir(runDir, content string) (string, bool, error) {
	var (
		root  string
		owned bool
		err   error
	)
	if strings.TrimSpace(runDir) != "" {
		root = filepath.Join(runDir, "rules")
		if err = os.MkdirAll(root, 0o700); err != nil {
			return "", false, err
		}
	} else {
		root, err = os.MkdirTemp("", "alex-agy-rules-*")
		if err != nil {
			return "", false, err
		}
		owned = true
	}
	rulesSub := filepath.Join(root, ".agents", "rules")
	if err := os.MkdirAll(rulesSub, 0o700); err != nil {
		if owned {
			return "", false, errors.Join(err, os.RemoveAll(root))
		}
		return "", false, err
	}
	if err := os.WriteFile(filepath.Join(rulesSub, "alex-context.md"), []byte(formatAGYAlwaysOnRule(content)), 0o600); err != nil {
		if owned {
			return "", false, errors.Join(err, os.RemoveAll(root))
		}
		return "", false, err
	}
	return root, owned, nil
}

func removeAllBestEffort(dir string) {
	if dir == "" {
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		return
	}
}

type agyUsage struct {
	InputTokens     int64  `json:"input_tokens"`
	OutputTokens    int64  `json:"output_tokens"`
	ThinkingTokens  int64  `json:"thinking_tokens"`
	CacheReadTokens *int64 `json:"cache_read_tokens"`
}

type agyWireLine struct {
	Event          string `json:"event"`
	ConversationID string `json:"conversation_id"`
	Init           *struct {
		Model string `json:"model"`
	} `json:"init"`
	StepUpdate *struct {
		ConversationID string    `json:"conversation_id"`
		StepIndex      int       `json:"step_index"`
		State          string    `json:"state"`
		StepType       string    `json:"step_type"`
		TextDelta      string    `json:"text_delta"`
		ToolName       string    `json:"tool_name"`
		Summary        string    `json:"summary"`
		Usage          *agyUsage `json:"usage"`
	} `json:"step_update"`
	Result *struct {
		ConversationID string    `json:"conversation_id"`
		Status         string    `json:"status"`
		Response       string    `json:"response"`
		Error          string    `json:"error"`
		Usage          *agyUsage `json:"usage"`
		DeniedActions  []struct {
			Action      string `json:"action"`
			DisplayName string `json:"display_name"`
		} `json:"denied_actions"`
	} `json:"result"`
}

// ParseAGYStream parses `agy -p --output-format stream-json` NDJSON lines into normalized Events.
func ParseAGYStream(r io.Reader, emit func(Event)) {
	parseAGYStreamWithModel(r, "", emit)
}

func parseAGYStreamWithModel(r io.Reader, modelHint string, emit func(Event)) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), maxStreamLineBytes)

	var (
		sessionID    string
		model        = modelHint
		lastMessage  string
		stepText     = make(map[int]*strings.Builder)
		stepLastEmit = make(map[int]time.Time)
		seenTool     = make(map[int]bool)
	)
	const streamEmitInterval = 250 * time.Millisecond

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg agyWireLine
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		now := time.Now().UTC()
		if msg.ConversationID != "" {
			sessionID = msg.ConversationID
		}

		switch msg.Event {
		case "init":
			if msg.Init != nil && msg.Init.Model != "" {
				model = msg.Init.Model
			}
			emit(Event{
				Kind:        "progress",
				Summary:     fmt.Sprintf("session %s initialized (model=%s)", sessionID, model),
				SessionID:   sessionID,
				PayloadJSON: []byte(line),
				OccurredAt:  now,
			})

		case "step_update":
			su := msg.StepUpdate
			if su == nil {
				continue
			}
			if su.ConversationID != "" {
				sessionID = su.ConversationID
			}
			switch su.StepType {
			case "user_input":
				continue
			case "agent_response":
				buf := stepText[su.StepIndex]
				if buf == nil {
					buf = &strings.Builder{}
					stepText[su.StepIndex] = buf
				}
				if su.TextDelta != "" {
					buf.WriteString(su.TextDelta)
				}
				isDone := strings.EqualFold(su.State, "DONE")
				shouldEmit := isDone || (su.TextDelta != "" && now.Sub(stepLastEmit[su.StepIndex]) >= streamEmitInterval)
				if shouldEmit {
					if text := strings.TrimSpace(buf.String()); text != "" {
						payload, pErr := json.Marshal(map[string]any{
							"type":       "agent_response",
							"step_index": su.StepIndex,
							"streaming":  !isDone,
							"text":       text,
						})
						if pErr != nil {
							payload = []byte(line)
						}
						evKind := "message"
						if !isDone {
							evKind = "message_delta"
						} else {
							lastMessage = text
						}
						emit(Event{
							Kind:        evKind,
							Summary:     truncateSummary(text),
							SessionID:   sessionID,
							PayloadJSON: payload,
							OccurredAt:  now,
						})
						stepLastEmit[su.StepIndex] = now
					}
				}
				if isDone {
					delete(stepText, su.StepIndex)
					delete(stepLastEmit, su.StepIndex)
				}
			default:
				if su.StepType == "" {
					continue
				}
				isTerminalStep := strings.EqualFold(su.State, "DONE") || strings.EqualFold(su.State, "ERROR") || strings.EqualFold(su.State, "FAILED")
				if !isTerminalStep && seenTool[su.StepIndex] {
					continue
				}
				seenTool[su.StepIndex] = true
				label := su.StepType
				if su.ToolName != "" {
					label = su.ToolName
				}
				stateTag := strings.ToLower(su.State)
				if stateTag == "error" {
					stateTag = "failed"
				}
				summary := fmt.Sprintf("%s [%s]", label, stateTag)
				if su.Summary != "" {
					summary += ": " + truncateSummary(su.Summary)
				}
				evKind := "progress"
				if isTerminalStep {
					evKind = "tool_call"
				}
				emit(Event{
					Kind:        evKind,
					Summary:     truncateSummary(summary),
					SessionID:   sessionID,
					PayloadJSON: []byte(line),
					OccurredAt:  now,
				})
			}

		case "result":
			res := msg.Result
			if res == nil {
				continue
			}
			if res.ConversationID != "" {
				sessionID = res.ConversationID
			}
			var tokensIn, tokensOut int64
			var read, write *int64
			var costUSD float64
			costSource := domain.CostSourceUnknown
			usageProto := ""
			if res.Usage != nil {
				// Empirically verified against agy 1.5.30 stream-json:
				// result.usage.input_tokens is disjoint uncached input (excluding cache_read_tokens),
				// and result.usage accumulates across --resume turns.
				usageProto = domain.AGYCumulativeProtocol
				uncachedIn := max(0, res.Usage.InputTokens)
				cachedIn := cacheCount(res.Usage.CacheReadTokens)
				tokensIn = uncachedIn + cachedIn
				tokensOut = res.Usage.OutputTokens + res.Usage.ThinkingTokens
				read, write = validCacheParts(tokensIn, res.Usage.CacheReadTokens, nil)
				var priced bool
				costUSD, priced = domain.TryEstimateTokenCostUSDWithCache("agy", model, uncachedIn, cacheCount(read), 0, tokensOut)
				if priced {
					costSource = domain.CostSourceEstimated
				}
			}
			ev := Event{
				Kind:            "terminal",
				Summary:         truncateSummary(res.Response),
				SessionID:       sessionID,
				PayloadJSON:     []byte(line),
				Terminal:        true,
				TerminalState:   domain.RunStateSucceeded,
				CacheReadTokens: read, CacheWriteTokens: write,
				UsageProtocol: usageProto,
				CostSource:    costSource,
				TokensIn:      tokensIn,
				TokensOut:     tokensOut,
				CostUSD:       costUSD,
				OccurredAt:    now,
			}
			if !strings.EqualFold(res.Status, "SUCCESS") {
				errText := strings.TrimSpace(res.Error)
				if errText == "" {
					errText = strings.TrimSpace(res.Response)
				}
				if errText == "" {
					errText = "agy status: " + res.Status
				}
				code, isQuota, isRate := ClassifyFailure(errText)
				ev.Summary = truncateSummary(errText)
				ev.ErrorCode = code
				ev.ErrorMessage = strings.ToValidUTF8(errText, "\uFFFD")
				switch {
				case isQuota:
					ev.TerminalState = domain.RunStateFailedQuota
				case isRate:
					ev.TerminalState = domain.RunStateFailedTransient
				default:
					ev.TerminalState = domain.RunStateFailedFatal
				}
			} else if strings.TrimSpace(res.Response) == "" && len(res.DeniedActions) > 0 {
				denied := make([]string, 0, len(res.DeniedActions))
				for _, d := range res.DeniedActions {
					name := strings.TrimSpace(d.DisplayName)
					act := strings.TrimSpace(d.Action)
					switch {
					case name != "" && act != "":
						denied = append(denied, fmt.Sprintf("%s (%s)", name, act))
					case name != "":
						denied = append(denied, name)
					case act != "":
						denied = append(denied, act)
					}
				}
				errText := "agy headless run aborted: tool permission denied"
				if len(denied) > 0 {
					errText += " for " + strings.Join(denied, ", ")
				}
				ev.Summary = truncateSummary(errText)
				ev.TerminalState = domain.RunStateFailedFatal
				ev.ErrorCode = "permission_denied"
				ev.ErrorMessage = errText
			}
			if ev.Summary == "" {
				if lastMessage != "" {
					ev.Summary = truncateSummary(lastMessage)
				} else {
					ev.Summary = "agy turn completed"
				}
			}
			emit(ev)
		}
	}
}
