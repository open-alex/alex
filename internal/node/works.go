package node

import (
	"cmp"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/capability"
	"github.com/open-alex/alex/internal/connector"
	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/market"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// works is the one list of what this device is at, apart from its turns, which are in
// Daemon.access. Whether the program may end and what the owner sees of it both go by it.
// New ones start under Daemon.mu.
type works struct {
	sync.WaitGroup
	mu      sync.Mutex
	last    int
	on      map[int]protocol.Activity
	changed chan struct{} // made by whoever tells of it
}

func (w *works) start(a protocol.Activity, do func()) {
	a.Since = time.Now()
	w.mu.Lock()
	if w.on == nil {
		w.on = map[int]protocol.Activity{}
	}
	w.last++
	id := w.last
	w.on[id] = a
	w.mu.Unlock()
	w.note()
	w.Go(func() {
		defer w.note()
		defer func() {
			w.mu.Lock()
			delete(w.on, id)
			w.mu.Unlock()
		}()
		do()
	})
}

func (w *works) note() {
	w.mu.Lock()
	ch := w.changed
	w.mu.Unlock()
	select {
	case ch <- struct{}{}:
	default: // nobody listens, or it is told already
	}
}

// list has those of a class, the oldest first.
func (w *works) list(classes ...string) (out []protocol.Activity) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, a := range w.on {
		if slices.Contains(classes, a.Class) {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, func(a, b protocol.Activity) int { return cmp.Or(a.Since.Compare(b.Since), cmp.Compare(a.Kind, b.Kind)) })
	return out
}

func (w *works) finishing() bool { return len(w.list(protocol.WorkFinishes)) > 0 }

// settle gives short work, like writing a file, the time to end. It is called by the
// reader, so nothing new comes in meanwhile.
func (w *works) settle(ctx context.Context) {
	for until := time.Now().Add(worksSettle); w.finishing() && time.Now().Before(until) && ctx.Err() == nil; {
		time.Sleep(20 * time.Millisecond)
	}
}

const worksSettle = 3 * time.Second

// starts puts work on the list and begins it, unless this program is about to end.
func (d *Daemon) starts(a protocol.Activity, do func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.closed {
		d.jobs.start(a, do)
	}
}

// activities is all that this device is at, its turns first.
func (d *Daemon) activities() []protocol.Activity {
	var out []protocol.Activity
	d.mu.Lock()
	for sid, a := range d.access {
		out = append(out, protocol.Activity{Kind: protocol.KindTurn, Class: protocol.WorkGoesOn, For: sid, Since: a.marks.from})
	}
	d.mu.Unlock()
	slices.SortFunc(out, func(a, b protocol.Activity) int { return cmp.Or(a.Since.Compare(b.Since), cmp.Compare(a.For, b.For)) })
	return append(out, d.jobs.list(protocol.WorkAgain, protocol.WorkFinishes)...)
}

// tellPause keeps what is over in a moment from being told at all.
const tellPause = 300 * time.Millisecond

// tellWorks tells the Hub whenever the list has changed. What must not be cut off it also
// writes down here, for the alex command that is asked to restart this program.
func (d *Daemon) tellWorks(ctx context.Context) {
	ch := make(chan struct{}, 1)
	d.jobs.mu.Lock()
	d.jobs.changed = ch
	d.jobs.mu.Unlock()
	d.writeFinishing()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ch:
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(tellPause):
		}
		d.writeFinishing()
		d.telling.Lock()
		d.mu.Lock()
		c, known := d.conn, d.nodeID != ""
		d.mu.Unlock()
		if c != nil && known {
			params, _ := json.Marshal(protocol.NodeActivity{Activities: d.activities()})
			_ = d.writeWire(ctx, c, protocol.WireMessage{Method: protocol.MethodNodeActivity, Params: params})
		}
		d.telling.Unlock()
	}
}

// finishingFile is what one run of the program was at that must not be cut off.
type finishingFile struct {
	Pid  int                 `json:"pid"`
	List []protocol.Activity `json:"list"`
}

func finishingPath(nodeDir string) string { return filepath.Join(nodeDir, "finishing.json") }

func (d *Daemon) writeFinishing() {
	if d.cfg.NodeDir == "" {
		return
	}
	raw, _ := json.Marshal(finishingFile{Pid: os.Getpid(), List: d.jobs.list(protocol.WorkFinishes)})
	path := finishingPath(d.cfg.NodeDir)
	if was, err := os.ReadFile(path); err == nil && string(was) == string(raw) {
		return
	}
	if os.WriteFile(path+".new", raw, 0o600) == nil {
		_ = os.Rename(path+".new", path)
	}
}

// take carries out a request aside from the connection, as the class of it says.
func (d *Daemon) take(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage, do request) error {
	run := func() { do(d, ctx, c, msg) }
	switch msg.Method {
	case protocol.MethodProjectDir, protocol.MethodRepoScan, protocol.MethodRepositoryMap: // each gives its slot back
		select {
		case d.dirSlots <- struct{}{}:
		default:
			return d.writeWire(ctx, c, protocol.WireMessage{ID: msg.ID, Error: wireError(-32003, say.Errorf("目录查询繁忙，请稍后重试"))})
		}
	}
	a := protocol.Activity{Kind: msg.Method, Class: protocol.ClassOf(msg.Method, msg.Params)}
	if a.Class == protocol.WorkLooks {
		go run()
		return nil
	}
	if msg.Method == protocol.MethodAskOnce {
		var q protocol.AskOnceParams
		_ = json.Unmarshal(msg.Params, &q)
		a.For = q.For
	}
	d.starts(a, run)
	return nil
}

type request func(d *Daemon, ctx context.Context, c *websocket.Conn, msg protocol.WireMessage)

