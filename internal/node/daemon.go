package node

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/browser"
	"github.com/open-alex/alex/internal/capability"
	"github.com/open-alex/alex/internal/connector"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/extension"
	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/market"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/version"
)

type DaemonConfig struct {
	AllowUpdate     bool   // Explicit, local opt-in of a standalone node up process.
	Service         string // what keeps this process running, see protocol.ServiceNone
	NodeID          string
	OtherIDs        []string // tried in turn when the Hub refuses the device under NodeID
	NodeName        string
	NodeDir         string
	HubWSURL        string
	BearerToken     string
	Labels          map[string]string
	Harnesses       []domain.NodeHarness
	Adapters        map[domain.HarnessKind]protocol.HarnessAdapter
	RefreshAdapters func(ctx context.Context) (map[domain.HarnessKind]protocol.HarnessAdapter, []domain.NodeHarness)
	SignedIn        func(nodeID string) // hears the ID under which the Hub let the device in
	SignedOut       func(why error)     // hears that it is not connected, or not any more
	Clock           Clock
	WatchdogIdle    time.Duration // how long a CLI may say nothing after it was started
	ShimSocketSeed  string
	InHub           bool // runs inside the Hub's process and speaks its language already
}

// Daemon runs on a compute Node, connects outbound over WSS to the Hub,
// enforces local idempotency + crash replay via journal.db, manages UDS MCP,
// and drives registered HarnessAdapters.
type Daemon struct {
	grant          *protocol.WorkspaceGrant
	openRoots      []string   // where the grant does not hold, see readOpenRoots
	made           sync.Map   // directories made for a project since the start, by path
	eventMu        sync.Mutex // journal order, reconnect replay and live delivery
	activeCommands map[domain.SessionID]string
	dirSlots       chan struct{}
	spares         spares
	indexing       sync.Mutex // one look through the records of the coding tools at a time
	rootsMu        sync.Mutex // held while project-roots.json is changed
	jobs           nodeJobs
	stage          programStage
	update         programTransfer // current WS reader only
	lines          sync.Map        // a lock for each kind of request to a session
	moving         sync.Map        // a lock for each session's changes
	cfg            DaemonConfig
	journal        *Journal
	pump           pump // what turns have to tell, in order
	closed         bool
	watchdog       *Watchdog
	beat, silence  time.Duration
	startLimit     time.Duration
	recheck        time.Duration

	git  gitSeen
	told told

	originsMu sync.Mutex
	origins   map[string]*originLook // the last one at each branch of a remote

	mu            sync.Mutex
	runCtx        context.Context
	conn          *websocket.Conn
	nodeID        domain.NodeID
	access        map[domain.SessionID]sessionAccess
	checks        map[string]context.CancelFunc // of projects, by job
	pendingMCP    map[string]chan protocol.MCPProxyResponse
	terminals     map[string]*keptTerminal
	lostTerminals map[string]string       // found dead at the start of this program, and why
	views         map[string]*browserView // by viewer
	desk          desk
	outsiders     map[domain.ThreadID]*outsiderTurn // the last one of each conversation
	onUndo        func(step string, i int) error    // a test stops an undo half way
	boxes         browser.Boxes                     // open boxes for an import coming in
}

func NewDaemon(ctx context.Context, cfg DaemonConfig) (*Daemon, error) {
	if cfg.NodeDir == "" {
		return nil, fmt.Errorf("NodeDir required")
	}
	if err := os.MkdirAll(cfg.NodeDir, 0o700); err != nil {
		return nil, err
	}
	grant, err := readGrant(cfg.NodeDir)
	if err != nil {
		return nil, err
	}
	open, err := readOpenRoots(cfg.NodeDir)
	if err != nil {
		Log.Printf("%q keeps to its grant everywhere: %v", cfg.NodeName, err)
	}
	j, err := OpenJournal(ctx, filepath.Join(cfg.NodeDir, "journal.db"))
	if err != nil {
		return nil, err
	}
	if _, err = j.db.ExecContext(ctx, "UPDATE inbound_commands SET status='interrupted' WHERE kind=? AND status='accepted'", protocol.MethodProjectJob); err != nil {
		_ = j.Close()
		return nil, err
	}
	// Unique across daemon incarnations. A previous process may have
	// exited without unlinking its sockets.
	cfg.ShimSocketSeed += "|" + domain.NewID("daemon")
	if cfg.WatchdogIdle <= 0 {
		cfg.WatchdogIdle = time.Minute
	}
	d := &Daemon{grant: grant, openRoots: open,
		activeCommands: make(map[domain.SessionID]string),
		dirSlots:       make(chan struct{}, 4),
		cfg:            cfg,
		beat:           30 * time.Second,
		silence:        90 * time.Second,
		startLimit:     adapter.StartLimit,
		recheck:        time.Minute,
		journal:        j,
		watchdog:       NewWatchdog(cfg.Clock),
		access:         make(map[domain.SessionID]sessionAccess),
		checks:         map[string]context.CancelFunc{},
		pendingMCP:     make(map[string]chan protocol.MCPProxyResponse),
		outsiders:      make(map[domain.ThreadID]*outsiderTurn),
	}
	return d, nil
}

func (d *Daemon) Journal() *Journal   { return d.journal }
func (d *Daemon) Watchdog() *Watchdog { return d.watchdog }

// SocketPath returns the active endpoint only. Warm native processes
// retain their MCP configuration, so each session rebinds its own path.
func (d *Daemon) SocketPath(sid domain.SessionID) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if a := d.access[sid]; a.socket != nil {
		return a.socket.Path()
	}
	return ""
}

type sessionAccess struct {
	harness    domain.HarnessKind
	opened     chan struct{}      // closed once it is settled where it works, or that it does not begin
	begun      chan struct{}      // closed once the executor has the turn, or nobody ever will
	giveUp     context.CancelFunc // ends the wait for its files
	socket     *UDSServer         // from when it is about to begin
	roots      []string
	dir        string // where it works, if the Hub did not say
	readOnly   bool
	stopped    bool // the owner asked for this turn to end
	stuck      bool // its CLI never got going and is being ended
	checkpoint bool
	free       bool // see unrestricted
	change     *observation
	marks      turnMarks
}

func (a sessionAccess) end() {
	a.giveUp()
	if a.socket != nil {
		_ = a.socket.Close()
	}
}

func (d *Daemon) checkFileAccess(sid domain.SessionID, path string, roots []string, write bool) error {
	d.mu.Lock()
	a, ok := d.access[sid]
	d.mu.Unlock()
	if ok && a.opened != nil {
		<-a.opened // a turn that has just come in
		d.mu.Lock()
		a, ok = d.access[sid]
		d.mu.Unlock()
	}
	if !ok {
		return fmt.Errorf("inactive node session")
	}
	if write && a.readOnly {
		return fmt.Errorf("plan mode forbids file writes")
	}
	return IntersectScopeRoots(path, roots, a.roots)
}

func (d *Daemon) Close(ctx context.Context) error {
	d.mu.Lock()
	d.closed = true
	for id, a := range d.access {
		a.end()
		delete(d.access, id)
	}
	for _, r := range d.outsiders {
		r.stop()
	}
	ads := make([]protocol.HarnessAdapter, 0, len(d.cfg.Adapters))
	for _, ad := range d.cfg.Adapters {
		ads = append(ads, ad)
	}
	d.mu.Unlock()
	for _, ad := range ads {
		_ = ad.Close(ctx)
	}
	idle := make(chan struct{})
	go func() { d.jobs.Wait(); d.pump.drain(); close(idle) }()
	select {
	case <-idle:
	case <-ctx.Done():
	case <-time.After(3 * time.Second): // a check whose context nobody canceled
	}
	d.mu.Lock()
	if d.conn != nil {
		_ = d.conn.Close(websocket.StatusNormalClosure, "shutdown")
		d.conn = nil
	}
	d.mu.Unlock()
	return d.journal.Close()
}

const (
	defaultReconnectDelay = 150 * time.Millisecond
	maxReconnectDelay     = 5 * time.Second
	stableConnThreshold   = 10 * time.Second
	protoMismatchMinDelay = 1 * time.Second
	protoMismatchMaxDelay = 30 * time.Second
)

// Log is where a device writes down what happened to it.
var Log = log.New(os.Stderr, "alex node ", log.LstdFlags|log.Lmsgprefix)

