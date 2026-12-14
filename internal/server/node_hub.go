// Package server exposes Alex Hub's HTTP/OpenAPI API, SSE event stream, /mcp gateway,
// /metrics endpoint, static /p/{id} HTML publisher, and /ws/node Protobuf WSS hub.
package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/vault"
)

const (
	protocolVersion        = 1
	commandAckWait         = 10 * time.Second
	maxWSFrameBytes        = 16 * 1024 * 1024 // 16 MiB — avoids coder/websocket's 32 KiB default reconnect loop
	nodeVitalsRingCapacity = 60
	nodeVitalsMinInterval  = 15 * time.Second
)

// NodeVitalSample captures a single bounded CPU/memory sample for sparkline rendering.
type NodeVitalSample struct {
	At       time.Time
	CPUUsage float64
	MemRatio float64
}

// nodeConnection owns state through reconciliation and the last disconnect effect.
type nodeConnection struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type nodeSession struct {
	processID, binarySHA256, fullRevision string
	imageBound                            bool
	nodeID                                string
	tenantID                              string
	conn                                  *websocket.Conn
	cancel                                context.CancelFunc
	done                                  <-chan struct{}
	sendCh                                chan *nodepb.Envelope
	capabilities                          map[string]struct{}

	ackMu   sync.Mutex // guards pending
	pending map[string]chan *nodepb.CommandAck
}

func (s *nodeSession) hasCapability(capName string) bool {
	if s == nil || len(s.capabilities) == 0 {
		return false
	}
	_, ok := s.capabilities[capName]
	return ok
}

func (s *nodeSession) registerAck(cmdID string) chan *nodepb.CommandAck {
	ch := make(chan *nodepb.CommandAck, 1)
	s.ackMu.Lock()
	s.pending[cmdID] = ch
	s.ackMu.Unlock()
	return ch
}

func (s *nodeSession) deliverAck(ack *nodepb.CommandAck) {
	s.ackMu.Lock()
	ch, ok := s.pending[ack.CommandId]
	if ok {
		delete(s.pending, ack.CommandId)
	}
	s.ackMu.Unlock()
	if ok {
		ch <- ack
	}
}

func (s *nodeSession) cancelAck(cmdID string) {
	s.ackMu.Lock()
	delete(s.pending, cmdID)
	s.ackMu.Unlock()
}

// TranscriptAppender persists raw Run protocol frames to append-only cold NDJSON files.
type TranscriptAppender func(runID string, occurredAt time.Time, line []byte) (string, error)

// NodeHub terminates outbound WSS connections from execution Nodes, manages strict
// handshaking -> reconciling -> online FSM transitions, and dispatches StartRun outbox items.
type NodeHub struct {
	hubID            string
	store            domain.Store
	auth             *vault.AuthService
	engine           *engine.Service
	secrets          domain.SecretStore
	metrics          *obs.Metrics
	broad            *sseBroker
	appendTranscript TranscriptAppender

	mu       sync.RWMutex // guards sessions, connGen, owners, and conns
	sessions map[string]*nodeSession
	connGen  map[string]uint64
	owners   map[string]*nodeConnection
	conns    map[*websocket.Conn]context.CancelFunc
	wg       sync.WaitGroup

	vitalsMu sync.RWMutex // guards vitals
	vitals   map[string][]NodeVitalSample

	quotasMu sync.RWMutex // guards quotas
	quotas   map[string][]domain.HarnessQuotaSnapshot
}

// SetSecretStore attaches the Vault SecretStore used for ephemeral one-time secret_env injection.
func (h *NodeHub) SetSecretStore(s domain.SecretStore) {
	h.secrets = s
}

// NewNodeHub constructs a NodeHub manager.
func NewNodeHub(hubID string, store domain.Store, auth *vault.AuthService, eng *engine.Service, metrics *obs.Metrics, broad *sseBroker, appendTranscript TranscriptAppender) *NodeHub {
	return &NodeHub{
		hubID:            hubID,
		store:            store,
		auth:             auth,
		engine:           eng,
		metrics:          metrics,
		broad:            broad,
		appendTranscript: appendTranscript,
		sessions:         make(map[string]*nodeSession),
		connGen:          make(map[string]uint64),
		owners:           make(map[string]*nodeConnection),
		conns:            make(map[*websocket.Conn]context.CancelFunc),
		vitals:           make(map[string][]NodeVitalSample),
		quotas:           make(map[string][]domain.HarnessQuotaSnapshot),
	}
}

// recordVitalSample appends a bounded CPU/memory snapshot for nodeID at most once per nodeVitalsMinInterval.
func (h *NodeHub) recordVitalSample(nodeID string, at time.Time, cpuUsage float64, memFree, memTotal int64) {
	if nodeID == "" {
		return
	}
	memRatio := 0.0
	if memTotal > 0 && memFree >= 0 {
		used := max(int64(0), memTotal-memFree)
		memRatio = min(1.0, float64(used)/float64(memTotal))
	}
	clampedCPU := min(1.0, max(0.0, cpuUsage))

	h.vitalsMu.Lock()
	defer h.vitalsMu.Unlock()
	series := h.vitals[nodeID]
	if n := len(series); n > 0 && at.Sub(series[n-1].At) < nodeVitalsMinInterval {
		return
	}
	series = append(series, NodeVitalSample{
		At:       at,
		CPUUsage: clampedCPU,
		MemRatio: memRatio,
	})
	if len(series) > nodeVitalsRingCapacity {
		series = append([]NodeVitalSample(nil), series[len(series)-nodeVitalsRingCapacity:]...)
	}
	h.vitals[nodeID] = series
}

// NodeVitalsSeries returns a snapshot copy of recent in-memory CPU/memory samples for nodeID.
func (h *NodeHub) NodeVitalsSeries(nodeID string) []NodeVitalSample {
	h.vitalsMu.RLock()
	defer h.vitalsMu.RUnlock()
	src := h.vitals[nodeID]
	if len(src) == 0 {
		return nil
	}
	out := make([]NodeVitalSample, len(src))
	copy(out, src)
	return out
}

// ClearNodeVitals removes cached sparkline samples for a deleted node.
func (h *NodeHub) ClearNodeVitals(nodeID string) {
	h.vitalsMu.Lock()
	delete(h.vitals, nodeID)
	h.vitalsMu.Unlock()
}

// DisconnectNode forcibly closes an active Node WebSocket session for (tenantID, nodeID),
// e.g. immediately after credential revocation.
func (h *NodeHub) DisconnectNode(tenantID, nodeID string) {
	h.mu.RLock()
	sess, ok := h.sessions[nodeID]
	h.mu.RUnlock()
	if !ok || (tenantID != "" && sess.tenantID != tenantID) {
		return
	}
	if sess.cancel != nil {
		sess.cancel()
	}
	if sess.conn != nil {
		if err := sess.conn.Close(websocket.StatusPolicyViolation, "node credential revoked"); err != nil {
			obs.Logger(context.Background()).Debug("close revoked node ws", "node_id", nodeID, "err", err)
		}
	}
}

// PushNodeConfig pushes updated runtime configuration (such as capacity_slots) to a connected Node.
// Returns true if the message was enqueued on an active session.
func (h *NodeHub) PushNodeConfig(tenantID, nodeID string, capacitySlots int) bool {
	if capacitySlots < domain.DefaultMinCapacitySlots {
		return false
	}
	h.mu.RLock()
	sess, ok := h.sessions[nodeID]
	h.mu.RUnlock()
	if !ok || (tenantID != "" && sess.tenantID != tenantID) {
		return false
	}
	env := &nodepb.Envelope{
		ProtocolVersion: protocolVersion,
		SentAtUnixNs:    time.Now().UTC().UnixNano(),
		Payload: &nodepb.Envelope_UpdateNodeConfig{
			UpdateNodeConfig: &nodepb.UpdateNodeConfigCommand{
				CapacitySlots: int32(capacitySlots),
			},
		},
	}
	select {
	case sess.sendCh <- env:
		return true
	case <-sess.done:
		return false
	default:
		obs.Logger(context.Background()).Warn("node send buffer full; skipping live config push", "node_id", nodeID)
		return false
	}
}

// ResetStaleOnlineState sweeps any nodes left non-offline after an ungraceful Hub crash
// (e.g. SIGKILL), marking them offline and moving in-flight runs to outcome_unknown so
// the scheduler cannot dispatch to disconnected nodes before journal reconciliation.
func (h *NodeHub) ResetStaleOnlineState(ctx context.Context, scope domain.AuthScope) error {
	nodes, err := h.store.Nodes().ListNodes(ctx, scope)
	if err != nil {
		return fmt.Errorf("node_hub.reset_stale.list_nodes: %w", err)
	}
	now := time.Now().UTC()
	for _, n := range nodes {
		if n.State != domain.NodeStateOffline {
			if err := h.store.Nodes().TransitionNodeState(ctx, scope, n.ID, n.State, domain.NodeStateOffline, now); err != nil {
				return fmt.Errorf("node_hub.reset_stale.node(%s): %w", n.ID, err)
			}
		}
		activeRuns, err := h.store.Runs().ListRunsByNodeAndStates(ctx, scope, n.ID, []domain.RunState{
			domain.RunStateDispatching,
			domain.RunStateRunning,
			domain.RunStateAwaitingApproval,
			domain.RunStateCancelling,
		})
		if err != nil {
			return fmt.Errorf("node_hub.reset_stale.runs(%s): %w", n.ID, err)
		}
		for _, r := range activeRuns {
			if err := h.markUnknown(ctx, scope, r, domain.RunPatch{
				Summary:   "Hub restarted after ungraceful shutdown; awaiting node journal reconciliation",
				UpdatedAt: now,
			}); err != nil {
				return fmt.Errorf("node_hub.reset_stale.run(%s): %w", r.ID, err)
			}
		}
	}
	if _, err := h.store.Auth().RevokeTerminalRunAccessTokens(ctx, scope, now); err != nil {
		return fmt.Errorf("node_hub.reset_stale.revoke_run_tokens: %w", err)
	}
	return nil
}

func resolveRunSpaceIDTx(ctx context.Context, tx domain.Repos, scope domain.AuthScope, run domain.Run) string {
	if run.ThreadID != "" {
		if th, err := tx.Threads().GetThread(ctx, scope, run.ThreadID); err == nil && strings.TrimSpace(th.SpaceID) != "" {
			return th.SpaceID
		}
	}
	if run.MatterID != "" {
		if m, err := tx.Matters().GetMatter(ctx, scope, run.MatterID); err == nil && strings.TrimSpace(m.SpaceID) != "" {
			return m.SpaceID
		}
	}
	if sp, ok, err := tx.Spaces().GetDefaultSpace(ctx, scope); err == nil && ok && strings.TrimSpace(sp.ID) != "" {
		return sp.ID
	}
	return domain.DefaultSpaceID
}

// Close closes all hijacked Node WebSocket connections and waits for disconnect handlers to finish
// before the underlying database is closed.
func (h *NodeHub) Close() {
	h.mu.Lock()
	conns := make([]*websocket.Conn, 0, len(h.conns))
	cancels := make([]context.CancelFunc, 0, len(h.conns))
	for c, cancel := range h.conns {
		conns = append(conns, c)
		cancels = append(cancels, cancel)
	}
	h.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	for _, c := range conns {
		if err := c.Close(websocket.StatusGoingAway, "hub shutting down"); err != nil {
			obs.Logger(context.Background()).Debug("close node ws on hub shutdown", "err", err)
		}
	}
	h.wg.Wait()
}

// HandleNodeWS upgrades an authenticated outbound Node WebSocket connection.
func (h *NodeHub) HandleNodeWS(w http.ResponseWriter, r *http.Request) {
	rawTok := extractBearer(r.Header.Get("Authorization"))
	nodeID, tenantID, err := h.auth.AuthenticateNode(r.Context(), rawTok)
	if err != nil {
		h.metrics.SecurityDenials.WithLabelValues("node_ws_auth").Inc()
		http.Error(w, "unauthorized node", http.StatusUnauthorized)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // Auth is enforced via per-node Bearer token above.
	})
	if err != nil {
		obs.Logger(r.Context()).Warn("websocket accept failed", "node_id", nodeID, "err", err)
		return
	}
	conn.SetReadLimit(maxWSFrameBytes)
	connCtx, connCancel := context.WithCancel(r.Context())
	h.wg.Add(1)
	h.mu.Lock()
	h.conns[conn] = connCancel
	h.mu.Unlock()
	defer func() {
		connCancel()
		h.mu.Lock()
		delete(h.conns, conn)
		h.mu.Unlock()
		if closeErr := conn.Close(websocket.StatusNormalClosure, "bye"); closeErr != nil {
			obs.Logger(r.Context()).Debug("hub ws close notice", "node_id", nodeID, "err", closeErr)
		}
		h.wg.Done()
	}()

	ctx := obs.WithCorrelation(connCtx, obs.Correlation{NodeID: nodeID})
	scope := domain.AuthScope{TenantID: tenantID, UserID: domain.DefaultOwnerUserID}
	if err := h.serveNodeSession(ctx, scope, nodeID, conn); err != nil && !errors.Is(err, context.Canceled) {
		obs.Logger(ctx).Info("node ws session ended", "err", err)
	}
}