// with is a request that is read, carried out and answered by answer.
func with[P any](do func(*Daemon, context.Context) func(P) (any, error)) request {
	return func(d *Daemon, ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) {
		answer(ctx, d, c, msg, do(d, ctx))
	}
}

// through goes on to its own end even when this program is told to stop.
func through[P any](do func(*Daemon, context.Context) func(P) (any, error)) request {
	return with(func(d *Daemon, ctx context.Context) func(P) (any, error) { return do(d, context.WithoutCancel(ctx)) })
}

func quick[P any](do func(*Daemon, P) (any, error)) request {
	return with(func(d *Daemon, _ context.Context) func(P) (any, error) {
		return func(q P) (any, error) { return do(d, q) }
	})
}

// requests are those that take their time. protocol.Works says of each what becomes of it
// when the program ends, and there is no other way to begin one.
var requests = map[string]request{
	protocol.MethodTurnChanges:        (*Daemon).serveChanges,
	protocol.MethodTurnUndo:           (*Daemon).serveChanges,
	protocol.MethodPutBack:            (*Daemon).serveChanges,
	protocol.MethodDropCopy:           (*Daemon).serveChanges,
	protocol.MethodExtension:          (*Daemon).serveExtension,
	protocol.MethodSkillSource:        (*Daemon).serveSkillSources,
	protocol.MethodProjectJob:         (*Daemon).serveJob,
	protocol.MethodProjectProbe:       (*Daemon).serveProbe,
	protocol.MethodTurnFile:           (*Daemon).serveTurnFile,
	protocol.MethodAskOnce:            (*Daemon).serveAskOnce, // it has an executor of its own
	protocol.MethodSpareRepo:          (*Daemon).serveSpareRepo,
	protocol.MethodProjectDir:         (*Daemon).serveProjectDir,
	protocol.MethodRepoScan:           (*Daemon).serveRepoScan,
	protocol.MethodRepositoryMap:      (*Daemon).serveRepositoryMap,
	protocol.MethodNodeRefreshCatalog: (*Daemon).serveCatalog,
	protocol.MethodFindCommit:         with((*Daemon).findCommit),
	protocol.MethodCommitFacts:        with((*Daemon).commitFacts),
	protocol.MethodFindCI:             with((*Daemon).findCI),
	protocol.MethodLeaveSession:       with((*Daemon).leaveSession),
	protocol.MethodHisLogins:          with((*Daemon).hisLogins),
	protocol.MethodDeviceSessions:     with((*Daemon).deviceSessions),
	protocol.MethodTerminalOpen:       through((*Daemon).openTerminal),
	protocol.MethodDesktopSet:         through((*Daemon).setDesktop),
	protocol.MethodConsents:           through((*Daemon).consents),
	protocol.MethodBrowserSites:       through((*Daemon).browserSites),
	protocol.MethodBrowserTake:        through((*Daemon).browserTake),
	protocol.MethodBrowserBring:       through((*Daemon).browserBring),
	protocol.MethodRepositoryChange:   through((*Daemon).changeRepository),
	protocol.MethodNodeFSRead:         quick((*Daemon).readFile),
	protocol.MethodNodeFSWrite:        quick((*Daemon).writeFile),
	protocol.MethodBrowserSources:     quick((*Daemon).browserSources),
	protocol.MethodBrowserKey:         quick((*Daemon).browserKey),
	protocol.MethodAnswerOutsider:     quick((*Daemon).answerOutsider),
	protocol.MethodLeaveOutsider:      quick((*Daemon).leaveOutsider),
	protocol.MethodNodeWorkdirInfo:    with(func(_ *Daemon, ctx context.Context) func(protocol.WorkdirInfo) (any, error) { return lookAtDir(ctx) }),
	protocol.MethodSessionWords: with(func(_ *Daemon, ctx context.Context) func(protocol.SessionWordsParams) (any, error) {
		return sessionWords(ctx)
	}),
	protocol.MethodCapability: quick(func(_ *Daemon, q capability.Query) (any, error) { return capability.Discover(q), nil }),
	protocol.MethodMarket: with(func(d *Daemon, ctx context.Context) func(market.Query) (any, error) {
		return func(q market.Query) (any, error) { return market.Device(ctx, d.alexHome(), q), nil }
	}),
	protocol.MethodMarketRun: with(func(d *Daemon, ctx context.Context) func(market.Launch) (any, error) {
		return func(q market.Launch) (any, error) { return market.Run(ctx, d.alexHome(), q), nil }
	}),
	protocol.MethodConnector: with(func(d *Daemon, ctx context.Context) func(connector.Request) (any, error) {
		return func(q connector.Request) (any, error) { return connector.Run(ctx, d.cfg.NodeDir, q), nil }
	}),
	protocol.MethodLarkArchive: with(func(d *Daemon, ctx context.Context) func(larkarchive.Request) (any, error) {
		return func(q larkarchive.Request) (any, error) { return d.personalPage(ctx, q) }
	}),
	protocol.MethodLarkArchiveLookup: with(func(d *Daemon, ctx context.Context) func(larkarchive.Lookup) (any, error) {
		return func(q larkarchive.Lookup) (any, error) { return d.onlineLookup(ctx, q) }
	}),
}

// serveCatalog can take its time: a CLI may not answer.
func (d *Daemon) serveCatalog(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) {
	d.refreshHarnesses(ctx)
	d.mu.Lock()
	hs := d.cfg.Harnesses
	d.mu.Unlock()
	res, _ := json.Marshal(protocol.RefreshCatalogResult{Harnesses: d.availableHarnesses(hs)})
	_ = d.writeWire(ctx, c, protocol.WireMessage{ID: msg.ID, Result: res})
}
