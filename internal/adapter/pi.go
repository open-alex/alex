package adapter

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"sync"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// HarnessPi identifies the open-source fallback `pi` harness (G22).
// Defined here so we do not alter internal/domain/types.go outside our file ownership.
const HarnessPi domain.HarnessKind = "pi"

var defaultPiEfforts = []string{"low", "medium", "high"}

// PiProviderConfig holds non-secret provider metadata for the `pi` fallback harness.
// API keys MUST live in Hub Vault and be referenced by name via APIKeyVaultRef only.
type PiProviderConfig struct {
	Provider       string `json:"provider"`
	BaseURL        string `json:"base_url,omitempty"`
	Model          string `json:"model,omitempty"`
	APIKeyVaultRef string `json:"api_key_vault_ref,omitempty"`
}

// SecretResolver fetches a Vault secret value in-memory without exposing it in ENV or logs.
type SecretResolver func(ctx context.Context, vaultRef string) (string, error)

// PiAdapter drives the `pi` fallback harness in NDJSON stream-json mode (G22).
// Zero API keys are ever placed in child CLI ENV, command-line args, or emitted events.
type PiAdapter struct {
	BinaryPath     string
	ShimBinPath    string
	Config         PiProviderConfig
	SecretResolver SecretResolver

	mu     sync.Mutex
	procs  map[domain.SessionID]*piTurn
	closed chan struct{}
	events chan protocol.AdapterEvent
}

// NewPiAdapter creates a new `pi` fallback harness adapter.
func NewPiAdapter(binPath, shimBinPath string, cfg PiProviderConfig, resolver SecretResolver) *PiAdapter {
	if binPath == "" {
		binPath = "pi"
	}
	return &PiAdapter{
		BinaryPath:     binPath,
		ShimBinPath:    shimBinPath,
		Config:         cfg,
		SecretResolver: resolver,
		procs:          make(map[domain.SessionID]*piTurn), closed: make(chan struct{}),
		events: make(chan protocol.AdapterEvent, 256),
	}
}

// ProbePiCatalog returns non-secret default catalog metadata for the `pi` fallback harness.
func ProbePiCatalog() domain.HarnessCatalog {
	return domain.HarnessCatalog{
		DefaultModel:     "pi-default",
		DefaultEffort:    "medium",
		SupportedEfforts: append([]string(nil), defaultPiEfforts...),
		Models: []domain.ModelOption{
			{
				ID:               "pi-default",
				Label:            "pi-default",
				Description:      "Node-configured Pi default model (text only)",
				IsDefault:        true,
				DefaultEffort:    "medium",
				SupportedEfforts: append([]string(nil), defaultPiEfforts...),
			},
		},
		Source: "pi_provider_fallback",
	}
}

func (p *PiAdapter) Kind() domain.HarnessKind             { return HarnessPi }
func (p *PiAdapter) Events() <-chan protocol.AdapterEvent { return p.events }

type piTurn struct{ cancel context.CancelFunc }

func (p *PiAdapter) Close(_ context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.closed:
		return nil
	default:
		close(p.closed)
	}
	for _, turn := range p.procs {
		turn.cancel()
	}
	return nil
}
func (p *PiAdapter) ResolveApproval(_ context.Context, _ domain.SessionID, _ domain.ApprovalID, _ bool) error {
	return nil
}

func (p *PiAdapter) Steer(_ context.Context, sessionID domain.SessionID, prompt string) error {
	return fmt.Errorf("pi mid-turn steer queued for next turn (%s: %s)", sessionID, prompt)
}

func (p *PiAdapter) Interrupt(_ context.Context, sessionID domain.SessionID) error {
	p.mu.Lock()
	turn, ok := p.procs[sessionID]
	p.mu.Unlock()
	if ok {
		turn.cancel()
	}
	return nil
}

