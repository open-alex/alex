package reactor

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const (
	defaultSupervisorInterval     = 30 * time.Second
	defaultWatchdogMinDisk        = 5 * 1024 * 1024 * 1024 // 5 GiB
	defaultAlertCooldown          = 10 * time.Minute
	defaultMaxConsecutiveToolFail = 5
	defaultMaxRepeatedToolSig     = 8
	defaultWatchdogEventWindow    = 40
	maxTrackedAlertKeys           = 4096
)

// StallEscalator is the narrow Engine port used by Supervisor to open an urgent stall Gate.
type StallEscalator interface {
	OpenStallGate(ctx context.Context, scope domain.AuthScope, run domain.Run, idleFor, timeout time.Duration) (domain.Gate, error)
}

// WatchdogTripEscalator is an optional richer Engine port allowing Supervisor to pass specific
// zero-token rule trip codes (e.g. consecutive_tool_failures, repeated_tool_loop).
type WatchdogTripEscalator interface {
	OpenWatchdogGate(ctx context.Context, scope domain.AuthScope, run domain.Run, tripCode, summary string) (domain.Gate, error)
}

// SupervisorConfig configures the Active Supervisor Watchdog thresholds.
type SupervisorConfig struct {
	Interval                   time.Duration
	StallTimeout               time.Duration
	MinDiskBytes               int64
	AlertCooldown              time.Duration
	MaxConsecutiveToolFailures int
	MaxRepeatedToolSignatures  int
	OnSystemNotice             func(kind string, summary string)
}

// Supervisor is Alex's Active Supervisor Watchdog: it periodically detects stalled active runs,
// dead-letter outbox tasks, and low-disk execution Nodes so nothing fails silently.
type Supervisor struct {
	store     domain.Store
	escalator StallEscalator
	metrics   *obs.Metrics
	cfg       SupervisorConfig
	now       func() time.Time

	mu        sync.Mutex // guards lastAlert
	lastAlert map[string]time.Time
}

// NewSupervisor constructs an Active Supervisor Watchdog.
func NewSupervisor(store domain.Store, escalator StallEscalator, metrics *obs.Metrics, cfg SupervisorConfig) *Supervisor {
	if metrics == nil {
		metrics = obs.NewMetrics()
	}
	if cfg.Interval <= 0 {
		cfg.Interval = defaultSupervisorInterval
	}
	if cfg.StallTimeout <= 0 {
		cfg.StallTimeout = domain.DefaultRunStallTimeout
	}
	if cfg.MinDiskBytes <= 0 {
		cfg.MinDiskBytes = defaultWatchdogMinDisk
	}
	if cfg.AlertCooldown <= 0 {
		cfg.AlertCooldown = defaultAlertCooldown
	}
	if cfg.MaxConsecutiveToolFailures <= 0 {
		cfg.MaxConsecutiveToolFailures = defaultMaxConsecutiveToolFail
	}
	if cfg.MaxRepeatedToolSignatures <= 0 {
		cfg.MaxRepeatedToolSignatures = defaultMaxRepeatedToolSig
	}
	return &Supervisor{
		store:     store,
		escalator: escalator,
		metrics:   metrics,
		cfg:       cfg,
		now:       func() time.Time { return time.Now().UTC() },
		lastAlert: make(map[string]time.Time),
	}
}

