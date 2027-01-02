package browser

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/version"
)

const (
	tick    = 20 * time.Second
	asleep  = 30 * time.Minute // without anybody, the pages of a conversation are closed and only remembered
	idle    = 2 * time.Minute  // he took the browser over and does nothing in it
	patient = 45 * time.Second // how long a step waits for him to give it back
	defW    = 1280
	defH    = 800
)

// keeper has the one browser of this device. It belongs to no turn and not to the
// device program, so pages and sign-ins outlast both.
type keeper struct {
	dir    string
	chrome *chrome
	places *places
	hidden string // the page that only the keeper uses, see putLogins
	began  time.Time

	mu      sync.Mutex
	talks   map[string]*talk
	tabs    map[string]*tab // by target
	mine    map[string]*tab // by the keeper's own session with the page
	byAgent map[string]*tab // by an agent's session with it
	routes  map[string]*agent
	making  int // pages asked for that are not there yet
	popup   struct {
		of *talk
		at time.Time
	}
	stored []byte // the sign-ins that end with the browser, as last written down
	quits  chan struct{}
	once   sync.Once
}

// talk is a conversation with what it has open.
type talk struct {
	id      string
	tabs    []*tab
	at      *tab
	slept   []string // what was open when it was closed
	sleptAt int      // and which of them was looked at
	waking  sync.Mutex
	agents  map[*agent]bool
	viewers map[*viewer]bool
	used    time.Time

	step   *Step     // what the agent is doing
	last   *Step     // or did last
	asks   string    // what it wants him to do here
	held   bool      // he has taken it over
	hand   time.Time // when he last did something
	moved  time.Time // when anybody last did
	owed   bool      // the agent was turned away meanwhile
	freed  chan struct{}
	cursor *cursor

	w, h int
	dpr  float64
	rev  int
}

// Step is one thing an agent does in the browser.
type Step struct {
	Name   string `json:"name"`
	Target string `json:"target,omitempty"`
}

type cursor struct {
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	Down bool    `json:"down,omitempty"`
}

type tab struct {
	id          string
	talk        *talk
	title, url  string
	visited     string // what was last counted as opened
	session     string
	want        string // where he wants to go, said before the page could be spoken to
	loading     bool
	crashed     bool
	back, ahead bool
	dialog      *dialog
	fixed       bool // the agent set its size
	w, h        int

	casting bool
	rough   bool // smaller pictures, for the way to him is slow
	unacked int
	acked   time.Time
	ack     func() // asks for the next one, when it is time for it
	later   *time.Timer
	frame   []byte
	seq     int
}

type dialog struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Preset  string `json:"preset,omitempty"`
}

func socketPath(dir string) string { return filepath.Join(dir, "browser", "keep.at") }

// Keep has the browser of this device until nobody has used it for a while, ctx ends or
// another version takes over. A second one leaves at once.
func Keep(ctx context.Context, dir, socket string) error {
	home := filepath.Join(dir, "browser")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(home, "keep.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return nil
	}
	program, profile := Program(), ownerProfile(dir)
	if program == "" {
		return errors.New("no browser on this device")
	}
	if err = os.MkdirAll(profile, 0o700); err != nil {
		return err
	}
	if err = leaveProfile(profile); err != nil {
		return err
	}
	k := &keeper{dir: dir, began: time.Now(), talks: map[string]*talk{}, tabs: map[string]*tab{}, mine: map[string]*tab{},
		byAgent: map[string]*tab{}, routes: map[string]*agent{}, quits: make(chan struct{})}
	k.recall()
	if k.places, err = openPlaces(dir); err != nil {
		return err
	}
	defer func() { _ = k.places.db.Close() }()
	if k.chrome, err = startChrome(program, profile, k.hear); err != nil {
		return err
	}
	defer k.close()
	if err = k.chrome.ask("", "Target.setDiscoverTargets", map[string]any{"discover": true}, nil); err != nil {
		return err
	}
	k.signInAgain()
	_ = os.Remove(socket)
	listen, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	if err = errors.Join(os.Chmod(socket, 0o600), os.WriteFile(socketPath(dir), []byte(socket), 0o600)); err != nil {
		return errors.Join(err, listen.Close())
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	srv := &http.Server{Handler: k.routesOf(ctx), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(listen) }()
	defer func() { _ = srv.Close() }()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-k.quits:
			return nil
		case <-k.chrome.gone:
			return errBrowserGone
		case <-time.After(tick):
			if k.rest(time.Now()) {
				return nil
			}
		}
	}
}

