package hub

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	"github.com/larksuite/oapi-sdk-go/v3/ws"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

func hearOK(ctx context.Context, h *Hub, bot *botConnection, cfg domain.FeishuConfig, event *larkim.P2MessageReactionCreatedV1) error {
	if event == nil || event.EventV2Base == nil || event.EventV2Base.Header == nil || event.EventV2Base.Header.AppID == "" || event.EventV2Base.Header.AppID != cfg.AppID || event.Event == nil {
		return nil
	}
	e := event.Event
	if e.UserId == nil || e.ReactionType == nil || feishu.DerefStrPtr(e.OperatorType) != "user" || feishu.DerefStrPtr(e.ReactionType.EmojiType) != "OK" {
		return nil
	}
	id, who, when := feishu.DerefStrPtr(e.MessageId), feishu.DerefStrPtr(e.UserId.OpenId), cmp.Or(feishu.DerefStrPtr(e.ActionTime), event.EventV2Base.Header.EventID)
	return takeOK(ctx, h, bot, cfg, id, who, when)
}

// The SDK returns the wrapper and its children in one response. Only direct
// children of this wrapper count. No placeholder or attachment key is text.
func forwardedWords(items []*larkim.Message, ev FeishuInboundEvent) (string, string) {
	root := false
	selected, skipped, cut := 0, 0, 0
	body := make([]rune, 0, 8000)
	for _, item := range items {
		if item == nil || item.Deleted != nil && *item.Deleted {
			continue
		}
		if feishu.DerefStrPtr(item.MessageId) == ev.MessageID {
			root = feishu.DerefStrPtr(item.ChatId) == ev.ChatID && feishu.DerefStrPtr(item.MsgType) == "merge_forward"
			continue
		}
		if feishu.DerefStrPtr(item.UpperMessageId) != ev.MessageID {
			continue
		}
		typ := feishu.DerefStrPtr(item.MsgType)
		if selected >= 50 || len(body) >= 8000 || typ != "text" && typ != "post" {
			skipped++
			continue
		}
		msg := feishu.ConvertSDKMessage(item)
		content := strings.TrimSpace(msg.Content)
		if content == "" || content == feishu.PlaceholderCardText {
			skipped++
			continue
		}
		sender := cmp.Or(strings.Join(strings.Fields(msg.Sender), " "), say.T("转发人未署名"))
		line := []rune(sender + "：" + content)
		if len(body) > 0 {
			body = append(body, '\n')
		}
		room := 8000 - len(body)
		if room == 0 {
			skipped++
			continue
		}
		if len(line) > room {
			cut = len(line) - room
			line = line[:room]
		}
		body = append(body, line...)
		selected++
	}
	if !root || selected == 0 {
		return "", ""
	}
	notice := say.T("你转发了聊天记录，已读取其中 %d 条。", selected)
	if cut > 0 {
		notice += say.T("最后一条有 %d 个字未显示。", cut)
	}
	if skipped > 0 {
		notice += say.T("另有 %d 条没有读取。", skipped)
	}
	return string(body), notice
}

