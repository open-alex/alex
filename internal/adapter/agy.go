package adapter

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// AgyAdapter runs the official `agy` binary in structured stream-json mode
// (verified live against local `agy --output-format stream-json --effort low -p ...`).
//
// MCP limitation (verified against `agy --help` and `agy mcp --help`):
// `agy` does NOT provide a per-invocation `--mcp-config` / `--strict-mcp-config` flag.
// Only persistent global subcommands (`agy mcp add/remove/list/enable/disable`) and an
// undocumented-schema `--settings` JSON override exist. Because Alex must not mutate the
// user's global CLI config and needs isolated per-session UDS sockets, ShimBinPath is
// intentionally NOT wired into `agy` invocations until upstream supports per-session MCP config.
type AgyAdapter struct {
	BinaryPath  string
	ShimBinPath string
	*turns
}

func NewAgyAdapter(binPath, shimBinPath string) *AgyAdapter {
	if binPath == "" {
		binPath = "agy"
	}
	return &AgyAdapter{
		BinaryPath:  binPath,
		ShimBinPath: shimBinPath,
		turns:       newTurns(),
	}
}

func (a *AgyAdapter) Kind() domain.HarnessKind { return domain.HarnessAgy }

func (a *AgyAdapter) StartOrResume(ctx context.Context, req protocol.AdapterStartRequest) error {
	return a.start(ctx, req.SessionID, func(ctx context.Context, r *process) { a.execTurn(ctx, r, req) })
}

func (a *AgyAdapter) execTurn(ctx context.Context, r *process, req protocol.AdapterStartRequest) {
	// All flags MUST precede `-p` because agy's `-p` consumes the immediately following arg as prompt.
	args := []string{
		"--output-format", "stream-json",
	}
	if req.Model != "" && req.Model != "default" {
		args = append(args, "--model", req.Model)
	}
	if eff := TranslateEffort(domain.HarnessAgy, req.Model, req.Effort); eff.Native != "" {
		args = append(args, "--effort", eff.Native)
	}
	if perm := TranslatePermission(domain.HarnessAgy, req.PermissionMode); len(perm.NativeArgs) > 0 {
		args = append(args, perm.NativeArgs...)
	}
	if req.ResumeRef != "" {
		args = append(args, "--resume", req.ResumeRef)
	}
	for _, root := range req.ScopeRoots {
		if root != "" && root != req.CWD {
			args = append(args, "--add-dir", root)
		}
	}

	var promptParts []string
	if req.ResumeRef == "" && strings.TrimSpace(req.PrefixBlock) != "" {
		promptParts = append(promptParts, strings.TrimSpace(req.PrefixBlock))
	}
	promptParts = append(promptParts, req.UserPrompt)
	if len(req.Attachments) > 0 {
		var notes []string
		for _, att := range req.Attachments {
			notes = append(notes, fmt.Sprintf("[Attached file: %s (%s, %d bytes) staged at %s]", att.Name, att.ContentType, att.SizeBytes, att.LocalPath))
		}
		promptParts = append(promptParts, strings.Join(notes, "\n"))
	}
	if strings.TrimSpace(req.LedgerBlock) != "" {
		promptParts = append(promptParts, strings.TrimSpace(req.LedgerBlock))
	}
	prompt := strings.Join(promptParts, "\n\n")
	args = append(args, "-p", prompt)

	cmd, stdout, err := r.command(ctx, stopSteps, a.BinaryPath, args...)
	if err != nil {
		a.emitError(req.SessionID, domain.ErrNotRun, err.Error())
		return
	}
	if req.CWD != "" {
		cmd.Dir = req.CWD
	}
	if len(req.CleanEnv) > 0 {
		cmd.Env = req.CleanEnv
	}
	if devNull, err := os.Open(os.DevNull); err == nil {
		cmd.Stdin = devNull
		defer func() { _ = devNull.Close() }()
	}

	var stderrBuf strings.Builder
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		a.emitError(req.SessionID, domain.ErrNotRun, fmt.Sprintf("start agy: %v", err))
		return
	}

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var streamed, paragraphs strings.Builder // agy itself runs them together
	var spoken numbering
	var finalText string
	var gotResult bool
	var failedClass domain.ErrorClass
	var failedMsg string

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		ev, isDone, isErr, errClass, errMsg := ParseAgyStreamLine(req.SessionID, req.Model, line)
		if ev != nil {
			if ev.Kind == "delta" {
				if streamed.WriteString(ev.Text); spoken.cut && paragraphs.Len() > 0 {
					paragraphs.WriteString("\n\n")
				}
				paragraphs.WriteString(ev.Text)
				ev.Part = spoken.now()
			} else if isDone && !isErr && ev.Text != "" {
				finalText = ev.Text
				ev.Text = ""
			}
			if ev.Kind != "message" {
				a.emit(*ev)
			}
		}
		spoken.cut = spoken.cut || ev == nil || ev.Kind != "delta"
		if isDone {
			gotResult = true
			if isErr {
				failedClass, failedMsg = errClass, errMsg
				if failedMsg == strings.TrimRight(streamed.String(), "\n") { // half an answer is no reason
					failedMsg = say.T("agy 没说原因就结束了")
				}
			}
		}
	}

	readErr := sc.Err()
	if readErr != nil {
		r.stop()
	}
	waitErr := cmd.Wait()
	if readErr != nil && !gotResult {
		a.emitError(req.SessionID, domain.ErrProtocol, "read agy stream: "+readErr.Error())
		return
	}
	if failedClass != "" {
		a.emitError(req.SessionID, failedClass, failedMsg)
		return
	}
	if waitErr != nil && !gotResult {
		errMsg := strings.TrimSpace(stderrBuf.String())
		if errMsg == "" {
			errMsg = waitErr.Error()
		}
		a.emitError(req.SessionID, classifyAgyError(strings.ReplaceAll(errMsg, req.ResumeRef, "")), errMsg)
		return
	}
	if finalText == "" || finalText == strings.TrimRight(streamed.String(), "\n") {
		finalText = strings.TrimRight(paragraphs.String(), "\n")
	}
	if finalText == "" {
		a.emitError(req.SessionID, domain.ErrProtocol, "agy returned no assistant response")
		return
	}
	a.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "message", Text: finalText})
	a.emit(protocol.AdapterEvent{SessionID: req.SessionID, Kind: "completed"})
}

