package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

// OutboxInboxChanged invalidates only the display of the inbox.
const OutboxInboxChanged = "inbox.changed"

// OutboxThreadUpdate publishes a verbatim outbound thread message (e.g. an owner-confirmed
// Inbox reply) over SSE so the bound channel runtime delivers the exact approved text.
const OutboxThreadUpdate = "thread.update"

// OutboxWorkspaceChanged notifies connected clients that non-inbox workspace state
// (timers, external agents, capability scopes) changed without triggering inbox refetches.
const OutboxWorkspaceChanged = "workspace.changed"

// Inbox returns channel inputs and actionable system notices visible to the workspace owner.
func (s *Service) Inbox(ctx context.Context, scope domain.AuthScope, space string, filter domain.InboxFilter) (domain.InboxPage, error) {
	if err := goalAccess(ctx, s.store, scope, space); err != nil {
		return domain.InboxPage{}, err
	}
	return s.store.Routing().ListInbox(ctx, scope, space, filter)
}

// ClassifyInbox changes only an owner's reading or filing decision. In particular it
// never grants a message sender permissions, approves work, or sends replies.
// Read-state updates (read/unread/read_all) are idempotent and do not contend with
// optimistic-locked filing updates (link/reference/clear).
func (s *Service) ClassifyInbox(ctx context.Context, scope domain.AuthScope, space, id, action, matter string, version int) error {
	if action == "read_all" || action == "dismiss_all" {
		return s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
			if err := goalAccess(ctx, tx, scope, space); err != nil {
				return err
			}
			marked, err := tx.Routing().MarkAllInboxRead(ctx, scope, space, matter)
			if err != nil {
				return err
			}
			var dismissed int64
			if action == "dismiss_all" {
				// Paginate through all pending items (bounded at 20 pages / 1000 items per call).
				before := ""
				for range 20 {
					pendingPage, pErr := tx.Routing().ListInbox(ctx, scope, space, domain.InboxFilter{
						Filter: "pending",
						Matter: matter,
						Before: before,
					})
					if pErr != nil {
						return pErr
					}
					if len(pendingPage.Messages) == 0 {
						break
					}
					for _, it := range pendingPage.Messages {
						if it.Matter != "" || it.Reference {
							continue
						}
						it.Read = true
						it.Reference = true
						if sErr := tx.Routing().SaveInboxChoice(ctx, scope, space, it, it.Version); sErr != nil {
							return sErr
						}
						dismissed++
					}
					if pendingPage.Next == "" || pendingPage.Next == before {
						break
					}
					before = pendingPage.Next
				}
			}
			if marked == 0 && dismissed == 0 {
				return nil
			}
			now := s.now()
			summary := "收件箱消息已全部标为已读"
			if action == "dismiss_all" {
				summary = "收件箱消息已全部已阅归档"
			}
			event := domain.Event{
				ID:          domain.NewID(),
				SpaceID:     space,
				ActorUserID: scope.UserID,
				Identity:    domain.IdentityOwner,
				Source:      "inbox",
				Kind:        "inbox." + action,
				MatterID:    matter,
				Visibility:  domain.VisibilityPrivate,
				TraceID:     obs.GetCorrelation(ctx).TraceID,
				Summary:     summary,
				OccurredAt:  now,
			}
			if err := tx.Events().AppendEvent(ctx, scope, event); err != nil {
				return err
			}
			return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
				ID:             domain.NewID(),
				Topic:          OutboxInboxChanged,
				PayloadJSON:    []byte("{}"),
				TraceID:        event.TraceID,
				RunAt:          now,
				MaxAttempts:    5,
				IdempotencyKey: fmt.Sprintf("inbox:%s:%s:%s:%s", action, space, matter, event.ID),
			})
		})
	}
	if id == "" || version < 0 {
		return domain.ErrInvalidInput
	}
	return s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := goalAccess(ctx, tx, scope, space); err != nil {
			return err
		}
		page, err := tx.Routing().ListInbox(ctx, scope, space, domain.InboxFilter{Message: id})
		if err != nil {
			return err
		}
		if len(page.Messages) != 1 {
			return domain.ErrNotFound
		}
		item := page.Messages[0]
		now := s.now()
		switch action {
		case "read", "unread":
			want := action == "read"
			if item.Read == want {
				return nil
			}
			if err := tx.Routing().SaveInboxReadState(ctx, scope, space, id, want); err != nil {
				return err
			}
			event := domain.Event{
				ID:          domain.NewID(),
				SpaceID:     space,
				ActorUserID: scope.UserID,
				Identity:    domain.IdentityOwner,
				Source:      "inbox",
				Kind:        "inbox." + action,
				ThreadID:    item.Thread,
				MatterID:    item.Matter,
				Visibility:  domain.VisibilityPrivate,
				TraceID:     obs.GetCorrelation(ctx).TraceID,
				Summary:     "收件箱阅读状态已更新",
				OccurredAt:  now,
			}
			if err := tx.Events().AppendEvent(ctx, scope, event); err != nil {
				return err
			}
			return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
				ID:             domain.NewID(),
				Topic:          OutboxInboxChanged,
				PayloadJSON:    []byte("{}"),
				TraceID:        event.TraceID,
				RunAt:          now,
				MaxAttempts:    5,
				IdempotencyKey: fmt.Sprintf("inbox:%s:%s:%s", id, action, event.ID),
			})
		case "dismiss":
			if !item.Read {
				if err := tx.Routing().SaveInboxReadState(ctx, scope, space, id, true); err != nil {
					return err
				}
				item.Read = true
			}
			if item.Matter == "" && !item.Reference {
				item.Reference = true
				if err := tx.Routing().SaveInboxChoice(ctx, scope, space, item, item.Version); err != nil {
					return err
				}
			}
			event := domain.Event{
				ID:          domain.NewID(),
				SpaceID:     space,
				ActorUserID: scope.UserID,
				Identity:    domain.IdentityOwner,
				Source:      "inbox",
				Kind:        "inbox.dismiss",
				ThreadID:    item.Thread,
				MatterID:    item.Matter,
				Visibility:  domain.VisibilityPrivate,
				TraceID:     obs.GetCorrelation(ctx).TraceID,
				Summary:     "收件箱消息已阅并归档",
				OccurredAt:  now,
			}
			if err := tx.Events().AppendEvent(ctx, scope, event); err != nil {
				return err
			}
			return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
				ID:             domain.NewID(),
				Topic:          OutboxInboxChanged,
				PayloadJSON:    []byte("{}"),
				TraceID:        event.TraceID,
				RunAt:          now,
				MaxAttempts:    5,
				IdempotencyKey: fmt.Sprintf("inbox:dismiss:%s:%s", id, event.ID),
			})
		case "clear":
			if !item.Manual && !item.Reference {
				return nil
			}
			item.Manual = false
			item.Matter = ""
			item.Reference = false
		case "link":
			if matter == "" {
				return domain.ErrInvalidInput
			}
			if item.Matter == matter {
				return nil
			}
			if item.Matter != "" {
				return domain.ErrConflict
			}
			m, err := tx.Matters().GetMatter(ctx, scope, matter)
			if err != nil {
				return err
			}
			if m.SpaceID != space || m.OwnerUserID != scope.UserID || m.State == domain.MatterStateCanceled || m.State == domain.MatterStateDone {
				return domain.ErrForbidden
			}
			if m.ThreadID != "" {
				thread, err := tx.Threads().GetThread(ctx, scope, m.ThreadID)
				if err != nil {
					return err
				}
				if !visibleDiscussion(thread, scope, space) {
					return domain.ErrForbidden
				}
			}
			item.Matter = m.ID
			item.Manual = true
			item.Reference = false
		case "reference":
			if item.Reference {
				return nil
			}
			if item.Matter != "" {
				return domain.ErrConflict
			}
			item.Reference = true
		default:
			return domain.ErrInvalidInput
		}
		if item.Version != version {
			return domain.ErrConflict
		}
		if err := tx.Routing().SaveInboxChoice(ctx, scope, space, item, version); err != nil {
			return err
		}
		event := domain.Event{
			ID:          domain.NewID(),
			SpaceID:     space,
			ActorUserID: scope.UserID,
			Identity:    domain.IdentityOwner,
			Source:      "inbox",
			Kind:        "inbox." + action,
			ThreadID:    item.Thread,
			MatterID:    item.Matter,
			Visibility:  domain.VisibilityPrivate,
			TraceID:     obs.GetCorrelation(ctx).TraceID,
			Summary:     "收件箱归类记录已更新",
			OccurredAt:  now,
		}
		if err := tx.Events().AppendEvent(ctx, scope, event); err != nil {
			return err
		}
		return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
			ID:             domain.NewID(),
			Topic:          OutboxInboxChanged,
			PayloadJSON:    []byte("{}"),
			TraceID:        event.TraceID,
			RunAt:          now,
			MaxAttempts:    5,
			IdempotencyKey: fmt.Sprintf("inbox:%s:%d", id, version+1),
		})
	})
}