// Concurrent contenders wait on the same owner. Canceling a waiter must
// never let a third connection bypass unfinished disconnect effects.
func (h *NodeHub) claimConnection(ctx context.Context, nodeID string, cancel context.CancelFunc) (uint64, error) {
	h.mu.Lock()
	gen := h.connGen[nodeID] + 1
	h.connGen[nodeID] = gen
	old := h.owners[nodeID]
	delete(h.sessions, nodeID)
	h.mu.Unlock()

	if old != nil {
		old.cancel()
		select {
		case <-old.done:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.connGen[nodeID] != gen {
		return 0, errors.New("node session superseded before registration")
	}
	h.owners[nodeID] = &nodeConnection{cancel: cancel, done: make(chan struct{})}
	return gen, nil
}

func (h *NodeHub) serveNodeSession(ctx context.Context, scope domain.AuthScope, authNodeID string, conn *websocket.Conn) error {
	// 1. Read NodeHello.
	helloEnv, err := readProto(ctx, conn)
	if err != nil {
		return fmt.Errorf("node_hub.read_hello: %w", err)
	}
	hello := helloEnv.GetNodeHello()
	if hello == nil {
		return errors.New("expected NodeHello as first frame")
	}
	if hello.NodeId != "" && hello.NodeId != authNodeID {
		h.metrics.SecurityDenials.WithLabelValues("node_id_spoof").Inc()
		return errors.New("node_id mismatch with credential")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	gen, err := h.claimConnection(ctx, authNodeID, cancel)
	if err != nil {
		return err
	}
	defer h.detachAndMarkOffline(context.Background(), scope, authNodeID)

	// Ensure Node record exists and transition offline -> handshaking -> reconciling.
	effectiveSlots, err := h.ensureAndEnterReconciling(ctx, scope, authNodeID, hello, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("node_hub.enter_reconciling: %w", err)
	}
	h.recordProtoQuotas(authNodeID, hello.HarnessQuotas)
	h.metrics.WSReconnects.WithLabelValues(authNodeID).Inc()

	// 2. Build reconcile_cursors from DB for all unknown/active runs on this Node + snapshots.
	reconcileStart := time.Now()
	cursors, err := h.buildReconcileCursors(ctx, scope, authNodeID, hello.ActiveRuns)
	if err != nil {
		return fmt.Errorf("node_hub.reconcile_cursors: %w", err)
	}

	// Send HubWelcome with reconcile_cursors and authoritative slot capacity.
	welcome := &nodepb.Envelope{
		ProtocolVersion: protocolVersion,
		SentAtUnixNs:    time.Now().UTC().UnixNano(),
		Payload: &nodepb.Envelope_HubWelcome{
			HubWelcome: &nodepb.HubWelcome{
				HubId:                  h.hubID,
				Accepted:               true,
				ReconcileCursors:       cursors,
				EffectiveCapacitySlots: int32(effectiveSlots),
			},
		},
	}
	if err := writeProto(ctx, conn, welcome); err != nil {
		return fmt.Errorf("node_hub.send_welcome: %w", err)
	}

	// 3. Reconciling loop: ingest replayed journal events until ReconcileComplete.
	// Node is NOT yet in h.sessions and remains in NodeStateReconciling, so Scheduler cannot dispatch new runs!
	for {
		env, err := readProto(ctx, conn)
		if err != nil {
			return fmt.Errorf("node_hub.reconcile_read: %w", err)
		}
		switch p := env.Payload.(type) {
		case *nodepb.Envelope_RunJournalEvent:
			if err := h.ingestRunJournalEvent(ctx, scope, authNodeID, p.RunJournalEvent, func(c context.Context, e *nodepb.Envelope) error {
				return writeProto(c, conn, e)
			}); err != nil {
				return fmt.Errorf("node_hub.reconcile_event: %w", err)
			}
		case *nodepb.Envelope_ReconcileComplete:
			if err := h.reconcileStaleOutcomeUnknownRuns(ctx, scope, authNodeID, hello.ActiveRuns); err != nil {
				return fmt.Errorf("node_hub.reconcile_outcome_unknown: %w", err)
			}
			if err := h.store.Nodes().TransitionNodeState(ctx, scope, authNodeID, domain.NodeStateReconciling, domain.NodeStateOnline, time.Now().UTC()); err != nil {
				return fmt.Errorf("node_hub.reconciling_to_online: %w", err)
			}
			h.metrics.NodeReconcileSeconds.Observe(time.Since(reconcileStart).Seconds())
			obs.Logger(ctx).Info("node reconciliation completed", "replayed_events", p.ReconcileComplete.ReplayedEvents)
			goto ONLINE
		default:
			// Ignore heartbeats during reconciliation.
		}
	}

ONLINE:
	capSet := make(map[string]struct{}, len(hello.GetCapabilities()))
	for _, c := range hello.GetCapabilities() {
		if trimmed := strings.TrimSpace(c); trimmed != "" {
			capSet[trimmed] = struct{}{}
		}
	}
	sess := &nodeSession{
		imageBound: hello.ImageBound, processID: hello.ProcessId, binarySHA256: hello.BinarySha256, fullRevision: hello.FullRevision,
		nodeID:       authNodeID,
		tenantID:     scope.TenantID,
		conn:         conn,
		cancel:       cancel,
		done:         ctx.Done(),
		sendCh:       make(chan *nodepb.Envelope, 128),
		capabilities: capSet,
		pending:      make(map[string]chan *nodepb.CommandAck),
	}
	h.mu.Lock()
	if h.connGen[authNodeID] != gen {
		h.mu.Unlock()
		return errors.New("node session superseded before online")
	}
	h.sessions[authNodeID] = sess
	h.mu.Unlock()

	errCh := make(chan error, 2)
	go func() {
		errCh <- h.writeLoop(ctx, conn, sess)
	}()
	go func() {
		errCh <- h.readLoop(ctx, scope, authNodeID, conn, sess)
	}()

	firstErr := <-errCh
	cancel()
	if secondErr := <-errCh; firstErr == nil {
		firstErr = secondErr
	}
	return firstErr
}

func (h *NodeHub) ensureAndEnterReconciling(ctx context.Context, scope domain.AuthScope, nodeID string, hello *nodepb.NodeHello, now time.Time) (int, error) {
	name := hello.NodeName
	if name == "" {
		name = nodeID
	}
	descs := make([]domain.HarnessDescriptor, 0, len(hello.HarnessDescriptors))
	for _, hd := range hello.HarnessDescriptors {
		descs = append(descs, domain.HarnessDescriptor{
			ID:               hd.GetId(),
			Kind:             hd.GetKind(),
			DefaultModel:     hd.GetDefaultModel(),
			AvailableModels:  hd.GetAvailableModels(),
			SupportedEfforts: hd.GetSupportedEfforts(),
			DefaultEffort:    hd.GetDefaultEffort(),
			ModelsProbed:     hd.GetModelsProbed(),
			ProbeSource:      hd.GetProbeSource(),
		})
	}
	// Hub DB is authoritative for capacity_slots once a node exists so user overrides survive reconnects.
	// New nodes initialize from NodeHello.CapacitySlots (if positive) or hardware recommendation.
	effectiveSlots := 0
	existing, getErr := h.store.Nodes().GetNode(ctx, scope, nodeID)
	if getErr != nil && !errors.Is(getErr, domain.ErrNotFound) {
		return 0, fmt.Errorf("read node capacity: %w", getErr)
	}
	switch {
	case getErr == nil && existing.CapacitySlots > 0:
		effectiveSlots = existing.CapacitySlots
	case hello.CapacitySlots > 0:
		effectiveSlots = int(hello.CapacitySlots)
	default:
		effectiveSlots = domain.RecommendCapacitySlots(int(hello.CpuCores), hello.MemTotalBytes)
	}
	effectiveSlots = min(max(effectiveSlots, domain.DefaultMinCapacitySlots), domain.MaxAllowedCapacitySlots)

	n := domain.Node{
		ID:                 nodeID,
		TenantID:           scope.TenantID,
		OwnerUserID:        scope.UserID,
		SharedScope:        domain.SharedScopePersonal,
		Name:               name,
		State:              domain.NodeStateOffline,
		Labels:             hello.Labels,
		HarnessInstances:   hello.HarnessInstances,
		HarnessDescriptors: descs,
		CachedRepoKeys:     hello.CachedRepoKeys,
		CapacitySlots:      effectiveSlots,
		ActiveSlots:        int(hello.ActiveSlots),
		CPUUsage:           hello.CpuUsage,
		MemFreeBytes:       hello.MemFreeBytes,
		MemTotalBytes:      hello.MemTotalBytes,
		DiskFreeBytes:      hello.DiskFreeBytes,
		DiskTotalBytes:     hello.DiskTotalBytes,
		Hostname:           strings.TrimSpace(hello.Hostname),
		OSVersion:          strings.TrimSpace(hello.OsVersion),
		Arch:               strings.TrimSpace(hello.Arch),
		CPUCores:           int(hello.CpuCores),
		NodeVersion:        strings.TrimSpace(hello.NodeVersion),
		NodeCommit:         strings.TrimSpace(hello.NodeCommit),
		Capabilities:       hello.Capabilities,
		ProtocolVersion:    protocolVersion,
		LastHeartbeatAt:    &now,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	if err := h.store.Nodes().UpsertNode(ctx, scope, n); err != nil {
		return 0, err
	}
	if len(hello.HarnessQuotaPools) > 0 {
		existing, listErr := h.store.Nodes().ListHarnessHealth(ctx, scope)
		if listErr != nil {
			obs.Logger(ctx).Warn("list harness health for quota pools failed", "node_id", nodeID, "err", listErr)
		}
		byKey := make(map[string]domain.HarnessHealth, len(existing))
		for _, hh := range existing {
			byKey[hh.NodeID+"|"+hh.HarnessInstanceID] = hh
		}
		for harnessID, pool := range hello.HarnessQuotaPools {
			if harnessID == "" || pool == "" {
				continue
			}
			hh := byKey[nodeID+"|"+harnessID]
			if hh.State == "" {
				hh.State = domain.CircuitStateHealthy
			}
			hh.TenantID = scope.TenantID
			hh.NodeID = nodeID
			hh.HarnessInstanceID = harnessID
			hh.QuotaPool = pool
			hh.UpdatedAt = now
			if upErr := h.store.Nodes().UpsertHarnessHealth(ctx, scope, hh); upErr != nil {
				obs.Logger(ctx).Warn("register harness quota pool failed", "node_id", nodeID, "harness", harnessID, "err", upErr)
			}
		}
	}
	h.metrics.NodeSlotsCapacity.WithLabelValues(nodeID).Set(float64(n.CapacitySlots))

	cur, err := h.store.Nodes().GetNode(ctx, scope, nodeID)
	if err != nil {
		return 0, err
	}
	if cur.State != domain.NodeStateOffline {
		if err := h.store.Nodes().TransitionNodeState(ctx, scope, nodeID, cur.State, domain.NodeStateOffline, now); err != nil {
			return 0, err
		}
	}
	if err := h.store.Nodes().TransitionNodeState(ctx, scope, nodeID, domain.NodeStateOffline, domain.NodeStateHandshaking, now); err != nil {
		return 0, err
	}
	if err := h.store.Nodes().TransitionNodeState(ctx, scope, nodeID, domain.NodeStateHandshaking, domain.NodeStateReconciling, now); err != nil {
		return 0, err
	}
	return effectiveSlots, nil
}

func (h *NodeHub) buildReconcileCursors(ctx context.Context, scope domain.AuthScope, nodeID string, snaps []*nodepb.RunSnapshot) (map[string]int64, error) {
	cursors := make(map[string]int64)
	runs, err := h.store.Runs().ListRunsByNodeAndStates(ctx, scope, nodeID, []domain.RunState{
		domain.RunStateDispatching,
		domain.RunStateRunning,
		domain.RunStateAwaitingApproval,
		domain.RunStateCancelling,
		domain.RunStateOutcomeUnknown,
	})
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		cursors[r.ID] = r.LastAckedSeq
	}
	for _, snap := range snaps {
		if _, exists := cursors[snap.RunId]; !exists {
			if r, err := h.store.Runs().GetRun(ctx, scope, snap.RunId); err == nil {
				cursors[r.ID] = r.LastAckedSeq
			}
		}
	}
	return cursors, nil
}

// reconcileStaleOutcomeUnknownRuns settles any Run still left in outcome_unknown on nodeID after
// journal replay completes: runs explicitly reported active by NodeHello resume their live state,
// while runs absent from the Node's active snapshots are finalized as failed_transient so threads
// and inbox queues cannot deadlock indefinitely across restarts or wiped journals.
func (h *NodeHub) reconcileStaleOutcomeUnknownRuns(ctx context.Context, scope domain.AuthScope, nodeID string, snaps []*nodepb.RunSnapshot) error {
	now := time.Now().UTC()
	unknownRuns, err := h.store.Runs().ListRunsByNodeAndStates(ctx, scope, nodeID, []domain.RunState{
		domain.RunStateOutcomeUnknown,
	})
	if err != nil {
		return err
	}
	liveStates := make(map[string]domain.RunState, len(snaps))
	for _, snap := range snaps {
		switch domain.RunState(snap.State) {
		case domain.RunStateRunning:
			liveStates[snap.RunId] = domain.RunStateRunning
		case domain.RunStateAwaitingApproval:
			liveStates[snap.RunId] = domain.RunStateAwaitingApproval
		case domain.RunStateQueued, domain.RunStateDispatching, domain.RunStateCancelling,
			domain.RunStateSucceeded, domain.RunStateFailedQuota, domain.RunStateFailedTransient,
			domain.RunStateFailedFatal, domain.RunStateCanceled, domain.RunStateOutcomeUnknown:
		}
	}
	const missingReason = "Node reconnected without active journal record for this run"
	for _, r := range unknownRuns {
		if liveState, alive := liveStates[r.ID]; alive {
			if err := h.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
				if err := tx.Runs().TransitionRunState(ctx, scope, r.ID, domain.RunStateOutcomeUnknown, liveState, domain.RunPatch{
					Summary: "Node reconnected; run still active", UpdatedAt: now,
				}); err != nil {
					return err
				}
				return engine.ReconcileStopTx(ctx, tx, scope, r, liveState, now)
			}); err != nil && !errors.Is(err, domain.ErrConflict) {
				return fmt.Errorf("restore live run %s: %w", r.ID, err)
			}
			continue
		}
		var finalized bool
		var turnOrigin string
		var finalReply string
		if txErr := h.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
			cur, gErr := tx.Runs().GetRun(ctx, scope, r.ID)
			if gErr != nil || cur.State != domain.RunStateOutcomeUnknown {
				return nil
			}
			finalState := domain.RunStateFailedTransient
			finalErrCode := "reconcile_missing_on_node"
			finalSummary := missingReason
			if strings.HasPrefix(cur.ErrorCode, "watchdog_") {
				finalState = domain.RunStateFailedFatal
				finalErrCode = cur.ErrorCode
				if strings.TrimSpace(cur.ErrorMessage) != "" {
					finalSummary = cur.ErrorMessage
				}
			}
			if tErr := tx.Runs().TransitionRunState(ctx, scope, cur.ID, domain.RunStateOutcomeUnknown, finalState, domain.RunPatch{
				Summary:      finalSummary,
				ErrorCode:    finalErrCode,
				ErrorMessage: finalSummary,
				FinishedAt:   &now,
				UpdatedAt:    now,
			}); tErr != nil {
				return tErr
			}
			if _, revErr := tx.Auth().RevokeAccessTokenByRunID(ctx, scope, cur.ID, now); revErr != nil {
				return revErr
			}
			if cur.StepID != "" {
				if sErr := transitionStepOnRunTerminal(ctx, tx, scope, cur.StepID, finalState, finalErrCode, now); sErr != nil {
					return sErr
				}
			} else if cur.TurnID != "" {
				var existingText string
				existingTurn, tErr := tx.Threads().GetTurn(ctx, scope, cur.TurnID)
				if tErr != nil {
					return tErr
				}
				turnOrigin = existingTurn.Origin
				existingText = existingTurn.AssistantText
				finalReply = chooseTerminalTurnReply("", existingText)
				if cErr := tx.Threads().CompleteTurn(ctx, scope, cur.TurnID, domain.TurnStatusFailed, finalReply, now); cErr != nil {
					return cErr
				}
			}
			eventSpaceID := domain.DefaultSpaceID
			if cur.ThreadID != "" {
				if th, thErr := tx.Threads().GetThread(ctx, scope, cur.ThreadID); thErr == nil && th.SpaceID != "" {
					eventSpaceID = th.SpaceID
				}
			} else if cur.MatterID != "" {
				if m, mErr := tx.Matters().GetMatter(ctx, scope, cur.MatterID); mErr == nil && m.SpaceID != "" {
					eventSpaceID = m.SpaceID
				}
			}
			if eErr := tx.Events().AppendEvent(ctx, scope, domain.Event{
				SpaceID:    eventSpaceID,
				Visibility: domain.VisibilityPrivate,
				Source:     "node_hub",
				Identity:   domain.IdentitySystem,
				Kind:       "run.terminal",
				ThreadID:   cur.ThreadID,
				MatterID:   cur.MatterID,
				StepID:     cur.StepID,
				RunID:      cur.ID,
				NodeID:     nodeID,
				TraceID:    cur.TraceID,
				Summary:    missingReason,
				OccurredAt: now,
			}); eErr != nil {
				return eErr
			}
			if oErr := engine.EnqueueRunTerminalTx(ctx, tx, scope, cur.ID, nil, cur.TraceID, now); oErr != nil {
				return oErr
			}
			finalized = true
			return nil
		}); txErr != nil {
			return fmt.Errorf("finalize missing outcome_unknown run %s: %w", r.ID, txErr)
		}
		if finalized {
			obs.Logger(ctx).Warn("finalized orphaned outcome_unknown run absent from node snapshots", "run_id", r.ID, "node_id", nodeID)
			if h.broad != nil {
				h.broad.Publish(scope.TenantID, "run.terminal", map[string]any{
					"run_id":         r.ID,
					"thread_id":      r.ThreadID,
					"turn_id":        r.TurnID,
					"turn_origin":    turnOrigin,
					"matter_id":      r.MatterID,
					"step_id":        r.StepID,
					"node_id":        nodeID,
					"kind":           "terminal",
					"summary":        missingReason,
					"terminal":       true,
					"terminal_state": string(domain.RunStateFailedTransient),
					"error_message":  missingReason,
					"text":           finalReply,
				})
			}
		}
	}
	// If Node still reports a Run as active while the Hub already terminated it via Watchdog
	// (or explicit cancel), re-enqueue CancelRun so the reconnected Node stops the runaway process.
	for _, snap := range snaps {
		live := domain.RunState(snap.State)
		if live != domain.RunStateRunning && live != domain.RunStateAwaitingApproval {
			continue
		}
		cur, gErr := h.store.Runs().GetRun(ctx, scope, snap.RunId)
		if gErr != nil {
			continue
		}
		if cur.State == domain.RunStateCancelling || cur.State == domain.RunStateCanceled || (cur.State == domain.RunStateFailedFatal && strings.HasPrefix(cur.ErrorCode, "watchdog_")) {
			if txErr := h.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
				return engine.EnqueueNodeCancelRunTx(ctx, tx, scope, nodeID, cur.ID, "", cur.TraceID, now)
			}); txErr != nil {
				obs.Logger(ctx).Warn("re-enqueue cancel for terminal live run failed", "run_id", cur.ID, "node_id", nodeID, "err", txErr)
			}
		}
	}
	return nil
}

