package browser

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// device is one with a real browser, whose keeper the test can end and start again.
type device struct {
	t    *testing.T
	dir  string
	ctx  context.Context
	stop func()
}

func newDevice(t *testing.T) *device {
	t.Helper()
	if testing.Short() || !Ready() {
		t.Skip("needs a browser and npx")
	}
	dir, err := os.MkdirTemp("/tmp", "alexb") // the path of a socket may not be long
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	d := &device{t: t, dir: dir, ctx: t.Context()}
	d.start()
	t.Cleanup(func() { d.stop() })
	return d
}

func (d *device) start() {
	d.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	over := make(chan error, 1)
	go func() { over <- Keep(ctx, d.dir, filepath.Join(d.dir, "k.sock")) }()
	d.stop = func() {
		cancel()
		if err := <-over; err != nil {
			d.t.Error(err)
		}
		over <- nil
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, _, ok := running(d.ctx, d.dir); ok {
			return
		}
		if time.Now().After(end) {
			d.t.Fatal("the keeper did not start")
		}
	}
}

func (d *device) keeper() *Keeper {
	k, _, ok := running(d.ctx, d.dir)
	if !ok {
		d.t.Fatal("no keeper")
	}
	return k
}

// executor is one that has the browser for a conversation.
type executor struct {
	t     *testing.T
	in    io.WriteCloser
	lines *bufio.Scanner
	n     int
	ended chan error
}

