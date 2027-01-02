package node

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/open-alex/alex/internal/apart"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/terminal"
)

// OnThePage is set in a terminal that the owner has open on his page.
const OnThePage = "ALEX_WEB_TERMINAL"

const (
	maxTerminals  = 8
	terminalStart = 10 * time.Second
)

// keptTerminal is the device's end of a terminal, see terminal.Keep.
type keptTerminal struct {
	protocol.TerminalInfo
	path string // of its spec
	conn net.Conn
	tell chan func(net.Conn) error // in order, never waited for by who reads the Hub
}

// terminalAccess: a command line is held by no directory, so it goes by the same word
// of the owner as opening all directories of the device from his page.
func (d *Daemon) terminalAccess() string {
	if d.mayOpen() {
		return protocol.WayOpen
	}
	return protocol.WayClosed
}

func (d *Daemon) liveTerminals() (list []protocol.TerminalInfo) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, t := range d.terminals {
		list = append(list, t.TerminalInfo)
	}
	return list
}

func (d *Daemon) terminalsLost() map[string]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return maps.Clone(d.lostTerminals)
}

// infoOf is what t is now. What the owner calls it changes while it runs.
func (d *Daemon) infoOf(t *keptTerminal) protocol.TerminalInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	return t.TerminalInfo
}

func (d *Daemon) terminalDir() string { return filepath.Join(d.cfg.NodeDir, "terminals") }

// openTerminal runs a shell. With a session and no Shell it runs the program that goes on
// with that, for the Hub has taken the conversation out of Alex's hands then.
func (d *Daemon) openTerminal(ctx context.Context) func(protocol.TerminalOpen) (any, error) {
	return func(p protocol.TerminalOpen) (any, error) {
		if !d.mayOpen() {
			return nil, say.Errorf("这台设备限定了工作目录，没有开放网页终端")
		}
		if p.ID == "" || p.SessionID == "" && !p.Shell || p.ID != sanitizeAttachmentSegment(p.ID, "") {
			return nil, errors.New("invalid terminal")
		}
		if len(d.liveTerminals()) >= maxTerminals {
			return nil, say.Errorf("这台设备上已经开着 %d 个网页终端，先关掉用不着的", maxTerminals)
		}
		sh := cmp.Or(os.Getenv("SHELL"), "/bin/sh")
		s := terminal.Spec{TerminalInfo: p.TerminalInfo, Cols: p.Cols, Rows: p.Rows, Args: []string{sh, "-l"}}
		s.StartedAt, s.Running = time.Now().UTC(), ""
		if p.SessionID != "" { // its own record knows better than the Hub where it works
			if ref, managed, _, err := lastTurn(ctx, d.cfg.NodeDir, p.SessionID); err == nil {
				if t, err := takeover(d.cfg.NodeDir, p.SessionID, ref, managed); err == nil {
					s.Dir = t.Dir
				}
			}
		}
		if !filepath.IsAbs(s.Dir) || !isDir(s.Dir) {
			s.Dir, _ = os.UserHomeDir()
		}
		if p.TakesOver() {
			// Not a login shell: that could put another program of the same name first than
			// the one that Alex ran this session with.
			s.Args = []string{"/bin/sh", "-c", takeoverCommand(d.cfg.NodeDir, p.SessionID)}
		}
		var err error
		if s.Socket, err = ShortSocketPath("terminal|" + d.cfg.NodeDir + "|" + p.ID); err != nil {
			return nil, err
		}
		path := filepath.Join(d.terminalDir(), p.ID+".json")
		if err = s.Save(path); err != nil {
			return nil, err
		}
		if err = d.startKeeper(ctx, path); err == nil {
			err = d.meetKeeper(ctx, s, path, terminalStart)
		}
		if err != nil {
			_ = os.Remove(path)
			return nil, say.Errorf("终端没能打开：%w", err)
		}
		return s.TerminalInfo, nil
	}
}

