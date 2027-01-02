package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/sync/singleflight"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/version"
)

type nodeConn struct {
	meter           *socketMeter
	sample          *protocol.ResourceSample
	sampled         time.Time
	built           string
	replayThrough   int64 // read loop only, as are the next two
	stuck           stuck
	outdated        bool // reportedActive is from before the trouble; the next report brings a new one
	reportedActive  []domain.SessionID
	registered      bool
	load            float64 // of its processors, see protocol.NodeHeartbeatParams
	managedVersion  int
	managedCodex    bool
	fullAccess      map[domain.HarnessKind]bool // reported by this connection, never restored from a previous one
	projectDirs     bool
	makesDirs       bool
	committedCopies bool
	workdirProbe    bool // protected by NodeHub.mu
	turnRights      bool
	outsiders       bool
	forks           bool
	oneTool         bool
	ways            map[string]string // see reported
	desk            bool
	wraps           bool
	steerFiles      bool
	version         string
	commit          string
	updateStream    bool
	updatePlatform  string
	programPlatform string
	interrupts      bool // it can be upgraded while turns run, see protocol.DeviceUpdate.Interrupt
	inHub           bool
	restarts        bool      // see protocol.MethodRestart
	service         string    // see protocol.ServiceNone
	started         time.Time // when its program was, by its own clock
	transferring    bool
	tells           bool                // it reports activities. Of any other only what the Hub itself asked for is known
	activities      []protocol.Activity // all that it is at, its turns too
	telling         bool                // the pages are about to hear of a change
	nodeID          domain.NodeID
	key             string // hash of the credentials it was let in with
	conn            *websocket.Conn
	from            netip.Addr // see farAddress
	since           time.Time  // by the Hub's clock
	wmu             sync.Mutex
}

func (nc *nodeConn) send(ctx context.Context, msg protocol.WireMessage) error {
	nc.wmu.Lock()
	defer nc.wmu.Unlock()
	return nc.sendLocked(ctx, msg)
}

func (nc *nodeConn) sendLocked(ctx context.Context, msg protocol.WireMessage) error {
	if msg.JSONRPC == "" {
		msg.JSONRPC = "2.0"
	}
	msg.Language = say.Language()
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	// A context cancelled during a write makes the library close the connection.
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTime(len(b)))
	defer cancel()
	return nc.conn.Write(wctx, websocket.MessageText, b)
}

// writeTime is how long a frame may take to leave: 10 seconds, and on a slow link one
// more for every 8 KiB of it.
func writeTime(size int) time.Duration {
	return min(10*time.Second+time.Duration(size>>13)*time.Second, 90*time.Second)
}

type EventHandler func(ctx context.Context, ev protocol.NodeEventParams) error

type rpcReply struct {
	result json.RawMessage
	err    *protocol.WireError
}

type rpcWaiter struct {
	nodeID domain.NodeID
	ch     chan rpcReply
	work   *protocol.Activity // for a device that does not tell
}

// NodeHub manages authenticated WSS connections from registered Nodes,
// node selection by capability/labels, and lossless event ACK tracking.
type NodeHub struct {
	availabilityMu sync.RWMutex
	store          *store.Store
	slots          *SlotManager
	gateway        *MCPGateway
	onEvent        EventHandler
	onNodeChange   func(ctx context.Context, nodeID domain.NodeID, online bool)
	onReconcile    func(ctx context.Context, nodeID domain.NodeID, activeIDs []domain.SessionID)
	onAnswer       func(ctx context.Context, conn *nodeConn, id string, refused *protocol.WireError) // to a request nobody waits on

	onBack     func(was domain.Node, before store.NodeSince, p protocol.NodeRegisterParams) // on a new socket
	onLeftOut  func(ctx context.Context, ev protocol.NodeEventParams)
	onStranger func(nodeID domain.NodeID)
	onWays     func(nodeID domain.NodeID) // it can be reached in other ways than before
	onDoing    func(nodeID domain.NodeID) // it is at something else than before, apart from its turns
	silence    time.Duration
	patience   time.Duration // how long it may take a device to look through a checkout, while everything else waits
	clock      func() time.Time
	retry      time.Duration // first pause before a record that could not be stored is asked for again
	noticeFor  time.Duration // how long the page says that a stranger came

	mu          sync.RWMutex
	conns       map[domain.NodeID]*nodeConn
	signing     map[domain.NodeID]*nodeConn // replacement protected, not yet usable
	refused     map[domain.NodeID]int       // the protocol each device spoke when it was turned away
	strangers   map[domain.NodeID]time.Time // when somebody last came without the credentials
	pendingRPC  map[string]rpcWaiter
	looks       singleflight.Group
	dirs        sync.Map // what a device last said of a directory: WorkdirLockKey -> protocol.WorkdirInfo
	terminals   *terminals
	relay       *switchboard
	transitions sync.Map // domain.NodeID -> *sync.Mutex, for registered devices
}

func (nh *NodeHub) SetOnNodeChange(fn func(ctx context.Context, nodeID domain.NodeID, online bool)) {
	nh.mu.Lock()
	nh.onNodeChange = fn
	nh.mu.Unlock()
}

func (nh *NodeHub) SetOnReconcile(fn func(ctx context.Context, nodeID domain.NodeID, activeIDs []domain.SessionID)) {
	nh.mu.Lock()
	nh.onReconcile = fn
	nh.mu.Unlock()
}

func (nh *NodeHub) notifyReconcile(ctx context.Context, nodeID domain.NodeID, activeIDs []domain.SessionID) {
	nh.mu.RLock()
	fn := nh.onReconcile
	nh.mu.RUnlock()
	if fn != nil {
		fn(ctx, nodeID, activeIDs)
	}
}

