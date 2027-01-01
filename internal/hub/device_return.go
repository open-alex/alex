package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
)

const (
	// A device that was there a minute ago is likely to come back: its lid was
	// opened again, or it changed the network.
	justGone    = time.Minute
	waitsReturn = 30 * time.Second
)

// waitForReturn gives a device that is away only just now, or because this Hub
// has just started, the time to come back. Where a sentence was said it tells
// what that one waits for.
func waitForReturn(ctx context.Context, h *Hub, req *SendRequest, id domain.NodeID) error {
	defer during(ctx, tookDevice)()
	n, err := h.store.GetNode(ctx, id)
	// The end of a turn and the loop of goals, schedules, work handed over and words that wait have more to do than that.
	if err != nil || h.now().Sub(n.LastSeenAt) > justGone || req.switchedFrom != "" || req.MissionID != "" || req.by.Name == itself || req.firing != nil || len(req.together) > 0 {
		return h.waitForWarmNode(ctx, id)
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	until, told := h.now().Add(waitsReturn), false
	for waited := 0; !h.nodes.IsOnline(id) && h.now().Before(until); waited++ {
		if waited >= 5 && !told { // most are back before anybody could read it
			told = true
			tellWaiting(ctx, h, req, say.T("%s 刚断开，先等它连回来，最多 30 秒", n.Name))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
	return nil
}

// tellWaiting reaches the page the sentence was sent from, or the private chat.
func tellWaiting(ctx context.Context, h *Hub, req *SendRequest, text string) {
	route := req.feishuRoute
	if route == nil {
		h.bus.Publish("send.waiting", map[string]any{"message": req.ExternalMsgID, "text": text})
		return
	}
	if client := h.botClient(ctx, route.BotScope); client != nil {
		h.feishuLive.background(func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if err := client.ReplyMessage(ctx, replyTo(ctx, h, *route).target, text); err != nil {
				feishu.Log("消息 %s 在等设备，没能说一声: %v", route.ReplyTo, err)
			}
		})
	}
}

// wroteThere tells whether a conversation changed files on the device it is on.
func wroteThere(ctx context.Context, h *Hub, last domain.Session) (bool, error) {
	runs, err := h.store.ListToolRunsByThread(ctx, last.ThreadID, 1000)
	if err != nil {
		return false, err
	}
	on := map[domain.SessionID]domain.NodeID{last.ID: last.NodeID}
	for _, run := range runs {
		if len(wrote(run)) == 0 {
			continue
		}
		if _, known := on[run.SessionID]; !known {
			sess, err := h.store.GetSession(ctx, run.SessionID)
			if err != nil {
				return false, err
			}
			on[run.SessionID] = sess.NodeID
		}
		if on[run.SessionID] == last.NodeID {
			return true, nil
		}
	}
	return false, nil
}

// movedFrom is the device a conversation went away from because it was offline, and
// the session that has heard since that it is back.
type movedFrom struct {
	Node domain.NodeID
	Told domain.SessionID
}

func movedFromKey(id domain.ThreadID) string { return "moved-from:" + string(id) }

func noteLeft(ctx context.Context, h *Hub, last domain.Session) {
	raw, _ := json.Marshal(movedFrom{Node: last.NodeID})
	_ = h.store.SetSystemState(ctx, movedFromKey(last.ThreadID), string(raw))
}

// noteReturn tells the executor that the device its conversation had to leave is
// there again. Whether a sentence needs what is on it, only a model can tell, so
// nothing goes back by itself.
func noteReturn(ctx context.Context, h *Hub, req *SendRequest) error {
	if req.ThreadID == "" || req.by.Name != theOwner {
		return nil // only his words can take it back there
	}
	raw, err := h.store.GetSystemState(ctx, movedFromKey(req.ThreadID))
	if errors.Is(err, sql.ErrNoRows) || err == nil && raw == "" {
		return nil
	}
	var was movedFrom
	var last domain.Session
	if err == nil {
		err = json.Unmarshal([]byte(raw), &was)
	}
	if err == nil {
		last, err = h.store.GetLatestSessionByThread(ctx, req.ThreadID)
	}
	if err == nil {
		last, err = goesOnIn(ctx, h, *req, last)
	}
	if err != nil || was.Told == last.ID || !h.nodes.IsOnline(last.NodeID) || was.Node != last.NodeID && !h.nodes.IsOnline(was.Node) {
		return err
	}
	if to := nodeNamed(ctx, h, req.NodeName); to != "" && to != last.NodeID {
		return nil
	}
	if was.Node == last.NodeID { // it went back, or never got away
		return h.store.SetSystemState(ctx, movedFromKey(last.ThreadID), "")
	}
	there := nameOfDevice(ctx, h, was.Node)
	req.modelPrompt = cmp.Or(req.modelPrompt, req.Prompt) + "\n\n[Alex] 这条对话原来在 " + there + " 上做，那时它不在线才换到这台。它现在连上了。他这句要用到留在那边的文件或目录，就用 " + goToRepositoryTool + "（device 写 " + there + "）换回去做；用不到就在这里做，不用提。"
	was.Told = last.ID
	kept, _ := json.Marshal(was)
	return h.store.SetSystemState(ctx, movedFromKey(last.ThreadID), string(kept))
}

// whereItWas is the directory a conversation had on another device before.
func whereItWas(ctx context.Context, h *Hub, sess domain.Session, n domain.Node) (repoLocation, error) {
	at := repoLocation{Node: n.ID, Name: n.Name}
	err := h.store.Reader().QueryRowContext(ctx, `SELECT cwd FROM sessions WHERE thread_id=? AND node_id=? ORDER BY rtrim(created_at,'Z') DESC,rowid DESC LIMIT 1`, sess.ThreadID, n.ID).Scan(&at.Path)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return at, say.Errorf("这条对话没有在 %s 上做过，用 name 写明要去那里的哪个仓库", n.Name)
	case err == nil && !h.nodes.IsOnline(n.ID):
		return at, say.Errorf("%s 现在不在线。告诉本人要等它连上", n.Name)
	}
	return at, err
}
