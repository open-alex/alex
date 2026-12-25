package hub

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// roomsOf keeps what the devices of a Hub were asked for others, and holds the
// answers back if a test wants to look around meanwhile.
type roomsOf struct {
	mu    sync.Mutex
	asked []protocol.OutsiderParams
	hold  chan struct{}
}

var asides sync.Map // *Hub to *roomsOf

func asideOf(h *Hub) *roomsOf {
	a, _ := asides.LoadOrStore(h, &roomsOf{})
	return a.(*roomsOf)
}

func (a *roomsOf) hears(q protocol.OutsiderParams) {
	a.mu.Lock()
	a.asked = append(a.asked, q)
	hold := a.hold
	a.mu.Unlock()
	if hold != nil {
		<-hold
	}
}

func (a *roomsOf) of(ask domain.GroupAsk) (q protocol.OutsiderParams, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	i := slices.IndexFunc(a.asked, func(q protocol.OutsiderParams) bool { return strings.HasPrefix(q.Turn.CommandID, ask.ID+"-") })
	if i < 0 {
		return q, false
	}
	return a.asked[i], true
}

// answersOthers makes a device new enough for groups.
func (d *stopDevice) answersOthers(answer func(protocol.OutsiderParams) protocol.OutsiderResult) {
	d.mu.Lock()
	d.rooms = answer
	d.mu.Unlock()
	d.h.nodes.mu.Lock()
	defer d.h.nodes.mu.Unlock()
	c := d.h.nodes.conns[d.id]
	c.outsiders, c.version = true, "test"
}

// sayInGroup says something to the main bot in the group oc_ops, which the owner
// has opened. An answer can be checked there, unless the test says otherwise.
func sayInGroup(t *testing.T, h *Hub, who, text string, change ...func(*FeishuInboundEvent)) domain.GroupAsk {
	t.Helper()
	cfg := h.GetFeishuConfig(t.Context())
	ev := FeishuInboundEvent{MessageID: domain.NewID("om"), ChatID: "oc_ops", ChatType: "group", SenderID: who, MsgType: "text", Text: text, IsMention: true}
	if who == cfg.OwnerOpenID {
		ev.ownerBinding = feishuOwnerBinding(cfg)
	}
	for _, f := range change {
		f(&ev)
	}
	if ev.bot == nil && !slices.Contains(cfg.AllowedChatIDs, ev.ChatID) {
		openFeishuGroup(t, h, ev.ChatID)
	}
	if !readClassifier(t.Context(), h).On {
		judges(t, h, &watcher{})
	}
	res, err := h.HandleFeishuInbound(t.Context(), ev)
	if err != nil || res.RouteAction != "group" || res.RouteReason != "" || res.ThreadID != "" {
		t.Fatalf("%s in a group: %+v %v", text, res, err)
	}
	ask, err := h.store.AskByKey(t.Context(), ev.bot.key(ev.MessageID))
	if err != nil {
		t.Fatal(err)
	}
	return ask
}

// inGroup is sayInGroup and waits until the bot has had its say. It returns what
// the device was given for it.
func inGroup(t *testing.T, h *Hub, who, text string, change ...func(*FeishuInboundEvent)) (domain.GroupAsk, protocol.OutsiderParams) {
	t.Helper()
	ask := untilSettled(t, h, sayInGroup(t, h, who, text, change...))
	q, _ := asideOf(h).of(ask)
	return ask, q
}

func untilSettled(t *testing.T, h *Hub, ask domain.GroupAsk) domain.GroupAsk {
	t.Helper()
	waitForCondition(t, 10*time.Second, func() bool {
		now, err := h.store.GetAsk(t.Context(), ask.ID)
		if err != nil {
			t.Fatal(err)
		}
		ask = now
		return ask.State != domain.AskWaiting && ask.State != domain.AskWorking
	}, fmt.Sprintf("%q to be settled", ask.Question))
	return ask
}

// inTheMiddle has a question from a group worked on until the test lets go of it
// or is over. It returns what the device was given.
func inTheMiddle(t *testing.T, h *Hub, who, text string, change ...func(*FeishuInboundEvent)) (ask domain.GroupAsk, q protocol.OutsiderParams, letGo func()) {
	t.Helper()
	a, hold := asideOf(h), make(chan struct{})
	a.mu.Lock()
	a.hold = hold
	a.mu.Unlock()
	letGo = sync.OnceFunc(func() {
		a.mu.Lock()
		a.hold = nil
		a.mu.Unlock()
		close(hold)
	})
	t.Cleanup(letGo)
	ask = sayInGroup(t, h, who, text, change...)
	waitForCondition(t, 10*time.Second, func() (there bool) {
		q, there = a.of(ask)
		return there
	}, "the device to be asked")
	ask, err := h.store.GetAsk(t.Context(), ask.ID)
	if err != nil {
		t.Fatal(err)
	}
	return ask, q, letGo
}

// toolOf runs a tool for a question from a group.
func toolOf(t *testing.T, h *Hub, q protocol.OutsiderParams, tool, args string) protocol.MCPProxyResponse {
	t.Helper()
	sess, err := h.store.GetSession(t.Context(), q.Turn.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	return h.gateway.Handle(t.Context(), protocol.MCPProxyRequest{SessionID: sess.ID, NodeID: sess.NodeID, ToolName: tool, Arguments: []byte(args)})
}
