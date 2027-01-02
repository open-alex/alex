package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/version"
)

// stopDevice speaks the device side of the wire, so a test decides what the
// device answers, when it drops off and which turns it still runs.
type stopDevice struct {
	projectDirs bool // supports inspect-only project directory checks

	sessions protocol.DeviceSessions                                          // in the coding tools there, without Alex
	words    func(protocol.SessionWordsParams) (protocol.SessionWords, error) // set before it is asked

	t       *testing.T
	h       *Hub
	id      domain.NodeID
	url     string
	refuse  string              // the device's own reason for not stopping
	ignores bool                // an older device program never answers a stop
	deaf    *protocol.WireError // what it says to words for a running turn, if it does not take them
	mute    bool                // it says nothing to such words, as when the connection breaks
	silent  bool                // it says nothing to a question
	quick   func()              // what its executor does before it can say that it took them in
	slow    chan struct{}       // holds back that it took such words
	full    *protocol.WireError // what it says to a turn it cannot begin
	old     bool                // it cannot have Codex ask first, nor hold a turn to a single tool
	rights  bool                // it gives each turn of Codex rights of its own
	grant   bool                // he has set a workspace for it, so that Alex gives it his skills
	unasked bool                // its Claude does not come back with a question
	alone   bool                // its Claude has a login that is only for the owner
	looksUp chan struct{}       // holds back what it finds in a directory
	dirs    []string            // the directories it has, if it can tell
	tree    *protocol.CheckoutState
	git     bool                  // they are repositories
	open    []protocol.OpenChange // what others have in their worktrees
	shared  string                // or worktrees of the one with this git directory
	changed []string              // the copies on it with something that is not in his directory, if it can tell
	leaves  bool                  // it goes as soon as it has told of a directory
	repos   []protocol.RepositoryIdentity
	answer  func(protocol.WireMessage) any // what it says to anything else it knows
	runs    []domain.HarnessKind
	// rooms answers what is asked for others. Without it the device is too old for that.
	rooms func(protocol.OutsiderParams) protocol.OutsiderResult
	login string // what his executors there are signed in with
	// what it says about its executors when it connects, and when asked again
	state, stateNow string
	version, commit string    // an older device program does not say
	started         time.Time // it can be restarted from the page, and this is when it was started
	resources       domain.NodeResources

	mu   sync.Mutex
	conn *websocket.Conn
	seq  int64
	from int64 // the last of its records the Hub has, as told when it signed in
	got  []protocol.WireMessage

	// A large parallel matrix can wait for the wire instead of reading
	// each device's entire catalog every 15 ms while a turn settles.
	observeAcks bool
	ackThrough  int64
	ackSignal   chan struct{}
}

func deviceName(id domain.NodeID) string { return strings.TrimPrefix(string(id), "nod_") }

func newStopDevice(t *testing.T, h *Hub, name string, with ...func(*stopDevice, *domain.Node)) *stopDevice {
	t.Helper()
	d := &stopDevice{t: t, h: h, id: domain.NodeID("nod_" + name), runs: []domain.HarnessKind{domain.HarnessFake, domain.HarnessCC, domain.HarnessAgy, domain.HarnessPi}}
	n := domain.Node{ID: d.id, Name: name, AuthTokenHash: store.HashToken("token-" + name), Status: domain.NodeOffline}
	for _, f := range with {
		f(d, &n)
	}
	if err := h.store.UpsertNode(t.Context(), n); err != nil {
		t.Fatal(err)
	}
	d.serve(h)
	d.connect()
	return d
}

func (d *stopDevice) serve(h *Hub) {
	var online sync.WaitGroup // the Hub still writes down that a device has left when its files are to go
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		online.Add(1)
		defer online.Done()
		h.nodes.ServeWS(w, r)
	}))
	d.t.Cleanup(func() { srv.Close(); online.Wait() })
	d.h, d.url = h, "ws"+strings.TrimPrefix(srv.URL, "http")
}

func (d *stopDevice) connect(active ...domain.SessionID) {
	d.t.Helper()
	hdr := http.Header{"Authorization": {"Bearer token-" + deviceName(d.id)}, "X-Alex-Node-Id": {string(d.id)}}
	c, resp, err := websocket.Dial(d.t.Context(), d.url, &websocket.DialOptions{HTTPHeader: hdr})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		d.t.Fatal(err)
	}
	d.t.Cleanup(func() { _ = c.CloseNow() })
	c.SetReadLimit(protocol.MaxWSFrameBytes) // as the device program does
	d.mu.Lock()
	d.conn = c
	d.mu.Unlock()
	ready := make(chan struct{})
	go d.read(c, ready)
	var harnesses []domain.NodeHarness
	for _, kind := range d.runs {
		harnesses = append(harnesses, domain.NodeHarness{Harness: kind, Status: cmp.Or(d.state, "ready"), Capabilities: map[string]any{"asks": kind == domain.HarnessCC && !d.unasked || kind == domain.HarnessCodex && !d.old}})
		if d.alone && kind == domain.HarnessCC {
			harnesses[len(harnesses)-1].Capabilities["his_alone"] = true
		}
	}
	build := d.version
	if d.repos != nil { // it is new enough to be asked
		build = "test"
	}
	managed := 0
	if d.grant {
		managed = 2
	}
	d.send(protocol.WireMessage{ID: "register", Method: protocol.MethodNodeRegister}, protocol.NodeRegisterParams{
		ManagedCodex: d.grant, ManagedVersion: managed, Resources: d.resources, CommittedCopies: !d.old,
		Version:         build,
		Restarts:        !d.started.IsZero(),
		StartedAt:       d.started,
		Commit:          d.commit,
		ProtocolVersion: version.ProtocolVersion, NodeName: deviceName(d.id), LastNodeEventSeq: d.seq, ActiveSessionIDs: active, ProjectDirs: d.projectDirs, WorkdirProbe: d.looksUp != nil || d.dirs != nil, OneTool: !d.old, Desk: !d.old, Wraps: !d.old, SteerFiles: !d.old, TurnRights: d.rights,
		Harnesses: harnesses, Outsiders: d.rooms != nil,
	})
	<-ready
}

