package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// What a live source does over its life, through the pages and the device:
// turned on, handed what Feishu still had for it, asked for a draft, cut off,
// and turned on again.
func TestALiveSourceKeepsToWhatCameAfterItWasTurnedOn(t *testing.T) {
	h, ctx := newTestHub(t), t.Context()
	if h.vault == nil {
		var err error
		if h.vault, err = store.NewVault(h.store, make([]byte, 32)); err != nil {
			t.Fatal(err)
		}
	}
	var now atomic.Int64
	now.Store(time.Now().Truncate(time.Second).UnixMilli() + 700)
	h.nowFn = func() time.Time { return time.UnixMilli(now.Load()) }
	binding := larkarchive.Binding{Name: "LarkAgentX", Tenant: "tenant", Account: "me", Provider: "larkagentx", LiveOnly: true, Pin: "bound"}
	var drafts atomic.Int32
	var next larkarchive.Page
	var down bool
	d := newStopDevice(t, h, "collect", func(d *stopDevice, _ *domain.Node) {
		d.version = "test"
		d.answer = func(m protocol.WireMessage) any {
			switch m.Method {
			case larkarchive.Method:
				var q larkarchive.Request
				if json.Unmarshal(m.Params, &q) != nil {
					t.Error("request")
				}
				if down {
					return &protocol.WireError{Code: -32002, Message: "synthetic disconnect"}
				}
				p := larkarchive.Page{Binding: binding, Part: q.Part, Next: "start"}
				if q.Pin != "" && q.Cursor != "" {
					p = next
					p.Binding, p.Part = binding, q.Part
				}
				return p
			case protocol.MethodAskOnce:
				drafts.Add(1)
				if !strings.Contains(string(m.Params), "text of asked") {
					t.Error("wrong message handed to the model")
				}
				return protocol.AskOnceResult{Text: "for owner only"}
			}
			return nil
		}
	})
	action := func(q archiveRequest) archiveView {
		t.Helper()
		w := webCall(t, h, "POST", "/api/v1/channels/feishu/personal", q, viaLocal)
		var view archiveView
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return view
	}
	source := func() store.PersonalSource {
		t.Helper()
		l, e := h.vault.PersonalSources(ctx)
		if e != nil || len(l) != 1 {
			t.Fatal(l, e)
		}
		return l[0]
	}
	message := func(id string, at int64) larkarchive.Record {
		return larkarchive.Record{Kind: "message", ID: id, Chat: "room", Sender: "peer", Text: "text of " + id, Incoming: true, Live: true, At: at}
	}
	sync := func(cursor string, gap bool, records ...larkarchive.Record) time.Duration {
		t.Helper()
		next = larkarchive.Page{Next: cursor, Gap: gap, Records: records}
		wait := syncPersonal(ctx, h, source())
		processPersonalDraft(ctx, h, source())
		return wait
	}
	kept := func() string {
		t.Helper()
		rows, e := h.vault.PersonalSearch(ctx, source(), "", false, h.now())
		if e != nil {
			t.Fatal(e)
		}
		var ids []string
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		return strings.Join(ids, " ")
	}

	q := archiveRequest{Node: d.id, Name: "LarkAgentX", Action: "preview"}
	q.Pin = action(q).Preview.Pin
	q.Action, q.Days = "bind", 30
	id := action(q).Sources[0].ID
	on := now.Load()

	// Feishu counts in seconds: what was said in the second it was turned on is kept.
	now.Add(2000)
	sync("one", false, message("last-week", on-7*24*3600*1000), message("just-before", on-1700), message("first", on/1000*1000))
	if got := kept(); got != "first" {
		t.Fatalf("kept %q", got)
	}

	do := func(action_ string) { action(archiveRequest{ID: id, Action: action_}) }
	delegate := func(from string) {
		t.Helper()
		r := archiveRequest{ID: id, Action: "preview-rule", Key: domain.ComputeHash(id, "message", from), Scope: "chat", Hours: 24, Rule: store.PersonalRule{Executor: d.id, Instruction: "答复草稿", Hourly: 5}}
		trial := action(r).Trial
		if trial == nil || trial.Matches != 1 {
			t.Fatal(trial)
		}
		r.Action, r.PreviewAt, r.Pin = "rule", trial.At, trial.Pin
		action(r)
	}
	do("allow")
	delegate("first")
	if drafts.Load() != 0 {
		t.Fatal("a model was asked before anything new came")
	}
	now.Add(2000)
	sync("two", false, message("asked", now.Load()-1000))
	if drafts.Load() != 1 {
		t.Fatalf("%d drafts", drafts.Load())
	}

	// A single failed read comes back before the plugin lets go of its line.
	down = true
	if wait := sync("", false); wait >= 15*time.Second {
		t.Fatalf("reads again after %s, the plugin waits 15 seconds", wait)
	}
	down = false

	// What was missed is noted with its time. The delegation stays, and goes on
	// with what is said from then.
	sync("before", false)
	cut := now.Load()
	now.Add(90 * 1000)
	sync("three", true, message("after-a-gap", now.Load()-1000))
	sync("four", false, message("said-meanwhile", now.Load()-1000))
	if s := source(); s.Gap || len(s.Rules) != 1 || len(s.Breaks) != 1 || s.Breaks[0] != (store.PersonalBreak{From: cut, To: now.Load()}) || drafts.Load() != 1 {
		t.Fatal(s.Gap, s.Rules, s.Breaks, drafts.Load())
	}
	now.Add(2000)
	sync("five-a", false, message("asked-after-it", now.Load()-1000))
	if drafts.Load() != 2 {
		t.Fatal("did not go on by itself", drafts.Load())
	}

	// The plugin says so on every page of a line that lost something once.
	now.Add(120 * 1000)
	sync("well", false)
	now.Add(600 * 1000)
	sync("a", true)
	if source().Cursor != "a" {
		t.Fatal("gave up a line that only began anew")
	}
	sync("b", true)
	if source().Cursor != "" {
		t.Fatal("kept a line that never counts as whole again")
	}
	now.Add(2000)
	sync("c", false)
	now.Add(2000)
	sync("d", false, message("asked-on-the-new-line", now.Load()-1000))
	if s := source(); len(s.Breaks) != 2 || s.Breaks[1].To != now.Load()-2000 || s.Broken || drafts.Load() != 3 {
		t.Fatal(s.Breaks, s.Broken, drafts.Load())
	}

	// One that was held back by an earlier Alex goes on as well.
	held := source()
	held.Gap = true
	if e := h.vault.SavePersonal(ctx, held, nil, h.now()); e != nil {
		t.Fatal(e)
	}
	now.Add(600 * 1000)
	sync("e", false)
	if s := source(); s.Gap || len(s.Rules) != 1 || s.Breaks[len(s.Breaks)-1].To != now.Load() {
		t.Fatal(s.Gap, s.Rules, s.Breaks)
	}
	do("pause")
	now.Add(3600 * 1000)
	paused := now.Load() - 1800*1000
	do("resume")
	now.Add(2000)
	sync("five", false)
	sync("six", false, message("while-off", paused), message("asked-again", now.Load()-1000))
	if s := source(); s.Gap || s.Problem != "" {
		t.Fatal("still held back", s.Gap, s.Problem)
	}
	if got := kept(); strings.Contains(got, "while-off") || !strings.Contains(got, "asked-again") || !strings.Contains(got, "after-a-gap") {
		t.Fatalf("kept %q", got)
	}
}

