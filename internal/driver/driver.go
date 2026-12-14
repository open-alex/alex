// Package driver defines the narrow 5-method HarnessDriver interface and
// runtime implementations (MockDriver in M0; claude-code/codex/agy in M1).
package driver

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// PermissionOption describes one selectable response to an interactive driver permission prompt.
type PermissionOption struct {
	ID    string
	Label string
	Kind  string
}

// PermissionPrompt is emitted by a driver when an agent pauses awaiting human approval.
type PermissionPrompt struct {
	RequestID string
	ToolName  string
	Summary   string
	Options   []PermissionOption
}

// RunSpec describes a single harness execution request on a Node.
type RunSpec struct {
	RunID             string
	MatterID          string
	StepID            string
	HarnessInstanceID string
	Model             string
	ReasoningEffort   string
	Prompt            string
	ContextPackJSON   []byte
	Workdir           string
	// ExtraWritePaths lists additional mounted worktree directories (e.g. multi-repo runs)
	// inside the Node's WorkspacesRoot that require writable access alongside Workdir.
	ExtraWritePaths []string
	// RegisteredDirWritePaths lists explicitly registered non-Git Space directory mounts
	// validated by RepoManager. Only paths present here (and verified non-sensitive) may
	// be granted writable OS sandbox access outside WorkspacesRoot.
	RegisteredDirWritePaths []string
	ParkedSessionID         string
	ReadOnly                bool
	ExternalAssistant       bool
	AssistantExecMode       string
	PermissionMode          PermissionMode
	MCPURL                  string
	MCPToken                string
	// RunDir is an ephemeral per-run staging directory under $ALEX_HOME/nodes/<id>/runtime/runs/<run_id>/
	// managed and cleaned by the Node Agent (preventing pollution of OS /tmp or user workspaces).
	RunDir string
	// PrincipalStateDir is the persistent principal-isolated CLI session/state directory
	// ($ALEX_HOME/nodes/<id>/hubs/<hub_ref>/principals/<tenant>/<user>/<mask_or_default>/<rw|ro>).
	// Drivers store native session state here while keeping host CLI auth/config strictly read-only.
	PrincipalStateDir string
	// HostCodexHome and HostClaudeConfigDir carry the resolved host CLI directories from
	// InstanceProfile.Env before drivers override CODEX_HOME/CLAUDE_CONFIG_DIR to PrincipalStateDir,
	// so ExecWrapper pins the exact same host auth/config sources as the driver.
	HostCodexHome       string
	HostClaudeConfigDir string
	// StaticRulesRoot is the content-addressed directory root ($ALEX_HOME/nodes/<id>/hubs/<hub_ref>/static/rules)
	// holding zero-secret static L0 rules outside runtime/runs so AGY --add-dir paths stay cache-stable.
	StaticRulesRoot string
	// StaticRulesDir is populated by drivers before ExecWrapper runs to grant read-only access
	// solely to this run's content-addressed rules directory.
	StaticRulesDir string
	// AttachmentsDir points to the read-only per-run subdirectory holding staged inbound attachments.
	AttachmentsDir string
	// Attachments lists verified inbound files (and derived video keyframes) staged under AttachmentsDir.
	Attachments []StagedAttachment
	// StaticContextMarkdown carries byte-stable L0 owner/agent static instructions projected via
	// each Harness's native instruction channel to maximize Prefix Prompt Cache hit rates.
	StaticContextMarkdown string
	// SecretEnv holds ephemeral one-time Vault secrets injected into the child process env only.
	SecretEnv map[string]string `json:"-"`
}

// Event is a normalized harness output event written to Node's Local Execution Journal.
type Event struct {
	Kind              string
	Summary           string
	PayloadJSON       []byte
	SessionID         string
	SubtaskID         string
	PermissionRequest *PermissionPrompt
	Terminal          bool
	TerminalState     domain.RunState
	ErrorCode         string
	ErrorMessage      string
	UsageProtocol     string
	CostSource        string
	CacheReadTokens   *int64
	CacheWriteTokens  *int64
	TokensIn          int64
	TokensOut         int64
	CostUSD           float64
	OccurredAt        time.Time
}

// Handle represents a live harness execution stream.
type Handle interface {
	Events() <-chan Event
}

// ProbeResult reports installed harness readiness and quota signals.
type ProbeResult struct {
	HarnessInstanceID string
	Available         bool
	Version           string
}