// ErrProtocolMismatch indicates the Hub rejected node.register because the
// Node and Hub run incompatible protocol_version values.
var ErrProtocolMismatch = errors.New("protocol_version mismatch")

func nextReconnectBackoff(cur time.Duration) time.Duration {
	if cur < defaultReconnectDelay {
		return defaultReconnectDelay
	}
	next := cur * 2
	if next > maxReconnectDelay {
		return maxReconnectDelay
	}
	return next
}

func boundNodeField(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if b.Len()+len(string(r)) > maxBytes {
			break
		}
		b.WriteRune(r)
	}
	return b.String() + "\n...[clipped]"
}

func nextProtoBackoff(cur time.Duration) time.Duration {
	if cur < protoMismatchMinDelay {
		return protoMismatchMinDelay
	}
	next := cur * 2
	if next > protoMismatchMaxDelay {
		return protoMismatchMaxDelay
	}
	return next
}

// Run connects and stays connected (retrying on disconnect) until ctx is canceled.
func (d *Daemon) Run(ctx context.Context) error {
	d.mu.Lock()
	defer d.stage.discard()
	d.runCtx = ctx
	ads := make([]protocol.HarnessAdapter, 0, len(d.cfg.Adapters))
	for _, ad := range d.cfg.Adapters {
		ads = append(ads, ad)
	}
	d.mu.Unlock()
	d.endLeftBehind(ctx)
	d.leaves(ctx, "")
	d.unlock()
	// Start event pumps for each adapter once.
	for _, ad := range ads {
		go d.pumpAdapterEvents(ctx, ad)
	}
	go d.watchStarts(ctx)
	d.findTerminals(ctx)
	go dropOldPictures(ctx, d.cfg.NodeDir)

	protoDelay := time.Duration(0)
	connDelay := defaultReconnectDelay
	lastErrStr := ""
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		started := time.Now()
		err := d.connectOnce(ctx)
		if errors.Is(err, ErrProgramUpdated) || errors.Is(err, ErrRestart) {
			return err
		}
		if d.cfg.SignedOut != nil && ctx.Err() == nil {
			d.cfg.SignedOut(err)
		}
		var delay time.Duration
		if errors.Is(err, ErrProtocolMismatch) {
			protoDelay = nextProtoBackoff(protoDelay)
			delay = protoDelay
			connDelay = defaultReconnectDelay
			lastErrStr = ""
			Log.Printf("%q cannot talk to this Hub: %v (retrying in %s)", d.cfg.NodeName, err, delay)
		} else {
			protoDelay = 0
			if time.Since(started) >= stableConnThreshold {
				connDelay = defaultReconnectDelay
				lastErrStr = ""
				delay = defaultReconnectDelay
			} else {
				delay = connDelay
				connDelay = nextReconnectBackoff(connDelay)
			}
			if err != nil && err.Error() != lastErrStr && ctx.Err() == nil {
				Log.Printf("%q disconnected: %v (retrying in %s)", d.cfg.NodeName, err, delay)
				lastErrStr = err.Error()
			}
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (d *Daemon) WaitConnected(ctx context.Context) error {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		d.mu.Lock()
		ok := d.conn != nil && d.nodeID != ""
		d.mu.Unlock()
		if ok {
			return nil
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// signIn opens the connection, under the first ID that goes with the credentials.
func (d *Daemon) signIn(ctx context.Context) (*websocket.Conn, error) {
	d.mu.Lock()
	ids := append([]string{d.cfg.NodeID}, d.cfg.OtherIDs...)
	d.mu.Unlock()
	var refused error
	for _, id := range ids {
		hdr := http.Header{}
		hdr.Set("Authorization", "Bearer "+d.cfg.BearerToken)
		hdr.Set("X-Alex-Node-Name", d.cfg.NodeName)
		if id != "" {
			hdr.Set("X-Alex-Node-ID", id)
		}
		c, resp, err := websocket.Dial(ctx, d.cfg.HubWSURL, &websocket.DialOptions{HTTPHeader: hdr, CompressionMode: websocket.CompressionNoContextTakeover})
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
			return c, err
		}
		refused = err
	}
	if d.cfg.InHub { // gets new credentials when the Hub starts again
		return nil, refused
	}
	return nil, say.Errorf("Hub 不认这台设备的凭据，没有让它连上。可能是它在网页上被删掉了，或者另外配对过。要接着用，在网页「设备」页点「配对设备」，填它在那里的名字，已经有这台设备就勾上「替换」，再停掉这里的 Alex，运行给出的命令")
}

func (d *Daemon) connectOnce(ctx context.Context) error {
	c, err := d.signIn(ctx)
	if err != nil {
		return err
	}
	c.SetReadLimit(protocol.MaxWSFrameBytes)
	defer d.update.discard()
	defer d.stage.detach()
	defer d.leaveTerminals() // whoever looked at one did so over this connection
	defer d.leaveBrowser()
	defer d.desk.leave()
	d.mu.Lock()
	d.conn = c
	d.mu.Unlock()

	defer func() {
		d.mu.Lock()
		if d.conn == c {
			d.conn = nil
			d.nodeID = ""
		}
		d.mu.Unlock()
		_ = c.Close(websocket.StatusNormalClosure, "disconnect")
	}()

	d.eventMu.Lock()
	lastSeq, err := d.journal.LastSeq(ctx)
	if err != nil {
		d.eventMu.Unlock()
		return fmt.Errorf("read journal: %w", err) // 0 would say that all records are gone
	}
	activeAtRegister := d.snapshotActiveSessions()
	d.mu.Lock()
	harnesses := d.cfg.Harnesses
	d.mu.Unlock()
	d.eventMu.Unlock()
	regID := domain.NewID("reg")
	regParams, _ := json.Marshal(protocol.NodeRegisterParams{
		InHub:            d.cfg.InHub,
		ProgramPlatform:  runtime.GOOS + "/" + runtime.GOARCH,
		UpdatePlatform:   d.updatePlatform(version.Current()),
		UpdateStream:     d.updatePlatform(version.Current()) != "",
		UpdateInterrupts: d.updatePlatform(version.Current()) != "",
		Restarts:         !d.cfg.InHub,
		Service:          d.cfg.Service,
		Resources:        resources(),
		ManagedVersion:   protocol.ManagedTextResources, ManagedCodex: d.grant != nil,
		Forks:            true,
		OneTool:          true,
		Terminal:         d.terminalAccess(),
		Shells:           true,
		Terminals:        d.liveTerminals(),
		LostTerminals:    d.terminalsLost(),
		Browser:          d.browserAccess(),
		Desktop:          d.desktopWay(ctx),
		Consents:         consentsHere(),
		Desk:             true,
		Wraps:            true,
		SteerFiles:       true,
		WorkdirProbe:     true,
		CommittedCopies:  true,
		TurnRights:       true,
		Outsiders:        true,
		ProjectDirs:      true,
		MakesDirs:        true,
		ProtocolVersion:  version.ProtocolVersion,
		Version:          version.Version,
		Commit:           version.Commit,
		NodeName:         d.cfg.NodeName,
		Labels:           d.cfg.Labels,
		Detected:         d.detected(),
		Harnesses:        d.availableHarnesses(harnesses),
		LastNodeEventSeq: lastSeq,
		ActiveSessionIDs: activeAtRegister,
		StartedAt:        programStarted,
		BootedAt:         bootedAt(),
		Sample:           d.sample(ctx, activeAtRegister),
		BuildDate:        version.BuildDate,
	})
	if err := d.writeWire(ctx, c, protocol.WireMessage{
		ID:     regID,
		Method: protocol.MethodNodeRegister,
		Params: regParams,
	}); err != nil {
		return err
	}

	hbCtx, hbCancel := context.WithCancel(ctx)
	defer hbCancel()
	go func() {
		ticker := time.NewTicker(d.beat)
		defer ticker.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-ticker.C:
				d.mu.Lock()
				nid := d.nodeID
				activeConn := d.conn
				d.mu.Unlock()
				if nid == "" || activeConn != c {
					continue
				}
				seq, _ := d.journal.LastSeq(hbCtx)
				activeIDs := d.snapshotActiveSessions()
				hp, _ := json.Marshal(protocol.NodeHeartbeatParams{
					Resources:        d.sample(hbCtx, activeIDs),
					NodeID:           nid,
					LastNodeEventSeq: seq,
					ActiveSessions:   len(activeIDs),
					ActiveSessionIDs: activeIDs,
					Load:             loadAverage() * 1000 / float64(max(1000, resources().CPUMillis)),
				})
				// The Hub answers whatever has an ID, and so shows that it is still there.
				_ = d.writeWire(hbCtx, c, protocol.WireMessage{
					ID:     "beat",
					Method: protocol.MethodNodeHeartbeat,
					Params: hp,
				})
			}
		}
	}()

	for {
		silent, cancel := context.WithTimeout(ctx, d.silence)
		kind, data, err := c.Read(silent)
		cancel()
		if err != nil {
			return err
		}
		if kind == websocket.MessageBinary {
			if err := d.stageProgram(ctx, c, protocol.WireMessage{}, data); err != nil {
				return err
			}
			continue
		}
		var msg protocol.WireMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		if !d.cfg.InHub {
			say.Use(msg.Language)
		}
		if err := d.handleWire(ctx, c, msg, regID); err != nil {
			return err
		}
	}
}

func (d *Daemon) handleWire(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage, regID string) error {
	if msg.Method == "" && msg.ID != "" {
		// Check pending MCP proxy response first.
		d.mu.Lock()
		ch, isMCP := d.pendingMCP[msg.ID]
		if isMCP {
			delete(d.pendingMCP, msg.ID)
		}
		d.mu.Unlock()
		if isMCP {
			var resp protocol.MCPProxyResponse
			_ = json.Unmarshal(msg.Result, &resp)
			ch <- resp
			return nil
		}
		// Handle register error explicitly.
		if msg.ID == regID && msg.Error != nil {
			var regErr error
			if strings.Contains(msg.Error.Message, "protocol_version mismatch") {
				regErr = fmt.Errorf("%w: %s", ErrProtocolMismatch, msg.Error.Message)
			} else {
				regErr = fmt.Errorf("node register rejected (code=%d): %s", msg.Error.Code, msg.Error.Message)
			}
			if !errors.Is(regErr, ErrProtocolMismatch) {
				Log.Printf("%q was refused: %v", d.cfg.NodeName, regErr)
			}
			return regErr
		}
		// Otherwise check register result.
		var regRes protocol.NodeRegisterResult
		if err := json.Unmarshal(msg.Result, &regRes); err == nil && regRes.NodeID != "" {
			d.eventMu.Lock()
			defer d.eventMu.Unlock()
			if err := d.journal.MarkHubAcked(ctx, regRes.LastHubAckedSeq); err != nil {
				return err
			}
			unacked, err := d.journal.ListUnackedEvents(ctx, regRes.LastHubAckedSeq)
			if err != nil {
				return err
			}
			for _, ev := range unacked {
				if err := d.sendEventFrame(ctx, c, ev.Seq, domain.SessionID(ev.SessionID), ev.EventType, json.RawMessage(ev.Payload)); err != nil {
					return err
				}
			}
			d.mu.Lock()
			d.nodeID = regRes.NodeID
			d.cfg.NodeID, d.cfg.OtherIDs = string(regRes.NodeID), nil
			d.mu.Unlock()
			if d.cfg.SignedIn != nil {
				d.cfg.SignedIn(string(regRes.NodeID))
			}
			Log.Printf("%q connected", d.cfg.NodeName)
		}
		return nil
	}

	switch msg.Method {
	case protocol.MethodStageProgram:
		return d.stageProgram(ctx, c, msg, nil)
	case protocol.MethodDeviceUpdate:
		return d.receiveProgram(ctx, c, msg)
	case protocol.MethodRestart:
		return d.receiveRestart(ctx, c, msg)
	case protocol.MethodDispatchCommand:
		var p protocol.DispatchCommandParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			return nil
		}
		if p.SessionID == "" {
			return fmt.Errorf("missing dispatch session")
		}
		// Dispatches are single-flight per session. Never acknowledge another
		// command as accepted or replace a running turn's listener or receipt.
		busy, err := d.accept(ctx, p)
		if busy {
			return d.writeWire(ctx, c, protocol.WireMessage{
				ID: msg.ID, Error: &protocol.WireError{Code: protocol.CodeBusy, Message: "session busy or node stopping"},
			})
		}
		return err

	case protocol.MethodSteerTurn:
		var p protocol.SteerTurnParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			return nil
		}
		// The executor takes its time to answer, and a stop has to get past it.
		// Asked twice, the second waits for what became of the first.
		go d.oneAtATime("words "+string(p.SessionID), func() {
			_ = d.report(ctx, c, msg.ID, d.journal.once(ctx, p.CommandID, p.SessionID, msg.Method, func() error {
				ad := d.begunTurn(ctx, p.SessionID)
				if ad == nil {
					return errNotRunning
				}
				return d.steer(ctx, ad, p)
			}))
		})

	case protocol.MethodInterruptTurn:
		var p protocol.InterruptTurnParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			return nil
		}
		return d.report(ctx, c, msg.ID, d.journal.once(ctx, p.CommandID, p.SessionID, msg.Method, func() error {
			return d.interrupt(ctx, p.SessionID)
		}))

	case protocol.MethodResolveApproval:
		var p protocol.ResolveApprovalParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			return nil
		}
		// It goes before a stop that comes right behind it. But an executor that hangs
		// may never take it, and that is no reason to keep the stop waiting.
		done := make(chan struct{})
		go d.oneAtATime("approval "+string(p.SessionID), func() {
			defer close(done)
			_ = d.report(ctx, c, msg.ID, d.journal.once(ctx, string(p.ApprovalID), p.SessionID, msg.Method, func() error {
				return d.resolveApproval(ctx, p)
			}))
		})
		select {
		case <-done:
		case <-time.After(approvalWait):
		}

	case protocol.MethodAckEvents:
		var p protocol.AckEventsParams
		if err := json.Unmarshal(msg.Params, &p); err == nil {
			_ = d.journal.MarkHubAcked(ctx, p.UpToSeq)
		}

	case extension.Method:
		d.finishes(func() { d.serveExtension(ctx, c, msg) })
	case protocol.MethodTurnChanges, protocol.MethodTurnUndo, protocol.MethodPutBack, protocol.MethodDropCopy:
		d.finishes(func() { d.serveChanges(ctx, c, msg) }) // it is at the owner's files
	case capability.Method:
		go func() {
			var q capability.Query
			reply := protocol.WireMessage{ID: msg.ID}
			if json.Unmarshal(msg.Params, &q) != nil {
				reply.Error = &protocol.WireError{Code: -32602, Message: "invalid scan"}
			} else {
				reply.Result, _ = json.Marshal(capability.Discover(q))
			}
			_ = d.writeWire(ctx, c, reply)
		}()
	case market.Method:
		go answer(ctx, d, c, msg, func(q market.Query) (any, error) { return market.Device(ctx, d.alexHome(), q), nil })
	case market.RunMethod:
		go answer(ctx, d, c, msg, func(q market.Launch) (any, error) { return market.Run(ctx, d.alexHome(), q), nil })
	case larkarchive.LookupMethod:
		go answer(ctx, d, c, msg, func(q larkarchive.Lookup) (any, error) { return d.onlineLookup(ctx, q) })
	case larkarchive.Method:
		go answer(ctx, d, c, msg, func(q larkarchive.Request) (any, error) { return d.personalPage(ctx, q) })
	case connector.Method:
		go func() {
			var q connector.Request
			reply := protocol.WireMessage{ID: msg.ID}
			if json.Unmarshal(msg.Params, &q) != nil {
				reply.Error = &protocol.WireError{Code: -32001, Message: "invalid connector request"}
			} else {
				reply.Result, _ = json.Marshal(connector.Run(ctx, d.cfg.NodeDir, q))
			}
			_ = d.writeWire(ctx, c, reply)
		}()
	case protocol.MethodSkillSource:
		go d.serveSkillSources(ctx, c, msg)
	case protocol.MethodProjectJob:
		d.finishes(func() { d.serveJob(ctx, c, msg) })
	case protocol.MethodProjectProbe:
		go d.serveProbe(ctx, c, msg)
	case protocol.MethodFindCommit:
		go answer(ctx, d, c, msg, d.findCommit(ctx))
	case protocol.MethodCommitFacts:
		go answer(ctx, d, c, msg, d.commitFacts(ctx))
	case protocol.MethodFindCI:
		go answer(ctx, d, c, msg, d.findCI(ctx))
	case protocol.MethodTurnFile:
		go d.serveTurnFile(ctx, c, msg)
	case protocol.MethodNodeFSRead:
		go answer(ctx, d, c, msg, d.readFile)
	case protocol.MethodNodeFSWrite:
		d.finishes(func() { answer(ctx, d, c, msg, d.writeFile) })
	case protocol.MethodNodeWorkdirInfo:
		go answer(ctx, d, c, msg, lookAtDir(ctx))
	case protocol.MethodLeaveSession:
		go answer(ctx, d, c, msg, d.leaveSession(ctx))
	case protocol.MethodTerminalOpen:
		d.finishes(func() { answer(ctx, d, c, msg, d.openTerminal(context.WithoutCancel(ctx))) })
	case protocol.MethodTerminalFrame: // in the order it was typed
		d.toTerminal(context.WithoutCancel(ctx), msg.Params)
	case protocol.MethodBrowserFrame:
		d.toBrowser(context.WithoutCancel(ctx), msg.Params)
	case protocol.MethodDesktopFrame:
		d.toDesktop(context.WithoutCancel(ctx), msg.Params)
	case protocol.MethodDesktopSet:
		go answer(ctx, d, c, msg, d.setDesktop(context.WithoutCancel(ctx)))
	case protocol.MethodConsents:
		go answer(ctx, d, c, msg, d.consents(context.WithoutCancel(ctx)))
	case protocol.MethodBrowserSources:
		go answer(ctx, d, c, msg, d.browserSources)
	case protocol.MethodBrowserSites:
		go answer(ctx, d, c, msg, d.browserSites(context.WithoutCancel(ctx)))
	case protocol.MethodBrowserKey:
		go answer(ctx, d, c, msg, d.browserKey)
	case protocol.MethodBrowserTake:
		d.finishes(func() { answer(ctx, d, c, msg, d.browserTake(context.WithoutCancel(ctx))) })
	case protocol.MethodBrowserBring:
		d.finishes(func() { answer(ctx, d, c, msg, d.browserBring(context.WithoutCancel(ctx))) })
	case protocol.MethodAskOnce:
		d.finishes(func() { d.serveAskOnce(ctx, c, msg) }) // it has an executor of its own
	case protocol.MethodAnswerOutsider:
		d.finishes(func() { answer(ctx, d, c, msg, d.answerOutsider) })
	case protocol.MethodLeaveOutsider:
		go answer(ctx, d, c, msg, d.leaveOutsider)
	case protocol.MethodHisLogins:
		go answer(ctx, d, c, msg, d.hisLogins(ctx))
	case protocol.MethodDeviceSessions:
		go answer(ctx, d, c, msg, d.deviceSessions(ctx))
	case protocol.MethodSessionWords:
		go answer(ctx, d, c, msg, sessionWords(ctx))
	case protocol.MethodSpareRepo:
		go d.serveSpareRepo(ctx, c, msg)
	case protocol.MethodRepositoryChange:
		d.finishes(func() { answer(ctx, d, c, msg, d.changeRepository(context.WithoutCancel(ctx))) })
	case protocol.MethodProjectDir, protocol.MethodRepoScan, protocol.MethodRepositoryMap:
		select {
		case d.dirSlots <- struct{}{}:
			switch msg.Method {
			case protocol.MethodRepositoryMap:
				go d.serveRepositoryMap(ctx, c, msg)
			case protocol.MethodRepoScan:
				go d.serveRepoScan(ctx, c, msg)
			default:
				go d.serveProjectDir(ctx, c, msg)
			}
		default:
			return d.writeWire(ctx, c, protocol.WireMessage{ID: msg.ID, Error: wireError(-32003, say.Errorf("目录查询繁忙，请稍后重试"))})
		}
	case protocol.MethodNodeRefreshCatalog:
		go func() { // a CLI that does not answer takes its time
			d.refreshHarnesses(ctx)
			d.mu.Lock()
			hs := d.cfg.Harnesses
			d.mu.Unlock()
			resBytes, _ := json.Marshal(protocol.RefreshCatalogResult{Harnesses: d.availableHarnesses(hs)})
			_ = d.writeWire(ctx, c, protocol.WireMessage{ID: msg.ID, Result: resBytes})
		}()

	default:
		// Without an answer the Hub waits until its timeout.
		if msg.ID != "" {
			return d.writeWire(ctx, c, protocol.WireMessage{ID: msg.ID, Error: wireError(protocol.CodeUnknownRequest, say.Errorf("这台设备的版本不支持"))})
		}
	}
	return nil
}