func (nh *NodeHub) notifyNodeChange(ctx context.Context, nodeID domain.NodeID, online bool) {
	nh.mu.RLock()
	fn := nh.onNodeChange
	nh.mu.RUnlock()
	if fn != nil {
		fn(ctx, nodeID, online)
	}
}

func NewNodeHub(st *store.Store, gw *MCPGateway, slots *SlotManager, onEvent EventHandler) *NodeHub {
	nh := &NodeHub{
		store:      st,
		slots:      slots,
		gateway:    gw,
		onEvent:    onEvent,
		silence:    deviceSilence,
		clock:      time.Now,
		patience:   10 * time.Second,
		retry:      time.Second,
		conns:      make(map[domain.NodeID]*nodeConn),
		signing:    make(map[domain.NodeID]*nodeConn),
		refused:    make(map[domain.NodeID]int),
		strangers:  make(map[domain.NodeID]time.Time),
		noticeFor:  10 * time.Minute,
		terminals:  newTerminals(),
		relay:      newSwitchboard(),
		pendingRPC: make(map[string]rpcWaiter),
	}
	slots.away = func(id domain.NodeID) bool { return !nh.IsOnline(id) }
	if gw != nil {
		gw.SetNodeFS(nh)
	}
	return nh
}

// A replacement can register before the previous socket has persisted
// its disconnect. The new active set must see the old recovery records.
// Serialise changes per device without holding mu across callbacks or I/O.
func (nh *NodeHub) transition(id domain.NodeID) func() {
	value, _ := nh.transitions.LoadOrStore(id, new(sync.Mutex))
	lock := value.(*sync.Mutex)
	lock.Lock()
	return lock.Unlock
}

func (nh *NodeHub) ServeWS(w http.ResponseWriter, r *http.Request) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	tok := strings.TrimPrefix(auth, "Bearer ")
	nodeIDHdr := strings.TrimSpace(r.Header.Get("X-Alex-Node-ID"))
	nodeName := strings.TrimSpace(r.Header.Get("X-Alex-Node-Name"))
	if tok == "" || auth == tok || (nodeIDHdr == "" && nodeName == "") {
		http.Error(w, "missing node bearer token or identifier", http.StatusUnauthorized)
		return
	}
	var (
		node domain.Node
		err  error
	)
	if nodeIDHdr != "" {
		node, err = nh.store.GetNode(r.Context(), domain.NodeID(nodeIDHdr))
	}
	if (err != nil || nodeIDHdr == "") && nodeName != "" {
		node, err = nh.store.GetNodeByName(r.Context(), nodeName)
	}
	if err != nil || store.HashToken(tok) != node.AuthTokenHash {
		if err == nil {
			nh.stranger(node.ID)
		}
		http.Error(w, "invalid node credentials", http.StatusUnauthorized)
		return
	}

	meter := &socketMeter{ResponseWriter: w}
	c, err := websocket.Accept(meter, r, &websocket.AcceptOptions{
		InsecureSkipVerify: false,
		// Halves what a new program takes on the way. A device that does not ask for it gets none.
		CompressionMode: websocket.CompressionNoContextTakeover,
	})
	if err != nil {
		return
	}
	c.SetReadLimit(protocol.MaxWSFrameBytes)
	nc := &nodeConn{meter: meter, nodeID: node.ID, key: node.AuthTokenHash, conn: c, from: farAddress(r)}
	defer func(offCtx context.Context) {
		unlock := nh.transition(node.ID)
		detached := nh.detachConn(node.ID, nc)
		if detached {
			_ = nh.store.SetNodeStatus(offCtx, node.ID, domain.NodeOffline)
			nh.notifyNodeChange(offCtx, node.ID, false)
		}
		unlock()
		_ = c.Close(websocket.StatusNormalClosure, "closed")
	}(context.WithoutCancel(r.Context()))

	for {
		silent, cancel := context.WithTimeout(r.Context(), nh.silence)
		_, data, err := c.Read(silent)
		cancel()
		if err != nil {
			cs := websocket.CloseStatus(err)
			if cs != websocket.StatusNormalClosure && cs != websocket.StatusGoingAway && r.Context().Err() == nil {
				deviceLog.Printf("node %q ws closed: %v", node.ID, err)
			}
			return
		}
		var msg protocol.WireMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		nh.handleMessage(r.Context(), nc, node.ID, msg)
	}
}

// Publish only the socket whose catalog was committed. Reserve its first
// write for the registration reply so an immediate dispatch cannot overtake it.
// A second registration on the same socket refreshes the existing connection.
func (nh *NodeHub) finishRegistration(ctx context.Context, nc *nodeConn, p protocol.NodeRegisterParams, reply protocol.WireMessage) bool {
	nodeID := nc.nodeID
	since := nh.clock()
	nc.wmu.Lock()
	defer nc.wmu.Unlock()
	nh.mu.Lock()
	if nh.signing[nodeID] != nc && nh.conns[nodeID] != nc {
		nh.mu.Unlock()
		return false
	}
	delete(nh.signing, nodeID)
	nc.managedVersion = p.ManagedVersion
	nc.managedCodex = p.ManagedCodex
	nc.workdirProbe = p.WorkdirProbe
	nc.committedCopies = p.CommittedCopies
	nc.turnRights = p.TurnRights
	nc.noteFullAccess(p.Harnesses)
	nc.projectDirs = p.ProjectDirs
	nc.makesDirs = p.MakesDirs
	nc.outsiders = p.Outsiders
	nc.forks = p.Forks
	nc.oneTool = p.OneTool
	nc.ways = reported(p)
	nh.terminals.registered(nodeID, p.Terminals, p.LostTerminals)
	nc.desk = p.Desk
	nc.wraps, nc.steerFiles = p.Wraps, p.SteerFiles
	nc.version = p.Version
	nc.commit, nc.updatePlatform, nc.updateStream = p.Commit, p.UpdatePlatform, p.UpdateStream
	nc.inHub, nc.programPlatform, nc.interrupts = p.InHub, p.ProgramPlatform, p.UpdateInterrupts
	nc.restarts, nc.service, nc.started = p.Restarts, p.Service, p.StartedAt
	nc.sample, nc.sampled, nc.built = p.Sample, since, p.BuildDate
	nc.registered = true
	nc.reportedActive = p.ActiveSessionIDs
	nc.tells, nc.activities = p.TellsActivity, p.Activities
	delete(nh.refused, nodeID)
	delete(nh.strangers, nodeID)
	nc.since = since
	nh.conns[nodeID] = nc
	nh.mu.Unlock()
	if nc.sendLocked(ctx, reply) != nil {
		return false
	}
	// The new capacity is in place and this socket has acknowledged its
	// registration. Reconciliation starts the queued turns in order.
	nh.slots.registered(nodeID, nc)
	return true
}