var piSessionID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$`)

func (p *PiAdapter) StartOrResume(ctx context.Context, req protocol.AdapterStartRequest) error {
	if req.ResumeRef != "" && !piSessionID.MatchString(req.ResumeRef) {
		return fmt.Errorf("invalid pi session id")
	}
	if len(req.Attachments) > 0 {
		return fmt.Errorf("pi text fallback does not support attachments")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.closed:
		return fmt.Errorf("pi adapter closed")
	default:
	}
	if p.procs[req.SessionID] != nil {
		return fmt.Errorf("pi session busy")
	}
	runCtx, cancel := context.WithCancel(ctx)
	turn := &piTurn{cancel: cancel}
	p.procs[req.SessionID] = turn
	go func() { defer cancel(); p.execTurn(runCtx, req) }()
	return nil
}

func (p *PiAdapter) execTurn(ctx context.Context, req protocol.AdapterStartRequest) {
	// Verify Vault secret existence in-memory if referenced, but NEVER inject plaintext into ENV/args/logs.
	var secretToRedact string
	if ref := strings.TrimSpace(p.Config.APIKeyVaultRef); ref != "" && p.SecretResolver != nil {
		val, err := p.SecretResolver(ctx, ref)
		if err != nil {
			p.emitError(req.SessionID, domain.ErrAuthInvalid, fmt.Sprintf("vault secret ref %q unavailable", ref))
			return
		}
		secretToRedact = val
	}

	model := req.Model
	if model == "" || model == "default" {
		model = p.Config.Model
	}

	// Provider and authentication come from the node's existing Pi config.
	// Feed untrusted prompts via stdin so @paths and options stay literal.
	args := []string{"--mode", "json", "--print", "--offline", "--no-approve", "--no-extensions", "--no-skills", "--no-prompt-templates", "--no-context-files"}
	args = append(args, TranslatePermission(HarnessPi, req.PermissionMode).NativeArgs...)
	if model != "" && model != "pi-default" {
		if p.Config.Provider != "" {
			args = append(args, "--provider", p.Config.Provider)
		}
		args = append(args, "--model", model)
	}
	if req.ResumeRef != "" {
		args = append(args, "--session", req.ResumeRef)
	}
	if eff := TranslateEffort(HarnessPi, model, req.Effort); eff.Native != "" {
		args = append(args, "--thinking", eff.Native)
	}
	var parts []string
	if req.ResumeRef == "" && req.PrefixBlock != "" {
		parts = append(parts, req.PrefixBlock)
	}
	parts = append(parts, req.UserPrompt)
	if req.LedgerBlock != "" {
		parts = append(parts, req.LedgerBlock)
	}

	cmd := exec.CommandContext(ctx, p.BinaryPath, args...)
	if req.CWD != "" {
		cmd.Dir = req.CWD
	}
	// Strictly scrub any API key variables from child ENV so secrets never leak to CLI subprocesses.
	cmd.Env = stripSecretEnv(req.CleanEnv)
	cmd.Stdin = strings.NewReader(strings.Join(parts, "\n\n"))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		p.emitError(req.SessionID, domain.ErrProtocol, redactSecret(err.Error(), secretToRedact))
		return
	}
	var stderrBuf strings.Builder
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		p.emitError(req.SessionID, domain.ErrProtocol, redactSecret(fmt.Sprintf("start pi: %v", err), secretToRedact))
		return
	}

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var streamed strings.Builder
	var finalText string
	var gotDone bool
	var failedClass domain.ErrorClass
	var failedMsg string

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		ev, done, isErr, errClass, errMsg := ParsePiStreamLine(req.SessionID, model, line)
		if isErr {
			failedClass, failedMsg = errClass, redactSecret(errMsg, secretToRedact)
			continue
		}
		if ev != nil {
			ev.Text = redactSecret(ev.Text, secretToRedact)
			ev.ToolInput = redactSecret(ev.ToolInput, secretToRedact)
			ev.ToolOutput = redactSecret(ev.ToolOutput, secretToRedact)
			ev.ToolTarget = redactSecret(ev.ToolTarget, secretToRedact)
			switch ev.Kind {
			case "delta":
				streamed.WriteString(ev.Text)
			case "message", "usage":
				if ev.Text != "" {
					finalText = ev.Text
					ev.Text = ""
				}
			}
			if ev.Kind != "message" {
				p.emit(*ev)
			}
		}
		gotDone = gotDone || done
	}
	if sc.Err() != nil {
		_ = stdout.Close()
	}
	waitErr := cmd.Wait()
	if failedClass != "" {
		p.emitError(req.SessionID, failedClass, failedMsg)
		return
	}
	if sc.Err() != nil {
		p.emitError(req.SessionID, domain.ErrProtocol, sc.Err().Error())
		return
	}
	if waitErr != nil {
		msg := redactSecret(strings.TrimSpace(stderrBuf.String()), secretToRedact)
		if msg == "" {
			msg = waitErr.Error()
		}
		p.emitError(req.SessionID, classifyPiError(0, msg), msg)
		return
	}
	if finalText == "" {
		finalText = strings.TrimRight(streamed.String(), "\n")
	}
	if !gotDone || strings.TrimSpace(finalText) == "" {
		p.emitError(req.SessionID, domain.ErrProtocol, "pi returned an incomplete or empty response")
		return
	}
	p.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "message", Text: finalText})
	p.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "completed"})
}

// ParsePiStreamLine parses one NDJSON event emitted by the `pi` fallback harness.
func ParsePiStreamLine(sid domain.SessionID, model, line string) (ev *protocol.AdapterEvent, done, isErr bool, errClass domain.ErrorClass, errMsg string) {
	var raw map[string]any
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return nil, false, false, "", ""
	}
	typ, _ := raw["type"].(string)
	switch typ {
	case "agent_end":
		return nil, true, false, "", ""
	case "message_update":
		evt, _ := raw["assistantMessageEvent"].(map[string]any)
		if evt["type"] == "text_delta" {
			if txt, _ := evt["delta"].(string); txt != "" {
				return &protocol.AdapterEvent{SessionID: sid, Kind: "delta", Text: txt}, false, false, "", ""
			}
		}
	case "message_end":
		msg, _ := raw["message"].(map[string]any)
		if msg["role"] != "assistant" {
			break
		}
		if msg["stopReason"] == "error" || msg["stopReason"] == "aborted" {
			why, _ := msg["errorMessage"].(string)
			if why == "" {
				why = "pi turn aborted"
			}
			return nil, true, true, classifyPiError(0, why), why
		}
		var text strings.Builder
		parts, _ := msg["content"].([]any)
		for _, part := range parts {
			item, _ := part.(map[string]any)
			if item["type"] == "text" {
				val, _ := item["text"].(string)
				text.WriteString(val)
			}
		}
		event := &protocol.AdapterEvent{SessionID: sid, Kind: "message", Text: text.String()}
		if usage, ok := msg["usage"].(map[string]any); ok {
			event.Kind = "usage"
			event.Model, _ = msg["model"].(string)
			event.CachedTokens = int64FromAny(usage["cacheRead"])
			event.CacheWrite = int64FromAny(usage["cacheWrite"])
			event.InputTokens = int64FromAny(usage["input"]) + event.CachedTokens + event.CacheWrite
			event.OutputTokens = int64FromAny(usage["output"])
			event.PrefixReused = event.CachedTokens > 0
			cost, _ := usage["cost"].(map[string]any)
			event.CostUSD, _ = cost["total"].(float64)
		}
		return event, false, false, "", ""
	case "init", "session":
		cliID, _ := raw["session_id"].(string)
		if typ == "session" {
			cliID, _ = raw["id"].(string)
		}
		if piSessionID.MatchString(cliID) {
			return &protocol.AdapterEvent{
				SessionID:    sid,
				Kind:         "started",
				CLISessionID: cliID,
				CLIResumeCmd: fmt.Sprintf("pi --session %s", cliID),
			}, false, false, "", ""
		}
	case "delta":
		txt, _ := raw["text"].(string)
		if txt != "" {
			return &protocol.AdapterEvent{SessionID: sid, Kind: "delta", Text: txt}, false, false, "", ""
		}
	case "tool_call":
		name, _ := raw["name"].(string)
		if name != "" {
			callID, _ := raw["id"].(string)
			inBytes, _ := json.Marshal(raw["arguments"])
			return &protocol.AdapterEvent{
				SessionID:  sid,
				Kind:       "tool_started",
				ToolCallID: callID,
				ToolKind:   claudeToolKind(name),
				ToolName:   name,
				ToolTarget: extractToolTarget(raw["arguments"]),
				ToolInput:  string(inBytes),
				ToolStatus: "running",
			}, false, false, "", ""
		}
	case "tool_result":
		name, _ := raw["name"].(string)
		callID, _ := raw["id"].(string)
		ok, _ := raw["ok"].(bool)
		status := "error"
		if ok {
			status = "ok"
		}
		if name != "" {
			return &protocol.AdapterEvent{
				SessionID:  sid,
				Kind:       "tool_completed",
				ToolCallID: callID,
				ToolKind:   claudeToolKind(name),
				ToolName:   name,
				ToolOutput: extractToolResultContent(raw["output"]),
				ToolStatus: status,
				DurationMS: int64FromAny(raw["duration_ms"]),
			}, false, false, "", ""
		}
	case "result":
		text, _ := raw["text"].(string)
		if usage, ok := raw["usage"].(map[string]any); ok {
			inTok := int64FromAny(usage["input_tokens"])
			cached := int64FromAny(usage["cached_tokens"])
			outTok := int64FromAny(usage["output_tokens"])
			cost, _ := usage["cost_usd"].(float64)
			return &protocol.AdapterEvent{
				SessionID: sid,
				Kind:      "usage", Text: text,
				Model:        model,
				InputTokens:  inTok,
				CachedTokens: cached,
				OutputTokens: outTok,
				CostUSD:      cost,
				PrefixReused: cached > 0,
			}, true, false, "", ""
		}
		if text != "" {
			return &protocol.AdapterEvent{
				SessionID: sid,
				Kind:      "message",
				Text:      strings.TrimRight(text, "\n"),
			}, true, false, "", ""
		}
		return nil, true, false, "", ""
	case "error":
		msg, _ := raw["message"].(string)
		status := int(int64FromAny(raw["status"]))
		return nil, true, true, classifyPiError(status, msg), msg
	}
	return nil, false, false, "", ""
}

func classifyPiError(status int, msg string) domain.ErrorClass {
	low := strings.ToLower(msg)
	switch {
	case status == 429 || strings.Contains(low, "429") || strings.Contains(low, "rate_limit") || strings.Contains(low, "rate limit") || strings.Contains(low, "quota"):
		return domain.ErrRateLimit
	case status == 401 || status == 403 || strings.Contains(low, "401") || strings.Contains(low, "unauthorized") || strings.Contains(low, "invalid api key"):
		return domain.ErrAuthInvalid
	case status >= 500 || strings.Contains(low, "503") || strings.Contains(low, "502") || strings.Contains(low, "500"):
		return domain.ErrAPI5xx
	default:
		return domain.ErrProtocol
	}
}

func stripSecretEnv(in []string) []string {
	// A nil Cmd.Env would inherit the entire parent environment.
	out := make([]string, 0, len(in))
	for _, kv := range in {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		up := strings.ToUpper(k)
		if strings.Contains(up, "API_KEY") || strings.Contains(up, "SECRET") || strings.Contains(up, "TOKEN") || strings.HasPrefix(up, "ALEX_HUB_") || strings.HasPrefix(up, "ALEX_VAULT_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func redactSecret(s, secret string) string {
	if secret == "" || s == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, "[REDACTED]")
}

func (p *PiAdapter) emit(ev protocol.AdapterEvent) {
	if ev.Kind == "completed" || ev.Kind == "error" {
		p.mu.Lock()
		delete(p.procs, ev.SessionID)
		p.mu.Unlock()
	}
	select {
	case p.events <- ev:
	case <-p.closed:
	}
}

func (p *PiAdapter) emitError(sid domain.SessionID, cls domain.ErrorClass, msg string) {
	p.emit(protocol.AdapterEvent{
		SessionID:    sid,
		Kind:         "error",
		ErrorClass:   cls,
		ErrorMessage: msg,
	})
}