func (d *stopDevice) read(c *websocket.Conn, ready chan struct{}) {
	for {
		_, raw, err := c.Read(d.t.Context())
		if err != nil {
			return
		}
		var msg protocol.WireMessage
		if json.Unmarshal(raw, &msg) != nil {
			continue
		}
		if msg.ID == "register" {
			var res protocol.NodeRegisterResult
			_ = json.Unmarshal(msg.Result, &res)
			d.from = res.LastHubAckedSeq
			close(ready)
			continue
		}
		d.mu.Lock()
		if msg.Method == protocol.MethodDispatchCommand {
			msg.Error = d.full
		}
		d.got = append(d.got, msg)
		if d.ackSignal != nil && d.conn == c && msg.Method == protocol.MethodAckEvents {
			var ack protocol.AckEventsParams
			if json.Unmarshal(msg.Params, &ack) == nil {
				d.ackThrough = max(d.ackThrough, ack.UpToSeq)
				select {
				case d.ackSignal <- struct{}{}:
				default:
				}
			}
		}
		rooms := d.rooms
		changed := d.changed
		d.mu.Unlock()
		reply := protocol.WireMessage{ID: msg.ID, Result: json.RawMessage(`{"ok":true}`)}
		if d.answer != nil {
			out := d.answer(msg)
			if out == (laterOn{}) {
				continue
			}
			if out != nil {
				if bad, is := out.(*protocol.WireError); is {
					reply = protocol.WireMessage{ID: msg.ID, Error: bad}
				} else {
					reply.Result, _ = json.Marshal(out)
				}
				d.send(reply, nil)
				continue
			}
		}
		switch {
		case msg.Method == protocol.MethodAnswerOutsider && rooms != nil:
			var asked protocol.OutsiderParams
			_ = json.Unmarshal(msg.Params, &asked)
			go func() {
				asideOf(d.h).hears(asked)
				reply.Result, _ = json.Marshal(rooms(asked))
				d.send(reply, nil)
			}()
			continue
		case msg.Method == protocol.MethodLeaveOutsider && rooms != nil:
		case msg.Method == protocol.MethodHisLogins:
			var asked protocol.HisLoginsParams
			_ = json.Unmarshal(msg.Params, &asked)
			out := protocol.HisLoginsResult{His: make([]bool, len(asked.Addresses))}
			for i, one := range asked.Addresses {
				out.His[i] = strings.EqualFold(one, d.login)
			}
			reply.Result, _ = json.Marshal(out)
		case msg.Method == protocol.MethodNodeWorkdirInfo && d.dirs != nil:
			var asked protocol.WorkdirInfo
			_ = json.Unmarshal(msg.Params, &asked)
			if rest, ok := strings.CutPrefix(asked.Dir, "~"); ok {
				asked.Dir = "/home/" + deviceName(d.id) + rest
			}
			root := ""
			if d.git {
				root = asked.Dir
			}
			exists := slices.Contains(d.dirs, asked.Dir)
			info := protocol.WorkdirInfo{Dir: asked.Dir, Exists: &exists, GitRoot: root, Repository: d.shared, Checkout: d.tree}
			if asked.Beside {
				info.Open = d.open
			}
			reply.Result, _ = json.Marshal(info)
			if d.leaves {
				d.send(reply, nil)
				_ = c.CloseNow()
				return
			}
		case msg.Method == protocol.MethodNodeWorkdirInfo:
			go func() {
				<-d.looksUp
				d.send(protocol.WireMessage{ID: msg.ID, Result: msg.Params}, nil)
			}()
			continue
		case msg.Method == protocol.MethodTurnChanges && changed != nil:
			var q protocol.TurnUndoRequest
			_ = json.Unmarshal(msg.Params, &q)
			out := node.WorktreeDiff{Isolated: true, WorktreePath: q.Copy}
			if slices.Contains(changed, q.Copy) {
				out.Files = []node.WorktreeFileStat{{Path: "index.html", Added: 1, Status: "modified"}}
			}
			reply.Result, _ = json.Marshal(out)
		case msg.Method == protocol.MethodNodeRefreshCatalog && d.stateNow != "":
			reply.Result = d.catalog(d.stateNow)
		case msg.Method == protocol.MethodSteerTurn:
			d.mu.Lock()
			deaf, mute, quick := d.deaf, d.mute, d.quick
			d.mu.Unlock()
			if quick != nil {
				quick()
			}
			if mute {
				continue
			}
			if deaf != nil {
				reply = protocol.WireMessage{ID: msg.ID, Error: deaf}
			}
			if d.slow != nil {
				go func() {
					<-d.slow
					d.send(reply, nil)
				}()
				continue
			}
		case msg.Method == protocol.MethodDispatchCommand:
			if msg.Error == nil {
				continue // it answers nothing to a turn it takes
			}
			reply = protocol.WireMessage{ID: msg.ID, Error: msg.Error}
		case msg.Method == protocol.MethodAskOnce && d.silent:
			continue
		case msg.Method == protocol.MethodRepositoryMap && d.repos != nil:
			reply.Result, _ = json.Marshal(protocol.RepositoryInventory{Copies: d.repos})
		case msg.Method == protocol.MethodDeviceSessions:
			d.mu.Lock()
			reply.Result, _ = json.Marshal(d.sessions)
			d.mu.Unlock()
		case msg.Method == protocol.MethodSessionWords && d.words != nil:
			var p protocol.SessionWordsParams
			_ = json.Unmarshal(msg.Params, &p)
			if out, err := d.words(p); err != nil {
				reply.Error = &protocol.WireError{Code: -32002, Message: err.Error()}
			} else {
				reply.Result, _ = json.Marshal(out)
			}
		case msg.Method != protocol.MethodInterruptTurn:
			reply = protocol.WireMessage{ID: msg.ID, Error: &protocol.WireError{Code: -32601, Message: "not here"}}
		case d.ignores:
			continue
		case d.refuse != "":
			reply = protocol.WireMessage{ID: msg.ID, Error: &protocol.WireError{Code: -32003, Message: d.refuse}}
		}
		d.send(reply, nil)
	}
}

// outside is what the owner has in the coding tools there without Alex.
func (d *stopDevice) outside(list protocol.DeviceSessions) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sessions = list
	d.h.nodes.mu.Lock()
	defer d.h.nodes.mu.Unlock()
	d.h.nodes.conns[d.id].managedVersion = 2 // it is new enough to be asked
}

// laterOn is what a device says that answers something in its own time.
type laterOn struct{}

func (d *stopDevice) send(msg protocol.WireMessage, params any) {
	d.sendContext(d.t.Context(), msg, params)
}
func (d *stopDevice) sendContext(ctx context.Context, msg protocol.WireMessage, params any) {
	msg.JSONRPC = "2.0"
	if params != nil {
		msg.Params, _ = json.Marshal(params)
	}
	raw, _ := json.Marshal(msg)
	d.mu.Lock()
	defer d.mu.Unlock()
	_ = d.conn.Write(ctx, websocket.MessageText, raw)
}

func (d *stopDevice) drop() {
	d.t.Helper()
	d.mu.Lock()
	_ = d.conn.CloseNow()
	d.mu.Unlock()
	waitForCondition(d.t, 3*time.Second, func() bool { return !d.h.nodes.IsOnline(d.id) }, "device offline")
}

func (d *stopDevice) heartbeat(active ...domain.SessionID) {
	d.send(protocol.WireMessage{ID: "beat", Method: protocol.MethodNodeHeartbeat}, protocol.NodeHeartbeatParams{ActiveSessionIDs: active})
}

func (d *stopDevice) emit(sid domain.SessionID, kind string, payload map[string]any) int64 {
	raw, _ := json.Marshal(payload)
	d.seq++
	d.send(protocol.WireMessage{Method: protocol.MethodNodeEvent}, protocol.NodeEventParams{Seq: d.seq, SessionID: sid, EventType: kind, Payload: raw})
	return d.seq
}

func (d *stopDevice) event(sid domain.SessionID, kind string, payload map[string]any) {
	d.t.Helper()
	if d.observeAcks {
		d.mu.Lock()
		if d.ackSignal == nil {
			d.ackSignal = make(chan struct{}, 1)
		}
		d.mu.Unlock()
		seq := d.emit(sid, kind, payload)
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-timer.C:
				d.t.Fatalf("no acknowledgement for %s event %d", kind, seq)
			case <-d.ackSignal:
				d.mu.Lock()
				through := d.ackThrough
				d.mu.Unlock()
				if through < seq {
					continue
				}
				var stored int64
				err := d.h.store.Reader().QueryRowContext(d.t.Context(), "SELECT last_hub_event_seq FROM nodes WHERE id=?", d.id).Scan(&stored)
				if err != nil || stored < seq {
					d.t.Fatalf("event %d acknowledged through %d, persisted through %d: %v", seq, through, stored, err)
				}
				return
			}
		}
	}
	seq := d.emit(sid, kind, payload)
	waitForCondition(d.t, 3*time.Second, func() bool {
		n, err := d.h.store.GetNode(d.t.Context(), d.id)
		return err == nil && n.LastHubEventSeq >= seq
	}, "Hub to take the event")
}

// killed is how a stopped CLI ends: its own words are only a signal number.
func (d *stopDevice) killed(cmd protocol.DispatchCommandParams) {
	d.t.Helper()
	d.event(cmd.SessionID, protocol.EventSessionError, killedBy(cmd))
}

func killedBy(cmd protocol.DispatchCommandParams) map[string]any {
	return ending(cmd, map[string]any{"error_class": domain.ErrProtocol, "message": "signal: killed", "stopped": true})
}

func ending(cmd protocol.DispatchCommandParams, extra map[string]any) map[string]any {
	extra["command_id"] = cmd.CommandID
	if strings.HasPrefix(cmd.CommandID, "mbx_") {
		extra["mission_item_id"] = cmd.CommandID
	}
	return extra
}

func (d *stopDevice) count(method string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, m := range d.got {
		if m.Method == method {
			n++
		}
	}
	return n
}

// wait returns the nth message of a method the Hub sent to this device.
func (d *stopDevice) wait(method string, n int, into any) {
	d.t.Helper()
	waitForCondition(d.t, 3*time.Second, func() bool { return d.count(method) >= n }, fmt.Sprintf("%s #%d on %s", method, n, d.id))
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, m := range d.got {
		if m.Method != method {
			continue
		}
		if n--; n == 0 {
			if err := json.Unmarshal(m.Params, into); err != nil {
				d.t.Fatal(err)
			}
			return
		}
	}
}

func (d *stopDevice) dispatched(n int) protocol.DispatchCommandParams {
	d.t.Helper()
	var p protocol.DispatchCommandParams
	d.wait(protocol.MethodDispatchCommand, n, &p)
	return p
}

// taken is the nth turn the device begins. The Hub tries on its own when to send
// what was turned away, so nobody can tell how many it is sent.
func (d *stopDevice) taken(n int) protocol.DispatchCommandParams {
	d.t.Helper()
	waitForCondition(d.t, 3*time.Second, func() bool { return len(d.begun()) >= n }, fmt.Sprintf("turn %d on %s", n, d.id))
	return d.begun()[n-1]
}

// begun lists the turns that the device did not turn away.
func (d *stopDevice) begun() (list []protocol.DispatchCommandParams) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, m := range d.got {
		var p protocol.DispatchCommandParams
		if m.Method == protocol.MethodDispatchCommand && m.Error == nil && json.Unmarshal(m.Params, &p) == nil {
			list = append(list, p)
		}
	}
	return list
}