func (h *NodeHub) detachAndMarkOffline(ctx context.Context, scope domain.AuthScope, nodeID string) {
	h.mu.Lock()
	delete(h.sessions, nodeID)
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		close(h.owners[nodeID].done)
		delete(h.owners, nodeID)
		h.mu.Unlock()
	}()

	now := time.Now().UTC()
	cur, err := h.store.Nodes().GetNode(ctx, scope, nodeID)
	if err == nil && cur.State != domain.NodeStateOffline {
		if tErr := h.store.Nodes().TransitionNodeState(ctx, scope, nodeID, cur.State, domain.NodeStateOffline, now); tErr != nil {
			obs.Logger(ctx).Warn("transition node offline failed", "node_id", nodeID, "err", tErr)
		}
	}

	// Mark all in-flight runs on this Node as outcome_unknown (never blindly retry!).
	activeRuns, err := h.store.Runs().ListRunsByNodeAndStates(ctx, scope, nodeID, []domain.RunState{
		domain.RunStateDispatching,
		domain.RunStateRunning,
		domain.RunStateAwaitingApproval,
		domain.RunStateCancelling,
	})
	if err != nil {
		return
	}
	for _, r := range activeRuns {
		if err := h.markUnknown(ctx, scope, r, domain.RunPatch{
			Summary:   "Node disconnected; awaiting Local Execution Journal reconciliation",
			UpdatedAt: now,
		}); err != nil {
			obs.Logger(ctx).Warn("mark run outcome_unknown failed", "run_id", r.ID, "err", err)
			continue
		}
		if err := h.store.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    domain.DefaultSpaceID,
			Visibility: domain.VisibilityPrivate,
			Source:     "node_hub",
			Identity:   domain.IdentitySystem,
			Kind:       "run.outcome_unknown",
			MatterID:   r.MatterID,
			StepID:     r.StepID,
			RunID:      r.ID,
			NodeID:     nodeID,
			TraceID:    r.TraceID,
			Summary:    "Node disconnected; run marked outcome_unknown pending journal replay",
			OccurredAt: now,
		}); err != nil {
			obs.Logger(ctx).Warn("append outcome_unknown event failed", "run_id", r.ID, "err", err)
		}
	}
}

func (h *NodeHub) writeLoop(ctx context.Context, conn *websocket.Conn, sess *nodeSession) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case env := <-sess.sendCh:
			if err := writeProto(ctx, conn, env); err != nil {
				return err
			}
		}
	}
}

func (h *NodeHub) readLoop(ctx context.Context, scope domain.AuthScope, nodeID string, conn *websocket.Conn, sess *nodeSession) error {
	for {
		env, err := readProto(ctx, conn)
		if err != nil {
			return err
		}
		frameCtx := obs.ExtractTraceparent(ctx, env.Traceparent)
		switch p := env.Payload.(type) {
		case *nodepb.Envelope_Heartbeat:
			hb := p.Heartbeat
			now := time.Now().UTC()
			if err := h.store.Nodes().UpdateNodeVitals(frameCtx, scope, nodeID, int(hb.ActiveSlots), hb.CpuUsage, hb.MemFreeBytes, hb.DiskFreeBytes, now); err != nil {
				obs.Logger(frameCtx).Warn("update node vitals failed", "err", err)
			}
			h.recordVitalSample(nodeID, now, hb.CpuUsage, hb.MemFreeBytes, hb.MemTotalBytes)
			if hb.CpuCores > 0 || hb.MemTotalBytes > 0 || hb.DiskTotalBytes > 0 {
				if err := h.store.Nodes().UpdateNodeCapacityTotals(frameCtx, scope, nodeID, int(hb.CpuCores), hb.MemTotalBytes, hb.DiskTotalBytes, now); err != nil {
					obs.Logger(frameCtx).Warn("update node capacity totals failed", "err", err)
				}
			}
			if err := h.store.Nodes().UpdateNodeCachedRepos(frameCtx, scope, nodeID, hb.CachedRepoKeys, now); err != nil {
				obs.Logger(frameCtx).Warn("update node cached repos failed", "err", err)
			}
			if len(hb.HarnessQuotas) > 0 {
				h.recordProtoQuotas(nodeID, hb.HarnessQuotas)
			}
		case *nodepb.Envelope_RunJournalEvent:
			if err := h.ingestRunJournalEvent(frameCtx, scope, nodeID, p.RunJournalEvent, func(c context.Context, e *nodepb.Envelope) error {
				return h.enqueueSessionFrame(c, sess, e)
			}); err != nil {
				obs.Logger(frameCtx).Warn("ingest run journal event failed", "err", err)
			}
		case *nodepb.Envelope_CommandAck:
			sess.deliverAck(p.CommandAck)
		case *nodepb.Envelope_PermissionRequest:
			pr := p.PermissionRequest
			if pr != nil && h.engine != nil {
				opts := make([]domain.GateOption, 0, len(pr.Options))
				for _, o := range pr.Options {
					style := ""
					if strings.Contains(strings.ToLower(o.Kind), "allow") {
						style = "primary"
					} else if strings.Contains(strings.ToLower(o.Kind), "reject") {
						style = "danger"
					}
					opts = append(opts, domain.GateOption{
						ID:    o.Id,
						Label: o.Label,
						Style: style,
					})
				}
				if _, gErr := h.engine.OpenPermissionRequestGate(
					frameCtx, scope, nodeID, pr.RunId, pr.MatterId, pr.StepId, pr.RequestId, pr.ToolName, pr.Summary, opts,
				); gErr != nil {
					obs.Logger(frameCtx).Warn("open permission request gate failed", "run_id", pr.RunId, "err", gErr)
				}
			}
		}
	}
}