// finishes does what must not be left halfway when this program ends: Close waits for it.
func (d *Daemon) finishes(do func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.closed {
		d.jobs.Go(do)
	}
}

var errNotRunning = say.Errorf("这轮任务没有在这台设备上运行")

// wireError carries err to the Hub, which shows the owner only sentences that
// were written for them.
func wireError(code int, err error) *protocol.WireError {
	return &protocol.WireError{Code: code, Message: err.Error(), Ours: say.Ours(err)}
}

// report tells the Hub how its request went. One that does not wait for the
// answer drops it.
func (d *Daemon) report(ctx context.Context, c *websocket.Conn, id string, err error) error {
	reply := protocol.WireMessage{ID: id, Result: json.RawMessage(`{"ok":true}`)}
	if err != nil {
		code := -32003
		if errors.Is(err, errNotRunning) {
			code = protocol.CodeNotRunning
		} else if errors.Is(err, errNoFiles) {
			code = protocol.CodeNoFiles
		}
		reply = protocol.WireMessage{ID: id, Error: wireError(code, err)}
	}
	return d.writeWire(ctx, c, reply)
}

func (d *Daemon) interrupt(ctx context.Context, sid domain.SessionID) error {
	d.mu.Lock()
	a, running := d.access[sid]
	if running {
		a.stopped = true
		d.access[sid] = a
	}
	ad := d.cfg.Adapters[a.harness]
	d.mu.Unlock()
	if !running {
		return errNotRunning
	}
	select {
	case <-a.begun:
	default: // there is nothing to end yet, and now there will not be
		a.giveUp()
		return nil
	}
	if ad == nil {
		return errNotRunning
	}
	return ad.Interrupt(ctx, sid)
}