func (d *stopDevice) stopped(n int) protocol.InterruptTurnParams {
	d.t.Helper()
	var p protocol.InterruptTurnParams
	d.wait(protocol.MethodInterruptTurn, n, &p)
	return p
}

type stopView struct {
	Thread   domain.Thread    `json:"thread"`
	Session  domain.Session   `json:"session"`
	Messages []domain.Message `json:"messages"`
	Stop     string           `json:"stop_note"`
}

func openThread(t *testing.T, h *Hub, tid domain.ThreadID) stopView {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/threads/"+string(tid), nil, nil)
	var v stopView
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("read conversation: %d %s", w.Code, w.Body)
	}
	return v
}

func (v stopView) said() string {
	var out []string
	for _, m := range v.Messages {
		out = append(out, m.SenderType+": "+m.Content)
	}
	return strings.Join(out, "\n")
}

// pressStop is the stop button. The page only knows the conversation.
func pressStop(t *testing.T, h *Hub, tid domain.ThreadID) (int, string) {
	t.Helper()
	w := webCall(t, h, "POST", "/api/v1/threads/"+string(tid)+"/interrupt", map[string]string{}, nil)
	return w.Code, w.Body.String()
}

func mustStop(t *testing.T, h *Hub, tid domain.ThreadID, want string) {
	t.Helper()
	if code, body := pressStop(t, h, tid); code != 200 || !strings.Contains(body, want) {
		t.Fatalf("stop said %d %q, want %q", code, body, want)
	}
}

func chat(t *testing.T, h *Hub, prompt string, more map[string]string) SendResult {
	t.Helper()
	body := map[string]string{"prompt": prompt, "harness": "fake"}
	for k, v := range more {
		body[k] = v
	}
	return speak(t, h, "/api/v1/chat/send", body, viaLocal)
}

func oneAtATime(_ *testing.T, h *Hub) {
	h.slots.mu.Lock() // a turn that is over may still have its conversation named
	defer h.slots.mu.Unlock()
	h.slots.cap = 1
}

func TestStopTakesQueuedTurnOutOfTheQueue(t *testing.T) {
	h := newTestHub(t)
	oneAtATime(t, h)
	mac := newStopDevice(t, h, "mac")
	first := chat(t, h, "先跑这个", nil)
	busy := mac.dispatched(1)
	waiting := chat(t, h, "排着的这个不要了", nil)
	if !waiting.Queued {
		t.Fatalf("not queued: %+v", waiting)
	}
	mustStop(t, h, waiting.ThreadID, "已停止")
	v := openThread(t, h, waiting.ThreadID)
	if v.Thread.Status != "interrupted" || v.Session.Status != domain.SessionInterrupted || !strings.Contains(v.said(), "还没开始") {
		t.Fatalf("status %s/%s\n%s", v.Thread.Status, v.Session.Status, v.said())
	}
	if running := openThread(t, h, first.ThreadID); running.Thread.Status != "running" || mac.count(protocol.MethodInterruptTurn) != 0 {
		t.Fatalf("the other turn was touched: %s, %d stops sent", running.Thread.Status, mac.count(protocol.MethodInterruptTurn))
	}
	third := chat(t, h, "再排一个", nil)
	mac.event(busy.SessionID, protocol.EventSessionCompleted, ending(busy, map[string]any{}))
	if next := mac.dispatched(2); next.ThreadID != third.ThreadID {
		t.Fatalf("the slot went to %s, want the turn still wanted", next.UserPrompt)
	}
	if v = openThread(t, h, waiting.ThreadID); v.Thread.Status != "interrupted" {
		t.Fatalf("came back as %s", v.Thread.Status)
	}
}

// A stop and a freed slot can meet on the same queued turn. Exactly one wins,
// and a turn shown as stopped must never reach a device.
func TestStopRacingWithPromotion(t *testing.T) {
	for range 20 {
		h := newTestHub(t)
		oneAtATime(t, h)
		mac := newStopDevice(t, h, "mac")
		chat(t, h, "先跑这个", nil)
		busy := mac.dispatched(1)
		waiting := chat(t, h, "排着的", nil)
		done := make(chan struct{})
		go func() {
			defer close(done)
			mac.emit(busy.SessionID, protocol.EventSessionCompleted, ending(busy, map[string]any{}))
		}()
		mustStop(t, h, waiting.ThreadID, "停止")
		<-done
		if mac.count(protocol.MethodInterruptTurn) == 1 {
			mac.killed(mac.dispatched(2))
		} else if n := mac.count(protocol.MethodDispatchCommand); n != 1 {
			t.Fatalf("stopped before it left, yet %d turns reached the device", n)
		}
		waitForCondition(t, 3*time.Second, func() bool {
			v := openThread(t, h, waiting.ThreadID)
			return v.Thread.Status == "interrupted" && v.Session.Status == domain.SessionInterrupted && v.Stop == ""
		}, "stopped either way")
		waitForCondition(t, 3*time.Second, func() bool { // the slot goes a moment after the turn
			st := h.slots.Status(mac.id)
			return st.Active+st.Queued == 0
		}, "the slot to be free")
	}
}

func mustThread(t *testing.T, h *Hub, id domain.ThreadID) domain.Thread {
	t.Helper()
	th, err := h.store.GetThread(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return th
}

func TestStopReachesTheDeviceDoingTheWork(t *testing.T) {
	h := newTestHub(t)
	studio, laptop := newStopDevice(t, h, "studio"), newStopDevice(t, h, "laptop")
	res := chat(t, h, "先在这台看看", map[string]string{"node": "studio"})
	first := studio.dispatched(1)
	studio.event(first.SessionID, protocol.EventSessionCompleted, ending(first, map[string]any{}))
	chat(t, h, "换到笔记本上做", map[string]string{"node": "laptop", "thread_id": string(res.ThreadID)})
	moved := laptop.dispatched(1)
	mustStop(t, h, res.ThreadID, "正在停止")
	if p := laptop.stopped(1); p.SessionID != moved.SessionID {
		t.Fatalf("stopped %s, the running session is %s", p.SessionID, moved.SessionID)
	}
	if studio.count(protocol.MethodInterruptTurn) != 0 {
		t.Fatal("the first device was asked to stop work it no longer has")
	}
	if v := openThread(t, h, res.ThreadID); v.Thread.Status != "running" || !strings.Contains(v.Stop, "正在停止") {
		t.Fatalf("before the device confirms: %s %q", v.Thread.Status, v.Stop)
	}
	laptop.killed(moved)
	if v := openThread(t, h, res.ThreadID); v.Thread.Status != "interrupted" || v.Stop != "" {
		t.Fatalf("after the device confirms: %s %q", v.Thread.Status, v.Stop)
	}
}

func TestStoppingIsNotAFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(*stopDevice, protocol.DispatchCommandParams)
	}{
		{"设备回报已停", func(d *stopDevice, c protocol.DispatchCommandParams) { d.killed(c) }},
		{"旧设备只报错", func(d *stopDevice, c protocol.DispatchCommandParams) {
			d.event(c.SessionID, protocol.EventSessionError, ending(c, map[string]any{"error_class": domain.ErrRateLimit, "message": "signal: killed"}))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			res := chat(t, h, "跑一个长任务", nil)
			cmd := mac.dispatched(1)
			mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-1"})
			mac.event(cmd.SessionID, protocol.EventToolStarted, map[string]any{"id": "trn_1", "tool": "shell", "status": "running"})
			mustStop(t, h, res.ThreadID, "正在停止")
			tc.end(mac, cmd)

			ctx := t.Context()
			v := openThread(t, h, res.ThreadID)
			if v.Thread.Status != "interrupted" || v.Session.Status != domain.SessionInterrupted {
				t.Errorf("status %s/%s", v.Thread.Status, v.Session.Status)
			}
			if said := v.said(); !strings.Contains(said, "已停止") || strings.Contains(said, "[error") || strings.Contains(said, "signal") {
				t.Errorf("conversation shows\n%s", said)
			}
			if st := h.circuit.State(mac.id, domain.HarnessFake); st.State != "healthy" {
				t.Errorf("executor taken out of service: %+v", st)
			}
			if len(h.alerts) != 0 {
				t.Errorf("alerts: %v", h.alerts)
			}
			if list, err := h.RunRSIPatrol(ctx); err != nil || len(list) != 0 {
				t.Errorf("patrol suggests %+v %v", list, err)
			}
			if use, err := h.store.GetTelemetryUsage(ctx, "24h", time.Now().UTC().Add(time.Minute)); err != nil || use.Totals.FailedRuns != 0 || use.Totals.SucceededRuns != 0 {
				t.Errorf("usage counts it: %+v %v", use.Totals, err)
			}
			if runs, _ := h.store.ListToolRunsBySession(ctx, cmd.SessionID, 5); len(runs) != 1 || runs[0].Status != "interrupted" {
				t.Errorf("tool steps: %+v", runs)
			}
			chat(t, h, "换个做法继续", map[string]string{"thread_id": string(res.ThreadID)})
			if next := mac.dispatched(2); next.SessionID != cmd.SessionID || next.ResumeRef != "cli-1" {
				t.Errorf("continued in %s with %q, want %s with its history", next.SessionID, next.ResumeRef, cmd.SessionID)
			}
		})
	}
}