// TestFeishuConnection validates tenant token exchange and bot/v3/info against Feishu/Lark OpenAPI.
func (h *Hub) TestFeishuConnection(ctx context.Context, req feishu.TestRequest) feishu.TestResult {
	saved := h.GetFeishuConfig(ctx)
	brand := feishu.NormalizeBrand(req.Brand)
	if strings.TrimSpace(req.Brand) == "" && saved.Brand != "" {
		brand = feishu.NormalizeBrand(saved.Brand)
	}
	appID := strings.TrimSpace(req.AppID)
	if appID == "" {
		appID = saved.AppID
	}
	appSecret := strings.TrimSpace(req.AppSecret)
	if appSecret == "" && h.vault != nil {
		if sec, _, err := h.vault.GetSecret(ctx, feishu.AppSecretVaultKey); err == nil {
			appSecret = strings.TrimSpace(sec)
		}
	}
	if appID == "" || appSecret == "" {
		return feishu.TestResult{
			OK:    false,
			Brand: brand,
			Error: say.T("缺少 App ID 或 App Secret"),
			Hint:  say.T("请先完成一键扫码创建，或在手动模式填写 App ID 和 App Secret。"),
		}
	}

	h.feishuMgr.mu.Lock()
	openBase := h.feishuMgr.openBaseURL
	httpClient := h.feishuMgr.regHTTPClient
	h.feishuMgr.mu.Unlock()
	if openBase == "" {
		openBase = feishu.OpenBaseURL(brand)
	}
	openBase = strings.TrimRight(openBase, "/")
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}

	tokBody, _ := json.Marshal(map[string]string{
		"app_id":     appID,
		"app_secret": appSecret,
	})
	tokReq, err := http.NewRequestWithContext(ctx, http.MethodPost, openBase+"/open-apis/auth/v3/tenant_access_token/internal", bytes.NewReader(tokBody))
	if err != nil {
		return feishu.TestResult{OK: false, Brand: brand, Error: err.Error()}
	}
	tokReq.Header.Set("Content-Type", "application/json")
	tokResp, err := httpClient.Do(tokReq)
	if err != nil {
		return feishu.TestResult{OK: false, Brand: brand, Error: err.Error(), Hint: say.T("请检查本机能否访问飞书/Lark 开放平台域名。")}
	}
	defer func() { _ = tokResp.Body.Close() }()
	tokRaw, _ := io.ReadAll(io.LimitReader(tokResp.Body, 256*1024))
	var tokOut struct {
		Code              int    `json:"code"`
		Msg               string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
	}
	if err := json.Unmarshal(tokRaw, &tokOut); err != nil {
		return feishu.TestResult{OK: false, Brand: brand, Error: say.T("无效响应: %v", err)}
	}
	if tokOut.Code != 0 || tokOut.TenantAccessToken == "" {
		return feishu.TestResult{
			OK:    false,
			Brand: brand,
			Code:  tokOut.Code,
			Error: tokOut.Msg,
			Hint:  feishu.MapErrorHint(tokOut.Code, tokOut.Msg),
		}
	}

	botReq, err := http.NewRequestWithContext(ctx, http.MethodGet, openBase+"/open-apis/bot/v3/info", nil)
	if err != nil {
		return feishu.TestResult{OK: false, Brand: brand, Error: err.Error()}
	}
	botReq.Header.Set("Authorization", "Bearer "+tokOut.TenantAccessToken)
	botResp, err := httpClient.Do(botReq)
	if err != nil {
		return feishu.TestResult{OK: false, Brand: brand, Error: err.Error(), Hint: say.T("获取机器人信息失败，请检查网络连通性。")}
	}
	defer func() { _ = botResp.Body.Close() }()
	botRaw, _ := io.ReadAll(io.LimitReader(botResp.Body, 256*1024))
	var botOut struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Bot  *struct {
			AppName string `json:"app_name"`
			OpenID  string `json:"open_id"`
		} `json:"bot"`
	}
	if err := json.Unmarshal(botRaw, &botOut); err != nil {
		return feishu.TestResult{OK: false, Brand: brand, Error: say.T("无效机器人响应: %v", err)}
	}
	if botOut.Code != 0 || botOut.Bot == nil {
		return feishu.TestResult{
			OK:    false,
			Brand: brand,
			Code:  botOut.Code,
			Error: botOut.Msg,
			Hint:  feishu.MapErrorHint(botOut.Code, botOut.Msg),
		}
	}

	if saved.AppID == appID && botOut.Bot.OpenID != "" && saved.BotOpenID != botOut.Bot.OpenID {
		saved.BotOpenID = botOut.Bot.OpenID
		_, _ = h.SaveFeishuConfigWithSecret(ctx, saved, "", false)
	}

	return feishu.TestResult{
		OK:        true,
		Brand:     brand,
		BotName:   botOut.Bot.AppName,
		BotOpenID: botOut.Bot.OpenID,
	}
}

// SendFeishuTestMessage sends a Schema 2.0 connectivity test card DM to the configured OwnerOpenID.
func (h *Hub) SendFeishuTestMessage(ctx context.Context) error {
	cfg := h.GetFeishuConfig(ctx)
	if cfg.OwnerOpenID == "" {
		return say.Errorf("尚未绑定 Owner OpenID，请先配置或通过一键扫码创建")
	}
	if cfg.AppID == "" || h.vault == nil {
		return say.Errorf("尚未配置飞书 App ID / App Secret")
	}
	secret, _, err := h.vault.GetSecret(ctx, feishu.AppSecretVaultKey)
	if err != nil || strings.TrimSpace(secret) == "" {
		return say.Errorf("未在 vault 中找到飞书 App Secret")
	}
	h.feishuMgr.mu.Lock()
	openBase := h.feishuMgr.openBaseURL
	activeCli := h.feishuMgr.activeClient
	h.feishuMgr.mu.Unlock()

	cli := activeCli
	if cli == nil {
		cli = feishu.NewOpenLarkClientWithBaseURL(cfg.Brand, cfg.AppID, secret, openBase)
	}
	botName := cfg.DisplayName
	if botName == "" {
		botName = "Alex"
	}
	card := feishu.BuildTestCard(botName, webBase(h), cfg.Brand)
	_, err = cli.SendInteractiveCard(ctx, feishu.ReplyTarget{ChatID: "open_id:" + cfg.OwnerOpenID, ChatType: "p2p"}, card, "test-card-"+domain.NewID("fsh"))
	return err
}

