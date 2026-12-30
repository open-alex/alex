package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/version"
)

var deviceLog = log.New(os.Stderr, "alex hub: ", log.LstdFlags|log.Lmsgprefix)

// recordTries is how often a record may fail for a reason that is not the
// database's before it is left out.
const recordTries = 5

// stuck is the record of a device that Alex could not store yet.
type stuck struct {
	seq   int64
	tries int
}

// take stores one record of a device and confirms it. The device keeps what is
// not confirmed. Confirming one confirms all before it, so nothing behind a stuck
// one may be stored until that one is in or left out.
func (nh *NodeHub) take(ctx context.Context, nc *nodeConn, ev protocol.NodeEventParams) {
	if nc.stuck.seq != 0 && ev.Seq > nc.stuck.seq {
		nc.replayThrough = max(nc.replayThrough, ev.Seq)
		return
	}
	cur, err := nh.store.GetNode(ctx, nc.nodeID)
	if errors.Is(err, sql.ErrNoRows) { // removed by the owner
		_ = nc.conn.CloseNow()
		return
	}
	if err == nil && ev.Seq > cur.LastHubEventSeq {
		if err = nh.keep(ctx, ev); err != nil && (store.Refused(err) || !store.Unavailable(err) && ctx.Err() == nil && nc.stuck.tries+1 >= recordTries) {
			deviceLog.Printf("device %q: left out record %d (%s of %s): %v", nc.nodeID, ev.Seq, ev.EventType, ev.SessionID, err)
			nh.onLeftOut(ctx, ev)
			err = nil
		}
		if err == nil {
			err = nh.store.UpdateNodeAckSeq(ctx, nc.nodeID, ev.Seq)
		}
	}
	if err != nil {
		nh.askAgain(ctx, nc, ev.Seq, err)
		return
	}
	nc.stuck = stuck{}
	if nc.replayThrough != 0 && ev.Seq >= nc.replayThrough {
		nc.replayThrough = 0
		if !nc.outdated {
			nh.notifyReconcile(ctx, nc.nodeID, nc.reportedActive)
		}
		nc.outdated = false
	}
	ackBytes, _ := json.Marshal(protocol.AckEventsParams{UpToSeq: ev.Seq})
	_ = nc.send(ctx, protocol.WireMessage{Method: protocol.MethodAckEvents, Params: ackBytes})
}

func (nh *NodeHub) keep(ctx context.Context, ev protocol.NodeEventParams) error {
	if nh.onEvent == nil {
		return nil
	}
	// The end of a turn starts the next one in the queue. That one would fail too,
	// so make sure first that the database takes anything.
	if ev.EventType == protocol.EventSessionCompleted || ev.EventType == protocol.EventSessionError {
		if err := nh.store.UpdateNodeAckSeq(ctx, ev.NodeID, ev.Seq-1); err != nil {
			return err
		}
	}
	return nh.onEvent(context.WithValue(ctx, nodeReadLoopKey{}, ev.NodeID), ev)
}

// askAgain has the device send everything from seq on once more, after a pause.
// Every device program does that when it is told again how far Alex has come.
func (nh *NodeHub) askAgain(ctx context.Context, nc *nodeConn, seq int64, cause error) {
	if nc.stuck.seq != seq {
		nc.stuck = stuck{seq: seq}
		deviceLog.Printf("device %q: cannot store record %d, will try again: %v", nc.nodeID, seq, cause)
	}
	nc.stuck.tries++
	nc.outdated = true
	nc.replayThrough = max(nc.replayThrough, seq)
	raw, _ := json.Marshal(protocol.NodeRegisterResult{NodeID: nc.nodeID, ProtocolVersion: version.ProtocolVersion, LastHubAckedSeq: seq - 1})
	time.AfterFunc(min(nh.retry<<min(nc.stuck.tries-1, 5), 30*time.Second), func() {
		_ = nc.send(ctx, protocol.WireMessage{ID: "again", Result: raw})
	})
}

// recordID stays the same when a device sends a record again.
func recordID(prefix string, command string, ev protocol.NodeEventParams) string {
	if command == "" {
		return ""
	}
	return prefix + domain.ComputeHash(command, fmt.Sprint(ev.Seq))[:26]
}

