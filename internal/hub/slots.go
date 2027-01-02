package hub

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

type QueuedTurn struct {
	alternative  *copyOption
	ExclusiveKey string
	Background   bool // nobody is waiting for the answer: a mission's step, a timer
	AgentID      domain.AgentID
	ThreadID     domain.ThreadID
	SessionID    domain.SessionID
	NodeID       domain.NodeID
	Dispatch     protocol.DispatchCommandParams
	Approval     *domain.Approval // set when a turn waits for a slot to go on after an answer

	// Original first sentence of words rebuilt from a wait. See lessNow.
	waitedAt  time.Time
	firstWord domain.MessageID
	placed    bool
}

type SlotStatus struct {
	SlotCap         int `json:"slot_cap"`
	Active          int `json:"active"`
	WaitingApproval int `json:"waiting_approval"`
	Queued          int `json:"queued"`
}

// turnsPerDevice is the fallback for older devices. Background work leaves
// the last place free when there are at least two slots.
const turnsPerDevice, maxTurnsPerDevice = 4, 20

type deviceSlots struct {
	retiring        *nodeConn // reserve the final program switch until the next registration
	downloading     bool      // of retiring: he can still cancel, so what has begun goes on as ever
	waits           bool      // for the turns there to end, to be upgraded or restarted: no step of a mission begins
	resources       domain.NodeResources
	active          map[domain.SessionID]struct{}
	waitingApproval map[domain.SessionID]struct{}
	writers         map[domain.SessionID]string // the directory a turn has to itself
	queue           []QueuedTurn
}

// SlotManager bounds what runs at once on each device: memory and disk run out
// there, not in the Hub, and a device that is away holds up no other. A turn that
// waits for an approval gives its slot back.
type SlotManager struct {
	mu      sync.Mutex
	cap     int
	fixed   bool                  // explicit Hub setting (e.g. offline evaluation)
	caps    map[domain.NodeID]int // devices the owner gave another number
	devices map[domain.NodeID]*deviceSlots
	away    func(domain.NodeID) bool // its queue waits until it is back
}

func NewSlotManager(perDevice int) *SlotManager {
	return &SlotManager{cap: cmp.Or(perDevice, turnsPerDevice), fixed: perDevice > 0, caps: map[domain.NodeID]int{}, devices: map[domain.NodeID]*deviceSlots{}}
}

func (m *SlotManager) on(node domain.NodeID) *deviceSlots {
	d := m.devices[node]
	if d == nil {
		d = &deviceSlots{active: map[domain.SessionID]struct{}{}, waitingApproval: map[domain.SessionID]struct{}{}, writers: map[domain.SessionID]string{}}
		m.devices[node] = d
	}
	return d
}

// Reported resources and the owner's override are independent. A registration
// must never overwrite a simultaneous edit. No in-flight slot is revoked.
func (m *SlotManager) setResources(node domain.NodeID, r domain.NodeResources) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.CPUMillis <= 0 {
		r.CPUMillis, r.CPULimited = 0, false
	}
	if r.MemoryBytes <= 0 {
		r.MemoryBytes, r.MemoryLimited = 0, false
	}
	m.on(node).resources = r
}

func (m *SlotManager) automatic(node domain.NodeID) (int, string) {
	if m.fixed {
		return m.cap, "configured"
	}
	if n := m.on(node).resources.RecommendedSlots(); n > 0 {
		return n, "hardware"
	}
	return m.cap, "default"
}

func (m *SlotManager) capOf(node domain.NodeID) int {
	auto, _ := m.automatic(node)
	return cmp.Or(m.caps[node], auto)
}

// describe uses the same lock as admission so that the source, capacity and
// active count on the owner page always refer to a single snapshot.
func (m *SlotManager) describe(n *domain.Node) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.on(n.ID)
	n.Resources, n.ActiveSlots = d.resources, len(d.active)
	n.AutoSlotCap, n.SlotSource = m.automatic(n.ID)
	n.SlotCap = n.AutoSlotCap
	if manual := m.caps[n.ID]; manual > 0 {
		n.SlotCap, n.SlotSource = manual, "manual"
	}
}

