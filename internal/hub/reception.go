package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// The seat at the front desk is taken in turns. A conversation sits there until it is
// busy, has been left alone so long that reading it again costs more than beginning
// anew, or finds that what he says is a matter apart from the one it holds. Then another
// takes the seat and this one goes on as any other conversation. It keeps the tools it
// began with: a session whose tools change pays once more for all it has read.

const (
	seatsKey     = "front-desk-seats"
	seatsKept    = 200
	mattersShown = 8
	seatSaid     = 6 // messages of the one before that the next one is told
)

// seatStale is how long a conversation may be left and still take the next sentence.
// Past that most of what it has read is no longer cached.
var seatStale = 30 * time.Minute

// seats are those that sat there, the latest to leave at the end.
func seats(ctx context.Context, h *Hub) (list []domain.ThreadID) {
	raw, _ := h.store.GetSystemState(ctx, seatsKey)
	_ = json.Unmarshal([]byte(raw), &list)
	return list
}

func satThere(ctx context.Context, h *Hub, tid domain.ThreadID) bool {
	return tid != "" && readDesk(ctx, h).On && slices.Contains(seats(ctx, h), tid)
}

// leftSeat keeps that it sat there. The caller holds the desk.
func leftSeat(ctx context.Context, h *Hub, tid domain.ThreadID) error {
	list := append(slices.DeleteFunc(seats(ctx, h), func(id domain.ThreadID) bool { return id == tid }), tid)
	raw, _ := json.Marshal(list[max(0, len(list)-seatsKept):])
	return h.store.SetSystemState(ctx, seatsKey, string(raw))
}

// A quick lookup can be answered in place. Even a silent turn gives up
// the seat after this long, unless it has already handed the order off.
var seatWorkAfter = time.Minute

func watchSeat(ctx context.Context, h *Hub, tid domain.ThreadID, sid domain.SessionID, command string) {
	time.AfterFunc(seatWorkAfter, func() {
		if err := leaveForWork(context.WithoutCancel(ctx), h, tid, sid, command, false); err != nil {
			deviceLog.Printf("front desk: %v", err)
		}
	})
}

// Match file operations, never the command line or a substring such as
// "write" in write_stdin or TodoWrite.
func editsFile(run domain.ToolRun) bool {
	switch run.Kind {
	case "thinking", "command", "search":
		return false
	case "file_change", "fileChange", "edit", "write", "patch":
		return true
	}
	switch strings.ToLower(protocol.BareToolName(run.Tool)) {
	case "edit", "multiedit", "multi_edit", "notebookedit", "notebook_edit", "edit_file", "editfile",
		"write", "write_file", "writefile", "write_to_file", "alex_write_file_scoped",
		"patch", "apply_patch", "applypatch", "filechange", "file_change",
		"replace", "replace_in_file", "replace_string_in_file", "multi_replace_string_in_file", "str_replace":
		return true
	}
	return false
}

func startsDeskWork(ctx context.Context, h *Hub, run domain.ToolRun, command string) error {
	if !editsFile(run) {
		return nil
	}
	return leaveForWork(ctx, h, run.ThreadID, run.SessionID, command, true)
}

func leaveForWork(ctx context.Context, h *Hub, tid domain.ThreadID, sid domain.SessionID, command string, editing bool) error {
	if !isDesk(ctx, h, tid) {
		return nil
	}
	ok, err := h.store.MarkDeskWork(ctx, sid, command, editing)
	if err != nil || !ok {
		return err
	}
	if err := leaveSeat(ctx, h, tid); err != nil {
		return err
	}
	// A fresh seat also receives inbox news before the owner speaks again.
	_, err = deskThread(ctx, h)
	return err
}

// leaveSeat has a conversation give up the seat, under the name of what it was asked first.
func leaveSeat(ctx context.Context, h *Hub, tid domain.ThreadID) error {
	defer meetTurn(h, deskKey)()
	d := readDesk(ctx, h)
	if tid == "" || d.Thread != tid {
		return nil
	}
	if err := leftSeat(ctx, h, tid); err != nil {
		return err
	}
	d.Thread = ""
	if err := writeDesk(ctx, h, d); err != nil {
		return err
	}
	nameSeat(ctx, h, tid)
	h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
	return nil
}