// startKeeper leaves the keeper outside of what ends with this program. Where it cannot have a
// scope of its own it stays in the unit of this program. An upgrade and a restart from the page
// leave it alone there too, since this process goes on with another program then.
func (d *Daemon) startKeeper(ctx context.Context, path string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	env := BuildCleanEnv(os.Environ(), map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor"})
	if os.Getenv("LANG") == "" && os.Getenv("LC_ALL") == "" {
		env = append(env, "LANG=en_US.UTF-8") // a service has none, and then nothing but ASCII is drawn
	}
	for _, name := range []string{"DBUS_SESSION_BUS_ADDRESS", "SSH_AUTH_SOCK"} {
		if v := os.Getenv(name); v != "" {
			env = append(env, name+"="+v)
		}
	}
	env = append(env, OnThePage+"=1")
	unscoped, err := apart.Start(ctx, env, exe, "node", "terminal", path)
	if err == nil && unscoped != nil && d.cfg.Service == protocol.ServiceSystemd {
		Log.Printf("%q has no scope of its own for a terminal. That outlives an upgrade, but ends when systemd restarts the service: %v", d.cfg.NodeName, unscoped)
	}
	return err
}

// meetKeeper connects to a keeper and listens to it from then on.
func (d *Daemon) meetKeeper(ctx context.Context, s terminal.Spec, path string, patience time.Duration) error {
	var conn net.Conn
	var err error
	for end := time.Now().Add(patience); ; time.Sleep(30 * time.Millisecond) {
		if conn, err = (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", s.Socket); err == nil {
			break
		}
		if time.Now().After(end) {
			return err
		}
	}
	t := &keptTerminal{TerminalInfo: s.TerminalInfo, path: path, conn: conn, tell: make(chan func(net.Conn) error, 4096)}
	d.mu.Lock()
	if d.terminals == nil {
		d.terminals = map[string]*keptTerminal{}
	}
	d.terminals[t.ID] = t
	d.mu.Unlock()
	go func() {
		for say := range t.tell {
			if say(conn) != nil {
				_ = conn.Close()
			}
		}
	}()
	go d.hearKeeper(ctx, t)
	return nil
}

// findTerminals goes on with those that were there before this program was started.
func (d *Daemon) findTerminals(ctx context.Context) {
	files, _ := filepath.Glob(filepath.Join(d.terminalDir(), "*.json"))
	for _, path := range files {
		s, err := terminal.Load(path)
		if err != nil {
			Log.Printf("%q cannot read %s: %v", d.cfg.NodeName, path, err)
			continue
		}
		if err = d.meetKeeper(context.WithoutCancel(ctx), s, path, 0); err != nil { // it went with the service or the computer
			why := protocol.LostWithService
			if s.StartedAt.Before(bootedAt()) {
				why = protocol.LostWithComputer
			}
			d.mu.Lock()
			if d.lostTerminals == nil {
				d.lostTerminals = map[string]string{}
			}
			d.lostTerminals[s.ID] = why
			d.mu.Unlock()
			_ = os.Remove(s.Socket)
			d.terminalEnded(ctx, s.TerminalInfo, path, protocol.TerminalEnded{Cut: true, Code: -1})
		}
	}
}

func (d *Daemon) terminalEnded(ctx context.Context, t protocol.TerminalInfo, path string, e protocol.TerminalEnded) {
	e.ID, e.Shell = t.ID, t.Shell
	if t.SessionID != "" {
		d.recordAndSend(ctx, t.SessionID, protocol.EventTerminalEnded, e)
	}
	_ = os.Remove(path)
}

func (d *Daemon) hearKeeper(ctx context.Context, t *keptTerminal) {
	defer func() {
		d.mu.Lock()
		if d.terminals[t.ID] == t {
			delete(d.terminals, t.ID)
		}
		close(t.tell)
		d.mu.Unlock()
		_ = t.conn.Close()
	}()
	viewer, from := "", bufio.NewReader(t.conn)
	for {
		kind, body, err := terminal.Read(from)
		if err != nil {
			if d.closing() {
				return
			}
			s, err := terminal.Load(t.path)
			if err != nil || d.meetKeeper(ctx, s, t.path, time.Second) != nil {
				d.terminalEnded(ctx, d.infoOf(t), t.path, protocol.TerminalEnded{Cut: true, Code: -1})
				d.frameToHub(ctx, protocol.TerminalFrame{ID: t.ID, Viewer: viewer, Ended: &protocol.TerminalEnded{ID: t.ID, Cut: true, Code: -1}})
			}
			return
		}
		var n terminal.Note
		if kind != terminal.Output {
			_ = json.Unmarshal(body, &n)
		}
		switch kind {
		case terminal.Started:
			viewer = n.Viewer
			d.frameToHub(ctx, protocol.TerminalFrame{ID: t.ID, Viewer: viewer, Replay: &n.N})
		case terminal.Front:
			d.changeTerminal(ctx, t, func(it *protocol.TerminalInfo) { it.Running = n.Name })
		case terminal.Output:
			d.frameToHub(ctx, protocol.TerminalFrame{ID: t.ID, Viewer: viewer, Data: body})
		case terminal.Ended:
			if d.closing() { // the next program hears it again, and can put it on record
				return
			}
			e := protocol.TerminalEnded{ID: t.ID, Shell: t.Shell, Code: n.Code, Cut: n.Cut}
			d.frameToHub(ctx, protocol.TerminalFrame{ID: t.ID, Viewer: viewer, Ended: &e})
			d.terminalEnded(ctx, d.infoOf(t), t.path, e)
			_ = terminal.Tell(t.conn, terminal.Bye, terminal.Note{})
			return
		}
	}
}

// changeTerminal notes something about a terminal and tells the Hub.
func (d *Daemon) changeTerminal(ctx context.Context, t *keptTerminal, how func(*protocol.TerminalInfo)) {
	d.mu.Lock()
	how(&t.TerminalInfo)
	now := t.TerminalInfo
	d.mu.Unlock()
	d.frameToHub(ctx, protocol.TerminalFrame{ID: t.ID, Info: &now})
}

// nameTerminal keeps what the owner calls one where the next device program finds it.
func (d *Daemon) nameTerminal(ctx context.Context, id, name string) {
	d.mu.Lock()
	t := d.terminals[id]
	d.mu.Unlock()
	if t == nil {
		return
	}
	s, err := terminal.Load(t.path)
	if err == nil {
		s.Name = name
		err = s.Save(t.path)
	}
	if err != nil {
		Log.Printf("%q cannot keep the name of a terminal: %v", d.cfg.NodeName, err)
	}
	d.changeTerminal(ctx, t, func(it *protocol.TerminalInfo) { it.Name = name })
}

func (d *Daemon) closing() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closed
}

