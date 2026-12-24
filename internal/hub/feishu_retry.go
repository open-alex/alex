package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// errCardLost is for a card whose sentence cannot be found. The latest one of the
// conversation may be another, and doing that again may do harm.
var errCardLost = refusal(say.Later("找不到这张卡片是哪句话的，可能已经撤回或挪走了。要做就再说一次。"))

// sayAgain does once more what a card is about, however much was said since. If
// that has to wait, it returns what for.
func sayAgain(ctx context.Context, h *Hub, event *callback.CardActionTriggerRequest, cfg domain.FeishuConfig, tid domain.ThreadID) (waits string, err error) {
	card := ""
	if event.Context != nil {
		card = event.Context.OpenMessageID
	}
	// Cards from before the button named the row are known by their own number.
	row, _ := event.Action.Value["reply"].(string)
	var key, raw string
	err = h.store.Reader().QueryRowContext(ctx, `SELECT substr(idempotency_key,14),payload_json FROM outbox
 WHERE idempotency_key LIKE 'feishu-reply-%' AND (id=?1 OR ?1='' AND ?2<>'' AND json_extract(payload_json,'$.shown.message')=?2)`, row, card).Scan(&key, &raw)
	var p OutboxPayload
	if errors.Is(err, sql.ErrNoRows) || err == nil && json.Unmarshal([]byte(raw), &p) != nil {
		return "", errCardLost
	}
	if err != nil {
		return "", err
	}
	// A card takes a moment to change, and he taps it twice.
	ctx, release := once(ctx, h, "retry:"+key)
	defer release()
	before, _ := h.store.GetSystemState(ctx, "retried:"+key)
	for _, message := range []string{key, before} {
		if message == "" {
			continue
		}
		f, _ := h.store.FollowupBy(ctx, "", message)
		if _, live, _, _ := recalledWork(ctx, h, message); live || f.Status == store.FollowupHeld {
			return say.T("已经在重做了。"), nil
		}
	}
	if f, err := h.store.FollowupBy(ctx, "", key); err == nil && f.Status != store.FollowupSent {
		return "", resend(ctx, h, f.ID, feishuOwnerBinding(cfg)) // it did not go out
	}
	words, err := saidFor(ctx, h, domain.Message{ID: p.Shown.Turn, ThreadID: tid})
	if err != nil {
		return "", err
	}
	if len(words) == 0 || p.ChatType != "p2p" {
		return "", errCardLost
	}
	r := replyTo(ctx, h, OutboxPayload{Inbound: true, BotScope: p.BotScope, OwnerScope: p.OwnerScope, FeishuThreadID: p.FeishuThreadID, ChatID: p.ChatID, ChatType: p.ChatType, ReplyTo: card})
	again := SendRequest{ThreadID: tid, Channel: "feishu", ExternalChatID: "main", ExternalMsgID: domain.NewID("retry"), Tier: cfg.DefaultTier, feishuRoute: &r.route, by: fromFeishu(p.OwnerScope), ownerBinding: p.OwnerScope, placed: true}
	var said, heard []string
	placed := routesIn(ctx, h, tid)
	for _, m := range words {
		said, heard = append(said, m.Content), append(heard, m.Content+quoteForModel(ctx, h, placed[m.ID].Quoted))
		for _, a := range m.Attachments {
			again.AssetIDs = append(again.AssetIDs, a.ID)
		}
	}
	again.Prompt, again.modelPrompt = strings.Join(said, "\n\n"), strings.Join(heard, "\n\n")
	if err = asItWas(ctx, h, &again); err != nil {
		return "", err
	}
	own := turnTier(ctx, h, again, h.now()) // no more than it had, nor than is allowed by now
	again.PermissionMode = lesser(cmp.Or(ranIn(ctx, h, takenOverAs(ctx, h, p.Shown.Turn)), own), own)
	if err = h.store.SetSystemState(ctx, "retried:"+key, again.ExternalMsgID); err != nil {
		return "", err
	}
	res, err := h.Send(ctx, again)
	if err != nil || res.Held {
		return res.StatusText, err
	}
	// As for a message, so that a restart does not lose the answer.
	payload, _ := json.Marshal(r.route)
	reply, err := h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", IdempotencyKey: "feishu-reply-" + again.ExternalMsgID, PayloadJSON: string(payload)})
	if err != nil {
		return "", err
	}
	r.id = reply.ID
	r.follow(ctx, cfg, res)
	return "", nil
}

// saidFor lists the sentences that a turn is about: the one that began it, what
// had waited with that one, and what was added later. What was taken back since,
// or put into another conversation, is left out.
func saidFor(ctx context.Context, h *Hub, turn domain.Message) ([]domain.Message, error) {
	began := beganBy(ctx, h, turn.ID)
	ids := []domain.MessageID{began}
	for _, input := range []domain.MessageID{began, takenOverAs(ctx, h, began)} {
		_, _, err := h.store.TurnFor(ctx, input)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		heard, e := h.store.SaidWith(ctx, input)
		if err = errors.Join(err, e); err != nil {
			return nil, err
		}
		for _, f := range heard {
			if !byOthers(ctx, h, unpack(f)) {
				ids = append(ids, f.Message)
			}
		}
	}
	near, _, _, err := h.store.MessageWindow(ctx, turn.ThreadID, 200, string(began))
	placed := routesIn(ctx, h, turn.ThreadID)
	return slices.DeleteFunc(near, func(m domain.Message) bool {
		return m.Recalled || placed[m.ID].MovedTo != "" || !slices.Contains(ids, m.ID)
	}), err
}
