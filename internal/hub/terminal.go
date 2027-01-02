package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/sync/singleflight"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const (
	ticketFor      = 30 * time.Second
	terminalProto  = "alex.terminal"
	terminalTicket = "alex.ticket."
	terminalPing   = 20 * time.Second
	// maxUndrawn is more than a device sends ahead, see protocol.TerminalWindow.
	maxUndrawn = 4 * protocol.TerminalWindow
)

// terminals is what the Hub knows of those on the devices, and the pages that show one.
// Nothing of what is typed or written there is stored or logged.
type terminals struct {
	opening singleflight.Group

	mu      sync.Mutex
	on      map[domain.NodeID]map[string]protocol.TerminalInfo
	pages   map[string]*terminalPage // by terminal, the last one that came
	tickets map[string]terminalPass
}

type terminalPass struct {
	id    string
	node  domain.NodeID
	until time.Time
}

type terminalPage struct {
	viewer string
	node   domain.NodeID
	come   chan struct{} // something is there, or it is over

	mu     sync.Mutex
	frames []protocol.TerminalFrame
	bytes  int
	over   string // why, for the page
}

func newTerminals() *terminals {
	return &terminals{on: map[domain.NodeID]map[string]protocol.TerminalInfo{}, pages: map[string]*terminalPage{}, tickets: map[string]terminalPass{}}
}

func (p *terminalPage) give(f protocol.TerminalFrame) {
	p.mu.Lock()
	if p.bytes += len(f.Data); p.bytes > maxUndrawn {
		p.over = "behind"
	} else {
		p.frames = append(p.frames, f)
	}
	p.mu.Unlock()
	p.wake()
}

func (p *terminalPage) end(why string) {
	p.mu.Lock()
	if p.over == "" {
		p.over = why
	}
	p.mu.Unlock()
	p.wake()
}

func (p *terminalPage) wake() {
	select {
	case p.come <- struct{}{}:
	default:
	}
}

func (p *terminalPage) take() (frames []protocol.TerminalFrame, over string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	frames, p.frames, p.bytes = p.frames, nil, 0
	return frames, p.over
}

// registered takes a device's own word for which terminals it has.
func (t *terminals) registered(node domain.NodeID, list []protocol.TerminalInfo) {
	all := make(map[string]protocol.TerminalInfo, len(list))
	for _, info := range list {
		all[info.ID] = info
	}
	t.mu.Lock()
	t.on[node] = all
	t.mu.Unlock()
}

func (t *terminals) add(node domain.NodeID, info protocol.TerminalInfo) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.on[node] == nil {
		t.on[node] = map[string]protocol.TerminalInfo{}
	}
	t.on[node][info.ID] = info
}

func (t *terminals) gone(node domain.NodeID, id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.on[node], id)
}

// away ends what pages show of a device that is no longer connected. The terminals
// themselves go on, and the page comes back to them.
func (t *terminals) away(node domain.NodeID) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.on, node)
	for _, p := range t.pages {
		if p.node == node {
			p.end("away")
		}
	}
}

func (t *terminals) of(node domain.NodeID, sid domain.SessionID) (list []protocol.TerminalInfo) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, info := range t.on[node] {
		if info.SessionID == sid {
			list = append(list, info)
		}
	}
	return list
}

func (t *terminals) find(id string) (domain.NodeID, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for node, all := range t.on {
		if _, ok := all[id]; ok {
			return node, true
		}
	}
	return "", false
}

// written comes from a device, in the loop that reads its connection.
func (t *terminals) written(node domain.NodeID, raw json.RawMessage) {
	var f protocol.TerminalFrame
	if json.Unmarshal(raw, &f) != nil {
		return
	}
	t.mu.Lock()
	p := t.pages[f.ID]
	t.mu.Unlock()
	if p != nil && p.node == node && p.viewer == f.Viewer {
		p.give(f)
	}
}

func (t *terminals) pass(node domain.NodeID, id string, now time.Time) (string, error) {
	token, err := randomPrefixedToken("t_")
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for old, pass := range t.tickets {
		if now.After(pass.until) {
			delete(t.tickets, old)
		}
	}
	t.tickets[token] = terminalPass{id: id, node: node, until: now.Add(ticketFor)}
	return token, nil
}