// approvalWait is how long everything else waits for an executor to take an answer.
const approvalWait = time.Second

// resolveApproval passes the owner's answer on. After a stop it is no longer
// wanted: the turn still runs for a moment, and an approval would get its step
// done in that time.
func (d *Daemon) resolveApproval(ctx context.Context, p protocol.ResolveApprovalParams) error {
	d.mu.Lock()
	a, running := d.access[p.SessionID]
	ad := d.cfg.Adapters[a.harness]
	d.mu.Unlock()
	switch {
	case !running || ad == nil:
		return errNotRunning
	case a.stopped:
		return say.Errorf("这一轮已经叫停，不再接受批准")
	}
	if err := ad.ResolveApproval(ctx, p.SessionID, p.ApprovalID, p.Approved); err != nil {
		return err
	}
	d.watchdog.SetStatus(p.SessionID, domain.SessionRunning) // refused or not, the turn goes on
	return nil
}

// execDispatch gets a turn to its executor. fetching ends early when the turn is stopped.
func (d *Daemon) execDispatch(ctx, fetching context.Context, p protocol.DispatchCommandParams, open func()) {
	if p.Harness == domain.HarnessAgy && d.limits(p) != nil {
		d.recordAndSend(ctx, p.SessionID, protocol.EventSessionError, map[string]any{
			"error_class": domain.ErrPolicyBlocked, "message": say.T("当前 agy 不支持设备要求的目录隔离，请使用可限制工作区的执行器。"),
		})
		return
	}
	unsent := func(class domain.ErrorClass, why string) {
		d.recordAndSend(ctx, p.SessionID, protocol.EventSessionError, map[string]any{"error_class": class, "message": why, "unsent": true})
	}
	fail := func(err error) { unsent(domain.ErrNotReady, protocol.Scrub(err.Error())) }
	noted := false // what it begins with
	stopped := func() bool {
		if fetching.Err() == nil || ctx.Err() != nil {
			return false
		}
		if noted {
			d.settle(ctx, p.SessionID)
		}
		fail(errors.New("stopped before it began"))
		return true
	}
	if stopped() {
		return
	}
	d.mu.Lock()
	ad, ok := d.cfg.Adapters[p.Harness]
	d.mu.Unlock()
	if !ok {
		unsent(domain.ErrNotRun, protocol.ScrubReport(fmt.Sprintf("unsupported harness %q on node %s", p.Harness, d.cfg.NodeName)))
		return
	}
	box := d // whose limits hold for this turn
	if p.OnlyTool == protocol.HistoryTool {
		var err error
		if box, err = d.apart(&p); err != nil {
			fail(err)
			return
		}
	}
	cwd, err := d.workDir(ctx, p)
	if err != nil {
		fail(err)
		return
	}
	scopes := make([]string, 0, len(p.ScopeRoots))
	for _, sc := range p.ScopeRoots {
		if sc == "" || sc == "." {
			scopes = append(scopes, cwd)
		} else if abs, err := filepath.Abs(sc); err == nil {
			scopes = append(scopes, abs)
		} else {
			scopes = append(scopes, sc)
		}
	}
	var worktreePath, where string
	var inCopy *protocol.OwnCopy
	var observed *observation
	if err := box.checkTurnWorkspace(p, cwd, scopes); err != nil {
		d.recordAndSend(ctx, p.SessionID, protocol.EventSessionError, map[string]any{"error_class": domain.ErrPolicyBlocked, "message": err.Error()})
		return
	}
	if !isDir(cwd) {
		d.recordAndSend(ctx, p.SessionID, protocol.EventSessionError, map[string]any{"error_class": domain.ErrNoWorkdir, "message": say.T("没有这个目录：%s", cwd)})
		return
	}
	checkpoint := d.checkpoint(ctx, p, cwd)
	if p.PriorCommandID != "" && !d.journal.matchesCheckpoint(ctx, p, checkpoint) {
		fail(say.Errorf("未能核实中断前的工作区，停止自动续做"))
		return
	}
	if checkpoint != "" && d.journal.recordCheckpoint(ctx, p, checkpoint) != nil {
		checkpoint = ""
	}
	// The Node owns the filesystem. Snapshot the actual checkout, never the
	// daemon's implicit working directory for an unbound chat.
	if p.CWD != "" && p.CWD != "." && p.PermissionMode != domain.PermPlan {
		root, isGit := ProbeGitRoot(ctx, cwd)
		if err := d.follow(ctx, p.SessionID, p.Follows, p.Copy); err != nil {
			fail(err)
			return
		}
		own, since, err := d.ownCopy(ctx, p.SessionID, p.Copy)
		if err != nil {
			fail(err)
			return
		}
		wt := cmp.Or(own.WorktreePath, filepath.Join(d.cfg.NodeDir, "worktrees", string(p.SessionID)))
		var places []string
		var theirs []Change
		if p.ResumeRef != "" || own.WorktreePath != "" {
			places = append(places, wt)
		}
		if isGit {
			places = append(places, root)
		}
		place, release, err := enter(ctx, places...)
		for until := time.Now().Add(enterTime); err != nil && time.Now().Before(until); place, release, err = enter(ctx, places...) {
			select {
			case <-time.After(enterPause):
			case <-fetching.Done():
				stopped()
				return
			}
		}
		if err != nil {
			fail(err)
			return
		}
		defer release()
		// enter can fall through to the original if the copy disappears
		// while we wait for its lock.
		if own.WorktreePath != "" && place != wt {
			fail(say.Errorf(missingCopy))
			return
		}
		if place != "" {
			if left := (gitDir{root: place}).brokeOff(ctx); left != nil {
				d.recordAndSend(ctx, p.SessionID, protocol.EventSessionStarted, map[string]any{"notice": left.Error()})
			}
		}
		if place == wt {
			worktreePath = wt
		}
		if p.WorktreeMode == "auto" && worktreePath == "" {
			if !isGit {
				fail(say.Errorf("同一个目录里还有一件在改文件，这个目录不在 Git 里，没法分开做"))
				return
			}
			startAt := currentCheckout
			if p.FromCommit {
				startAt = lastCommit
			} else if p.ResumeRef != "" {
				startAt = withUntracked
			}
			if err := startAt.newCopy(ctx, root, wt); err != nil {
				fail(err)
				return
			}
			if err := d.journal.RecordWorktree(ctx, wt, root, string(p.SessionID)); err != nil {
				_ = RemoveWorktree(ctx, root, wt)
				fail(err)
				return
			}
			worktreePath = wt
			own = WorktreeRecord{WorktreePath: wt, RepoRoot: root}
		}
		owners := ""
		if worktreePath != "" {
			owners = cwd
			cwd = own.inside(ctx, cwd)
			scopes, inCopy = own.apart(ctx, scopes)
			scopes = append(scopes, d.theirs(p.SessionID)) // for good: a program that runs on only knows those it began with
			d.recordAndSend(ctx, p.SessionID, protocol.EventSessionStarted, map[string]any{"worktree_path": worktreePath, "notice": p.CopyNotice})
		}
		if where = tellWhere(p, cwd, owners, since); worktreePath != "" {
			where += d.tellChecked(own)
		}
		if isGit || worktreePath != "" {
			if err := d.changesEnd(ctx, p.SessionID, true); err != nil {
				if worktreePath != "" { // do not replace an unfinished merge record
					fail(say.Errorf("看不清目录里有哪些改动，这一轮没有开始，原因是「%s」", inGitsWords(err)))
					return
				}
				Log.Printf("%q lost sight of what the last turn of %s changed: %v", d.cfg.NodeName, p.SessionID, err)
			}
			if worktreePath != "" {
				dir := d.theirs(p.SessionID)
				if err = errors.Join(os.RemoveAll(dir), os.MkdirAll(dir, 0o700)); err != nil {
					Log.Printf("%q cannot show %s what does not go back: %v", d.cfg.NodeName, p.SessionID, err)
				} else if place == wt {
					var said string
					if said, theirs, err = d.goesOnInCopy(ctx, p.SessionID, own, dir); err != nil {
						fail(err)
						return
					}
					where += said
				}
			}
			preview := ""
			if d.grant != nil && p.PermissionMode == domain.PermBypass && d.limits(p) == nil && p.ObserveRepo == "" && p.Harness != domain.HarnessPi {
				preview = root
			}
			if err := d.beginWithPreview(ctx, p.SessionID, cmp.Or(worktreePath, root), preview, theirs...); err != nil {
				fail(say.Errorf("看不清目录里有哪些改动，这一轮没有开始，原因是「%s」", inGitsWords(err)))
				return
			}
			noted = true
			if worktreePath == "" && root == p.ObserveRepo && d.observedCheckout(p) {
				observed, err = d.observe(ctx, root, p.SessionID, p.ObserveSince)
				if err != nil {
					fail(say.Errorf("看不清目录里有哪些改动，这一轮没有开始，原因是「%s」", inGitsWords(err)))
					return
				}
			}
		} else if err := d.arrive(ctx, p.SessionID, cwd); err != nil {
			fail(err)
			return
		}
		release()
	} else if p.CWD == "" || p.CWD == "." {
		if where = d.aboutOwnDir(p, cwd); where == "" {
			where = tellWhere(p, cwd, "", "")
		}
	} else {
		// What it only looks at is still its own, and has to be there for the next turn.
		if err := d.follow(ctx, p.SessionID, p.Follows, p.Copy); err != nil {
			fail(err)
			return
		}
		own, since, err := d.ownCopy(ctx, p.SessionID, p.Copy)
		if err != nil {
			fail(err)
			return
		}
		owners := ""
		if own.WorktreePath != "" { // it only looks, but at its own work
			owners, cwd = cwd, own.inside(ctx, cwd)
			scopes, inCopy = own.apart(ctx, scopes)
		}
		where = tellWhere(p, cwd, owners, since)
		if own.WorktreePath != "" {
			said, err := d.looksInCopy(ctx, p.SessionID, own)
			if err != nil {
				fail(err)
				return
			}
			where += said
		}
	}
	seen, tell := d.justToSee(ctx, p, cwd, inCopy)
	if seen != "" {
		scopes = appendUniquePath(scopes, seen)
	}
	if where = strings.TrimSpace(where + "\n" + tell); where != "" {
		p.LedgerBlock = strings.TrimSpace(p.LedgerBlock + "\n\n<alex_delta>\n" + where + "\n</alex_delta>")
	}

	d.opens(p, scopes, open)

	var stagedAttachments []protocol.StagedAttachment
	if len(p.Attachments) > 0 {
		staged, stageDir, sErr := d.stageFiles(fetching, &p, earlierFilesWait)
		if sErr != nil {
			fail(say.Errorf("附件没有取到，这一轮没有开始：%w", sErr))
			return
		}
		stagedAttachments = staged
		if stageDir != "" {
			scopes = appendUniquePath(scopes, stageDir)
		}
	}

	soon, enough := context.WithTimeout(ctx, gitHereWait)
	at := d.gitHere(soon, p, cwd)
	if enough(); at != "" {
		p.LedgerBlock = strings.TrimSpace(p.LedgerBlock + "\n" + at)
	}
	known, copied := append([]string{cwd}, scopes...), error(nil)
	if inCopy != nil {
		known = append(known, inCopy.Of) // an answer names files there too, and the owner opens them
		copied = d.journal.recordCopy(ctx, *inCopy)
	}
	if err := errors.Join(copied, d.journal.recordDirs(ctx, p.SessionID, known)); err != nil {
		Log.Printf("%q did not note where %s works: %v", d.cfg.NodeName, p.SessionID, err)
	}
	path, err := ShortSocketPath(d.cfg.ShimSocketSeed + "|" + string(p.SessionID))
	if err != nil {
		fail(err)
		return
	}
	sid := p.SessionID
	var past pastWords
	socket, err := StartUDSServer(ctx, path, func(ctx context.Context, r protocol.MCPProxyRequest) protocol.MCPProxyResponse {
		if r.SessionID != sid {
			return protocol.MCPProxyResponse{Reason: "socket session mismatch"}
		}
		if p.OnlyTool != "" && r.ToolName != p.OnlyTool {
			return protocol.MCPProxyResponse{Reason: "this turn may only use " + p.OnlyTool}
		}
		if r.ToolName == protocol.HistoryTool {
			return past.answer(ctx, d, r, p.HistoryDays)
		}
		if claude, ok := ad.(*adapter.ClaudeAdapter); ok && r.ToolName == protocol.AskOwnerTool {
			return protocol.MCPProxyResponse{Allowed: true, Result: claude.Ask(sid, cwd, r.Arguments)}
		}
		return d.forwardMCP(ctx, r)
	})
	if err != nil {
		fail(err)
		return
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		_ = socket.Close()
		return
	}
	a := d.access[p.SessionID]
	a.socket, a.checkpoint, a.free, a.change = socket, checkpoint != "", box == d && d.unrestricted(p), observed
	a.roots = append([]string(nil), scopes...)
	if p.CWD == "" || p.CWD == "." {
		a.dir = cwd
	}
	d.access[p.SessionID] = a
	d.mu.Unlock()
	d.watchdog.Track(p.SessionID, d.cfg.WatchdogIdle)

	cleanEnv := d.executorEnv(os.Environ())
	grant := box.limits(p)
	if p.SkillDigest != "" || len(p.Skills) > 0 {
		var setupErr error
		if p.Harness == domain.HarnessCodex {
			cleanEnv, grant, setupErr = box.managedCodex(ctx, p, cwd, cleanEnv)
		} else {
			cleanEnv, setupErr = box.managedText(&p, cleanEnv)
		}
		if setupErr != nil {
			d.watchdog.Untrack(p.SessionID)
			fail(setupErr)
			return
		}
	}
	if p.Fork != nil {
		if err := d.bringFork(ctx, p); err != nil {
			Log.Printf("%q begins %s with a note, not as a fork of %s: %v", d.cfg.NodeName, p.SessionID, p.Fork.Session, err)
			p.LedgerBlock, p.Fork = p.Fork.Afresh(p.LedgerBlock), nil
			d.recordAndSend(ctx, p.SessionID, protocol.EventActivityNote, map[string]any{"kind": protocol.ActivityNotice, "text": say.T("原会话没有打开，改用记录接着做。")})
		}
	}
	if p.SkillDigest != "" && box == d {
		names := []string{}
		for _, s := range p.Skills {
			names = append(names, s.Name)
		}
		d.recordAndSend(ctx, p.SessionID, "session.environment", map[string]any{"digest": p.SkillDigest, "names": names, "harness": p.Harness, "command_id": p.CommandID})
	}
	if stopped() {
		d.watchdog.Untrack(p.SessionID)
		return
	}
	if observed != nil {
		if err := d.journal.tellLater(ctx, p.SessionID, observed); err != nil {
			d.watchdog.Untrack(p.SessionID)
			fail(err)
			return
		}
	}
	d.partOver(p.SessionID, protocol.TurnSetup)
	err = ad.StartOrResume(ctx, protocol.AdapterStartRequest{Grant: grant, OnlyTool: p.OnlyTool, Desk: p.Desk, Copy: inCopy,
		ChatNetwork:    d.chatNetwork(p),
		SessionID:      p.SessionID,
		Harness:        p.Harness,
		Model:          p.Model,
		Effort:         p.Effort,
		PermissionMode: p.PermissionMode,
		CWD:            cwd,
		ScopeRoots:     scopes,
		ResumeRef:      p.ResumeRef,
		Fork:           p.Fork,
		PrefixBlock:    p.PrefixBlock,
		LedgerBlock:    p.LedgerBlock,
		UserPrompt:     p.UserPrompt,
		Attachments:    stagedAttachments,
		ExtRevision:    p.ExtRevision,
		MCPSocketPath:  socket.Path(),
		BrowserDir:     d.browserFor(p, grant),
		BrowserOf:      p.ThreadID,
		CleanEnv:       cleanEnv,
	})
	if err != nil {
		d.watchdog.Untrack(p.SessionID)
		if observed != nil && observed.from == observed.start { // there is nothing to tell
			_ = d.journal.told(ctx, p.SessionID)
		}
		unsent(domain.ErrNotRun, protocol.ScrubReport(err.Error()))
		return
	}
	if _, err := d.journal.db.ExecContext(ctx, `DELETE FROM files_since WHERE session_id=?`, string(p.SessionID)); err != nil {
		Log.Printf("%q will tell %s once more what became of its files: %v", d.cfg.NodeName, p.SessionID, err)
	}
}

