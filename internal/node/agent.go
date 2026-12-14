package node

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/driver"
	"github.com/open-alex/alex/internal/hostinfo"
	"github.com/open-alex/alex/internal/obs"
)

const (
	// ProtocolVersion is the current Hub <-> Node Protobuf wire protocol version.
	ProtocolVersion            = 1
	defaultReconnectDelay      = 300 * time.Millisecond
	maxReconnectDelay          = 5 * time.Second
	defaultHeartbeatEvery      = 3 * time.Second
	defaultMaxRunSteps         = 800
	defaultMaxRunDuration      = 4 * time.Hour
	maxWSFrameBytes            = 16 * 1024 * 1024 // 16 MiB — avoids coder/websocket's 32 KiB default reconnect loop
	defaultFastControlWorkers  = 8
	defaultHeavyControlWorkers = 4
	defaultReviewWorkers       = 4
	journalPruneRetention      = 7 * 24 * time.Hour
	journalPruneInterval       = 6 * time.Hour
	cancelTombstoneTTL         = 5 * time.Minute
	maxCancelTombstones        = 4096
	driverCancelTimeout        = 30 * time.Second
)

type runStartPhase uint8

const (
	runPhaseStarting runStartPhase = iota + 1
	runPhaseRunning
	runPhaseCanceledTombstone
)

type startRunWaiter struct {
	traceparent string
	commandID   string
}

type runLifecycle struct {
	phase           runStartPhase
	prepCancel      context.CancelFunc
	cancelRequested bool
	driverID        string
	tombstoneAt     time.Time
	waiters         []startRunWaiter
}

// Config configures a running alex node agent.
type Config struct {
	NodeID             string
	NodeName           string
	HubRef             string
	HubWSURL           string
	NodeToken          string
	Labels             map[string]string
	HarnessInstances   []string
	HarnessDescriptors []domain.HarnessDescriptor
	HarnessProfiles    []driver.InstanceProfile
	HarnessQuotaPools  map[string]string
	CapacitySlots      int
	// AlexHome roots the local Node installation and is passed to sensitive-path guards.
	AlexHome string
	// WorkspacesDir hosts isolated git worktrees and is checked on each heartbeat for real disk free bytes.
	WorkspacesDir string
	// ReposDir hosts Alex-managed per-Hub bare repository mirrors under nodes/<id>/hubs/<hub_ref>/repos/.
	ReposDir string
	// RuntimeRunsDir hosts ephemeral per-run staging artifacts under $ALEX_HOME/nodes/<id>/runtime/runs/.
	// Orphan directories are swept on startup and each run's directory is removed on exit.
	RuntimeRunsDir    string
	MinDiskFreeBytes  int64
	HeartbeatInterval time.Duration
	ReconnectDelay    time.Duration
	// MaxRunToolSteps caps non-start tool invocations per single Run before the Node watchdog hard-stops it.
	MaxRunToolSteps int
	// MaxRunDuration caps wall-clock duration of a single Run before the Node watchdog hard-stops it.
	MaxRunDuration time.Duration
}

// Agent runs on an execution host, dials out to the Hub over WSS, executes runs via
// HarnessDriver, and buffers all events in its Local Execution Journal across Hub restarts.
type Agent struct {
	cfg       Config
	journal   *Journal
	drivers   map[string]driver.HarnessDriver
	worktrees *WorktreeManager
	repoMgr   *RepoManager

	sendCh          chan *nodepb.Envelope
	startRunSem     chan struct{}
	fastControlSem  chan struct{}
	heavyControlSem chan struct{}
	reviewSem       chan struct{}

	capacitySlots atomic.Int32

	mu               sync.Mutex // guards activeRuns, runLife, activePermResume, and connAlive
	activeRuns       map[string]struct{}
	runLife          map[string]*runLifecycle
	activePermResume map[string]chan string
	connAlive        bool
	runWG            sync.WaitGroup

	quotaMu    sync.RWMutex // guards quotaSnaps
	quotaSnaps []domain.HarnessQuotaSnapshot
}

// NewAgent builds a Node Agent bound to a Local Execution Journal and Harness drivers.
func NewAgent(cfg Config, journal *Journal, drivers map[string]driver.HarnessDriver) *Agent {
	if cfg.CapacitySlots <= 0 {
		spec := ReadHostSpec()
		cfg.CapacitySlots = domain.RecommendCapacitySlots(spec.CPUCores, spec.MemTotalBytes)
	}
	cfg.CapacitySlots = min(max(cfg.CapacitySlots, domain.DefaultMinCapacitySlots), domain.MaxAllowedCapacitySlots)
	if cfg.HubRef == "" {
		cfg.HubRef = "default"
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = defaultHeartbeatEvery
	}
	if cfg.ReconnectDelay <= 0 {
		cfg.ReconnectDelay = defaultReconnectDelay
	}
	if cfg.MaxRunToolSteps <= 0 {
		cfg.MaxRunToolSteps = defaultMaxRunSteps
	}
	if cfg.MaxRunDuration <= 0 {
		cfg.MaxRunDuration = defaultMaxRunDuration
	}
	labels := make(map[string]string, len(cfg.Labels)+2)
	maps.Copy(labels, cfg.Labels)
	if _, ok := labels["os"]; !ok {
		labels["os"] = runtime.GOOS
	}
	if _, ok := labels["arch"]; !ok {
		labels["arch"] = runtime.GOARCH
	}
	cfg.Labels = labels

	if len(cfg.HarnessInstances) == 0 {
		for k := range drivers {
			cfg.HarnessInstances = append(cfg.HarnessInstances, k)
		}
	}

	var wm *WorktreeManager
	if cfg.WorkspacesDir != "" {
		wm = NewWorktreeManager(cfg.WorkspacesDir, cfg.HubRef)
		if cfg.MinDiskFreeBytes >= 0 && cfg.MinDiskFreeBytes != 0 {
			wm.WithMinDiskBytes(cfg.MinDiskFreeBytes)
		}
	}

	var rm *RepoManager
	reposDir := cfg.ReposDir
	if reposDir == "" && cfg.WorkspacesDir != "" {
		reposDir = filepath.Join(filepath.Dir(filepath.Clean(cfg.WorkspacesDir)), "repos")
	}
	if reposDir != "" || cfg.WorkspacesDir != "" {
		rm = NewRepoManager(cfg.AlexHome, reposDir, cfg.WorkspacesDir, cfg.MinDiskFreeBytes)
	}

	ag := &Agent{
		cfg:              cfg,
		journal:          journal,
		drivers:          drivers,
		worktrees:        wm,
		repoMgr:          rm,
		sendCh:           make(chan *nodepb.Envelope, 256),
		startRunSem:      make(chan struct{}, max(cfg.CapacitySlots*2, 4)),
		fastControlSem:   make(chan struct{}, defaultFastControlWorkers),
		heavyControlSem:  make(chan struct{}, defaultHeavyControlWorkers),
		reviewSem:        make(chan struct{}, defaultReviewWorkers),
		activeRuns:       make(map[string]struct{}),
		runLife:          make(map[string]*runLifecycle),
		activePermResume: make(map[string]chan string),
	}
	ag.capacitySlots.Store(int32(cfg.CapacitySlots))
	return ag
}

// CapacitySlots returns the current effective concurrent slot limit enforced by this Node.
func (a *Agent) CapacitySlots() int {
	n := int(a.capacitySlots.Load())
	if n < domain.DefaultMinCapacitySlots {
		return domain.DefaultMinCapacitySlots
	}
	return n
}

func (a *Agent) setCapacitySlots(n int) {
	if n < domain.DefaultMinCapacitySlots {
		return
	}
	if n > domain.MaxAllowedCapacitySlots {
		n = domain.MaxAllowedCapacitySlots
	}
	a.capacitySlots.Store(int32(n))
}

const revokedReconnectDelay = 60 * time.Second

var errNodeCredentialRevoked = errors.New("node credential rejected by hub")