// frameToHub waits for the connection to take it, and so does the keeper then.
func (d *Daemon) frameToHub(ctx context.Context, f protocol.TerminalFrame) {
	d.mu.Lock()
	c, registered := d.conn, d.nodeID != ""
	d.mu.Unlock()
	if c == nil || !registered || f.Viewer == "" && f.Info == nil && f.Ended == nil {
		return
	}
	raw, _ := json.Marshal(f)
	if d.writeWire(ctx, c, protocol.WireMessage{Method: protocol.MethodTerminalFrame, Params: raw}) != nil {
		_ = c.CloseNow()
	}
}

// toTerminal passes on what comes from a page. It runs in the loop that reads the Hub.
func (d *Daemon) toTerminal(ctx context.Context, raw json.RawMessage) {
	var f protocol.TerminalFrame
	if json.Unmarshal(raw, &f) != nil {
		return
	}
	if f.Name != nil {
		go d.nameTerminal(ctx, f.ID, *f.Name)
		return
	}
	d.tellKeeper(f.ID, func(c net.Conn) error {
		switch {
		case f.End:
			return terminal.Tell(c, terminal.End, terminal.Note{})
		case f.Attach:
			return terminal.Tell(c, terminal.Attach, terminal.Note{Viewer: f.Viewer, Cols: f.Cols, Rows: f.Rows})
		case f.Detach:
			return terminal.Tell(c, terminal.Detach, terminal.Note{Viewer: f.Viewer})
		case f.Cols > 0:
			return terminal.Tell(c, terminal.Resize, terminal.Note{Cols: f.Cols, Rows: f.Rows})
		case f.Ack > 0:
			return terminal.Tell(c, terminal.Ack, terminal.Note{N: f.Ack})
		}
		return terminal.Write(c, terminal.Input, f.Data)
	})
}

func (d *Daemon) tellKeeper(id string, what func(net.Conn) error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	t := d.terminals[id]
	if t == nil {
		return
	}
	select {
	case t.tell <- what:
	default: // the keeper hangs. A gap in what he typed would be worse than the end of the connection
		_ = t.conn.Close()
	}
}

func (d *Daemon) leaveTerminals() {
	for _, t := range d.liveTerminals() {
		d.tellKeeper(t.ID, func(c net.Conn) error { return terminal.Tell(c, terminal.Detach, terminal.Note{}) })
	}
}

// leaveSession makes room for the program in a terminal, on the page or elsewhere.
func (d *Daemon) leaveSession(ctx context.Context) func(protocol.LeaveSession) (any, error) {
	return func(p protocol.LeaveSession) (any, error) {
		d.mu.Lock()
		_, turn := d.access[p.SessionID]
		var keep []interface {
			Leave(ctx context.Context, sid domain.SessionID) error
		}
		for _, ad := range d.cfg.Adapters {
			if k, ok := ad.(interface {
				Leave(ctx context.Context, sid domain.SessionID) error
			}); ok {
				keep = append(keep, k)
			}
		}
		d.mu.Unlock()
		if turn { // it is on its way out already, and says itself when it is over
			return map[string]bool{"ok": true}, nil
		}
		ctx, cancel := context.WithTimeout(ctx, terminalStart)
		defer cancel()
		for _, k := range keep {
			if err := k.Leave(ctx, p.SessionID); err != nil {
				return nil, err
			}
		}
		return map[string]bool{"ok": true}, nil
	}
}