// The reply can land in the moment between the button and the device. What is
// finished counts as finished, and nothing is said about a stop.
func TestStopAfterTheWorkIsDone(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "很快就好", nil)
	cmd := mac.dispatched(1)
	mustStop(t, h, res.ThreadID, "正在停止")
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "做完了"}))
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	if v := openThread(t, h, res.ThreadID); v.Thread.Status != "completed" || v.Session.Status != "completed" || !strings.HasSuffix(v.said(), "assistant: 做完了") {
		t.Fatalf("%s\n%s", v.Thread.Status, v.said())
	}
	mustStop(t, h, res.ThreadID, "没有在跑的任务")
}

func TestStopWaitsForOfflineDevice(t *testing.T) {
	setup := func(t *testing.T) (*Hub, *stopDevice, SendResult, protocol.DispatchCommandParams) {
		h := newTestHub(t)
		mac := newStopDevice(t, h, "mac")
		res := chat(t, h, "跑一个长任务", map[string]string{"harness": "cc"})
		cmd := mac.dispatched(1)
		mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-1", "checkpoint_ready": true})
		mac.drop()
		mustStop(t, h, res.ThreadID, "等设备回来再停")
		v := openThread(t, h, res.ThreadID)
		if v.Thread.Status == "interrupted" || strings.Contains(v.said(), "已停止") || !strings.Contains(v.Stop, "等设备回来再停") {
			t.Fatalf("claims more than it knows: %s %q\n%s", v.Thread.Status, v.Stop, v.said())
		}
		return h, mac, res, cmd
	}
	t.Run("设备回来还在跑，补发停止", func(t *testing.T) {
		h, mac, res, cmd := setup(t)
		mac.connect(cmd.SessionID)
		if p := mac.stopped(1); p.SessionID != cmd.SessionID {
			t.Fatalf("stopped %s", p.SessionID)
		}
		if v := openThread(t, h, res.ThreadID); !strings.Contains(v.Stop, "正在停止") {
			t.Fatalf("still says %q", v.Stop)
		}
		mac.killed(cmd)
		if v := openThread(t, h, res.ThreadID); v.Thread.Status != "interrupted" {
			t.Fatalf("ended as %s", v.Thread.Status)
		}
	})
	t.Run("服务重启过也不忘", func(t *testing.T) {
		h, mac, res, cmd := setup(t)
		again := New(h.store, h.vault, Config{})
		if _, err := again.RecoverMissionMailboxes(t.Context()); err != nil {
			t.Fatal(err)
		}
		if v := openThread(t, again, res.ThreadID); !strings.Contains(v.Stop, "等设备回来再停") {
			t.Fatalf("after restart: %q", v.Stop)
		}
		mac.serve(again)
		mac.connect(cmd.SessionID)
		mac.stopped(1)
	})
	t.Run("设备回来已经不在跑，不许自动接着做", func(t *testing.T) {
		h, mac, res, _ := setup(t)
		mac.connect()
		waitForCondition(t, 3*time.Second, func() bool { return openThread(t, h, res.ThreadID).Thread.Status == "interrupted" }, "stopped")
		mac.heartbeat()
		mac.heartbeat()
		time.Sleep(50 * time.Millisecond)
		v := openThread(t, h, res.ThreadID)
		if mac.count(protocol.MethodDispatchCommand) != 1 || strings.Count(v.said(), "已停止") != 1 || strings.Contains(v.said(), "槽位") {
			t.Fatalf("%d turns sent\n%s", mac.count(protocol.MethodDispatchCommand), v.said())
		}
	})
	// It is off the list of what runs a moment before its end is recorded.
	t.Run("刚停下、还没记完的时候说话，也一样", func(t *testing.T) {
		h := newTestHub(t)
		mac := newStopDevice(t, h, "mac")
		res := chat(t, h, "跑一个长任务", map[string]string{"harness": "cc"})
		cmd := mac.dispatched(1)
		mac.works(cmd, "cli-1")
		mustStop(t, h, res.ThreadID, "停止")
		mac.killed(cmd)
		waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "it to stop")
		recording := func(n int) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.ending.now[res.ThreadID] += n
		}
		recording(1)
		tell(t, h, res.ThreadID, "换个做法", nil)
		recording(-1)
		goOn(t.Context(), h, res.ThreadID, "")
		if next := mac.dispatched(2); next.UserPrompt != "换个做法" {
			t.Fatalf("%+v", next)
		}
	})
	t.Run("等停的时候说话，先存着，停好就发", func(t *testing.T) {
		h, mac, res, cmd := setup(t)
		tell(t, h, res.ThreadID, "换个做法", nil)
		wantWaiting(t, h, res.ThreadID, "held", "设备 mac 不在线，等它回来再发", "换个做法")
		mac.connect()
		if next := mac.dispatched(2); next.UserPrompt != "换个做法" || next.SessionID != cmd.SessionID {
			t.Fatalf("%+v", next)
		}
		wantWaiting(t, h, res.ThreadID, "", "")
	})
}

func TestStopThatCannotWorkSaysWhy(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	mac.refuse = "进程没有响应"
	res := chat(t, h, "跑一个长任务", nil)
	cmd := mac.dispatched(1)
	code, body := pressStop(t, h, res.ThreadID)
	if code == 200 || !strings.Contains(body, "没停下来") || !strings.Contains(body, "进程没有响应") || strings.Contains(body, "nod_") {
		t.Fatalf("%d %s", code, body)
	}
	if v := openThread(t, h, res.ThreadID); v.Thread.Status != "running" || v.Stop != "" {
		t.Fatalf("a failed stop left %s %q", v.Thread.Status, v.Stop)
	}
	mac.refuse = ""
	mustStop(t, h, res.ThreadID, "正在停止")
	mac.killed(cmd)
	if v := openThread(t, h, res.ThreadID); v.Thread.Status != "interrupted" {
		t.Fatalf("retry ended as %s", v.Thread.Status)
	}
}

// An older device program never answers a stop, but it does end the turn.
func TestStopOnDeviceThatNeverAnswers(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	mac.ignores = true
	res := chat(t, h, "跑一个长任务", nil)
	cmd := mac.dispatched(1)
	mustStop(t, h, res.ThreadID, "正在停止")
	mac.heartbeat(cmd.SessionID)
	mac.stopped(2)
	mac.killed(cmd)
	if v := openThread(t, h, res.ThreadID); v.Thread.Status != "interrupted" || strings.Count(v.said(), "已停止") != 1 {
		t.Fatalf("%s\n%s", v.Thread.Status, v.said())
	}
}

// A word right after the button belongs to the next turn, not to the one dying.
func TestWordsRightAfterStopStartTheNextTurn(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "跑一个长任务", nil)
	cmd := mac.dispatched(1)
	mustStop(t, h, res.ThreadID, "正在停止")
	tell(t, h, res.ThreadID, "改查最后一行", nil)
	wantWaiting(t, h, res.ThreadID, "held", "等它停下就发", "改查最后一行")
	mac.killed(cmd)
	if next := mac.dispatched(2); next.SessionID != cmd.SessionID || next.UserPrompt != "改查最后一行" {
		t.Fatalf("%+v", next)
	}
	if n := mac.count(protocol.MethodSteerTurn); n != 0 {
		t.Fatal("handed to the turn that was dying")
	}
}

func TestStoppedMissionStepIsNotAFailure(t *testing.T) {
	for name, tc := range map[string]struct {
		status string
		end    func(*stopDevice, protocol.DispatchCommandParams)
	}{
		"cut short":     {"interrupted", (*stopDevice).killed},
		"was just done": {"done", (*stopDevice).done},
	} {
		t.Run(name, func(t *testing.T) { stoppedMissionStep(t, tc.status, tc.end) })
	}
}