// Run maintains a persistent outbound WebSocket connection to the Hub until ctx is canceled.
// Active harness executions survive Hub disconnects and reconcile automatically on reconnect.
func (a *Agent) Run(ctx context.Context) error {
	hostinfo.Process()
	defer a.runWG.Wait()
	a.sweepStaleRunDirs(ctx)
	if finalized, err := a.journal.FinalizeOrphanRuns(ctx, a.snapshotActiveRuns(), "Node restarted before run completed"); err != nil {
		obs.Logger(ctx).Warn("finalize orphan journal runs failed", "node_id", a.cfg.NodeID, "err", err)
	} else if finalized > 0 {
		obs.Logger(ctx).Info("finalized orphan journal runs on startup", "node_id", a.cfg.NodeID, "count", finalized)
	}
	if pruned, err := a.journal.PruneAckedTerminalRuns(ctx, time.Now().UTC().Add(-journalPruneRetention), 500); err != nil {
		obs.Logger(ctx).Warn("startup prune acked journal runs failed", "node_id", a.cfg.NodeID, "err", err)
	} else if pruned > 0 {
		obs.Logger(ctx).Info("pruned old acked journal runs on startup", "node_id", a.cfg.NodeID, "count", pruned)
	}

	var bgWG sync.WaitGroup
	bgWG.Go(func() {
		a.runJournalPruneLoop(ctx)
	})
	if len(a.cfg.HarnessProfiles) > 0 {
		bgWG.Go(func() {
			a.runQuotaRefreshLoop(ctx)
		})
	}
	defer bgWG.Wait()

	backoff := a.cfg.ReconnectDelay
	for {
		reachedOnline, err := a.connectAndServe(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if reachedOnline {
			backoff = a.cfg.ReconnectDelay
		}
		if errors.Is(err, errNodeCredentialRevoked) {
			backoff = revokedReconnectDelay
			obs.Logger(ctx).Error("node credential revoked or rejected by hub; backing off — re-pair or uninstall node", "node_id", a.cfg.NodeID, "err", err, "backoff", backoff)
		} else {
			obs.Logger(ctx).Warn("node disconnected from hub, will reconnect", "node_id", a.cfg.NodeID, "err", err, "backoff", backoff)
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		if !errors.Is(err, errNodeCredentialRevoked) {
			backoff = min(backoff*2, maxReconnectDelay)
		}
	}
}

func (a *Agent) connectAndServe(ctx context.Context) (bool, error) {
	dialCtx, cancelDial := context.WithTimeout(ctx, 10*time.Second)
	defer cancelDial()

	conn, resp, err := websocket.Dial(dialCtx, a.cfg.HubWSURL, &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Authorization": []string{"Bearer " + a.cfg.NodeToken},
		},
	})
	if resp != nil && resp.Body != nil {
		if closeErr := resp.Body.Close(); closeErr != nil {
			obs.Logger(ctx).Warn("close dial response body failed", "err", closeErr)
		}
	}
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return false, fmt.Errorf("node.dial(%s) HTTP %d: %w: %w", a.cfg.HubWSURL, resp.StatusCode, errNodeCredentialRevoked, err)
		}
		return false, fmt.Errorf("node.dial(%s): %w", a.cfg.HubWSURL, err)
	}
	conn.SetReadLimit(maxWSFrameBytes)
	defer func() {
		a.setConnAlive(false)
		if closeErr := conn.Close(websocket.StatusNormalClosure, "bye"); closeErr != nil {
			obs.Logger(ctx).Debug("websocket close notice", "err", closeErr)
		}
	}()

	// 1. Send NodeHello with active/unacked run snapshots from Local Execution Journal.
	snaps, err := a.journal.ListSnapshots(ctx)
	if err != nil {
		return false, fmt.Errorf("node.list_snapshots: %w", err)
	}
	vitals := SampleVitals(a.cfg.WorkspacesDir)
	pbDescs := make([]*nodepb.HarnessDescriptor, 0, len(a.cfg.HarnessDescriptors))
	for _, hd := range a.cfg.HarnessDescriptors {
		pbDescs = append(pbDescs, &nodepb.HarnessDescriptor{
			Id:               hd.ID,
			Kind:             hd.Kind,
			DefaultModel:     hd.DefaultModel,
			AvailableModels:  hd.AvailableModels,
			SupportedEfforts: hd.SupportedEfforts,
			DefaultEffort:    hd.DefaultEffort,
			ModelsProbed:     hd.ModelsProbed,
			ProbeSource:      hd.ProbeSource,
		})
	}
	spec := ReadHostSpec()
	hello := &nodepb.Envelope{
		ProtocolVersion: ProtocolVersion,
		SentAtUnixNs:    time.Now().UTC().UnixNano(),
		Payload: &nodepb.Envelope_NodeHello{
			NodeHello: &nodepb.NodeHello{
				NodeId:             a.cfg.NodeID,
				NodeName:           a.cfg.NodeName,
				Labels:             a.cfg.Labels,
				HarnessInstances:   a.cfg.HarnessInstances,
				HarnessDescriptors: pbDescs,
				CapacitySlots:      int32(a.CapacitySlots()),
				ActiveSlots:        int32(a.activeSlotCount()),
				ActiveRuns:         snaps,
				CpuUsage:           vitals.CPUUsage,
				MemFreeBytes:       vitals.MemFreeBytes,
				MemTotalBytes:      vitals.MemTotalBytes,
				DiskFreeBytes:      vitals.DiskFreeBytes,
				DiskTotalBytes:     vitals.DiskTotalBytes,
				Hostname:           spec.Hostname,
				OsVersion:          spec.OSVersion,
				Arch:               spec.Arch,
				CpuCores:           int32(spec.CPUCores),
				NodeVersion:        spec.Version,
				NodeCommit:         spec.Commit,
				ImageBound:         hostinfo.Process().Digest != "",
				ProcessId:          hostinfo.Process().ID, BinarySha256: hostinfo.Process().Digest, FullRevision: hostinfo.Process().Revision,
				Capabilities:      []string{domain.NodeCapWorkspaceReview, domain.NodeCapFSBrowse, domain.NodeCapRepoVerify, domain.NodeCapDirMount, domain.NodeCapInputAttachments, domain.NodeCapRepoProfile, domain.NodeCapUsageProbe, domain.NodeCapUsageAccounting, domain.NodeCapWorktreeScope, domain.NodeCapPrincipalIsolation},
				HarnessQuotaPools: a.cfg.HarnessQuotaPools,
				CachedRepoKeys:    a.cachedRepoKeys(),
				HarnessQuotas:     a.protoQuotaSnapshots(),
			},
		},
	}
	if err := writeProtoFrame(ctx, conn, hello); err != nil {
		return false, fmt.Errorf("node.send_hello: %w", err)
	}

	// 2. Receive HubWelcome with reconcile_cursors.
	welcomeEnv, err := readProtoFrame(ctx, conn)
	if err != nil {
		return false, fmt.Errorf("node.read_welcome: %w", err)
	}
	welcome := welcomeEnv.GetHubWelcome()
	if welcome == nil || !welcome.Accepted {
		reason := "unexpected frame"
		if welcome != nil {
			reason = welcome.RejectReason
		}
		return false, fmt.Errorf("node.welcome rejected: %s", reason)
	}
	if welcome.EffectiveCapacitySlots > 0 {
		a.setCapacitySlots(int(welcome.EffectiveCapacitySlots))
	}

	// 3. Replay all journal events strictly after Hub's last_acked_seq for every tracked run.
	var replayed int64
	replayedRuns := make(map[string]struct{}, len(snaps)+len(welcome.ReconcileCursors))
	for _, snap := range snaps {
		replayedRuns[snap.RunId] = struct{}{}
	}
	for runID := range welcome.ReconcileCursors {
		replayedRuns[runID] = struct{}{}
	}
	for runID := range replayedRuns {
		cursor := welcome.ReconcileCursors[runID]
		missed, err := a.journal.ReplayAfter(ctx, runID, cursor)
		if err != nil {
			return false, fmt.Errorf("node.replay(%s): %w", runID, err)
		}
		for _, ev := range missed {
			if err := writeProtoFrame(ctx, conn, &nodepb.Envelope{
				ProtocolVersion: ProtocolVersion,
				SentAtUnixNs:    time.Now().UTC().UnixNano(),
				Payload:         &nodepb.Envelope_RunJournalEvent{RunJournalEvent: ev},
			}); err != nil {
				return false, fmt.Errorf("node.send_replayed(%s,seq=%d): %w", runID, ev.Seq, err)
			}
			replayed++
		}
	}

	if err := writeProtoFrame(ctx, conn, &nodepb.Envelope{
		ProtocolVersion: ProtocolVersion,
		SentAtUnixNs:    time.Now().UTC().UnixNano(),
		Payload: &nodepb.Envelope_ReconcileComplete{
			ReconcileComplete: &nodepb.ReconcileComplete{ReplayedEvents: replayed},
		},
	}); err != nil {
		return false, fmt.Errorf("node.send_reconcile_complete: %w", err)
	}

	// Drain any stale pre-disconnect frames before starting live writeLoop.
	a.drainSendCh()
	a.setConnAlive(true)
	obs.Logger(ctx).Info("node reconciled and online", "node_id", a.cfg.NodeID, "hub_id", welcome.HubId, "replayed_events", replayed)

	// 4. Run concurrent writer (events + heartbeats) and reader (Hub commands + EventAcks).
	sessCtx, cancelSess := context.WithCancel(ctx)
	defer cancelSess()

	errCh := make(chan error, 2)
	go func() {
		errCh <- a.writeLoop(sessCtx, conn)
	}()
	go func() {
		errCh <- a.readLoop(sessCtx, ctx, conn)
	}()

	firstErr := <-errCh
	cancelSess()
	if secondErr := <-errCh; firstErr == nil {
		firstErr = secondErr
	}
	return true, firstErr
}

func (a *Agent) drainSendCh() {
	for {
		select {
		case <-a.sendCh:
		default:
			return
		}
	}
}