// tellLeftOut says in the conversation which record of a device is missing. The
// rest of the turn is there.
func tellLeftOut(ctx context.Context, h *Hub, ev protocol.NodeEventParams) {
	sess, err := h.store.GetSession(ctx, ev.SessionID)
	if err != nil {
		return
	}
	var meta turnMeta
	_ = json.Unmarshal(ev.Payload, &meta)
	kind, text := "step", say.T("这一轮有执行记录没能存下来，已经跳过，后面的照常收。")
	switch ev.EventType {
	case protocol.EventAssistantMessage:
		kind, text = "answer", say.T("设备发来的一段回答没能存下来，已经跳过。可以让它再说一遍，或者到那台设备上看。")
	case protocol.EventApprovalRequested:
		var ask struct {
			ID domain.ApprovalID `json:"approval_id"`
		}
		_ = json.Unmarshal(ev.Payload, &ask)
		kind, text = "approval", say.T("它要你批准一步，但这条请求没能存下来，已经替你拒绝，没有执行。")
		_ = h.nodes.SendResolveApproval(ctx, sess.NodeID, protocol.ResolveApprovalParams{ApprovalID: ask.ID, SessionID: sess.ID, Resolver: "hub"})
	case protocol.EventSessionCompleted, protocol.EventSessionError:
		turns, _ := openTurns(ctx, h)
		giveUp(ctx, h, sess, turns[sess.ID], orphanUnsaved)
		return
	}
	th, err := h.store.GetThread(ctx, sess.ThreadID)
	if err != nil {
		return
	}
	// Once for each kind in a turn, however many there are.
	_, _ = h.store.AppendMessage(ctx, domain.Message{
		ID:     domain.MessageID("msg_" + domain.ComputeHash(string(sess.ID), commandID(meta.ID, meta.Command), kind)[:26]),
		ChatID: th.ChatID, ThreadID: th.ID, SessionID: sess.ID, SenderType: "system", SenderID: "hub", Direction: "internal", Content: text,
	})
	h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
}