func nameSeat(ctx context.Context, h *Hub, tid domain.ThreadID) {
	if th, err := h.store.GetThread(ctx, tid); err != nil || th.Title != say.T("总台") {
		return // he has named it himself
	}
	said, err := h.store.ListMessages(ctx, tid, 200)
	if err != nil {
		return
	}
	for _, m := range said {
		if m.SenderType != "user" || m.SenderID != "web" || h.store.Repeated(ctx, m.ID) {
			continue // what was passed on is not what it holds
		}
		if title := titleFrom(m.Content); title != "" {
			_ = h.store.ChangeThread(ctx, tid, title, nil)
			return
		}
	}
}

// seatTaken tells whether the next sentence is better heard by another conversation
// than by the one that sits there and has a session.
func seatTaken(ctx context.Context, h *Hub, req SendRequest, tid domain.ThreadID, last domain.Session) bool {
	if last.Status == domain.SessionDetachedExternal || awaits(ctx, h, store.Followup{ThreadID: tid, Request: pack(SendRequest{ThreadID: tid, ownerBinding: req.ownerBinding, by: req.by})}) != "" {
		return true
	}
	if req.Urgent { // he wants it to cut in on what is being done
		return false
	}
	if !h.AtRest(ctx, tid) {
		return true
	}
	if w, waits, err := limitWaitIn(ctx, h, tid); err == nil && waits && !w.Over {
		return true
	}
	said, err := h.store.ListMessages(ctx, tid, 1)
	return err == nil && len(said) > 0 && h.now().Sub(said[len(said)-1].CreatedAt) > seatStale
}

// matters is what conversations that sat there before still hold, so that what is said
// about one of them can be passed on to it. A new session also hears what was finished
// and how the talk with the one before it went.
func matters(ctx context.Context, h *Hub, current domain.ThreadID, anew bool) string {
	list := slices.DeleteFunc(seats(ctx, h), func(id domain.ThreadID) bool { return id == current })
	slices.Reverse(list)
	var rows strings.Builder
	var before domain.Thread
	n := 0
	for _, id := range list {
		if n == mattersShown {
			break
		}
		th, err := h.store.GetThread(ctx, id)
		if away, e := h.store.Archived(ctx, id); err != nil || e != nil || away {
			continue
		}
		if before.ID == "" {
			before = th
		}
		w, err := workOf(ctx, h, waitRequest{Kind: waitThread, After: id})
		if err != nil {
			continue
		}
		var state string
		switch {
		case w.goesOn && w.note != "":
			state = "在等本人：" + plainLabel(w.note, 120)
		case w.goesOn:
			state = "在做"
		case !anew:
			continue
		case w.broke || w.dropped:
			state = "没做成"
		default:
			text, _ := lastAnswerIn(ctx, h, id)
			if text == "" {
				continue
			}
			state = "答过了：" + plainLabel(text, 80)
		}
		n++
		rows.WriteString("\n- 《" + plainLabel(feishu.CleanThreadTitle(th.Title), 60) + "》（thread_id " + string(id) + "）" + state)
	}
	var b strings.Builder
	if n > 0 {
		b.WriteString("\n\n别的对话手上的事（这句如果是补充其中一件，用 " + protocol.DeskPassTool + " 带上它的 thread_id 把原话交过去）：" + rows.String())
	}
	if !anew || before.ID == "" {
		return b.String()
	}
	said, err := h.store.ListMessages(ctx, before.ID, 40)
	if err != nil {
		return b.String()
	}
	var tail []string
	for i := len(said) - 1; i >= 0 && len(tail) < seatSaid; i-- {
		who := map[string]string{"user": "本人", "assistant": "回答"}[said[i].SenderType]
		if who != "" && said[i].SenderID != "handoff" {
			tail = append(tail, who+"："+plainLabel(said[i].Content, 200))
		}
	}
	if len(tail) > 0 {
		slices.Reverse(tail)
		b.WriteString("\n\n上一位接待《" + plainLabel(feishu.CleanThreadTitle(before.Title), 60) + "》（thread_id " + string(before.ID) + "）最后几句，接得上就接：\n" + strings.Join(tail, "\n"))
	}
	return b.String()
}