func stopFromCard(ctx context.Context, h *Hub, tid domain.ThreadID) *callback.CardActionTriggerResponse {
	note, err := h.InterruptThread(ctx, tid, "feishu card interrupt")
	toast := &callback.Toast{Type: "info", Content: note}
	if err != nil {
		toast = &callback.Toast{Type: "error", Content: err.Error()}
	}
	return &callback.CardActionTriggerResponse{Toast: toast}
}

func (h *Hub) handleFeishuCardActionWithBudget(ctx context.Context, bot *botConnection, event *callback.CardActionTriggerEvent, syncBudget time.Duration) (*callback.CardActionTriggerResponse, error) {
	if syncBudget <= 0 {
		syncBudget = feishu.DefaultCardActionSyncBudget
	}
	if event == nil || event.Event == nil || event.Event.Action == nil {
		return &callback.CardActionTriggerResponse{}, nil
	}
	cfg, err := readFeishuConfig(ctx, h)
	if err != nil {
		return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "error", Content: say.T("没读到设置，这次没有处理，请再点一次")}}, nil
	}
	operatorOpenID := ""
	if event.Event.Operator != nil {
		operatorOpenID = strings.TrimSpace(event.Event.Operator.OpenID)
	}
	known := cfg // Feishu gives him another number for each bot
	if bot != nil {
		known = bot.cfg
	}
	if !feishu.FromOwner(known, operatorOpenID) {
		why := say.T("仅应用所有者可执行此操作")
		if known.OwnerOpenID == "" {
			why = say.T("还没填本人的飞书账号，请到网页「渠道」页填写")
		}
		return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "error", Content: why}}, nil
	}

	val := event.Event.Action.Value
	action, _ := val["action"].(string)
	action = strings.TrimSpace(action)
	if tid, _ := val["thread_id"].(string); tid != "" && !h.botOwnsThread(ctx, bot, domain.ThreadID(tid)) {
		return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "error", Content: say.T("会话不属于此应用")}}, nil
	}
	if aid, _ := val["approval_id"].(string); aid != "" {
		if apr, err := h.lookupApproval(ctx, domain.ApprovalID(aid)); err == nil && !h.botOwnsThread(ctx, bot, apr.ThreadID) {
			return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "error", Content: say.T("审批不属于此应用")}}, nil
		}
	}
	asyncBase := context.WithoutCancel(ctx)

	switch action {
	case "interrupt":
		tidStr, _ := val["thread_id"].(string)
		tid := domain.ThreadID(strings.TrimSpace(tidStr))
		if tid == "" {
			return &callback.CardActionTriggerResponse{
				Toast: &callback.Toast{Type: "warning", Content: say.T("缺少会话标识")},
			}, nil
		}
		return stopRecalled(ctx, h, OutboxPayload{BotScope: bot.scopeID(), OwnerScope: feishuOwnerBinding(cfg), ChatType: "p2p"}, event, tid), nil

	case "route":
		return routeFromCard(ctx, h, event, cfg, syncBudget), nil

	case phaseChoice:
		return pickFromCard(ctx, h, bot, event, cfg, syncBudget), nil

	case feishu.CallOffLimit:
		return noNeedFromCard(ctx, h, OutboxPayload{BotScope: bot.scopeID(), OwnerScope: feishuOwnerBinding(cfg), ChatType: "p2p"}, event), nil

	case "send":
		return sendFromCard(ctx, h, val, syncBudget), nil

	case waitingNow, waitingApart:
		return tapWaiting(ctx, h, bot, event.Event, cfg, syncBudget), nil

	case "retry":
		tidStr, _ := val["thread_id"].(string)
		tid := domain.ThreadID(strings.TrimSpace(tidStr))
		if tid == "" {
			return &callback.CardActionTriggerResponse{
				Toast: &callback.Toast{Type: "warning", Content: say.T("缺少会话标识")},
			}, nil
		}
		errCh := make(chan error, 1)
		waits := ""
		go func() {
			bgCtx, bgCancel := context.WithTimeout(asyncBase, feishu.CardActionAsyncTimeout)
			defer bgCancel()
			var err error
			waits, err = sayAgain(bgCtx, h, event.Event, cfg, tid)
			errCh <- err
		}()
		syncTimer := time.NewTimer(syncBudget)
		defer syncTimer.Stop()
		select {
		case err := <-errCh:
			if err != nil {
				return &callback.CardActionTriggerResponse{
					Toast: &callback.Toast{Type: "error", Content: say.T("重试失败：%s", err.Error())},
				}, nil
			}
			if waits != "" {
				return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "info", Content: waits}}, nil
			}
			return &callback.CardActionTriggerResponse{
				Toast: &callback.Toast{Type: "success", Content: say.T("已重新派发任务")},
			}, nil
		case <-syncTimer.C:
			return &callback.CardActionTriggerResponse{
				Toast: &callback.Toast{Type: "info", Content: say.T("正在处理中，完成后将自动更新卡片…")},
			}, nil
		}

	case "approval_resolve":
		aidStr, _ := val["approval_id"].(string)
		decision, _ := val["decision"].(string)
		aid := domain.ApprovalID(strings.TrimSpace(aidStr))
		if aid == "" || (decision != "approve" && decision != "deny") {
			return &callback.CardActionTriggerResponse{
				Toast: &callback.Toast{Type: "warning", Content: say.T("无效的审批指令")},
			}, nil
		}
		approved := decision == "approve"

		type aprResult struct {
			card            map[string]any
			alreadyResolved bool
			unseen          bool
			void            error
			saved           string
			err             error
		}
		resCh := make(chan aprResult, 1)
		go func() {
			bgCtx, bgCancel := context.WithTimeout(asyncBase, feishu.CardActionAsyncTimeout)
			defer bgCancel()
			apr, err := h.lookupApproval(bgCtx, aid)
			if err != nil {
				resCh <- aprResult{err: err}
				return
			}
			if apr.Status != domain.ApprovalPending {
				alreadyApproved := apr.Status == domain.ApprovalApproved
				resolvedCard := h.buildResolvedApprovalCardForID(bgCtx, apr, alreadyApproved, "feishu", apr.Resolver, "")
				out := aprResult{card: resolvedCard, alreadyResolved: true}
				if apr.Status == domain.ApprovalExpired {
					out.void = whyVoid(apr)
				}
				resCh <- out
				return
			}
			if approved && h.feishuLive != nil {
				if card := h.feishuLive.notAllShown(bgCtx, apr); card != nil {
					resCh <- aprResult{card: card, unseen: true}
					return
				}
			}
			saved, err := h.resolveApprovalWithSource(bgCtx, aid, approved, operatorOpenID, "feishu", "", true)
			if err != nil {
				resCh <- aprResult{err: err}
				return
			}
			resolvedCard := h.buildResolvedApprovalCardForID(bgCtx, apr, approved, "feishu", operatorOpenID, saved)
			resCh <- aprResult{card: resolvedCard, saved: saved}
		}()

		syncTimer := time.NewTimer(syncBudget)
		defer syncTimer.Stop()
		select {
		case out := <-resCh:
			if errors.Is(out.err, store.ErrApprovalStopped) || errors.Is(out.err, store.ErrApprovalExpired) {
				return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "info", Content: out.err.Error()}}, nil
			}
			if out.err != nil {
				return &callback.CardActionTriggerResponse{
					Toast: &callback.Toast{Type: "error", Content: say.T("审批处理失败：%s", out.err.Error())},
				}, nil
			}
			toastType := "success"
			msg := say.T("已批准该操作")
			if out.alreadyResolved {
				toastType = "info"
				msg = say.T("该审批已处理")
				if out.void != nil {
					msg = out.void.Error()
				}
			} else if out.unseen {
				toastType, msg = "warning", say.T("这张卡片没显示全，不能在这里批准。请在网页上看全文，或者直接拒绝。")
			} else if !approved {
				msg = say.T("已拒绝该操作")
			}
			msg = cmp.Or(out.saved, msg)
			resp := &callback.CardActionTriggerResponse{
				Toast: &callback.Toast{Type: toastType, Content: msg},
			}
			if out.card != nil {
				resp.Card = &callback.Card{Type: "raw", Data: out.card}
			}
			return resp, nil
		case <-syncTimer.C:
			// Async completion: patch card once background resolve finishes without cancelling it.
			go func() {
				out := <-resCh
				if out.err == nil && out.card != nil && h.feishuLive != nil {
					pCtx, pCancel := context.WithTimeout(asyncBase, 10*time.Second)
					defer pCancel()
					h.feishuLive.patchApprovalCardIfKnown(pCtx, aid, out.card, !out.unseen)
				}
			}()
			return &callback.CardActionTriggerResponse{
				Toast: &callback.Toast{Type: "info", Content: say.T("正在处理中，完成后将自动更新卡片…")},
			}, nil
		}

	default:
		return &callback.CardActionTriggerResponse{}, nil
	}
}