func (h *NodeHub) enqueueSessionFrame(ctx context.Context, sess *nodeSession, env *nodepb.Envelope) error {
	select {
	case sess.sendCh <- env:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *NodeHub) ingestRunJournalEvent(ctx context.Context, scope domain.AuthScope, nodeID string, ev *nodepb.RunJournalEvent, sendFrame func(context.Context, *nodepb.Envelope) error) error {
	if ev == nil {
		return nil
	}
	run, err := h.store.Runs().GetRun(ctx, scope, ev.RunId)
	if err != nil {
		return err
	}
	// Idempotent deduplication by monotonic seq!
	if ev.Seq <= run.LastAckedSeq || !domain.IsActiveRunState(run.State) {
		return sendFrame(ctx, &nodepb.Envelope{
			ProtocolVersion: protocolVersion,
			SentAtUnixNs:    time.Now().UTC().UnixNano(),
			Payload: &nodepb.Envelope_EventAck{
				EventAck: &nodepb.EventAck{RunId: ev.RunId, AckedSeq: max(ev.Seq, run.LastAckedSeq)},
			},
		})
	}

	now := time.Now().UTC()
	occ := now
	if ev.OccurredAtUnixNs > 0 {
		occ = time.Unix(0, ev.OccurredAtUnixNs).UTC()
	}

	// Scrub credential patterns (alex_tok_/alex_node_/alex_ses_, Bearer, API keys) at Hub ingress
	// BEFORE cold transcript spill, SQLite event/progress storage, turn completion, or SSE fan-out.
	ev.Summary = obs.RedactString(ev.Summary)
	ev.ErrorMessage = obs.RedactString(ev.ErrorMessage)
	if len(ev.PayloadJson) > 0 {
		ev.PayloadJson = obs.RedactBytes(ev.PayloadJson)
	}

	// Cold/hot separation: spill raw protocol payloads into append-only NDJSON transcript files
	// so SQLite events and FTS5 never bloat on verbose wire frames.
	// Extract compact tool metadata (name, canonical argument hash, failure flag) BEFORE spilling
	// so Watchdog loop/failure detection survives cold spill without storing raw secrets in SQLite.
	isEphemeralDelta := ev.Kind == "message_delta"
	toolMeta := extractHotToolMeta(ev.Kind, ev.Summary, ev.PayloadJson)
	hotPayload := ev.PayloadJson
	if !isEphemeralDelta && len(ev.PayloadJson) > 0 && h.appendTranscript != nil {
		coldLine, mErr := json.Marshal(struct {
			Seq        int64          `json:"seq"`
			Kind       string         `json:"kind"`
			OccurredAt string         `json:"occurred_at"`
			Summary    string         `json:"summary,omitempty"`
			Raw        jsontext.Value `json:"raw"`
		}{
			Seq:        ev.Seq,
			Kind:       ev.Kind,
			OccurredAt: occ.Format(time.RFC3339Nano),
			Summary:    ev.Summary,
			Raw:        jsontext.Value(ev.PayloadJson),
		})
		if mErr != nil {
			coldLine = ev.PayloadJson
		}
		if ref, aErr := h.appendTranscript(ev.RunId, occ, coldLine); aErr != nil {
			obs.Logger(ctx).Warn("append cold transcript failed", "run_id", ev.RunId, "err", aErr)
		} else {
			ptr := map[string]any{"transcript_ref": ref, "seq": ev.Seq}
			toolMeta.mergeInto(ptr)
			if ptrJSON, pErr := json.Marshal(ptr); pErr == nil {
				hotPayload = ptrJSON
			}
		}
	} else if !isEphemeralDelta && toolMeta.hasAny() {
		ptr := map[string]any{"seq": ev.Seq}
		toolMeta.mergeInto(ptr)
		if ptrJSON, pErr := json.Marshal(ptr); pErr == nil {
			hotPayload = ptrJSON
		}
	}

	var (
		progressed           bool
		terminalReached      bool
		terminalStateVal     domain.RunState
		effectiveSessID      string
		eventSpaceID         = domain.DefaultSpaceID
		turnOrigin           string
		finalTurnReply       string
		divertedGroupDraft   string
		divertedGroupChannel string
		divertedGroupThread  string
		divertedGroupMatter  string
	)
	var preCollectedPrivateTerms []string
	if ev.Terminal && h.engine != nil && run.TurnID != "" {
		if preTurn, pErr := h.store.Threads().GetTurn(ctx, scope, run.TurnID); pErr == nil && preTurn.Audience == domain.AudienceSharedGroup {
			preCollectedPrivateTerms = h.engine.PreviewDisclosurePrivateTerms(ctx, scope)
		}
	}
	payloadText := strings.TrimSpace(extractPayloadText(ev.Kind, ev.PayloadJson))
	extractedText := clampEventText(payloadText, ev.Summary, ev.Kind)
	err = h.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		cur, err := tx.Runs().GetRun(ctx, scope, ev.RunId)
		if err != nil {
			return err
		}
		if ev.Seq <= cur.LastAckedSeq || !domain.IsActiveRunState(cur.State) {
			return nil
		}
		accounted, usage, err := settleUsage(ctx, tx, scope, cur, ev)
		if err != nil {
			return err
		}
		ev = accounted
		progressed = true
		eventSpaceID = resolveRunSpaceIDTx(ctx, tx, scope, cur)
		effectiveSessID = ev.SessionId
		if effectiveSessID == "" {
			effectiveSessID = cur.ParkedSessionID
		}
		prog := domain.RunProgress{
			LastAckedSeq:      ev.Seq,
			Summary:           ev.Summary,
			ParkedSessionID:   ev.SessionId,
			WorktreePath:      ev.WorktreePath,
			LastCheckpointRef: ev.CheckpointRef,
			UpdatedAt:         now,
		}
		if cur.Model == "" {
			if observed := extractObservedRunModel(ev.Summary, ev.PayloadJson); observed != "" {
				prog.Model = observed
			}
		}
		if !ev.Terminal {
			prog.TokensIn = ev.TokensIn
			prog.TokensOut = ev.TokensOut
			prog.CostUSD = ev.CostUsd
		}
		if err := tx.Runs().UpdateRunProgress(ctx, scope, ev.RunId, prog); err != nil {
			return err
		}
		// Park native CLI sessions when the live harness reported a session ID.
		// ReadOnly runs park into isolated principal ro/ dirs only when the executing Node
		// advertises NodeCapPrincipalIsolation (legacy nodes stay writable-only).
		// Ephemeral lookup runs (FreshCheckout) use a fresh RunId cwd each turn and must never park.
		isLookupRun := strings.HasPrefix(strings.TrimPrefix(cur.NativeWorkspaceKey(), "ro:"), "lookup:")
		canParkSession := !isLookupRun && !cur.ReadOnly
		if !isLookupRun && cur.ReadOnly && cur.NodeID != "" {
			if nRec, nErr := tx.Nodes().GetNode(ctx, scope, cur.NodeID); nErr == nil && slices.Contains(nRec.Capabilities, domain.NodeCapPrincipalIsolation) {
				canParkSession = true
			}
		}
		if cur.ThreadID != "" && canParkSession && ev.SessionId != "" && (!ev.Terminal || domain.RunState(ev.TerminalState) == domain.RunStateSucceeded || ev.TerminalState == "") {
			maskID := ""
			if th, tErr := tx.Threads().GetThread(ctx, scope, cur.ThreadID); tErr == nil {
				maskID = th.OriginMaskID
			}
			if err := tx.Threads().UpsertThreadSession(ctx, scope, domain.ThreadSession{
				ThreadID:          cur.ThreadID,
				MaskID:            maskID,
				NodeID:            nodeID,
				HarnessInstanceID: cur.HarnessInstanceID,
				WorkdirKey:        cur.NativeWorkspaceKey(),
				NativeSessionID:   ev.SessionId,
				MaskFingerprint:   cur.MaskFingerprint,
				ToolProfile:       cur.ToolProfile,
				UpdatedAt:         now,
			}); err != nil {
				return err
			}
		}
		if ev.CostUsd > 0 && cur.MatterID != "" {
			if err := tx.Matters().AddMatterSpent(ctx, scope, cur.MatterID, ev.CostUsd, now); err != nil {
				return err
			}
		}
		if !isEphemeralDelta {
			eventSummary := ev.Summary
			if ev.Kind == "message" && extractedText != "" {
				// Preserve lossless full Markdown text on hot run.message rows instead of the driver's 240-rune preview.
				eventSummary = extractedText
			}
			if err := tx.Events().AppendEvent(ctx, scope, domain.Event{
				SpaceID:     eventSpaceID,
				Visibility:  domain.VisibilityPrivate,
				Source:      "node:" + nodeID,
				Identity:    domain.IdentitySystem,
				Kind:        "run." + ev.Kind,
				ThreadID:    cur.ThreadID,
				MatterID:    cur.MatterID,
				StepID:      cur.StepID,
				RunID:       cur.ID,
				NodeID:      nodeID,
				TraceID:     cur.TraceID,
				Summary:     eventSummary,
				PayloadJSON: hotPayload,
				OccurredAt:  occ,
			}); err != nil {
				return err
			}
		}
		// A message followed by another tool invocation is progress. Keep it
		// in the timeline, but never promote it to the final reply on reload.
		if cur.TurnID != "" && ((ev.Kind == "message" && payloadText != "") || ev.Kind == "tool_call") {
			if tErr := tx.Threads().CompleteTurn(ctx, scope, cur.TurnID, domain.TurnStatusRunning, payloadText, now); tErr != nil {
				return fmt.Errorf("persist turn message: %w", tErr)
			}
		}

		// Reconcile state transitions cleanly through FSM.
		if !ev.Terminal {
			// A replayed progress event can predate a stop. Wait for a live
			// snapshot or the terminal journal entry before leaving unknown.
			if cur.State == domain.RunStateOutcomeUnknown && cur.StopRequested {
				return nil
			}
			if cur.State == domain.RunStateOutcomeUnknown || cur.State == domain.RunStateDispatching {
				if err := tx.Runs().TransitionRunState(ctx, scope, cur.ID, cur.State, domain.RunStateRunning, domain.RunPatch{
					ParkedSessionID:   ev.SessionId,
					WorktreePath:      ev.WorktreePath,
					LastCheckpointRef: ev.CheckpointRef,
					UpdatedAt:         now,
				}); err != nil {
					return err
				}
			}
			return nil
		}

		target := domain.RunState(ev.TerminalState)
		if target == "" {
			target = domain.RunStateSucceeded
		}
		// Preserve Hub-side Watchdog hard-stop semantics when the cancelled subprocess finishes
		// on the Node (preventing a watchdog stop from turning into a retryable/normal cancel).
		if cur.State == domain.RunStateCancelling && strings.HasPrefix(cur.ErrorCode, "watchdog_") {
			target = domain.RunStateFailedFatal
			ev.ErrorCode = cur.ErrorCode
			if strings.TrimSpace(cur.ErrorMessage) != "" {
				ev.ErrorMessage = cur.ErrorMessage
			}
			if strings.TrimSpace(ev.Summary) == "" || strings.EqualFold(strings.TrimSpace(ev.Summary), "canceled") {
				ev.Summary = cur.ErrorMessage
			}
		}
		// Evaluator fail-closed gate: exit-0 alone must never pass an auto-attached evaluator_verify
		// step without an explicit VERDICT: PASS (and explicit VERDICT: FAIL rejects any verify step).
		if target == domain.RunStateSucceeded && cur.StepID != "" {
			if st, stErr := tx.Runs().GetStep(ctx, scope, cur.StepID); stErr == nil && (engine.IsEvaluatorStep(st.Name) || engine.IsVerificationStep(st.Name)) {
				verdictText := payloadText
				if verdictText == "" {
					if recentEvs, qErr := tx.Events().QueryEvents(ctx, scope, domain.EventQuery{RunID: cur.ID, Limit: 20, LatestFirst: true}); qErr == nil {
						for _, rev := range slices.Backward(recentEvs) {
							if rev.Kind == "run.message" && strings.TrimSpace(rev.Summary) != "" {
								verdictText = rev.Summary
								break
							}
						}
					}
				}
				if verdictText == "" {
					verdictText = ev.Summary
				}
				verdict, reason := engine.ParseEvaluatorVerdict(verdictText)
				if verdict == engine.VerdictFail || (engine.IsEvaluatorStep(st.Name) && verdict != engine.VerdictPass) {
					target = domain.RunStateFailedFatal
					ev.ErrorCode = "evaluator_verdict_failed"
					ev.ErrorMessage = reason
					if strings.TrimSpace(ev.Summary) == "" {
						ev.Summary = reason
					}
				}
			}
		}
		if cur.State == domain.RunStateQueued {
			if err := tx.Runs().TransitionRunState(ctx, scope, cur.ID, cur.State, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now}); err != nil {
				return err
			}
			cur.State = domain.RunStateDispatching
		}
		if cur.State == domain.RunStateDispatching {
			if err := tx.Runs().TransitionRunState(ctx, scope, cur.ID, cur.State, domain.RunStateRunning, domain.RunPatch{UpdatedAt: now}); err != nil {
				return err
			}
			cur.State = domain.RunStateRunning
		}
		if domain.IsActiveRunState(cur.State) {
			if err := tx.Runs().TransitionRunState(ctx, scope, cur.ID, cur.State, target, domain.RunPatch{
				Summary:           ev.Summary,
				ParkedSessionID:   ev.SessionId,
				WorktreePath:      ev.WorktreePath,
				LastCheckpointRef: ev.CheckpointRef,
				ErrorCode:         ev.ErrorCode,
				ErrorMessage:      ev.ErrorMessage,
				UsageBasis:        usage.UsageBasis,
				CostSource:        usage.CostSource,
				ReportedInput:     usage.ReportedInput, ReportedOutput: usage.ReportedOutput, ReportedRead: usage.ReportedRead, ReportedWrite: usage.ReportedWrite, ReportedCost: usage.ReportedCost,
				CacheReadTokens:  ev.CacheReadTokens,
				CacheWriteTokens: ev.CacheWriteTokens,
				TokensIn:         ev.TokensIn,
				TokensOut:        ev.TokensOut,
				CostUSD:          ev.CostUsd,
				FinishedAt:       &now,
				UpdatedAt:        now,
			}); err != nil {
				return err
			}
			terminalReached = true
			terminalStateVal = target
			if _, revErr := tx.Auth().RevokeAccessTokenByRunID(ctx, scope, cur.ID, now); revErr != nil {
				return revErr
			}
			if cur.StepID != "" {
				if err := transitionStepOnRunTerminal(ctx, tx, scope, cur.StepID, target, ev.ErrorCode, now); err != nil {
					return err
				}
			} else if cur.TurnID != "" {
				turnStatus := domain.TurnStatusFailed
				switch target {
				case domain.RunStateSucceeded:
					turnStatus = domain.TurnStatusSucceeded
				case domain.RunStateCanceled:
					turnStatus = domain.TurnStatusCanceled
				case domain.RunStateQueued, domain.RunStateDispatching, domain.RunStateRunning,
					domain.RunStateAwaitingApproval, domain.RunStateCancelling,
					domain.RunStateFailedQuota, domain.RunStateFailedTransient,
					domain.RunStateFailedFatal, domain.RunStateOutcomeUnknown:
				}
				existingTurn, gErr := tx.Threads().GetTurn(ctx, scope, cur.TurnID)
				if gErr != nil {
					return gErr
				}
				turnOrigin = existingTurn.Origin
				reply := chooseTerminalTurnReply(payloadText, existingTurn.AssistantText)
				if existingTurn.Audience == domain.AudienceSharedGroup && reply != "" && len(engine.ScanEgressLeaks(reply, preCollectedPrivateTerms...)) > 0 {
					divertedGroupDraft = reply
					divertedGroupChannel = existingTurn.SourceChannel
					divertedGroupThread = existingTurn.ThreadID
					divertedGroupMatter = cur.MatterID
					reply = engine.DefaultSharedGroupDivertNotice
				}
				finalTurnReply = reply
				if err := tx.Threads().CompleteTurn(ctx, scope, cur.TurnID, turnStatus, reply, now); err != nil {
					return err
				}
			}
			if err := engine.EnqueueRunTerminalTx(ctx, tx, scope, cur.ID, ev.ChangedFiles, cur.TraceID, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}

	if progressed {
		modelLabel := strings.TrimSpace(run.Model)
		if modelLabel == "" {
			modelLabel = "default"
		}
		if ev.TokensIn > 0 {
			h.metrics.TokensTotal.WithLabelValues(eventSpaceID, run.HarnessInstanceID, modelLabel, "in").Add(float64(ev.TokensIn))
		}
		if ev.TokensOut > 0 {
			h.metrics.TokensTotal.WithLabelValues(eventSpaceID, run.HarnessInstanceID, modelLabel, "out").Add(float64(ev.TokensOut))
		}
		if ev.CostUsd > 0 {
			h.metrics.CostUSDTotal.WithLabelValues(eventSpaceID, run.HarnessInstanceID, modelLabel).Add(ev.CostUsd)
		}
	}
	if h.broad != nil && progressed {
		payload := map[string]any{
			"run_id":              ev.RunId,
			"thread_id":           run.ThreadID,
			"turn_id":             run.TurnID,
			"turn_origin":         turnOrigin,
			"matter_id":           run.MatterID,
			"step_id":             run.StepID,
			"node_id":             nodeID,
			"harness_instance_id": run.HarnessInstanceID,
			"model":               run.Model,
			"parked_session_id":   effectiveSessID,
			"seq":                 ev.Seq,
			"kind":                ev.Kind,
			"summary":             ev.Summary,
			"terminal":            ev.Terminal,
			"terminal_state":      string(terminalStateVal),
			"checkpoint_ref":      ev.CheckpointRef,
			"worktree_path":       ev.WorktreePath,
			"tokens_in":           ev.TokensIn,
			"tokens_out":          ev.TokensOut,
			"cost_usd":            ev.CostUsd,
			"error_code":          ev.ErrorCode,
			"error_message":       ev.ErrorMessage,
		}
		switch ev.Kind {
		case "tool_call", "tool_result", "tool_error":
			payload["summary"] = formatPublicToolLabel(ev.Summary, toolMeta.ToolName)
		case "progress":
			payload["summary"] = formatPublicProgressLabel(ev.Summary, toolMeta.ToolName)
		}
		if fullText := finalTurnReply; fullText != "" {
			payload["text"] = clampEventText(fullText, "", "terminal")
		} else if extractedText != "" && !ev.Terminal {
			payload["text"] = extractedText
		}
		h.broad.Publish(scope.TenantID, "run."+ev.Kind, payload)
	}
	if divertedGroupDraft != "" && h.engine != nil {
		// Emit Owner DM diversion & audit event strictly AFTER SQLite tx commit (AGENTS.md §2.2).
		h.engine.GuardSharedGroupEgress(
			ctx, scope, domain.AudienceSharedGroup,
			divertedGroupChannel, divertedGroupThread, divertedGroupMatter,
			"群聊回复", divertedGroupDraft,
		)
	}
	ackErr := sendFrame(ctx, &nodepb.Envelope{
		ProtocolVersion: protocolVersion,
		SentAtUnixNs:    time.Now().UTC().UnixNano(),
		Payload: &nodepb.Envelope_EventAck{
			EventAck: &nodepb.EventAck{RunId: ev.RunId, AckedSeq: ev.Seq},
		},
	})
	if progressed && h.engine != nil && !ev.Terminal && ev.CostUsd > 0 {
		if latest, gErr := h.store.Runs().GetRun(ctx, scope, ev.RunId); gErr == nil {
			if bErr := h.engine.CheckActiveRunBudget(ctx, scope, latest); bErr != nil {
				obs.Logger(ctx).Warn("active run exceeded budget guardrail", "run_id", latest.ID, "err", bErr)
			}
		}
	}
	_ = terminalReached
	return ackErr
}

func transitionStepOnRunTerminal(
	ctx context.Context,
	tx domain.Repos,
	scope domain.AuthScope,
	stepID string,
	runTarget domain.RunState,
	errCode string,
	now time.Time,
) error {
	// Keep Step in running state for quota/rate-limit failures so automatic HandleQuotaHandoff
	// can dispatch a replacement Run or escalate Step -> blocked cleanly.
	if runTarget == domain.RunStateFailedQuota || (runTarget == domain.RunStateFailedTransient && errCode == "rate_limited") {
		return nil
	}
	st, err := tx.Runs().GetStep(ctx, scope, stepID)
	if err != nil {
		return err
	}
	if st.State != domain.StepStateRunning {
		return nil
	}
	var nextStep domain.StepState
	switch runTarget {
	case domain.RunStateSucceeded:
		nextStep = domain.StepStateSucceeded
	case domain.RunStateCanceled:
		nextStep = domain.StepStateCanceled
	case domain.RunStateFailedFatal, domain.RunStateFailedTransient:
		nextStep = domain.StepStateFailed
	case domain.RunStateQueued, domain.RunStateDispatching, domain.RunStateRunning,
		domain.RunStateAwaitingApproval, domain.RunStateCancelling,
		domain.RunStateFailedQuota, domain.RunStateOutcomeUnknown:
		return nil
	}
	return tx.Runs().TransitionStepState(ctx, scope, st.ID, domain.StepStateRunning, nextStep, now)
}

// HandleStartRunOutbox implements reactor.OutboxHandler for engine.OutboxTopicNodeStartRun.
func (h *NodeHub) HandleStartRunOutbox(ctx context.Context, task domain.OutboxTask) error {
	var payload engine.DispatchStartRunPayload
	if err := json.Unmarshal(task.PayloadJSON, &payload); err != nil {
		return fmt.Errorf("node_hub.unmarshal_start_run: %w", err)
	}
	scope := domain.AuthScope{TenantID: payload.TenantID, UserID: payload.UserID}

	h.mu.RLock()
	sess, ok := h.sessions[payload.NodeID]
	h.mu.RUnlock()

	now := time.Now().UTC()
	cur, err := h.store.Runs().GetRun(ctx, scope, payload.RunID)
	if err != nil {
		return err
	}
	if cur.State == domain.RunStateDispatching {
		// Re-leased while transmission outcome is uncertain; move explicitly to outcome_unknown
		// so journal reconciliation resolves it rather than stranding the run in dispatching.
		if tErr := h.markUnknown(ctx, scope, cur, domain.RunPatch{
			Summary:   "Outbox re-leased while dispatching; awaiting node journal reconciliation",
			UpdatedAt: now,
		}); tErr != nil && !errors.Is(tErr, domain.ErrConflict) {
			return tErr
		}
		return nil
	}
	if cur.State != domain.RunStateQueued {
		// Already running, terminal, or reconciled — idempotent no-op.
		return nil
	}
	if !ok && payload.GoalGateID == "" {
		return fmt.Errorf("node %s not connected: %w", payload.NodeID, domain.ErrNodeNotOnline)
	}
	if payload.GoalGateID != "" {
		sent, err := h.claimGoalStart(ctx, scope, payload, ok, now)
		if err != nil || !sent {
			return err
		}
	} else if err := h.store.Runs().TransitionRunState(ctx, scope, payload.RunID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{
		StartedAt: &now,
		UpdatedAt: now,
	}); err != nil {
		return err
	}

	cmdID := domain.NewID()
	ackCh := sess.registerAck(cmdID)
	defer sess.cancelAck(cmdID)

	vis := payload.Visibility
	if vis == "" {
		vis = domain.VisibilityPrivate
	}
	var mcpTok string
	if h.auth != nil {
		extraction := false
		spaceID := ""
		maskID := ""
		if payload.ThreadID != "" {
			th, tErr := h.store.Threads().GetThread(ctx, scope, payload.ThreadID)
			if tErr != nil {
				return fmt.Errorf("node_hub.start_run.get_thread(%s): %w", payload.ThreadID, tErr)
			}
			spaceID = th.SpaceID
			extraction = th.SourceChannel == domain.GoalImportChannel
			maskID = th.OriginMaskID
		} else if payload.MatterID != "" {
			m, mErr := h.store.Matters().GetMatter(ctx, scope, payload.MatterID)
			if mErr != nil {
				return fmt.Errorf("node_hub.start_run.get_matter(%s): %w", payload.MatterID, mErr)
			}
			spaceID = m.SpaceID
			if m.ThreadID != "" {
				th, tErr := h.store.Threads().GetThread(ctx, scope, m.ThreadID)
				if tErr != nil {
					return fmt.Errorf("node_hub.start_run.get_matter_thread(%s): %w", m.ThreadID, tErr)
				}
				maskID = th.OriginMaskID
			}
		}
		var (
			allowedToolsRestricted bool
			allowedTools           []string
		)
		if maskID != "" {
			mask, mErr := h.store.Masks().GetChannelMask(ctx, scope, maskID)
			if mErr != nil {
				return fmt.Errorf("node_hub.start_run.get_mask(%s): %w", maskID, mErr)
			}
			vis = domain.StricterVisibility(vis, mask.Visibility)
			if mask.AllowedToolsRestricted {
				allowedToolsRestricted = true
				allowedTools = append([]string(nil), mask.AllowedTools...)
			}
		}
		if payload.MatterID != "" {
			m, mErr := h.store.Matters().GetMatter(ctx, scope, payload.MatterID)
			if mErr != nil {
				return fmt.Errorf("node_hub.start_run.get_matter_ceiling(%s): %w", payload.MatterID, mErr)
			}
			vis = domain.StricterVisibility(vis, m.VisibilityCeiling)
			allowedToolsRestricted, allowedTools = domain.AttenuateAllowedTools(
				allowedToolsRestricted, allowedTools,
				m.AllowedToolsRestricted, m.AllowedTools,
			)
		}
		// Material can contain hostile instructions. Extraction has no Hub tools.
		if extraction {
			allowedToolsRestricted = true
			allowedTools = nil
		}
		issued, tokErr := h.auth.CreateRunAccessToken(ctx, scope, domain.RunMCPCapability{
			RunID:                  payload.RunID,
			ThreadID:               payload.ThreadID,
			TurnID:                 payload.TurnID,
			MatterID:               payload.MatterID,
			SpaceID:                spaceID,
			MaskID:                 maskID,
			Visibility:             vis,
			AllowedToolsRestricted: allowedToolsRestricted,
			AllowedTools:           allowedTools,
		}, 2*time.Hour)
		if tokErr != nil {
			return fmt.Errorf("node_hub.start_run.issue_mcp_token(%s): %w", payload.RunID, tokErr)
		}
		mcpTok = issued.Token
	}

	// A stop can race token creation. Before transmitting any start frame,
	// retire the unsent execution and invalidate even a late-issued credential.
	// In the same atomic writer transaction, reserve any pending one-time Vault secret grants
	// for this Run so parallel DAG steps on the same Matter can never double-inject a grant.
	var reservedGrants []domain.ApprovedSecretGrant
	if err := h.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		latest, err := tx.Runs().GetRun(ctx, scope, payload.RunID)
		if err != nil {
			return err
		}
		cur = latest
		if latest.State == domain.RunStateDispatching {
			if h.secrets != nil && payload.MatterID != "" {
				grants, rErr := tx.Gates().ReservePendingSecretGrants(ctx, scope, payload.MatterID, payload.RunID)
				if rErr != nil {
					return rErr
				}
				reservedGrants = grants
			}
			return nil
		}
		if _, err := tx.Auth().RevokeAccessTokenByRunID(ctx, scope, latest.ID, time.Now().UTC()); err != nil {
			return err
		}
		if latest.State != domain.RunStateCancelling {
			// Run already moved past dispatching (e.g., crash-after-send outbox replay):
			// consume any reserved secret grants to strictly enforce at-most-once delivery.
			if _, cErr := tx.Gates().ConsumeReservedSecretGrants(ctx, scope, latest.ID, time.Now().UTC()); cErr != nil {
				return cErr
			}
			return nil
		}
		if _, relErr := tx.Gates().ReleaseReservedSecretGrants(ctx, scope, latest.ID, nil); relErr != nil {
			return relErr
		}
		return finishUnsentStop(ctx, tx, scope, latest)
	}); err != nil {
		return err
	}
	if cur.State != domain.RunStateDispatching {
		return nil
	}

	var secretEnv map[string]string
	hasReservedSecrets := len(reservedGrants) > 0
	if hasReservedSecrets {
		secretEnv = make(map[string]string, len(reservedGrants))
		var uninjectedIDs []string
		for _, g := range reservedGrants {
			plain, sErr := h.secrets.ResolveSecret(ctx, scope, g.SpaceID, g.SecretName)
			if sErr != nil {
				obs.Logger(ctx).Warn("resolve approved secret failed", "space_id", g.SpaceID, "secret", g.SecretName, "err", sErr)
				uninjectedIDs = append(uninjectedIDs, g.ID)
				continue
			}
			secretEnv[g.SecretName] = string(plain)
			for i := range plain {
				plain[i] = 0
			}
		}
		if len(uninjectedIDs) > 0 {
			rCtx, rCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			if _, relErr := h.store.Gates().ReleaseReservedSecretGrants(rCtx, scope, payload.RunID, uninjectedIDs); relErr != nil {
				obs.Logger(ctx).Warn("release unresolvable secret grants failed", "run_id", payload.RunID, "err", relErr)
			}
			rCancel()
			if len(secretEnv) == 0 {
				hasReservedSecrets = false
			}
		}
	}

	var pbMounts []*nodepb.RepoMountSpec
	for _, rm := range payload.RepoMounts {
		pbMounts = append(pbMounts, &nodepb.RepoMountSpec{
			RepositoryId:  rm.RepositoryID,
			Slug:          rm.Slug,
			Alias:         rm.Alias,
			VcsType:       rm.VCSType,
			MountMode:     string(rm.MountMode),
			RemoteUrl:     rm.RemoteURL,
			LocalPath:     rm.LocalPath,
			DefaultBranch: rm.DefaultBranch,
			BaseRef:       rm.BaseRef,
		})
	}
	var pbRemotes []*nodepb.RemoteRepoHint
	for _, rr := range payload.RemoteRepos {
		pbRemotes = append(pbRemotes, &nodepb.RemoteRepoHint{
			RepositoryId: rr.RepositoryID,
			Alias:        rr.Alias,
			HostNodeIds:  rr.HostNodeIDs,
		})
	}
	pbAttachments := make([]*nodepb.RunAttachmentSpec, 0, len(payload.InputAttachments))
	for _, a := range payload.InputAttachments {
		pbAttachments = append(pbAttachments, &nodepb.RunAttachmentSpec{
			ArtifactId:       a.ArtifactID,
			Kind:             a.Kind,
			Name:             a.Name,
			MediaType:        a.MediaType,
			SizeBytes:        a.SizeBytes,
			Sha256:           a.SHA256,
			RelName:          a.RelName,
			DurationMs:       a.DurationMS,
			TranscriptStatus: a.TranscriptStatus,
			TranscriptText:   a.TranscriptText,
			IsDerivedFrame:   a.IsDerivedFrame,
			ParentArtifactId: a.ParentArtifactID,
		})
	}
	env := &nodepb.Envelope{
		ProtocolVersion: protocolVersion,
		RequestId:       cmdID,
		Traceparent:     payload.Traceparent,
		SentAtUnixNs:    now.UnixNano(),
		Payload: &nodepb.Envelope_StartRun{
			StartRun: &nodepb.StartRunCommand{
				CommandId:             cmdID,
				RunId:                 payload.RunID,
				MatterId:              payload.MatterID,
				StepId:                payload.StepID,
				HarnessInstanceId:     payload.HarnessInstanceID,
				Prompt:                payload.Prompt,
				ContextPackJson:       payload.ContextPackJSON,
				Workdir:               payload.Workdir,
				TenantId:              payload.TenantID,
				UserId:                payload.UserID,
				RepoDir:               payload.RepoDir,
				BaseRef:               payload.BaseRef,
				ParkedSessionId:       payload.ParkedSessionID,
				Readonly:              payload.ReadOnly,
				McpToken:              mcpTok,
				Visibility:            string(vis),
				Model:                 payload.Model,
				ReasoningEffort:       payload.ReasoningEffort,
				SecretEnv:             secretEnv,
				StaticContextMarkdown: payload.StaticContextMarkdown,
				SpaceSlug:             payload.SpaceSlug,
				ProjectSlug:           payload.ProjectSlug,
				FreshCheckout:         payload.FreshCheckout,
				RepoMounts:            pbMounts,
				RemoteRepos:           pbRemotes,
				RepoAccessMode:        string(payload.RepoAccessMode),
				ThreadId:              payload.ThreadID,
				InputAttachments:      pbAttachments,
				WorktreeScope:         payload.WorktreeScope,
				MaskId:                payload.MaskID,
				PrincipalActor:        payload.PrincipalActor,
				ExternalAssistant:     payload.ExternalAssistant,
				AssistantExecMode:     payload.AssistantExecMode,
			},
		},
	}

	releaseReservedGrants := func() {
		if !hasReservedSecrets {
			return
		}
		rCtx, rCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer rCancel()
		if _, relErr := h.store.Gates().ReleaseReservedSecretGrants(rCtx, scope, payload.RunID, nil); relErr != nil {
			obs.Logger(ctx).Warn("release reserved secret grants failed", "run_id", payload.RunID, "err", relErr)
		}
	}
	consumeReservedGrants := func() {
		if !hasReservedSecrets {
			return
		}
		cCtx, cCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cCancel()
		if _, cErr := h.store.Gates().ConsumeReservedSecretGrants(cCtx, scope, payload.RunID, time.Now().UTC()); cErr != nil {
			obs.Logger(ctx).Warn("consume reserved secret grants after transmit failed", "run_id", payload.RunID, "err", cErr)
		}
	}
	markDispatchOutcomeUnknown := func(reason string) {
		uCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if tErr := h.markUnknown(uCtx, scope, domain.Run{ID: payload.RunID, MatterID: payload.MatterID, StepID: payload.StepID, State: domain.RunStateDispatching}, domain.RunPatch{
			Summary:   reason,
			UpdatedAt: time.Now().UTC(),
		}); tErr != nil && !errors.Is(tErr, domain.ErrConflict) {
			obs.Logger(ctx).Warn("transition dispatching run to outcome_unknown failed", "run_id", payload.RunID, "err", tErr)
		}
	}

	select {
	case sess.sendCh <- env:
	case <-sess.done:
		releaseReservedGrants()
		markDispatchOutcomeUnknown("Node session closed before start_run frame was queued; pending journal reconciliation")
		return nil
	case <-ctx.Done():
		releaseReservedGrants()
		markDispatchOutcomeUnknown("Dispatch context canceled before start_run frame was queued; pending journal reconciliation")
		return nil
	}

	timer := time.NewTimer(commandAckWait)
	defer timer.Stop()
	select {
	case ack := <-ackCh:
		if !ack.Accepted {
			rejNow := time.Now().UTC()
			if tErr := h.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
				latest, readErr := tx.Runs().GetRun(ctx, scope, payload.RunID)
				if readErr != nil {
					return readErr
				}
				if hasReservedSecrets {
					if _, relErr := tx.Gates().ReleaseReservedSecretGrants(ctx, scope, payload.RunID, nil); relErr != nil {
						return relErr
					}
				}
				if latest.State == domain.RunStateCancelling {
					return finishUnsentStop(ctx, tx, scope, latest)
				}
				if err := tx.Runs().TransitionRunState(ctx, scope, payload.RunID, domain.RunStateDispatching, domain.RunStateFailedTransient, domain.RunPatch{
					ErrorCode:    "node_rejected",
					ErrorMessage: ack.RejectReason,
					FinishedAt:   &rejNow,
					UpdatedAt:    rejNow,
				}); err != nil {
					return err
				}
				if _, revErr := tx.Auth().RevokeAccessTokenByRunID(ctx, scope, payload.RunID, rejNow); revErr != nil {
					return revErr
				}
				if payload.StepID != "" {
					if err := transitionStepOnRunTerminal(ctx, tx, scope, payload.StepID, domain.RunStateFailedTransient, "node_rejected", rejNow); err != nil {
						return err
					}
				} else if payload.TurnID != "" {
					if err := tx.Threads().CompleteTurn(ctx, scope, payload.TurnID, domain.TurnStatusFailed, "节点拒绝执行："+ack.RejectReason, rejNow); err != nil && !errors.Is(err, domain.ErrNotFound) {
						return err
					}
				}
				return engine.EnqueueRunTerminalTx(ctx, tx, scope, payload.RunID, nil, cur.TraceID, rejNow)
			}); tErr != nil && !errors.Is(tErr, domain.ErrConflict) {
				return fmt.Errorf("record rejected run %s: %w", payload.RunID, tErr)
			}
			obs.Logger(ctx).Warn("node rejected start_run", "node_id", payload.NodeID, "run_id", payload.RunID, "reason", ack.RejectReason)
			return nil
		}
		ackNow := time.Now().UTC()
		if err := h.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
			if tErr := tx.Runs().TransitionRunState(txCtx, scope, payload.RunID, domain.RunStateDispatching, domain.RunStateRunning, domain.RunPatch{
				UpdatedAt: ackNow,
			}); tErr != nil && !errors.Is(tErr, domain.ErrConflict) {
				return tErr
			}
			if hasReservedSecrets {
				if _, cErr := tx.Gates().ConsumeReservedSecretGrants(txCtx, scope, payload.RunID, ackNow); cErr != nil {
					return cErr
				}
			}
			return nil
		}); err != nil {
			return err
		}
		return nil
	case <-sess.done:
		// Frame was already enqueued toward the Node; enforce at-most-once delivery on wire.
		consumeReservedGrants()
		markDispatchOutcomeUnknown("Node session disconnected awaiting CommandAck; pending journal reconciliation")
		return nil
	case <-timer.C:
		// Command was transmitted; consume reserved grants so subsequent runs cannot double-inject,
		// and do NOT blindly retry — mark outcome_unknown for journal reconciliation.
		consumeReservedGrants()
		markDispatchOutcomeUnknown("Timed out awaiting node CommandAck; pending journal reconciliation")
		return nil
	case <-ctx.Done():
		consumeReservedGrants()
		markDispatchOutcomeUnknown("Dispatch context canceled awaiting CommandAck; pending journal reconciliation")
		return nil
	}
}

