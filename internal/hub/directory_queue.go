package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

var copyReturn = say.Later("做完可在「代码改动」里点「应用到原目录」。只要还留着副本，后续就继续用它。")

// agy resumes in the old directory. Pi failed to reopen the native session
// in the copy. Neither may silently resume across a checkout change.
func resumesInCopy(k domain.HarnessKind) bool {
	switch k {
	case domain.HarnessCodex, domain.HarnessCC, domain.HarnessFake:
		return true
	}
	return false
}

// Ask only on contention. A cached answer or an old device is never proof
// that the worktree is clean.
func checkoutState(ctx context.Context, h *Hub, node domain.NodeID, root string) string {
	if ctx.Value(nodeReadLoopKey{}) == node {
		return ""
	}
	defer during(ctx, tookDirectory)()
	raw, err := h.nodes.callRPC(ctx, node, protocol.MethodNodeWorkdirInfo, protocol.WorkdirInfo{Dir: root, CheckCopy: true}, 5*time.Second)
	var info protocol.WorkdirInfo
	if err != nil || json.Unmarshal(raw, &info) != nil || info.GitRoot != root {
		return ""
	}
	return info.CopyState
}

func reserved(h *Hub, key string, sid domain.SessionID) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.activeWorkdirs[key][sid]
	return ok
}

func usingDirectory(ctx context.Context, h *Hub, id domain.SessionID) (domain.ThreadID, string) {
	if s, err := h.store.GetSession(ctx, id); err == nil {
		if th, err := h.store.GetThread(ctx, s.ThreadID); err == nil {
			return th.ID, cmp.Or(feishu.CleanThreadTitle(th.Title), say.T("另一条对话"))
		}
	}
	return "", say.T("另一条对话")
}

type copyOption struct {
	word  store.Followup
	fresh bool
}

// aroundWriter decides for a conversation that finds another one writing in its
// directory. With a notice it goes on in a copy, taken from the last commit or
// with the untracked files. Otherwise it queues, with a move he can choose.
// The caller keeps its reservation meanwhile and must not hold h.mu: this asks
// the device.
func aroundWriter(ctx context.Context, h *Hub, sess domain.Session, harness domain.HarnessKind, node domain.NodeID, dir string, other domain.SessionID) (notice string, fromCommit bool, alternative *copyOption) {
	key := WorkdirLockKey(node, dir)
	state := checkoutState(ctx, h, node, dir)
	if writer := h.slots.writer(node, key, sess.ID); writer != "" {
		other = writer
	}
	resumes := resumesInCopy(harness) && sess.CLISessionRef != ""
	if (state == "clean" || state == "untracked") && resumes && reserved(h, key, other) {
		_, title := usingDirectory(ctx, h, other)
		if state == "clean" {
			return say.T("目录正被「%s」用着，这轮在副本里做。%s", title, say.T(copyReturn)), true, nil
		}
		return say.T("目录正被「%s」用着，这轮在副本里做。副本带上了当时未跟踪的新文件，可能还没写完。%s", title, say.T(copyReturn)), false, nil
	}
	if state != "" {
		alternative = &copyOption{fresh: !resumes}
	}
	return "", false, alternative
}

type directoryWait struct {
	Thread  domain.ThreadID `json:"thread_id"`
	Title   string          `json:"title"`
	Since   time.Time       `json:"since"`
	Command string          `json:"command,omitempty"`
	Fresh   bool            `json:"fresh,omitempty"`
}

func (m *SlotManager) blockedBy(it store.MissionMailboxItem) (domain.SessionID, *copyOption) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.on(it.NodeID)
	for _, turn := range d.queue {
		if turn.Dispatch.CommandID == it.ID && turn.SessionID == it.SessionID && turn.Approval == nil {
			return d.writer(turn.ExclusiveKey, it.SessionID), turn.alternative
		}
	}
	return "", nil
}

func directoryQueue(ctx context.Context, h *Hub, th domain.Thread) (*directoryWait, *copyOption) {
	if th.Status != "queued" {
		return nil, nil
	}
	d, _, err := h.store.LastTurn(ctx, th.ID)
	if err != nil || d.State != "queued" || d.Item.StopAt != nil {
		return nil, nil
	}
	id, opt := h.slots.blockedBy(d.Item)
	if id == "" {
		return nil, nil
	}
	w := &directoryWait{Since: d.Item.EnqueuedAt}
	w.Thread, w.Title = usingDirectory(ctx, h, id)
	if opt != nil && opt.word.Request != "" && h.nodes.IsOnline(d.Item.NodeID) {
		w.Command, w.Fresh = d.Item.ID, opt.fresh
		if !opt.word.At.IsZero() {
			w.Since = opt.word.At
		}
	}
	return w, opt
}

func useCopy(h *Hub, w http.ResponseWriter, r *http.Request, tid domain.ThreadID) {
	if !h.ownerWorkspace(r) || !onHisPage(h, r) {
		http.Error(w, say.T("请在本人网页处理"), http.StatusForbidden)
		return
	}
	ctx, release := hold(context.WithoutCancel(r.Context()), h, tid)
	defer release()
	th, err := h.store.GetThread(ctx, tid)
	if err != nil || !h.localProfileAllowed(ctx, th) {
		http.Error(w, say.T("请在本人对话中处理"), http.StatusForbidden)
		return
	}
	wait, opt := directoryQueue(ctx, h, th)
	stale := func() {
		http.Error(w, say.T("这一轮的排队状态已变，请查看最新进度"), http.StatusConflict)
	}
	if opt == nil || wait.Command == "" || wait.Command != r.URL.Query().Get("command") {
		stale()
		return
	}
	d, _, err := h.store.LastTurn(ctx, tid)
	if err != nil || d.Item.ID != wait.Command || d.State != "queued" {
		stale()
		return
	}
	f := opt.word
	req := unpack(f)
	req.WriteIntent, req.copyFrom, req.Nodes = true, d.Item.NodeID, []domain.NodeID{d.Item.NodeID}
	if f.Turn == "" && f.Past == "" {
		req.modelPrompt += quotedWith(ctx, h, d.Item.InputID)
	}
	f.Request = pack(req)
	if ok, err := replaceQueued(ctx, h, d.Item, f, false); err != nil || !ok {
		stale()
		return
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
	sendHeld(ctx, h, tid)
	writeJSON(w, http.StatusOK, map[string]bool{"accepted": true})
}