func (d *device) executor(talk string) *executor {
	d.t.Helper()
	in, tell := io.Pipe()
	hear, out := io.Pipe()
	e := &executor{t: d.t, in: tell, lines: bufio.NewScanner(hear), ended: make(chan error, 1)}
	e.lines.Buffer(nil, longest)
	go func() {
		e.ended <- Serve(d.ctx, in, out, d.dir, "ses_"+talk, talk)
		_ = out.Close()
	}()
	d.t.Cleanup(func() { _ = tell.Close() })
	e.ask("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "t", "version": "1"}})
	_, _ = io.WriteString(tell, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n")
	return e
}

func (e *executor) ask(method string, params any) string {
	e.t.Helper()
	e.n++
	if params == nil {
		params = struct{}{}
	}
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": e.n, "method": method, "params": params})
	if _, err := e.in.Write(append(raw, '\n')); err != nil {
		e.t.Fatal(err)
	}
	for e.lines.Scan() {
		if strings.Contains(e.lines.Text(), fmt.Sprintf(`"id":%d`, e.n)) {
			return e.lines.Text()
		}
	}
	e.t.Fatalf("%s: no answer", method)
	return ""
}

func (e *executor) do(tool string, args map[string]any) string {
	e.t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	return e.ask("tools/call", map[string]any{"name": tool, "arguments": args})
}

// watcher is a page of the owner.
type watcher struct {
	t    *testing.T
	ws   *websocket.Conn
	ctx  context.Context
	seen chan Seen
	pics chan [2]int
	said chan string
	told chan []Place
}

func (d *device) watch(talk string) *watcher {
	d.t.Helper()
	ws, err := d.keeper().View(d.ctx, talk)
	if err != nil {
		d.t.Fatal(err)
	}
	w := &watcher{t: d.t, ws: ws, ctx: d.ctx, seen: make(chan Seen, 1000), pics: make(chan [2]int, 1000), said: make(chan string, 10), told: make(chan []Place, 10)}
	d.t.Cleanup(func() { _ = ws.CloseNow() })
	go func() {
		for {
			kind, raw, err := ws.Read(w.ctx)
			if err != nil {
				return
			}
			if kind == websocket.MessageBinary {
				w.pics <- [2]int{int(binary.BigEndian.Uint16(raw)), int(binary.BigEndian.Uint16(raw[2:]))}
				w.do(said{Do: "drawn"})
				continue
			}
			var c struct {
				Copied *string `json:"copied"`
				Found  []Place `json:"found"`
				Marks  []Place `json:"marks"`
			}
			if _ = json.Unmarshal(raw, &c); c.Copied != nil {
				w.said <- *c.Copied
				continue
			}
			if c.Found != nil || c.Marks != nil {
				w.told <- append(c.Found, c.Marks...)
				continue
			}
			var s Seen
			_ = json.Unmarshal(raw, &s)
			w.seen <- s
		}
	}()
	return w
}

func (w *watcher) do(s said) {
	raw, _ := json.Marshal(s)
	_ = w.ws.Write(w.ctx, websocket.MessageText, raw)
}

func (w *watcher) until(what string, ok func(Seen) bool) Seen {
	w.t.Helper()
	var last Seen
	for end := time.After(15 * time.Second); ; {
		select {
		case last = <-w.seen:
			if ok(last) {
				return last
			}
		case <-end:
			w.t.Fatalf("never saw %s, last %+v", what, last)
		}
	}
}

func site(t *testing.T) string {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/login":
			http.SetCookie(w, &http.Cookie{Name: "sess", Value: "S1", Path: "/", HttpOnly: true})
			http.SetCookie(w, &http.Cookie{Name: "kept", Value: "K1", Path: "/", MaxAge: 9000})
			_, _ = io.WriteString(w, "<title>in</title>")
		case "/form":
			_, _ = io.WriteString(w, `<title>form</title><form method=post><input name=u autocomplete=username><input name=p type=password autocomplete=current-password><button>in</button></form>`)
		case "/who":
			_, _ = fmt.Fprintf(w, "<title>who</title>cookies: %s", r.Header.Get("Cookie"))
		default:
			_, _ = fmt.Fprintf(w, `<title>page %s</title><body style="margin:0"><input id=i style="position:absolute;left:0;top:0;width:200px;height:40px">
<button id=b style="position:absolute;left:0;top:50px;width:200px;height:40px" onclick="document.title='clicked'">go</button>
<a style="position:absolute;left:0;top:100px;width:200px;height:40px" href="/hidden" target=_blank rel=noopener>link</a>`, r.URL.Path)
		}
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func hasTitle(title string) func(Seen) bool {
	return func(s Seen) bool {
		for _, tab := range s.Tabs {
			if tab.ID == s.At && tab.Title == title {
				return true
			}
		}
		return false
	}
}

func has(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, one := range want {
		if no, ok := strings.CutPrefix(one, "!"); ok == strings.Contains(got, no) {
			t.Fatalf("want %q in %s", one, got)
		}
	}
}

// Two conversations share the sign-ins and nothing else, also after the browser ended.
func TestConversationsShareSignInsOnly(t *testing.T) {
	t.Parallel()
	d, url := newDevice(t), site(t)
	a, b := d.executor("a"), d.executor("b")
	a.do("browser_navigate", map[string]any{"url": url + "/login"})
	a.do("browser_navigate", map[string]any{"url": url + "/a"})
	b.do("browser_navigate", map[string]any{"url": url + "/who"})
	has(t, b.do("browser_snapshot", nil), "sess=S1", "kept=K1", "!page /a")
	has(t, a.do("browser_tabs", map[string]any{"action": "list"}), "page /a", "!/who")
	has(t, b.do("browser_tabs", map[string]any{"action": "list"}), "/who", "!page /a")

	// A page that another one opens belongs to the same conversation, also if it hides that.
	a.do("browser_evaluate", map[string]any{"function": "() => { window.open('/popup') }"})
	a.do("browser_evaluate", map[string]any{"function": "() => { document.querySelector('a').click() }"})
	time.Sleep(time.Second)
	has(t, a.do("browser_tabs", map[string]any{"action": "list"}), "page /popup", "page /hidden")
	has(t, b.do("browser_tabs", map[string]any{"action": "list"}), "!popup", "!hidden")

	d.stop()
	d.start()
	// The executor is the one of before, and its pages are there again.
	has(t, a.do("browser_tabs", map[string]any{"action": "list"}), "page /a", "page /popup")
	b.do("browser_navigate", map[string]any{"url": url + "/who"})
	has(t, b.do("browser_snapshot", nil), "sess=S1", "kept=K1")
}

// He sees what the agent does, takes it over, and the agent goes on with what he left.
func TestHeTakesTheBrowserOver(t *testing.T) {
	t.Parallel()
	d, url := newDevice(t), site(t)
	w, a := d.watch("a"), d.executor("a")
	w.do(said{Do: "size", W: 500, H: 700, DPR: 2})
	a.do("browser_navigate", map[string]any{"url": url + "/a"})
	w.until("the page of the agent", hasTitle("page /a"))
	size := <-w.pics
	for len(w.pics) > 0 || size != [2]int{500, 700} {
		size = <-w.pics
	}

	w.do(said{Do: "take"})
	w.until("that he has it", func(s Seen) bool { return s.Held })
	click := func(x, y float64) {
		w.do(said{Do: "mouse", Type: "mousePressed", X: x, Y: y, Button: "left", Down: 1, Clicks: 1})
		w.do(said{Do: "mouse", Type: "mouseReleased", X: x, Y: y, Button: "left", Clicks: 1})
	}
	click(20, 20)
	w.do(said{Do: "text", Text: "中文"})
	w.do(said{Do: "key", Type: "keyDown", Key: "a", Code: "KeyA", VK: 65, Text: "a"})
	w.do(said{Do: "key", Type: "keyUp", Key: "a", Code: "KeyA", VK: 65})
	w.do(said{Do: "key", Type: "rawKeyDown", Key: "a", Code: "KeyA", VK: 65, Mods: 4, Edit: []string{"selectAll"}})
	copied := ""
	for end := time.Now().Add(5 * time.Second); copied != "中文a" && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		w.do(said{Do: "copy"}) // the page may not have done yet what he typed
		copied = <-w.said
	}
	if copied != "中文a" {
		t.Errorf("copied %q", copied)
	}
	click(20, 70)
	w.until("his click", hasTitle("clicked"))

	done := make(chan string, 1)
	go func() { done <- a.do("browser_snapshot", nil) }()
	w.until("that the agent waits", func(s Seen) bool { return s.Owed })
	select {
	case got := <-done:
		t.Fatal("the agent did not wait:", got)
	case <-time.After(300 * time.Millisecond):
	}
	w.do(said{Do: "give"})
	has(t, <-done, "clicked", "中文a")

	has(t, a.do(handOver, map[string]any{"what": "登录"}), "End your turn")
	w.until("what he has to do", func(s Seen) bool { return s.Asks == "登录" })
	w.do(said{Do: "give"})
	w.until("that it is done", func(s Seen) bool { return s.Asks == "" })

	// His own pages are the agent's as well, and files of the device are no pages.
	w.do(said{Do: "new"})
	w.until("a new page", func(s Seen) bool { return len(s.Tabs) == 2 && s.Tabs[1].ID == s.At })
	w.do(said{Do: "go", URL: "file:///etc/hosts"})
	w.do(said{Do: "go", URL: url + "/mine"})
	w.until("his page", hasTitle("page /mine"))
	has(t, a.do("browser_tabs", map[string]any{"action": "list"}), "page /mine", "!hosts")
	w.do(said{Do: "back"})
	w.until("the page before", func(s Seen) bool { return !hasTitle("page /mine")(s) })
}

// Nothing of the tools is lost, and the one of Alex's own is there before and after the
// program runs.
func TestHandOverIsOffered(t *testing.T) {
	t.Parallel()
	d, url := newDevice(t), site(t)
	a := d.executor("a")
	has(t, a.ask("tools/list", nil), "browser_navigate", handOver)
	a.do("browser_navigate", map[string]any{"url": url})
	has(t, a.ask("tools/list", nil), "browser_navigate", handOver)
}
