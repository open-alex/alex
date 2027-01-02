package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// terminals is what the Hub knows of those on the devices. Nothing of what is typed or
// written there is stored or logged.
type terminals struct {
	opening singleflight.Group

	mu sync.Mutex
	on map[domain.NodeID]map[string]protocol.TerminalInfo
}

func newTerminals() *terminals {
	return &terminals{on: map[domain.NodeID]map[string]protocol.TerminalInfo{}}
}

// terminalWay shows a terminal. What is typed and drawn there comes as bytes, and what the
// page and the device say of it as text.
var terminalWay = way{
	most:  4 * protocol.TerminalWindow, // more than a device sends ahead
	alone: true,
	shut:  say.Errorf("这台设备限定了工作目录，没有开放网页终端"),
	meet: func(ctx context.Context, h *Hub, p *page) (func(bool, []byte) error, func(bool), error) {
		tell := func(ctx context.Context, f protocol.TerminalFrame) error {
			f.ID, f.Viewer = p.about, p.viewer
			return h.nodes.tell(ctx, p.node, protocol.MethodTerminalFrame, f)
		}
		attached := false
		hear := func(text bool, raw []byte) error {
			if text {
				var f protocol.TerminalFrame
				if json.Unmarshal(raw, &f) != nil {
					return nil
				}
				f = protocol.TerminalFrame{Cols: f.Cols, Rows: f.Rows, Ack: f.Ack, Attach: !attached}
				attached = true
				return tell(ctx, f)
			}
			for len(raw) > 0 && attached {
				n := min(len(raw), protocol.TerminalChunk)
				if err := tell(ctx, protocol.TerminalFrame{Data: raw[:n]}); err != nil {
					return err
				}
				raw = raw[n:]
			}
			return nil
		}
		gone := func(last bool) {
			if last {
				_ = tell(context.WithoutCancel(ctx), protocol.TerminalFrame{Detach: true})
			}
		}
		return hear, gone, nil
	},
}

// terminalWrote comes from a device, in the loop that reads its connection.
func terminalWrote(r *switchboard, node domain.NodeID, raw json.RawMessage) {
	var f protocol.TerminalFrame
	if json.Unmarshal(raw, &f) != nil {
		return
	}
	p := r.to(protocol.WayTerminal, node, f.Viewer)
	if p == nil || p.about != f.ID {
		return
	}
	it := relayed{raw: f.Data}
	if f.Replay != nil || f.Ended != nil {
		it.text = true
		it.raw, _ = json.Marshal(map[string]any{"replay": f.Replay, "ended": f.Ended})
	}
	p.give(it)
}

// registered takes a device's own word for which terminals it has.
func (t *terminals) registered(node domain.NodeID, list []protocol.TerminalInfo) {
	all := make(map[string]protocol.TerminalInfo, len(list))
	for _, info := range list {
		all[info.ID] = info
	}
	t.mu.Lock()
	t.on[node] = all
	t.mu.Unlock()
}

func (t *terminals) add(node domain.NodeID, info protocol.TerminalInfo) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.on[node] == nil {
		t.on[node] = map[string]protocol.TerminalInfo{}
	}
	t.on[node][info.ID] = info
}

func (t *terminals) gone(node domain.NodeID, id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.on[node], id)
}

// away forgets those of a device that is no longer connected. They go on, and it names
// them when it is back.
func (t *terminals) away(node domain.NodeID) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.on, node)
}

func (t *terminals) of(node domain.NodeID, sid domain.SessionID) (list []protocol.TerminalInfo) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, info := range t.on[node] {
		if info.SessionID == sid {
			list = append(list, info)
		}
	}
	return list
}

func (t *terminals) find(id string) (domain.NodeID, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for node, all := range t.on {
		if _, ok := all[id]; ok {
			return node, true
		}
	}
	return "", false
}

func webTerminalRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/threads/{thread}/terminal", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID    string `json:"id"` // back to one that was open, and never open another
			Shell bool   `json:"shell"`
			Cols  int    `json:"cols"`
			Rows  int    `json:"rows"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		if body.ID != "" {
			res, status, err := backToTerminal(r.Context(), h, domain.ThreadID(r.PathValue("thread")), body.ID)
			if err != nil {
				http.Error(w, err.Error(), status)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, res)
			return
		}
		res, err := openTerminal(context.WithoutCancel(r.Context()), h, domain.ThreadID(r.PathValue("thread")), protocol.TerminalOpen{
			TerminalInfo: protocol.TerminalInfo{Shell: body.Shell}, Cols: body.Cols, Rows: body.Rows,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, res)
	})
	mux.HandleFunc("POST /api/v1/terminals/{terminal}/end", func(w http.ResponseWriter, r *http.Request) {
		if err := endTerminal(context.WithoutCancel(r.Context()), h, r.PathValue("terminal")); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{})
	})
}

type openedTerminal struct {
	ID       string `json:"id,omitempty"`
	Ticket   string `json:"ticket,omitempty"`
	Stopping bool   `json:"stopping,omitempty"` // the turn that ran has not ended yet, ask again
}

func backToTerminal(ctx context.Context, h *Hub, tid domain.ThreadID, id string) (res openedTerminal, status int, err error) {
	last, err := h.store.GetLatestSessionByThread(ctx, tid)
	if err != nil {
		return res, http.StatusNotFound, err
	}
	node, ok := h.nodes.terminals.find(id)
	switch {
	case !ok && !h.nodes.IsOnline(last.NodeID):
		return res, http.StatusServiceUnavailable, errDeviceAway
	case !ok:
		return res, http.StatusGone, say.Errorf("这个终端已经结束了")
	}
	res.ID = id
	res.Ticket, err = h.nodes.relay.ticket(pass{way: protocol.WayTerminal, node: node, about: id}, time.Now())
	return res, http.StatusInternalServerError, err
}

// openTerminal finds the terminal of a conversation or opens one. The one that goes on
// with the conversation takes it over first, and that stops the turn that runs.
func openTerminal(ctx context.Context, h *Hub, tid domain.ThreadID, p protocol.TerminalOpen) (openedTerminal, error) {
	kind := "conversation "
	if p.Shell {
		kind = "shell "
	}
	got, err, _ := h.nodes.terminals.opening.Do(kind+string(tid), func() (any, error) {
		last, err := h.store.GetLatestSessionByThread(ctx, tid)
		if err != nil {
			return openedTerminal{}, say.Errorf("这条对话还没有开始，没有可以打开的目录")
		}
		sess, err := goesOnIn(ctx, h, SendRequest{by: speaker{Name: theOwner}}, last)
		if err != nil {
			return openedTerminal{}, err
		}
		for _, info := range h.nodes.terminals.of(sess.NodeID, sess.ID) {
			if info.Shell == p.Shell {
				return openedTerminal{ID: info.ID}, nil
			}
		}
		if err = h.nodes.reach(sess.NodeID, protocol.WayTerminal); err != nil {
			return openedTerminal{}, err
		}
		was := sess.Status
		if !p.Shell {
			if !strings.Contains(sess.CLIResumeCmd, " node resume ") {
				return openedTerminal{}, say.Errorf("这个执行器的对话还不能在网页终端里接着做")
			}
			if sess, err = h.DetachSession(ctx, sess.ID, "web terminal"); err != nil {
				return openedTerminal{}, err
			}
			turns, err := h.store.LiveTurns(ctx, tid)
			if err != nil {
				return openedTerminal{}, err
			}
			for _, turn := range turns {
				if turn.State == "sent" && turn.Item.SessionID == sess.ID {
					return openedTerminal{Stopping: true}, nil
				}
			}
		}
		p.ID, p.SessionID, p.Dir = string(domain.NewID("term")), sess.ID, sess.CWD
		if sess.WorktreePath != "" {
			p.Dir = sess.WorktreePath
		}
		raw, err := h.nodes.callRPC(ctx, sess.NodeID, protocol.MethodTerminalOpen, p, 25*time.Second)
		if err != nil {
			if !p.Shell && was != domain.SessionDetachedExternal {
				_, _ = handBack(ctx, h, sess.ID)
			}
			var said *protocol.WireError
			if errors.As(err, &said) && said.Ours {
				err = said
			}
			return openedTerminal{}, err
		}
		info := p.TerminalInfo
		_ = json.Unmarshal(raw, &info)
		h.nodes.terminals.add(sess.NodeID, info)
		deviceLog.Printf("the owner opened terminal %s of %s on %q (shell=%v)", info.ID, sess.ID, sess.NodeID, p.Shell)
		h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
		return openedTerminal{ID: info.ID}, nil
	})
	res := got.(openedTerminal)
	if err != nil || res.ID == "" {
		return res, err
	}
	node, ok := h.nodes.terminals.find(res.ID)
	if !ok {
		return res, say.Errorf("终端刚刚结束了，请重新打开")
	}
	res.Ticket, err = h.nodes.relay.ticket(pass{way: protocol.WayTerminal, node: node, about: res.ID}, time.Now())
	return res, err
}

// endTerminal closes one and waits until its program is gone: whoever goes on with the
// conversation would otherwise write to the same record.
func endTerminal(ctx context.Context, h *Hub, id string) error {
	node, ok := h.nodes.terminals.find(id)
	if !ok {
		return nil
	}
	if err := h.nodes.tell(ctx, node, protocol.MethodTerminalFrame, protocol.TerminalFrame{ID: id, End: true}); err != nil {
		return err
	}
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if at, there := h.nodes.terminals.find(id); !there || at != node {
			if !h.nodes.IsOnline(node) {
				return say.Errorf("设备断开了，不知道终端停了没有，连上后再试")
			}
			return nil
		}
	}
	return say.Errorf("终端里的程序没有停下，请在终端里退出它再试")
}

// endTakeoverTerminals is for a conversation that goes back to Alex while its program is
// still open on the page.
func endTakeoverTerminals(ctx context.Context, h *Hub, sid domain.SessionID) error {
	sess, err := h.store.GetSession(ctx, sid)
	if err != nil {
		return err
	}
	for _, info := range h.nodes.terminals.of(sess.NodeID, sid) {
		if !info.Shell {
			if err := endTerminal(ctx, h, info.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// terminalOver is told by the device, also about one that ended while the Hub was away.
// Who leaves the program is done with it, so the conversation goes back to Alex. One that
// was cut off says nothing of the kind.
func terminalOver(ctx context.Context, h *Hub, ev protocol.NodeEventParams, th domain.Thread, sess domain.Session) {
	var e protocol.TerminalEnded
	if json.Unmarshal(ev.Payload, &e) != nil {
		return
	}
	h.nodes.terminals.gone(sess.NodeID, e.ID)
	deviceLog.Printf("terminal %s of %s ended (code %d, cut=%v)", e.ID, sess.ID, e.Code, e.Cut)
	h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	if e.Shell || e.Cut {
		return
	}
	go func() { // what waits here goes out then, over the connection that is being read now
		if _, err := handBack(context.WithoutCancel(ctx), h, sess.ID); err != nil {
			deviceLog.Printf("%s could not go back to Alex after its terminal: %v", sess.ID, err)
		}
	}()
}

// leaveSession has the device let go of a conversation that goes on in a terminal. One
// that does not answer keeps nobody waiting for long: the program there says so itself.
func leaveSession(ctx context.Context, h *Hub, sess domain.Session) {
	switch h.nodes.way(sess.NodeID, protocol.WayTerminal) {
	case protocol.WayAway, protocol.WayOld:
		return
	}
	if _, err := h.nodes.callRPC(ctx, sess.NodeID, protocol.MethodLeaveSession, protocol.LeaveSession{SessionID: sess.ID}, 12*time.Second); err != nil {
		deviceLog.Printf("%q did not let go of %s: %v", sess.NodeID, sess.ID, err)
	}
}