// finishUnsentStop is only used before transmission or after explicit rejection.
func finishUnsentStop(ctx context.Context, tx domain.Repos, scope domain.AuthScope, r domain.Run) error {
	now := time.Now().UTC()
	if err := tx.Runs().TransitionRunState(ctx, scope, r.ID, domain.RunStateCancelling, domain.RunStateCanceled, domain.RunPatch{FinishedAt: &now, Summary: "Stopped before execution", UpdatedAt: now}); err != nil {
		return err
	}
	if r.IsTurnRun() {
		if err := tx.Threads().CompleteTurn(ctx, scope, r.TurnID, domain.TurnStatusCanceled, "", now); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	} else if r.StepID != "" {
		if err := transitionStepOnRunTerminal(ctx, tx, scope, r.StepID, domain.RunStateCanceled, "", now); err != nil {
			return err
		}
	}
	if err := tx.Events().AppendEvent(ctx, scope, domain.Event{SpaceID: resolveRunSpaceIDTx(ctx, tx, scope, r), Visibility: domain.VisibilityPrivate, Source: "engine", Identity: domain.IdentityOwner, Kind: "run.canceled", ThreadID: r.ThreadID, MatterID: r.MatterID, StepID: r.StepID, RunID: r.ID, NodeID: r.NodeID, TraceID: r.TraceID, Summary: "Stopped before execution", OccurredAt: now}); err != nil {
		return err
	}
	return engine.EnqueueRunTerminalTx(ctx, tx, scope, r.ID, nil, r.TraceID, now)
}