// since tells for how long a device has been there without a break.
func (nh *NodeHub) since(nodeID domain.NodeID) (time.Time, bool) {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	nc, ok := nh.conns[nodeID]
	if !ok {
		return time.Time{}, false
	}
	return nc.since, true
}

func (nh *NodeHub) detachConn(nodeID domain.NodeID, nc *nodeConn) bool {
	nh.mu.Lock()
	defer nh.mu.Unlock()
	if nh.signing[nodeID] == nc {
		delete(nh.signing, nodeID)
	}
	if cur, ok := nh.conns[nodeID]; ok && cur == nc {
		delete(nh.conns, nodeID)
		nh.relay.away(nodeID)
		for id, w := range nh.pendingRPC {
			if w.nodeID == nodeID {
				close(w.ch)
				delete(nh.pendingRPC, id)
			}
		}
		return true
	}
	return false
}

// conn is the live connection of a device, or nil while it is away.
func (nh *NodeHub) conn(nodeID domain.NodeID) *nodeConn {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	return nh.conns[nodeID]
}

// describe adds what a device said of its program on this connection.
func (nh *NodeHub) describe(n *domain.Node) {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	if c := nh.conns[n.ID]; c != nil {
		n.InHub, n.Restarts, n.Service, n.Ways = c.inHub, c.restarts, c.service, maps.Clone(c.ways)
		n.Doing, n.Partial = worksOf(nh.at(c)), c.registered && !c.tells
	}
}

// forks tells whether a device can begin a session as a fork of another. An older
// one would begin it with nothing, and not say so.
func (nh *NodeHub) forks(id domain.NodeID) bool {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	c := nh.conns[id]
	return c != nil && c.forks
}

func (nh *NodeHub) IsOnline(nodeID domain.NodeID) bool {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	_, ok := nh.conns[nodeID]
	return ok
}

// A device waiting for the catalog transaction cannot take work yet, but
// removing or replacing it still has to account for the live connection.
func (nh *NodeHub) hasConnection(nodeID domain.NodeID) bool {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	return nh.conns[nodeID] != nil || nh.signing[nodeID] != nil
}

// connected lists the devices that can be asked something now.
func (nh *NodeHub) connected() []domain.NodeID {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	return slices.Collect(maps.Keys(nh.conns))
}

// DisconnectNode closes any live WebSocket connection for nodeID and marks it offline.
func (nh *NodeHub) DisconnectNode(nodeID domain.NodeID) bool {
	nh.mu.Lock()
	nc, ok := nh.conns[nodeID]
	if !ok {
		nc, ok = nh.signing[nodeID]
		delete(nh.signing, nodeID)
	} else {
		delete(nh.conns, nodeID)
		nh.relay.away(nodeID)
		for id, w := range nh.pendingRPC {
			if w.nodeID == nodeID {
				close(w.ch)
				delete(nh.pendingRPC, id)
			}
		}
	}
	nh.mu.Unlock()
	if !ok {
		return false
	}
	_ = nc.conn.Close(websocket.StatusPolicyViolation, "node removed")
	return true
}