func stoppedMissionStep(t *testing.T, status string, end func(*stopDevice, protocol.DispatchCommandParams)) {
	ctx := t.Context()
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := h.store.CreateMission(ctx, domain.Mission{Title: "整理手册", AgentID: ag.ID}, "整理手册", nil, nil, "owner")
	if err != nil {
		t.Fatal(err)
	}
	order := func(text string, tid domain.ThreadID) MissionInstructResult {
		t.Helper()
		r, e := h.InstructMission(ctx, m.ID, MissionInstructRequest{Instruction: text, Harness: domain.HarnessFake, ThreadID: tid})
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	first := order("先写目录", "")
	order("再写正文", first.SendResult.ThreadID)
	tid := first.SendResult.ThreadID
	mustStop(t, h, tid, "正在停止")
	end(mac, mac.dispatched(1))

	box, err := h.store.ListMissionMailbox(ctx, m.ID)
	if err != nil || len(box) != 2 || box[0].Status != status || box[0].Error != "" || box[1].Status != "pending" {
		t.Fatalf("%+v %v", box, err)
	}
	if n, _ := h.store.GetMissionFailureCount(ctx, m.ID); n != 0 {
		t.Errorf("counted %d failures", n)
	}
	h.drainPendingMissions(ctx)
	h.tickControls(ctx)
	h.drainPendingMissions(ctx)
	if n := mac.count(protocol.MethodDispatchCommand); n != 1 {
		t.Fatalf("the next step started by itself after a stop: %d", n)
	}
	c, err := h.store.Control(ctx, m.ID)
	if err != nil || !strings.Contains(c.Detail, "停止") || strings.Contains(c.Detail, "失败") {
		t.Errorf("mission says %q %v", c.Detail, err)
	}
	p, err := h.progress(ctx)
	if err != nil || slices.ContainsFunc(p.Doing, func(i ProgressItem) bool { return i.Mission == m.ID }) {
		t.Errorf("still shown as being worked on: %+v %v", p.Doing, err)
	}
	chat(t, h, "继续", map[string]string{"thread_id": string(tid)})
	if next := mac.dispatched(2); !strings.Contains(next.UserPrompt, "再写正文") && !strings.Contains(next.UserPrompt, "继续") {
		t.Fatalf("resumed with %q", next.UserPrompt)
	}
}

// A change that is made by the end of a turn is tested next, unless the owner has
// pressed stop.
func TestStopHoldsTheCheckBack(t *testing.T) {
	for name, stop := range map[string]bool{"没点停止": false, "点了停止，它正好做完": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
			s.edit("login.go", "2")
			if stop {
				mustStop(t, s.h, tid, "正在停止")
			}
			s.ends(turn, "done")
			if stop {
				s.wants(mid, "等你", "review", "你停下了这一轮，login.go 改了还没有检查和提交。")
			} else {
				s.wants(mid, "正在做", "checking", "正在独立检查")
			}
		})
	}
}

func TestStopFromFeishu(t *testing.T) {
	mock := newMockFeishuOpenAPI(t)
	h, _ := setupFeishuLiveHub(t, mock, true)
	defer h.StopFeishu(context.Background())
	mac := newStopDevice(t, h, "mac")
	h.nodes.DisconnectNode("nod_test")
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	cards := func() string {
		var b strings.Builder
		for _, c := range mock.snapshotCalls() {
			b.WriteString(c.Body)
		}
		return b.String()
	}
	dm := func(id, text string) SendResult {
		t.Helper()
		r, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: id, ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner",
			MsgType: "text", Text: text, ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))})
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		return r
	}
	ends := func(n int) {
		t.Helper()
		mac.stopped(n)
		time.Sleep(100 * time.Millisecond)
		if strings.Contains(cards(), "已停止") {
			t.Fatal("card says stopped before the device does")
		}
		mac.killed(mac.dispatched(n))
		waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(cards(), "已停止") }, "card to say stopped")
		if strings.Contains(cards(), "signal: killed") {
			t.Fatal("card shows the signal")
		}
		mock.mu.Lock()
		mock.calls = nil
		mock.mu.Unlock()
	}
	tapped := func(tid domain.ThreadID) []byte {
		raw, _ := json.Marshal(map[string]any{"schema": "2.0", "header": map[string]any{"event_type": "card.action.trigger"},
			"event": map[string]any{"operator": map[string]any{"open_id": "ou_owner"}, "action": map[string]any{"value": map[string]any{"action": "interrupt", "thread_id": tid}}}})
		return raw
	}
	toast := func(d interface {
		Do(context.Context, []byte) (interface{}, error)
	}, tid domain.ThreadID) string {
		t.Helper()
		out, err := d.Do(t.Context(), tapped(tid))
		if err != nil {
			t.Fatal(err)
		}
		resp, _ := out.(*callback.CardActionTriggerResponse)
		if resp == nil || resp.Toast == nil {
			t.Fatalf("no toast: %+v", out)
		}
		return resp.Toast.Content
	}

	dm("om_1", "新任务，整理值班手册")
	mac.dispatched(1)
	dm("om_stop", "/stop")
	ends(1)

	tid := dm("om_2", "新任务，核对发布清单").ThreadID
	mac.dispatched(2)
	if got := toast(h.buildOpenLarkEventDispatcher(h.GetFeishuConfig(t.Context()), "ou_bot"), tid); !strings.Contains(got, "正在停止") {
		t.Fatalf("toast %q", got)
	}
	ends(2)

	cfg := h.GetFeishuConfig(t.Context())
	cfg.AppID = "second_bot"
	bot := secondBot(t, h, cfg, &fakeFeishuSender{})
	r, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{bot: bot, MessageID: "om_3", ChatID: "oc_bot", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "整理一下日志"})
	if err != nil {
		t.Fatal(err)
	}
	third := mac.dispatched(3)
	if got := toast(h.botDispatcher(cfg, "ou_bot2", bot), r.ThreadID); !strings.Contains(got, "正在停止") {
		t.Fatalf("bot toast %q", got)
	}
	if p := mac.stopped(3); p.SessionID != third.SessionID {
		t.Fatalf("bot card stopped %q, running is %q", p.SessionID, third.SessionID)
	}
}

func TestFeishuWordsMidTurnAreAnswered(t *testing.T) {
	mock := newMockFeishuOpenAPI(t)
	h, _ := setupFeishuLiveHub(t, mock, false)
	defer h.StopFeishu(context.Background())
	h.StartOutboxWorker(t.Context()) // sends what is done before its card is there
	defer h.StopOutboxWorker()
	mac := newStopDevice(t, h, "mac")
	h.nodes.DisconnectNode("nod_test")
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	binding := feishuOwnerBinding(h.GetFeishuConfig(t.Context()))
	ev := FeishuInboundEvent{MessageID: "om_1", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", ownerBinding: binding, Text: "新任务，整理值班手册里的联系人清单"}
	res, err := h.HandleFeishuInbound(t.Context(), ev)
	if err != nil {
		t.Fatal(err)
	}
	first := mac.dispatched(1)
	ev.MessageID, ev.Text = "om_2", "值班手册里的联系人清单先不要动排版"
	again, err := h.HandleFeishuInbound(t.Context(), ev)
	if err != nil {
		t.Fatal(err)
	}
	var body string
	for _, c := range mock.snapshotCalls() {
		if strings.Contains(c.Path, "om_2") {
			body += c.Body
		}
	}
	if again.ThreadID != res.ThreadID || !strings.Contains(body, "等它做完就发") {
		t.Fatalf("%+v (first %s)\n%s", again, res.ThreadID, body)
	}
	if n := mac.count(protocol.MethodSteerTurn) + mac.count(protocol.MethodDispatchCommand); n != 1 {
		t.Fatalf("%d messages reached the device", n)
	}
	mac.done(first)
	next := mac.dispatched(2)
	if next.UserPrompt != ev.Text {
		t.Fatalf("%q", next.UserPrompt)
	}
	mac.done(next)
	// The answer to the second sentence goes under the second sentence.
	waitForCondition(t, 5*time.Second, func() bool {
		row, err := h.store.OutboxByKey(t.Context(), "feishu-reply-om_2")
		var said string
		for _, c := range mock.snapshotCalls() {
			said += c.Body
		}
		return err == nil && row.Status == "sent" && strings.Contains(said, "做完了：值班手册里的联系人清单先不要动排版")
	}, "the answer to the sentence that waited")
}

// What a sentence means is not decided by the words in it. Until something
// that understands them does, these reach the executor like any other.
func TestNoSentenceIsTakenForAStop(t *testing.T) {
	for _, text := range []string{"停一下", "stop", "全部停下", "不用做了", "停了？", "先别停", "停掉 nginx 服务", "/stop 是做什么的"} {
		h, mac := ownerDesk(t)
		chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
		mac.dispatched(1)
		chat(t, h, text, map[string]string{"harness": "cc"})
		mac.dispatched(2)
		if n := mac.count(protocol.MethodInterruptTurn); n != 0 {
			t.Errorf("%q stopped the work", text)
		}
	}
}

// ownerDesk is the owner's Alex with one device that works until it is stopped,
// reachable from the page, from the owner's domain and from Feishu.
func ownerDesk(t *testing.T) (*Hub, *stopDevice) {
	t.Helper()
	h, _ := setupFeishuLiveHub(t, newMockFeishuOpenAPI(t), true)
	t.Cleanup(func() { h.StopFeishu(context.Background()) })
	h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	h.nodes.DisconnectNode("nod_test")
	mac := newStopDevice(t, h, "mac")
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return h, mac
}

func threadCount(t *testing.T, h *Hub) int { t.Helper(); return len(everyThread(t, h)) }

// everyThread has those of groups among them, which nobody sees unless he asks.
func everyThread(t *testing.T, h *Hub) []domain.Thread {
	t.Helper()
	page, err := h.store.ListThreadPage(t.Context(), store.ThreadFilter{Groups: store.GroupsToo, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return page.Threads
}

func TestStopCommandStopsTheWork(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			if res := tell(t, h, "", "/stop"); res.SessionID != "" || res.StatusText != "现在没有在跑的任务。" {
				t.Fatalf("with nothing running: %+v", res)
			}
			work := tell(t, h, "", "停掉 nginx 服务")
			cmd := mac.dispatched(1)
			before := threadCount(t, h)
			res := tell(t, h, "", "/stop")
			if res.ThreadID != work.ThreadID || res.SessionID != "" || !strings.Contains(res.StatusText, "停掉 nginx 服务") || !strings.Contains(res.StatusText, "正在停止") {
				t.Fatalf("%+v", res)
			}
			if p := mac.stopped(1); p.SessionID != cmd.SessionID {
				t.Fatalf("stopped %s, running is %s", p.SessionID, cmd.SessionID)
			}
			mac.killed(cmd)
			if v := openThread(t, h, work.ThreadID); v.Thread.Status != "interrupted" || !strings.Contains(v.said(), "user: /stop") {
				t.Fatalf("%s\n%s", v.Thread.Status, v.said())
			}
			if n := threadCount(t, h); n != before {
				t.Fatalf("%d conversations, there were %d", n, before)
			}
			if n := mac.count(protocol.MethodDispatchCommand); n != 1 {
				t.Fatalf("the model was asked %d times", n)
			}
		})
	}
}

