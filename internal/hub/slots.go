package hub

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

type QueuedTurn struct {
	ExclusiveKey string
	AgentID      domain.AgentID
	ThreadID     domain.ThreadID
	SessionID    domain.SessionID
	NodeID       domain.NodeID
	Dispatch     protocol.DispatchCommandParams
	Approval     *domain.Approval // set when a turn waits for a slot to go on after an answer
}

type SlotStatus struct {
	SlotCap         int `json:"slot_cap"`
	Active          int `json:"active"`
	WaitingApproval int `json:"waiting_approval"`
	Queued          int `json:"queued"`
}

type agentSlots struct {
	cap             int
	active          map[domain.SessionID]domain.ThreadID
	waitingApproval map[domain.SessionID]domain.ThreadID
	queue           []QueuedTurn
}

// SlotManager coordinates bounded per-Agent concurrency slots and ensures
// sessions paused in `waiting_approval` release their slot so queued work isn't blocked.
type SlotManager struct {
	mu      sync.Mutex
	agents  map[domain.AgentID]*agentSlots
	writers map[domain.SessionID]string
}

func NewSlotManager() *SlotManager {
	return &SlotManager{
		agents:  make(map[domain.AgentID]*agentSlots),
		writers: make(map[domain.SessionID]string),
	}
}

func (m *SlotManager) ensure(agentID domain.AgentID, slotCap int) *agentSlots {
	if slotCap <= 0 {
		slotCap = 2
	}
	as, ok := m.agents[agentID]
	if !ok {
		as = &agentSlots{
			cap:             slotCap,
			active:          make(map[domain.SessionID]domain.ThreadID),
			waitingApproval: make(map[domain.SessionID]domain.ThreadID),
		}
		m.agents[agentID] = as
	} else {
		as.cap = slotCap
	}
	return as
}

// TryAcquire attempts to reserve an active slot, or enqueues the turn if at capacity.
func (m *SlotManager) TryAcquire(agentID domain.AgentID, slotCap int, turn QueuedTurn) (acquired bool, queuePos int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	as := m.ensure(agentID, slotCap)
	if _, already := as.active[turn.SessionID]; already {
		return true, 0
	}
	if m.canStart(as, turn) {
		as.active[turn.SessionID] = turn.ThreadID
		return true, 0
	}
	as.queue = append(as.queue, turn)
	return false, len(as.queue)
}

// ReleaseForApproval moves an active session into waiting_approval (freeing its active slot)
// and pops the next queued turn if capacity is now free.
func (m *SlotManager) ReleaseForApproval(agentID domain.AgentID, sessionID domain.SessionID) *QueuedTurn {
	m.mu.Lock()
	defer m.mu.Unlock()
	as, ok := m.agents[agentID]
	if !ok {
		return nil
	}
	if tid, exists := as.active[sessionID]; exists {
		delete(as.active, sessionID)
		as.waitingApproval[sessionID] = tid
	}
	return m.popNextLocked(as)
}

// ResumeAfterApproval moves a session out of waiting_approval back onto an active slot (or re-queues it).
func (m *SlotManager) ResumeAfterApproval(agentID domain.AgentID, slotCap int, turn QueuedTurn) (acquired bool, queuePos int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	as := m.ensure(agentID, slotCap)
	if _, already := as.active[turn.SessionID]; already {
		return true, 0
	}
	for i, queued := range as.queue {
		if queued.Approval != nil && queued.SessionID == turn.SessionID {
			return false, i + 1
		}
	}
	delete(as.waitingApproval, turn.SessionID)
	if len(as.active) < as.cap {
		as.active[turn.SessionID] = turn.ThreadID
		return true, 0
	}
	as.queue = append(as.queue, turn)
	return false, len(as.queue)
}