func (k *keeper) routesOf(ctx context.Context) http.Handler {
	mux := http.NewServeMux()
	socket := func(serve func(context.Context, *websocket.Conn, string)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
			if err != nil {
				return
			}
			defer func() { _ = ws.CloseNow() }()
			ws.SetReadLimit(longest)
			id := r.PathValue("talk")
			if err := k.wake(id); err != nil {
				_ = ws.Close(websocket.StatusInternalError, "no browser")
				return
			}
			serve(ctx, ws, id)
		}
	}
	mux.HandleFunc("GET /agent/{talk}", socket(k.serveAgent))
	mux.HandleFunc("GET /view/{talk}", socket(k.serveViewer))
	mux.HandleFunc("GET /about", func(w http.ResponseWriter, _ *http.Request) {
		k.mu.Lock()
		defer k.mu.Unlock()
		busy := false
		for _, t := range k.talks {
			busy = busy || t.step != nil || t.held || len(t.agents) > 0 || time.Since(t.moved) < time.Minute // one who only looks gets the pages again
		}
		_ = json.NewEncoder(w).Encode(about{Build: build(), Busy: busy})
	})
	mux.HandleFunc("POST /quit", func(http.ResponseWriter, *http.Request) { k.once.Do(func() { close(k.quits) }) })
	mux.HandleFunc("POST /import", func(w http.ResponseWriter, r *http.Request) {
		var t Taken
		if json.NewDecoder(r.Body).Decode(&t) != nil {
			http.Error(w, "", http.StatusBadRequest)
			return
		}
		got, err := k.bring(t)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(got)
	})
	mux.HandleFunc("POST /step/{talk}", func(w http.ResponseWriter, r *http.Request) {
		var s Step
		if json.NewDecoder(r.Body).Decode(&s) != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]bool{"held": k.step(r.Context(), r.PathValue("talk"), s)})
	})
	mux.HandleFunc("POST /asks/{talk}", func(w http.ResponseWriter, r *http.Request) {
		var s Step
		if json.NewDecoder(r.Body).Decode(&s) != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		k.mu.Lock()
		defer k.mu.Unlock()
		t := k.talk(r.PathValue("talk"))
		t.asks, t.step = s.Target, nil
		k.touch(t)
	})
	return mux
}

type about struct {
	Build string `json:"build"`
	Busy  bool   `json:"busy"`
}

func build() string { return version.Version + " " + version.Commit }

// step says what the agent is about to do, or with no name that it is done with that. It
// waits while he has the browser himself, and is told if he goes on having it.
func (k *keeper) step(ctx context.Context, id string, s Step) (held bool) {
	k.mu.Lock()
	t := k.talk(id)
	t.used = time.Now()
	if s.Name == "" {
		t.step, t.moved = nil, time.Now()
		k.touch(t)
		k.mu.Unlock()
		return false
	}
	if t.held && time.Since(t.hand) > idle {
		k.free(t)
	}
	if t.held {
		t.owed = true
		k.touch(t)
		freed := t.freed
		k.mu.Unlock()
		select {
		case <-freed:
		case <-time.After(patient):
			return true
		case <-ctx.Done():
			return true
		}
		k.mu.Lock()
	}
	t.step, t.last, t.asks, t.owed = &s, &s, "", false
	t.stir()
	k.touch(t)
	k.mu.Unlock()
	return false
}

// free gives the browser back to the agent. With k.mu held.
func (k *keeper) free(t *talk) {
	if t.held {
		close(t.freed)
	}
	t.held, t.owed, t.asks = false, false, ""
	k.touch(t)
}