func (t *terminals) enter(id, token string, now time.Time) (*terminalPage, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	pass, ok := t.tickets[token]
	delete(t.tickets, token)
	if !ok || pass.id != id || now.After(pass.until) {
		return nil, false
	}
	if old := t.pages[id]; old != nil {
		old.end("taken")
	}
	p := &terminalPage{viewer: string(domain.NewID("view")), node: pass.node, come: make(chan struct{}, 1)}
	t.pages[id] = p
	return p, true
}

func (t *terminals) leave(id string, p *terminalPage) (last bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pages[id] != p {
		return false
	}
	delete(t.pages, id)
	return true
}

// frame sends to a device what a page has to say. There is no answer to it.
func (nh *NodeHub) frame(ctx context.Context, node domain.NodeID, f protocol.TerminalFrame) error {
	nc := nh.conn(node)
	if nc == nil {
		return errNodeOffline
	}
	raw, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return nc.send(ctx, protocol.WireMessage{Method: protocol.MethodTerminalFrame, Params: raw})
}

// terminalAccess says whether the page can offer a terminal on a device: open, closed
// by its grant, old, or away.
func (nh *NodeHub) terminalAccess(node domain.NodeID) string {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	switch nc := nh.conns[node]; {
	case nc == nil:
		return "away"
	case nc.terminal == "":
		return "old"
	default:
		return nc.terminal
	}
}

func webTerminalRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/threads/{thread}/terminal", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID    string `json:"id"` // back to one that was open, and never open another
			Shell bool   `json:"shell"`
			Cols  int    `json:"cols"`
			Rows  int    `json:"rows"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		if body.ID != "" {
			res, status, err := backToTerminal(r.Context(), h, domain.ThreadID(r.PathValue("thread")), body.ID)
			if err != nil {
				http.Error(w, err.Error(), status)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, res)
			return
		}
		res, err := openTerminal(context.WithoutCancel(r.Context()), h, domain.ThreadID(r.PathValue("thread")), protocol.TerminalOpen{
			TerminalInfo: protocol.TerminalInfo{Shell: body.Shell}, Cols: body.Cols, Rows: body.Rows,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, res)
	})
	mux.HandleFunc("POST /api/v1/terminals/{terminal}/end", func(w http.ResponseWriter, r *http.Request) {
		if err := endTerminal(context.WithoutCancel(r.Context()), h, r.PathValue("terminal")); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{})
	})
	// A browser cannot add a header here, so this GET is let in by the ticket alone. That
	// was given out a moment ago, once, behind the door of the request above.
	mux.HandleFunc("GET /api/v1/terminals/{terminal}/stream", func(w http.ResponseWriter, r *http.Request) {
		streamTerminal(h, w, r, r.PathValue("terminal"))
	})
}

type openedTerminal struct {
	ID       string `json:"id,omitempty"`
	Ticket   string `json:"ticket,omitempty"`
	Stopping bool   `json:"stopping,omitempty"` // the turn that ran has not ended yet, ask again
}

func backToTerminal(ctx context.Context, h *Hub, tid domain.ThreadID, id string) (res openedTerminal, status int, err error) {
	last, err := h.store.GetLatestSessionByThread(ctx, tid)
	if err != nil {
		return res, http.StatusNotFound, err
	}
	node, ok := h.nodes.terminals.find(id)
	switch {
	case !ok && !h.nodes.IsOnline(last.NodeID):
		return res, http.StatusServiceUnavailable, say.Errorf("这台设备现在不在线，连上后再打开")
	case !ok:
		return res, http.StatusGone, say.Errorf("这个终端已经结束了")
	}
	res.ID = id
	res.Ticket, err = h.nodes.terminals.pass(node, id, time.Now())
	return res, http.StatusInternalServerError, err
}

// openTerminal finds the terminal of a conversation or opens one. The one that goes on
// with the conversation takes it over first, and that stops the turn that runs.
func openTerminal(ctx context.Context, h *Hub, tid domain.ThreadID, p protocol.TerminalOpen) (openedTerminal, error) {
	kind := "conversation "
	if p.Shell {
		kind = "shell "
	}
	got, err, _ := h.nodes.terminals.opening.Do(kind+string(tid), func() (any, error) {
		last, err := h.store.GetLatestSessionByThread(ctx, tid)
		if err != nil {
			return openedTerminal{}, say.Errorf("这条对话还没有开始，没有可以打开的目录")
		}
		sess, err := goesOnIn(ctx, h, SendRequest{by: speaker{Name: theOwner}}, last)
		if err != nil {
			return openedTerminal{}, err
		}
		for _, info := range h.nodes.terminals.of(sess.NodeID, sess.ID) {
			if info.Shell == p.Shell {
				return openedTerminal{ID: info.ID}, nil
			}
		}
		switch h.nodes.terminalAccess(sess.NodeID) {
		case "away":
			return openedTerminal{}, say.Errorf("这台设备现在不在线，连上后再打开")
		case "old":
			return openedTerminal{}, errOldDevice
		case protocol.TerminalsClosed:
			return openedTerminal{}, say.Errorf("这台设备限定了工作目录，没有开放网页终端")
		}
		was := sess.Status
		if !p.Shell {
			if !strings.Contains(sess.CLIResumeCmd, " node resume ") {
				return openedTerminal{}, say.Errorf("这个执行器的对话还不能在网页终端里接着做")
			}
			if sess, err = h.DetachSession(ctx, sess.ID, "web terminal"); err != nil {
				return openedTerminal{}, err
			}
			turns, err := h.store.LiveTurns(ctx, tid)
			if err != nil {
				return openedTerminal{}, err
			}
			for _, turn := range turns {
				if turn.State == "sent" && turn.Item.SessionID == sess.ID {
					return openedTerminal{Stopping: true}, nil
				}
			}
		}
		p.ID, p.SessionID, p.Dir = string(domain.NewID("term")), sess.ID, sess.CWD
		if sess.WorktreePath != "" {
			p.Dir = sess.WorktreePath
		}
		raw, err := h.nodes.callRPC(ctx, sess.NodeID, protocol.MethodTerminalOpen, p, 25*time.Second)
		if err != nil {
			if !p.Shell && was != domain.SessionDetachedExternal {
				_, _ = handBack(ctx, h, sess.ID)
			}
			var said *protocol.WireError
			if errors.As(err, &said) && said.Ours {
				err = said
			}
			return openedTerminal{}, err
		}
		info := p.TerminalInfo
		_ = json.Unmarshal(raw, &info)
		h.nodes.terminals.add(sess.NodeID, info)
		deviceLog.Printf("the owner opened terminal %s of %s on %q (shell=%v)", info.ID, sess.ID, sess.NodeID, p.Shell)
		h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
		return openedTerminal{ID: info.ID}, nil
	})
	res := got.(openedTerminal)
	if err != nil || res.ID == "" {
		return res, err
	}
	node, ok := h.nodes.terminals.find(res.ID)
	if !ok {
		return res, say.Errorf("终端刚刚结束了，请重新打开")
	}
	res.Ticket, err = h.nodes.terminals.pass(node, res.ID, time.Now())
	return res, err
}

// endTerminal closes one and waits until its program is gone: whoever goes on with the
// conversation would otherwise write to the same record.
func endTerminal(ctx context.Context, h *Hub, id string) error {
	node, ok := h.nodes.terminals.find(id)
	if !ok {
		return nil
	}
	if err := h.nodes.frame(ctx, node, protocol.TerminalFrame{ID: id, End: true}); err != nil {
		return err
	}
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if at, there := h.nodes.terminals.find(id); !there || at != node {
			if !h.nodes.IsOnline(node) {
				return say.Errorf("设备断开了，不知道终端停了没有，连上后再试")
			}
			return nil
		}
	}
	return say.Errorf("终端里的程序没有停下，请在终端里退出它再试")
}

// endTakeoverTerminals is for a conversation that goes back to Alex while its program is
// still open on the page.
func endTakeoverTerminals(ctx context.Context, h *Hub, sid domain.SessionID) error {
	sess, err := h.store.GetSession(ctx, sid)
	if err != nil {
		return err
	}
	for _, info := range h.nodes.terminals.of(sess.NodeID, sid) {
		if !info.Shell {
			if err := endTerminal(ctx, h, info.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// terminalOver is told by the device, also about one that ended while the Hub was away.
// Who leaves the program is done with it, so the conversation goes back to Alex. One that
// was cut off says nothing of the kind.
func terminalOver(ctx context.Context, h *Hub, ev protocol.NodeEventParams, th domain.Thread, sess domain.Session) {
	var e protocol.TerminalEnded
	if json.Unmarshal(ev.Payload, &e) != nil {
		return
	}
	h.nodes.terminals.gone(sess.NodeID, e.ID)
	deviceLog.Printf("terminal %s of %s ended (code %d, cut=%v)", e.ID, sess.ID, e.Code, e.Cut)
	h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	if e.Shell || e.Cut {
		return
	}
	go func() { // what waits here goes out then, over the connection that is being read now
		if _, err := handBack(context.WithoutCancel(ctx), h, sess.ID); err != nil {
			deviceLog.Printf("%s could not go back to Alex after its terminal: %v", sess.ID, err)
		}
	}()
}

// offeredTicket is what the page was given a moment ago. Of a connection like this it can
// only choose the protocols.
func offeredTicket(r *http.Request) string {
	for _, offered := range strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ",") {
		if token, ok := strings.CutPrefix(strings.TrimSpace(offered), terminalTicket); ok {
			return token
		}
	}
	return ""
}

// whileSignedIn returns once the page is gone, or whoever has it open is no longer signed in.
func whileSignedIn(ctx context.Context, h *Hub, c *websocket.Conn, r *http.Request) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(terminalPing):
		}
		if g := h.cfg.PrivateWeb; g != nil && !g.stillIn(r) {
			return
		}
		limit, done := context.WithTimeout(ctx, terminalPing)
		err := c.Ping(limit)
		done()
		if err != nil {
			return
		}
	}
}

func streamTerminal(h *Hub, w http.ResponseWriter, r *http.Request, id string) {
	page, ok := h.nodes.terminals.enter(id, offeredTicket(r), time.Now())
	if !ok {
		http.Error(w, say.T("这次打开已经过期，请重试"), http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer func() {
		if h.nodes.terminals.leave(id, page) {
			_ = h.nodes.frame(context.WithoutCancel(ctx), page.node, protocol.TerminalFrame{ID: id, Detach: true})
		}
	}()
	// It also refuses another origin than its own.
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{terminalProto}})
	if err != nil {
		return
	}
	defer func() { _ = c.CloseNow() }()
	c.SetReadLimit(1 << 20)
	go func() {
		defer cancel()
		fromPage(ctx, h, c, id, page)
	}()
	go func() {
		defer cancel()
		whileSignedIn(ctx, h, c, r)
	}()
	for {
		frames, over := page.take()
		for _, f := range frames {
			if err := toPage(ctx, c, f); err != nil {
				return
			}
		}
		if over != "" {
			_ = c.Close(websocket.StatusCode(4000), over)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-page.come:
		}
	}
}

func toPage(ctx context.Context, c *websocket.Conn, f protocol.TerminalFrame) error {
	ctx, cancel := context.WithTimeout(ctx, terminalPing)
	defer cancel()
	if f.Replay == nil && f.Ended == nil {
		return c.Write(ctx, websocket.MessageBinary, f.Data)
	}
	raw, err := json.Marshal(map[string]any{"replay": f.Replay, "ended": f.Ended})
	if err != nil {
		return err
	}
	return c.Write(ctx, websocket.MessageText, raw)
}

// fromPage passes on what is typed there, which comes as bytes, and what the page says
// of itself.
func fromPage(ctx context.Context, h *Hub, c *websocket.Conn, id string, page *terminalPage) {
	for attached := false; ; {
		kind, raw, err := c.Read(ctx)
		if err != nil {
			return
		}
		if kind == websocket.MessageText {
			var f protocol.TerminalFrame
			if json.Unmarshal(raw, &f) != nil {
				continue
			}
			f = protocol.TerminalFrame{ID: id, Viewer: page.viewer, Cols: f.Cols, Rows: f.Rows, Ack: f.Ack, Attach: !attached}
			attached = true
			if h.nodes.frame(ctx, page.node, f) != nil {
				return
			}
			continue
		}
		for len(raw) > 0 && attached {
			n := min(len(raw), protocol.TerminalChunk)
			if h.nodes.frame(ctx, page.node, protocol.TerminalFrame{ID: id, Viewer: page.viewer, Data: raw[:n]}) != nil {
				return
			}
			raw = raw[n:]
		}
	}
}

// leaveSession has the device let go of a conversation that goes on in a terminal. One
// that does not answer keeps nobody waiting for long: the program there says so itself.
func leaveSession(ctx context.Context, h *Hub, sess domain.Session) {
	switch h.nodes.terminalAccess(sess.NodeID) {
	case "away", "old":
		return
	}
	if _, err := h.nodes.callRPC(ctx, sess.NodeID, protocol.MethodLeaveSession, protocol.LeaveSession{SessionID: sess.ID}, 12*time.Second); err != nil {
		deviceLog.Printf("%q did not let go of %s: %v", sess.NodeID, sess.ID, err)
	}
}
