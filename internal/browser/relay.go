package browser

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/protocol"
)

// agent is one program that drives pages for a conversation. To it the browser looks
// as if nothing but the pages of that conversation were open: who works elsewhere
// shares the sign-ins, and sees and touches none of the others.
type agent struct {
	talk *talk
	root string // its own session with the browser
	out  *line
	held []message // pages that came meanwhile, and nobody knows yet whose they are
}

type target struct {
	ID       string `json:"targetId"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Opener   string `json:"openerId"`
	Attached bool   `json:"attached"`
}

// serveAgent is for as long as the program is there. Its pages stay when it leaves.
func (k *keeper) serveAgent(ctx context.Context, ws *websocket.Conn, id string) {
	var got struct {
		Session string `json:"sessionId"`
	}
	if err := k.chrome.ask("", "Target.attachToBrowserTarget", nil, &got); err != nil {
		_ = ws.Close(websocket.StatusInternalError, "no browser")
		return
	}
	a := &agent{root: got.Session, out: newLine()}
	k.mu.Lock()
	a.talk = k.talk(id)
	a.talk.agents[a] = true
	k.routes[a.root] = a
	k.mu.Unlock()
	defer func() {
		k.mu.Lock()
		delete(a.talk.agents, a)
		for s, of := range k.routes {
			if of == a {
				delete(k.routes, s)
			}
		}
		a.talk.step = nil
		k.touch(a.talk)
		k.mu.Unlock()
		k.chrome.send("", "Target.detachFromTarget", map[string]any{"sessionId": a.root}, nil)
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		defer cancel()
		a.out.write(ctx, ws)
	}()
	for {
		_, raw, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var m message
		if json.Unmarshal(raw, &m) == nil {
			k.fromAgent(a, m)
		}
	}
}

func (a *agent) say(m message) {
	raw, _ := json.Marshal(m)
	a.out.add(raw)
}

func (k *keeper) fromAgent(a *agent, m message) {
	id, of := m.ID, m.Session
	answer := func(got message) {
		got.ID, got.Session = id, of
		if got.Error == nil && got.Result == nil {
			got.Result = json.RawMessage("{}")
		}
		a.say(got)
	}
	if m.Method == "Page.navigate" || m.Method == "Target.createTarget" {
		var p struct {
			URL string `json:"url"`
		}
		if _ = json.Unmarshal(m.Params, &p); inside(p.URL) {
			answer(message{Error: json.RawMessage(`{"code":-32000,"message":"Pages of the browser itself are not open to you."}`)})
			return
		}
	}
	session := of
	if session == "" {
		session = a.root
	}
	k.mu.Lock()
	if of != "" && k.routes[of] != a { // it can only have guessed that
		k.mu.Unlock()
		answer(message{Error: json.RawMessage(`{"code":-32001,"message":"Session with given id not found."}`)})
		return
	}
	switch m.Method {
	case "Browser.close": // it is not its own
		k.mu.Unlock()
		answer(message{})
		return
	case "Target.createTarget":
		var p map[string]any
		_ = json.Unmarshal(m.Params, &p)
		if p == nil {
			p = map[string]any{}
		}
		// In a window of its own it is drawn also while another one is looked at.
		p["newWindow"] = true
		k.making++
		k.mu.Unlock()
		k.chrome.send(session, m.Method, p, func(got message) {
			k.made(a.talk, got)
			answer(got)
		})
		return
	case "Target.closeTarget", "Target.activateTarget", "Target.attachToTarget":
		var p struct {
			ID string `json:"targetId"`
		}
		_ = json.Unmarshal(m.Params, &p)
		if t := k.tabs[p.ID]; t != nil && t.talk != a.talk {
			k.mu.Unlock()
			answer(message{Error: json.RawMessage(`{"code":-32602,"message":"No target with given id found"}`)})
			return
		}
	case "Emulation.setUserAgentOverride", "Network.setUserAgentOverride":
		var p map[string]any
		if json.Unmarshal(m.Params, &p) == nil {
			if as, _ := p["userAgent"].(string); as != "" && !strings.Contains(as, protocol.BrowserMark) {
				p["userAgent"] = as + " " + protocol.BrowserMark
				m.Params, _ = json.Marshal(p)
			}
		}
	case "Emulation.setDeviceMetricsOverride":
		if t := k.byAgent[of]; t != nil {
			var p struct {
				W int `json:"width"`
				H int `json:"height"`
			}
			if json.Unmarshal(m.Params, &p) == nil && p.W > 0 && p.H > 0 {
				k.fix(t, p.W, p.H)
			}
		}
	}
	if t := k.byAgent[of]; t != nil && (strings.HasPrefix(m.Method, "Input.") || m.Method == "Page.navigate" || m.Method == "Page.bringToFront") {
		k.show(t)
		if m.Method == "Input.dispatchMouseEvent" {
			var p struct {
				Type string  `json:"type"`
				X    float64 `json:"x"`
				Y    float64 `json:"y"`
			}
			if json.Unmarshal(m.Params, &p) == nil {
				a.talk.cursor = &cursor{X: p.X, Y: p.Y, Down: p.Type == "mousePressed"}
				k.touch(a.talk)
			}
		}
	}
	k.mu.Unlock()
	k.chrome.send(session, m.Method, m.Params, answer)
}

// toAgent passes on an event of one of its sessions, unless it is about a page that is
// not its own. With k.mu held.
func (k *keeper) toAgent(a *agent, m message) {
	top := m.Session == a.root
	if top {
		m.Session = ""
	}
	var p struct {
		Session string  `json:"sessionId"`
		ID      string  `json:"targetId"`
		Info    *target `json:"targetInfo"`
	}
	if strings.HasPrefix(m.Method, "Target.") {
		_ = json.Unmarshal(m.Params, &p)
	}
	switch {
	case m.Method == "Target.attachedToTarget":
		if top && p.Info != nil && p.Info.Type == "page" {
			t := k.whose(*p.Info)
			if t == nil && k.making > 0 {
				m.Session = a.root
				a.held = append(a.held, m)
				return
			}
			if t == nil || t.talk != a.talk {
				k.chrome.send(p.Session, "Runtime.runIfWaitingForDebugger", nil, nil)
				k.chrome.send(a.root, "Target.detachFromTarget", map[string]any{"sessionId": p.Session}, nil)
				return
			}
			k.byAgent[p.Session] = t
		}
		k.routes[p.Session] = a
	case m.Method == "Target.detachedFromTarget":
		if k.routes[p.Session] != a {
			return
		}
		delete(k.routes, p.Session)
		delete(k.byAgent, p.Session)
	case p.Info != nil && p.Info.Type == "page":
		if t := k.tabs[p.Info.ID]; t == nil || t.talk != a.talk {
			return
		}
	}
	a.say(m)
}

// line is what waits to be written to a connection, so that whoever adds never waits.
type line struct {
	come chan struct{}
	all  chan [][]byte
	over chan struct{}
	once sync.Once
}

func newLine() *line {
	l := &line{come: make(chan struct{}, 1), all: make(chan [][]byte, 1), over: make(chan struct{})}
	l.all <- nil
	return l
}

func (l *line) add(raw []byte) {
	l.all <- append(<-l.all, raw)
	select {
	case l.come <- struct{}{}:
	default:
	}
}

// end closes the connection from this side.
func (l *line) end() { l.once.Do(func() { close(l.over) }) }

func (l *line) write(ctx context.Context, ws *websocket.Conn) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-l.over:
			return
		case <-l.come:
		}
		now := <-l.all
		l.all <- nil
		for _, raw := range now {
			if ws.Write(ctx, websocket.MessageText, raw) != nil {
				return
			}
		}
	}
}