// With two at work Alex cannot know which one is meant, and stopping the wrong
// one costs more than a click.
func TestStopCommandWithTwoAtWorkAsksWhich(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
			b := chat(t, h, "核对发布清单", map[string]string{"harness": "cc"})
			mac.dispatched(2)
			if a.ThreadID == b.ThreadID {
				t.Fatal("one conversation")
			}
			res := tell(t, h, "", "/stop")
			for _, want := range []string{"2 件在跑", "都没有停", "整理值班手册", "核对发布清单", "/c/" + string(a.ThreadID), "/c/" + string(b.ThreadID)} {
				if !strings.Contains(res.StatusText, want) {
					t.Errorf("no %q in %s", want, res.StatusText)
				}
			}
			time.Sleep(50 * time.Millisecond)
			if n := mac.count(protocol.MethodInterruptTurn); n != 0 {
				t.Errorf("%d were stopped", n)
			}
		})
	}
}

// In a conversation the command means that one, whatever else runs.
func TestStopCommandInAConversationMeansThatOne(t *testing.T) {
	for _, name := range []string{"本机", "域名"} {
		t.Run(name, func(t *testing.T) {
			tell := ownerEntries[name]
			h, mac := ownerDesk(t)
			a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
			first := mac.dispatched(1)
			b := chat(t, h, "核对发布清单", map[string]string{"harness": "cc"})
			second := mac.dispatched(2)
			if res := tell(t, h, b.ThreadID, "/stop"); res.ThreadID != b.ThreadID || res.StatusText == "" || strings.Contains(res.StatusText, "停的是") {
				t.Fatalf("%+v", res)
			}
			if p := mac.stopped(1); p.SessionID != second.SessionID {
				t.Fatalf("stopped %s, want %s", p.SessionID, second.SessionID)
			}
			mac.killed(second)
			mac.event(first.SessionID, protocol.EventSessionCompleted, ending(first, map[string]any{}))
			if res := tell(t, h, a.ThreadID, "/stop"); res.ThreadID != a.ThreadID || res.StatusText != "现在没有在跑的任务。" {
				t.Fatalf("at rest: %+v", res)
			}
			if n := mac.count(protocol.MethodDispatchCommand); n != 2 {
				t.Fatalf("the model was asked %d times", n)
			}
		})
	}
}

// What the owner began on the page is theirs in Feishu too: stop it from the
// phone, change your mind, and go on in the same conversation.
func TestStoppedFromFeishuGoesOnInFeishu(t *testing.T) {
	h, mac := ownerDesk(t)
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-1"})
	if got := sayInFeishu(t, h, "", "/stop"); got.ThreadID != res.ThreadID || !strings.Contains(got.StatusText, "整理值班手册") {
		t.Fatalf("%+v", got)
	}
	mac.stopped(1)
	mac.killed(cmd)
	if got := sayInFeishu(t, h, "", "继续"); got.ThreadID != res.ThreadID {
		t.Fatalf("went on in %s (%s), want %s", got.ThreadID, got.RouteReason, res.ThreadID)
	}
	if next := mac.dispatched(2); next.SessionID != cmd.SessionID || next.ResumeRef != "cli-1" || next.PermissionMode != cmd.PermissionMode {
		t.Fatalf("went on as %s with %q under %s, want %s with its memory under %s", next.SessionID, next.ResumeRef, next.PermissionMode, cmd.SessionID, cmd.PermissionMode)
	}
}

// The Hub forgets nothing about what runs when it starts again.
func TestStopFromFeishuAfterARestart(t *testing.T) {
	h, mac := ownerDesk(t)
	res := sayInFeishu(t, h, "", "新任务，整理值班手册")
	cmd := mac.dispatched(1)
	h.StopFeishu(context.Background())
	mac.drop()
	next := New(h.store, h.vault, h.cfg)
	next.SetFeishuClient(h.getFeishuClient(t.Context()))
	t.Cleanup(func() { next.StopFeishu(context.Background()) })
	if _, err := next.RecoverMissionMailboxes(t.Context()); err != nil {
		t.Fatal(err)
	}
	mac.serve(next)
	mac.connect(cmd.SessionID)
	if got := sayInFeishu(t, next, "", "/stop"); got.ThreadID != res.ThreadID || !strings.Contains(got.StatusText, "整理值班手册") {
		t.Fatalf("%+v", got)
	}
	if p := mac.stopped(1); p.SessionID != cmd.SessionID {
		t.Fatalf("stopped %s, running is %s", p.SessionID, cmd.SessionID)
	}
}

// feishuDesk is ownerDesk with what Feishu was sent.
func feishuDesk(t *testing.T) (*Hub, *stopDevice, *mockFeishuOpenAPI) {
	t.Helper()
	mock := newMockFeishuOpenAPI(t)
	h, _ := setupFeishuLiveHub(t, mock, true)
	t.Cleanup(func() { h.StopFeishu(context.Background()) })
	h.nodes.DisconnectNode("nod_test")
	return h, newStopDevice(t, h, "mac"), mock
}

func tellFeishu(t *testing.T, h *Hub, id, text string) SendResult {
	t.Helper()
	res, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: id, ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: text,
		ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))})
	if err != nil {
		t.Fatal(text, err)
	}
	return res
}

func rebootHub(t *testing.T, h *Hub, mac *stopDevice, active ...domain.SessionID) *Hub {
	t.Helper()
	h.StopFeishu(context.Background())
	mac.drop()
	next := New(h.store, h.vault, h.cfg)
	next.feishuLive.tick = h.feishuLive.tick
	next.SetFeishuClient(h.getFeishuClient(t.Context()))
	t.Cleanup(func() { next.StopFeishu(context.Background()) })
	if _, err := next.RecoverMissionMailboxes(t.Context()); err != nil {
		t.Fatal(err)
	}
	mac.serve(next)
	mac.connect(active...)
	return next
}