func (h *Hub) lookupApproval(ctx context.Context, id domain.ApprovalID) (domain.Approval, error) {
	aprs, err := h.store.ListApprovals(ctx, "")
	if err != nil {
		return domain.Approval{}, err
	}
	for _, a := range aprs {
		if a.ID == id {
			return a, nil
		}
	}
	return domain.Approval{}, fmt.Errorf("approval %q not found", id)
}

func (h *Hub) buildResolvedApprovalCardForID(ctx context.Context, apr domain.Approval, approved bool, via, resolver, note string) map[string]any {
	thTitle := ""
	if th, err := h.store.GetThread(ctx, apr.ThreadID); err == nil {
		thTitle = feishu.CleanThreadTitle(th.Title)
	}
	restricted := true
	if h.feishuLive != nil {
		restricted = h.feishuLive.approvalTargetRestricted(apr.ID)
	}
	pubURL := webBase(h)
	webURL := ""
	if !restricted && pubURL != "" {
		webURL = strings.TrimRight(pubURL, "/") + "/c/" + string(apr.ThreadID)
	}
	cfg := h.GetFeishuConfig(ctx)
	return feishu.BuildResolvedApprovalCard(feishu.ApprovalResolution{
		Approval:    apr,
		NodeName:    nodeLabel(ctx, h, apr.NodeID),
		ThreadTitle: thTitle,
		Approved:    approved,
		ResolvedVia: via,
		Resolver:    resolver,
		Note:        note,
		ResolvedAt:  h.now(),
		WebURL:      webURL,
		Restricted:  restricted,
	}, feishu.CardLinkOptions{
		WebBaseURL:   pubURL,
		Brand:        cfg.Brand,
		LinkOpenMode: feishu.LinkOpenSidebarSemi,
	})
}