func (k *keeper) talk(id string) *talk {
	t := k.talks[id]
	if t == nil {
		t = &talk{id: id, agents: map[*agent]bool{}, viewers: map[*viewer]bool{}, w: defW, h: defH, dpr: 1, used: time.Now()}
		k.talks[id] = t
	}
	return t
}

// touch has everybody who looks at a conversation hear how it stands now.
func (k *keeper) touch(t *talk) {
	t.rev++
	for v := range t.viewers {
		v.wake()
	}
}

// open makes a page for a conversation and waits until it is there.
func (k *keeper) open(t *talk, url string) (string, error) {
	k.mu.Lock()
	k.making++
	k.mu.Unlock()
	got := make(chan message, 1)
	k.chrome.send("", "Target.createTarget", map[string]any{"url": url, "newWindow": true}, func(m message) {
		k.made(t, m)
		got <- m
	})
	select {
	case m := <-got:
		if m.Error != nil {
			return "", fmt.Errorf("no page: %s", m.Error)
		}
		var at target
		return at.ID, json.Unmarshal(m.Result, &at)
	case <-time.After(20 * time.Second):
		return "", errors.New("no page")
	}
}

// made is the answer to a page that was asked for, by the keeper for itself without t. Those who had to hold back what they
// heard of a new page can know now whose it is.
func (k *keeper) made(t *talk, got message) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.making--
	var at target
	if got.Error == nil && json.Unmarshal(got.Result, &at) == nil && at.ID != "" {
		if t == nil {
			k.hidden = at.ID
		} else {
			k.own(at, t)
		}
	}
	for _, of := range k.talks {
		for a := range of.agents {
			held := a.held
			a.held = nil
			for _, m := range held {
				k.toAgent(a, m)
			}
		}
	}
}

// own puts a page to a conversation and begins to listen to it. With k.mu held.
func (k *keeper) own(at target, t *talk) *tab {
	if b := k.tabs[at.ID]; b != nil {
		return b
	}
	b := &tab{id: at.ID, talk: t, title: at.Title, url: at.URL}
	k.tabs[b.id] = b
	t.tabs = append(t.tabs, b)
	if t.at == nil || t.step != nil || at.Opener != "" {
		t.at = b
	}
	k.touch(t)
	k.chrome.send("", "Target.attachToTarget", map[string]any{"targetId": b.id, "flatten": true}, func(m message) {
		var got struct {
			Session string `json:"sessionId"`
		}
		if m.Error != nil || json.Unmarshal(m.Result, &got) != nil {
			return
		}
		k.mu.Lock()
		defer k.mu.Unlock()
		if k.tabs[b.id] != b {
			return
		}
		b.session = got.Session
		k.mine[b.session] = b
		k.chrome.send(b.session, "Page.enable", nil, nil)
		k.fit(b)
		k.cast(t)
		if b.want != "" {
			k.chrome.send(b.session, "Page.navigate", map[string]any{"url": b.want}, nil)
		}
	})
	return b
}

// whose tells a page's conversation: who opened it has it. With k.mu held.
func (k *keeper) whose(at target) *tab {
	if at.ID == k.hidden {
		return nil
	}
	if b := k.tabs[at.ID]; b != nil {
		return b
	}
	if from := k.tabs[at.Opener]; from != nil {
		return k.own(at, from.talk)
	}
	// A link that hides from the new page who opened it hides it from here as well, but
	// the page with the link has said a moment ago that it opens one.
	if k.making == 0 && k.popup.of != nil && time.Since(k.popup.at) < 3*time.Second {
		of := k.popup.of
		k.popup.of = nil
		at.Opener = "?"
		return k.own(at, of)
	}
	return nil
}

// show turns to a page. With k.mu held.
func (k *keeper) show(b *tab) {
	if b.talk.at == b {
		return
	}
	b.talk.at = b
	k.cast(b.talk)
	k.touch(b.talk)
}