func (a *Agent) writeLoop(ctx context.Context, conn *websocket.Conn) error {
	hb := time.NewTicker(a.cfg.HeartbeatInterval)
	defer hb.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-hb.C:
			vitals := SampleVitals(a.cfg.WorkspacesDir)
			env := &nodepb.Envelope{
				ProtocolVersion: ProtocolVersion,
				SentAtUnixNs:    time.Now().UTC().UnixNano(),
				Payload: &nodepb.Envelope_Heartbeat{
					Heartbeat: &nodepb.Heartbeat{
						ActiveSlots:    int32(a.activeSlotCount()),
						CpuUsage:       vitals.CPUUsage,
						CpuCores:       int32(vitals.CPUCores),
						MemFreeBytes:   vitals.MemFreeBytes,
						MemTotalBytes:  vitals.MemTotalBytes,
						DiskFreeBytes:  vitals.DiskFreeBytes,
						DiskTotalBytes: vitals.DiskTotalBytes,
						CachedRepoKeys: a.cachedRepoKeys(),
						HarnessQuotas:  a.protoQuotaSnapshots(),
					},
				},
			}
			if err := writeProtoFrame(ctx, conn, env); err != nil {
				return err
			}
		case env := <-a.sendCh:
			if err := writeProtoFrame(ctx, conn, env); err != nil {
				return err
			}
		}
	}
}

func (a *Agent) readLoop(sessCtx, nodeCtx context.Context, conn *websocket.Conn) error {
	for {
		env, err := readProtoFrame(sessCtx, conn)
		if err != nil {
			return err
		}
		frameCtx := obs.ExtractTraceparent(sessCtx, env.Traceparent)
		tp := env.Traceparent
		switch p := env.Payload.(type) {
		case *nodepb.Envelope_StartRun:
			a.dispatchStartRun(frameCtx, nodeCtx, tp, p.StartRun)
		case *nodepb.Envelope_CancelRun:
			a.handleCancelRun(frameCtx, p.CancelRun)
		case *nodepb.Envelope_ResolvePermission:
			a.handleResolvePermission(frameCtx, p.ResolvePermission)
		case *nodepb.Envelope_RollbackCheckpoint:
			if cmd := p.RollbackCheckpoint; cmd != nil {
				a.dispatchFastControl(tp, cmd.CommandId, cmd.RunId, func() {
					a.handleRollbackCheckpoint(frameCtx, tp, cmd)
				})
			}
		case *nodepb.Envelope_RebaseWorktree:
			if cmd := p.RebaseWorktree; cmd != nil {
				a.dispatchHeavyControl(tp, cmd.CommandId, "", func() {
					a.handleRebaseWorktree(frameCtx, tp, cmd)
				})
			}
		case *nodepb.Envelope_MergeWorktree:
			if cmd := p.MergeWorktree; cmd != nil {
				a.dispatchFastControl(tp, cmd.CommandId, "", func() {
					a.handleMergeWorktree(frameCtx, tp, cmd)
				})
			}
		case *nodepb.Envelope_VerifyRepoAccess:
			if cmd := p.VerifyRepoAccess; cmd != nil {
				a.dispatchHeavyControl(tp, cmd.CommandId, "", func() {
					a.handleVerifyRepoAccess(frameCtx, tp, cmd)
				})
			}
		case *nodepb.Envelope_ProfileRepository:
			if cmd := p.ProfileRepository; cmd != nil {
				a.dispatchHeavyControl(tp, cmd.CommandId, "", func() {
					a.handleProfileRepository(frameCtx, tp, cmd)
				})
			}
		case *nodepb.Envelope_ProbeUsage:
			if cmd := p.ProbeUsage; cmd != nil {
				a.dispatchHeavyControl(tp, cmd.CommandId, "", func() {
					a.handleProbeUsage(frameCtx, tp, cmd)
				})
			}
		case *nodepb.Envelope_CleanupWorkspace:
			if cmd := p.CleanupWorkspace; cmd != nil {
				a.dispatchHeavyControl(tp, cmd.CommandId, "", func() {
					a.handleCleanupWorkspace(frameCtx, tp, cmd)
				})
			}
		case *nodepb.Envelope_ReviewWorkspace:
			if cmd := p.ReviewWorkspace; cmd != nil {
				select {
				case a.reviewSem <- struct{}{}:
					a.runWG.Go(func() {
						defer func() { <-a.reviewSem }()
						a.handleWorkspaceReview(frameCtx, tp, cmd)
					})
				default:
					a.sendCommandAck(tp, cmd.CommandId, "", false, "节点正在读取其他快照，请稍后重试", nil)
				}
			}
		case *nodepb.Envelope_ListNodeDir:
			if cmd := p.ListNodeDir; cmd != nil {
				a.dispatchFastControl(tp, cmd.CommandId, "", func() {
					a.handleListNodeDir(tp, cmd)
				})
			}
		case *nodepb.Envelope_EventAck:
			if err := a.journal.MarkAcked(frameCtx, p.EventAck.RunId, p.EventAck.AckedSeq); err != nil {
				obs.Logger(frameCtx).Warn("mark journal acked failed", "run_id", p.EventAck.RunId, "err", err)
			}
		case *nodepb.Envelope_Drain:
			obs.Logger(frameCtx).Info("node received drain command", "reason", p.Drain.Reason)
		case *nodepb.Envelope_UpdateNodeConfig:
			if p.UpdateNodeConfig != nil && p.UpdateNodeConfig.CapacitySlots > 0 {
				a.setCapacitySlots(int(p.UpdateNodeConfig.CapacitySlots))
				obs.Logger(frameCtx).Info("node capacity slots updated by hub", "node_id", a.cfg.NodeID, "capacity_slots", a.CapacitySlots())
			}
		}
	}
}

func (a *Agent) dispatchFastControl(traceparent, cmdID, runID string, fn func()) {
	a.dispatchWithSem(a.fastControlSem, traceparent, cmdID, runID, fn)
}

func (a *Agent) dispatchHeavyControl(traceparent, cmdID, runID string, fn func()) {
	a.dispatchWithSem(a.heavyControlSem, traceparent, cmdID, runID, fn)
}

func (a *Agent) dispatchWithSem(sem chan struct{}, traceparent, cmdID, runID string, fn func()) {
	select {
	case sem <- struct{}{}:
		a.runWG.Go(func() {
			defer func() { <-sem }()
			fn()
		})
	default:
		a.sendCommandAck(traceparent, cmdID, runID, false, "node_control_busy", nil)
	}
}

func (a *Agent) dispatchStartRun(frameCtx, nodeCtx context.Context, traceparent string, cmd *nodepb.StartRunCommand) {
	if cmd == nil {
		return
	}
	now := time.Now().UTC()
	a.mu.Lock()
	a.pruneCancelTombstonesLocked(now)
	if lc, exists := a.runLife[cmd.RunId]; exists {
		if lc.cancelRequested {
			if lc.phase == runPhaseCanceledTombstone {
				delete(a.runLife, cmd.RunId)
			}
			a.mu.Unlock()
			a.sendCommandAck(traceparent, cmd.CommandId, cmd.RunId, false, "canceled_before_start", nil)
			return
		}
		if lc.phase == runPhaseStarting {
			// Hold duplicate StartRun CommandIds until the in-flight start completes so every
			// caller observes the true accepted/rejected outcome instead of an optimistic ACK.
			lc.waiters = append(lc.waiters, startRunWaiter{traceparent: traceparent, commandID: cmd.CommandId})
			a.mu.Unlock()
			return
		}
		if lc.phase == runPhaseRunning {
			a.mu.Unlock()
			a.sendCommandAck(traceparent, cmd.CommandId, cmd.RunId, true, "", nil)
			return
		}
	}
	select {
	case a.startRunSem <- struct{}{}:
	default:
		a.mu.Unlock()
		a.sendCommandAck(traceparent, cmd.CommandId, cmd.RunId, false, "node_busy", nil)
		return
	}
	prepCtx, prepCancel := context.WithCancel(nodeCtx)
	a.runLife[cmd.RunId] = &runLifecycle{
		phase:      runPhaseStarting,
		prepCancel: prepCancel,
		driverID:   cmd.HarnessInstanceId,
	}
	a.mu.Unlock()

	a.runWG.Go(func() {
		defer func() { <-a.startRunSem }()
		a.handleStartRun(frameCtx, nodeCtx, prepCtx, prepCancel, traceparent, cmd)
	})
}

func (a *Agent) pruneCancelTombstonesLocked(now time.Time) {
	for id, lc := range a.runLife {
		if lc.phase == runPhaseCanceledTombstone && now.Sub(lc.tombstoneAt) >= cancelTombstoneTTL {
			delete(a.runLife, id)
		}
	}
}

func (a *Agent) finishStartingLifecycle(runID string, prepCancel context.CancelFunc, accepted bool, traceparent, cmdID, rejectReason string) (cancelAfterStart bool) {
	if prepCancel != nil {
		prepCancel()
	}
	var waiters []startRunWaiter
	a.mu.Lock()
	if lc, ok := a.runLife[runID]; ok && lc.phase == runPhaseStarting {
		waiters = lc.waiters
		lc.waiters = nil
		if accepted {
			lc.phase = runPhaseRunning
			lc.prepCancel = nil
			cancelAfterStart = lc.cancelRequested
		} else {
			delete(a.runLife, runID)
		}
	}
	a.mu.Unlock()

	a.sendCommandAck(traceparent, cmdID, runID, accepted, rejectReason, nil)
	for _, w := range waiters {
		a.sendCommandAck(w.traceparent, w.commandID, runID, accepted, rejectReason, nil)
	}
	return cancelAfterStart
}