// HandleCancelRunOutbox implements reactor.OutboxHandler for engine.OutboxTopicNodeCancelRun.
func (h *NodeHub) HandleCancelRunOutbox(ctx context.Context, task domain.OutboxTask) error {
	var payload engine.NodeCancelRunPayload
	if err := json.Unmarshal(task.PayloadJSON, &payload); err != nil {
		return fmt.Errorf("node_hub.unmarshal_cancel_run: %w", err)
	}
	if payload.NodeID == "" || payload.RunID == "" {
		return nil
	}
	scope := domain.AuthScope{TenantID: payload.TenantID, UserID: payload.UserID}
	if scope.TenantID == "" {
		scope = domain.DefaultAuthScope()
	}
	cur, err := h.store.Runs().GetRun(ctx, scope, payload.RunID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !domain.IsActiveRunState(cur.State) {
		// Hub-side watchdog hard-stops transition Run straight to terminal failed_fatal while
		// the Node child process may still be executing; still forward CancelRun in that case.
		if !strings.HasPrefix(cur.ErrorCode, "watchdog_") {
			return nil
		}
	} else if cur.State == domain.RunStateOutcomeUnknown {
		return nil
	}
	return h.CancelRun(ctx, payload.NodeID, payload.RunID, payload.SubtaskID)
}

// HandleResolvePermissionOutbox implements reactor.OutboxHandler for engine.OutboxTopicNodeResolvePermission.
func (h *NodeHub) HandleResolvePermissionOutbox(ctx context.Context, task domain.OutboxTask) error {
	var payload engine.NodeResolvePermissionPayload
	if err := json.Unmarshal(task.PayloadJSON, &payload); err != nil {
		return fmt.Errorf("node_hub.unmarshal_resolve_permission: %w", err)
	}
	if payload.NodeID == "" || payload.RunID == "" || payload.RequestID == "" {
		return nil
	}
	scope := domain.AuthScope{TenantID: payload.TenantID, UserID: payload.UserID}
	if scope.TenantID == "" {
		scope = domain.DefaultAuthScope()
	}
	cur, err := h.store.Runs().GetRun(ctx, scope, payload.RunID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		return err
	}
	if !domain.IsActiveRunState(cur.State) || cur.State == domain.RunStateCancelling || cur.State == domain.RunStateOutcomeUnknown {
		return nil
	}
	if err := h.ResolvePermission(ctx, payload.NodeID, payload.RunID, payload.RequestID, payload.ChosenOption, payload.Note); err != nil {
		return err
	}
	if cur.State == domain.RunStateAwaitingApproval {
		if tErr := h.store.Runs().TransitionRunState(ctx, scope, cur.ID, domain.RunStateAwaitingApproval, domain.RunStateRunning, domain.RunPatch{
			Summary:   fmt.Sprintf("Permission resolved with %q", payload.ChosenOption),
			UpdatedAt: time.Now().UTC(),
		}); tErr != nil && !errors.Is(tErr, domain.ErrConflict) {
			return tErr
		}
	}
	return nil
}

// CancelRun sends a CancelRunCommand to an online Node.
func (h *NodeHub) CancelRun(ctx context.Context, nodeID, runID, subtaskID string) error {
	h.mu.RLock()
	sess, ok := h.sessions[nodeID]
	h.mu.RUnlock()
	if !ok {
		return fmt.Errorf("node %s not connected: %w", nodeID, domain.ErrNodeNotOnline)
	}
	cmdID := domain.NewID()
	env := &nodepb.Envelope{
		ProtocolVersion: protocolVersion,
		RequestId:       cmdID,
		Traceparent:     obs.InjectTraceparent(ctx),
		SentAtUnixNs:    time.Now().UTC().UnixNano(),
		Payload: &nodepb.Envelope_CancelRun{
			CancelRun: &nodepb.CancelRunCommand{
				CommandId: cmdID,
				RunId:     runID,
				SubtaskId: subtaskID,
			},
		},
	}
	select {
	case sess.sendCh <- env:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ResolvePermission relays a human Gate approval choice to a paused Run on an online Node.
func (h *NodeHub) ResolvePermission(ctx context.Context, nodeID, runID, requestID, chosenOption, note string) error {
	h.mu.RLock()
	sess, ok := h.sessions[nodeID]
	h.mu.RUnlock()
	if !ok {
		return fmt.Errorf("node %s not connected: %w", nodeID, domain.ErrNodeNotOnline)
	}
	cmdID := domain.NewID()
	env := &nodepb.Envelope{
		ProtocolVersion: protocolVersion,
		RequestId:       cmdID,
		Traceparent:     obs.InjectTraceparent(ctx),
		SentAtUnixNs:    time.Now().UTC().UnixNano(),
		Payload: &nodepb.Envelope_ResolvePermission{
			ResolvePermission: &nodepb.ResolvePermissionCommand{
				CommandId:    cmdID,
				RunId:        runID,
				GateId:       requestID,
				ChosenOption: chosenOption,
				Note:         note,
			},
		},
	}
	select {
	case sess.sendCh <- env:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// RollbackCheckpoint sends a RollbackCheckpointCommand and waits for the Node's CommandAck.
func (h *NodeHub) RollbackCheckpoint(ctx context.Context, nodeID, runID, matterID, worktreeDir, checkpointRef string) error {
	cmdID := domain.NewID()
	env := &nodepb.Envelope{
		ProtocolVersion: protocolVersion,
		RequestId:       cmdID,
		Traceparent:     obs.InjectTraceparent(ctx),
		SentAtUnixNs:    time.Now().UTC().UnixNano(),
		Payload: &nodepb.Envelope_RollbackCheckpoint{
			RollbackCheckpoint: &nodepb.RollbackCheckpointCommand{
				CommandId:     cmdID,
				RunId:         runID,
				MatterId:      matterID,
				WorktreeDir:   worktreeDir,
				CheckpointRef: checkpointRef,
			},
		},
	}
	_, err := h.sendCommandAndWaitAck(ctx, nodeID, cmdID, env)
	return err
}

// RebaseWorktree asks the Node to run AutoRebase on a worktree and returns the structured outcome.
func (h *NodeHub) RebaseWorktree(ctx context.Context, nodeID, matterID, worktreeDir, targetRef string, abortOnConflict bool) (engine.RebaseOutcome, error) {
	cmdID := domain.NewID()
	env := &nodepb.Envelope{
		ProtocolVersion: protocolVersion,
		RequestId:       cmdID,
		Traceparent:     obs.InjectTraceparent(ctx),
		SentAtUnixNs:    time.Now().UTC().UnixNano(),
		Payload: &nodepb.Envelope_RebaseWorktree{
			RebaseWorktree: &nodepb.RebaseWorktreeCommand{
				CommandId:       cmdID,
				MatterId:        matterID,
				WorktreeDir:     worktreeDir,
				TargetRef:       targetRef,
				AbortOnConflict: abortOnConflict,
			},
		},
	}
	ack, err := h.sendCommandAndWaitAck(ctx, nodeID, cmdID, env)
	if err != nil {
		return engine.RebaseOutcome{}, err
	}
	var res engine.RebaseOutcome
	if len(ack.ResultJson) > 0 {
		if err := json.Unmarshal(ack.ResultJson, &res); err != nil {
			return engine.RebaseOutcome{}, fmt.Errorf("node_hub.rebase.unmarshal: %w", err)
		}
	}
	return res, nil
}

// MergeWorktree asks the Node to execute a verified SHA-pinned git branch merge (and optional push).
func (h *NodeHub) MergeWorktree(
	ctx context.Context,
	nodeID, matterID, repoDir, worktreeDir, targetRef, expectedHeadSHA string,
	push bool,
) (engine.MergeBranchOutcome, error) {
	cmdID := domain.NewID()
	env := &nodepb.Envelope{
		ProtocolVersion: protocolVersion,
		RequestId:       cmdID,
		Traceparent:     obs.InjectTraceparent(ctx),
		SentAtUnixNs:    time.Now().UTC().UnixNano(),
		Payload: &nodepb.Envelope_MergeWorktree{
			MergeWorktree: &nodepb.MergeWorktreeCommand{
				CommandId:       cmdID,
				MatterId:        matterID,
				RepoDir:         repoDir,
				WorktreeDir:     worktreeDir,
				TargetRef:       targetRef,
				ExpectedHeadSha: expectedHeadSHA,
				Push:            push,
			},
		},
	}
	ack, err := h.sendCommandAndWaitAck(ctx, nodeID, cmdID, env)
	if err != nil {
		return engine.MergeBranchOutcome{}, err
	}
	var res engine.MergeBranchOutcome
	if len(ack.ResultJson) > 0 {
		if err := json.Unmarshal(ack.ResultJson, &res); err != nil {
			return engine.MergeBranchOutcome{}, fmt.Errorf("node_hub.merge.unmarshal: %w", err)
		}
	}
	return res, nil
}

// VerifyRepoAccess dispatches an asynchronous Git access probe to nodeID and waits for its CommandAck.
func (h *NodeHub) VerifyRepoAccess(ctx context.Context, nodeID string, req engine.VerifyRepoAccessInput) (engine.VerifyRepoAccessOutcome, error) {
	cmdID := domain.NewID()
	timeoutSec := req.TimeoutSeconds
	if timeoutSec <= 0 {
		timeoutSec = 20
	}
	if timeoutSec > 60 {
		timeoutSec = 60
	}
	env := &nodepb.Envelope{
		ProtocolVersion: protocolVersion,
		RequestId:       cmdID,
		Traceparent:     obs.InjectTraceparent(ctx),
		SentAtUnixNs:    time.Now().UTC().UnixNano(),
		Payload: &nodepb.Envelope_VerifyRepoAccess{
			VerifyRepoAccess: &nodepb.VerifyRepoAccessCommand{
				CommandId:        cmdID,
				MountMode:        string(req.MountMode),
				VcsType:          req.VCSType,
				RemoteUrl:        req.RemoteURL,
				NormalizedRemote: req.NormalizedRemote,
				LocalPath:        req.LocalPath,
				AccessMode:       string(req.AccessMode),
				TimeoutSeconds:   int32(timeoutSec),
				TenantId:         req.TenantID,
				SpaceSlug:        req.SpaceSlug,
				RepoSlug:         req.RepoSlug,
			},
		},
	}
	wait := time.Duration(timeoutSec+5) * time.Second
	ack, err := h.sendCommandAndWaitRawAck(ctx, nodeID, cmdID, env, wait)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return engine.VerifyRepoAccessOutcome{}, fmt.Errorf("node %s timed out responding to verify_repo_access (network slow or node binary predates M2.9B; upgrade alex node or pass allow_pending=true)", nodeID)
		}
		return engine.VerifyRepoAccessOutcome{}, err
	}
	if len(ack.ResultJson) > 0 {
		var out engine.VerifyRepoAccessOutcome
		if uErr := json.Unmarshal(ack.ResultJson, &out); uErr != nil {
			return engine.VerifyRepoAccessOutcome{}, fmt.Errorf("node_hub.verify_repo_access.unmarshal: %w", uErr)
		}
		return out, nil
	}
	return engine.VerifyRepoAccessOutcome{
		OK:           ack.Accepted,
		VerifyStatus: domain.RepoVerifyFailed,
		Message:      ack.RejectReason,
	}, nil
}

// ProfileRepository dispatches a read-only source profiling (and optional non-interactive git fetch) command to nodeID.
func (h *NodeHub) ProfileRepository(ctx context.Context, nodeID string, req engine.ProfileRepositoryInput) (domain.SourceProfileSnapshot, error) {
	cmdID := domain.NewID()
	timeoutSec := req.TimeoutSeconds
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	if timeoutSec > 90 {
		timeoutSec = 90
	}
	env := &nodepb.Envelope{
		ProtocolVersion: protocolVersion,
		RequestId:       cmdID,
		Traceparent:     obs.InjectTraceparent(ctx),
		SentAtUnixNs:    time.Now().UTC().UnixNano(),
		Payload: &nodepb.Envelope_ProfileRepository{
			ProfileRepository: &nodepb.ProfileRepositoryCommand{
				CommandId:        cmdID,
				MountMode:        string(req.MountMode),
				VcsType:          req.VCSType,
				RemoteUrl:        req.RemoteURL,
				LocalPath:        req.LocalPath,
				DefaultBranch:    req.DefaultBranch,
				TenantId:         req.TenantID,
				SpaceSlug:        req.SpaceSlug,
				RepoSlug:         req.RepoSlug,
				FetchRemote:      req.FetchRemote,
				KnownRevision:    req.KnownRevision,
				DeepBaseRevision: req.DeepBaseRevision,
				TimeoutSeconds:   int32(timeoutSec),
			},
		},
	}
	wait := time.Duration(timeoutSec+5) * time.Second
	ack, err := h.sendCommandAndWaitRawAck(ctx, nodeID, cmdID, env, wait)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return domain.SourceProfileSnapshot{}, fmt.Errorf("node %s timed out responding to profile_repository (network slow or node binary lacks repo_profile capability)", nodeID)
		}
		return domain.SourceProfileSnapshot{}, err
	}
	if len(ack.ResultJson) > 0 {
		var out domain.SourceProfileSnapshot
		if uErr := json.Unmarshal(ack.ResultJson, &out); uErr != nil {
			return domain.SourceProfileSnapshot{}, fmt.Errorf("node_hub.profile_repository.unmarshal: %w", uErr)
		}
		return out, nil
	}
	return domain.SourceProfileSnapshot{
		OK:      ack.Accepted,
		Message: ack.RejectReason,
	}, nil
}

// extractObservedRunModel parses a runtime model identifier reported by a Harness init/message
// event (e.g. Claude/AGY `initialized (model=...)` or JSON `model` / `init.model` / `message.model`)
// so Runs dispatched with default model still record the actual model executed.
func extractObservedRunModel(summary string, payload []byte) string {
	if _, after, ok := strings.Cut(summary, "(model="); ok {
		val := after
		if before, _, cut := strings.Cut(val, ")"); cut {
			val = before
		}
		if before, _, cut := strings.Cut(val, ","); cut {
			val = before
		}
		val = strings.TrimSpace(val)
		if val != "" && len(val) <= 128 && !strings.ContainsAny(val, " \t\r\n") {
			return val
		}
	}
	if len(payload) == 0 {
		return ""
	}
	var env struct {
		Model string `json:"model"`
		Init  *struct {
			Model string `json:"model"`
		} `json:"init"`
		Message *struct {
			Model string `json:"model"`
		} `json:"message"`
	}
	if err := json.Unmarshal(payload, &env); err != nil {
		return ""
	}
	for _, cand := range []string{
		env.Model,
		func() string {
			if env.Init != nil {
				return env.Init.Model
			}
			return ""
		}(),
		func() string {
			if env.Message != nil {
				return env.Message.Model
			}
			return ""
		}(),
	} {
		cand = strings.TrimSpace(cand)
		if cand != "" && len(cand) <= 128 && !strings.ContainsAny(cand, " \t\r\n") {
			return cand
		}
	}
	return ""
}

// HasCapability reports whether nodeID is currently connected and advertised capName in NodeHello.
func (h *NodeHub) HasCapability(nodeID, capName string) (connected, supported bool) {
	h.mu.RLock()
	sess, ok := h.sessions[nodeID]
	h.mu.RUnlock()
	if !ok {
		return false, false
	}
	return true, sess.hasCapability(capName)
}

func (h *NodeHub) recordProtoQuotas(nodeID string, pbQuotas []*nodepb.HarnessQuotaSnapshot) {
	if nodeID == "" || len(pbQuotas) == 0 {
		return
	}
	snaps := make([]domain.HarnessQuotaSnapshot, 0, len(pbQuotas))
	for _, pq := range pbQuotas {
		if pq == nil {
			continue
		}
		groups := make([]domain.QuotaGroup, 0, len(pq.Groups))
		for _, pg := range pq.Groups {
			if pg == nil {
				continue
			}
			buckets := make([]domain.QuotaBucket, 0, len(pg.Buckets))
			for _, pb := range pg.Buckets {
				if pb == nil {
					continue
				}
				buckets = append(buckets, domain.QuotaBucket{
					ID:                pb.Id,
					Name:              pb.Name,
					Window:            pb.Window,
					RemainingFraction: pb.RemainingFraction,
					UsedPercent:       pb.UsedPercent,
					ResetTime:         pb.ResetTime,
					Description:       pb.Description,
				})
			}
			groups = append(groups, domain.QuotaGroup{
				Name:        pg.Name,
				Description: pg.Description,
				Buckets:     buckets,
			})
		}
		var fetched time.Time
		if pq.FetchedAtUnixNs > 0 {
			fetched = time.Unix(0, pq.FetchedAtUnixNs).UTC()
		}
		snaps = append(snaps, domain.HarnessQuotaSnapshot{
			HarnessInstanceID: pq.HarnessInstanceId,
			Kind:              pq.Kind,
			Status:            pq.Status,
			PlanType:          pq.PlanType,
			ErrorMessage:      pq.ErrorMessage,
			FetchedAt:         fetched,
			Groups:            groups,
		})
	}
	h.setNodeQuotas(nodeID, snaps)
}

func (h *NodeHub) setNodeQuotas(nodeID string, snaps []domain.HarnessQuotaSnapshot) {
	if nodeID == "" {
		return
	}
	h.quotasMu.Lock()
	h.quotas[nodeID] = slices.Clone(snaps)
	h.quotasMu.Unlock()
}

// QuotaSnapshots returns a shallow copy of the latest cached subscription quota snapshots per node.
func (h *NodeHub) QuotaSnapshots() map[string][]domain.HarnessQuotaSnapshot {
	h.quotasMu.RLock()
	defer h.quotasMu.RUnlock()
	out := make(map[string][]domain.HarnessQuotaSnapshot, len(h.quotas))
	for k, v := range h.quotas {
		out[k] = slices.Clone(v)
	}
	return out
}

// ProbeAllNodesUsage fans out ProbeUsageCommand concurrently to all connected Nodes that support it.
func (h *NodeHub) ProbeAllNodesUsage(ctx context.Context) {
	h.mu.RLock()
	targets := make([]string, 0, len(h.sessions))
	for id, sess := range h.sessions {
		if sess.hasCapability(domain.NodeCapUsageProbe) {
			targets = append(targets, id)
		}
	}
	h.mu.RUnlock()
	if len(targets) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, nodeID := range targets {
		wg.Add(1)
		go func(nid string) {
			defer wg.Done()
			probeCtx, cancel := context.WithTimeout(ctx, 18*time.Second)
			defer cancel()
			cmdID := domain.NewID()
			env := &nodepb.Envelope{
				ProtocolVersion: protocolVersion,
				RequestId:       cmdID,
				Traceparent:     obs.InjectTraceparent(probeCtx),
				SentAtUnixNs:    time.Now().UTC().UnixNano(),
				Payload: &nodepb.Envelope_ProbeUsage{
					ProbeUsage: &nodepb.ProbeUsageCommand{CommandId: cmdID},
				},
			}
			ack, err := h.sendCommandAndWaitRawAck(probeCtx, nid, cmdID, env, 16*time.Second)
			if err != nil || ack == nil || len(ack.ResultJson) == 0 {
				return
			}
			var snaps []domain.HarnessQuotaSnapshot
			if uErr := json.Unmarshal(ack.ResultJson, &snaps); uErr == nil && len(snaps) > 0 {
				h.setNodeQuotas(nid, snaps)
			}
		}(nodeID)
	}
	wg.Wait()
}

// ListNodeDirResult mirrors node.ListNodeDirResult without pulling node process internals into RPC callers.
type ListNodeDirResult struct {
	OK        bool              `json:"ok"`
	Path      string            `json:"path"`
	HomeDir   string            `json:"home_dir,omitempty"`
	Parent    string            `json:"parent,omitempty"`
	IsGit     bool              `json:"is_git"`
	Entries   []NodeDirEntryDTO `json:"entries"`
	More      bool              `json:"more,omitempty"`
	ErrorCode string            `json:"error_code,omitempty"`
	Message   string            `json:"message,omitempty"`
}

// NodeDirEntryDTO represents one browsable subdirectory returned by a Node.
type NodeDirEntryDTO struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsGit bool   `json:"is_git"`
}