// takeActivity passes on what a turn is doing between its steps. What the owner
// has to know about later as well stays in the conversation.
func takeActivity(ctx context.Context, h *Hub, ev protocol.NodeEventParams, th domain.Thread, sess domain.Session, meta turnMeta, bus map[string]any) {
	var p struct {
		ID         string            `json:"id"`
		Kind       string            `json:"kind"`
		Text       string            `json:"text"`
		ErrorClass domain.ErrorClass `json:"error_class"`
		ResetsAt   int64             `json:"resets_at"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	switch p.Kind {
	case protocol.ActivityNotice:
		keepNotice(ctx, h, ev, th, sess, meta, "hub", p.Text)
	case protocol.ActivityHelperFailed:
		s := whyStopped(string(domain.SessionFailed), trouble{class: p.ErrorClass, resets: believable(p.ResetsAt, h.now()), report: p.Text}.String(), h.now())
		text := say.T("助手没做完：%s。", s.Why)
		if s.Open && s.Detail != "" {
			text += "\n\n" + s.Detail
		}
		keepNotice(ctx, h, ev, th, sess, meta, "hub", text)
		h.feishuLive.addReceipt(sess.ID, text)
		p.Text = "" // it is not what the turn is at
	case protocol.ActivityUnfetched:
		keepNotice(ctx, h, ev, th, sess, meta, "hub", say.T("之前的附件 %s 没有取到，这一轮没有带。用得上的话请重新发一次。", p.Text))
		p.Text = ""
	case protocol.ActivityRetry:
		sign := store.Sign{At: h.now().UTC(), Kind: protocol.ActivityThinking}
		if p.Text = askedAgain(ev); p.Text != "" {
			sign.Kind, sign.Text = p.Kind, p.Text
			if last, err := h.store.LastSign(ctx, th.ID, sess.ID); err == nil && !last.At.IsZero() {
				sign.At = last.At // asking once more is no sign of the model
			}
		}
		_ = h.store.NoteSign(ctx, sess.ID, sign)
	case protocol.ActivityBackground:
		p.Text = say.T("在等后台的「%s」跑完", p.Text)
		_ = h.store.NoteSign(ctx, sess.ID, store.Sign{At: h.now().UTC(), Kind: p.Kind, Text: p.Text})
	case protocol.ActivityThinking:
		_ = h.store.NoteSign(ctx, sess.ID, store.Sign{At: h.now().UTC(), Kind: p.Kind})
	}
	bus["activity_id"], bus["activity_kind"], bus["text"] = p.ID, p.Kind, p.Text
	if h.feishuLive != nil {
		h.feishuLive.OnActivityNote(th.ID, sess.ID, p.Kind, p.Text)
	}
}

// keepNotice puts into the conversation what the owner has to know of a turn that
// goes on.
func keepNotice(ctx context.Context, h *Hub, ev protocol.NodeEventParams, th domain.Thread, sess domain.Session, meta turnMeta, by, text string) {
	m := domain.Message{ID: domain.MessageID(recordID("msg_", commandID(meta.ID, meta.Command), ev)),
		ChatID: th.ChatID, ThreadID: th.ID, SessionID: sess.ID, SenderType: "system", SenderID: by, Direction: "internal", Content: text}
	if by == store.CompactedSender {
		m.Compaction = reportedCompaction(ev.Payload)
	}
	_, _ = h.store.AppendMessage(ctx, m)
	h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
}

// An old device sends only the notice. Missing fields stay absent, including
// when the only text would expose private context inserted by the Hub.
func reportedCompaction(payload json.RawMessage) *domain.Compaction {
	var data struct {
		Compaction domain.Compaction `json:"compaction"`
	}
	if json.Unmarshal(payload, &data) != nil {
		return nil
	}
	d := data.Compaction
	if d.PreTokens != nil && *d.PreTokens < 0 {
		d.PreTokens = nil
	}
	if d.PostTokens != nil && *d.PostTokens < 0 {
		d.PostTokens = nil
	}
	if strings.Contains(d.Summary, "<external_data") || strings.Contains(d.Summary, "<alex_delta>") {
		d.Summary = ""
	}
	d.Summary = clip(scrub(d.Summary), 32000)
	if d == (domain.Compaction{}) {
		return nil
	}
	return &d
}

// One-shot and group replies carry optional numeric prices. Older devices
// omit the field altogether, including when they supplied token counts.
func replyCost(price *float64) (float64, bool) {
	if price == nil {
		return 0, false
	}
	return protocol.UsageCost(*price, true)
}

func takeUsage(ctx context.Context, h *Hub, ev protocol.NodeEventParams, th domain.Thread, sess domain.Session, meta turnMeta) error {
	if ev.EventType == protocol.EventQuotaReported {
		return keepQuotas(ctx, h, ev, sess)
	}
	var p struct {
		Model        string `json:"model"`
		InputTokens  int64  `json:"input_tokens"`
		CachedTokens int64  `json:"cached_tokens"`
		CacheWrite   int64  `json:"cache_write"`
		OutputTokens int64  `json:"output_tokens"`
		CostUSD      any    `json:"cost_usd"`
		CostReported bool   `json:"cost_reported"`
		PrefixReused bool   `json:"prefix_reused"`
		Context      int64  `json:"context_tokens"`
		Window       int64  `json:"context_window"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	if p.Model == "" {
		p.Model = sess.Model
	}
	id := recordID("usg_", commandID(meta.ID, meta.Command), ev)
	if id == "" {
		id = domain.NewID("usg")
	}
	cost, reported := protocol.UsageCost(p.CostUSD, p.CostReported)
	err := h.store.RecordUsage(ctx, domain.UsageEvent{
		ID:                id,
		SessionID:         sess.ID,
		ThreadID:          th.ID,
		MissionID:         th.MissionID,
		NodeID:            sess.NodeID,
		Harness:           sess.Harness,
		Model:             p.Model,
		InputTokens:       p.InputTokens,
		CachedInputTokens: p.CachedTokens,
		CacheWriteTokens:  p.CacheWrite,
		OutputTokens:      p.OutputTokens,
		CostUSD:           cost,
		CostReported:      reported,
		PrefixReused:      p.PrefixReused,
		ContextTokens:     p.Context,
		ContextWindow:     p.Window,
		CommandID:         commandID(meta.ID, meta.Command),
		CreatedAt:         h.now(),
	})
	if err != nil && !store.Refused(err) { // refused: counted already
		return err
	}
	used, err := h.store.TurnUsage(ctx, id)
	if err != nil {
		return err
	}
	if err := h.noteUsageReported(ctx, sess.ID); err != nil {
		return err
	}
	if h.feishuLive != nil {
		h.feishuLive.OnUsageReported(th.ID, sess.ID, p.Model, used.InputTokens, used.OutputTokens, used.CostUSD)
	}
	return nil
}