// fence keeps the device that is about to get a program for what runs there already. That
// goes on, also after an approval, and nothing else starts.
func (m *SlotManager) fence(node domain.NodeID, conn *nodeConn) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.on(node)
	if conn == nil || d.retiring != nil {
		return false
	}
	d.retiring, d.downloading = conn, true
	return true
}

// seal comes after it: from here on nothing goes to the old program.
func (m *SlotManager) seal(node domain.NodeID, conn *nodeConn) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.on(node)
	if conn == nil || d.retiring != conn {
		return false
	}
	d.downloading = false
	return true
}

// unseal goes back to before the last order, which the device did not take yet.
func (m *SlotManager) unseal(node domain.NodeID, conn *nodeConn) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.on(node)
	if conn == nil || d.retiring != conn {
		return false
	}
	d.downloading = true
	return true
}

// holds lists the sessions that have a place there, or gave it back for an approval.
func (m *SlotManager) holds(node domain.NodeID) []domain.SessionID {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.on(node)
	return append(slices.Collect(maps.Keys(d.active)), slices.Collect(maps.Keys(d.waitingApproval))...)
}

// An explicit refusal leaves the old program usable. A late refusal from
// a previous connection cannot unfreeze a subsequent installation.
func (m *SlotManager) cancelSwitch(node domain.NodeID, conn *nodeConn) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.on(node)
	if d.retiring != conn || conn == nil {
		return false
	}
	d.retiring, d.downloading = nil, false
	return true
}

// setWaits has the steps of missions wait until after an upgrade or a restart. He goes on
// with his conversations there as ever.
func (m *SlotManager) setWaits(node domain.NodeID, waits bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.on(node).waits = waits
}

// givesWay tells whether another device is to be chosen before this one, and leaving
// whether its program is being replaced right now.
func (m *SlotManager) givesWay(node domain.NodeID) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.on(node).waits || m.on(node).retiring != nil
}

func (m *SlotManager) leaving(node domain.NodeID) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.on(node).retiring != nil
}

// wanted tells whether somebody waits there for an answer that has not begun.
func (m *SlotManager) wanted(node domain.NodeID) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.ContainsFunc(m.on(node).queue, func(turn QueuedTurn) bool { return !turn.Background })
}

func (m *SlotManager) registered(node domain.NodeID, conn *nodeConn) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.on(node)
	if d.retiring != conn {
		d.retiring, d.downloading = nil, false
	}
}

func (m *SlotManager) hasRoom(node domain.NodeID, background bool) bool {
	return m.on(node).retiring == nil && m.below(node, background)
}

func (m *SlotManager) below(node domain.NodeID, background bool) bool {
	room := m.capOf(node)
	if background {
		room = max(1, room-1)
	}
	return len(m.on(node).active) < room
}

// SetCaps takes over how many turns each device runs at once. What already runs
// goes on.
func (m *SlotManager) SetCaps(caps map[domain.NodeID]int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.caps = caps
}

// Next returns the queued turns there is room for.
func (m *SlotManager) Next(node domain.NodeID) []QueuedTurn {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.startable(node)
}

// TryAcquire reserves a slot on the turn's device, or puts the turn in its queue.
func (m *SlotManager) TryAcquire(turn QueuedTurn) (acquired bool, queuePos int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.on(turn.NodeID)
	if _, already := d.active[turn.SessionID]; already {
		return true, 0
	}
	if m.canStart(turn) {
		d.active[turn.SessionID] = struct{}{}
		return true, 0
	}
	d.queue = append(d.queue, turn)
	return false, len(d.queue)
}

// ReleaseForApproval frees the slot of a turn that waits for an approval, and
// returns what can start instead.
func (m *SlotManager) ReleaseForApproval(node domain.NodeID, sid domain.SessionID) []QueuedTurn {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.on(node)
	if _, runs := d.active[sid]; runs {
		delete(d.active, sid)
		d.waitingApproval[sid] = struct{}{}
	}
	return m.startable(node)
}

