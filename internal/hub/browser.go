package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const (
	browserProto = "alex.browser"
	// maxUnseen is far more than a device sends before a page has drawn it.
	maxUnseen = 32 << 20
)

// browsers are the pages that show the browser of a device. What is seen and typed
// there passes through: nothing of it is stored or logged.
type browsers struct {
	mu      sync.Mutex
	pages   map[string]*browserPage // by viewer
	tickets map[string]browserPass
}

type browserPass struct {
	thread domain.ThreadID
	node   domain.NodeID
	until  time.Time
}

type browserPage struct {
	browserPass
	viewer string
	come   chan struct{} // something is there, or it is over

	mu     sync.Mutex
	frames []protocol.BrowserFrame
	bytes  int
	over   string
}

func newBrowsers() *browsers {
	return &browsers{pages: map[string]*browserPage{}, tickets: map[string]browserPass{}}
}

func (p *browserPage) give(f protocol.BrowserFrame) {
	p.mu.Lock()
	p.bytes += len(f.Data) + len(f.Text)
	switch {
	case p.over != "":
	case f.Over != "":
		p.over = f.Over
	case p.bytes > maxUnseen:
		p.over = "behind"
	default:
		p.frames = append(p.frames, f)
	}
	p.mu.Unlock()
	select {
	case p.come <- struct{}{}:
	default:
	}
}

func (p *browserPage) take() (frames []protocol.BrowserFrame, over string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	frames, p.frames, p.bytes = p.frames, nil, 0
	return frames, p.over
}

// written comes from a device, in the loop that reads its connection.
func (b *browsers) written(node domain.NodeID, raw json.RawMessage) {
	var f protocol.BrowserFrame
	if json.Unmarshal(raw, &f) != nil {
		return
	}
	b.mu.Lock()
	p := b.pages[f.Viewer]
	b.mu.Unlock()
	if p != nil && p.node == node {
		p.give(f)
	}
}

// away ends what pages show of a device that is no longer connected.
func (b *browsers) away(node domain.NodeID) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.pages {
		if p.node == node {
			p.give(protocol.BrowserFrame{Over: "away"})
		}
	}
}

func (b *browsers) pass(thread domain.ThreadID, node domain.NodeID, now time.Time) (string, error) {
	token, err := randomPrefixedToken("b_")
	if err != nil {
		return "", err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for old, pass := range b.tickets {
		if now.After(pass.until) {
			delete(b.tickets, old)
		}
	}
	b.tickets[token] = browserPass{thread: thread, node: node, until: now.Add(ticketFor)}
	return token, nil
}

func (b *browsers) enter(thread domain.ThreadID, token string, now time.Time) (*browserPage, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	pass, ok := b.tickets[token]
	delete(b.tickets, token)
	if !ok || pass.thread != thread || now.After(pass.until) {
		return nil, false
	}
	p := &browserPage{browserPass: pass, viewer: string(domain.NewID("view")), come: make(chan struct{}, 1)}
	b.pages[p.viewer] = p
	return p, true
}

func (b *browsers) leave(p *browserPage) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.pages, p.viewer)
}

// browserFrame sends to a device what a page has to say. There is no answer to it.
func (nh *NodeHub) browserFrame(ctx context.Context, node domain.NodeID, f protocol.BrowserFrame) error {
	nc := nh.conn(node)
	if nc == nil {
		return errNodeOffline
	}
	raw, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return nc.send(ctx, protocol.WireMessage{Method: protocol.MethodBrowserFrame, Params: raw})
}

// browserAccess says whether the page can show the browser of a device: open, closed by
// its grant, none, old, or away.
func (nh *NodeHub) browserAccess(node domain.NodeID) string {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	switch nc := nh.conns[node]; {
	case nc == nil:
		return "away"
	case nc.browser == "":
		return "old"
	default:
		return nc.browser
	}
}

func browserRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/threads/{thread}/browser", func(w http.ResponseWriter, r *http.Request) {
		thread := domain.ThreadID(r.PathValue("thread"))
		last, err := h.store.GetLatestSessionByThread(r.Context(), thread)
		if err != nil {
			http.Error(w, say.T("这条对话还没有开始，没有可以看的浏览器"), http.StatusConflict)
			return
		}
		switch h.nodes.browserAccess(last.NodeID) {
		case "away":
			http.Error(w, say.T("这台设备现在不在线，连上后再打开"), http.StatusServiceUnavailable)
			return
		case "old":
			http.Error(w, errOldDevice.Error(), http.StatusConflict)
			return
		case protocol.BrowserClosed, protocol.BrowserNone:
			http.Error(w, say.T("这台设备没有开放浏览器"), http.StatusConflict)
			return
		}
		ticket, err := h.nodes.browsers.pass(thread, last.NodeID, time.Now())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]string{"ticket": ticket})
	})
	// As with a terminal, the ticket alone lets this in: a browser cannot add a header.
	mux.HandleFunc("GET /api/v1/threads/{thread}/browser/stream", func(w http.ResponseWriter, r *http.Request) {
		streamBrowser(h, w, r, domain.ThreadID(r.PathValue("thread")))
	})
}

func streamBrowser(h *Hub, w http.ResponseWriter, r *http.Request, thread domain.ThreadID) {
	page, ok := h.nodes.browsers.enter(thread, offeredTicket(r), time.Now())
	if !ok {
		http.Error(w, say.T("这次打开已经过期，请重试"), http.StatusForbidden)
		return
	}
	defer h.nodes.browsers.leave(page)
	// It also refuses another origin than its own.
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{browserProto}})
	if err != nil {
		return
	}
	defer func() { _ = c.CloseNow() }()
	c.SetReadLimit(1 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	if h.nodes.browserFrame(ctx, page.node, protocol.BrowserFrame{Viewer: page.viewer, Thread: thread}) != nil {
		_ = c.Close(websocket.StatusCode(4000), "away")
		return
	}
	defer func() {
		_ = h.nodes.browserFrame(context.WithoutCancel(ctx), page.node, protocol.BrowserFrame{Viewer: page.viewer, Leave: true})
	}()
	go func() {
		defer cancel()
		for {
			kind, raw, err := c.Read(ctx)
			if err != nil {
				return
			}
			if kind == websocket.MessageText && json.Valid(raw) && h.nodes.browserFrame(ctx, page.node, protocol.BrowserFrame{Viewer: page.viewer, Text: raw}) != nil {
				return
			}
		}
	}()
	go func() {
		defer cancel()
		whileSignedIn(ctx, h, c, r)
	}()
	for {
		frames, over := page.take()
		for _, f := range frames {
			kind, raw := websocket.MessageText, []byte(f.Text)
			if f.Data != nil {
				kind, raw = websocket.MessageBinary, f.Data
			}
			limit, done := context.WithTimeout(ctx, terminalPing)
			err := c.Write(limit, kind, raw)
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
		case <-page.come:
		}
	}
}