func (h *Hub) buildOpenLarkEventDispatcher(cfg domain.FeishuConfig, botOpenID string) *dispatcher.EventDispatcher {
	return h.botDispatcher(cfg, botOpenID, nil)
}
func (h *Hub) botDispatcher(cfg domain.FeishuConfig, botOpenID string, bot *botConnection) *dispatcher.EventDispatcher {
	var hear func(evCtx context.Context, tenant, senderType, senderOpenID string, msg *larkim.EventMessage) error
	hear = func(evCtx context.Context, tenant, senderType, senderOpenID string, msg *larkim.EventMessage) error {
		if strings.EqualFold(senderType, "app") {
			return nil
		}
		chatType := strings.ToLower(feishu.DerefStrPtr(msg.ChatType))
		botID := botOpenID
		if botID == "" && chatType != "p2p" && len(msg.Mentions) > 0 {
			// Feishu could not be asked when the connection opened.
			if client, ok := h.botClient(evCtx, bot.scopeID()).(feishu.RichClient); ok {
				botID = ownNumber(evCtx, h, bot, "", client.GetBotOpenID)
			}
		}
		isMention := feishu.MentionsBot(msg.Mentions, botID)
		if chatType != "p2p" && !isMention {
			client, ok := h.botClient(evCtx, bot.scopeID()).(*feishu.OpenLarkClient)
			said, topic := feishu.SentAt(msg.CreateTime), ""
			if !ok || botID == "" || said.IsZero() || !answersIn(evCtx, h, bot, feishu.DerefStrPtr(msg.ChatId)) {
				return nil
			}
			if feishu.DerefStrPtr(msg.RootId) != "" { // the list of a group leaves these out
				topic = feishu.DerefStrPtr(msg.ThreadId)
			}
			waitForMention(evCtx, h, bot, cmp.Or(topic, feishu.DerefStrPtr(msg.ChatId)), feishu.DerefStrPtr(msg.MessageId), said, func(ctx context.Context, since time.Time) (map[string]func() error, error) {
				list, err := client.MentionedSince(ctx, feishu.DerefStrPtr(msg.ChatId), topic, botID, since)
				found := map[string]func() error{}
				for _, m := range list {
					found[feishu.DerefStrPtr(m.MessageId)] = func() error {
						return hear(ctx, tenant, feishu.DerefStrPtr(m.Sender.SenderType), strings.TrimSpace(feishu.DerefStrPtr(m.Sender.Id)), feishu.AsHeard(m, chatType))
					}
				}
				return found, err
			})
			if on, err := answersUnasked(evCtx, h, bot.scopeID(), feishu.DerefStrPtr(msg.ChatId)); err != nil || !on {
				return err
			}
		}
		owned := cfg
		if bot == nil {
			// The owner may be filled in while this connection stays open.
			now, err := readFeishuConfig(evCtx, h)
			if err != nil {
				return err
			}
			owned.OwnerOpenID = now.OwnerOpenID
		}
		msgType := feishu.DerefStrPtr(msg.MessageType)
		names := map[string]string{}
		for _, m := range msg.Mentions {
			key, name := feishu.DerefStrPtr(m.Key), feishu.DerefStrPtr(m.Name)
			if self := m.Id != nil && strings.TrimSpace(feishu.DerefStrPtr(m.Id.OpenId)) == botID; self && chatType != "p2p" {
				names[key] = ""
			} else if botID != "" && !self && name != "" {
				names[key] = name
			}
		}
		text := feishu.WithNames(feishu.ExtractContentText(msgType, feishu.DerefStrPtr(msg.Content)), names)
		// An error here makes Feishu deliver the message again.
		_, _, err := hearFeishu(evCtx, h, FeishuInboundEvent{tenant: tenant, bot: bot, resources: feishu.MessageResources(feishu.DerefStrPtr(msg.MessageId), msgType, feishu.DerefStrPtr(msg.Content)),
			ownerBinding: feishuOwnerBinding(owned),
			sentAt:       feishu.SentAt(msg.CreateTime),
			MessageID:    feishu.DerefStrPtr(msg.MessageId),
			ChatID:       feishu.DerefStrPtr(msg.ChatId),
			ParentID:     cmp.Or(feishu.DerefStrPtr(msg.ParentId), feishu.DerefStrPtr(msg.RootId)),
			RootID:       feishu.DerefStrPtr(msg.RootId),
			ChatType:     chatType,
			ThreadID:     feishu.DerefStrPtr(msg.ThreadId),
			SenderID:     senderOpenID,
			MsgType:      msgType,
			Text:         text,
			IsMention:    isMention,
		})
		return err
	}
	return dispatcher.NewEventDispatcher("", "").
		OnP2MessageReceiveV1(func(evCtx context.Context, event *larkim.P2MessageReceiveV1) error {
			if event == nil || event.Event == nil || event.Event.Message == nil {
				return nil
			}
			if event.EventV2Base != nil && event.EventV2Base.Header != nil && event.EventV2Base.Header.AppID != "" && event.EventV2Base.Header.AppID != cfg.AppID {
				return nil
			}
			senderType := ""
			senderOpenID := ""
			if event.Event.Sender != nil {
				senderType = feishu.DerefStrPtr(event.Event.Sender.SenderType)
				if event.Event.Sender.SenderId != nil {
					senderOpenID = strings.TrimSpace(feishu.DerefStrPtr(event.Event.Sender.SenderId.OpenId))
				}
			}
			tenant := ""
			if event.EventV2Base != nil && event.EventV2Base.Header != nil {
				tenant = event.EventV2Base.Header.TenantKey
			}
			return hear(evCtx, tenant, senderType, senderOpenID, event.Event.Message)
		}).
		OnP2MessageRecalledV1(func(evCtx context.Context, event *larkim.P2MessageRecalledV1) error {
			if event == nil || event.Event == nil {
				return nil
			}
			if msgID := feishu.DerefStrPtr(event.Event.MessageId); msgID != "" {
				_, _ = h.HandleFeishuRecall(evCtx, bot.key(msgID))
			}
			return nil
		}).
		OnP2MessageReactionCreatedV1(func(ctx context.Context, event *larkim.P2MessageReactionCreatedV1) error {
			return hearOK(ctx, h, bot, cfg, event)
		}).
		OnP2MessageReactionDeletedV1(func(_ context.Context, _ *larkim.P2MessageReactionDeletedV1) error {
			return nil
		}).
		OnP2ChatMemberBotAddedV1(func(evCtx context.Context, event *larkim.P2ChatMemberBotAddedV1) error {
			if event == nil || event.Event == nil {
				return nil
			}
			by := ""
			if who := event.Event.OperatorId; who != nil {
				by = feishu.DerefStrPtr(who.OpenId)
			}
			return joinGroup(evCtx, h, bot, feishu.DerefStrPtr(event.Event.ChatId), feishu.DerefStrPtr(event.Event.Name), by)
		}).
		OnP2ChatMemberBotDeletedV1(func(evCtx context.Context, event *larkim.P2ChatMemberBotDeletedV1) error {
			if event == nil || event.Event == nil {
				return nil
			}
			return leaveGroup(evCtx, h, bot.scopeID(), feishu.DerefStrPtr(event.Event.ChatId))
		}).
		OnP2ChatDisbandedV1(func(evCtx context.Context, event *larkim.P2ChatDisbandedV1) error {
			if event == nil || event.Event == nil {
				return nil
			}
			return leaveGroup(evCtx, h, bot.scopeID(), feishu.DerefStrPtr(event.Event.ChatId))
		}).
		OnP2CardActionTrigger(func(evCtx context.Context, event *callback.CardActionTriggerEvent) (*callback.CardActionTriggerResponse, error) {
			if bot != nil && !h.checkBot(bot.scope, bot) {
				return &callback.CardActionTriggerResponse{}, nil
			}
			return h.handleFeishuCardActionWithBudget(evCtx, bot, event, feishu.DefaultCardActionSyncBudget)
		})
}

