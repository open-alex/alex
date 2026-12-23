package hub

import (
	"context"
	"encoding/json"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// defaultNode is the device the owner picked for work that names none. While it
// has no room for more, that work goes to whichever has, unless it is tied to a
// directory, which may be on this one alone.
func defaultNode(ctx context.Context, h *Hub, cwd string) domain.NodeID {
	id := domain.NodeID(h.GetRuntimeConfig(ctx).DefaultNode)
	if n, err := h.store.GetNodeByName(ctx, string(id)); err == nil {
		id = n.ID
	}
	if id != "" && (cwd == "" || cwd == ".") && !h.slots.spare(id) {
		return ""
	}
	return id
}

// whereAt says where the turn of a conversation is that has not ended yet, in
// words the owner sees wherever the task is shown.
func whereAt(ctx context.Context, h *Hub, th domain.Thread) (state, text string) {
	sess, err := h.store.GetLatestSessionByThread(ctx, th.ID)
	if err != nil {
		return "running", say.T("正在执行")
	}
	n, held := h.slots.place(sess.NodeID, sess.ID)
	away, started := offline(ctx, h, sess.NodeID), th.Status != "queued" && n == 0
	switch {
	case away != "" && started:
		return "offline", say.T("%s，还不知道做到哪了", away)
	case away != "":
		return "offline", say.T("%s，回来后再开始", away)
	case held:
		return "queued", say.T("等同一目录里的另一件做完")
	case n > 0:
		return "queued", say.T("排队中，第 %d 个", n)
	}
	return "running", say.T("正在执行")
}

const deviceTurnsKey = "device_turns"

// deviceTurns is how many turns the owner lets each device run at once. Devices
// left at the usual number are not in it.
func deviceTurns(ctx context.Context, h *Hub) map[domain.NodeID]int {
	caps := map[domain.NodeID]int{}
	raw, _ := h.store.GetSystemState(ctx, deviceTurnsKey)
	_ = json.Unmarshal([]byte(raw), &caps)
	return caps
}

func setDeviceTurns(ctx context.Context, h *Hub, node domain.NodeID, turns int) error {
	if turns < 1 || turns > maxTurnsPerDevice {
		return say.Errorf("同时做几件要在 1 到 %d 之间", maxTurnsPerDevice)
	}
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	caps := deviceTurns(ctx, h)
	caps[node] = turns
	raw, err := json.Marshal(caps)
	if err == nil {
		err = h.store.SetSystemState(ctx, deviceTurnsKey, string(raw))
	}
	if err != nil {
		return err
	}
	h.slots.SetCaps(caps)
	if h.nodes.IsOnline(node) {
		for _, turn := range h.slots.Next(node) {
			h.dispatchPromoted(context.WithoutCancel(ctx), turn)
		}
	}
	return nil
}
