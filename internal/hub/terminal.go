package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// terminals is what the Hub knows of those on the devices, by their word. Nothing of what is typed or
// written there is stored or logged.
type terminals struct {
	opening singleflight.Group // what takes a conversation over
	changed func()

	mu   sync.Mutex
	on   map[domain.NodeID]map[string]protocol.TerminalInfo
	lost map[domain.NodeID]map[string]string // why some are gone, by the word of the device
}

func newTerminals() *terminals {
	return &terminals{on: map[domain.NodeID]map[string]protocol.TerminalInfo{}, lost: map[domain.NodeID]map[string]string{}}
}

var errNoTerminals = say.Errorf("这台设备限定了工作目录，没有开放终端")

// terminalWay shows a terminal. What is typed and drawn there comes as bytes, and what the
// page and the device say of it as text.
var terminalWay = way{
	most:  4 * protocol.TerminalWindow, // more than a device sends ahead
	alone: true,
	shut:  errNoTerminals,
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
func (nh *NodeHub) terminalWrote(node domain.NodeID, raw json.RawMessage) {
	var f protocol.TerminalFrame
	if json.Unmarshal(raw, &f) != nil {
		return
	}
	if f.Info != nil && f.Info.ID == f.ID {
		nh.terminals.add(node, *f.Info)
	}
	p := nh.relay.to(protocol.WayTerminal, node, f.Viewer)
	switch {
	case p == nil || p.about != f.ID:
	case f.Replay != nil || f.Ended != nil:
		said, _ := json.Marshal(map[string]any{"replay": f.Replay, "ended": f.Ended})
		p.give(relayed{text: true, raw: said})
	case f.Data != nil:
		p.give(relayed{raw: f.Data})
	}
	if f.Ended != nil {
		nh.terminals.gone(node, f.ID)
	}
}

// registered takes a device's own word for which terminals it has. Of one that is away they
// are still on the list: they go on there.
func (t *terminals) registered(node domain.NodeID, list []protocol.TerminalInfo, lost map[string]string) {
	all := make(map[string]protocol.TerminalInfo, len(list))
	for _, info := range list {
		all[info.ID] = info
	}
	t.change(func() { t.on[node], t.lost[node] = all, lost })
}

func (t *terminals) add(node domain.NodeID, info protocol.TerminalInfo) {
	t.change(func() {
		if t.on[node] == nil {
			t.on[node] = map[string]protocol.TerminalInfo{}
		}
		t.on[node][info.ID] = info
	})
}

func (t *terminals) gone(node domain.NodeID, id string) { t.change(func() { delete(t.on[node], id) }) }

func (t *terminals) change(how func()) {
	t.mu.Lock()
	how()
	t.mu.Unlock()
	if t.changed != nil {
		t.changed()
	}
}

type terminalThere struct {
	protocol.TerminalInfo
	Node domain.NodeID `json:"node"`
}

func (t *terminals) all() (list []terminalThere) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for node, on := range t.on {
		for _, info := range on {
			list = append(list, terminalThere{info, node})
		}
	}
	slices.SortFunc(list, func(a, b terminalThere) int { return cmp.Or(a.StartedAt.Compare(b.StartedAt), cmp.Compare(a.ID, b.ID)) })
	return list
}

func (t *terminals) find(id string) (terminalThere, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for node, on := range t.on {
		if info, ok := on[id]; ok {
			return terminalThere{info, node}, true
		}
	}
	return terminalThere{}, false
}

// whyGone is for the owner who comes back to one that is not there any more.
func (t *terminals) whyGone(node domain.NodeID, id string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch t.lost[node][id] {
	case protocol.LostWithService:
		return say.T("这台设备上的 Alex 服务重启了，这个终端没能留下，里面的程序已经停了")
	case protocol.LostWithComputer:
		return say.T("这台设备重新开机了，这个终端和里面的程序都停了")
	}
	return say.T("这个终端已经结束了")
}

