package adapter

import "github.com/open-alex/alex/internal/protocol"

// takeOver ends the idle programs of other sessions that still hold the thread
// this one goes on with. Codex lets a single program write to a thread, and each
// stays around after its turn. One that is busy keeps the thread.
func (c *CodexAdapter) takeOver(req protocol.AdapterStartRequest) {
	if req.ResumeRef == "" {
		return
	}
	var leaving []*process
	c.mu.Lock()
	for sid, cs := range c.sessions {
		if sid == req.SessionID || cs.threadID != req.ResumeRef {
			continue
		}
		if !cs.stopping && cs.turnID == "" && cs.requested == 0 {
			cs.stopping = true
			cs.run.stop()
		}
		if cs.stopping {
			leaving = append(leaving, cs.run)
		}
	}
	c.mu.Unlock()
	for _, run := range leaving {
		<-run.over
	}
}