// Complete frees the slot held by sessionID (whether active or waiting_approval) and returns
// all newly runnable turns. The freed slot and the directory may unblock
// independent turns on different agents.
func (m *SlotManager) Complete(agentID domain.AgentID, sessionID domain.SessionID) []QueuedTurn {
	m.mu.Lock()
	defer m.mu.Unlock()
	as, ok := m.agents[agentID]
	if !ok {
		return nil
	}
	delete(as.active, sessionID)
	delete(as.waitingApproval, sessionID)
	as.queue = slices.DeleteFunc(as.queue, func(turn QueuedTurn) bool { return turn.SessionID == sessionID })
	released := m.writers[sessionID]
	delete(m.writers, sessionID)
	var ready []QueuedTurn
	if next := m.popNextLocked(as); next != nil {
		ready = append(ready, *next)
		if next.ExclusiveKey == released {
			return ready
		}
	}
	if released != "" {
		for _, other := range m.agents {
			if other == as {
				continue
			}
			if next := m.popNextLocked(other); next != nil {
				ready = append(ready, *next)
				if next.ExclusiveKey == released {
					break
				}
			}
		}
	}
	return ready
}

func (m *SlotManager) Status(agentID domain.AgentID, slotCap int) SlotStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	as := m.ensure(agentID, slotCap)
	return SlotStatus{
		SlotCap:         as.cap,
		Active:          len(as.active),
		WaitingApproval: len(as.waitingApproval),
		Queued:          len(as.queue),
	}
}

// behind counts the tasks that cannot start because sid still owns their directory.
func (m *SlotManager) behind(sid domain.SessionID) (n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := m.writers[sid]
	if key == "" {
		return 0
	}
	for _, as := range m.agents {
		for _, turn := range as.queue {
			if turn.ExclusiveKey == key && turn.SessionID != sid {
				n++
			}
		}
	}
	return n
}

// Reserve a directory and an execution slot together. Approval frees only
// the slot; another writer must not modify the directory while approval waits.
func (m *SlotManager) canStart(as *agentSlots, turn QueuedTurn) bool {
	if len(as.active) >= as.cap {
		return false
	}
	if turn.ExclusiveKey != "" {
		for id, key := range m.writers {
			if key == turn.ExclusiveKey && id != turn.SessionID {
				return false
			}
		}
		m.writers[turn.SessionID] = turn.ExclusiveKey
	}
	return true
}

func (m *SlotManager) popNextLocked(as *agentSlots) *QueuedTurn {
	for i, next := range as.queue {
		if !m.canStart(as, next) {
			continue
		}
		as.queue = append(as.queue[:i], as.queue[i+1:]...)
		as.active[next.SessionID] = next.ThreadID
		return &next
	}
	return nil
}

// FreezePrefix computes the immutable prompt prefix and hashes for a session.
func FreezePrefix(sessionID domain.SessionID, agentPrompt, personaStyle string) domain.PrefixSnapshot {
	toolsHash := protocol.ToolsManifestHash()
	sysText := strings.TrimSpace(agentPrompt)
	if st := strings.TrimSpace(personaStyle); st != "" {
		if sysText != "" {
			sysText += "\n\n"
		}
		sysText += "[Persona]\n" + st
	}
	return domain.PrefixSnapshot{
		SessionID:  sessionID,
		SystemText: sysText,
		ToolsHash:  toolsHash,
		PrefixHash: domain.ComputeHash(sysText, toolsHash),
	}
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
func (m *SlotManager) restore(agentID domain.AgentID, cap int, sid domain.SessionID, tid domain.ThreadID, key string, waiting bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	as := m.ensure(agentID, cap)
	if waiting {
		as.waitingApproval[sid] = tid
	} else {
		as.active[sid] = tid
	}
	if key != "" {
		m.writers[sid] = key
	}
}

// Reviews yield to user work rather than entering the chat dispatch queue.
func (m *SlotManager) reserveReview(agent domain.AgentID, cap int, sid domain.SessionID) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.ensure(agent, cap)
	if len(a.queue) > 0 || len(a.active) >= a.cap {
		return false
	}
	a.active[sid] = ""
	return true
}