// InboxReplyDraft holds a preview of what Alex proposes to reply to an Inbox item before sending.
type InboxReplyDraft struct {
	Draft    string
	Mode     string // "existing" | "generated" | "fallback"
	ThreadID string
	Masked   bool
	Note     string
}

// DraftInboxReply synchronously produces or retrieves the reply text Alex proposes for one
// Inbox item so the owner sees the exact wording before approving delivery.
func (s *Service) DraftInboxReply(ctx context.Context, scope domain.AuthScope, space, id, instruction string, regenerate bool) (InboxReplyDraft, error) {
	if strings.TrimSpace(id) == "" {
		return InboxReplyDraft{}, domain.ErrInvalidInput
	}
	if err := goalAccess(ctx, s.store, scope, space); err != nil {
		return InboxReplyDraft{}, err
	}
	page, err := s.store.Routing().ListInbox(ctx, scope, space, domain.InboxFilter{Message: id})
	if err != nil {
		return InboxReplyDraft{}, err
	}
	if len(page.Messages) != 1 {
		return InboxReplyDraft{}, domain.ErrNotFound
	}
	item := page.Messages[0]
	if item.Kind == "notice" {
		return InboxReplyDraft{}, fmt.Errorf("system notices do not accept external reply drafts: %w", domain.ErrInvalidInput)
	}
	turn, err := s.store.Threads().GetTurn(ctx, scope, item.ID)
	if err != nil {
		return InboxReplyDraft{}, err
	}
	cleanInstr := strings.TrimSpace(instruction)
	if !regenerate && cleanInstr == "" && strings.TrimSpace(turn.AssistantText) != "" && turn.Status == domain.TurnStatusSucceeded {
		return InboxReplyDraft{
			Draft:    strings.TrimSpace(turn.AssistantText),
			Mode:     "existing",
			ThreadID: item.Thread,
			Masked:   item.Masked,
			Note:     "该消息已由 Alex 回复并发送（下方为已发内容）。如需补充追发，请点击「重新生成」或直接修改文本后再发送。",
		}, nil
	}

	var convBuf strings.Builder
	if recent, rErr := s.store.Threads().ListRecentCompletedTurns(ctx, scope, item.Thread, 4); rErr == nil {
		for _, t := range recent {
			if t.ID == turn.ID {
				continue
			}
			if u := strings.TrimSpace(t.UserText); u != "" {
				fmt.Fprintf(&convBuf, "发件人：%s\n", truncateRunes(u, 300))
			}
			if a := strings.TrimSpace(t.AssistantText); a != "" {
				fmt.Fprintf(&convBuf, "Alex：%s\n", truncateRunes(a, 300))
			}
		}
	}
	const replyDraftSystemPrompt = "你是代主人起草对外回复的助手。请直接写出要发给发件人本人的最终中文回复正文：口吻自然、礼貌、简洁；严禁以向主人汇报的口吻开头，不要附加开场白、解释说明、标题或引号。"
	var prompt strings.Builder
	prompt.WriteString("请为下面这条收件箱消息起草一段可直接发送给发件人的回复正文。")
	if item.Masked {
		prompt.WriteString("\n安全约束：该消息来自对外隔离面具（external_safe），回复对外部人员可见，严禁提及任何私有路径、内部凭据、密钥、私密笔记或未公开信息。")
	}
	if cleanInstr != "" {
		fmt.Fprintf(&prompt, "\n主人补充要求：%s", cleanInstr)
	}
	fmt.Fprintf(&prompt, "\n\n发件人：%s\n渠道：%s\n消息内容：\n%s",
		fallbackTitleStr(item.Sender, "外部发件人"),
		item.Channel,
		truncateRunes(formatTurnUserInputWithQuote(item.Body, item.Quoted), 1800),
	)

	gen := s.resolveTextGenerator(ctx, scope, s.TriageConfig())
	if gen != nil {
		draftCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		replyText, gErr := gen.AnswerQuick(draftCtx, prompt.String(), replyDraftSystemPrompt, convBuf.String())
		if gErr == nil && strings.TrimSpace(replyText) != "" {
			return InboxReplyDraft{
				Draft:    strings.TrimSpace(replyText),
				Mode:     "generated",
				ThreadID: item.Thread,
				Masked:   item.Masked,
				Note:     "确认内容无误后点击「确认由 Alex 发送」，系统将原样发出这段文字。",
			}, nil
		}
	}

	fallback := fmt.Sprintf("收到，关于你提到的「%s」，我已记录并正在核实，稍后给你明确答复。", truncateRunes(strings.TrimSpace(item.Body), 48))
	return InboxReplyDraft{
		Draft:    fallback,
		Mode:     "fallback",
		ThreadID: item.Thread,
		Masked:   item.Masked,
		Note:     "当前未启用快速拟稿模型，已生成安全模板草稿；可直接编辑后原样发出。",
	}, nil
}