func (nh *NodeHub) handleMessage(ctx context.Context, nc *nodeConn, nodeID domain.NodeID, msg protocol.WireMessage) {
	if msg.Method == "" && msg.ID != "" {
		nh.mu.Lock()
		w, ok := nh.pendingRPC[msg.ID]
		ok = ok && w.nodeID == nodeID && nh.conns[nodeID] == nc
		if ok {
			delete(nh.pendingRPC, msg.ID)
		}
		nh.mu.Unlock()
		if ok {
			w.ch <- rpcReply{result: msg.Result, err: msg.Error}
			close(w.ch)
		} else if nh.onAnswer != nil {
			nh.onAnswer(ctx, nc, msg.ID, msg.Error)
		}
		return
	}
	if !nc.registered && msg.Method != protocol.MethodNodeRegister {
		return
	}
	switch msg.Method {
	case protocol.MethodNodeRegister:
		var p protocol.NodeRegisterParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			_ = nc.send(ctx, protocol.WireMessage{
				ID:    msg.ID,
				Error: &protocol.WireError{Code: -32602, Message: "invalid node.register params: " + err.Error()},
			})
			_ = nc.conn.Close(websocket.StatusPolicyViolation, "invalid register params")
			return
		}
		unlock := nh.transition(nodeID)
		defer unlock()
		// The device may have been removed or paired anew since this connection was let in.
		if n, err := nh.store.GetNode(ctx, nodeID); err != nil || n.AuthTokenHash != nc.key {
			_ = nc.conn.CloseNow()
			return
		}
		if p.ProtocolVersion != version.ProtocolVersion {
			nh.refuse(ctx, nodeID, p)
			_ = nc.send(ctx, protocol.WireMessage{
				ID: msg.ID,
				Error: &protocol.WireError{
					Code: -32602,
					Message: fmt.Sprintf(
						"protocol_version mismatch: node=%d hub=%d; upgrade alex so both Hub and Node run protocol_version=%d",
						p.ProtocolVersion, version.ProtocolVersion, version.ProtocolVersion,
					),
				},
			})
			_ = nc.conn.Close(websocket.StatusPolicyViolation, "protocol_version mismatch")
			return
		}
		// A computer that lost power can be back long before its old connection
		// times out. End that one first, so that work it no longer runs is settled.
		if old := nh.conn(nodeID); old != nil && old != nc && nh.detachConn(nodeID, old) {
			_ = old.conn.CloseNow()
			nh.notifyNodeChange(ctx, nodeID, false)
		}
		if !nc.registered {
			nh.mu.Lock()
			nh.signing[nodeID] = nc
			nh.mu.Unlock()
		}
		cur, err := nh.store.GetNode(ctx, nodeID)
		if err == nil && cur.AuthTokenHash == nc.key {
			// The device numbers its records. One that has fewer of them than were
			// confirmed lost the last ones or its files, and so does a restored Hub's
			// own. Its next record is new although the number was used before. What it
			// still has is not asked for again. One written after the loss and before it
			// came here is passed over, and its turn is settled below as one that broke off.
			if p.LastNodeEventSeq < cur.LastHubEventSeq && nh.store.SetNodeAckSeq(ctx, nodeID, p.LastNodeEventSeq) == nil {
				cur.LastHubEventSeq = p.LastNodeEventSeq
			}
			if cur.Labels == nil {
				cur.Labels = make(map[string]string, len(p.Labels)+len(p.Detected))
			}
			before, unread := nh.store.GetNodeDetected(ctx, nodeID)
			detected := maps.Clone(before)
			if unread == nil && len(p.Detected) > 0 { // an older device does not look
				detected = putDetected(cur.Labels, before, p.Detected)
			}
			if len(p.Labels) > 0 {
				last, _ := nh.store.GetNodeSince(ctx, nodeID)
				for k, v := range p.Labels {
					if k == "os" || k == "arch" || k == "host" {
						cur.Labels[k] = v
						continue
					}
					// One that it gave before and that is gone was taken away by the owner.
					if _, exists := cur.Labels[k]; !exists && (k == "local" || last.Labels[k] != v) {
						cur.Labels[k] = v
					}
				}
			}
			for i := range p.Harnesses {
				p.Harnesses[i].NodeID = nodeID
			}
			cur.Harnesses = p.Harnesses
			cur.Status = domain.NodeOnline
			was := cur
			since, unknown := nh.store.GetNodeSince(ctx, nodeID)
			cur.LastSeenAt = time.Now().UTC()
			if err = nh.store.UpdateNode(ctx, cur); err == nil {
				if !nc.registered && unknown == nil && nh.onBack != nil {
					nh.onBack(was, since, p)
				}
				if !maps.Equal(before, detected) {
					_ = nh.store.SetNodeDetected(ctx, nodeID, detected)
				}
				_ = nh.store.SetNodeProgram(ctx, nodeID, p.Version, p.Commit)
				_ = nh.store.SetNodeSince(ctx, nodeID, store.NodeSince{Program: p.StartedAt, Computer: p.BootedAt, Resources: p.Resources, Labels: p.Labels})
				// Set the limit before publishing the socket: the first dispatch
				// must already see this device's own capacity.
				nh.slots.setResources(nodeID, p.Resources)
			}
		}
		if err != nil || cur.AuthTokenHash != nc.key { // lost or failed registration
			_ = nc.conn.CloseNow()
			return
		}
		hubID, _ := nh.store.GetSystemState(ctx, "hub_instance_id")
		resBytes, _ := json.Marshal(protocol.NodeRegisterResult{
			NodeID:          nodeID,
			HubInstanceID:   hubID,
			ProtocolVersion: version.ProtocolVersion,
			LastHubAckedSeq: cur.LastHubEventSeq,
		})
		if !nh.finishRegistration(ctx, nc, p, protocol.WireMessage{ID: msg.ID, Result: resBytes}) {
			_ = nc.conn.CloseNow()
			return
		}
		nh.notifyNodeChange(ctx, nodeID, true)
		if p.LastNodeEventSeq > cur.LastHubEventSeq {
			nc.replayThrough = p.LastNodeEventSeq
		} else {
			nh.notifyReconcile(ctx, nodeID, p.ActiveSessionIDs)
		}

	case protocol.MethodNodeHeartbeat:
		var hp protocol.NodeHeartbeatParams
		if json.Unmarshal(msg.Params, &hp) != nil {
			return
		}
		sampled := nh.clock()
		nh.mu.Lock()
		nc.reportedActive, nc.load = hp.ActiveSessionIDs, hp.Load
		nc.sample, nc.sampled = hp.Resources, sampled
		changed := nc.isAt(hp.Activities)
		nh.mu.Unlock()
		if changed {
			nh.tellDoing(nc)
		}
		_ = nh.store.SetNodeStatus(ctx, nodeID, domain.NodeOnline)
		if nc.replayThrough == 0 {
			nh.notifyReconcile(ctx, nodeID, hp.ActiveSessionIDs)
		}
		if msg.ID != "" {
			_ = nc.send(ctx, protocol.WireMessage{ID: msg.ID, Result: json.RawMessage(`{"ok":true}`)})
		}

	case protocol.MethodNodeActivity:
		var p protocol.NodeActivity
		if json.Unmarshal(msg.Params, &p) != nil {
			return
		}
		nh.mu.Lock()
		changed := nc.isAt(p.Activities)
		nh.mu.Unlock()
		if changed {
			nh.tellDoing(nc)
		}

	case protocol.MethodNodeHarnesses:
		var p protocol.RefreshCatalogResult
		if json.Unmarshal(msg.Params, &p) == nil {
			_ = nh.catalogFrom(ctx, nodeID, nc, p.Harnesses)
		}

	case protocol.MethodNodeEvent:
		var ev protocol.NodeEventParams
		if err := json.Unmarshal(msg.Params, &ev); err != nil {
			return
		}
		ev.NodeID = nodeID
		nh.take(ctx, nc, ev)

	case protocol.MethodTerminalFrame:
		nh.terminalWrote(nodeID, msg.Params)

	case protocol.MethodBrowserFrame:
		browserWrote(nh.relay, nodeID, msg.Params)

	case protocol.MethodDesktopFrame:
		nh.desktopWrote(nodeID, msg.Params)

	case protocol.MethodNodeMCPProxy:
		var req protocol.MCPProxyRequest
		if err := json.Unmarshal(msg.Params, &req); err != nil {
			return
		}
		req.NodeID = nodeID
		// Dispatch off the WS read loop so nested Hub->Node RPCs (e.g. hub.fs_read / hub.fs_write)
		// can receive their replies on this same WebSocket connection without deadlocking.
		go func(req protocol.MCPProxyRequest, replyID string) {
			resp := nh.gateway.Handle(ctx, req)
			respBytes, _ := json.Marshal(resp)
			_ = nc.send(ctx, protocol.WireMessage{ID: replyID, Result: respBytes})
		}(req, msg.ID)
	}
}