// HarnessDriver is the 5-method narrow interface isolating CLI/ACP/SDK differences.
type HarnessDriver interface {
	Start(ctx context.Context, spec RunSpec) (Handle, error)
	Send(ctx context.Context, runID, message string) error
	Cancel(ctx context.Context, runID, subtaskID string) error
	ResolvePermission(ctx context.Context, runID, gateID, option, note string) error
	Probe(ctx context.Context) (ProbeResult, error)
}

// MockDriver simulates a multi-step coding/diagnostic harness for deterministic testing
// and Hub-restart survival verification.
type MockDriver struct {
	Steps        int
	StepInterval time.Duration

	mu      sync.Mutex // guards cancels
	cancels map[string]context.CancelFunc
}

// NewMockDriver creates a MockDriver with sensible defaults.
func NewMockDriver(steps int, interval time.Duration) *MockDriver {
	if steps <= 0 {
		steps = 4
	}
	if interval <= 0 {
		interval = 150 * time.Millisecond
	}
	return &MockDriver{
		Steps:        steps,
		StepInterval: interval,
		cancels:      make(map[string]context.CancelFunc),
	}
}

type mockHandle struct {
	ch chan Event
}

func (h *mockHandle) Events() <-chan Event { return h.ch }

// Start spawns a bounded goroutine owned by runCtx that emits progress events and a terminal event.
func (d *MockDriver) Start(ctx context.Context, spec RunSpec) (Handle, error) {
	runCtx, cancel := context.WithCancel(ctx)
	d.mu.Lock()
	d.cancels[spec.RunID] = cancel
	d.mu.Unlock()

	ch := make(chan Event, d.Steps+2)
	go func() {
		defer close(ch)
		defer func() {
			d.mu.Lock()
			delete(d.cancels, spec.RunID)
			d.mu.Unlock()
		}()

		meta := ""
		if spec.Model != "" || spec.ReasoningEffort != "" {
			meta = fmt.Sprintf(" (model=%s, effort=%s)", spec.Model, spec.ReasoningEffort)
		}
		ch <- Event{
			Kind:       "started",
			Summary:    fmt.Sprintf("mock harness %q%s started: %s", spec.HarnessInstanceID, meta, spec.Prompt),
			OccurredAt: time.Now().UTC(),
		}

		for i := 1; i <= d.Steps; i++ {
			timer := time.NewTimer(d.StepInterval)
			select {
			case <-runCtx.Done():
				timer.Stop()
				ch <- Event{
					Kind:          "terminal",
					Summary:       "mock harness canceled",
					Terminal:      true,
					TerminalState: domain.RunStateCanceled,
					OccurredAt:    time.Now().UTC(),
				}
				return
			case <-timer.C:
			}
			ch <- Event{
				Kind:       "progress",
				Summary:    fmt.Sprintf("step %d/%d completed for %s", i, d.Steps, spec.RunID),
				TokensIn:   100,
				TokensOut:  50,
				CostUSD:    0.001,
				OccurredAt: time.Now().UTC(),
			}
		}

		ch <- Event{
			Kind:          "terminal",
			Summary:       fmt.Sprintf("mock harness %q succeeded after %d steps", spec.HarnessInstanceID, d.Steps),
			Terminal:      true,
			TerminalState: domain.RunStateSucceeded,
			TokensIn:      50,
			TokensOut:     80,
			CostUSD:       0.001,
			OccurredAt:    time.Now().UTC(),
		}
	}()
	return &mockHandle{ch: ch}, nil
}

// Send is a no-op for MockDriver.
func (d *MockDriver) Send(_ context.Context, _, _ string) error { return nil }

// Cancel cancels an active mock run.
func (d *MockDriver) Cancel(_ context.Context, runID, _ string) error {
	d.mu.Lock()
	cancel, ok := d.cancels[runID]
	d.mu.Unlock()
	if ok {
		cancel()
	}
	return nil
}

// ResolvePermission is a no-op for MockDriver.
func (d *MockDriver) ResolvePermission(_ context.Context, _, _, _, _ string) error { return nil }

// Probe reports the mock driver as available.
func (d *MockDriver) Probe(_ context.Context) (ProbeResult, error) {
	return ProbeResult{
		HarnessInstanceID: "mock",
		Available:         true,
		Version:           "0.1.0",
	}, nil
}