// hear gets all events of the browser, in order.
func (k *keeper) hear(m message) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if a := k.routes[m.Session]; a != nil {
		k.toAgent(a, m)
		return
	}
	if m.Session != "" {
		if b := k.mine[m.Session]; b != nil {
			k.onPage(b, m)
		}
		return
	}
	var p struct {
		ID   string `json:"targetId"`
		Info target `json:"targetInfo"`
	}
	_ = json.Unmarshal(m.Params, &p)
	switch m.Method {
	case "Target.targetCreated", "Target.targetInfoChanged":
		if p.Info.Type != "page" {
			return
		}
		if b := k.whose(p.Info); b != nil && (b.title != p.Info.Title || b.url != p.Info.URL) {
			b.title, b.url = p.Info.Title, p.Info.URL
			k.touch(b.talk)
		}
	case "Target.targetCrashed":
		if b := k.tabs[p.ID]; b != nil {
			b.crashed, b.casting = true, false
			k.touch(b.talk)
		}
	case "Target.targetDestroyed":
		if b := k.tabs[p.ID]; b != nil {
			k.lost(b)
		}
	}
}

// lost forgets a page that is closed, and turns to the one beside it. With k.mu held.
func (k *keeper) lost(b *tab) {
	t := b.talk
	i := slices.Index(t.tabs, b)
	t.tabs = slices.Delete(t.tabs, i, i+1)
	delete(k.tabs, b.id)
	delete(k.mine, b.session)
	if t.at == b {
		t.at = nil
		if len(t.tabs) > 0 {
			t.at = t.tabs[min(i, len(t.tabs)-1)]
			k.cast(t)
		}
	}
	k.touch(t)
}

// onPage is what a page says to the keeper itself. With k.mu held.
func (k *keeper) onPage(b *tab, m message) {
	var p struct {
		Data    string `json:"data"`
		Session int    `json:"sessionId"`
		Frame   struct {
			Parent string `json:"parentId"`
		} `json:"frame"`
		Type    string `json:"type"`
		Message string `json:"message"`
		Preset  string `json:"defaultPrompt"`
	}
	switch m.Method {
	case "Page.screencastFrame":
		if json.Unmarshal(m.Params, &p) == nil {
			k.drawn(b, p.Data, p.Session)
		}
		return
	case "Page.windowOpen":
		k.popup.of, k.popup.at = b.talk, time.Now()
		return
	case "Page.frameStartedLoading":
		b.loading, b.crashed = true, false
	case "Page.frameStoppedLoading":
		b.loading = false
		k.ways(b)
		k.name(b)
	case "Page.frameNavigated":
		if json.Unmarshal(m.Params, &p) != nil || p.Frame.Parent != "" {
			return
		}
		b.visited = ""
		k.ways(b)
		k.name(b)
	case "Page.navigatedWithinDocument":
		k.ways(b)
		k.name(b)
		return
	case "Page.javascriptDialogOpening":
		_ = json.Unmarshal(m.Params, &p)
		b.dialog = &dialog{Type: p.Type, Message: p.Message, Preset: p.Preset}
	case "Page.javascriptDialogClosed":
		b.dialog = nil
	default:
		return
	}
	k.touch(b.talk)
}

// name reads the title of a page, which the browser does not tell of by itself when the
// page changes it. With k.mu held.
func (k *keeper) name(b *tab) {
	k.chrome.send("", "Target.getTargetInfo", map[string]any{"targetId": b.id}, func(m message) {
		var got struct {
			Info target `json:"targetInfo"`
		}
		if m.Error != nil || json.Unmarshal(m.Result, &got) != nil {
			return
		}
		k.mu.Lock()
		defer k.mu.Unlock()
		if b.title != got.Info.Title || b.url != got.Info.URL {
			b.title, b.url = got.Info.Title, got.Info.URL
			if at := (Place{URL: b.url, Title: b.title, Last: time.Now()}); strings.HasPrefix(b.url, "http") {
				if b.visited != b.url {
					b.visited, at.Count = b.url, 1
				}
				go k.places.visit(at)
			}
			k.touch(b.talk)
		}
	})
}