// byLoad lists the devices with what each has running or waiting to run.
func (nh *NodeHub) byLoad(ctx context.Context) ([]domain.Node, error) {
	nodes, err := nh.store.ListNodes(ctx)
	given, e := nh.store.LastGiven(ctx)
	err = cmp.Or(err, e)
	nh.mu.RLock()
	for i := range nodes {
		nodes[i].LastGiven = given[nodes[i].ID]
		if c := nh.conns[nodes[i].ID]; c != nil {
			nodes[i].Load = c.load
		}
	}
	nh.mu.RUnlock()
	for i := range nodes {
		s := nh.slots.Status(nodes[i].ID)
		nodes[i].ActiveSlots, nodes[i].SlotCap = s.Active+s.Queued, s.SlotCap
		nodes[i].GivesWay = nh.slots.givesWay(nodes[i].ID)
	}
	return nodes, err
}

// SelectNode chooses an online node matching optional preferredNodeID, harness capability, and labels.
func (nh *NodeHub) SelectNode(ctx context.Context, preferred domain.NodeID, harness domain.HarnessKind, reqLabels map[string]string, among spots) (domain.Node, error) {
	nodes, err := nh.byLoad(ctx)
	if err != nil {
		return domain.Node{}, err
	}
	if harness != "" {
		a, err := nh.availability(ctx)
		if err != nil {
			return domain.Node{}, err
		}
		if a.removed(harness) {
			_, err = a.model(domain.Node{}, harness, "")
			return domain.Node{}, err
		}
	}
	return SelectNodeForTask(nodes, nh.IsOnline, SelectionRequest{PreferredNode: preferred, Harness: harness, Labels: reqLabels, Among: among})
}

func (nh *NodeHub) managedVersion(id domain.NodeID) int {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	c := nh.conns[id]
	if c == nil || !c.registered || !c.managedCodex {
		return 0
	}
	return c.managedVersion
}

// oneTool tells whether a device can hold a turn to a single tool. An older one
// would run it with everything.
func (nh *NodeHub) oneTool(id domain.NodeID) bool {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	c := nh.conns[id]
	return c != nil && c.oneTool
}

// hasDesk tells whether a device can give a turn the tools of the front desk.
func (nh *NodeHub) hasDesk(id domain.NodeID) bool {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	c := nh.conns[id]
	return c != nil && c.registered && c.desk
}

// canWrap tells whether a turn there could account for itself. The program on
// the device lists the tools, so an older one never offered it.
func (nh *NodeHub) canWrap(id domain.NodeID, kind domain.HarnessKind) bool {
	if kind == domain.HarnessAgy || kind == domain.HarnessPi { // asked in words, see textWrap
		return true
	}
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	c := nh.conns[id]
	return c != nil && c.registered && c.wraps
}

// steersFiles tells whether a running turn there can be given files, too.
func (nh *NodeHub) steersFiles(id domain.NodeID) bool {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	c := nh.conns[id]
	return c != nil && c.registered && c.steerFiles
}

// noteFullAccess runs under NodeHub.mu. Older managed programs neither
// isolate individual turns nor report an opt-in for each executor.
func (nc *nodeConn) noteFullAccess(list []domain.NodeHarness) {
	nc.fullAccess = nil
	if !nc.managedCodex || nc.managedVersion < 2 || !nc.turnRights {
		return
	}
	nc.fullAccess = make(map[domain.HarnessKind]bool)
	for _, on := range list {
		nc.fullAccess[on.Harness] = fullHere(on)
	}
}

func (nh *NodeHub) managedFull(id domain.NodeID, kind domain.HarnessKind) (managed, allowed bool) {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	c := nh.conns[id]
	if c == nil || !c.registered {
		return false, false
	}
	return c.managedCodex, c.fullAccess[kind]
}

func (nh *NodeHub) managedCodex(id domain.NodeID) bool {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	c := nh.conns[id]
	return c != nil && c.registered && c.managedCodex
}

// takesOutsiders tells whether a device can answer others in a room of its own.
func (nh *NodeHub) takesOutsiders(id domain.NodeID) bool {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	c := nh.conns[id]
	return c != nil && c.outsiders
}

// isRegistered tells whether a device is there and has said what it can do.
func (nh *NodeHub) isRegistered(id domain.NodeID) bool {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	c := nh.conns[id]
	return c != nil && c.registered
}

