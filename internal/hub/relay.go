package hub

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// The owner connects to a device in several ways: a terminal, its browser, its screen. All
// of them come through here. His page asks for a ticket behind a door of its own, opens one
// connection with it, and what goes on there passes between the page and the device. Nothing
// of it is stored or logged.
//
// A new way takes: a constant and a field of NodeRegisterParams in which devices say whether
// they offer it, a line in reported and in allWays, and a route that calls grant.

const (
	ticketFor   = 30 * time.Second
	ticketProto = "alex.ticket."
	pagePing    = 20 * time.Second
)

var allWays = map[string]way{protocol.WayTerminal: terminalWay, protocol.WayBrowser: browserWay, protocol.WayTakeover: {shut: errNoTerminals}, protocol.WayDesktop: desktopWay}

type way struct {
	most  int   // bytes that wait for a page that does not take them
	alone bool  // it serves one page at a time, the last that came
	shut  error // for the owner: why a device does not offer it
	// meet tells the device that a page is there. What it returns hears the page, one
	// message after the other, and is told when it has gone. last is false if another
	// page has taken its place.
	meet func(ctx context.Context, h *Hub, p *page) (hear func(text bool, raw []byte) error, gone func(last bool), err error)
}

// pass is what a ticket lets in to, once.
type pass struct {
	way   string // see protocol.WayTerminal
	node  domain.NodeID
	about string // which one there: a terminal, the conversation that a browser belongs to
	until time.Time
}

type switchboard struct {
	mu      sync.Mutex
	pages   map[string]*page // by viewer
	tickets map[string]pass
}

type page struct {
	pass
	viewer string
	most   int
	come   chan struct{} // something is there, or it is over

	mu    sync.Mutex
	said  []relayed
	bytes int
	over  string // why, for the page
}

type relayed struct {
	text bool
	raw  []byte
}

func newSwitchboard() *switchboard {
	return &switchboard{pages: map[string]*page{}, tickets: map[string]pass{}}
}

func (p *page) give(all ...relayed) {
	p.mu.Lock()
	for _, it := range all {
		if p.bytes += len(it.raw); p.bytes > p.most && p.over == "" {
			p.over = "behind"
		}
	}
	if p.over == "" {
		p.said = append(p.said, all...)
	}
	p.mu.Unlock()
	p.wake()
}

func (p *page) end(why string) {
	p.mu.Lock()
	if p.over == "" {
		p.over = why
	}
	p.mu.Unlock()
	p.wake()
}

func (p *page) wake() {
	select {
	case p.come <- struct{}{}:
	default:
	}
}

func (p *page) take() (all []relayed, over string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	all, p.said, p.bytes = p.said, nil, 0
	return all, p.over
}

// to is the page a device means, if it is one that looks at that device.
func (r *switchboard) to(way string, node domain.NodeID, viewer string) *page {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p := r.pages[viewer]; p != nil && p.node == node && p.way == way {
		return p
	}
	return nil
}

// away ends what pages show of a device that is no longer connected. What goes on there
// goes on, and the page comes back to it.
func (r *switchboard) away(node domain.NodeID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range r.pages {
		if p.node == node {
			p.end("away")
		}
	}
}

func (r *switchboard) ticket(to pass, now time.Time) (string, error) {
	token, err := randomPrefixedToken("t_")
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for old, it := range r.tickets {
		if now.After(it.until) {
			delete(r.tickets, old)
		}
	}
	to.until = now.Add(ticketFor)
	r.tickets[token] = to
	return token, nil
}

func (r *switchboard) enter(token string, now time.Time) (*page, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	it, ok := r.tickets[token]
	delete(r.tickets, token)
	if !ok || now.After(it.until) {
		return nil, false
	}
	w := allWays[it.way]
	if w.alone {
		for _, old := range r.pages {
			if old.way == it.way && old.about == it.about {
				old.end("taken")
			}
		}
	}
	p := &page{pass: it, viewer: string(domain.NewID("view")), most: w.most, come: make(chan struct{}, 1)}
	r.pages[p.viewer] = p
	return p, true
}

func (r *switchboard) leave(p *page) (last bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.pages, p.viewer)
	for _, other := range r.pages {
		if other.way == p.way && other.about == p.about && other.node == p.node {
			return false
		}
	}
	return true
}

// reported is how a device can be reached, by its own word when it registered. Older ones say
// nothing of what came after them.
func reported(p protocol.NodeRegisterParams) map[string]string {
	all := map[string]string{protocol.WayTerminal: p.Terminal, protocol.WayTakeover: p.Terminal, protocol.WayBrowser: p.Browser, protocol.WayDesktop: p.Desktop, protocol.WayConsents: p.Consents}
	if p.Terminal == protocol.WayOpen && !p.Shells {
		all[protocol.WayTerminal] = protocol.WayOld
	}
	for name, state := range all {
		if state == "" {
			all[name] = protocol.WayOld
		}
	}
	return all
}