// The first executor is out of quota and the second does the work. Its answer
// used to stay on the page, under a card in Feishu that says it failed: always
// when the card was there only after the second one had begun.
func TestFeishuGetsTheAnswerOfWhoeverTookOver(t *testing.T) {
	const early, late, answered, done, restarted = "卡片先在", "接手后才有卡片", "回答后才有卡片", "做完后才有卡片", "接手时总台重启"
	for _, when := range []string{early, late, answered, done, restarted} {
		t.Run(when, func(t *testing.T) {
			h, mac, mock := feishuDesk(t)
			if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "agy"}}, "is_default": true}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			ev := FeishuInboundEvent{MessageID: "om_work", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "统计支付服务的慢查询"}
			var res SendResult
			if when == early {
				tellFeishu(t, h, ev.MessageID, ev.Text)
			} else {
				res = chat(t, h, ev.Text, map[string]string{"harness": "", "tier": "workhorse"})
			}
			first := mac.dispatched(1)
			mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
			second := mac.dispatched(2)
			if second.Harness == first.Harness {
				t.Fatalf("nobody took over: %+v", second)
			}
			waitForCondition(t, 5*time.Second, func() bool { return !isEnding(h, first.ThreadID) }, "the first one to be settled")
			all := func() string {
				var b strings.Builder
				for _, c := range mock.snapshotCalls() {
					b.WriteString(c.Body)
				}
				return b.String()
			}
			answer := func() {
				mac.event(second.SessionID, protocol.EventAssistantMessage, ending(second, map[string]any{"text": "慢查询有三条"}))
				waitForCondition(t, 5*time.Second, func() bool {
					list, _ := h.store.ListMessages(t.Context(), first.ThreadID, 50)
					return slices.ContainsFunc(list, func(m domain.Message) bool { return m.Content == "慢查询有三条" })
				}, "the answer to be kept")
			}
			finish := func() {
				mac.event(second.SessionID, protocol.EventSessionCompleted, ending(second, map[string]any{}))
				waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), first.ThreadID) }, "the second one to be done")
			}
			if when == answered || when == done {
				answer()
			}
			if when == done {
				finish()
			}
			if when != early { // the first one hit its limit before Alex got to show anything
				cfg := h.GetFeishuConfig(t.Context())
				r, err := takeFeishuReply(t.Context(), h, cfg, feishuOwnerBinding(cfg), ev)
				if err != nil {
					t.Fatal(err)
				}
				if when == restarted {
					r.link(t.Context(), res)
					joinTurn(t.Context(), h, r.id, res)
					h = rebootHub(t, h, mac, second.SessionID)
					h.StartOutboxWorker(t.Context())
				} else {
					r.follow(t.Context(), cfg, res)
				}
				if when != done {
					waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(all(), "OnIt") }, "the message to be marked as taken up")
				}
			}
			if when != answered && when != done {
				answer()
			}
			if when != done {
				finish()
			}
			waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(all(), "慢查询有三条") }, "the answer to reach Feishu")
			if text := all(); strings.Contains(text, "ERROR") || strings.Contains(text, "没做完") {
				t.Error("the message was marked as failed on the way")
			}
		})
	}
}

// The card has read which turn it shows, and waits because the end of that turn is
// being recorded. If another executor has it by the time that is done, the turn has
// not failed. If nobody took it over, it has.
func TestFeishuCardLooksAgainWhoHasItsTurn(t *testing.T) {
	for _, tc := range []struct {
		name       string
		candidates []map[string]string
		mark, says string
	}{
		{"别的执行器接手", []map[string]string{{"harness": "cc"}, {"harness": "agy"}}, "DONE", "慢查询有三条"},
		{"没人能接手", []map[string]string{{"harness": "cc"}}, "ERROR", "执行失败"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, mac, mock := feishuDesk(t)
			if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": tc.candidates, "is_default": true}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			ev := FeishuInboundEvent{MessageID: "om_work", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "统计支付服务的慢查询"}
			res := chat(t, h, ev.Text, map[string]string{"harness": "", "tier": "workhorse"})
			first := mac.dispatched(1)
			recording := func(n int) {
				h.mu.Lock()
				defer h.mu.Unlock()
				h.ending.now[res.ThreadID] += n
			}
			recording(1)
			cfg := h.GetFeishuConfig(t.Context())
			r, err := takeFeishuReply(t.Context(), h, cfg, feishuOwnerBinding(cfg), ev)
			if err != nil {
				t.Fatal(err)
			}
			r.follow(t.Context(), cfg, res)
			waitForCondition(t, 5*time.Second, func() bool { // what it has read of its turn is old from here on
				stacks := make([]byte, 1<<22)
				stacks = stacks[:runtime.Stack(stacks, true)]
				return slices.ContainsFunc(strings.Split(string(stacks), "\n\n"), func(one string) bool {
					return strings.Contains(one, "runTurn(") && strings.Contains(one, "hub.openTurn(")
				})
			}, "the card to wait for the end of its turn")
			mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
			if len(tc.candidates) == 1 {
				waitForCondition(t, 5*time.Second, func() bool {
					live, err := h.store.LiveTurns(t.Context(), res.ThreadID)
					return err == nil && len(live) == 0
				}, "the turn to fail")
				recording(-1)
			} else {
				second := mac.dispatched(2)
				waitForCondition(t, 5*time.Second, func() bool { return h.feishuLive.running(second.SessionID) != nil }, "the card to go with the turn")
				recording(-1)
				mac.answers(second, tc.says)
			}
			waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_work") == tc.mark }, "the message to be marked "+tc.mark)
			waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_work"), tc.says) }, "the card to say it")
			if got := mock.under("om_work"); tc.mark == "DONE" && (strings.Contains(got, "执行失败") || strings.Contains(got, "没做完")) {
				t.Errorf("%q", got)
			}
		})
	}
}