// A terminal belongs to a device. It can be opened where a conversation works, and then it is
// listed with that, but the conversation goes on without it. For one that takes the
// conversation over see terminal_takeover.go.
func webTerminalRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/terminals", func(w http.ResponseWriter, r *http.Request) {
		if !onHisPage(h, r) {
			http.Error(w, say.T(terminalIsHis), http.StatusForbidden)
			return
		}
		type item struct {
			terminalThere
			Away   bool            `json:"away,omitempty"`
			Thread domain.ThreadID `json:"thread,omitempty"`
			Title  string          `json:"title,omitempty"` // of that
		}
		list := []item{}
		for _, it := range h.nodes.terminals.all() {
			if _, err := h.store.GetNode(r.Context(), it.Node); err != nil { // it was removed since
				continue
			}
			one := item{terminalThere: it, Away: !h.nodes.IsOnline(it.Node)}
			if it.SessionID != "" {
				if th, err := conversationOf(r.Context(), h, it.SessionID); err == nil {
					one.Thread, one.Title = th.ID, th.Title
				}
			}
			list = append(list, one)
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, list)
	})
	mux.HandleFunc("POST /api/v1/terminals", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Node   domain.NodeID   `json:"node"`
			Thread domain.ThreadID `json:"thread"` // instead of a device: where that works
			size
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || (in.Node == "") == (in.Thread == "") {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		ctx, p, way := context.WithoutCancel(r.Context()), protocol.TerminalOpen{Cols: in.Cols, Rows: in.Rows}, protocol.WayTerminal
		p.Shell = true
		if in.Thread != "" {
			sess, err := worksIn(ctx, h, in.Thread)
			if err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			way, in.Node, p.SessionID, p.Dir = protocol.WayTakeover, sess.NodeID, sess.ID, cmp.Or(sess.WorktreePath, sess.CWD)
		}
		if err := h.nodes.reach(in.Node, way); err != nil {
			unreachable(w, err)
			return
		}
		info, err := openTerminal(ctx, h, in.Node, p)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		grantTerminal(h, w, in.Node, info.ID)
	})
	// Back to one that is open. It never opens another.
	mux.HandleFunc("POST /api/v1/terminals/{terminal}/open", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Node domain.NodeID `json:"node"` // the page knows where it was, which the Hub does not after a restart
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		it, ok := h.nodes.terminals.find(r.PathValue("terminal"))
		switch {
		case !h.nodes.IsOnline(cmp.Or(it.Node, in.Node)):
			unreachable(w, errDeviceAway)
		case !ok:
			http.Error(w, h.nodes.terminals.whyGone(in.Node, r.PathValue("terminal")), http.StatusGone)
		default:
			grantTerminal(h, w, it.Node, it.ID)
		}
	})
	mux.HandleFunc("PUT /api/v1/terminals/{terminal}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name string `json:"name"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		it, ok := h.nodes.terminals.find(r.PathValue("terminal"))
		if !ok {
			http.Error(w, say.T("这个终端已经结束了"), http.StatusGone)
			return
		}
		if err := h.nodes.reach(it.Node, protocol.WayTerminal); err != nil {
			unreachable(w, err)
			return
		}
		name := strings.Join(strings.Fields(in.Name), " ")
		if all := []rune(name); len(all) > maxTerminalName {
			name = string(all[:maxTerminalName])
		}
		if err := h.nodes.tell(r.Context(), it.Node, protocol.MethodTerminalFrame, protocol.TerminalFrame{ID: it.ID, Name: &name}); err != nil {
			unreachable(w, errDeviceAway)
			return
		}
		it.Name = name // the device says so as well
		h.nodes.terminals.add(it.Node, it.TerminalInfo)
		writeJSON(w, http.StatusOK, it)
	})
	mux.HandleFunc("POST /api/v1/terminals/{terminal}/end", func(w http.ResponseWriter, r *http.Request) {
		if err := endTerminal(context.WithoutCancel(r.Context()), h, r.PathValue("terminal")); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{})
	})
}

const maxTerminalName = 40

// size is how much of a terminal fits on the page.
type size struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

func grantTerminal(h *Hub, w http.ResponseWriter, node domain.NodeID, id string) {
	grant(h, w, pass{way: protocol.WayTerminal, node: node, about: id}, map[string]any{"id": id, "node": node})
}

// worksIn is the session that the owner would go on in, in a conversation.
func worksIn(ctx context.Context, h *Hub, tid domain.ThreadID) (domain.Session, error) {
	last, err := h.store.GetLatestSessionByThread(ctx, tid)
	if err != nil {
		return last, say.Errorf("这条对话还没有开始，没有可以打开的目录")
	}
	return goesOnIn(ctx, h, SendRequest{by: speaker{Name: theOwner}}, last)
}

func conversationOf(ctx context.Context, h *Hub, sid domain.SessionID) (th domain.Thread, err error) {
	sess, err := h.store.GetSession(ctx, sid)
	if err != nil {
		return th, err
	}
	return h.store.GetThread(ctx, sess.ThreadID)
}

// openTerminal has a device start one.
func openTerminal(ctx context.Context, h *Hub, node domain.NodeID, p protocol.TerminalOpen) (protocol.TerminalInfo, error) {
	p.ID = string(domain.NewID("term"))
	info := p.TerminalInfo
	raw, err := h.nodes.callRPC(ctx, node, protocol.MethodTerminalOpen, p, 25*time.Second)
	if err != nil {
		var said *protocol.WireError
		if errors.As(err, &said) && said.Ours {
			err = said
		}
		return info, err
	}
	_ = json.Unmarshal(raw, &info)
	h.nodes.terminals.add(node, info)
	deviceLog.Printf("the owner opened terminal %s on %q (of %q, takes over=%v)", info.ID, node, info.SessionID, info.TakesOver())
	return info, nil
}

// endTerminal closes one and waits until its program is gone: whoever goes on with its
// conversation would otherwise write to the same record.
func endTerminal(ctx context.Context, h *Hub, id string) error {
	it, ok := h.nodes.terminals.find(id)
	if !ok {
		return nil
	}
	away := say.Errorf("设备断开了，不知道终端停了没有，连上后再试")
	if h.nodes.tell(ctx, it.Node, protocol.MethodTerminalFrame, protocol.TerminalFrame{ID: id, End: true}) != nil {
		return away
	}
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if _, there := h.nodes.terminals.find(id); !there {
			return nil
		}
		if !h.nodes.IsOnline(it.Node) {
			return away
		}
	}
	return say.Errorf("终端里的程序没有停下，请在终端里退出它再试")
}