// ParseAgyStreamLine parses a single NDJSON line emitted by `agy --output-format stream-json`.
// It is exported for deterministic unit testing without spawning the CLI.
func ParseAgyStreamLine(sid domain.SessionID, model, line string) (ev *protocol.AdapterEvent, isDone, isErr bool, errClass domain.ErrorClass, errMsg string) {
	var raw map[string]any
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return nil, false, false, "", ""
	}
	evType, _ := raw["event"].(string)
	switch evType {
	case "init":
		convID, _ := raw["conversation_id"].(string)
		if convID != "" {
			return &protocol.AdapterEvent{
				SessionID:    sid,
				Kind:         "started",
				CLISessionID: convID,
				CLIResumeCmd: fmt.Sprintf("agy --resume %s", convID),
			}, false, false, "", ""
		}
	case "step_update":
		su, ok := raw["step_update"].(map[string]any)
		if !ok {
			return nil, false, false, "", ""
		}
		stepType, _ := su["step_type"].(string)
		delta, _ := su["text_delta"].(string)
		if stepType == "agent_response" && delta != "" {
			return &protocol.AdapterEvent{
				SessionID: sid,
				Kind:      "delta",
				Text:      delta,
			}, false, false, "", ""
		}
		if stepType == "tool" {
			return agyTool(sid, su), false, false, "", ""
		}
	case "result":
		res, ok := raw["result"].(map[string]any)
		if !ok {
			return nil, true, false, "", ""
		}
		status, _ := res["status"].(string)
		respText, _ := res["response"].(string)
		eStr, _ := res["error"].(string)
		if usage, ok := res["usage"].(map[string]any); ok {
			inTok := int64FromAny(usage["input_tokens"])
			outTok := int64FromAny(usage["output_tokens"])
			crTok := int64FromAny(usage["cache_read_tokens"])
			usageEv := &protocol.AdapterEvent{
				SessionID:    sid,
				Kind:         "usage",
				Model:        model,
				InputTokens:  inTok,
				CachedTokens: crTok,
				OutputTokens: outTok,
				PrefixReused: crTok > 0,
			}
			if strings.EqualFold(status, "ERROR") || strings.EqualFold(status, "FAILED") || eStr != "" {
				msg := eStr
				if msg == "" {
					msg = respText
				}
				return usageEv, true, true, classifyAgyError(msg), msg
			}
			// Some versions only send the public answer alongside the usage.
			usageEv.Text = strings.TrimRight(respText, "\n")
			return usageEv, true, false, "", ""
		}
		if strings.EqualFold(status, "ERROR") || strings.EqualFold(status, "FAILED") || eStr != "" {
			msg := eStr
			if msg == "" {
				msg = respText
			}
			return nil, true, true, classifyAgyError(msg), msg
		}
		if respText != "" {
			return &protocol.AdapterEvent{
				SessionID: sid,
				Kind:      "message",
				Text:      strings.TrimRight(respText, "\n"),
			}, true, false, "", ""
		}
		return nil, true, false, "", ""
	}
	return nil, false, false, "", ""
}