// waysOf is how a device can be reached now, by way. It is empty for one that is away.
func (nh *NodeHub) waysOf(node domain.NodeID) map[string]string {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	if nc := nh.conns[node]; nc != nil {
		return maps.Clone(nc.ways)
	}
	return map[string]string{}
}

// way says whether the owner can reach a device in some way now: one of protocol.WayOpen and
// its like.
func (nh *NodeHub) way(node domain.NodeID, name string) string {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	nc := nh.conns[node]
	if nc == nil {
		return protocol.WayAway
	}
	return nc.ways[name]
}

// tell sends to a device what a page has to say. There is no answer to it.
func (nh *NodeHub) tell(ctx context.Context, node domain.NodeID, method string, frame any) error {
	nc := nh.conn(node)
	if nc == nil {
		return errNodeOffline
	}
	raw, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	return nc.send(ctx, protocol.WireMessage{Method: method, Params: raw})
}

// reach is why a device cannot be reached in some way now, for the owner, or nil.
func (nh *NodeHub) reach(node domain.NodeID, name string) error {
	switch nh.way(node, name) {
	case protocol.WayOpen:
		return nil
	case protocol.WayAway:
		return errDeviceAway
	case protocol.WayOld:
		return errOldDevice
	}
	return allWays[name].shut
}

var errDeviceAway = say.Errorf("这台设备现在不在线，连上后再打开")

// grant gives a page the ticket for its connection. The route that calls it has a door that
// only the owner's own hand opens.
func grant(h *Hub, w http.ResponseWriter, to pass, more map[string]any) {
	token, err := h.nodes.relay.ticket(to, time.Now())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	res := map[string]any{"ticket": token}
	for key, value := range more {
		res[key] = value
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, res)
}

// unreachable answers a page that cannot have a ticket. Away is the one it asks again for.
func unreachable(w http.ResponseWriter, err error) {
	status := http.StatusConflict
	if errors.Is(err, errDeviceAway) {
		status = http.StatusServiceUnavailable
	}
	http.Error(w, err.Error(), status)
}

func relayRoutes(h *Hub, mux *http.ServeMux) {
	// A browser cannot add a header here, so this GET is let in by the ticket alone. That
	// was given out a moment ago, once, behind a door.
	mux.HandleFunc("GET /api/v1/connect", func(w http.ResponseWriter, r *http.Request) { connect(h, w, r) })
}

// offeredTicket is what the page was given a moment ago. Of a connection like this it can
// only choose the protocols.
func offeredTicket(r *http.Request) string {
	for _, offered := range strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ",") {
		if token, ok := strings.CutPrefix(strings.TrimSpace(offered), ticketProto); ok {
			return token
		}
	}
	return ""
}

func connect(h *Hub, w http.ResponseWriter, r *http.Request) {
	p, ok := h.nodes.relay.enter(offeredTicket(r), time.Now())
	if !ok {
		http.Error(w, say.T("这次打开已经过期，请重试"), http.StatusForbidden)
		return
	}
	gone := func(bool) {}
	defer func() { gone(h.nodes.relay.leave(p)) }()
	// It also refuses another origin than its own.
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"alex." + p.way}})
	if err != nil {
		return
	}
	defer func() { _ = c.CloseNow() }()
	c.SetReadLimit(1 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	hear, left, err := allWays[p.way].meet(ctx, h, p)
	if err != nil {
		_ = c.Close(websocket.StatusCode(4000), "away")
		return
	}
	gone = left
	go func() {
		defer cancel()
		for {
			kind, raw, err := c.Read(ctx)
			if err != nil || hear(kind == websocket.MessageText, raw) != nil {
				return
			}
		}
	}()
	go func() {
		defer cancel()
		whileSignedIn(ctx, h, c, r)
	}()
	for {
		all, over := p.take()
		for _, it := range all {
			kind := websocket.MessageBinary
			if it.text {
				kind = websocket.MessageText
			}
			limit, done := context.WithTimeout(ctx, pagePing)
			err := c.Write(limit, kind, it.raw)
			done()
			if err != nil {
				return
			}
		}
		if over != "" {
			if len(over) > 120 { // a close frame holds no more
				over = strings.ToValidUTF8(over[:120], "")
			}
			_ = c.Close(websocket.StatusCode(4000), over)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-p.come:
		}
	}
}

// whileSignedIn returns once the page is gone, or whoever has it open is no longer signed in.
func whileSignedIn(ctx context.Context, h *Hub, c *websocket.Conn, r *http.Request) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(pagePing):
		}
		if g := h.cfg.PrivateWeb; g != nil && !g.stillIn(r) {
			return
		}
		limit, done := context.WithTimeout(ctx, pagePing)
		err := c.Ping(limit)
		done()
		if err != nil {
			return
		}
	}
}