func (a *Agent) isRunCancelRequested(runID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	lc := a.runLife[runID]
	return lc != nil && lc.cancelRequested
}

func (a *Agent) handleStartRun(ctx, nodeCtx, prepCtx context.Context, prepCancel context.CancelFunc, traceparent string, cmd *nodepb.StartRunCommand) {
	if cmd == nil {
		if prepCancel != nil {
			prepCancel()
		}
		return
	}
	finished := false
	finishReject := func(reason string) {
		finished = true
		a.finishStartingLifecycle(cmd.RunId, prepCancel, false, traceparent, cmd.CommandId, reason)
	}
	defer func() {
		if !finished {
			a.finishStartingLifecycle(cmd.RunId, prepCancel, false, traceparent, cmd.CommandId, "start_aborted")
		}
	}()

	drv, ok := a.drivers[cmd.HarnessInstanceId]
	if !ok {
		finishReject("unknown_harness:" + cmd.HarnessInstanceId)
		return
	}

	if a.isRunCancelRequested(cmd.RunId) {
		finishReject("canceled_before_start")
		return
	}

	// Deduplicate by run_id against Local Execution Journal.
	inserted, err := a.journal.RegisterRun(prepCtx, cmd.RunId, cmd.MatterId, cmd.StepId)
	if err != nil {
		reason := "journal_error:" + err.Error()
		if a.isRunCancelRequested(cmd.RunId) {
			reason = "canceled_before_start"
		}
		finishReject(reason)
		return
	}
	if !inserted {
		// Already known locally: acknowledge idempotently without starting a duplicate run.
		finished = true
		if prepCancel != nil {
			prepCancel()
		}
		var waiters []startRunWaiter
		a.mu.Lock()
		if lc, ok := a.runLife[cmd.RunId]; ok && lc.phase == runPhaseStarting {
			waiters = lc.waiters
			delete(a.runLife, cmd.RunId)
		}
		a.mu.Unlock()
		a.sendCommandAck(traceparent, cmd.CommandId, cmd.RunId, true, "", nil)
		for _, w := range waiters {
			a.sendCommandAck(w.traceparent, w.commandID, cmd.RunId, true, "", nil)
		}
		return
	}

	// Atomic global slot admission check (prevents oversubscription).
	a.mu.Lock()
	if lc := a.runLife[cmd.RunId]; lc != nil && lc.cancelRequested {
		a.mu.Unlock()
		if delErr := a.journal.DeleteRun(context.WithoutCancel(ctx), cmd.RunId); delErr != nil {
			obs.Logger(ctx).Warn("cleanup canceled journal run failed", "run_id", cmd.RunId, "err", delErr)
		}
		finishReject("canceled_before_start")
		return
	}
	if len(a.activeRuns) >= a.CapacitySlots() {
		a.mu.Unlock()
		if delErr := a.journal.DeleteRun(context.WithoutCancel(ctx), cmd.RunId); delErr != nil {
			obs.Logger(ctx).Warn("cleanup rejected journal run failed", "run_id", cmd.RunId, "err", delErr)
		}
		finishReject("capacity_full")
		return
	}
	a.activeRuns[cmd.RunId] = struct{}{}
	a.mu.Unlock()

	effectiveWorkdir := cmd.Workdir
	worktreePath := ""
	var extraWritePaths []string
	var registeredDirWritePaths []string
	var ephemeralWorktrees []EphemeralWorktree
	var releaseWorkspace func()
	if len(cmd.RepoMounts) > 0 {
		if a.repoMgr == nil {
			a.releaseActiveSlot(cmd.RunId)
			if delErr := a.journal.DeleteRun(ctx, cmd.RunId); delErr != nil {
				obs.Logger(ctx).Warn("cleanup rejected journal run failed", "run_id", cmd.RunId, "err", delErr)
			}
			finishReject("repo_manager_unavailable")
			return
		}
		tenantID := cmd.TenantId
		if tenantID == "" {
			tenantID = domain.DefaultTenantID
		}
		userID := cmd.UserId
		if userID == "" {
			userID = domain.DefaultOwnerUserID
		}
		worktreeScope := resolveWorktreeScope(cmd)
		mounts := make([]domain.MountedRepoSpec, 0, len(cmd.RepoMounts))
		for _, pm := range cmd.RepoMounts {
			mounts = append(mounts, domain.MountedRepoSpec{
				RepositoryID:  pm.RepositoryId,
				Slug:          pm.Slug,
				Alias:         pm.Alias,
				VCSType:       pm.VcsType,
				MountMode:     domain.RepoMountMode(pm.MountMode),
				RemoteURL:     pm.RemoteUrl,
				LocalPath:     pm.LocalPath,
				DefaultBranch: pm.DefaultBranch,
				BaseRef:       pm.BaseRef,
			})
		}
		remotes := make([]domain.RemoteRepoHint, 0, len(cmd.RemoteRepos))
		for _, pr := range cmd.RemoteRepos {
			remotes = append(remotes, domain.RemoteRepoHint{
				RepositoryID: pr.RepositoryId,
				Alias:        pr.Alias,
				HostNodeIDs:  pr.HostNodeIds,
			})
		}
		readOnlyMount := cmd.Readonly || domain.RepoAccessMode(cmd.RepoAccessMode) == domain.RepoAccessReadOnly
		// A detached lookup must not reuse a thread's writable mount. The
		// transient checkout is removed after the driver exits.
		ephemeralLookup := cmd.FreshCheckout && readOnlyMount && cmd.MatterId == ""
		if ephemeralLookup {
			worktreeScope = cmd.RunId
		}
		prep, prepErr := a.repoMgr.PrepareRunWorkspace(prepCtx, PrepareWorkspaceRequest{
			TenantID:    tenantID,
			UserID:      userID,
			SpaceSlug:   cmd.SpaceSlug,
			ProjectSlug: cmd.ProjectSlug,
			ScopeID:     worktreeScope,
			ReadOnly:    readOnlyMount,
			Ephemeral:   ephemeralLookup,
			Mounts:      mounts,
			RemoteRepos: remotes,
		})
		if prepErr != nil {
			a.releaseActiveSlot(cmd.RunId)
			if delErr := a.journal.DeleteRun(context.WithoutCancel(ctx), cmd.RunId); delErr != nil {
				obs.Logger(ctx).Warn("cleanup rejected journal run failed", "run_id", cmd.RunId, "err", delErr)
			}
			reason := "workspace_error:" + prepErr.Error()
			if a.isRunCancelRequested(cmd.RunId) {
				reason = "canceled_before_start"
			}
			finishReject(reason)
			return
		}
		effectiveWorkdir = prep.Workdir
		worktreePath = prep.WorktreePath
		extraWritePaths = prep.ExtraWritePaths
		registeredDirWritePaths = prep.RegisteredDirWritePaths
		ephemeralWorktrees = prep.Ephemeral
		releaseWorkspace = prep.Release
	} else if cmd.RepoDir != "" && !strings.HasPrefix(cmd.RepoDir, "managed:") && !strings.HasPrefix(cmd.RepoDir, "worktree:") {
		if a.worktrees == nil {
			a.releaseActiveSlot(cmd.RunId)
			if delErr := a.journal.DeleteRun(ctx, cmd.RunId); delErr != nil {
				obs.Logger(ctx).Warn("cleanup rejected journal run failed", "run_id", cmd.RunId, "err", delErr)
			}
			finishReject("worktree_manager_unavailable")
			return
		}
		tenantID := cmd.TenantId
		if tenantID == "" {
			tenantID = domain.DefaultTenantID
		}
		userID := cmd.UserId
		if userID == "" {
			userID = domain.DefaultOwnerUserID
		}
		worktreeScope := resolveWorktreeScope(cmd)
		lease, wtErr := a.worktrees.Create(prepCtx, cmd.RepoDir, tenantID, userID, worktreeScope, cmd.BaseRef)
		if wtErr != nil {
			a.releaseActiveSlot(cmd.RunId)
			if delErr := a.journal.DeleteRun(context.WithoutCancel(ctx), cmd.RunId); delErr != nil {
				obs.Logger(ctx).Warn("cleanup rejected journal run failed", "run_id", cmd.RunId, "err", delErr)
			}
			reason := "worktree_error:" + wtErr.Error()
			if a.isRunCancelRequested(cmd.RunId) {
				reason = "canceled_before_start"
			}
			finishReject(reason)
			return
		}
		effectiveWorkdir = lease.Path
		worktreePath = lease.Path
	}

	runDir := a.prepareRunDir(cmd.RunId)
	stagedAtts, attDir, attErr := stageRunAttachments(prepCtx, a.cfg.HubWSURL, cmd.RunId, cmd.McpToken, runDir, cmd.InputAttachments)
	if attErr != nil {
		if a.repoMgr != nil && len(ephemeralWorktrees) > 0 {
			a.repoMgr.CleanupEphemeral(context.Background(), ephemeralWorktrees)
		}
		if releaseWorkspace != nil {
			releaseWorkspace()
		}
		cleanupRunDirBestEffort(runDir)
		a.releaseActiveSlot(cmd.RunId)
		if delErr := a.journal.DeleteRun(context.WithoutCancel(ctx), cmd.RunId); delErr != nil {
			obs.Logger(ctx).Warn("cleanup rejected journal run failed", "run_id", cmd.RunId, "err", delErr)
		}
		reason := "attachment_stage_failed:" + attErr.Error()
		if a.isRunCancelRequested(cmd.RunId) {
			reason = "canceled_before_start"
		}
		finishReject(reason)
		return
	}
	// A reused worktree (including retained read-only worktrees) needs a pre-launch
	// /0 baseline checkpoint so post-run Workspace Review always has an attributable base.
	if worktreePath != "" && a.worktrees != nil {
		baselineCtx, cancelBaseline := context.WithTimeout(prepCtx, 30*time.Second)
		_, cpErr := a.worktrees.CreateCheckpoint(baselineCtx, worktreePath, cmd.RunId, 0)
		cancelBaseline()
		if cpErr != nil {
			obs.Logger(nodeCtx).Warn("run baseline unavailable", "run_id", cmd.RunId, "err", cpErr)
		}
	}
	if a.isRunCancelRequested(cmd.RunId) {
		if a.repoMgr != nil && len(ephemeralWorktrees) > 0 {
			a.repoMgr.CleanupEphemeral(context.Background(), ephemeralWorktrees)
		}
		if releaseWorkspace != nil {
			releaseWorkspace()
		}
		cleanupRunDirBestEffort(runDir)
		a.releaseActiveSlot(cmd.RunId)
		if delErr := a.journal.DeleteRun(context.WithoutCancel(ctx), cmd.RunId); delErr != nil {
			obs.Logger(ctx).Warn("cleanup canceled journal run failed", "run_id", cmd.RunId, "err", delErr)
		}
		finishReject("canceled_before_start")
		return
	}
	principalDir := a.principalStateDir(cmd.TenantId, cmd.UserId, cmd.MaskId, cmd.PrincipalActor, cmd.Readonly)
	staticRulesRoot := a.staticRulesRoot()
	runSecrets := collectRunSecrets(cmd.McpToken, a.cfg.NodeToken, cmd.SecretEnv)
	handle, err := drv.Start(nodeCtx, driver.RunSpec{
		RunID:                   cmd.RunId,
		MatterID:                cmd.MatterId,
		StepID:                  cmd.StepId,
		HarnessInstanceID:       cmd.HarnessInstanceId,
		Model:                   cmd.Model,
		ReasoningEffort:         cmd.ReasoningEffort,
		Prompt:                  cmd.Prompt,
		ContextPackJSON:         cmd.ContextPackJson,
		Workdir:                 effectiveWorkdir,
		ExtraWritePaths:         extraWritePaths,
		RegisteredDirWritePaths: registeredDirWritePaths,
		ParkedSessionID:         cmd.ParkedSessionId,
		ReadOnly:                cmd.Readonly || cmd.ExternalAssistant,
		ExternalAssistant:       cmd.ExternalAssistant,
		AssistantExecMode:       cmd.AssistantExecMode,
		MCPURL:                  deriveHubMCPURL(a.cfg.HubWSURL),
		MCPToken:                cmd.McpToken,
		RunDir:                  runDir,
		PrincipalStateDir:       principalDir,
		StaticRulesRoot:         staticRulesRoot,
		AttachmentsDir:          attDir,
		Attachments:             stagedAtts,
		StaticContextMarkdown:   cmd.StaticContextMarkdown,
		SecretEnv:               cmd.SecretEnv,
	})
	if err != nil {
		if a.repoMgr != nil && len(ephemeralWorktrees) > 0 {
			a.repoMgr.CleanupEphemeral(context.Background(), ephemeralWorktrees)
		}
		if releaseWorkspace != nil {
			releaseWorkspace()
		}
		cleanupRunDirBestEffort(runDir)
		a.releaseActiveSlot(cmd.RunId)
		if delErr := a.journal.DeleteRun(context.WithoutCancel(ctx), cmd.RunId); delErr != nil {
			obs.Logger(ctx).Warn("cleanup rejected journal run failed", "run_id", cmd.RunId, "err", delErr)
		}
		finishReject("driver_start_failed:" + obs.RedactString(err.Error(), runSecrets...))
		return
	}

	finished = true
	cancelAfterStart := a.finishStartingLifecycle(cmd.RunId, prepCancel, true, traceparent, cmd.CommandId, "")
	if cancelAfterStart {
		cCtx, cCancel := context.WithTimeout(context.WithoutCancel(nodeCtx), driverCancelTimeout)
		if cErr := drv.Cancel(cCtx, cmd.RunId, ""); cErr != nil {
			obs.Logger(nodeCtx).Warn("cancel run immediately after start failed", "run_id", cmd.RunId, "err", cErr)
		}
		cCancel()
	}

	// Detached from WSS session ctx: survives Hub disconnects/restarts!
	a.runWG.Go(func() {
		defer func() {
			if principalDir != "" {
				driver.SanitizePrincipalStateDir(principalDir, cmd.Readonly)
			}
			if a.repoMgr != nil && len(ephemeralWorktrees) > 0 {
				a.repoMgr.CleanupEphemeral(context.Background(), ephemeralWorktrees)
			}
			if releaseWorkspace != nil {
				releaseWorkspace()
			}
		}()
		defer cleanupRunDirBestEffort(runDir)
		defer a.releaseActiveSlot(cmd.RunId)
		var (
			turn         int
			dirtySinceCP bool
			toolSteps    int
		)
		persistAndSend := func(pbEv *nodepb.RunJournalEvent) {
			redactJournalEvent(pbEv, runSecrets)
			// Always persist to Local Execution Journal FIRST (survives Hub downtime and graceful Node cancellation).
			jCtx, jCancel := context.WithTimeout(context.WithoutCancel(nodeCtx), 5*time.Second)
			_, jErr := a.journal.AppendEvent(jCtx, pbEv)
			jCancel()
			if jErr != nil {
				obs.Logger(nodeCtx).Error("append local journal event failed", "run_id", cmd.RunId, "err", jErr)
				return
			}
			if a.isConnAlive() {
				a.enqueueSend(&nodepb.Envelope{
					ProtocolVersion: ProtocolVersion,
					Traceparent:     traceparent,
					SentAtUnixNs:    time.Now().UTC().UnixNano(),
					Payload:         &nodepb.Envelope_RunJournalEvent{RunJournalEvent: pbEv},
				})
			}
		}
		tripHardWatchdog := func(errCode, errMsg string) {
			cCtx, cCancel := context.WithTimeout(context.WithoutCancel(nodeCtx), driverCancelTimeout)
			if cErr := drv.Cancel(cCtx, cmd.RunId, ""); cErr != nil {
				obs.Logger(nodeCtx).Warn("node watchdog cancel driver failed", "run_id", cmd.RunId, "code", errCode, "err", cErr)
			}
			cCancel()
			var changedFiles []string
			if worktreePath != "" && a.worktrees != nil {
				changedFiles = a.worktrees.ChangedFiles(context.WithoutCancel(nodeCtx), worktreePath, cmd.BaseRef)
			}
			persistAndSend(&nodepb.RunJournalEvent{
				RunId:            cmd.RunId,
				MatterId:         cmd.MatterId,
				StepId:           cmd.StepId,
				Kind:             "terminal",
				Summary:          errMsg,
				Terminal:         true,
				TerminalState:    string(domain.RunStateFailedFatal),
				ErrorCode:        errCode,
				ErrorMessage:     errMsg,
				WorktreePath:     worktreePath,
				ChangedFiles:     changedFiles,
				OccurredAtUnixNs: time.Now().UTC().UnixNano(),
			})
			// Drain remaining driver events so the driver's emitter goroutine never blocks or leaks.
			for range handle.Events() {
			}
		}
		permResumeCh := make(chan string, 32)
		a.mu.Lock()
		if a.activePermResume == nil {
			a.activePermResume = make(map[string]chan string)
		}
		a.activePermResume[cmd.RunId] = permResumeCh
		a.mu.Unlock()
		defer func() {
			a.mu.Lock()
			delete(a.activePermResume, cmd.RunId)
			a.mu.Unlock()
		}()

		remainingWall := a.cfg.MaxRunDuration
		activeWallStart := time.Now()
		pendingApprovals := make(map[string]struct{})
		wallTimer := time.NewTimer(remainingWall)
		defer wallTimer.Stop()
		wallCh := wallTimer.C
		resumeWallTimer := func(resolvedID string) {
			if len(pendingApprovals) == 0 {
				return
			}
			key := strings.TrimSpace(resolvedID)
			if _, ok := pendingApprovals[key]; !ok {
				// Ignore duplicate, stale, or unrelated resolution IDs.
				return
			}
			delete(pendingApprovals, key)
			if len(pendingApprovals) > 0 {
				return
			}
			if remainingWall <= 0 {
				remainingWall = time.Millisecond
			}
			activeWallStart = time.Now()
			wallTimer.Reset(remainingWall)
			wallCh = wallTimer.C
		}
		evCh := handle.Events()
		for {
			var (
				ev driver.Event
				ok bool
			)
			select {
			case ev, ok = <-evCh:
				if !ok {
					return
				}
			case resolvedID := <-permResumeCh:
				resumeWallTimer(resolvedID)
				continue
			case <-wallCh:
				tripHardWatchdog(
					"watchdog_wall_clock_timeout",
					fmt.Sprintf("Run exceeded active wall-clock limit (%s); stopped by Node watchdog", a.cfg.MaxRunDuration),
				)
				return
			}
			if ev.Kind == "permission_request" && ev.PermissionRequest != nil {
				if reqKey := strings.TrimSpace(ev.PermissionRequest.RequestID); reqKey != "" {
					if len(pendingApprovals) == 0 {
						elapsed := time.Since(activeWallStart)
						if elapsed > 0 {
							remainingWall -= elapsed
						}
						if !wallTimer.Stop() {
							select {
							case <-wallTimer.C:
							default:
							}
						}
						wallCh = nil
					}
					pendingApprovals[reqKey] = struct{}{}
				}
				opts := make([]*nodepb.PermissionOption, 0, len(ev.PermissionRequest.Options))
				for _, o := range ev.PermissionRequest.Options {
					opts = append(opts, &nodepb.PermissionOption{
						Id:    o.ID,
						Label: o.Label,
						Kind:  o.Kind,
					})
				}
				a.enqueueSend(&nodepb.Envelope{
					ProtocolVersion: ProtocolVersion,
					Traceparent:     traceparent,
					SentAtUnixNs:    time.Now().UTC().UnixNano(),
					Payload: &nodepb.Envelope_PermissionRequest{
						PermissionRequest: &nodepb.PermissionRequest{
							RunId:     cmd.RunId,
							MatterId:  cmd.MatterId,
							StepId:    cmd.StepId,
							RequestId: ev.PermissionRequest.RequestID,
							ToolName:  obs.RedactString(ev.PermissionRequest.ToolName, runSecrets...),
							Summary:   obs.RedactString(ev.PermissionRequest.Summary, runSecrets...),
							Options:   opts,
						},
					},
				})
				continue
			}
			if ev.Kind == "tool_call" {
				dirtySinceCP = true
				if !domain.IsToolStartSummary(ev.Summary) {
					toolSteps++
					if toolSteps > a.cfg.MaxRunToolSteps {
						tripHardWatchdog(
							"watchdog_max_tool_steps",
							fmt.Sprintf("Run exceeded max tool steps limit (%d); stopped by Node watchdog", a.cfg.MaxRunToolSteps),
						)
						return
					}
				}
			}
			var cpRef string
			var changedFiles []string
			if worktreePath != "" && a.worktrees != nil && (ev.Terminal || (dirtySinceCP && ev.Kind == "message")) {
				turn++
				ref, cpErr := a.worktrees.CreateCheckpoint(nodeCtx, worktreePath, cmd.RunId, turn)
				if cpErr != nil {
					obs.Logger(nodeCtx).Warn("create hidden checkpoint failed", "run_id", cmd.RunId, "turn", turn, "err", cpErr)
				} else {
					cpRef = ref
					dirtySinceCP = false
				}
			}
			if ev.Terminal && worktreePath != "" && a.worktrees != nil {
				changedFiles = a.worktrees.ChangedFiles(nodeCtx, worktreePath, cmd.BaseRef)
			}
			persistAndSend(&nodepb.RunJournalEvent{
				RunId:            cmd.RunId,
				MatterId:         cmd.MatterId,
				StepId:           cmd.StepId,
				Kind:             ev.Kind,
				Summary:          ev.Summary,
				PayloadJson:      ev.PayloadJSON,
				Terminal:         ev.Terminal,
				TerminalState:    string(ev.TerminalState),
				ErrorCode:        ev.ErrorCode,
				ErrorMessage:     ev.ErrorMessage,
				UsageProtocol:    ev.UsageProtocol,
				CostSource:       ev.CostSource,
				CacheReadTokens:  ev.CacheReadTokens,
				CacheWriteTokens: ev.CacheWriteTokens,
				TokensIn:         ev.TokensIn,
				TokensOut:        ev.TokensOut,
				CostUsd:          ev.CostUSD,
				SessionId:        ev.SessionID,
				CheckpointRef:    cpRef,
				WorktreePath:     worktreePath,
				ChangedFiles:     changedFiles,
				OccurredAtUnixNs: ev.OccurredAt.UTC().UnixNano(),
			})
			if ev.Terminal {
				// Drain any trailing channel values so the driver emitter goroutine always exits cleanly.
				for range evCh {
				}
				return
			}
		}
	})
}

