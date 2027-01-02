package node

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/desktop"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// desktopName is how the program that has the screen is called where the owner lets it.
const desktopName = "Alex 远程桌面"

// PretendDesktop is set for tests: a screen that is only made up, and where to write what
// is done with it.
const PretendDesktop = "ALEX_DESKTOP_PRETEND"

// The screen of this device is held by a program of its own, and only while the owner looks
// at it. What he lets that one see and do goes for none of the executors.
type desk struct {
	mu      sync.Mutex
	end     context.CancelFunc
	viewers map[string]bool
	why     string // he was told to stop it
	idle    *time.Timer
	tell    chan protocol.DesktopFrame
}

type desktopChoice struct {
	Open bool `json:"open"`
}

func (d *Daemon) desktopPath() string { return filepath.Join(d.cfg.NodeDir, "desktop", desktopName) }

func (d *Daemon) desktopFile() string { return filepath.Join(d.cfg.NodeDir, "desktop.json") }

// desktopOn is the owner's choice for this device. Without one it is off.
func (d *Daemon) desktopOn() bool {
	var c desktopChoice
	raw, err := os.ReadFile(d.desktopFile())
	return err == nil && json.Unmarshal(raw, &c) == nil && c.Open
}

func (d *Daemon) desktopWay(ctx context.Context) string { return d.desktopStanding(ctx).Way }

func (d *Daemon) desktopStanding(ctx context.Context) (s protocol.DesktopStanding) {
	pretend := os.Getenv(PretendDesktop) != ""
	if runtime.GOOS != "darwin" && !pretend {
		s.Way = protocol.WayNone
		if desktop.Here().State == desktop.Unsupported {
			s.Way = protocol.WayUnfit
		}
		return s
	}
	switch {
	case !d.mayOpen():
		s.Way = protocol.WayClosed
		return s
	case !d.desktopOn():
		s.Way = protocol.WayOff
		return s
	}
	s.Way = protocol.WayAsks
	program, h, err := d.desktopState(ctx)
	s.Program = program
	if err != nil {
		Log.Printf("%q cannot tell how its screen stands: %v", d.cfg.NodeName, err)
		return s
	}
	s.Types, s.Way, s.System = h.Types, wayOf(h.State), macVersion(ctx)
	return s
}

// desktopState asks the program that shows the screen how that stands.
func (d *Daemon) desktopState(ctx context.Context) (program string, h desktop.Standing, err error) {
	if program, err = d.desktopProgram(ctx); err != nil {
		return "", h, err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, program, "desktop", "state").Output() // #nosec G204 -- this program itself
	if err == nil {
		err = json.Unmarshal(raw, &h)
	}
	return program, h, err
}

func wayOf(state string) string {
	switch state {
	case desktop.Ready:
		return protocol.WayOpen
	case desktop.NoScreen:
		return protocol.WayNone
	case desktop.NoDisplay:
		return protocol.WayDark
	case desktop.Unsupported:
		return protocol.WayUnfit
	}
	return protocol.WayAsks
}

func macVersion(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	v, _ := exec.CommandContext(ctx, "sw_vers", "-productVersion").Output()
	return strings.TrimSpace(string(v))
}

// desktopProgram is this program under a name and a place of its own, where it stays
// through every update: a Mac remembers by both what the owner has allowed.
func (d *Daemon) desktopProgram(ctx context.Context) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil || os.Getenv(PretendDesktop) != "" {
		return exe, err
	}
	now, err := os.Stat(exe)
	if err != nil {
		return "", err
	}
	path := d.desktopPath()
	if was, err := os.Stat(path); err == nil && was.Size() == now.Size() && was.ModTime().Equal(now.ModTime()) {
		return path, nil
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	draft := path + ".new"
	// A clone takes no room on the disk.
	if exec.CommandContext(ctx, "cp", "-c", exe, draft).Run() != nil { // #nosec G204 -- this program itself
		if err = exec.CommandContext(ctx, "cp", exe, draft).Run(); err != nil { // #nosec G204 -- likewise
			return "", err
		}
	}
	if err = os.Chmod(draft, 0o700); err == nil { // #nosec G302 -- it is a program
		err = os.Chtimes(draft, now.ModTime(), now.ModTime())
	}
	if err == nil {
		err = os.Rename(draft, path)
	}
	return path, err
}