// SendDispatch does not wait. A device that cannot begin the turn answers under
// the turn's own ID, see turnedAway. It is for the owner's own conversations: a
// turn of a group runs in a room of its own and never comes by here, whether it
// is said again, was queued or goes on with somebody else.
func (nh *NodeHub) SendDispatch(ctx context.Context, nodeID domain.NodeID, p protocol.DispatchCommandParams) error {
	return nh.sendDispatch(ctx, nodeID, p.CommandID, p)
}

// Busy replies identify the logical turn. The device journal uses the
// command inside p, which changes when a mission switches executors.
func (nh *NodeHub) sendDispatch(ctx context.Context, nodeID domain.NodeID, id string, p protocol.DispatchCommandParams) error {
	if err := notOfAGroup(ctx, nh.store, p.ThreadID); err != nil {
		return err
	}
	return nh.sendMethod(ctx, nodeID, id, protocol.MethodDispatchCommand, p)
}

// SendSteer returns once the device has said whether the turn took the words in.
func (nh *NodeHub) SendSteer(ctx context.Context, nodeID domain.NodeID, p protocol.SteerTurnParams) error {
	if ctx.Value(nodeReadLoopKey{}) == nodeID { // the reply arrives on this very loop
		return nh.sendMethod(ctx, nodeID, domain.NewID("rpc"), protocol.MethodSteerTurn, p)
	}
	wait := steerReply
	if len(p.Attachments) != 0 {
		wait = steerFilesReply
	}
	_, err := nh.callRPC(ctx, nodeID, protocol.MethodSteerTurn, p, wait)
	return err
}

func (nh *NodeHub) SendInterrupt(ctx context.Context, nodeID domain.NodeID, p protocol.InterruptTurnParams) error {
	return nh.sendMethod(ctx, nodeID, domain.NewID("rpc"), protocol.MethodInterruptTurn, p)
}

// SendResolveApproval does not wait. The reply carries the approval's own ID, so
// it still counts when it arrives late.
func (nh *NodeHub) SendResolveApproval(ctx context.Context, nodeID domain.NodeID, p protocol.ResolveApprovalParams) error {
	return nh.sendMethod(ctx, nodeID, string(p.ApprovalID), protocol.MethodResolveApproval, p)
}

// RequestRefreshCatalog asks an online Node to re-probe its harness catalogs, updates SQLite, and returns the fresh list.
// It starts every executor there, so whoever asks meanwhile gets what the same look finds.
func (nh *NodeHub) RequestRefreshCatalog(ctx context.Context, nodeID domain.NodeID) ([]domain.NodeHarness, error) {
	look := nh.looks.DoChan(string(nodeID), func() (any, error) { return nh.refreshCatalog(context.WithoutCancel(ctx), nodeID) })
	select {
	case found := <-look:
		return found.Val.([]domain.NodeHarness), found.Err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (nh *NodeHub) refreshCatalog(ctx context.Context, nodeID domain.NodeID) ([]domain.NodeHarness, error) {
	nc := nh.conn(nodeID)
	raw, err := nh.callRPC(ctx, nodeID, protocol.MethodNodeRefreshCatalog, nil, adapter.ListLimit+10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("catalog refresh failed for node %q: %w", nodeID, err)
	}
	var parsed protocol.RefreshCatalogResult
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("invalid refresh catalog response: %w", err)
	}
	return parsed.Harnesses, nh.catalogFrom(ctx, nodeID, nc, parsed.Harnesses)
}

func (nh *NodeHub) catalogFrom(ctx context.Context, nodeID domain.NodeID, nc *nodeConn, hs []domain.NodeHarness) error {
	nh.mu.Lock()
	if nc == nil || nh.conns[nodeID] != nc {
		nh.mu.Unlock()
		return errNodeOffline
	}
	nc.noteFullAccess(hs)
	nh.mu.Unlock()
	return nh.setHarnesses(ctx, nodeID, hs)
}

func (nh *NodeHub) setHarnesses(ctx context.Context, nodeID domain.NodeID, hs []domain.NodeHarness) error {
	for i := range hs {
		hs[i].NodeID = nodeID
	}
	if cur, err := nh.store.GetNode(ctx, nodeID); err == nil {
		cur.Harnesses = hs
		cur.Status = domain.NodeOnline
		cur.LastSeenAt = time.Now().UTC()
		if err := nh.store.UpdateNode(ctx, cur); err != nil {
			return err
		}
	}
	nh.notifyNodeChange(ctx, nodeID, true)
	return nil
}

// ReadFile executes a scoped filesystem read RPC on the target Node.
func (nh *NodeHub) ReadFile(ctx context.Context, nodeID domain.NodeID, p protocol.NodeFSReadParams) (protocol.NodeFSReadResult, error) {
	raw, err := nh.callRPC(ctx, nodeID, protocol.MethodNodeFSRead, p, 10*time.Second)
	if err != nil {
		return protocol.NodeFSReadResult{}, err
	}
	var res protocol.NodeFSReadResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return protocol.NodeFSReadResult{}, fmt.Errorf("invalid fs_read response: %w", err)
	}
	return res, nil
}

// WriteFile executes a scoped filesystem write RPC on the target Node.
func (nh *NodeHub) WriteFile(ctx context.Context, nodeID domain.NodeID, p protocol.NodeFSWriteParams) (protocol.NodeFSWriteResult, error) {
	raw, err := nh.callRPC(ctx, nodeID, protocol.MethodNodeFSWrite, p, 10*time.Second)
	if err != nil {
		return protocol.NodeFSWriteResult{}, err
	}
	var res protocol.NodeFSWriteResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return protocol.NodeFSWriteResult{}, fmt.Errorf("invalid fs_write response: %w", err)
	}
	return res, nil
}

var (
	errNodeOffline = errors.New("is offline")
	errNoReply     = errors.New("no reply") // it was asked, and may have done it
)