func resolveWorktreeScope(cmd *nodepb.StartRunCommand) string {
	if scope := strings.TrimSpace(cmd.WorktreeScope); scope != "" {
		return scope
	}
	if cmd.MatterId != "" {
		return cmd.MatterId
	}
	if cmd.ThreadId != "" {
		return cmd.ThreadId
	}
	return cmd.RunId
}

func (a *Agent) hubScopeDir() string {
	if strings.TrimSpace(a.cfg.AlexHome) != "" && strings.TrimSpace(a.cfg.NodeID) != "" && strings.TrimSpace(a.cfg.HubRef) != "" {
		return filepath.Join(a.cfg.AlexHome, "nodes", a.cfg.NodeID, "hubs", a.cfg.HubRef)
	}
	if strings.TrimSpace(a.cfg.WorkspacesDir) != "" {
		return filepath.Dir(filepath.Clean(a.cfg.WorkspacesDir))
	}
	return ""
}

func (a *Agent) principalStateDir(tenantID, userID, maskID, principalActor string, readOnly bool) string {
	hubScope := a.hubScopeDir()
	if hubScope == "" {
		return ""
	}
	mode := "rw"
	if readOnly {
		mode = "ro"
	}
	return filepath.Join(
		hubScope,
		"principals",
		sanitizePrincipalSegment(tenantID, domain.DefaultTenantID),
		sanitizePrincipalSegment(userID, domain.DefaultOwnerUserID),
		sanitizePrincipalSegment(maskID, "_default"),
		sanitizePrincipalSegment(principalActor, "owner"),
		mode,
	)
}