// ways looks whether there is a page before and after this one. With k.mu held.
func (k *keeper) ways(b *tab) {
	k.chrome.send(b.session, "Page.getNavigationHistory", nil, func(m message) {
		var h struct {
			At  int `json:"currentIndex"`
			All []struct {
				URL string `json:"url"`
			} `json:"entries"`
		}
		if json.Unmarshal(m.Result, &h) != nil {
			return
		}
		k.mu.Lock()
		defer k.mu.Unlock()
		if back, ahead := h.At > 0 && h.At < len(h.All) && (h.At > 1 || h.All[0].URL != "about:blank"), h.At < len(h.All)-1; back != b.back || ahead != b.ahead {
			b.back, b.ahead = back, ahead
			k.touch(b.talk)
		}
	})
}

// fit gives a page the size of the place where it is looked at, unless the agent wants
// to see it at another one. With k.mu held.
func (k *keeper) fit(b *tab) {
	if b.session == "" {
		return
	}
	if !b.fixed {
		b.w, b.h = b.talk.w, b.talk.h
	}
	k.chrome.send(b.session, "Emulation.setDeviceMetricsOverride", map[string]any{"width": b.w, "height": b.h, "deviceScaleFactor": b.talk.dpr, "mobile": false}, nil)
}

func (k *keeper) fix(b *tab, w, h int) {
	b.fixed, b.w, b.h = true, w, h
	k.fit(b)
	k.recast(b)
	k.touch(b.talk)
}

// wake opens again what a conversation had open when it was last looked after.
func (k *keeper) wake(id string) error {
	k.mu.Lock()
	t := k.talk(id)
	t.used = time.Now()
	k.mu.Unlock()
	t.waking.Lock()
	defer t.waking.Unlock()
	k.mu.Lock()
	urls, at := t.slept, t.sleptAt
	t.slept = nil
	k.mu.Unlock()
	for i, url := range urls {
		target, err := k.open(t, url)
		if err != nil {
			return err
		}
		if i == at {
			k.mu.Lock()
			if b := k.tabs[target]; b != nil {
				k.show(b)
			}
			k.mu.Unlock()
		}
	}
	return nil
}

// rest writes down what has to be there after the browser ended, and closes what
// nobody uses. It says whether the browser can end as well.
func (k *keeper) rest(now time.Time) bool {
	k.keepSignIns()
	var close []string
	k.mu.Lock()
	active := now.Sub(k.began) < asleep
	for _, t := range k.talks {
		if len(t.viewers) > 0 || t.step != nil {
			t.used = now
		}
		if now.Sub(t.used) < asleep {
			active = true
			continue
		}
		for a := range t.agents {
			a.out.end()
		}
		if len(t.tabs) > 0 {
			t.slept, t.sleptAt = t.open()
			for _, b := range t.tabs {
				close = append(close, b.id)
			}
		}
		k.free(t)
	}
	k.remember()
	k.mu.Unlock()
	for _, id := range close {
		_ = k.chrome.ask("", "Target.closeTarget", map[string]any{"targetId": id}, nil)
	}
	return !active
}

// open lists what is open, and which of it is looked at.
func (t *talk) open() (urls []string, at int) {
	for _, b := range t.tabs {
		if b.url == "" || b.url == "about:blank" {
			continue
		}
		if b == t.at {
			at = len(urls)
		}
		urls = append(urls, b.url)
	}
	return urls, at
}

func (k *keeper) close() {
	k.keepSignIns()
	k.mu.Lock()
	for _, t := range k.talks {
		if len(t.tabs) > 0 {
			t.slept, t.sleptAt = t.open()
		}
	}
	k.remember()
	k.mu.Unlock()
	k.chrome.quit()
}

type remembered struct {
	Tabs []string  `json:"tabs"`
	At   int       `json:"at"`
	Used time.Time `json:"used"`
}

func (k *keeper) memory() string { return filepath.Join(k.dir, "browser", "open.json") }