func (d *Daemon) pumpAdapterEvents(ctx context.Context, ad protocol.HarnessAdapter) {
	ch := ad.Events()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			d.watchdog.Heartbeat(ev.SessionID)
			d.pump.put(ev, func(ev protocol.AdapterEvent) { d.handleAdapterEvent(ctx, ev) })
		}
	}
}

// settle keeps what a turn has changed, and lists it. If it cannot, the first look
// at the changes tries again.
func (d *Daemon) settle(ctx context.Context, sid domain.SessionID) []protocol.TurnFile {
	ctx, cancel := context.WithTimeout(ctx, settleTime)
	defer cancel()
	was, err := d.journal.changes(ctx, sid)
	if err == nil {
		err = d.changesEnd(ctx, sid, false)
	}
	var files []protocol.TurnFile
	if err == nil {
		files, err = d.changedSince(ctx, sid, was.running)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		Log.Printf("%q has not kept, or cannot list, what %s changed: %v", d.cfg.NodeName, sid, err)
	}
	return files
}

// changedSince lists what a turn that began with a snapshot has changed. If another
// conversation was at work in the same place, nobody knows who did what.
func (d *Daemon) changedSince(ctx context.Context, sid domain.SessionID, began string) (out []protocol.TurnFile, err error) {
	c, err := d.journal.changes(ctx, sid)
	if err != nil || began == "" || c.before != began {
		return nil, err
	}
	if n, err := d.journal.note(ctx, sid, c.after); err != nil || n.Why == whyShared {
		return nil, err
	}
	files, err := gitDir{root: c.root}.counts(ctx, c.before, c.after)
	for _, f := range files[:min(len(files), maxChangedFiles)] {
		out = append(out, protocol.TurnFile{Path: f.Path, Added: f.Added, Removed: f.Removed})
	}
	return out, err
}

