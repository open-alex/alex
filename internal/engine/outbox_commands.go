package engine

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const (
	// OutboxTopicRunTerminal is enqueued atomically with a terminal Run transition so post-commit
	// orchestration (DAG progression, quota handoff, inbox drain, derived milestone receipts) survives crashes.
	OutboxTopicRunTerminal = "run.terminal"
	// OutboxTopicNodeCancelRun is enqueued atomically when cancelling a Run that may already be active on a Node.
	OutboxTopicNodeCancelRun = "node.cancel_run"
	// OutboxTopicNodeResolvePermission is enqueued atomically when a high-risk tool approval Gate is resolved.
	OutboxTopicNodeResolvePermission = "node.resolve_permission"
)

// RunTerminalPayload is the JSON body stored in OutboxTopicRunTerminal.
type RunTerminalPayload struct {
	TenantID     string   `json:"tenant_id"`
	UserID       string   `json:"user_id"`
	RunID        string   `json:"run_id"`
	ChangedFiles []string `json:"changed_files,omitempty"`
}

// NodeCancelRunPayload is the JSON body stored in OutboxTopicNodeCancelRun.
type NodeCancelRunPayload struct {
	TenantID  string `json:"tenant_id"`
	UserID    string `json:"user_id"`
	NodeID    string `json:"node_id"`
	RunID     string `json:"run_id"`
	SubtaskID string `json:"subtask_id,omitempty"`
}

// NodeResolvePermissionPayload is the JSON body stored in OutboxTopicNodeResolvePermission.
type NodeResolvePermissionPayload struct {
	TenantID     string `json:"tenant_id"`
	UserID       string `json:"user_id"`
	GateID       string `json:"gate_id"`
	NodeID       string `json:"node_id"`
	RunID        string `json:"run_id"`
	RequestID    string `json:"request_id"`
	ChosenOption string `json:"chosen_option"`
	Note         string `json:"note,omitempty"`
}

// EnqueueRunTerminalTx schedules idempotent post-terminal Run follow-up inside the caller's transaction.
func EnqueueRunTerminalTx(ctx context.Context, tx domain.Repos, scope domain.AuthScope, runID string, changedFiles []string, traceID string, now time.Time) error {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil
	}
	if traceID == "" {
		traceID = obs.GetCorrelation(ctx).TraceID
	}
	body, err := json.Marshal(RunTerminalPayload{
		TenantID:     scope.TenantID,
		UserID:       scope.UserID,
		RunID:        runID,
		ChangedFiles: changedFiles,
	})
	if err != nil {
		return fmt.Errorf("engine.enqueue_run_terminal.marshal(%s): %w", runID, err)
	}
	err = tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
		ID:             domain.NewID(),
		Topic:          OutboxTopicRunTerminal,
		PayloadJSON:    body,
		IdempotencyKey: "run_terminal:" + runID,
		TraceID:        traceID,
		RunAt:          now,
		MaxAttempts:    5,
	})
	if errors.Is(err, domain.ErrConflict) {
		return nil
	}
	return err
}

// EnqueueNodeCancelRunTx schedules durable cancellation delivery to nodeID inside the caller's transaction.
func EnqueueNodeCancelRunTx(ctx context.Context, tx domain.Repos, scope domain.AuthScope, nodeID, runID, subtaskID, traceID string, now time.Time) error {
	return enqueueStop(ctx, tx, scope, nodeID, runID, subtaskID, traceID, "", now)
}

// ReconcileStopTx reasserts one pending stop per confirmed live journal snapshot.
// The original outbox command may already have been delivered before disconnect.
func ReconcileStopTx(ctx context.Context, tx domain.Repos, scope domain.AuthScope, r domain.Run, live domain.RunState, now time.Time) error {
	if !r.StopRequested {
		return nil
	}
	if err := tx.Runs().TransitionRunState(ctx, scope, r.ID, live, domain.RunStateCancelling, domain.RunPatch{UpdatedAt: now, Summary: "Cancellation requested"}); err != nil {
		return err
	}
	return enqueueStop(ctx, tx, scope, r.NodeID, r.ID, "", r.TraceID, fmt.Sprintf(":reconcile:%d", r.UpdatedAt.UnixNano()), now)
}