// deskPass hands what the owner just said at the desk, word for word, to the
// conversation it belongs to. Without one it goes to a conversation that takes the seat
// for it, as the one asking holds something else.
func deskPass(ctx context.Context, h *Hub, sess domain.Session, th domain.Thread, raw json.RawMessage) (any, error) {
	var in struct {
		Event  string          `json:"event_id"`
		Thread domain.ThreadID `json:"thread_id"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	by := worksFor(ctx, h, sess)
	if by.Name != theOwner && by.Name != itself {
		return nil, say.Errorf("这一轮里不只本人说过话，不能代他转交。等本人自己说一句再转")
	}
	turn, err := h.store.SpokenTurn(ctx, sess.ID)
	if err != nil {
		return nil, err
	}
	said := slices.DeleteFunc(deskIn(ctx, h, store.DeskOpen), func(e store.DeskEvent) bool {
		return e.Kind != store.DeskSaid || e.Turn != turn.Command || e.Input == "" || in.Event != "" && e.ID != in.Event
	})
	if len(said) == 0 {
		return nil, say.Errorf("这一轮里没有本人在总台说的、还没处置的原话可以转交。要给别的对话带话用 %s", "alex_session_send")
	}
	if len(said) > 1 {
		ids := make([]string, len(said))
		for i, e := range said {
			ids[i] = e.ID
		}
		return nil, say.Errorf("这一轮里有几句，用 event_id 指明一句：%s", strings.Join(ids, "、"))
	}
	e := said[0]
	number := "pass:" + e.ID
	ctx, release := once(context.WithoutCancel(ctx), h, number)
	defer release()
	to := in.Thread
	if to == "" {
		if err := leaveSeat(ctx, h, th.ID); err != nil {
			return nil, err
		}
		if to, err = deskThread(ctx, h); err != nil {
			return nil, err
		}
	} else {
		target, err := h.store.GetThread(ctx, to)
		if err != nil || !h.localProfileAllowed(ctx, target) {
			return nil, say.Errorf("没有找到这条对话，用 %s 核对编号", recapTool)
		}
		if away, err := h.store.Archived(ctx, to); err != nil || away {
			return nil, say.Errorf("这条对话已经归档了")
		}
	}
	if to == th.ID {
		return nil, say.Errorf("就是这条对话，直接办")
	}
	req, spoken := deskOrder(ctx, h, []string{e.ID})
	req.ThreadID, req.ExternalMsgID = to, number
	req.by = speaker{Name: theOwner, Proved: by.Proved}
	req.ownerBinding, req.saidAt = whoseConversation(ctx, h, th.ID)
	// As on the home page: what he picked is for the work, see toDesk.
	req.picks = e.Picks
	if _, err := h.store.GetLatestSessionByThread(ctx, to); err == nil {
		req.picks, req.Tier, req.Harness = "", "", ""
	}
	req.NodeName, req.Model, req.Effort, req.CWD, req.ProjectID, req.WriteIntent, req.Labels = "", "", "", "", "", false, nil
	req.FiledIn, req.Repository, req.ScopeRoots, req.Isolation = "", nil, nil, ""
	// Passing words on never widens what may be done with them: no more than the
	// desk works with, than he allows by now, and than the conversation has.
	_, began := h.store.GetLatestSessionByThread(ctx, to)
	req.placed = true
	req.PermissionMode = lesser(sess.PermissionMode, turnTier(ctx, h, req, spoken))
	if began == nil {
		req.PermissionMode = lesser(req.PermissionMode, tierOf(ctx, h, SendRequest{ThreadID: to}))
	}
	res, err := h.Send(ctx, req)
	if err != nil {
		return nil, err
	}
	// It stands where it went and no longer here, as if he had said it there.
	err = h.store.MarkRepeated(ctx, domain.MessageID(e.Input))
	target, e2 := h.store.GetThread(ctx, res.ThreadID)
	title := plainLabel(feishu.CleanThreadTitle(target.Title), 60)
	if _, e3 := h.store.SettleDeskEvent(ctx, e.ID, store.DeskSettled, say.T("原话交给《%s》了", title)); cmp.Or(err, e2, e3) != nil {
		return nil, cmp.Or(err, e2, e3)
	}
	for _, id := range []domain.ThreadID{th.ID, res.ThreadID} {
		h.bus.Publish("thread.updated", map[string]any{"thread_id": id})
	}
	return map[string]any{"thread_id": res.ThreadID, "title": title, "link": "/c/" + string(res.ThreadID), "queued": res.Held || res.Queued,
		"note": "原话已经交过去了。这句不用再回答，直接结束这一轮；结果在那条对话里给本人，不会送回这里。"}, nil
}
