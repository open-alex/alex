package hub

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// A failed handoff must never retry in the original checkout.
type spareHandoffError struct{ error }

func (e spareHandoffError) Unwrap() error { return e.error }

func shortSpare(sha string) string { return sha[:min(9, len(sha))] }

func (w spareWork) synced() bool {
	return !w.Pending && w.Handoff != "" && w.Handoff == w.Head && w.Problem == ""
}

func (w spareWork) receipt(ctx context.Context, h *Hub) string {
	text := w.Name + " · " + w.Branch + " · " + shortSpare(w.Head) + " · "
	if w.synced() {
		return text + say.T("已同步")
	}
	if w.Head != "" && w.Sent == w.Head {
		text += say.T("已送回 %s，未同步到共享远端", nameOfDevice(ctx, h, w.Home))
	} else {
		text += say.T("仅在 %s", nameOfDevice(ctx, h, w.Node))
	}
	if w.Problem != "" {
		text += " · " + w.Problem
	}
	return text
}

func (w spareWork) request(step string) protocol.SpareRepoRequest {
	return protocol.SpareRepoRequest{Step: step, ID: w.Repository, Name: w.Name, Remote: w.Remote, Branch: w.Branch, Key: w.Key, Dir: w.Dir, Base: w.Base, Have: w.Handoff}
}

func (w spareWork) matches(s spareRepo) bool {
	return s.Project == w.Project && s.ID == w.Repository && s.Remote == w.Remote
}

// sync returns true when no transfer to the original machine is necessary.
// A local HEAD, a push exit code and a receipt for another ref are not proof.
func (w *spareWork) sync(ctx context.Context, h *Hub) bool {
	s, ok := spareCalled(ctx, h, w.matches)
	if !ok || w.Node != s.Home && !slices.Contains(s.Nodes, w.Node) {
		w.Problem = say.T("项目或设备授权已变化，未自动推送")
		return false
	}
	got, err := spareCall(ctx, h, w.Node, w.request(protocol.SpareSync), 10*time.Minute)
	if err != nil || got.Head == "" {
		w.Problem = say.T("设备未能确认同步状态")
		if err != nil {
			w.Problem += " · " + failureReason(ctx, h, err)
		}
		return false
	}
	w.Head, w.Dirty, w.Problem = got.Head, got.Dirty, got.Problem
	if got.Problem != "" {
		return false
	}
	if got.Head == cmp.Or(w.Handoff, w.Base) && got.Verified == "" {
		return true
	}
	if _, e := hex.DecodeString(got.Head); e != nil || got.Verified != got.Head || len(got.Head) != 40 && len(got.Head) != 64 {
		w.Problem = say.T("远端回读与本地提交不一致，同步未确认")
		return false
	}
	w.Handoff = got.Head
	return true
}

func (s spareRepo) resume(ctx context.Context, h *Hub, n domain.NodeID, w spareWork) (*spareWork, error) {
	if n != s.Home && !slices.Contains(s.Nodes, n) {
		return nil, say.Errorf("这台设备未获准接手仓库")
	}
	_, release := once(ctx, h, spareWorkKey+w.Key)
	defer release()
	raw, err := h.store.GetSystemState(ctx, spareWorkKey+w.Key)
	var latest spareWork
	if err != nil || json.Unmarshal([]byte(raw), &latest) != nil || latest.Handoff != w.Handoff || latest.Node != w.Node || !latest.matches(s) {
		return nil, say.Errorf("仓库或交接记录已变化，请重新核对")
	}
	w = latest
	if !w.synced() || w.Dirty > 0 && w.Node != n {
		return nil, say.Errorf("「%s」仍有改动只在 %s，不能换设备", w.Name, nameOfDevice(ctx, h, w.Node))
	}
	q := w.request(protocol.SpareResume)
	q.Dir = "" // only the destination knows its managed path
	got, err := spareCall(ctx, h, n, q, 10*time.Minute)
	if err != nil {
		return nil, say.Errorf("无法接手 %s 的提交 %s：%s", w.Branch, shortSpare(w.Handoff), failureReason(ctx, h, err))
	}
	if got.Head != w.Handoff || got.Dir == "" || got.Branch != w.Branch {
		return nil, say.Errorf("接手设备的分支或 HEAD 与交接提交 %s 不一致", shortSpare(w.Handoff))
	}
	w.Node, w.Dir, w.At = n, got.Dir, h.now()
	return &w, nil
}