// handleAdapterEvent is called from the line of the conversation, see pump.
func (d *Daemon) handleAdapterEvent(ctx context.Context, ev protocol.AdapterEvent) {
	ev = adapter.AsUsedUp(d.ending(ev))
	over := map[string]any{}
	if ev.Kind == "completed" || ev.Kind == "error" {
		if files := d.settle(ctx, ev.SessionID); len(files) > 0 {
			over["files"] = files
		}
	}
	switch ev.Kind {
	case "started":
		d.mu.Lock()
		dir := d.access[ev.SessionID].dir
		d.mu.Unlock()
		d.record(ctx, ev.SessionID, protocol.EventSessionStarted, map[string]any{
			"cli_session_ref": ev.CLISessionID,
			"cli_resume_cmd":  ev.CLIResumeCmd,
			// Without it the Hub takes the device for one that does not know auto.
			"permission_mode": ev.PermissionMode,
			"permission_why":  ev.PermissionWhy,
			"work_dir":        dir,
		})
	case "delta":
		d.record(ctx, ev.SessionID, protocol.EventAssistantDelta, map[string]any{"text": ev.Text, "part": ev.Part})
	case "tool_started":
		d.git.edits(ev)
		d.record(ctx, ev.SessionID, protocol.EventToolStarted, map[string]any{
			"scope":         protocol.MaskScope(ev.Scope),
			"id":            ev.ToolCallID,
			"kind":          ev.ToolKind,
			"tool":          ev.ToolName,
			"target":        protocol.MaskText(ev.ToolTarget, 512),
			"input_preview": protocol.MaskText(ev.ToolInput, protocol.MaxToolEventFieldBytes),
			"status":        "running",
		})
	case "tool_completed":
		d.git.edits(ev)
		status := ev.ToolStatus
		if status == "" {
			status = "ok"
		}
		d.mu.Lock()
		cwd := d.access[ev.SessionID].dir
		d.mu.Unlock()
		d.record(ctx, ev.SessionID, protocol.EventToolCompleted, map[string]any{
			"scope":          protocol.MaskScope(ev.Scope),
			"pictures":       d.keepPictures(ev.SessionID, cwd, ev.Pictures),
			"id":             ev.ToolCallID,
			"kind":           ev.ToolKind,
			"tool":           ev.ToolName,
			"target":         protocol.MaskText(ev.ToolTarget, 512),
			"input_preview":  protocol.MaskText(ev.ToolInput, protocol.MaxToolEventFieldBytes),
			"output_preview": protocol.MaskText(ev.ToolOutput, protocol.MaxToolEventFieldBytes),
			"status":         status,
			"duration_ms":    ev.DurationMS,
		})
	case "activity":
		payload := map[string]any{
			"id":   ev.ToolCallID,
			"kind": ev.ToolKind,
			"text": protocol.MaskText(ev.Text, protocol.MaxToolEventFieldBytes),
		}
		if ev.ErrorClass != "" {
			payload["error_class"], payload["resets_at"], payload["text"] = ev.ErrorClass, ev.ResetsAt, protocol.ScrubReport(ev.Text)
		}
		d.record(ctx, ev.SessionID, protocol.EventActivityNote, payload)
	case "message":
		if len(ev.Text) > domain.MaxSpokenBytes {
			ev.Text = strings.ToValidUTF8(ev.Text[:domain.MaxSpokenBytes], "") + say.T("\n\n……（后面太长，没有再存）")
			ev.LastAnswer = 0
		}
		said := map[string]any{"text": ev.Text, "last_answer": ev.LastAnswer, "turn": ev.Turn}
		if ev.GoesOn {
			said["goes_on"], said["unfinished"] = true, ev.Unfinished
		}
		d.record(ctx, ev.SessionID, protocol.EventAssistantMessage, said)
	case "approval":
		if d.approveInspection(ctx, ev) {
			return
		}
		d.watchdog.SetStatus(ev.SessionID, domain.SessionWaitingApproval)
		d.record(ctx, ev.SessionID, protocol.EventApprovalRequested, map[string]any{
			"approval_id": ev.ApprovalID,
			"kind":        ev.ApprovalKind,
			"payload":     protocol.MaskApproval(ev.ApprovalBody),
		})
	case "usage":
		cost, reported := protocol.UsageCost(ev.CostUSD, ev.CostReported)
		d.record(ctx, ev.SessionID, protocol.EventUsageReported, map[string]any{
			"model":          ev.Model,
			"input_tokens":   ev.InputTokens,
			"cached_tokens":  ev.CachedTokens,
			"cache_write":    ev.CacheWrite,
			"output_tokens":  ev.OutputTokens,
			"cost_usd":       cost,
			"cost_reported":  reported,
			"context_tokens": ev.ContextTokens,
			"context_window": ev.ContextWindow,
			"prefix_reused":  ev.PrefixReused,
		})
	case "quota":
		d.record(ctx, ev.SessionID, protocol.EventQuotaReported, map[string]any{"windows": ev.Quota})
	case "compacted":
		d.told.forget(ev.SessionID)
		d.record(ctx, ev.SessionID, protocol.EventContextCompacted, map[string]any{"compaction": ev.Compaction})
	case "completed":
		d.watchdog.Untrack(ev.SessionID)
		d.record(ctx, ev.SessionID, protocol.EventSessionCompleted, d.endPayload(ctx, ev.SessionID, over))
	case "error":
		if ev.ErrorClass.Limited() {
			d.watchdog.SetStatus(ev.SessionID, domain.SessionPausedQuota)
		} else {
			d.watchdog.Untrack(ev.SessionID)
		}
		over["error_class"], over["message"], over["cut"] = ev.ErrorClass, protocol.ScrubReport(ev.ErrorMessage), ev.Cut
		if ev.ResetsAt != 0 {
			over["resets_at"], over["resets_for"] = ev.ResetsAt, ev.ResetsFor
		}
		d.record(ctx, ev.SessionID, protocol.EventSessionError, d.endPayload(ctx, ev.SessionID, over))
	}
}