// What agy 1.6 puts in front of the output of every command.
var agyExit = regexp.MustCompile(`^Command exited with code (-?\d+)\.\n\n(?:Command output:\n)?`)

// agyTool reads a step agy takes. It is reported once as ACTIVE and once as DONE
// or ERROR, see tests/fixtures/replay/agy/turn_tools.ndjson. Steps are numbered
// through the whole conversation, also after --resume.
func agyTool(sid domain.SessionID, su map[string]any) *protocol.AdapterEvent {
	info, _ := su["tool_info"].(map[string]any)
	name, _ := su["tool_name"].(string)
	conversation, _ := su["conversation_id"].(string)
	params, _ := info["parameters"].(map[string]any)
	ev := &protocol.AdapterEvent{
		SessionID:  sid,
		ToolCallID: fmt.Sprintf("agy_%s_%d", conversation, int64FromAny(su["step_index"])),
		ToolKind:   claudeToolKind(name),
		ToolName:   name,
	}
	if ev.ToolKind == "mcp" && (strings.Contains(name, "file") || strings.HasSuffix(name, "_dir")) {
		ev.ToolKind = "file"
	}
	for _, key := range []string{"CommandLine", "Path", "query", "Url", "url"} {
		if v, _ := params[key].(string); v != "" {
			ev.ToolTarget = v
			break
		}
	}
	if ev.ToolKind == "command" {
		ev.ToolInput = ev.ToolTarget
	} else if len(params) > 0 {
		input, _ := json.Marshal(params)
		ev.ToolInput = string(input)
	}
	seconds, _ := su["duration_seconds"].(float64)
	ev.DurationMS = int64(seconds * 1000)
	output, _ := info["output"].(string)
	ev.ToolOutput = strings.ReplaceAll(output, "\r\n", "\n")
	switch su["state"] {
	case "ACTIVE":
		ev.Kind, ev.ToolStatus = "tool_started", "running"
	case "DONE":
		ev.Kind, ev.ToolStatus = "tool_completed", "ok"
		if exit := agyExit.FindStringSubmatch(ev.ToolOutput); ev.ToolKind == "command" && exit != nil {
			ev.ToolOutput = ev.ToolOutput[len(exit[0]):]
			if exit[1] != "0" {
				ev.ToolStatus = "error"
			}
		}
	case "ERROR":
		ev.Kind, ev.ToolStatus = "tool_completed", "error"
		if failure, _ := info["error"].(map[string]any); failure != nil {
			ev.ToolOutput, _ = failure["message"].(string)
		}
	default:
		return nil
	}
	return ev
}

func (a *AgyAdapter) Steer(_ context.Context, sessionID domain.SessionID, prompt string) error {
	return fmt.Errorf("agy -p mid-turn steer queued for next turn (%s: %s)", sessionID, prompt)
}

// ResolveApproval is currently a no-op because `agy -p --output-format stream-json`
// runs in non-interactive print mode without bidirectional tool-approval callbacks
// (unlike `codex app-server`). Interactive approval bridging is not supported on this transport.
func (a *AgyAdapter) ResolveApproval(_ context.Context, _ domain.SessionID, _ domain.ApprovalID, _ bool) error {
	return nil
}

func (a *AgyAdapter) emitError(sid domain.SessionID, cls domain.ErrorClass, msg string) {
	a.emit(protocol.AdapterEvent{
		SessionID:    sid,
		Kind:         "error",
		ErrorClass:   cls,
		ErrorMessage: msg,
	})
}

func classifyAgyError(msg string) domain.ErrorClass {
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "is not recognized as a known model"):
		return domain.ErrModel
	case strings.Contains(low, "429") || strings.Contains(low, "rate_limit") || strings.Contains(low, "quota") || strings.Contains(low, "exhausted"):
		return domain.ErrRateLimit
	case strings.Contains(low, "401") || strings.Contains(low, "unauthorized") || strings.Contains(low, "not logged in") || strings.Contains(low, "auth"):
		return domain.ErrAuthInvalid
	case strings.Contains(low, "503") || strings.Contains(low, "502") || strings.Contains(low, "500"):
		return domain.ErrAPI5xx
	default:
		return domain.ErrProtocol
	}
}