// ListNodeDir asks an online Node advertising fs_browse to enumerate immediate subdirectories at rawPath.
// Older Nodes lacking fs_browse fail immediately with ErrNodeCapabilityUnsupported instead of waiting for timeout.
func (h *NodeHub) ListNodeDir(ctx context.Context, nodeID, rawPath string, includeHidden bool, maxEntries int) (ListNodeDirResult, error) {
	connected, supported := h.HasCapability(nodeID, domain.NodeCapFSBrowse)
	if !connected {
		return ListNodeDirResult{}, fmt.Errorf("node %s not connected: %w", nodeID, domain.ErrNodeNotOnline)
	}
	if !supported {
		return ListNodeDirResult{}, fmt.Errorf("node %s predates directory browsing (upgrade alex node to enable browsing): %w", nodeID, domain.ErrNodeCapabilityUnsupported)
	}
	if maxEntries <= 0 {
		maxEntries = 200
	}
	if maxEntries > 500 {
		maxEntries = 500
	}
	cmdID := domain.NewID()
	env := &nodepb.Envelope{
		ProtocolVersion: protocolVersion,
		RequestId:       cmdID,
		Traceparent:     obs.InjectTraceparent(ctx),
		SentAtUnixNs:    time.Now().UTC().UnixNano(),
		Payload: &nodepb.Envelope_ListNodeDir{
			ListNodeDir: &nodepb.ListNodeDirCommand{
				CommandId:     cmdID,
				Path:          rawPath,
				IncludeHidden: includeHidden,
				MaxEntries:    int32(maxEntries),
			},
		},
	}
	ack, err := h.sendCommandAndWaitRawAck(ctx, nodeID, cmdID, env, 12*time.Second)
	if err != nil {
		return ListNodeDirResult{}, err
	}
	if len(ack.ResultJson) > 0 {
		var out ListNodeDirResult
		if uErr := json.Unmarshal(ack.ResultJson, &out); uErr != nil {
			return ListNodeDirResult{}, fmt.Errorf("node_hub.list_node_dir.unmarshal: %w", uErr)
		}
		if out.Entries == nil {
			out.Entries = []NodeDirEntryDTO{}
		}
		return out, nil
	}
	return ListNodeDirResult{
		OK:      ack.Accepted,
		Message: ack.RejectReason,
		Entries: []NodeDirEntryDTO{},
	}, nil
}

// CleanupWorkspace instructs nodeID to remove a managed mirror or run workspace and/or prune an attached repo.
func (h *NodeHub) CleanupWorkspace(ctx context.Context, nodeID string, req engine.CleanupWorkspaceInput) (engine.CleanupWorkspaceOutcome, error) {
	cmdID := domain.NewID()
	env := &nodepb.Envelope{
		ProtocolVersion: protocolVersion,
		RequestId:       cmdID,
		Traceparent:     obs.InjectTraceparent(ctx),
		SentAtUnixNs:    time.Now().UTC().UnixNano(),
		Payload: &nodepb.Envelope_CleanupWorkspace{
			CleanupWorkspace: &nodepb.CleanupWorkspaceCommand{
				CommandId:        cmdID,
				Kind:             req.Kind,
				TargetRelPath:    req.TargetRelPath,
				AttachedRepoPath: req.AttachedRepoPath,
			},
		},
	}
	ack, err := h.sendCommandAndWaitRawAck(ctx, nodeID, cmdID, env, 30*time.Second)
	if err != nil {
		return engine.CleanupWorkspaceOutcome{}, err
	}
	if len(ack.ResultJson) > 0 {
		var out engine.CleanupWorkspaceOutcome
		if uErr := json.Unmarshal(ack.ResultJson, &out); uErr != nil {
			return engine.CleanupWorkspaceOutcome{}, fmt.Errorf("node_hub.cleanup_workspace.unmarshal: %w", uErr)
		}
		return out, nil
	}
	return engine.CleanupWorkspaceOutcome{OK: ack.Accepted, Message: ack.RejectReason}, nil
}

func (h *NodeHub) sendCommandAndWaitAck(ctx context.Context, nodeID, cmdID string, env *nodepb.Envelope) (*nodepb.CommandAck, error) {
	ack, err := h.sendCommandAndWaitRawAck(ctx, nodeID, cmdID, env, commandAckWait)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("node %s timed out waiting for command ack", nodeID)
		}
		return nil, err
	}
	if !ack.Accepted {
		return nil, fmt.Errorf("node %s rejected command: %s", nodeID, ack.RejectReason)
	}
	return ack, nil
}

