package node

import (
	"context"
	"encoding/json"
	"time"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/browser"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// browserFor is where a turn gets a browser from, or "". One that is kept to certain
// directories or may change nothing gets none: a browser leads out of them, and what is
// clicked there does change things.
func (d *Daemon) browserFor(p protocol.DispatchCommandParams, grant *protocol.WorkspaceGrant) string {
	if grant != nil || p.PermissionMode == domain.PermPlan || p.Harness != domain.HarnessCC && p.Harness != domain.HarnessCodex || !browser.Ready() {
		return ""
	}
	return d.cfg.NodeDir
}

func (d *Daemon) browserAccess() string {
	switch {
	case !d.mayOpen():
		return protocol.BrowserClosed
	case !browser.Ready():
		return protocol.BrowserNone
	}
	return protocol.BrowserOpen
}

// browserView is a page of the owner that shows a browser here.
type browserView struct {
	tell chan json.RawMessage // in order, never waited for by who reads the Hub
	stop context.CancelFunc
}

// toBrowser passes on what comes from a page. It runs in the loop that reads the Hub.
func (d *Daemon) toBrowser(ctx context.Context, raw json.RawMessage) {
	var f protocol.BrowserFrame
	if json.Unmarshal(raw, &f) != nil || f.Viewer == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	v := d.views[f.Viewer]
	switch {
	case v == nil && f.Thread != "":
		ctx, stop := context.WithCancel(ctx)
		v = &browserView{tell: make(chan json.RawMessage, 1024), stop: stop}
		if d.views == nil {
			d.views = map[string]*browserView{}
		}
		d.views[f.Viewer] = v
		go func() {
			defer stop()
			why := d.showBrowser(ctx, f.Viewer, string(f.Thread), v)
			d.mu.Lock()
			delete(d.views, f.Viewer)
			d.mu.Unlock()
			d.browserToHub(ctx, protocol.BrowserFrame{Viewer: f.Viewer, Over: why})
		}()
	case v == nil:
	case f.Leave:
		v.stop()
	case f.Text != nil:
		select {
		case v.tell <- f.Text:
		default: // the browser hangs. A gap in what he typed would be worse than the end
			v.stop()
		}
	}
}

func (d *Daemon) showBrowser(ctx context.Context, viewer, talk string, v *browserView) string {
	if d.browserAccess() != protocol.BrowserOpen {
		return say.T("这台设备没有开放浏览器")
	}
	k, err := browser.Reach(ctx, d.cfg.NodeDir)
	if err != nil {
		Log.Printf("%q cannot start its browser: %v", d.cfg.NodeName, err)
		return say.T("这台设备的浏览器没能启动")
	}
	ws, err := k.View(ctx, talk)
	if err != nil {
		return say.T("这台设备的浏览器没能启动")
	}
	defer func() { _ = ws.CloseNow() }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case text := <-v.tell:
				if ws.Write(ctx, websocket.MessageText, text) != nil {
					return
				}
			}
		}
	}()
	for {
		kind, raw, err := ws.Read(ctx)
		if err != nil {
			return "ended"
		}
		f := protocol.BrowserFrame{Viewer: viewer}
		if kind == websocket.MessageBinary {
			f.Data = raw
		} else {
			f.Text = raw
		}
		d.browserToHub(ctx, f)
	}
}

// browserToHub waits for the connection to take it, and the browser draws on only then.
func (d *Daemon) browserToHub(ctx context.Context, f protocol.BrowserFrame) {
	d.mu.Lock()
	c, registered := d.conn, d.nodeID != ""
	d.mu.Unlock()
	if c == nil || !registered {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	raw, _ := json.Marshal(f)
	if d.writeWire(ctx, c, protocol.WireMessage{Method: protocol.MethodBrowserFrame, Params: raw}) != nil {
		_ = c.CloseNow()
	}
}

func (d *Daemon) leaveBrowser() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, v := range d.views {
		v.stop()
	}
}