func (h *Hub) runBotWS(ctx context.Context, cfg domain.FeishuConfig, appSecret string, activeCli *feishu.OpenLarkClient, bot *botConnection) {
	botOpenID := ownNumber(ctx, h, bot, strings.TrimSpace(cfg.BotOpenID), activeCli.GetBotOpenID)

	opts := []ws.ClientOption{
		ws.WithEventHandler(h.botDispatcher(cfg, botOpenID, bot)),
		ws.WithDomain(activeCli.BaseURL),
		ws.WithLogLevel(larkcore.LogLevelWarn),
	}
	if bot != nil {
		opts = append(opts, bot.watch(h)...)
	} else {
		mark := func(up bool) {
			if up {
				h.ensureOutboxWorker().Hurry()
			}
			h.feishuMgr.mu.Lock()
			defer h.feishuMgr.mu.Unlock()
			if h.feishuMgr.activeClient == activeCli {
				h.feishuMgr.healthConnected = up
			}
		}
		opts = append(opts, ws.WithOnReady(func() { mark(true) }), ws.WithOnReconnected(func() { mark(true) }), ws.WithOnReconnecting(func() { mark(false) }))
	}
	wsClient := ws.NewClient(strings.TrimSpace(cfg.AppID), strings.TrimSpace(appSecret), opts...)
	if bot == nil {
		go noteLacks(ctx, h, activeCli, cfg.AppID)
	}
	if err := wsClient.Start(ctx); err != nil && ctx.Err() == nil {
		if bot != nil {
			bot.now(h, feishu.BotFailed, feishu.WhyNotConnected(err))
			return
		}
		h.recordFeishuConsumeError(true, err)
		h.bus.Publish("feishu.status", h.FeishuStatus(ctx))
	}
}

// noteLacks keeps for the page what the main bot lacks, as far as Feishu says.
func noteLacks(ctx context.Context, h *Hub, c *feishu.OpenLarkClient, app string) []string {
	lacks, err := c.Lacks(ctx, app)
	if err != nil && ctx.Err() == nil {
		feishu.Log("没查到主机器人缺不缺权限: %v", err)
	}
	h.feishuMgr.mu.Lock()
	if h.feishuMgr.activeClient == c {
		h.feishuMgr.healthChecked = err == nil && lacks != nil
		h.feishuMgr.lacks = lacks
	}
	h.feishuMgr.mu.Unlock()
	h.bus.Publish("feishu.status", h.FeishuStatus(ctx))
	return lacks
}