// Route a continuation before any lookup by absolute path. Only explicitly
// selected devices and the project's approved spares may receive the task.
func spareContinuation(ctx context.Context, h *Hub, req *SendRequest, last domain.Session) (spots, error) {
	if req.MissionID != "" || !atRest(h, last) || req.copyInfo != nil {
		return nil, nil
	}
	to := nodeNamed(ctx, h, req.NodeName)
	// What works in a copy of its own stays with that copy, unless he names another device.
	apart := last.WorktreePath != ""
	if apart && (to == "" || to == last.NodeID || req.switchedFrom != "") {
		return nil, nil
	}
	if req.CWD != "" && req.CWD != last.CWD && req.switchedFrom == "" {
		return nil, nil
	}
	// The repository tool can open a task directory during a turn without
	// changing its session CWD. Match that single task by conversation too.
	tasks := spareWorks(ctx, h, func(w spareWork) bool {
		return w.Thread == last.ThreadID && w.Node == last.NodeID && w.Remote != "" &&
			(strings.HasPrefix(last.CWD+"/", w.Dir+"/") || w.Handoff != "")
	})
	if len(tasks) == 0 {
		if to != "" && to != last.NodeID && req.switchedFrom == "" {
			if s, ok := spareCalled(ctx, h, func(s spareRepo) bool {
				return s.Home == last.NodeID && s.Dir == last.CWD && s.Remote != "" && slices.Contains(s.Nodes, to)
			}); ok {
				if req.spareFailed != "" {
					req.NodeName, req.executorSwitchReason = "", ""
					if !s.Main { // the project would put it into another repository
						return nil, nil
					}
					return inProject(ctx, h, anyOf(req.Nodes), s.Project, true)
				}
				if apart {
					req.executorSwitchReason = say.T("换了设备，原来的工作副本还在 %s，里面的改动没有同步过去", nameOfDevice(ctx, h, last.NodeID))
				}
				return spots{to: {spare: &s}}, nil
			}
		}
		return nil, nil
	}
	w := tasks[0]
	if req.switchedFrom != "" && req.CWD != "" && req.CWD != last.CWD && req.CWD != w.HomeDir {
		return nil, nil // explicitly moving to an unrelated repository
	}
	if !w.synced() {
		if w.Pending {
			w.Problem = say.T("设备未能确认同步状态")
		}
		if (to != "" && to != w.Node || !h.nodes.IsOnline(w.Node)) && (w.Handoff != "" || to != w.Home) {
			return nil, say.Errorf("「%s」没有可用的交接提交，请在 %s 继续。%s", w.Name, nameOfDevice(ctx, h, w.Node), w.Problem)
		}
		return nil, nil
	}
	s, ok := spareCalled(ctx, h, w.matches)
	if !ok {
		return nil, say.Errorf("「%s」的共享远端或设备授权已变化，已停止接手", w.Name)
	}
	may := anyOf(req.Nodes)
	if to == "" && h.nodes.IsOnline(w.Node) && may.has(w.Node) {
		to = w.Node
	}
	suffix := ""
	if strings.HasPrefix(last.CWD, w.Dir+"/") {
		suffix = strings.TrimPrefix(last.CWD, w.Dir)
	}
	at := spots{}
	for _, n := range append(slices.Clone(s.Nodes), s.Home) {
		if (to == "" && n != s.Home || to == n) && may.has(n) && h.nodes.IsOnline(n) {
			at[n] = spot{spare: &s, dir: suffix}
		}
	}
	if len(at) == 0 {
		return nil, say.Errorf("没有获准接手「%s」的在线设备", w.Name)
	}
	return at, nil
}