// ResumeAfterApproval puts an answered turn back on a slot, or into the queue,
// and tells whether it has to wait there. One that is not waiting for an approval
// any more gets nothing: it has ended, and what stands here under its session
// belongs to the next turn.
func (m *SlotManager) ResumeAfterApproval(turn QueuedTurn) (queued bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.on(turn.NodeID)
	if _, waits := d.waitingApproval[turn.SessionID]; !waits {
		return slices.ContainsFunc(d.queue, func(q QueuedTurn) bool { return q.Approval != nil && q.SessionID == turn.SessionID })
	}
	delete(d.waitingApproval, turn.SessionID)
	if m.hasRoom(turn.NodeID, turn.Background) || d.downloading && m.below(turn.NodeID, turn.Background) {
		d.active[turn.SessionID] = struct{}{}
		return false
	}
	d.queue = append(d.queue, turn)
	return true
}

// withdraw takes what waits there for a session out of the queue.
func (m *SlotManager) withdraw(node domain.NodeID, sid domain.SessionID) (out []QueuedTurn) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.on(node)
	d.queue = slices.DeleteFunc(d.queue, func(turn QueuedTurn) bool {
		if turn.SessionID == sid && turn.Approval == nil {
			out = append(out, turn)
			return true
		}
		return false
	})
	return out
}

// Complete lets go of all a turn held and returns the turns that can start now.
func (m *SlotManager) Complete(node domain.NodeID, sid domain.SessionID) []QueuedTurn {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.on(node)
	delete(d.active, sid)
	delete(d.waitingApproval, sid)
	delete(d.writers, sid)
	d.queue = slices.DeleteFunc(d.queue, func(turn QueuedTurn) bool { return turn.SessionID == sid })
	return m.startable(node)
}

// Withdraw takes a turn out of the queue, unless it has left that already.
func (m *SlotManager) Withdraw(node domain.NodeID, id string) (turn QueuedTurn, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.on(node)
	i := slices.IndexFunc(d.queue, func(turn QueuedTurn) bool { return turn.Dispatch.CommandID == id })
	if i < 0 {
		return turn, false
	}
	turn = d.queue[i]
	d.queue = slices.Delete(d.queue, i, i+1)
	return turn, true
}

// spare tells whether one more turn would start there right away.
func (m *SlotManager) spare(node domain.NodeID) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.on(node).queue) == 0 && !m.on(node).waits && m.hasRoom(node, true)
}

func (m *SlotManager) Status(node domain.NodeID) SlotStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.on(node)
	return SlotStatus{SlotCap: m.capOf(node), Active: len(d.active), WaitingApproval: len(d.waitingApproval), Queued: len(d.queue)}
}

// place is where a turn stands in its device's queue, from 1, or 0 if it is not
// in it. held tells that it waits for a directory and not for a slot.
func (m *SlotManager) place(node domain.NodeID, sid domain.SessionID) (n int, held bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.on(node).queue, func(turn QueuedTurn) bool { return turn.SessionID == sid })
	if i < 0 {
		return 0, false
	}
	turn := m.on(node).queue[i]
	return i + 1, !m.heldBack(turn) && m.hasRoom(node, turn.Background)
}

// taken tells whether a turn that wants a directory to itself would wait for another.
func (m *SlotManager) taken(node domain.NodeID, key string, sid domain.SessionID) bool {
	return m.writer(node, key, sid) != ""
}

func (m *SlotManager) writer(node domain.NodeID, key string, sid domain.SessionID) domain.SessionID {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.on(node).writer(key, sid)
}

func (d *deviceSlots) writer(key string, sid domain.SessionID) domain.SessionID {
	for id, held := range d.writers {
		if key != "" && held == key && id != sid {
			return id
		}
	}
	return ""
}

// behind counts the tasks that cannot start because sid still owns their directory.
func (m *SlotManager) behind(node domain.NodeID, sid domain.SessionID) (n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.on(node)
	for _, turn := range d.queue {
		if key := d.writers[sid]; key != "" && turn.ExclusiveKey == key && turn.SessionID != sid {
			n++
		}
	}
	return n
}

// heldBack tells whether a turn has to wait until the device was upgraded or restarted. One
// that has his answer has begun already, and the device waits for its end.
func (m *SlotManager) heldBack(turn QueuedTurn) bool {
	return turn.Background && turn.Approval == nil && m.on(turn.NodeID).waits
}