func (d *Daemon) observed(sid domain.SessionID) *observation {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.access[sid].change
}

// recordAndSend is for what the device itself has to tell of a conversation. It takes its
// turn behind what the executor has told, and is on record when this returns.
func (d *Daemon) recordAndSend(ctx context.Context, sessionID domain.SessionID, eventType string, payload any) {
	d.pump.wait(sessionID, func() { d.record(ctx, sessionID, eventType, payload) })
}

func (d *Daemon) record(ctx context.Context, sessionID domain.SessionID, eventType string, payload any) {
	d.eventMu.Lock()
	defer d.eventMu.Unlock()
	d.mu.Lock()
	id := d.activeCommands[sessionID]
	canResume, free := d.access[sessionID].checkpoint, d.access[sessionID].free
	stopped, marks := false, d.access[sessionID].marks
	over := eventType == protocol.EventSessionCompleted || eventType == protocol.EventSessionError
	if over && (d.closed || ctx.Err() != nil) {
		// This program is ending, and its executors with it. That is no end of the
		// turn: it goes on once the device is back.
		d.mu.Unlock()
		return
	}
	if over {
		if a, ok := d.access[sessionID]; ok {
			stopped = a.stopped
			a.end()
			delete(d.access, sessionID)
		}
		delete(d.activeCommands, sessionID)
	}
	d.mu.Unlock()
	if over {
		d.leaves(ctx, sessionID)
	}
	if id != "" {
		if data, ok := payload.(map[string]any); ok {
			data["command_id"] = id
			if eventType == protocol.EventSessionStarted && canResume {
				data["checkpoint_ready"] = true
				if free {
					data["unrestricted"] = true
				}
			}
			if strings.HasPrefix(id, "mbx_") {
				data["mission_item_id"] = id
			}
			if stopped {
				data["stopped"] = true
			}
			if over && marks.over != nil {
				marks.mark(protocol.TurnGitAfter)
				data["took"] = marks.took()
			}
		}
	}
	b, _ := json.Marshal(payload)
	// What was said before this program was told to end is kept all the same.
	seq, err := d.journal.AppendOutboundEvent(context.WithoutCancel(ctx), string(sessionID), eventType, string(b))
	if err != nil {
		Log.Printf("%q lost %s of %s, its journal took no more: %v", d.cfg.NodeName, eventType, sessionID, err)
		return
	}
	d.mu.Lock()
	c, registered := d.conn, d.nodeID != ""
	d.mu.Unlock()
	if c != nil && registered {
		if err := d.sendEventFrame(ctx, c, seq, sessionID, eventType, b); err != nil {
			_ = c.CloseNow()
		}
	}
}