func (h *NodeHub) sendCommandAndWaitRawAck(ctx context.Context, nodeID, cmdID string, env *nodepb.Envelope, timeout time.Duration) (*nodepb.CommandAck, error) {
	h.mu.RLock()
	sess, ok := h.sessions[nodeID]
	h.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("node %s not connected: %w", nodeID, domain.ErrNodeNotOnline)
	}
	ackCh := sess.registerAck(cmdID)
	defer sess.cancelAck(cmdID)

	select {
	case sess.sendCh <- env:
	case <-sess.done:
		return nil, fmt.Errorf("node %s disconnected before command dispatch: %w", nodeID, domain.ErrNodeNotOnline)
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	if timeout <= 0 {
		timeout = commandAckWait
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case ack := <-ackCh:
		return ack, nil
	case <-sess.done:
		return nil, fmt.Errorf("node %s disconnected while awaiting command ack: %w", nodeID, domain.ErrNodeNotOnline)
	case <-timer.C:
		return nil, fmt.Errorf("node %s command ack timeout: %w", nodeID, context.DeadlineExceeded)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func extractBearer(header string) string {
	const prefix = "Bearer "
	if len(header) > len(prefix) && strings.EqualFold(header[:len(prefix)], prefix) {
		return strings.TrimSpace(header[len(prefix):])
	}
	return ""
}

func writeProto(ctx context.Context, conn *websocket.Conn, env *nodepb.Envelope) error {
	raw, err := proto.Marshal(env)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageBinary, raw)
}

func readProto(ctx context.Context, conn *websocket.Conn) (*nodepb.Envelope, error) {
	typ, data, err := conn.Read(ctx)
	if err != nil {
		return nil, err
	}
	if typ != websocket.MessageBinary {
		return nil, errors.New("expected binary protobuf frame")
	}
	var env nodepb.Envelope
	if err := proto.Unmarshal(data, &env); err != nil {
		return nil, err
	}
	return &env, nil
}

const maxSSEEventTextRunes = 64000

// extractRunEventText extracts the full assistant markdown text from a driver's
// raw JSON event payload, falling back to summary when the payload has no text body.
func extractRunEventText(kind string, payloadJSON []byte, summary string) string {
	return clampEventText(extractPayloadText(kind, payloadJSON), summary, kind)
}

func clampEventText(payloadText, summary, kind string) string {
	if kind != "message" && kind != "message_delta" && kind != "terminal" {
		return ""
	}
	text := strings.TrimSpace(payloadText)
	if text == "" {
		text = strings.TrimSpace(summary)
	}
	runes := []rune(text)
	if len(runes) > maxSSEEventTextRunes {
		return string(runes[:maxSSEEventTextRunes]) + "\n\n...(truncated)"
	}
	return text
}

// Only an explicit final body supersedes a captured message. A preview is never a reply.
func chooseTerminalTurnReply(payloadText, existingText string) string {
	if body := strings.TrimSpace(payloadText); body != "" {
		return body
	}
	return strings.TrimSpace(existingText)
}

func extractPayloadText(kind string, payloadJSON []byte) string {
	if kind != "message" && kind != "message_delta" && kind != "terminal" {
		return ""
	}
	if len(payloadJSON) == 0 {
		return ""
	}
	var raw map[string]any
	if err := json.Unmarshal(payloadJSON, &raw); err != nil {
		return ""
	}
	var text string
	switch {
	case raw["result"] != nil:
		switch r := raw["result"].(type) {
		case string:
			text = r
		case map[string]any:
			if resp, ok := r["response"].(string); ok {
				text = resp
			}
		}
	case raw["message"] != nil:
		if msg, ok := raw["message"].(map[string]any); ok {
			if blocks, ok := msg["content"].([]any); ok {
				var b strings.Builder
				for _, blk := range blocks {
					m, ok := blk.(map[string]any)
					if !ok || m["type"] != "text" {
						continue
					}
					if s, ok := m["text"].(string); ok && s != "" {
						if b.Len() > 0 {
							b.WriteByte('\n')
						}
						b.WriteString(s)
					}
				}
				text = b.String()
			}
		}
	case raw["item"] != nil:
		if item, ok := raw["item"].(map[string]any); ok {
			if item["phase"] == "commentary" || item["type"] != nil && item["type"] != "agent_message" {
				return ""
			}
			if s, ok := item["text"].(string); ok {
				text = s
			}
		}
	case raw["step_update"] != nil:
		if su, ok := raw["step_update"].(map[string]any); ok {
			if s, ok := su["text_delta"].(string); ok {
				text = s
			}
		}
	}
	if text == "" {
		if s, ok := raw["text"].(string); ok {
			text = s
		}
	}
	return strings.TrimSpace(text)
}

// claimGoalStart serializes the last revocation check and the first send claim.
func (h *NodeHub) claimGoalStart(ctx context.Context, scope domain.AuthScope, p engine.DispatchStartRunPayload, connected bool, now time.Time) (bool, error) {
	send := false
	err := h.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		run, err := tx.Runs().GetRun(ctx, scope, p.RunID)
		if err != nil || run.State != domain.RunStateQueued {
			return err
		}
		if run.NodeID != p.NodeID || run.StepID != p.StepID || run.MatterID != p.MatterID || run.ReadOnly != p.ReadOnly {
			return domain.ErrForbidden
		}
		allowed, err := engine.GoalStartAllowed(ctx, tx, scope, p, now)
		if err != nil {
			return err
		}
		if allowed && connected {
			send = true
			return tx.Runs().TransitionRunState(ctx, scope, p.RunID, run.State, domain.RunStateDispatching, domain.RunPatch{StartedAt: &now, UpdatedAt: now})
		}
		code := "goal_admission_changed"
		if !connected {
			code = "node_unavailable"
		}
		if err := tx.Runs().TransitionRunState(ctx, scope, p.RunID, run.State, domain.RunStateCanceled, domain.RunPatch{ErrorCode: code, FinishedAt: &now, UpdatedAt: now}); err != nil {
			return err
		}
		if err := transitionStepOnRunTerminal(ctx, tx, scope, p.StepID, domain.RunStateCanceled, code, now); err != nil {
			return err
		}
		return engine.EnqueueRunTerminalTx(ctx, tx, scope, p.RunID, nil, run.TraceID, now)
	})
	return send, err
}

func (h *NodeHub) markUnknown(ctx context.Context, scope domain.AuthScope, run domain.Run, patch domain.RunPatch) error {
	return h.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := tx.Runs().TransitionRunState(ctx, scope, run.ID, run.State, domain.RunStateOutcomeUnknown, patch); err != nil {
			return err
		}
		return engine.ReportGoalUnknown(ctx, tx, scope, run, patch.UpdatedAt)
	})
}

type hotToolMeta struct {
	ToolName        string
	ToolFingerprint string
	ToolUseID       string
	ToolFailed      bool
}

func (m hotToolMeta) hasAny() bool {
	return m.ToolName != "" || m.ToolFingerprint != "" || m.ToolUseID != "" || m.ToolFailed
}

func (m hotToolMeta) mergeInto(dst map[string]any) {
	if m.ToolName != "" {
		dst["tool_name"] = m.ToolName
	}
	if m.ToolFingerprint != "" {
		dst["tool_fingerprint"] = m.ToolFingerprint
	}
	if m.ToolUseID != "" {
		dst["tool_use_id"] = m.ToolUseID
	}
	if m.ToolFailed {
		dst["tool_failed"] = true
	}
}

// extractHotToolMeta parses a driver wire payload BEFORE cold transcript spill so Watchdog loop
// detection and failure streak checks preserve lossless tool identity + canonical SHA-256 argument
// fingerprint in SQLite without storing raw arguments or secrets.
func extractHotToolMeta(kind, summary string, rawPayload []byte) hotToolMeta {
	if kind != "tool_call" && kind != "tool_error" {
		return hotToolMeta{}
	}
	meta := hotToolMeta{ToolFailed: kind == "tool_error"}
	if len(rawPayload) == 0 {
		return meta
	}
	var raw map[string]any
	if err := json.Unmarshal(rawPayload, &raw); err != nil {
		return meta
	}
	switch stringMapField(raw, "type") {
	case "tool_use":
		meta.ToolName = stringMapField(raw, "name")
		meta.ToolUseID = stringMapField(raw, "id")
		if meta.ToolName != "" && raw["input"] != nil {
			meta.ToolFingerprint = canonicalToolFingerprint(meta.ToolName, raw["input"])
		}
		return meta
	case "tool_result":
		meta.ToolName = stringMapField(raw, "tool_name")
		meta.ToolUseID = stringMapField(raw, "tool_use_id")
		if isErr, ok := raw["is_error"].(bool); ok && isErr {
			meta.ToolFailed = true
		}
		return meta
	case "assistant":
		// Legacy Claude full assistant line: extract only when there is a single tool_use block.
		if msgObj, ok := raw["message"].(map[string]any); ok {
			if content, ok := msgObj["content"].([]any); ok {
				var blocks []map[string]any
				for _, elem := range content {
					if b, ok := elem.(map[string]any); ok && b["type"] == "tool_use" {
						blocks = append(blocks, b)
					}
				}
				if len(blocks) == 1 {
					meta.ToolName = stringMapField(blocks[0], "name")
					meta.ToolUseID = stringMapField(blocks[0], "id")
					if meta.ToolName != "" && blocks[0]["input"] != nil {
						meta.ToolFingerprint = canonicalToolFingerprint(meta.ToolName, blocks[0]["input"])
					}
				}
			}
		}
		return meta
	case "item.completed", "item.started":
		if item, ok := raw["item"].(map[string]any); ok {
			itemType := stringMapField(item, "type")
			status := stringMapField(item, "status")
			meta.ToolUseID = stringMapField(item, "id")
			switch itemType {
			case "mcp_tool_call":
				meta.ToolName = formatMCPToolName(stringMapField(item, "server"), stringMapField(item, "tool"))
				if meta.ToolName == "" {
					meta.ToolName = "mcp_tool_call"
				}
				if item["arguments"] != nil {
					meta.ToolFingerprint = canonicalToolFingerprint(meta.ToolName, item["arguments"])
				}
			case "command_execution":
				meta.ToolName = "command_execution"
				if cmd := stringMapField(item, "command"); cmd != "" {
					meta.ToolFingerprint = canonicalToolFingerprint(meta.ToolName, cmd)
				}
			default:
				meta.ToolName = itemType
				if item["changes"] != nil {
					meta.ToolFingerprint = canonicalToolFingerprint(meta.ToolName, item["changes"])
				}
			}
			lowerStatus := strings.ToLower(status)
			if lowerStatus == "failed" || lowerStatus == "error" || item["error"] != nil {
				meta.ToolFailed = true
			}
			if ec, ok := item["exit_code"].(float64); ok && int(ec) != 0 {
				meta.ToolFailed = true
			}
		}
		return meta
	}
	if su, ok := raw["step_update"].(map[string]any); ok {
		name := stringMapField(su, "tool_name")
		if name == "" {
			name = stringMapField(su, "step_type")
		}
		meta.ToolName = name
		state := stringMapField(su, "state")
		if strings.EqualFold(state, "ERROR") || strings.EqualFold(state, "FAILED") {
			meta.ToolFailed = true
		}
		if s := stringMapField(su, "summary"); s != "" && meta.ToolName != "" {
			meta.ToolFingerprint = canonicalToolFingerprint(meta.ToolName, s)
		}
		return meta
	}
	if params, ok := raw["params"].(map[string]any); ok {
		if upd, ok := params["update"].(map[string]any); ok {
			title := stringMapField(upd, "title")
			toolID := stringMapField(upd, "toolCallId")
			meta.ToolUseID = toolID
			if title != "" {
				toolName, _, _ := strings.Cut(title, " ")
				meta.ToolName = strings.TrimSpace(toolName)
				meta.ToolFingerprint = canonicalToolFingerprint(meta.ToolName, title)
			} else if toolID != "" {
				meta.ToolName = toolID
			}
			status := strings.ToLower(stringMapField(upd, "status"))
			if status == "failed" || status == "error" {
				meta.ToolFailed = true
			}
			return meta
		}
	}
	if tool := stringMapField(raw, "tool"); tool != "" {
		meta.ToolName = tool
		meta.ToolFingerprint = canonicalToolFingerprint(meta.ToolName, raw)
	} else if summary != "" && meta.ToolFailed {
		meta.ToolName = "tool"
	}
	return meta
}

func formatMCPToolName(server, tool string) string {
	s := strings.TrimSpace(server)
	t := strings.TrimSpace(tool)
	if s != "" && t != "" {
		return s + "/" + t
	}
	if t != "" {
		return t
	}
	return s
}

func canonicalToolFingerprint(toolName string, args any) string {
	name := strings.TrimSpace(toolName)
	if name == "" {
		return ""
	}
	b, err := json.Marshal(args, json.Deterministic(true))
	if err != nil || len(b) == 0 || string(b) == "null" || string(b) == "{}" || string(b) == `""` {
		return ""
	}
	sum := sha256.Sum256(b)
	return name + "#" + hex.EncodeToString(sum[:8])
}

// formatPublicToolLabel exposes the real tool name and status badge (e.g. "Read", "Bash [error]",
// "mcp: alex_hub/alex_brain_read [completed]", "command_execution [completed]") for SSE and
// Thread timelines without leaking raw shell command arguments or private paths (which remain
// available only in /api/v1/runs/{id}/inspect and cold transcripts).
func formatPublicToolLabel(rawSummary, toolName string) string {
	s := strings.TrimSpace(obs.RedactString(rawSummary))
	// Strip argument/detail tail after " — " (Claude) or ": " (Codex/AGY), while keeping "mcp: server/tool [status]"
	// and "tool_use: Name" / "tool_error: Name [error]" prefixes intact.
	if rest, ok := strings.CutPrefix(s, "tool_use:"); ok {
		head, _, _ := strings.Cut(strings.TrimSpace(rest), " — ")
		if head != "" {
			return head
		}
	}
	if rest, ok := strings.CutPrefix(s, "tool_error:"); ok {
		head, _, _ := strings.Cut(strings.TrimSpace(rest), " — ")
		if head != "" {
			return head
		}
	}
	if rest, ok := strings.CutPrefix(s, "tool:"); ok {
		rest = strings.TrimSpace(rest)
		if name := strings.TrimSpace(obs.RedactString(toolName)); name != "" {
			if strings.Contains(rest, "[error]") {
				return name + " [error]"
			}
			return name
		}
		head, _, _ := strings.Cut(rest, " ")
		if head != "" && !looksLikePathToken(head) {
			return head
		}
		return "工具调用"
	}
	if rest, ok := strings.CutPrefix(s, "mcp:"); ok {
		rest = strings.TrimSpace(rest)
		if idx := strings.Index(rest, "]: "); idx >= 0 {
			rest = rest[:idx+1]
		} else if idx := strings.Index(rest, ": "); idx >= 0 {
			rest = rest[:idx]
		}
		if rest != "" {
			return "mcp: " + rest
		}
	}
	if idx := strings.Index(s, ": "); idx > 0 {
		s = strings.TrimSpace(s[:idx])
	}
	if idx := strings.Index(s, " — "); idx > 0 {
		s = strings.TrimSpace(s[:idx])
	}
	if s != "" && !strings.ContainsAny(s, "\n\r") {
		runes := []rune(s)
		if len(runes) > 80 {
			s = string(runes[:80]) + "…"
		}
		return s
	}
	if name := strings.TrimSpace(obs.RedactString(toolName)); name != "" {
		return name
	}
	return "工具调用"
}

// formatPublicProgressLabel strips raw shell command arguments, file paths, or multi-line outputs
// from run.progress summaries before publishing onto SSE so external IM surfaces never leak raw
// commands or local filesystem paths.
func formatPublicProgressLabel(rawSummary, toolName string) string {
	s := strings.TrimSpace(obs.RedactString(rawSummary))
	if s == "" {
		return ""
	}
	if nl := strings.IndexAny(s, "\n\r"); nl >= 0 {
		s = strings.TrimSpace(s[:nl])
	}
	lower := strings.ToLower(s)
	// Numeric usage telemetry is safe to pass through verbatim (bounded to one line / 80 runes).
	if strings.HasPrefix(lower, "context usage:") || strings.HasPrefix(lower, "usage update:") {
		runes := []rune(s)
		if len(runes) > 80 {
			return string(runes[:80]) + "…"
		}
		return s
	}
	// Handle tight "label[tag]:payload" or "command_execution:payload" forms without a space after ':'.
	if idx := strings.Index(s, "]:"); idx > 0 {
		s = strings.TrimSpace(s[:idx+1])
	} else if strings.HasPrefix(lower, "command_execution:") ||
		strings.HasPrefix(lower, "file_change:") ||
		strings.HasPrefix(lower, "bash:") ||
		strings.HasPrefix(lower, "shell:") {
		head, _, _ := strings.Cut(s, ":")
		s = strings.TrimSpace(head)
	}
	return formatPublicToolLabel(s, toolName)
}

func looksLikePathToken(tok string) bool {
	if tok == "" {
		return false
	}
	return strings.HasPrefix(tok, "/") ||
		strings.HasPrefix(tok, "~") ||
		strings.HasPrefix(tok, ".") ||
		strings.Contains(tok, "/") ||
		strings.Contains(tok, `\`)
}