func (d *Daemon) setDesktop(ctx context.Context) func(protocol.DesktopSetParams) (any, error) {
	return func(p protocol.DesktopSetParams) (any, error) {
		if p.Open != nil {
			if *p.Open && !d.mayOpen() {
				return nil, say.Errorf("这台设备限定了工作目录，不能打开远程桌面")
			}
			raw, _ := json.Marshal(desktopChoice{Open: *p.Open})
			if err := os.WriteFile(d.desktopFile(), raw, 0o600); err != nil {
				return nil, err
			}
			if !*p.Open {
				d.desk.stop(say.T("这台设备的远程桌面已经关闭"))
			}
		}
		s := d.desktopStanding(ctx)
		if p.Ask && s.Program != "" {
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(ctx, s.Program, "desktop", "ask").CombinedOutput(); err != nil { // #nosec G204 -- this program itself
				Log.Printf("%q could not have its system ask for the screen: %v %s", d.cfg.NodeName, err, out)
			}
			s = d.desktopStanding(ctx)
		}
		return s, nil
	}
}

// toDesktop passes on what comes from a page. It runs in the loop that reads the Hub.
func (d *Daemon) toDesktop(ctx context.Context, raw json.RawMessage) {
	var f protocol.DesktopFrame
	if json.Unmarshal(raw, &f) != nil || f.Viewer == "" {
		return
	}
	k := &d.desk
	k.mu.Lock()
	defer k.mu.Unlock()
	if f.Start && k.tell == nil {
		k.start(ctx, d)
	}
	if k.tell == nil {
		return
	}
	if f.Start {
		k.viewers[f.Viewer] = true
		k.idle.Stop()
	}
	if f.Leave {
		delete(k.viewers, f.Viewer)
		if len(k.viewers) == 0 {
			k.idle.Reset(20 * time.Second) // he may only have loaded the page again
		}
	}
	select {
	case k.tell <- f:
	default: // it hangs. A gap in what he typed would be worse than the end
		k.end()
	}
}

// start has the program run. With k.mu held.
func (k *desk) start(ctx context.Context, d *Daemon) {
	ctx, end := context.WithCancel(ctx)
	tell := make(chan protocol.DesktopFrame, 1024)
	k.tell, k.end, k.viewers, k.idle = tell, end, map[string]bool{}, time.AfterFunc(time.Hour, end)
	go func() {
		why := k.run(ctx, d, tell)
		end()
		k.mu.Lock()
		viewers := k.viewers
		if k.why != "" {
			why, k.why = k.why, ""
		}
		if k.tell == tell {
			k.tell, k.viewers = nil, nil
			k.idle.Stop()
		}
		k.mu.Unlock()
		for v := range viewers {
			d.desktopToHub(ctx, protocol.DesktopFrame{Viewer: v, Over: why})
		}
	}()
}

func (k *desk) run(ctx context.Context, d *Daemon, tell <-chan protocol.DesktopFrame) string {
	s := d.desktopStanding(ctx)
	if ctx.Err() != nil {
		return "ended"
	}
	d.desktopToHub(ctx, protocol.DesktopFrame{Way: s.Way})
	if s.Way != protocol.WayOpen {
		return desktopWhy(s.Way)
	}
	cmd := exec.CommandContext(ctx, s.Program, "desktop", "serve") // #nosec G204 -- this program itself
	in, err := cmd.StdinPipe()
	if err != nil {
		return "ended"
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "ended"
	}
	wrong := &lastLines{}
	cmd.Stderr = wrong
	if err = cmd.Start(); err != nil {
		Log.Printf("%q cannot show its screen: %v", d.cfg.NodeName, err)
		return "ended"
	}
	go func() {
		w := json.NewEncoder(in)
		for {
			select {
			case <-ctx.Done():
				_ = in.Close()
				return
			case f := <-tell:
				if w.Encode(f) != nil {
					return
				}
			}
		}
	}()
	lines := bufio.NewReaderSize(out, 256<<10)
	for {
		raw, err := lines.ReadBytes('\n')
		if err != nil {
			break
		}
		var f protocol.DesktopFrame
		if json.Unmarshal(raw, &f) != nil {
			continue
		}
		if f.Over == "" {
			d.desktopToHub(ctx, f)
			continue
		}
		k.left(f.Viewer, 20*time.Second)
		way := d.desktopLost(ctx, f.Over)
		if way == "" {
			f.Over = desktopWhy(f.Over)
			d.desktopToHub(ctx, f)
			continue
		}
		f.Over = desktopWhy(way)
		d.desktopToHub(ctx, protocol.DesktopFrame{Way: way})
		d.desktopToHub(ctx, f)
		k.left(f.Viewer, 0) // a program keeps what it was allowed when it began, so the next page has a new one
	}
	err = cmd.Wait()
	if said := wrong.String(); said != "" && ctx.Err() == nil {
		Log.Printf("%q no longer shows its screen: %v %s", d.cfg.NodeName, err, said)
	}
	return "ended"
}