func (d *Daemon) sendEventFrame(ctx context.Context, c *websocket.Conn, seq int64, sid domain.SessionID, evType string, payload json.RawMessage) error {
	p, _ := json.Marshal(protocol.NodeEventParams{
		Seq:       seq,
		SessionID: sid,
		EventType: evType,
		Payload:   payload,
	})
	return d.writeWire(ctx, c, protocol.WireMessage{
		Method: protocol.MethodNodeEvent,
		Params: p,
	})
}

func (d *Daemon) forwardMCP(ctx context.Context, req protocol.MCPProxyRequest) protocol.MCPProxyResponse {
	d.mu.Lock()
	_, active := d.access[req.SessionID]
	d.mu.Unlock()
	if !active || ctx.Err() != nil {
		return protocol.MCPProxyResponse{Reason: "inactive node session"}
	}
	return d.askHub(ctx, req)
}

func (d *Daemon) askHub(ctx context.Context, req protocol.MCPProxyRequest) protocol.MCPProxyResponse {
	d.mu.Lock()
	c := d.conn
	if c == nil {
		d.mu.Unlock()
		return protocol.MCPProxyResponse{Allowed: false, Reason: "node disconnected from Hub"}
	}
	id := domain.NewID("mcp")
	ch := make(chan protocol.MCPProxyResponse, 1)
	d.pendingMCP[id] = ch
	d.mu.Unlock()

	p, _ := json.Marshal(req)
	if err := d.writeWire(ctx, c, protocol.WireMessage{
		ID:     id,
		Method: protocol.MethodNodeMCPProxy,
		Params: p,
	}); err != nil {
		d.mu.Lock()
		delete(d.pendingMCP, id)
		d.mu.Unlock()
		return protocol.MCPProxyResponse{Allowed: false, Reason: err.Error()}
	}

	select {
	case resp := <-ch:
		return resp
	case <-time.After(connector.ProxyTimeout):
		d.mu.Lock()
		delete(d.pendingMCP, id)
		d.mu.Unlock()
		return protocol.MCPProxyResponse{Allowed: false, Reason: "MCP proxy timeout"}
	case <-ctx.Done():
		d.mu.Lock()
		delete(d.pendingMCP, id)
		d.mu.Unlock()
		return protocol.MCPProxyResponse{Allowed: false, Reason: ctx.Err().Error()}
	}
}

func (d *Daemon) snapshotActiveSessions() []domain.SessionID {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.access) == 0 {
		return nil
	}
	out := make([]domain.SessionID, 0, len(d.access))
	for sid := range d.access {
		out = append(out, sid)
	}
	return out
}

func (d *Daemon) adapterForSession(sid domain.SessionID) protocol.HarnessAdapter {
	d.mu.Lock()
	hk := d.access[sid].harness
	ad := d.cfg.Adapters[hk]
	d.mu.Unlock()
	return ad
}

func hubHTTPBaseFromWS(rawWS string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawWS))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid HubWSURL %q", rawWS)
	}
	switch u.Scheme {
	case "wss":
		u.Scheme = "https"
	case "ws":
		u.Scheme = "http"
	case "http", "https":
	default:
		return "", fmt.Errorf("unsupported HubWSURL scheme %q", u.Scheme)
	}
	return u.Scheme + "://" + u.Host, nil
}

func sanitizeAttachmentSegment(name, fallback string) string {
	base := filepath.Base(strings.TrimSpace(name))
	base = strings.ReplaceAll(base, "..", "")
	base = strings.ReplaceAll(base, "/", "_")
	base = strings.ReplaceAll(base, "\\", "_")
	base = strings.ReplaceAll(base, "\n", "")
	base = strings.ReplaceAll(base, "\r", "")
	if base == "" || base == "." {
		return fallback
	}
	return base
}

func appendUniquePath(paths []string, p string) []string {
	cp := filepath.Clean(p)
	for _, existing := range paths {
		if filepath.Clean(existing) == cp {
			return paths
		}
	}
	return append(paths, cp)
}

const maxStagedAttachmentBytes = 64 << 20 // 64 MiB

func stageAttachments(
	ctx context.Context,
	hubWSURL, nodeDir, nodeID, nodeName, bearerToken string,
	sessionID domain.SessionID,
	refs []protocol.AttachmentRef,
) ([]protocol.StagedAttachment, string, error) {
	if len(refs) == 0 {
		return nil, "", nil
	}
	baseHTTP, err := hubHTTPBaseFromWS(hubWSURL)
	if err != nil {
		return nil, "", err
	}
	safeSess := sanitizeAttachmentSegment(string(sessionID), "session")
	stageDir := filepath.Join(nodeDir, "tmp", "assets", safeSess)
	if absDir, aErr := filepath.Abs(stageDir); aErr == nil {
		stageDir = absDir
	}
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		return nil, "", err
	}
	client := &http.Client{Timeout: 30 * time.Second}
	out := make([]protocol.StagedAttachment, 0, len(refs))
	for _, ref := range refs {
		if ref.ID == "" || strings.Contains(ref.ID, "/") || strings.Contains(ref.ID, "\\") || strings.Contains(ref.ID, "..") {
			return nil, stageDir, fmt.Errorf("invalid attachment id %q", ref.ID)
		}
		assetURL := baseHTTP + "/api/v1/assets/" + url.PathEscape(ref.ID)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, assetURL, nil)
		if err != nil {
			return nil, stageDir, err
		}
		if bearerToken != "" {
			req.Header.Set("Authorization", "Bearer "+bearerToken)
		}
		if nodeID != "" {
			req.Header.Set("X-Alex-Node-ID", nodeID)
		}
		if nodeName != "" {
			req.Header.Set("X-Alex-Node-Name", nodeName)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, stageDir, err
		}
		if resp.StatusCode >= 300 {
			_ = resp.Body.Close()
			return nil, stageDir, fmt.Errorf("download asset %s returned HTTP %d", ref.ID, resp.StatusCode)
		}

		safeName := sanitizeAttachmentSegment(ref.Name, ref.ID)
		own := filepath.Join(stageDir, ref.ID) // many files are called image.png
		if err := os.MkdirAll(own, 0o700); err != nil {
			_ = resp.Body.Close()
			return nil, stageDir, err
		}
		destPath := filepath.Join(own, safeName)
		if !protocol.IsWithinScopeRoots(destPath, []string{stageDir}) {
			_ = resp.Body.Close()
			return nil, stageDir, fmt.Errorf("attachment path escapes stage dir")
		}
		tmp, err := os.CreateTemp(stageDir, ".alex-att-*")
		if err != nil {
			_ = resp.Body.Close()
			return nil, stageDir, err
		}
		tmpPath := tmp.Name()
		written, copyErr := io.Copy(tmp, io.LimitReader(resp.Body, maxStagedAttachmentBytes+1))
		_ = resp.Body.Close()
		if copyErr != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return nil, stageDir, copyErr
		}
		if written > maxStagedAttachmentBytes {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return nil, stageDir, fmt.Errorf("attachment %s exceeds %d bytes", ref.ID, maxStagedAttachmentBytes)
		}
		if err := tmp.Chmod(0o600); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return nil, stageDir, err
		}
		if err := tmp.Close(); err != nil {
			_ = os.Remove(tmpPath)
			return nil, stageDir, err
		}
		if err := os.Rename(tmpPath, destPath); err != nil {
			_ = os.Remove(tmpPath)
			return nil, stageDir, err
		}
		ct := ref.ContentType
		if ct == "" {
			ct = resp.Header.Get("Content-Type")
		}
		out = append(out, protocol.StagedAttachment{
			ID:          ref.ID,
			Name:        safeName,
			ContentType: ct,
			SizeBytes:   written,
			LocalPath:   destPath,
		})
	}
	return out, stageDir, nil
}

func (d *Daemon) writeWire(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) error {
	if msg.JSONRPC == "" {
		msg.JSONRPC = "2.0"
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	// A context that ends during a write makes the library close the connection.
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return c.Write(wctx, websocket.MessageText, b)
}