// InboxSendReplyResult describes the deterministic outcome of sending an owner-approved Inbox reply.
type InboxSendReplyResult struct {
	TurnID       string
	ThreadID     string
	DeliveredVia string
	Duplicate    bool
}

const maxInboxReplyRunes = 16000

// SendInboxReply deterministically records and dispatches the exact owner-approved reply text
// verbatim without invoking an LLM (WYSIWYG guarantee). Duplicate submissions of the same
// (messageID, replyText / idempotencyKey) are deduplicated atomically via ChannelMessageRef.
func (s *Service) SendInboxReply(ctx context.Context, scope domain.AuthScope, space, id, replyText, idempotencyKey string) (InboxSendReplyResult, error) {
	cleanReply := strings.TrimSpace(replyText)
	if strings.TrimSpace(id) == "" || cleanReply == "" || utf8.RuneCountInString(cleanReply) > maxInboxReplyRunes {
		return InboxSendReplyResult{}, domain.ErrInvalidInput
	}
	var out InboxSendReplyResult
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := goalAccess(ctx, tx, scope, space); err != nil {
			return err
		}
		page, err := tx.Routing().ListInbox(ctx, scope, space, domain.InboxFilter{Message: id})
		if err != nil {
			return err
		}
		if len(page.Messages) != 1 {
			return domain.ErrNotFound
		}
		item := page.Messages[0]
		if item.Kind != "channel" {
			return fmt.Errorf("only external channel messages support outbound inbox replies: %w", domain.ErrInvalidInput)
		}
		origTurn, err := tx.Threads().GetTurn(ctx, scope, item.ID)
		if err != nil {
			return err
		}
		th, err := tx.Threads().GetThread(ctx, scope, item.Thread)
		if err != nil {
			return err
		}
		dedupMaterial := strings.TrimSpace(idempotencyKey)
		if dedupMaterial == "" {
			sum := sha256.Sum256([]byte(id + "\x00" + cleanReply))
			dedupMaterial = hex.EncodeToString(sum[:8])
		} else {
			sum := sha256.Sum256([]byte(id + "\x00" + dedupMaterial))
			dedupMaterial = hex.EncodeToString(sum[:8])
		}
		extKey := id + ":" + dedupMaterial
		now := s.now()
		existingRef, claimed, err := tx.Routing().ClaimChannelMessageRef(ctx, scope, domain.ChannelMessageRef{
			Channel:           "inbox_reply",
			ExternalMessageID: extKey,
			ThreadID:          th.ID,
			CreatedAt:         now,
		})
		if err != nil {
			return err
		}
		if !claimed {
			out = InboxSendReplyResult{
				TurnID:       existingRef.TurnID,
				ThreadID:     th.ID,
				DeliveredVia: th.SourceChannel,
				Duplicate:    true,
			}
			return nil
		}

		replyTurn, err := tx.Threads().CreateTurn(ctx, scope, domain.Turn{
			ThreadID:        th.ID,
			SourceChannel:   th.SourceChannel,
			SourceActor:     "owner",
			SourceMessageID: "inbox_reply:" + extKey,
			Origin:          "inbox_reply",
			AssistantText:   cleanReply,
			Status:          domain.TurnStatusSucceeded,
			CreatedAt:       now,
			CompletedAt:     &now,
		})
		if err != nil {
			return err
		}
		if err := tx.Routing().RecordChannelMessageRef(ctx, scope, domain.ChannelMessageRef{
			Channel:           "inbox_reply",
			ExternalMessageID: extKey,
			ThreadID:          th.ID,
			TurnID:            replyTurn.ID,
			CreatedAt:         now,
		}); err != nil {
			return err
		}

		traceID := obs.GetCorrelation(ctx).TraceID
		eventID := domain.NewID()
		payloadMap := map[string]any{
			"event_id":            eventID,
			"thread_id":           th.ID,
			"turn_id":             replyTurn.ID,
			"space_id":            space,
			"source_channel":      th.SourceChannel,
			"markdown":            cleanReply,
			"reply_to_message_id": strings.TrimSpace(origTurn.SourceMessageID),
			"occurred_at":         now,
		}
		payloadJSON, mErr := json.Marshal(payloadMap)
		if mErr != nil {
			return fmt.Errorf("inbox.send_reply.marshal: %w", mErr)
		}
		if err := tx.Events().AppendEvent(ctx, scope, domain.Event{
			ID:          eventID,
			SpaceID:     space,
			ActorUserID: scope.UserID,
			Identity:    domain.IdentityOwner,
			Source:      "inbox",
			Kind:        "inbox.reply_sent",
			ThreadID:    th.ID,
			MatterID:    item.Matter,
			Visibility:  domain.VisibilityPrivate,
			TraceID:     traceID,
			Summary:     truncateRunes(cleanReply, 120),
			PayloadJSON: payloadJSON,
			OccurredAt:  now,
		}); err != nil {
			return err
		}
		if err := tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
			ID:             domain.NewID(),
			Topic:          OutboxThreadUpdate,
			PayloadJSON:    payloadJSON,
			TraceID:        traceID,
			RunAt:          now,
			MaxAttempts:    5,
			IdempotencyKey: "thread_update:inbox_reply:" + extKey,
		}); err != nil {
			return err
		}
		if err := tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
			ID:             domain.NewID(),
			Topic:          OutboxInboxChanged,
			PayloadJSON:    []byte("{}"),
			TraceID:        traceID,
			RunAt:          now,
			MaxAttempts:    5,
			IdempotencyKey: "inbox:reply_sent:" + extKey,
		}); err != nil {
			return err
		}
		out = InboxSendReplyResult{
			TurnID:       replyTurn.ID,
			ThreadID:     th.ID,
			DeliveredVia: th.SourceChannel,
			Duplicate:    false,
		}
		return nil
	})
	return out, err
}