// A model takes longer than the plugin keeps its line without a reader. Reading
// goes on meanwhile, or each draft would end in a gap that stops the next.
func TestPersonalReadsGoOnWhileADraftIsWritten(t *testing.T) {
	h := newTestHub(t)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	if h.vault == nil {
		h.vault, _ = store.NewVault(h.store, make([]byte, 32))
	}
	binding := larkarchive.Binding{Name: "x", Tenant: "t", Account: "me", Provider: "larkagentx", LiveOnly: true, Pin: "bound"}
	var reads atomic.Int32
	asked, answer := make(chan int32, 1), make(chan struct{})
	release := sync.OnceFunc(func() { close(answer) })
	defer release()
	at := time.Now().UnixMilli()
	reader := newStopDevice(t, h, "reader", func(d *stopDevice, _ *domain.Node) {
		d.version, d.runs = "test", nil
		d.answer = func(m protocol.WireMessage) any {
			var q larkarchive.Request
			if m.Method != larkarchive.Method || json.Unmarshal(m.Params, &q) != nil {
				return nil
			}
			n := reads.Add(1)
			p := larkarchive.Page{Binding: binding, Part: q.Part, Next: fmt.Sprint("c", n)}
			if n == 2 {
				p.Records = []larkarchive.Record{{Kind: "message", ID: "m", Chat: "room", Sender: "peer", Text: "hi", Incoming: true, Live: true, At: time.Now().UnixMilli()}}
			}
			return p
		}
	})
	newStopDevice(t, h, "writer", func(d *stopDevice, _ *domain.Node) {
		d.version, d.runs = "test", []domain.HarnessKind{domain.HarnessCC}
		d.answer = func(m protocol.WireMessage) any {
			if m.Method != protocol.MethodAskOnce {
				return nil
			}
			asked <- reads.Load()
			<-answer
			return protocol.AskOnceResult{Text: "draft"}
		}
	})
	s := store.PersonalSource{ID: "s", Node: reader.id, Agent: true, Enabled: true, Days: 7, Updated: at, Cursor: "c0", Binding: binding,
		Rules: []store.PersonalRule{{ID: "r", Chat: "room", Instruction: "x", Since: at - 1000, Hourly: 5}}}
	if e := h.vault.SavePersonal(ctx, s, nil, h.now()); e != nil {
		t.Fatal(e)
	}
	go watchPersonal(ctx, h)
	var before int32
	select {
	case before = <-asked:
	case <-time.After(15 * time.Second):
		t.Fatal("nobody was asked")
	}
	for end := time.Now().Add(15 * time.Second); reads.Load() < before+2; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("reading stopped while a draft was written")
		}
	}
	release()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		l, e := h.vault.PersonalSources(ctx)
		if e != nil {
			t.Fatal(e)
		}
		if rows, e := h.vault.PersonalSearch(ctx, l[0], "", false, h.now()); e == nil && len(rows) == 1 && rows[0].Draft == "draft" {
			return
		}
		if time.Now().After(end) {
			t.Fatal("the draft was not kept")
		}
	}
}