// Reserve a directory and an execution slot together. Approval frees only
// the slot; another writer must not modify the directory while approval waits.
func (m *SlotManager) canStart(turn QueuedTurn) bool {
	if m.heldBack(turn) || !m.hasRoom(turn.NodeID, turn.Background) {
		return false
	}
	if turn.ExclusiveKey != "" {
		d := m.on(turn.NodeID)
		if d.writer(turn.ExclusiveKey, turn.SessionID) != "" {
			return false
		}
		d.writers[turn.SessionID] = turn.ExclusiveKey
	}
	return true
}

func (m *SlotManager) startable(node domain.NodeID) (ready []QueuedTurn) {
	if m.away != nil && m.away(node) {
		return nil
	}
	d := m.on(node)
	d.queue = slices.DeleteFunc(d.queue, func(turn QueuedTurn) bool {
		if !m.canStart(turn) {
			return false
		}
		d.active[turn.SessionID] = struct{}{}
		ready = append(ready, turn)
		return true
	})
	return ready
}

// FreezePrefix puts together what a session is told before anything else.
func FreezePrefix(sessionID domain.SessionID, agentPrompt string, per domain.Persona) domain.PrefixSnapshot {
	return freezePrefix(sessionID, agentPrompt, per, personaStyle(per))
}

func freezePrefix(sessionID domain.SessionID, agentPrompt string, per domain.Persona, style string) domain.PrefixSnapshot {
	return domain.PrefixSnapshot{
		SessionID:  sessionID,
		SystemText: prefixText(agentPrompt, style),
		ToolsHash:  protocol.ToolsManifestHash(),
		PrefixHash: instructionsHash(agentPrompt, per),
	}
}

func prefixText(agentPrompt, style string) string {
	text := strings.TrimSpace(agentPrompt)
	if style = strings.TrimSpace(style); style != "" {
		if text != "" {
			text += "\n\n"
		}
		text += "[Persona]\n" + style
	}
	return text
}

// BuildDeltaBlock formats per-turn dynamic state (exception-first, bounded <= 500 tok ledger)
// as a trailing block so static system instructions remain byte-identical across turns.
func BuildDeltaBlock(alerts []string, status SlotStatus, ledger domain.WorkingStateLedger) string {
	var b strings.Builder
	b.WriteString("<alex_delta>\n")
	if len(alerts) > 0 {
		b.WriteString("[ALERTS_FIRST]\n")
		for _, a := range alerts {
			b.WriteString("- ")
			b.WriteString(strings.TrimSpace(a))
			b.WriteByte('\n')
		}
	}
	fmt.Fprintf(&b, "[SLOTS] active=%d/%d waiting_approval=%d queued=%d\n",
		status.Active, status.SlotCap, status.WaitingApproval, status.Queued)
	rendered, _ := ledger.RenderBounded()
	if rendered != "" && rendered != `{"objective":""}` {
		b.WriteString("[LEDGER] ")
		b.WriteString(rendered)
		b.WriteByte('\n')
	}
	b.WriteString("</alex_delta>")
	return b.String()
}

// restore accounts for an existing process. Capacity constrains new turns,
// not work already accepted before the Hub restart.
func (m *SlotManager) restore(node domain.NodeID, sid domain.SessionID, key string, waiting bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.on(node)
	if waiting {
		d.waitingApproval[sid] = struct{}{}
	} else {
		d.active[sid] = struct{}{}
	}
	if key != "" {
		d.writers[sid] = key
	}
}

// goesOn puts a turn that its device was restarted in back on a slot. It waits for no
// approval any more, nor for room to hear of one.
func (m *SlotManager) goesOn(node domain.NodeID, sid domain.SessionID, key string) {
	m.mu.Lock()
	d := m.on(node)
	delete(d.waitingApproval, sid)
	d.queue = slices.DeleteFunc(d.queue, func(q QueuedTurn) bool { return q.SessionID == sid && q.Approval != nil })
	m.mu.Unlock()
	m.restore(node, sid, key, false)
}