func enqueueStop(ctx context.Context, tx domain.Repos, scope domain.AuthScope, nodeID, runID, subtaskID, traceID, suffix string, now time.Time) error {
	nodeID = strings.TrimSpace(nodeID)
	runID = strings.TrimSpace(runID)
	if nodeID == "" || runID == "" {
		return nil
	}
	if traceID == "" {
		traceID = obs.GetCorrelation(ctx).TraceID
	}
	body, err := json.Marshal(NodeCancelRunPayload{
		TenantID:  scope.TenantID,
		UserID:    scope.UserID,
		NodeID:    nodeID,
		RunID:     runID,
		SubtaskID: strings.TrimSpace(subtaskID),
	})
	if err != nil {
		return fmt.Errorf("engine.enqueue_cancel_run.marshal(%s): %w", runID, err)
	}
	err = tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
		ID:             domain.NewID(),
		Topic:          OutboxTopicNodeCancelRun,
		PayloadJSON:    body,
		IdempotencyKey: fmt.Sprintf("cancel_run:%s:%s", runID, strings.TrimSpace(subtaskID)) + suffix,
		TraceID:        traceID,
		RunAt:          now,
		MaxAttempts:    10,
	})
	if errors.Is(err, domain.ErrConflict) {
		return nil
	}
	return err
}

// EnqueueNodeResolvePermissionTx schedules durable permission relay to nodeID inside the caller's transaction.
func EnqueueNodeResolvePermissionTx(ctx context.Context, tx domain.Repos, scope domain.AuthScope, p NodeResolvePermissionPayload, traceID string, now time.Time) error {
	p.TenantID = scope.TenantID
	p.UserID = scope.UserID
	if strings.TrimSpace(p.NodeID) == "" || strings.TrimSpace(p.RunID) == "" || strings.TrimSpace(p.RequestID) == "" {
		return nil
	}
	if traceID == "" {
		traceID = obs.GetCorrelation(ctx).TraceID
	}
	body, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("engine.enqueue_resolve_permission.marshal(%s): %w", p.GateID, err)
	}
	err = tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
		ID:             domain.NewID(),
		Topic:          OutboxTopicNodeResolvePermission,
		PayloadJSON:    body,
		IdempotencyKey: "resolve_perm:" + strings.TrimSpace(p.GateID),
		TraceID:        traceID,
		RunAt:          now,
		MaxAttempts:    10,
	})
	if errors.Is(err, domain.ErrConflict) {
		return nil
	}
	return err
}

// HandleRunTerminalOutbox implements reactor.OutboxHandler for OutboxTopicRunTerminal.
func (s *Service) HandleRunTerminalOutbox(ctx context.Context, task domain.OutboxTask) error {
	var payload RunTerminalPayload
	if err := json.Unmarshal(task.PayloadJSON, &payload); err != nil {
		return fmt.Errorf("engine.run_terminal.unmarshal: %w", err)
	}
	if strings.TrimSpace(payload.RunID) == "" {
		return nil
	}
	scope := domain.AuthScope{TenantID: payload.TenantID, UserID: payload.UserID}
	if scope.TenantID == "" {
		scope = domain.DefaultAuthScope()
	}
	run, err := s.store.Runs().GetRun(ctx, scope, payload.RunID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		return fmt.Errorf("engine.run_terminal.get_run(%s): %w", payload.RunID, err)
	}
	if domain.IsActiveRunState(run.State) {
		return nil
	}
	if run.StepID != "" && run.MatterID != "" {
		if handled, err := s.finishGoalStep(ctx, scope, run); err != nil || handled {
			return err
		}
	}
	s.OnRunTerminal(ctx, scope, run, payload.ChangedFiles)
	return nil
}
