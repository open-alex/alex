package desktop

import (
	"errors"
	"io"
	"os"
	"runtime"
	"strconv"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

func init() {
	// The menu of a Mac belongs to the first thread, which main runs on only if nothing
	// has moved it by then.
	if len(os.Args) > 1 && os.Args[1] == "desktop" {
		runtime.LockOSThread()
	}
}

// ownName says that this process has already stepped out of who started it.
const ownName = "ALEX_DESKTOP_OWN"

// StandAlone starts this program anew as one that answers for itself. What the owner lets
// it see and do would otherwise be asked of the program that started it, and then hold for
// everything else that one starts, the executors among them.
func StandAlone() error {
	if os.Getenv(ownName) == "1" {
		return nil
	}
	lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY)
	if err != nil {
		return err
	}
	var prepare func(attr *uintptr) int32
	var flags func(attr *uintptr, flags int16) int32
	var alone func(attr *uintptr, yes int32) int32
	var spawn func(pid *int32, path string, actions uintptr, attr *uintptr, argv, env **byte) int32
	for name, f := range map[string]any{"posix_spawnattr_init": &prepare, "posix_spawnattr_setflags": &flags, "responsibility_spawnattrs_setdisclaim": &alone, "posix_spawn": &spawn} {
		address, err := purego.Dlsym(lib, name)
		if err != nil {
			return err
		}
		purego.RegisterFunc(f, address)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	var attr uintptr
	const inPlace = 0x40 // POSIX_SPAWN_SETEXEC
	if prepare(&attr) != 0 || flags(&attr, inPlace) != 0 || alone(&attr, 1) != 0 {
		return errors.New("this macOS does not let a program answer for itself")
	}
	list := func(all []string) **byte {
		out := make([]*byte, len(all)+1)
		for i, s := range all {
			raw := append([]byte(s), 0)
			out[i] = &raw[0]
		}
		return &out[0]
	}
	argv, env := list(os.Args), list(append(os.Environ(), ownName+"=1"))
	status := spawn(nil, exe, 0, &attr, argv, env)
	runtime.KeepAlive(argv)
	runtime.KeepAlive(env)
	return errors.New("this program could not start itself anew: " + strconv.Itoa(int(status)))
}

// Serve has the screen of this Mac until in ends. It is called on the first thread and
// does not return: the menu needs that thread.
func Serve(in io.Reader, out io.Writer) error {
	m, err := here()
	if err != nil {
		return err
	}
	h := &host{m: m}
	app, err := newMenu(h.cut)
	if err != nil {
		return err
	}
	h.notice = app.show
	go func() {
		h.run(in, out)
		os.Exit(0)
	}()
	app.run()
	return nil
}

// Ask has the system ask whoever sits in front of this Mac to let this program see the
// screen and work the mouse and keyboard, or for only one of the two. Only he can say yes.
func Ask(only string) error {
	if err := load(); err != nil {
		return err
	}
	if only != "hands" && !mac.mayCapture() {
		mac.askCapture()
	}
	if only != "screen" {
		askHands()
	}
	return nil
}

func askHands() {
	if mac.mayPost() {
		return
	}
	pooled(func() {
		mac.trustedAsk(uintptr(dict(named("ApplicationServices", "kAXTrustedCheckOptionPrompt"), uintptr(number(true)))))
	})
	mac.askPost()
}

// Here is how this Mac stands.
func Here() Standing {
	s := Standing{State: State()}
	if s.State != Unsupported {
		s.Sees, s.Types, s.Displays = mac.mayCapture(), mac.mayPost(), displaysHere()
	}
	return s
}

// menu is a small item in the bar at the top of the screen for as long as somebody looks
// at it from afar.
type menu struct {
	app, target id
}

var theMenu struct {
	item id
	cut  func()
}

func newMenu(cut func()) (*menu, error) {
	theMenu.cut = cut
	kind, err := objc.RegisterClass("AlexDesktopMenu", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: sel("showItem:"), Fn: func(self id, _ objc.SEL, _ id) {
			if theMenu.item != 0 {
				return
			}
			bar := class("NSStatusBar").Send(sel("systemStatusBar"))
			theMenu.item = bar.Send(sel("statusItemWithLength:"), float64(-1)).Send(sel("retain"))
			button := theMenu.item.Send(sel("button"))
			image := class("NSImage").Send(sel("imageWithSystemSymbolName:accessibilityDescription:"), text("rectangle.inset.filled.and.cursorarrow"), text("Alex"))
			if image != 0 {
				button.Send(sel("setImage:"), image)
				button.Send(sel("setImagePosition:"), uint64(2))
			}
			button.Send(sel("setTitle:"), text(" 正在被远程操作"))
			m := class("NSMenu").Send(sel("alloc")).Send(sel("init"))
			said := class("NSMenuItem").Send(sel("alloc")).Send(sel("initWithTitle:action:keyEquivalent:"), text("Alex 远程桌面正在使用这台 Mac"), objc.SEL(0), text(""))
			said.Send(sel("setEnabled:"), false)
			m.Send(sel("addItem:"), said)
			end := class("NSMenuItem").Send(sel("alloc")).Send(sel("initWithTitle:action:keyEquivalent:"), text("断开"), sel("cut:"), text(""))
			end.Send(sel("setTarget:"), self)
			m.Send(sel("addItem:"), end)
			theMenu.item.Send(sel("setMenu:"), m)
		}},
		{Cmd: sel("hideItem:"), Fn: func(_ id, _ objc.SEL, _ id) {
			if theMenu.item != 0 {
				class("NSStatusBar").Send(sel("systemStatusBar")).Send(sel("removeStatusItem:"), theMenu.item)
				theMenu.item.Send(sel("release"))
				theMenu.item = 0
			}
		}},
		{Cmd: sel("cut:"), Fn: func(_ id, _ objc.SEL, _ id) { go theMenu.cut() }},
	})
	if err != nil {
		return nil, err
	}
	m := &menu{app: class("NSApplication").Send(sel("sharedApplication")), target: id(kind).Send(sel("alloc")).Send(sel("init"))}
	m.app.Send(sel("setActivationPolicy:"), int(1)) // without a place in the Dock
	return m, nil
}

func (m *menu) show(on bool) {
	what := "hideItem:"
	if on {
		what = "showItem:"
	}
	m.target.Send(sel("performSelectorOnMainThread:withObject:waitUntilDone:"), sel(what), id(0), false)
}

func (m *menu) run() { m.app.Send(sel("run")) }