// remember writes down what is open. With k.mu held.
func (k *keeper) remember() {
	all := map[string]remembered{}
	for id, t := range k.talks {
		urls, at := t.slept, t.sleptAt
		if len(t.tabs) > 0 {
			urls, at = t.open()
		}
		if len(urls) > 0 && time.Since(t.used) < stays {
			all[id] = remembered{Tabs: urls, At: at, Used: t.used}
		}
	}
	raw, _ := json.Marshal(all)
	_ = replace(k.memory(), raw)
}

func (k *keeper) recall() {
	all := map[string]remembered{}
	raw, err := os.ReadFile(k.memory())
	if err != nil || json.Unmarshal(raw, &all) != nil {
		return
	}
	for id, was := range all {
		t := k.talk(id)
		t.slept, t.sleptAt, t.used = was.Tabs, was.At, was.Used
	}
}

func (k *keeper) signIns() string { return filepath.Join(k.dir, "browser", "session-cookies.json") }

// keepSignIns writes down the cookies that the browser itself would forget when it
// ends. Many sites sign somebody in with just those.
func (k *keeper) keepSignIns() {
	var got struct {
		Cookies []map[string]any `json:"cookies"`
	}
	if k.chrome.ask("", "Storage.getCookies", nil, &got) != nil {
		return
	}
	keep := []map[string]any{}
	for _, c := range got.Cookies {
		if c["session"] == true {
			keep = append(keep, settable(c))
		}
	}
	slices.SortFunc(keep, func(a, b map[string]any) int {
		return cmp.Compare(fmt.Sprint(a["domain"], a["path"], a["name"]), fmt.Sprint(b["domain"], b["path"], b["name"]))
	})
	raw, _ := json.Marshal(keep)
	if string(raw) == string(k.stored) {
		return
	}
	if replace(k.signIns(), raw) == nil {
		k.stored = raw
	}
}

// settable is a cookie as it was read, without what only says something about it.
func settable(c map[string]any) map[string]any {
	if c["session"] == true {
		delete(c, "expires")
	}
	delete(c, "session")
	delete(c, "size")
	return c
}

func (k *keeper) signInAgain() {
	var cookies []map[string]any
	raw, err := os.ReadFile(k.signIns())
	if err != nil || json.Unmarshal(raw, &cookies) != nil {
		return
	}
	for _, c := range cookies { // one that is not taken does not keep out the others
		_ = k.chrome.ask("", "Storage.setCookies", map[string]any{"cookies": []any{c}}, nil)
	}
}

// Brought is what came of an import.
type Brought struct {
	Sites   []string `json:"sites"`  // whose cookies are all there now
	Failed  []string `json:"failed"` // or not
	History int      `json:"history"`
	Marks   int      `json:"marks"`
	Logins  int      `json:"logins"`
	Without string   `json:"without,omitempty"` // why there are no passwords
	None    []string `json:"none,omitempty"`    // of these there was no sign-in
}

// bring puts in what he took from another browser.
func (k *keeper) bring(t Taken) (Brought, error) {
	out, good := Brought{Sites: []string{}, Failed: append([]string{}, t.Unread...), History: len(t.History), Marks: len(t.Marks), Without: t.Without, None: t.None}, map[string]bool{}
	for _, c := range t.Cookies {
		host, _ := c["domain"].(string)
		site := siteOf(host)
		ok := k.chrome.ask("", "Storage.setCookies", map[string]any{"cookies": []any{c}}, nil) == nil
		if before, seen := good[site]; seen {
			ok = ok && before
		}
		good[site] = ok
	}
	for _, site := range slices.Sorted(maps.Keys(good)) {
		if good[site] {
			out.Sites = append(out.Sites, site)
		} else {
			out.Failed = append(out.Failed, site)
		}
	}
	k.keepSignIns()
	if len(t.Logins) > 0 {
		n, err := k.putLogins(t.Logins)
		if out.Logins = n; err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		if left := len(t.Logins) - n; n == 0 {
			out.Without = say.T("浏览器没能存下密码")
		} else if left > 0 {
			out.Without = say.T("有 %d 个密码没能存下", left)
		}
	}
	return out, k.places.add(t)
}

// replace writes a file so that nobody ever reads half of it.
func replace(path string, raw []byte) error {
	tmp := path + ".new"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