func (nh *NodeHub) callRPC(ctx context.Context, nodeID domain.NodeID, method string, params any, timeout time.Duration) (json.RawMessage, error) {
	return nh.callOn(ctx, nodeID, nil, method, params, timeout)
}

// Pin each update block to one registration. A reconnect or re-pair
// invalidates any bytes in flight.
func (nh *NodeHub) callOn(ctx context.Context, nodeID domain.NodeID, expected *nodeConn, method string, params any, timeout time.Duration) (json.RawMessage, error) {
	call, err := nh.beginRPC(nodeID, expected, method)
	if err != nil {
		return nil, err
	}
	nh.noteWork(call, params)
	if err := nh.sendChecked(ctx, call.conn, call.id, method, params); err != nil {
		nh.dropPendingRPC(call.id)
		return nil, err
	}
	return call.wait(ctx, timeout)
}

type rpcCall struct {
	hub        *NodeHub
	conn       *nodeConn
	id, method string
	ch         chan rpcReply
	mayNotKnow bool
}

func (nh *NodeHub) beginRPC(nodeID domain.NodeID, expected *nodeConn, method string) (*rpcCall, error) {
	nh.mu.Lock()
	nc, ok := nh.conns[nodeID]
	if !ok || expected != nil && expected != nc {
		nh.mu.Unlock()
		return nil, fmt.Errorf("node %q %w", nodeID, errNodeOffline)
	}
	mayNotKnow := nc.registered && nc.version == "" && slices.Contains(addedLater, method)
	if mayNotKnow && nc.managedVersion == 0 {
		nh.mu.Unlock()
		return nil, errOldDevice
	}
	rpcID := domain.NewID("rpc")
	ch := make(chan rpcReply, 1)
	nh.pendingRPC[rpcID] = rpcWaiter{nodeID: nodeID, ch: ch}
	nh.mu.Unlock()
	return &rpcCall{nh, nc, rpcID, method, ch, mayNotKnow}, nil
}

func (call *rpcCall) wait(ctx context.Context, timeout time.Duration) (json.RawMessage, error) {
	nh, nodeID, rpcID, method, ch, mayNotKnow := call.hub, call.conn.nodeID, call.id, call.method, call.ch, call.mayNotKnow

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case reply, open := <-ch:
		if !open {
			return nil, fmt.Errorf("node %q disconnected during %s: %w", nodeID, method, errNoReply)
		}
		if reply.err != nil {
			if reply.err.Code == protocol.CodeUnknownRequest {
				return nil, errOldDevice
			}
			return nil, fmt.Errorf("node %q %s error (%d): %w", nodeID, method, reply.err.Code, reply.err)
		}
		return reply.result, nil
	case <-timer.C:
		nh.dropPendingRPC(rpcID)
		if mayNotKnow {
			return nil, say.Errorf("设备没有回应，可能是%w", errOldDevice)
		}
		return nil, fmt.Errorf("%s timeout for node %q: %w", method, nodeID, errNoReply)
	case <-ctx.Done():
		nh.dropPendingRPC(rpcID)
		return nil, ctx.Err()
	}
}

func (nh *NodeHub) dropPendingRPC(rpcID string) {
	nh.mu.Lock()
	if w, still := nh.pendingRPC[rpcID]; still {
		delete(nh.pendingRPC, rpcID)
		close(w.ch)
	}
	nh.mu.Unlock()
}

