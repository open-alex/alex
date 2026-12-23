package hub

import (
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

const (
	// Who asks something in a chat looks away after about this long. A single
	// emoji then does not tell work from silence.
	feishuSlow = 10 * time.Second
	// A card that changes makes no phone ring. Whoever waited longer than this
	// has likely put it down, so the answer comes as a message of its own.
	feishuPutDown = time.Minute
)

// whenSlow is when to say what a turn is at, for whoever asked not to see the
// process. Others in a group are not told.
func (m *feishuLiveManager) whenSlow(t *feishuLiveTurn) <-chan time.Time {
	if t.showProcess || t.target.Restricted || t.target.ChatType != "p2p" {
		return nil
	}
	return time.After(m.slow - m.hub.now().Sub(t.startedAt))
}

// openBrief opens the small card. While an approval waits, its card says more,
// and the small one is due again later.
func (m *feishuLiveManager) openBrief(t *feishuLiveTurn) (again <-chan time.Time) {
	m.mu.Lock()
	session := t.sessionID
	m.mu.Unlock()
	if sess, err := m.hub.store.GetSession(t.ctx, session); err == nil && sess.Status == domain.SessionWaitingApproval {
		return time.After(m.slow)
	}
	t.mu.Lock()
	if t.finished {
		t.mu.Unlock()
		return nil
	}
	t.openingCard = true
	snap, opts := briefly(cloneTurnSnapshot(t.snap)), t.opts
	t.mu.Unlock()
	card, err := m.openCard(t.ctx, t, snap, opts)
	if err != nil && t.ctx.Err() == nil {
		feishuLog("没能说明对话 %s 做到哪了: %v", t.threadID, err)
	}
	t.mu.Lock()
	t.openingCard, t.cardSess, t.brief = false, card, true
	t.mu.Unlock()
	t.wake(true) // for what came meanwhile
	return nil
}

// briefly leaves of a turn what it is at and how far it got, or its answer.
func briefly(snap FeishuTurnCardSnapshot) FeishuTurnCardSnapshot {
	if snap.State == FeishuTurnStateRunning {
		if n := len(snap.Tools); n > 0 {
			snap.Phase = say.T("%s（第 %d 步）", snap.Phase, n)
		}
		snap.Markdown = ""
	}
	snap.Harness, snap.Model, snap.Tools, snap.Thinking = "", "", nil, nil
	return snap
}

// answersAnew tells whether the answer comes as a message of its own.
func answersAnew(snap FeishuTurnCardSnapshot) bool {
	return snap.Elapsed > feishuPutDown && (snap.State == FeishuTurnStateCompleted || snap.State == FeishuTurnStateFailed)
}

// answeredBelow is what the small card says from then on.
func answeredBelow(snap FeishuTurnCardSnapshot) FeishuTurnCardSnapshot {
	snap.State, snap.Notice, snap.ErrorMessage, snap.Markdown = FeishuTurnStateBelow, "", "", say.T("结果在下面一条。")
	return snap
}