// left is when one page no longer looks. Without another the program goes after a while.
func (k *desk) left(viewer string, after time.Duration) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.viewers, viewer)
	if len(k.viewers) == 0 && k.idle != nil {
		k.idle.Reset(after)
	}
}

// desktopLost is how this device stands once its program has lost the screen, or nothing if
// it ended for another reason.
func (d *Daemon) desktopLost(ctx context.Context, over string) string {
	switch over {
	case desktop.NotAllowed:
		return protocol.WayAsks
	case desktop.NoScreen:
		return protocol.WayNone
	case desktop.NoDisplay:
		return protocol.WayDark
	case "stopped", "failed": // the program cannot tell why, one that has just begun can
		if way := d.desktopStanding(ctx).Way; ctx.Err() == nil {
			return way
		}
	}
	return ""
}

// desktopWhy is for the owner, except for what his page knows by itself.
func desktopWhy(over string) string {
	switch over {
	case "cut":
		return say.T("有人在这台设备上点了「断开」")
	case protocol.WayAsks:
		return say.T("这台设备的系统还没有允许 Alex 看屏幕")
	case protocol.WayNone:
		return say.T("这台设备没有图形桌面")
	case protocol.WayDark:
		return say.T("这台设备现在没有可用的显示器，打开盖子或接上显示器再试")
	case protocol.WayUnfit:
		return say.T("这台设备的系统还不支持远程桌面")
	case protocol.WayOff, protocol.WayClosed:
		return say.T("这台设备的远程桌面没有打开")
	case "taken":
		return over
	}
	return "ended"
}

// stop ends it for whoever looks.
func (k *desk) stop(why string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.tell == nil {
		return
	}
	k.why = why
	k.end()
}

// leave is when the Hub is gone, and with it the way back to the pages. Those that have a
// way of their own keep it for a moment: they come back over the Hub as well.
func (k *desk) leave() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.tell != nil {
		k.viewers = map[string]bool{}
		k.idle.Reset(20 * time.Second)
	}
}

func (d *Daemon) desktopToHub(ctx context.Context, f protocol.DesktopFrame) {
	d.mu.Lock()
	c, registered := d.conn, d.nodeID != ""
	d.mu.Unlock()
	if c == nil || !registered {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	raw, _ := json.Marshal(f)
	if d.writeWire(ctx, c, protocol.WireMessage{Method: protocol.MethodDesktopFrame, Params: raw}) != nil {
		_ = c.CloseNow()
	}
}

// lastLines keeps the end of what a program said of what went wrong.
type lastLines struct {
	mu  sync.Mutex
	raw []byte
}

func (l *lastLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.raw = append(l.raw, p...)
	l.raw = l.raw[max(0, len(l.raw)-2000):]
	return len(p), nil
}

func (l *lastLines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.TrimSpace(string(l.raw))
}

// StartedByDevice refuses whoever runs the program of the screen without being the one of
// this device. An executor has no business with it.
func StartedByDevice() error {
	raw, err := exec.CommandContext(context.Background(), "ps", "-o", "args=", "-p", strconv.Itoa(os.Getppid())).Output() // #nosec G204 -- a number
	said := strings.Fields(string(raw))
	for i, word := range said {
		if i > 0 && i+1 < len(said) && (word == "node" && said[i+1] == "up" || word == "hub" && said[i+1] == "serve") {
			return nil
		}
	}
	if err != nil {
		return err
	}
	return say.Errorf("远程桌面只由这台设备上的 Alex 自己启动")
}