func (nh *NodeHub) sendMethod(ctx context.Context, nodeID domain.NodeID, id, method string, payload any) error {
	p, isDispatch := payload.(protocol.DispatchCommandParams)
	nh.mu.RLock()
	nc, ok := nh.conns[nodeID]
	managed := ok && nc.managedCodex
	extended := managed && nc.managedVersion >= 2
	committed := ok && nc.committedCopies
	full := managed && nc.fullAccess[p.Harness]
	canRead := nc.canReadApart(p.Harness, p.SkillDigest != "")
	textResources := managed && nc.managedVersion >= protocol.ManagedTextResources
	nh.mu.RUnlock()
	if !ok {
		return fmt.Errorf("node %q %w", nodeID, errNodeOffline)
	}
	// A native resume into a newly created copy also needs the device
	// that can change the executor's working directory.
	if isDispatch && ((p.FromCommit || p.WorktreeMode == "auto" && p.ResumeRef != "") && !committed) {
		return errOldDevice
	}
	// Use the precise connection about to receive the command. It can
	// have replaced the one the Hub selected before a queue wait.
	if isDispatch && (p.PermissionMode != domain.PermPlan || !canRead) {
		var automatic bool
		if err := nh.store.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM instructions WHERE id=? AND json_extract(item,'$.auto_apart')=1)`, id).Scan(&automatic); err != nil {
			return err
		}
		if automatic {
			return errApartRights
		}
	}
	if isDispatch && managed && p.PermissionMode == domain.PermBypass && !full {
		return errOldDevice
	}
	if isDispatch && p.OnlyTool != "" && !nh.oneTool(nodeID) {
		return errOldDevice
	}
	if isDispatch && p.OnlyTool != "" && !holdsToOne(p.Harness) {
		return say.Errorf("这一步只能交给 Codex 或 Claude 来做")
	}
	if isDispatch && !textResources && p.Harness != domain.HarnessCodex && slices.ContainsFunc(p.Skills, func(s protocol.Skill) bool { return len(s.Files) > 0 }) {
		return errOldDevice
	}
	if isDispatch && p.SkillDigest != "" && (!managed || !extended) {
		return say.Errorf("这台设备还不能隔离运行助手，请更新设备上的 Alex 后再发一次")
	}
	if err := nh.sendChecked(ctx, nc, id, method, payload); err != nil {
		if errors.As(err, new(feishu.RefusalError)) || say.Ours(err) {
			return err
		}
		return fmt.Errorf("node %q %w: %w", nodeID, errNodeOffline, err)
	}
	return nil
}

// putDetected puts on a device what it found out about itself now, and takes away what it
// put there before and does not find any more. A label that the owner wrote, changed or
// removed is his from then on. It returns what to remember, see GetNodeDetected.
func putDetected(have, before, found map[string]string) map[string]string {
	after := maps.Clone(before)
	if after == nil {
		after = map[string]string{}
	}
	keys := maps.Clone(found)
	maps.Copy(keys, before)
	for k := range keys {
		was, known := before[k]
		is, there := have[k]
		now := found[k]
		switch {
		case !known && there, known && was != "" && (!there || is != was):
			after[k] = ""
		case known && was == "":
		case now == "":
			delete(have, k)
			delete(after, k)
		default:
			have[k], after[k] = now, now
		}
	}
	return after
}

func labelsMatch(have, want map[string]string) bool {
	for k, v := range want {
		if k == "isolation" {
			continue
		} // checked against authoritative node metadata
		if have[k] != v {
			return false
		}
	}
	return true
}

// A synchronous event callback cannot issue a nested RPC on its own read loop.
type nodeReadLoopKey struct{}

func (nh *NodeHub) workdirInfo(ctx context.Context, id domain.NodeID, cwd string) (protocol.WorkdirInfo, error) {
	return probeDirectory(ctx, nh, id, cwd, false)
}

func probeDirectory(ctx context.Context, nh *NodeHub, id domain.NodeID, cwd string, compare bool) (protocol.WorkdirInfo, error) {
	info := protocol.WorkdirInfo{Dir: cwd, Compare: compare}
	nh.mu.RLock()
	nc := nh.conns[id]
	supported := nc != nil && nc.workdirProbe
	nh.mu.RUnlock()
	if !supported || ctx.Value(nodeReadLoopKey{}) == id {
		return info, nil
	}
	defer during(ctx, tookDirectory)()
	raw, err := nh.callRPC(ctx, id, protocol.MethodNodeWorkdirInfo, info, 5*time.Second)
	if err != nil {
		return info, err
	}
	err = json.Unmarshal(raw, &info)
	if err == nil {
		nh.dirs.Store(WorkdirLockKey(id, cwd), info)
		nh.dirs.Store(WorkdirLockKey(id, info.Dir), info)
	}
	return info, err
}

// changesAt asks a device what is being changed in the other worktrees of a repository. A
// turn is waiting for it, so that is not for long. An older device says nothing of them.
func (nh *NodeHub) changesAt(ctx context.Context, id domain.NodeID, dir string) (info protocol.WorkdirInfo, err error) {
	nh.mu.RLock()
	nc := nh.conns[id]
	supported := nc != nil && nc.workdirProbe
	nh.mu.RUnlock()
	if !supported || ctx.Value(nodeReadLoopKey{}) == id {
		return info, errors.New("cannot be asked")
	}
	defer during(ctx, tookDirectory)()
	raw, err := nh.callRPC(ctx, id, protocol.MethodNodeWorkdirInfo, protocol.WorkdirInfo{Dir: dir, Beside: true}, 2*time.Second)
	if err == nil {
		err = json.Unmarshal(raw, &info)
	}
	return info, err
}

// lookedAt is what is known of a directory. Its device is only asked if it was not
// asked before, and not for long.
func (nh *NodeHub) lookedAt(ctx context.Context, id domain.NodeID, dir string) protocol.WorkdirInfo {
	if known, ok := nh.dirs.Load(WorkdirLockKey(id, dir)); ok {
		return known.(protocol.WorkdirInfo)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	info, _ := nh.workdirInfo(ctx, id, dir)
	return info
}

// notOpenedError is about a directory that the owner can open on that device.
type notOpenedError struct{ error }

// occupiedError is about a directory that was to be made and has something in it.
type occupiedError struct{ error }

func (nh *NodeHub) projectDir(ctx context.Context, id domain.NodeID, q protocol.ProjectDirRequest) (protocol.ProjectDirResult, error) {
	var res protocol.ProjectDirResult
	nh.mu.RLock()
	nc := nh.conns[id]
	supported := nc != nil && nc.projectDirs
	makes := nc != nil && nc.makesDirs
	nh.mu.RUnlock()
	if nc == nil {
		return res, say.Errorf("设备离线，请重新连接后再试")
	}
	if !supported {
		return res, say.Errorf("设备版本不支持浏览目录，请更新该设备")
	}
	if q.Make && !makes {
		return res, say.Errorf("这台设备上的 Alex 版本太旧，还不会建目录。先到设备页更新它，或者换一台")
	}
	raw, err := nh.callRPC(ctx, id, protocol.MethodProjectDir, q, 6*time.Second)
	if err != nil {
		if refused, ok := errors.AsType[*protocol.WireError](err); ok && refused.Code == protocol.CodeNotOpened {
			return res, notOpenedError{errors.New(refused.Message)}
		}
		if refused, ok := errors.AsType[*protocol.WireError](err); ok && refused.Code == protocol.CodeOccupied {
			return res, occupiedError{errors.New(refused.Message)}
		}
		if _, reason, ok := strings.Cut(err.Error(), "): "); ok {
			return res, fmt.Errorf("%s", reason)
		}
		return res, say.Errorf("设备未响应，请检查连接并重试")
	}
	if json.Unmarshal(raw, &res) != nil || res.Path == "" {
		return res, say.Errorf("设备返回的目录信息无效")
	}
	return res, nil
}

// A still-running worker must not be dismissed as an unknown result.
func (nh *NodeHub) confirmsIdle(id domain.NodeID, sid domain.SessionID) bool {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	nc := nh.conns[id]
	if nc == nil || !nc.registered {
		return false
	}
	for _, active := range nc.reportedActive {
		if active == sid {
			return false
		}
	}
	return true
}