// Run ticks until ctx is canceled, executing one Watchdog inspection sweep per interval.
func (s *Supervisor) Run(ctx context.Context, scope domain.AuthScope) error {
	ticker := time.NewTicker(s.cfg.Interval)
	defer ticker.Stop()

	for {
		if err := s.CheckOnce(ctx, scope); err != nil && ctx.Err() == nil {
			obs.Logger(ctx).Warn("supervisor sweep error", "err", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// CheckOnce runs one deterministic Watchdog sweep covering stalled runs, dead letters, and node disk watermarks.
func (s *Supervisor) CheckOnce(ctx context.Context, scope domain.AuthScope) error {
	now := s.now()

	// 1. Stalled active Runs.
	activeRuns, err := s.store.Runs().ListRunsByStates(ctx, scope, []domain.RunState{
		domain.RunStateDispatching,
		domain.RunStateRunning,
	})
	if err != nil {
		return fmt.Errorf("supervisor.list_active_runs: %w", err)
	}
	for _, r := range activeRuns {
		idle := now.Sub(r.UpdatedAt)
		if idle >= s.cfg.StallTimeout && s.escalator != nil {
			if _, gErr := s.escalator.OpenStallGate(ctx, scope, r, idle, s.cfg.StallTimeout); gErr != nil && !errors.Is(gErr, domain.ErrConflict) {
				obs.Logger(ctx).Warn("supervisor open stall gate failed", "run_id", r.ID, "err", gErr)
			}
			continue
		}
		if s.escalator != nil {
			s.checkZeroTokenProgressRules(ctx, scope, r, idle)
		}
	}

	// 2. Outbox & timer dead-letter watchdog.
	deadCount, err := s.store.Outbox().CountDeadLetters(ctx, scope)
	if err != nil {
		return fmt.Errorf("supervisor.count_dead_letters: %w", err)
	}
	if deadCount > 0 {
		s.emitThrottledWatchdog(ctx, scope, "dead_letter", "system.watchdog.dead_letter",
			fmt.Sprintf("Outbox has %d dead-letter task(s) requiring attention", deadCount), now)
	}
	deadTimers, err := s.store.Outbox().CountDeadLetterTimers(ctx, scope)
	if err != nil {
		return fmt.Errorf("supervisor.count_dead_letter_timers: %w", err)
	}
	if deadTimers > 0 {
		s.emitThrottledWatchdog(ctx, scope, "dead_letter_timers", "system.watchdog.dead_letter_timers",
			fmt.Sprintf("Reactor has %d dead-letter timer(s) requiring attention", deadTimers), now)
	}

	// 3. Low-disk online Node watchdog.
	nodes, err := s.store.Nodes().ListNodes(ctx, scope)
	if err != nil {
		return fmt.Errorf("supervisor.list_nodes: %w", err)
	}
	for _, n := range nodes {
		if n.State == domain.NodeStateOnline && n.DiskFreeBytes > 0 && n.DiskFreeBytes < s.cfg.MinDiskBytes {
			s.emitThrottledWatchdog(ctx, scope, "low_disk:"+n.ID, "system.watchdog.low_disk",
				fmt.Sprintf("Node %s (%s) disk free %.2f GiB below watermark", n.Name, n.ID, float64(n.DiskFreeBytes)/(1024*1024*1024)), now)
		}
	}

	// 4. Advance expired harness circuit breakers (rate_limited | quota_exhausted -> half_open)
	// so cooled-down harnesses stop surfacing stale outage banners and are ready to probe.
	health, err := s.store.Nodes().ListHarnessHealth(ctx, scope)
	if err != nil {
		return fmt.Errorf("supervisor.list_harness_health: %w", err)
	}
	for _, h := range health {
		if (h.State == domain.CircuitStateRateLimited || h.State == domain.CircuitStateQuotaExhausted) &&
			h.CooldownUntil != nil && !now.Before(*h.CooldownUntil) {
			if upErr := s.store.Nodes().UpsertHarnessHealth(ctx, scope, domain.HarnessHealth{
				TenantID:          h.TenantID,
				NodeID:            h.NodeID,
				HarnessInstanceID: h.HarnessInstanceID,
				QuotaPool:         h.QuotaPool,
				State:             domain.CircuitStateHalfOpen,
				CooldownUntil:     nil,
				LastReason:        "cooldown expired; ready for probe",
				UpdatedAt:         now,
			}); upErr != nil {
				obs.Logger(ctx).Warn("supervisor advance expired circuit failed", "node_id", h.NodeID, "harness", h.HarnessInstanceID, "err", upErr)
			}
		}
	}
	return nil
}

func (s *Supervisor) emitThrottledWatchdog(ctx context.Context, scope domain.AuthScope, key, kind, summary string, now time.Time) {
	s.mu.Lock()
	if prev, ok := s.lastAlert[key]; ok && now.Sub(prev) < s.cfg.AlertCooldown {
		s.mu.Unlock()
		return
	}
	if _, exists := s.lastAlert[key]; !exists && len(s.lastAlert) >= maxTrackedAlertKeys {
		evictTimestampMap(s.lastAlert, now, s.cfg.AlertCooldown, maxTrackedAlertKeys-1)
	}
	s.lastAlert[key] = now
	s.mu.Unlock()

	if err := s.store.Events().AppendEvent(ctx, scope, domain.Event{
		SpaceID:    domain.DefaultSpaceID,
		Visibility: domain.VisibilityPrivate,
		Source:     "supervisor",
		Identity:   domain.IdentitySystem,
		Kind:       kind,
		Summary:    summary,
		OccurredAt: now,
	}); err != nil {
		obs.Logger(ctx).Warn("append watchdog event failed", "kind", kind, "err", err)
	}
	if s.cfg.OnSystemNotice != nil {
		s.cfg.OnSystemNotice(kind, summary)
	}
}

func (s *Supervisor) checkZeroTokenProgressRules(ctx context.Context, scope domain.AuthScope, r domain.Run, idle time.Duration) {
	events, err := s.store.Events().QueryEvents(ctx, scope, domain.EventQuery{
		RunID:       r.ID,
		Limit:       defaultWatchdogEventWindow,
		LatestFirst: true,
	})
	if err != nil || len(events) == 0 {
		return
	}
	tripCode, tripReason := detectToolLoopOrFailure(events, s.cfg.MaxConsecutiveToolFailures, s.cfg.MaxRepeatedToolSignatures)
	if tripCode == "" {
		return
	}
	if rich, ok := s.escalator.(WatchdogTripEscalator); ok {
		if _, gErr := rich.OpenWatchdogGate(ctx, scope, r, tripCode, tripReason); gErr != nil && !errors.Is(gErr, domain.ErrConflict) {
			obs.Logger(ctx).Warn("supervisor open watchdog gate failed", "run_id", r.ID, "trip", tripCode, "err", gErr)
		}
		return
	}
	if _, gErr := s.escalator.OpenStallGate(ctx, scope, r, idle, s.cfg.StallTimeout); gErr != nil && !errors.Is(gErr, domain.ErrConflict) {
		obs.Logger(ctx).Warn("supervisor fallback stall gate failed", "run_id", r.ID, "trip", tripCode, "err", gErr)
	}
}

func detectToolLoopOrFailure(events []domain.Event, maxConsecutiveFail, maxRepeatedSig int) (string, string) {
	toolEvents := make([]domain.Event, 0, len(events))
	for _, ev := range events {
		if ev.Kind == "run.tool_call" || ev.Kind == "run.tool_error" {
			toolEvents = append(toolEvents, ev)
		}
	}
	if len(toolEvents) == 0 {
		return "", ""
	}

	// Rule 1: Consecutive tool failures at the tail of the run's tool stream.
	// Track failed tool_use_id values so Claude's paired (tool_call -> tool_error)
	// emissions count as a single failed invocation (including parallel calls) while
	// any unfailed tool_call resets the failure streak.
	if maxConsecutiveFail > 0 && len(toolEvents) >= maxConsecutiveFail {
		failedToolUseIDs := make(map[string]struct{})
		for _, ev := range toolEvents {
			if ev.Kind == "run.tool_error" {
				if id := hotPayloadToolUseID(ev.PayloadJSON); id != "" {
					failedToolUseIDs[id] = struct{}{}
				}
			}
		}
		failStreak := 0
		var lastFailureSummary string
		for i, toolEvent := range toolEvents {
			switch toolEvent.Kind {
			case "run.tool_error":
				failStreak++
				lastFailureSummary = strings.TrimSpace(toolEvent.Summary)
			case "run.tool_call":
				if domain.IsToolStartSummary(toolEvent.Summary) {
					continue
				}
				if hotPayloadToolFailed(toolEvent.PayloadJSON) || looksLikeToolFailure(strings.TrimSpace(toolEvent.Summary)) {
					failStreak++
					lastFailureSummary = strings.TrimSpace(toolEvent.Summary)
					continue
				}
				if id := hotPayloadToolUseID(toolEvent.PayloadJSON); id != "" {
					if _, failed := failedToolUseIDs[id]; failed {
						// Paired run.tool_error will advance failStreak.
						continue
					}
				} else if i+1 < len(toolEvents) && toolEvents[i+1].Kind == "run.tool_error" && hotPayloadToolUseID(toolEvents[i+1].PayloadJSON) == "" {
					// Adjacent fallback when synthetic/legacy events lack tool_use_id.
					continue
				}
				failStreak = 0
			}
		}
		if failStreak >= maxConsecutiveFail {
			if lastFailureSummary == "" {
				lastFailureSummary = strings.TrimSpace(toolEvents[len(toolEvents)-1].Summary)
			}
			return "consecutive_tool_failures", fmt.Sprintf(
				"Run hit %d consecutive tool failures (latest: %s); stopped for human review",
				failStreak, lastFailureSummary,
			)
		}
	}

	// Rule 2: Repeated identical tool call fingerprint at the tail (spin-loop detection).
	if maxRepeatedSig > 0 && len(toolEvents) >= maxRepeatedSig {
		sigs := make([]string, 0, len(toolEvents))
		for _, ev := range toolEvents {
			if ev.Kind == "run.tool_error" || domain.IsToolStartSummary(ev.Summary) {
				continue
			}
			sigs = append(sigs, toolEventFingerprint(ev))
		}
		if len(sigs) >= maxRepeatedSig {
			lastSig := sigs[len(sigs)-1]
			if lastSig != "" {
				repStreak := 1
				for i := len(sigs) - 2; i >= 0; i-- {
					if sigs[i] == lastSig {
						repStreak++
					} else {
						break
					}
				}
				if repStreak >= maxRepeatedSig {
					return "repeated_tool_loop", fmt.Sprintf(
						"Run repeated identical tool signature %d times in a row (%s); escalated to prevent token burn",
						repStreak, lastSig,
					)
				}
			}
		}
	}
	return "", ""
}

func toolEventFingerprint(ev domain.Event) string {
	// Prefer structured fingerprint preserved in hot PayloadJSON before cold transcript spill.
	if fp := hotPayloadToolFingerprint(ev.PayloadJSON); fp != "" {
		return fp
	}
	norm := normalizeToolFingerprint(ev.Summary)
	if norm == "" {
		return ""
	}
	// Prefix-truncated display summaries (ending with "…" or "...") lose their distinguishing tail
	// (such as filename, line range, or command flags) and must never be treated as identical tool
	// signatures unless the raw PayloadJSON carries a single exact canonical tool_use block.
	if strings.HasSuffix(norm, "…") || strings.HasSuffix(norm, "...") {
		return claudeBareToolPayloadFingerprint(ev.PayloadJSON)
	}
	// Bare legacy "tool_use: <name>" summaries omit arguments; inspect PayloadJSON so
	// unrelated sequential commands (e.g. distinct Bash calls) do not trip repeated_tool_loop.
	if strings.HasPrefix(norm, "tool_use:") && !strings.Contains(norm, " — ") {
		return claudeBareToolPayloadFingerprint(ev.PayloadJSON)
	}
	// Bare argumentless summaries from agy/codex (e.g. "run_command", "file_change",
	// "mcp_tool_call", "subagent: completed") omit arguments and must not trip loop detection.
	if !strings.ContainsAny(norm, " \t") || strings.HasPrefix(norm, "subagent:") {
		return claudeBareToolPayloadFingerprint(ev.PayloadJSON)
	}
	return norm
}

func hotPayloadToolFingerprint(payload []byte) string {
	if len(bytes.TrimSpace(payload)) == 0 {
		return ""
	}
	var meta struct {
		ToolFingerprint string `json:"tool_fingerprint"`
	}
	if err := json.Unmarshal(payload, &meta); err != nil {
		return ""
	}
	return strings.TrimSpace(meta.ToolFingerprint)
}

func hotPayloadToolFailed(payload []byte) bool {
	if len(bytes.TrimSpace(payload)) == 0 {
		return false
	}
	var meta struct {
		ToolFailed bool `json:"tool_failed"`
	}
	if err := json.Unmarshal(payload, &meta); err != nil {
		return false
	}
	return meta.ToolFailed
}

func hotPayloadToolUseID(payload []byte) string {
	if len(bytes.TrimSpace(payload)) == 0 {
		return ""
	}
	var meta struct {
		ToolUseID string `json:"tool_use_id"`
	}
	if err := json.Unmarshal(payload, &meta); err != nil {
		return ""
	}
	return strings.TrimSpace(meta.ToolUseID)
}

func claudeBareToolPayloadFingerprint(payload []byte) string {
	if len(bytes.TrimSpace(payload)) == 0 {
		return ""
	}
	var env struct {
		Message struct {
			Content []struct {
				Type  string         `json:"type"`
				Name  string         `json:"name"`
				Input jsontext.Value `json:"input"`
			} `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(payload, &env); err != nil {
		return ""
	}
	var matchedName string
	var matchedInput jsontext.Value
	toolCount := 0
	for _, b := range env.Message.Content {
		if b.Type != "tool_use" {
			continue
		}
		toolCount++
		matchedName = strings.TrimSpace(strings.ToLower(b.Name))
		matchedInput = b.Input
	}
	// When an assistant line carries multiple parallel tool_use blocks, all emitted rows share
	// the raw JSON line and cannot be uniquely mapped here; skip rather than false-positive.
	if toolCount != 1 || matchedName == "" {
		return ""
	}
	val := bytes.TrimSpace([]byte(matchedInput))
	if len(val) == 0 || bytes.Equal(val, []byte("{}")) || bytes.Equal(val, []byte("null")) {
		return ""
	}
	canon := jsontext.Value(append([]byte(nil), val...))
	if err := canon.Canonicalize(); err != nil {
		return ""
	}
	return "tool_use: " + matchedName + " " + string(canon)
}

func looksLikeToolFailure(summary string) bool {
	lower := strings.ToLower(strings.TrimSpace(summary))
	return strings.Contains(lower, "[failed]") ||
		strings.Contains(lower, "[error]") ||
		strings.Contains(lower, "exit status ") ||
		strings.Contains(lower, "command failed") ||
		strings.Contains(lower, "permission denied")
}

func normalizeToolFingerprint(summary string) string {
	s := strings.TrimSpace(strings.ToLower(summary))
	s = strings.TrimSuffix(s, "[start]")
	s = strings.TrimSuffix(s, "[done]")
	s = strings.TrimSuffix(s, "[completed]")
	s = strings.TrimSuffix(s, "[failed]")
	s = strings.TrimSuffix(s, "[error]")
	return strings.TrimSpace(s)
}