func (a *Agent) staticRulesRoot() string {
	hubScope := a.hubScopeDir()
	if hubScope == "" {
		return ""
	}
	return filepath.Join(hubScope, "static", "rules")
}

func sanitizePrincipalSegment(raw, fallback string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "." || s == ".." {
		return fallback
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" {
		return fallback
	}
	return out
}

func (a *Agent) snapshotActiveRuns() map[string]struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[string]struct{}, len(a.activeRuns))
	for id := range a.activeRuns {
		out[id] = struct{}{}
	}
	return out
}

func (a *Agent) releaseActiveSlot(runID string) {
	a.mu.Lock()
	delete(a.activeRuns, runID)
	if lc, ok := a.runLife[runID]; ok && lc.phase == runPhaseRunning {
		delete(a.runLife, runID)
	}
	a.mu.Unlock()
}

func (a *Agent) sweepStaleRunDirs(ctx context.Context) {
	base := strings.TrimSpace(a.cfg.RuntimeRunsDir)
	if base == "" {
		return
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	swept := 0
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(base, entry.Name())); err == nil {
			swept++
		}
	}
	if swept > 0 {
		obs.Logger(ctx).Info("swept stale node runtime run dirs on startup", "count", swept, "dir", base)
	}
}

func (a *Agent) prepareRunDir(runID string) string {
	base := strings.TrimSpace(a.cfg.RuntimeRunsDir)
	cleanID := strings.TrimSpace(runID)
	if base == "" || cleanID == "" || strings.ContainsAny(cleanID, `/\`) || cleanID == "." || cleanID == ".." {
		return ""
	}
	dir := filepath.Join(base, cleanID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	return dir
}

func cleanupRunDirBestEffort(dir string) {
	if dir == "" {
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		return
	}
}

func (a *Agent) sendCommandAck(traceparent, cmdID, runID string, accepted bool, rejectReason string, resultJSON []byte) {
	env := &nodepb.Envelope{
		ProtocolVersion: ProtocolVersion,
		Traceparent:     traceparent,
		SentAtUnixNs:    time.Now().UTC().UnixNano(),
		Payload: &nodepb.Envelope_CommandAck{
			CommandAck: &nodepb.CommandAck{
				CommandId:    cmdID,
				RunId:        runID,
				Accepted:     accepted,
				RejectReason: rejectReason,
				ResultJson:   resultJSON,
			},
		},
	}
	// CommandAck is not journaled; wait briefly rather than dropping silently on transient backpressure.
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case a.sendCh <- env:
	case <-timer.C:
		obs.Logger(context.Background()).Warn("command ack dropped due to full send queue", "command_id", cmdID, "run_id", runID)
	}
}

func (a *Agent) cachedRepoKeys() []string {
	if a.repoMgr == nil {
		return nil
	}
	return a.repoMgr.ListCachedRepoKeys(domain.DefaultTenantID)
}

func (a *Agent) handleVerifyRepoAccess(ctx context.Context, traceparent string, cmd *nodepb.VerifyRepoAccessCommand) {
	if cmd == nil {
		return
	}
	if a.repoMgr == nil {
		a.sendCommandAck(traceparent, cmd.CommandId, "", false, "repo_manager_unavailable", nil)
		return
	}
	res := a.repoMgr.VerifyRepoAccess(ctx, VerifyRepoAccessRequest{
		MountMode:        domain.RepoMountMode(cmd.MountMode),
		VCSType:          cmd.VcsType,
		RemoteURL:        cmd.RemoteUrl,
		NormalizedRemote: cmd.NormalizedRemote,
		LocalPath:        cmd.LocalPath,
		AccessMode:       domain.RepoAccessMode(cmd.AccessMode),
		Timeout:          time.Duration(cmd.TimeoutSeconds) * time.Second,
	})
	raw, err := json.Marshal(res)
	if err != nil {
		a.sendCommandAck(traceparent, cmd.CommandId, "", false, "marshal_error:"+err.Error(), nil)
		return
	}
	a.sendCommandAck(traceparent, cmd.CommandId, "", res.OK, res.Message, raw)
}

func (a *Agent) handleProfileRepository(ctx context.Context, traceparent string, cmd *nodepb.ProfileRepositoryCommand) {
	if cmd == nil {
		return
	}
	if a.repoMgr == nil {
		a.sendCommandAck(traceparent, cmd.CommandId, "", false, "repo_manager_unavailable", nil)
		return
	}
	res := a.repoMgr.ProfileRepository(ctx, ProfileRepositoryRequest{
		MountMode:        domain.RepoMountMode(cmd.MountMode),
		VCSType:          cmd.VcsType,
		RemoteURL:        cmd.RemoteUrl,
		LocalPath:        cmd.LocalPath,
		DefaultBranch:    cmd.DefaultBranch,
		TenantID:         cmd.TenantId,
		SpaceSlug:        cmd.SpaceSlug,
		RepoSlug:         cmd.RepoSlug,
		FetchRemote:      cmd.FetchRemote,
		KnownRevision:    cmd.KnownRevision,
		DeepBaseRevision: cmd.DeepBaseRevision,
		Timeout:          time.Duration(cmd.TimeoutSeconds) * time.Second,
	})
	raw, err := json.Marshal(res)
	if err != nil {
		a.sendCommandAck(traceparent, cmd.CommandId, "", false, "marshal_error:"+err.Error(), nil)
		return
	}
	a.sendCommandAck(traceparent, cmd.CommandId, "", res.OK, res.Message, raw)
}

func (a *Agent) runJournalPruneLoop(ctx context.Context) {
	ticker := time.NewTicker(journalPruneInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if pruned, err := a.journal.PruneAckedTerminalRuns(ctx, time.Now().UTC().Add(-journalPruneRetention), 500); err != nil {
				obs.Logger(ctx).Warn("periodic prune acked journal runs failed", "node_id", a.cfg.NodeID, "err", err)
			} else if pruned > 0 {
				obs.Logger(ctx).Info("pruned old acked journal runs", "node_id", a.cfg.NodeID, "count", pruned)
			}
		}
	}
}

func (a *Agent) runQuotaRefreshLoop(ctx context.Context) {
	a.refreshQuotas(ctx)
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.refreshQuotas(ctx)
		}
	}
}

func (a *Agent) refreshQuotas(ctx context.Context) []domain.HarnessQuotaSnapshot {
	if len(a.cfg.HarnessProfiles) == 0 {
		return nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	snaps := driver.ProbeHarnessQuotas(probeCtx, a.cfg.HarnessProfiles)
	a.quotaMu.Lock()
	a.quotaSnaps = snaps
	a.quotaMu.Unlock()
	return snaps
}

func (a *Agent) protoQuotaSnapshots() []*nodepb.HarnessQuotaSnapshot {
	a.quotaMu.RLock()
	snaps := slices.Clone(a.quotaSnaps)
	a.quotaMu.RUnlock()
	if len(snaps) == 0 {
		return nil
	}
	out := make([]*nodepb.HarnessQuotaSnapshot, 0, len(snaps))
	for _, s := range snaps {
		pbGroups := make([]*nodepb.QuotaGroupSnapshot, 0, len(s.Groups))
		for _, g := range s.Groups {
			pbBuckets := make([]*nodepb.QuotaBucketSnapshot, 0, len(g.Buckets))
			for _, b := range g.Buckets {
				pbBuckets = append(pbBuckets, &nodepb.QuotaBucketSnapshot{
					Id:                b.ID,
					Name:              b.Name,
					Window:            b.Window,
					RemainingFraction: b.RemainingFraction,
					UsedPercent:       b.UsedPercent,
					ResetTime:         b.ResetTime,
					Description:       b.Description,
				})
			}
			pbGroups = append(pbGroups, &nodepb.QuotaGroupSnapshot{
				Name:        g.Name,
				Description: g.Description,
				Buckets:     pbBuckets,
			})
		}
		out = append(out, &nodepb.HarnessQuotaSnapshot{
			HarnessInstanceId: s.HarnessInstanceID,
			Kind:              s.Kind,
			Status:            s.Status,
			PlanType:          s.PlanType,
			ErrorMessage:      s.ErrorMessage,
			FetchedAtUnixNs:   s.FetchedAt.UTC().UnixNano(),
			Groups:            pbGroups,
		})
	}
	return out
}

func (a *Agent) handleProbeUsage(ctx context.Context, traceparent string, cmd *nodepb.ProbeUsageCommand) {
	if cmd == nil {
		return
	}
	snaps := a.refreshQuotas(ctx)
	raw, err := json.Marshal(snaps)
	if err != nil {
		a.sendCommandAck(traceparent, cmd.CommandId, "", false, "marshal_error:"+err.Error(), nil)
		return
	}
	a.sendCommandAck(traceparent, cmd.CommandId, "", true, "ok", raw)
}

func (a *Agent) handleListNodeDir(traceparent string, cmd *nodepb.ListNodeDirCommand) {
	if cmd == nil {
		return
	}
	if a.repoMgr == nil {
		a.sendCommandAck(traceparent, cmd.CommandId, "", false, "repo_manager_unavailable", nil)
		return
	}
	res := a.repoMgr.ListNodeDir(ListNodeDirRequest{
		Path:          cmd.Path,
		IncludeHidden: cmd.IncludeHidden,
		MaxEntries:    int(cmd.MaxEntries),
	})
	raw, err := json.Marshal(res)
	if err != nil {
		a.sendCommandAck(traceparent, cmd.CommandId, "", false, "marshal_error:"+err.Error(), nil)
		return
	}
	a.sendCommandAck(traceparent, cmd.CommandId, "", res.OK, res.Message, raw)
}

func (a *Agent) handleCleanupWorkspace(ctx context.Context, traceparent string, cmd *nodepb.CleanupWorkspaceCommand) {
	if cmd == nil {
		return
	}
	if a.repoMgr == nil {
		a.sendCommandAck(traceparent, cmd.CommandId, "", false, "repo_manager_unavailable", nil)
		return
	}
	res := a.repoMgr.CleanupWorkspace(ctx, CleanupWorkspaceRequest{
		Kind:             cmd.Kind,
		TargetRelPath:    cmd.TargetRelPath,
		AttachedRepoPath: cmd.AttachedRepoPath,
	})
	raw, err := json.Marshal(res)
	if err != nil {
		a.sendCommandAck(traceparent, cmd.CommandId, "", false, "marshal_error:"+err.Error(), nil)
		return
	}
	a.sendCommandAck(traceparent, cmd.CommandId, "", res.OK, res.Message, raw)
}

func (a *Agent) handleRollbackCheckpoint(ctx context.Context, traceparent string, cmd *nodepb.RollbackCheckpointCommand) {
	if cmd == nil {
		return
	}
	if a.worktrees == nil {
		a.sendCommandAck(traceparent, cmd.CommandId, cmd.RunId, false, "worktree_manager_unavailable", nil)
		return
	}
	if err := a.worktrees.RollbackToCheckpoint(ctx, cmd.WorktreeDir, cmd.CheckpointRef); err != nil {
		a.sendCommandAck(traceparent, cmd.CommandId, cmd.RunId, false, "rollback_failed:"+err.Error(), nil)
		return
	}
	a.sendCommandAck(traceparent, cmd.CommandId, cmd.RunId, true, "", nil)
}

func (a *Agent) handleRebaseWorktree(ctx context.Context, traceparent string, cmd *nodepb.RebaseWorktreeCommand) {
	if cmd == nil {
		return
	}
	if a.worktrees == nil {
		a.sendCommandAck(traceparent, cmd.CommandId, "", false, "worktree_manager_unavailable", nil)
		return
	}
	res, err := a.worktrees.AutoRebase(ctx, cmd.WorktreeDir, cmd.TargetRef, cmd.AbortOnConflict)
	if err != nil {
		a.sendCommandAck(traceparent, cmd.CommandId, "", false, "rebase_failed:"+err.Error(), nil)
		return
	}
	raw, err := json.Marshal(struct {
		Clean         bool     `json:"clean"`
		HeadSHA       string   `json:"head_sha"`
		ConflictFiles []string `json:"conflict_files,omitempty"`
	}{
		Clean:         res.Clean,
		HeadSHA:       res.HeadSHA,
		ConflictFiles: res.ConflictFiles,
	})
	if err != nil {
		a.sendCommandAck(traceparent, cmd.CommandId, "", false, "rebase_marshal:"+err.Error(), nil)
		return
	}
	a.sendCommandAck(traceparent, cmd.CommandId, "", true, "", raw)
}

func (a *Agent) handleMergeWorktree(ctx context.Context, traceparent string, cmd *nodepb.MergeWorktreeCommand) {
	if cmd == nil {
		return
	}
	if a.worktrees == nil {
		a.sendCommandAck(traceparent, cmd.CommandId, "", false, "worktree_manager_unavailable", nil)
		return
	}
	res, err := a.worktrees.MergeBranch(ctx, cmd.RepoDir, cmd.WorktreeDir, cmd.TargetRef, cmd.ExpectedHeadSha, cmd.Push)
	if err != nil {
		a.sendCommandAck(traceparent, cmd.CommandId, "", false, "merge_failed:"+err.Error(), nil)
		return
	}
	raw, err := json.Marshal(res)
	if err != nil {
		a.sendCommandAck(traceparent, cmd.CommandId, "", false, "merge_marshal:"+err.Error(), nil)
		return
	}
	a.sendCommandAck(traceparent, cmd.CommandId, "", true, "", raw)
}

func (a *Agent) handleCancelRun(ctx context.Context, cmd *nodepb.CancelRunCommand) {
	if cmd == nil {
		return
	}
	now := time.Now().UTC()
	isRunLevelCancel := strings.TrimSpace(cmd.SubtaskId) == ""
	var (
		prepCancel context.CancelFunc
		driverID   string
		invokeDrv  bool
	)
	a.mu.Lock()
	a.pruneCancelTombstonesLocked(now)
	lc, exists := a.runLife[cmd.RunId]
	switch {
	case !isRunLevelCancel:
		// Subtask-scoped cancellation must never mark the whole run canceled or abort startup.
		if exists && lc.phase == runPhaseRunning {
			driverID = lc.driverID
			invokeDrv = true
		} else if !exists {
			invokeDrv = true
		}
	case !exists:
		if len(a.runLife) < maxCancelTombstones {
			a.runLife[cmd.RunId] = &runLifecycle{
				phase:           runPhaseCanceledTombstone,
				cancelRequested: true,
				tombstoneAt:     now,
			}
		}
		invokeDrv = true
	default:
		lc.cancelRequested = true
		switch lc.phase {
		case runPhaseStarting:
			prepCancel = lc.prepCancel
		case runPhaseRunning:
			driverID = lc.driverID
			invokeDrv = true
		case runPhaseCanceledTombstone:
			lc.tombstoneAt = now
		}
	}
	a.mu.Unlock()

	if prepCancel != nil {
		prepCancel()
	}
	if !invokeDrv {
		return
	}
	a.runWG.Go(func() {
		cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), driverCancelTimeout)
		defer cancel()
		if driverID != "" {
			if drv, ok := a.drivers[driverID]; ok {
				if err := drv.Cancel(cancelCtx, cmd.RunId, cmd.SubtaskId); err != nil {
					obs.Logger(cancelCtx).Warn("driver cancel failed", "run_id", cmd.RunId, "driver", driverID, "err", err)
				}
				return
			}
		}
		for _, drv := range a.drivers {
			if err := drv.Cancel(cancelCtx, cmd.RunId, cmd.SubtaskId); err != nil {
				obs.Logger(cancelCtx).Warn("driver cancel failed", "run_id", cmd.RunId, "err", err)
			}
		}
	})
}

func (a *Agent) handleResolvePermission(ctx context.Context, cmd *nodepb.ResolvePermissionCommand) {
	if cmd == nil {
		return
	}
	a.mu.Lock()
	resumeCh := a.activePermResume[cmd.RunId]
	a.mu.Unlock()
	if resumeCh != nil {
		select {
		case resumeCh <- cmd.GateId:
		default:
		}
	}
	for _, drv := range a.drivers {
		if err := drv.ResolvePermission(ctx, cmd.RunId, cmd.GateId, cmd.ChosenOption, cmd.Note); err != nil {
			obs.Logger(ctx).Warn("driver resolve permission failed", "run_id", cmd.RunId, "err", err)
		}
	}
}

func (a *Agent) enqueueSend(env *nodepb.Envelope) {
	select {
	case a.sendCh <- env:
	default:
		// If channel is full during disconnect, Local Execution Journal guarantees replay on reconnect.
	}
}

func (a *Agent) activeSlotCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.activeRuns)
}

func (a *Agent) setConnAlive(v bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.connAlive = v
}

func (a *Agent) isConnAlive() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.connAlive
}

func writeProtoFrame(ctx context.Context, conn *websocket.Conn, env *nodepb.Envelope) error {
	sanitizeEnvelopeUTF8(env)
	raw, err := proto.Marshal(env)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageBinary, raw)
}

// sanitizeEnvelopeUTF8 defends the Protobuf v3 UTF-8 wire invariant at the Node egress boundary
// (covering both live harness events and Local Execution Journal replays) so malformed bytes can
// never poison-pill a WebSocket session or cause an infinite reconnect loop.
func sanitizeEnvelopeUTF8(env *nodepb.Envelope) {
	if env == nil {
		return
	}
	clean := func(s string) string {
		if s == "" {
			return s
		}
		return obs.RedactString(strings.ToValidUTF8(s, "\uFFFD"))
	}
	switch p := env.Payload.(type) {
	case *nodepb.Envelope_RunJournalEvent:
		if ev := p.RunJournalEvent; ev != nil {
			ev.Kind = clean(ev.Kind)
			ev.Summary = clean(ev.Summary)
			ev.TerminalState = clean(ev.TerminalState)
			ev.ErrorCode = clean(ev.ErrorCode)
			ev.ErrorMessage = clean(ev.ErrorMessage)
			ev.SessionId = clean(ev.SessionId)
			ev.CheckpointRef = clean(ev.CheckpointRef)
			ev.WorktreePath = clean(ev.WorktreePath)
			if len(ev.PayloadJson) > 0 {
				ev.PayloadJson = obs.RedactBytes(ev.PayloadJson)
			}
			for i, f := range ev.ChangedFiles {
				ev.ChangedFiles[i] = clean(f)
			}
		}
	case *nodepb.Envelope_PermissionRequest:
		if pr := p.PermissionRequest; pr != nil {
			pr.ToolName = clean(pr.ToolName)
			pr.Summary = clean(pr.Summary)
			for _, o := range pr.Options {
				if o != nil {
					o.Label = clean(o.Label)
				}
			}
		}
	case *nodepb.Envelope_CommandAck:
		if ack := p.CommandAck; ack != nil {
			ack.RejectReason = clean(ack.RejectReason)
		}
	}
}

func readProtoFrame(ctx context.Context, conn *websocket.Conn) (*nodepb.Envelope, error) {
	typ, data, err := conn.Read(ctx)
	if err != nil {
		return nil, err
	}
	if typ != websocket.MessageBinary {
		return nil, errors.New("expected binary protobuf websocket frame")
	}
	var env nodepb.Envelope
	if err := proto.Unmarshal(data, &env); err != nil {
		return nil, err
	}
	return &env, nil
}

func deriveHubMCPURL(hubWSURL string) string {
	u := strings.TrimSpace(hubWSURL)
	switch {
	case strings.HasPrefix(u, "wss://"):
		u = "https://" + strings.TrimPrefix(u, "wss://")
	case strings.HasPrefix(u, "ws://"):
		u = "http://" + strings.TrimPrefix(u, "ws://")
	default:
		return ""
	}
	if base, ok := strings.CutSuffix(u, "/ws/node"); ok {
		return base + "/mcp"
	}
	return strings.TrimRight(u, "/") + "/mcp"
}

func collectRunSecrets(mcpToken, nodeToken string, secretEnv map[string]string) []string {
	out := make([]string, 0, len(secretEnv)+2)
	if s := strings.TrimSpace(mcpToken); s != "" {
		out = append(out, s)
	}
	if s := strings.TrimSpace(nodeToken); s != "" {
		out = append(out, s)
	}
	for _, v := range secretEnv {
		if s := strings.TrimSpace(v); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func redactJournalEvent(ev *nodepb.RunJournalEvent, secrets []string) {
	if ev == nil {
		return
	}
	ev.Summary = obs.RedactString(ev.Summary, secrets...)
	ev.ErrorMessage = obs.RedactString(ev.ErrorMessage, secrets...)
	if len(ev.PayloadJson) > 0 {
		ev.PayloadJson = obs.RedactBytes(ev.PayloadJson, secrets...)
	}
	for i, f := range ev.ChangedFiles {
		ev.ChangedFiles[i] = obs.RedactString(f, secrets...)
	}
}