// It looks whether its turn ended just while that end is written down and the
// next executor takes over. The message was marked as failed, for good if the
// answer came quickly.
func TestATurnTakenOverMeanwhileHasNotEnded(t *testing.T) {
	h, mac, _ := feishuDesk(t)
	res := tellFeishu(t, h, "om_work", "统计支付服务的慢查询")
	mac.dispatched(1)
	live, _, err := turnOf(t.Context(), h, res.SessionID, false)
	if err != nil {
		t.Fatal(err)
	}
	var row domain.OutboxID
	if err := h.store.Reader().QueryRowContext(t.Context(), `SELECT id FROM outbox WHERE idempotency_key='feishu-reply-om_work'`).Scan(&row); err != nil {
		t.Fatal(err)
	}
	before, err := h.store.AppendMessage(t.Context(), domain.Message{ChatID: res.ChatID, ThreadID: res.ThreadID, SenderType: "user", Direction: "inbound", Content: "前一个执行器那一轮"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.PatchOutbox(t.Context(), row, OutboxPayload{Shown: feishu.Shown{Turn: before.ID}}); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.ending.now[res.ThreadID]++
	h.mu.Unlock()
	looked := make(chan string, 1)
	go func() {
		_, words, _ := endedUnseen(t.Context(), h, &feishuLiveTurn{ctx: t.Context(), outboxID: row, threadID: res.ThreadID})
		looked <- words
	}()
	time.Sleep(50 * time.Millisecond)
	if _, err := h.store.PatchOutbox(t.Context(), row, OutboxPayload{Shown: feishu.Shown{Turn: live.ID}}); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	delete(h.ending.now, res.ThreadID)
	h.mu.Unlock()
	if words := <-looked; words != "" {
		t.Fatalf("the message is told that it ended: %q", words)
	}
}

// An executor at its limit can be done before its card is up. The card must not
// report that as the end, because the answer of the next one goes on it.
func TestFeishuCardWaitsForWhoeverTookOver(t *testing.T) {
	h, mac, _ := feishuDesk(t)
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	res := tellFeishu(t, h, "om_work", "统计支付服务的慢查询")
	first := mac.dispatched(1)
	card := h.feishuLive.findTurn(res.ThreadID, first.SessionID)
	recording := func(n int) {
		h.mu.Lock()
		h.ending.now[res.ThreadID] += n
		h.mu.Unlock()
	}
	recording(1)
	ended := make(chan string, 1)
	go func() {
		_, words, _ := endedUnseen(t.Context(), h, card)
		ended <- words
	}()
	time.Sleep(50 * time.Millisecond)
	mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
	if second := mac.dispatched(2); second.Harness == first.Harness {
		t.Fatalf("nobody took over: %+v", second)
	}
	recording(-1)
	if words := <-ended; words != "" {
		t.Fatalf("the card would end with %q", words)
	}
}

// Alex looks at how a turn ended while that is still being written down. If another
// executor has gone on with it by then, it did not end. If nobody has, it failed.
func TestFeishuSaysThatItFailedOnlyIfNobodyTookOver(t *testing.T) {
	for _, taken := range []bool{true, false} {
		t.Run(fmt.Sprint("taken over ", taken), func(t *testing.T) {
			h, mac, _ := feishuDesk(t)
			who := []map[string]string{{"harness": "cc"}, {"harness": "agy"}}
			if !taken {
				who = who[:1]
			}
			if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": who, "is_default": true}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			res := tellFeishu(t, h, "om_work", "统计慢查询")
			first := mac.dispatched(1)
			card := h.feishuLive.findTurn(res.ThreadID, first.SessionID)
			goesBy := func(id domain.SessionID) domain.SessionID {
				h.feishuLive.mu.Lock()
				defer h.feishuLive.mu.Unlock()
				card.mu.Lock()
				defer card.mu.Unlock()
				card.sessionID = cmp.Or(id, card.sessionID)
				return card.sessionID
			}
			winding := func(n int) {
				h.mu.Lock()
				defer h.mu.Unlock()
				h.ending.now[res.ThreadID] += n
			}
			mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
			now := first.SessionID
			if taken {
				now = mac.dispatched(2).SessionID
			}
			waitForCondition(t, 3*time.Second, func() bool { return !isEnding(h, res.ThreadID) }, "the end to be recorded")
			goesBy(first.SessionID) // it has not heard of the second one
			winding(1)
			type end struct {
				words string
				state feishu.TurnState
			}
			got := make(chan end, 1)
			go func() {
				_, words, state := endedUnseen(t.Context(), h, card)
				got <- end{words, state}
			}()
			select {
			case e := <-got:
				t.Fatalf("the end is not recorded yet: %+v", e)
			case <-time.After(150 * time.Millisecond):
			}
			winding(-1)
			if e := <-got; taken && e.words != "" || !taken && (e.state != feishu.TurnStateFailed || !strings.Contains(e.words, "没做完")) {
				t.Errorf("%+v", e)
			}
			if by := goesBy(""); by != now {
				t.Errorf("the card goes by %s, want %s", by, now)
			}
		})
	}
}

// Each answer belongs under the message that asked for it, however often the
// Hub started again in between.
func TestFeishuAnswersTheRightMessageAfterRestarts(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	res := tellFeishu(t, h, "om_a", "统计支付服务的慢查询")
	first := mac.dispatched(1)
	mac.event(first.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": first.CommandID, "cli_session_ref": "cli-1"})
	h = rebootHub(t, h, mac, first.SessionID)
	mustStop(t, h, res.ThreadID, "正在停止")
	mac.stopped(1)
	mac.killed(first)
	tellFeishu(t, h, "om_b", "继续")
	second := mac.dispatched(2)
	h = rebootHub(t, h, mac, second.SessionID)
	mac.event(second.SessionID, protocol.EventAssistantMessage, ending(second, map[string]any{"text": "慢查询有三条"}))
	mac.event(second.SessionID, protocol.EventSessionCompleted, ending(second, map[string]any{}))
	if _, err := h.DrainOutboxOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"om_a": "已停止", "om_b": "慢查询有三条"} {
		if got := mock.under(id); !strings.Contains(got, want) {
			t.Errorf("under %s: %q, want %q", id, got, want)
		}
	}
	if rows, err := h.store.ListOutbox(t.Context(), "pending"); err != nil || len(rows) != 0 {
		t.Errorf("still unanswered: %+v %v", rows, err)
	}
}

// "重试" on a failed card is the same work once more: same program, model and
// permission, and what was said before.
func TestRetryFromFeishuKeepsThePageSettings(t *testing.T) {
	h, mac, _ := feishuDesk(t)
	h.StartOutboxWorker(t.Context()) // follows the stop to its end
	t.Cleanup(h.StopOutboxWorker)
	res := chat(t, h, "看看支付服务的慢查询", map[string]string{"harness": "cc", "model": "opus", "permission_mode": "plan"})
	first := mac.dispatched(1)
	mac.event(first.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": first.CommandID, "cli_session_ref": "cli-1"})
	if got := tellFeishu(t, h, "om_stop", "/stop"); got.ThreadID != res.ThreadID {
		t.Fatalf("%+v", got)
	}
	mac.stopped(1)
	mac.killed(first)
	tellFeishu(t, h, "om_go", "继续")
	second := mac.dispatched(2)
	mac.event(second.SessionID, protocol.EventSessionError, ending(second, map[string]any{"error_class": domain.ErrAPI5xx, "message": "503"}))
	resp, err := h.handleFeishuCardAction(t.Context(), &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "ou_owner"},
		Action:   &callback.CallBackAction{Value: map[string]any{"action": "retry", "thread_id": string(res.ThreadID), "reply": string(must(h.store.OutboxByKey(t.Context(), "feishu-reply-om_go")).ID)}},
		Context:  &callback.Context{OpenMessageID: "om_card", OpenChatID: "oc_dm"},
	}})
	if err != nil || resp.Toast == nil || resp.Toast.Type != "success" {
		t.Fatalf("%+v %v", resp, err)
	}
	if third := mac.dispatched(3); third.SessionID != first.SessionID || third.ResumeRef != "cli-1" || third.PermissionMode != domain.PermPlan || third.Model != "opus" {
		t.Fatalf("tried again as %s with %q, %s, %s", third.SessionID, third.ResumeRef, third.PermissionMode, third.Model)
	}
	// Said under the message in Feishu, so no second card about the same failure.
	mac.event(first.SessionID, protocol.EventSessionError, ending(mac.dispatched(3), map[string]any{"error_class": domain.ErrAPI5xx, "message": "503"}))
	waitForCondition(t, 5*time.Second, func() bool { return len(must(h.store.ListOutbox(t.Context(), "sent"))) >= 3 }, "all replies to go out")
	setTestNow(h, time.Now().Add(2*time.Minute))
	list, err := stoppedTurns(t.Context(), h, time.Time{})
	if err != nil || len(list) != 1 || list[0].known == "" {
		t.Fatalf("would tell the owner twice: %+v %v", list, err)
	}
}

// cardWords reads the texts of a card, which a request carries as JSON in a string.
func cardWords(v any) string {
	var out []string
	switch v := v.(type) {
	case string:
		var inner any
		if json.Unmarshal([]byte(v), &inner) != nil {
			return v
		}
		return cardWords(inner)
	case []any:
		for _, item := range v {
			out = append(out, cardWords(item))
		}
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(v)) {
			out = append(out, cardWords(v[key]))
		}
	}
	return strings.Join(out, "\n")
}

// Half an answer looks like a whole one unless something says that the owner
// stopped it. Feishu says it in the words of the page, with the process shown
// or not, and does not tick the message off as done.
func TestFeishuSaysThatAnAnswerWasStopped(t *testing.T) {
	const half, whole = "已停止。", "手册分三章，第二章是值班表"
	for _, shows := range []bool{false, true} {
		for _, tc := range []struct {
			name, want string
			end        func(mac *stopDevice, cmd protocol.DispatchCommandParams)
		}{
			{"停在代码里", "```\n\n> " + half, func(mac *stopDevice, cmd protocol.DispatchCommandParams) {
				mac.event(cmd.SessionID, protocol.EventAssistantDelta, map[string]any{"command_id": cmd.CommandID, "text": "章这样查：\n```sh\ncat rota"})
				mac.killed(cmd)
			}},
			{"停在半截", half, func(mac *stopDevice, cmd protocol.DispatchCommandParams) { mac.killed(cmd) }},
			{"停止撞上做完", whole, func(mac *stopDevice, cmd protocol.DispatchCommandParams) { mac.answers(cmd, whole) }},
		} {
			t.Run(tc.name+map[bool]string{true: "，显示过程", false: "，只回结果"}[shows], func(t *testing.T) {
				mock := newMockFeishuOpenAPI(t)
				h, _ := setupFeishuLiveHub(t, mock, shows)
				h.nodes.DisconnectNode("nod_test")
				if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}}, "is_default": true}, nil); w.Code != 200 {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
				mac := newStopDevice(t, h, "mac")
				res := tellFeishu(t, h, "om_ask", "新任务，整理值班手册")
				cmd := mac.dispatched(1)
				mac.works(cmd, "cli-mac")
				mac.event(cmd.SessionID, protocol.EventAssistantDelta, map[string]any{"command_id": cmd.CommandID, "text": "手册分三章，第二"})
				mustStop(t, h, res.ThreadID, "正在停止")
				tc.end(mac, cmd)
				shown := func() (last string) {
					for _, c := range mock.snapshotCalls() {
						if words := cardWords(c.Body); strings.Contains(words, "手册分三章，第二") {
							last = words
						}
					}
					return last
				}
				waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(shown(), tc.want) }, "the reply to say so, not "+shown())
				h.StopFeishu(context.Background()) // waits for the last reaction
				_, marks := mock.repliesTo("om_ask")
				ticked, off := strings.Contains(strings.Join(marks, ""), "DONE"), mock.countPathContains("/om_ask/reactions/", http.MethodDelete)
				if tc.want == whole {
					if !ticked || off != len(marks)-1 || strings.Contains(shown(), "停止") {
						t.Fatalf("marked with %q, %d taken off, card says\n%s", marks, off, shown())
					}
					if v := openThread(t, h, res.ThreadID); !strings.HasSuffix(v.said(), "assistant: "+whole) {
						t.Fatalf("the page says\n%s", v.said())
					}
					return
				}
				if len(marks) == 0 || ticked || off != len(marks) {
					t.Fatalf("marked with %q, %d taken off", marks, off)
				}
				if v := openThread(t, h, res.ThreadID); !strings.HasSuffix(v.said(), "system: "+strings.TrimPrefix(tc.want, "```\n\n> ")) {
					t.Fatalf("the page says\n%s", v.said())
				}
			})
		}
	}
}
