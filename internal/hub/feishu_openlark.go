package hub

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkapplication "github.com/larksuite/oapi-sdk-go/v3/service/application/v6"
	larkcardkit "github.com/larksuite/oapi-sdk-go/v3/service/cardkit/v1"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	"github.com/larksuite/oapi-sdk-go/v3/ws"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

// FeishuReplyTarget specifies where a Feishu card or message chain should be delivered.
type FeishuReplyTarget struct {
	ChatID          string
	OriginMessageID string
	ChainAnchorID   string
	ChatType        string // "p2p" | "group" | "topic"
	ThreadID        string // Alex internal thread ID (for WebURL)
	FeishuThreadID  string // Feishu IM thread ID (for reply_in_thread)
	Visibility      string
	WebBaseURL      string
	LinkOpenMode    string
	Restricted      bool
}

// FeishuTurnCardSession abstracts an active streaming turn card (CardKit v1 or IM Patch fallback).
type FeishuTurnCardSession interface {
	MessageID() string
	CardID() string
	Update(ctx context.Context, snap FeishuTurnCardSnapshot, opts FeishuTurnCardOptions) error
}

// FeishuRichClient extends FeishuClient with Schema 2.0 cards, CardKit streaming, and emoji reactions.
type FeishuRichClient interface {
	FeishuClient
	Brand() string
	EnsureLoadingImageKey(ctx context.Context) string
	UploadPicture(ctx context.Context, picture io.Reader) (key string, err error)
	SendFile(ctx context.Context, target FeishuReplyTarget, name string, data io.Reader, idemKey string) error
	OpenTurnCard(ctx context.Context, target FeishuReplyTarget, snap FeishuTurnCardSnapshot, opts FeishuTurnCardOptions) (FeishuTurnCardSession, error)
	ReopenTurnCard(target FeishuReplyTarget, cardID, messageID string, age time.Duration) FeishuTurnCardSession
	SendReplyCards(ctx context.Context, target FeishuReplyTarget, cards []map[string]any, idemKey string) (lastMsgID string, err error)
	SendInteractiveCard(ctx context.Context, target FeishuReplyTarget, card map[string]any, idemKey string) (msgID string, err error)
	PatchCard(ctx context.Context, target FeishuReplyTarget, messageID string, card map[string]any) error
	AddStatusReaction(ctx context.Context, messageID string, state FeishuReactionState) (reactionID string, err error)
	RemoveReaction(ctx context.Context, messageID, reactionID string) error
	ReplyRichText(ctx context.Context, chatID, replyToMsgID, chatType, text, idemKey string) error
	GetBotOpenID(ctx context.Context) (string, error)
}

func feishuOpenBaseURL(brand string) string {
	if normalizeFeishuBrand(brand) == "lark" {
		return lark.LarkBaseUrl
	}
	return lark.FeishuBaseUrl
}

func derefStrPtr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

type feishuAPIError struct {
	Op         string
	StatusCode int
	Code       int
	Msg        string
	RetryAfter time.Duration
}

func (e *feishuAPIError) Error() string {
	if e.Op != "" {
		return fmt.Sprintf("feishu %s (http=%d code=%d): %s", e.Op, e.StatusCode, e.Code, e.Msg)
	}
	return fmt.Sprintf("feishu api (http=%d code=%d): %s", e.StatusCode, e.Code, e.Msg)
}

func newFeishuAPIError(op string, apiResp *larkcore.ApiResp, code int, msg string) error {
	status := 0
	var retryAfter time.Duration
	if apiResp != nil {
		status = apiResp.StatusCode
		retryAfter = parseFeishuRetryAfter(apiResp.Header.Get("Retry-After"))
	}
	return &feishuAPIError{
		Op:         op,
		StatusCode: status,
		Code:       code,
		Msg:        msg,
		RetryAfter: retryAfter,
	}
}

func parseFeishuRetryAfter(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(raw); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

func isFeishuRetryableError(err error) bool {
	var apiErr *feishuAPIError
	if errors.As(err, &apiErr) {
		if apiErr.StatusCode == http.StatusTooManyRequests {
			return true
		}
		if apiErr.Code == 99991400 || apiErr.Code == 230020 {
			return true
		}
	}
	return false
}

func isFeishuPermDeniedCode(code int) bool {
	switch code {
	case 230002, 230006, 230027, 230035, 230050:
		return true
	default:
		return false
	}
}

func isFeishuPermDeniedError(err error) bool {
	var apiErr *feishuAPIError
	if errors.As(err, &apiErr) {
		return isFeishuPermDeniedCode(apiErr.Code)
	}
	return false
}

// notInThatGroup is what Feishu says to a bot that was taken out of a group.
func notInThatGroup(err error) bool {
	var apiErr *feishuAPIError
	return errors.As(err, &apiErr) && apiErr.Code == 230002
}

func withFeishuRetry[T any](ctx context.Context, fn func() (T, error)) (T, error) {
	var zero T
	const maxAttempts = 3
	backoff := 150 * time.Millisecond
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		val, err := fn()
		if err == nil {
			return val, nil
		}
		if attempt == maxAttempts || !isFeishuRetryableError(err) || ctx.Err() != nil {
			return zero, err
		}
		wait := backoff
		var apiErr *feishuAPIError
		if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
			wait = apiErr.RetryAfter
		}
		if wait < 50*time.Millisecond {
			wait = 50 * time.Millisecond
		}
		if wait > 5*time.Second {
			wait = 5 * time.Second
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return zero, ctx.Err()
		case <-timer.C:
		}
		backoff *= 2
	}
	return zero, errors.New("feishu retry exhausted")
}

func normalizeFeishuUUID(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	if len(key) <= 40 {
		return key
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:16])
}

// OpenLarkFeishuClient implements FeishuRichClient using the official OpenLark SDK v3.
type OpenLarkFeishuClient struct {
	brand   string
	baseURL string
	client  *lark.Client
	files   *lark.Client // has time for what is larger
	httpCli *http.Client

	mu              sync.Mutex
	loadingImgKey   string
	loadingImgTried bool
	webBaseURL      string
	botOpenID       string
	cachedToken     string
	cachedTokenExp  time.Time
	appID           string
	appSecret       string
}

// NewOpenLarkFeishuClient constructs an OpenLark REST client without any lark-cli dependency.
func NewOpenLarkFeishuClient(brand, appID, appSecret string) *OpenLarkFeishuClient {
	return NewOpenLarkFeishuClientWithBaseURL(brand, appID, appSecret, "")
}

// NewOpenLarkFeishuClientWithBaseURL constructs an OpenLark client targeting an explicit OpenAPI base URL (e.g. httptest).
func NewOpenLarkFeishuClientWithBaseURL(brand, appID, appSecret, openBaseURL string) *OpenLarkFeishuClient {
	b := normalizeFeishuBrand(brand)
	baseURL := strings.TrimRight(strings.TrimSpace(openBaseURL), "/")
	if baseURL == "" {
		baseURL = feishuOpenBaseURL(b)
	}
	aid := strings.TrimSpace(appID)
	sec := strings.TrimSpace(appSecret)
	httpCli := &http.Client{Timeout: 15 * time.Second}
	cli := func(by *http.Client) *lark.Client {
		return lark.NewClient(aid, sec, lark.WithOpenBaseUrl(baseURL), lark.WithHttpClient(by), lark.WithLogLevel(larkcore.LogLevelWarn))
	}
	return &OpenLarkFeishuClient{
		brand:     b,
		baseURL:   baseURL,
		client:    cli(httpCli),
		files:     cli(&http.Client{Timeout: sendWait}),
		httpCli:   httpCli,
		appID:     aid,
		appSecret: sec,
	}
}

func (c *OpenLarkFeishuClient) Brand() string {
	return c.brand
}

func (c *OpenLarkFeishuClient) SetWebBaseURL(u string) {
	c.mu.Lock()
	c.webBaseURL = strings.TrimRight(strings.TrimSpace(u), "/")
	c.mu.Unlock()
}

func (c *OpenLarkFeishuClient) getWebBaseURL() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.webBaseURL
}

func (c *OpenLarkFeishuClient) SetBotOpenID(openID string) {
	c.mu.Lock()
	c.botOpenID = strings.TrimSpace(openID)
	c.mu.Unlock()
}

func (c *OpenLarkFeishuClient) getTenantToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	if c.cachedToken != "" && time.Now().Before(c.cachedTokenExp) {
		tok := c.cachedToken
		c.mu.Unlock()
		return tok, nil
	}
	c.mu.Unlock()

	body, _ := json.Marshal(map[string]string{
		"app_id":     c.appID,
		"app_secret": c.appSecret,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/open-apis/auth/v3/tenant_access_token/internal", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpCli.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return "", err
	}
	var out struct {
		Code              int    `json:"code"`
		Msg               string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
		Expire            int    `json:"expire"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	if resp.StatusCode >= 300 || out.Code != 0 || out.TenantAccessToken == "" {
		return "", &feishuAPIError{Op: "tenant_token", StatusCode: resp.StatusCode, Code: out.Code, Msg: out.Msg}
	}
	ttl := time.Duration(out.Expire)*time.Second - 60*time.Second
	if ttl < time.Minute {
		ttl = time.Minute
	}
	c.mu.Lock()
	c.cachedToken = out.TenantAccessToken
	c.cachedTokenExp = time.Now().Add(ttl)
	c.mu.Unlock()
	return out.TenantAccessToken, nil
}

// GetBotOpenID resolves and caches the bot's open_id from /open-apis/bot/v3/info.
func (c *OpenLarkFeishuClient) GetBotOpenID(ctx context.Context) (string, error) {
	c.mu.Lock()
	if c.botOpenID != "" {
		id := c.botOpenID
		c.mu.Unlock()
		return id, nil
	}
	c.mu.Unlock()

	tok, err := c.getTenantToken(ctx)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/open-apis/bot/v3/info", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := c.httpCli.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return "", err
	}
	var out struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Bot  *struct {
			OpenID string `json:"open_id"`
		} `json:"bot"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	if resp.StatusCode >= 300 || out.Code != 0 || out.Bot == nil {
		return "", &feishuAPIError{Op: "bot_info", StatusCode: resp.StatusCode, Code: out.Code, Msg: out.Msg}
	}
	id := strings.TrimSpace(out.Bot.OpenID)
	if id != "" {
		c.SetBotOpenID(id)
	}
	return id, nil
}

func convertSDKMessage(m *larkim.Message) FeishuMessage {
	if m == nil {
		return FeishuMessage{}
	}
	msgType := derefStrPtr(m.MsgType)
	content := ""
	if m.Body != nil {
		names := map[string]string{}
		for _, one := range m.Mentions {
			names[derefStrPtr(one.Key)] = derefStrPtr(one.Name)
		}
		content = feishuWords(msgType, derefStrPtr(m.Body.Content), names)
	}
	senderID, sender := "", ""
	if m.Sender != nil {
		senderID, sender = derefStrPtr(m.Sender.Id), derefStrPtr(m.Sender.SenderName)
	}
	return FeishuMessage{
		MessageID: derefStrPtr(m.MessageId),
		ChatID:    derefStrPtr(m.ChatId),
		ParentID:  derefStrPtr(m.ParentId),
		RootID:    derefStrPtr(m.RootId),
		ThreadID:  derefStrPtr(m.ThreadId),
		SenderID:  senderID,
		Sender:    sender,
		MsgType:   msgType,
		Content:   content,
		CreatedAt: derefStrPtr(m.CreateTime),
	}
}

func (c *OpenLarkFeishuClient) GetMessage(ctx context.Context, msgID string) (FeishuMessage, error) {
	items, err := c.messageItems(ctx, msgID)
	if err != nil {
		return FeishuMessage{}, err
	}
	return convertSDKMessage(items[0]), nil
}

func hearOK(ctx context.Context, h *Hub, bot *botConnection, cfg domain.FeishuConfig, event *larkim.P2MessageReactionCreatedV1) error {
	if event == nil || event.EventV2Base == nil || event.EventV2Base.Header == nil || event.EventV2Base.Header.AppID == "" || event.EventV2Base.Header.AppID != cfg.AppID || event.Event == nil {
		return nil
	}
	e := event.Event
	if e.UserId == nil || e.ReactionType == nil || derefStrPtr(e.OperatorType) != "user" || derefStrPtr(e.ReactionType.EmojiType) != "OK" {
		return nil
	}
	id, who, when := derefStrPtr(e.MessageId), derefStrPtr(e.UserId.OpenId), cmp.Or(derefStrPtr(e.ActionTime), event.EventV2Base.Header.EventID)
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
		if derefStrPtr(item.MessageId) == ev.MessageID {
			root = derefStrPtr(item.ChatId) == ev.ChatID && derefStrPtr(item.MsgType) == "merge_forward"
			continue
		}
		if derefStrPtr(item.UpperMessageId) != ev.MessageID {
			continue
		}
		typ := derefStrPtr(item.MsgType)
		if selected >= 50 || len(body) >= 8000 || typ != "text" && typ != "post" {
			skipped++
			continue
		}
		msg := convertSDKMessage(item)
		content := strings.TrimSpace(msg.Content)
		if content == "" || content == feishuPlaceholderCardText {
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

func (c *OpenLarkFeishuClient) messageItems(ctx context.Context, msgID string) ([]*larkim.Message, error) {
	req := larkim.NewGetMessageReqBuilder().MessageId(msgID).Build()
	resp, err := c.client.Im.Message.Get(ctx, req)
	if err != nil {
		return nil, err
	}
	if !resp.Success() {
		return nil, newFeishuAPIError("get message", resp.ApiResp, resp.Code, resp.Msg)
	}
	if resp.Data == nil || len(resp.Data.Items) == 0 {
		return nil, fmt.Errorf("message %s not found", msgID)
	}
	return resp.Data.Items, nil
}

func (c *OpenLarkFeishuClient) ListRecentMessages(ctx context.Context, chatID string, limit int) ([]FeishuMessage, string, error) {
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	req := larkim.NewListMessageReqBuilder().
		ContainerIdType("chat").
		ContainerId(chatID).
		SortType("ByCreateTimeDesc").
		PageSize(limit).
		Build()
	resp, err := c.client.Im.Message.List(ctx, req)
	if err != nil {
		return nil, "unavailable", err
	}
	if !resp.Success() {
		return nil, "unavailable", newFeishuAPIError("list messages", resp.ApiResp, resp.Code, resp.Msg)
	}
	if resp.Data == nil || len(resp.Data.Items) == 0 {
		return nil, "live_ws:0_messages", nil
	}
	out := make([]FeishuMessage, 0, len(resp.Data.Items))
	for _, it := range resp.Data.Items {
		out = append(out, convertSDKMessage(it))
	}
	return out, fmt.Sprintf("live_ws:%d_messages", len(out)), nil
}

// mentionedSince lists what people said since then in a group, or in a topic of
// it, that mentions the bot as the message reads now.
func (c *OpenLarkFeishuClient) mentionedSince(ctx context.Context, chat, topic, bot string, since time.Time) (found []*larkim.Message, err error) {
	err = c.eachSince(ctx, chat, topic, since, func(m *larkim.Message) {
		if slices.ContainsFunc(m.Mentions, func(one *larkim.Mention) bool { return one != nil && derefStrPtr(one.Id) == bot }) {
			found = append(found, m)
		}
	})
	return found, err
}

// saidSince lists what was said since then in a group, or in a topic of it, the
// newest first. What was taken back is not in it.
func (c *OpenLarkFeishuClient) saidSince(ctx context.Context, chat, topic string, since time.Time) (said []FeishuMessage, err error) {
	err = c.eachSince(ctx, chat, topic, since, func(m *larkim.Message) {
		if m.Deleted == nil || !*m.Deleted {
			said = append(said, convertSDKMessage(m))
		}
	})
	return said, err
}

func (c *OpenLarkFeishuClient) eachSince(ctx context.Context, chat, topic string, since time.Time, hear func(*larkim.Message)) error {
	kind, id := "chat", chat
	if topic != "" {
		kind, id = "thread", topic
	}
	for page := ""; ; {
		req := larkim.NewListMessageReqBuilder().ContainerIdType(kind).ContainerId(id).SortType("ByCreateTimeDesc").PageSize(50)
		if page != "" {
			req.PageToken(page)
		}
		resp, err := c.client.Im.Message.List(ctx, req.Build())
		if err != nil {
			return err
		}
		if !resp.Success() {
			return newFeishuAPIError("list messages", resp.ApiResp, resp.Code, resp.Msg)
		}
		if resp.Data == nil {
			return nil
		}
		for _, m := range resp.Data.Items {
			switch {
			case sentAt(m.CreateTime).Before(since):
				return nil
			case m.Sender == nil || m.Body == nil:
				continue
			}
			hear(m)
		}
		if page = derefStrPtr(resp.Data.PageToken); page == "" || resp.Data.HasMore == nil || !*resp.Data.HasMore {
			return nil
		}
	}
}

// sentAt reads the milliseconds in which Feishu says when a message was sent.
func sentAt(ms *string) time.Time {
	n, err := strconv.ParseInt(derefStrPtr(ms), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMilli(n)
}

// asHeard puts a message that was looked up into the form in which one arrives.
func asHeard(m *larkim.Message, chatType string) *larkim.EventMessage {
	said := &larkim.EventMessage{MessageId: m.MessageId, RootId: m.RootId, ParentId: m.ParentId, ThreadId: m.ThreadId, ChatId: m.ChatId, ChatType: &chatType, MessageType: m.MsgType, Content: m.Body.Content}
	for _, one := range m.Mentions {
		if one != nil {
			said.Mentions = append(said.Mentions, &larkim.MentionEvent{Key: one.Key, Name: one.Name, Id: &larkim.UserId{OpenId: one.Id}})
		}
	}
	return said
}

// lacks lists what a bot made today asks Feishu for and this one does not have.
// It keeps what it was made with, and adding to it later may come to nothing:
// Feishu passes over in silence what it does not know.
func (c *OpenLarkFeishuClient) lacks(ctx context.Context, app string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	resp, err := c.client.Application.ApplicationAppVersion.List(ctx, larkapplication.NewListApplicationAppVersionReqBuilder().AppId(app).Lang("zh_cn").PageSize(50).Build())
	if err != nil {
		return nil, err
	}
	if !resp.Success() {
		return nil, newFeishuAPIError("list app versions", resp.ApiResp, resp.Code, resp.Msg)
	}
	var out *larkapplication.ApplicationAppVersion // the version that is in use
	var since int64
	if resp.Data != nil {
		for _, v := range resp.Data.Items {
			at, _ := strconv.ParseInt(derefStrPtr(v.PublishTime), 10, 64)
			if v.Status != nil && *v.Status == larkapplication.AppVersionStatusAudited && at >= since {
				out, since = v, at
			}
		}
	}
	if out == nil {
		return nil, nil
	}
	has := map[string]bool{}
	for _, one := range out.Scopes {
		has[derefStrPtr(one.Scope)] = true
	}
	for _, one := range out.EventInfos {
		has[derefStrPtr(one.EventType)] = true
	}
	asks := DefaultALEXBotAddons()
	return slices.DeleteFunc(slices.Concat(asks.Scopes.Tenant, asks.Events.Items.Tenant), func(one string) bool { return has[one] }), nil
}

func (c *OpenLarkFeishuClient) SearchMessages(_ context.Context, _ string, _ int) ([]FeishuMessage, string, error) {
	// A tenant bot cannot search across chats without user OAuth.
	return nil, "unavailable", errSearchNeedsChat
}

func (c *OpenLarkFeishuClient) ReplyMessage(ctx context.Context, to FeishuReplyTarget, text string) error {
	return c.ReplyRichText(ctx, to.ChatID, to.OriginMessageID, to.ChatType, text, "")
}

// ReplyRichText renders text as Schema 2.0 reply card(s) with non-p2p fail-closed scrubbing.
func (c *OpenLarkFeishuClient) ReplyRichText(ctx context.Context, chatID, replyToMsgID, chatType, text, idemKey string) error {
	ct := strings.ToLower(strings.TrimSpace(chatType))
	restricted := ct != "p2p"
	target := FeishuReplyTarget{
		ChatID:          chatID,
		OriginMessageID: replyToMsgID,
		ChatType:        ct,
		WebBaseURL:      c.getWebBaseURL(),
		LinkOpenMode:    feishuLinkOpenSidebarSemi,
		Restricted:      restricted,
	}
	cards := BuildFeishuReplyCards(FeishuReplyCardInput{
		Markdown: text,
		ChatType: ct,
	}, FeishuCardLinkOptions{
		WebBaseURL:   target.WebBaseURL,
		Brand:        c.brand,
		LinkOpenMode: target.LinkOpenMode,
	})
	_, err := c.SendReplyCards(ctx, target, cards, idemKey)
	return err
}

// GroupNames lists the groups the bot is in. Feishu never includes private chats.
func (c *OpenLarkFeishuClient) GroupNames(ctx context.Context) (map[string]string, error) {
	names := map[string]string{}
	for page := ""; ; {
		req := larkim.NewListChatReqBuilder().PageSize(100)
		if page != "" {
			req.PageToken(page)
		}
		resp, err := c.client.Im.Chat.List(ctx, req.Build())
		if err != nil {
			return nil, err
		}
		if !resp.Success() {
			return nil, newFeishuAPIError("list chats", resp.ApiResp, resp.Code, resp.Msg)
		}
		if resp.Data == nil {
			return names, nil
		}
		for _, chat := range resp.Data.Items {
			names[derefStrPtr(chat.ChatId)] = derefStrPtr(chat.Name)
		}
		if page = derefStrPtr(resp.Data.PageToken); page == "" || resp.Data.HasMore == nil || !*resp.Data.HasMore {
			return names, nil
		}
	}
}

func (c *OpenLarkFeishuClient) replyMessageWithRetry(ctx context.Context, replyToMsgID, msgType, contentJSON, uuid string, replyInThread bool) (string, error) {
	return withFeishuRetry(ctx, func() (string, error) {
		bodyBuilder := larkim.NewReplyMessageReqBodyBuilder().
			MsgType(msgType).
			Content(contentJSON)
		if replyInThread {
			bodyBuilder.ReplyInThread(true)
		}
		if uuid != "" {
			bodyBuilder.Uuid(uuid)
		}
		req := larkim.NewReplyMessageReqBuilder().
			MessageId(replyToMsgID).
			Body(bodyBuilder.Build()).
			Build()
		resp, err := c.client.Im.Message.Reply(ctx, req)
		if err != nil {
			return "", err
		}
		if !resp.Success() {
			return "", newFeishuAPIError("reply", resp.ApiResp, resp.Code, resp.Msg)
		}
		if resp.Data != nil {
			return derefStrPtr(resp.Data.MessageId), nil
		}
		return "", nil
	})
}

func (c *OpenLarkFeishuClient) createMessageWithRetry(ctx context.Context, idType, receiveID, msgType, contentJSON, uuid string) (string, error) {
	return withFeishuRetry(ctx, func() (string, error) {
		bodyBuilder := larkim.NewCreateMessageReqBodyBuilder().
			ReceiveId(receiveID).
			MsgType(msgType).
			Content(contentJSON)
		if uuid != "" {
			bodyBuilder.Uuid(uuid)
		}
		req := larkim.NewCreateMessageReqBuilder().
			ReceiveIdType(idType).
			Body(bodyBuilder.Build()).
			Build()
		resp, err := c.client.Im.Message.Create(ctx, req)
		if err != nil {
			return "", err
		}
		if !resp.Success() {
			return "", newFeishuAPIError("create message", resp.ApiResp, resp.Code, resp.Msg)
		}
		if resp.Data != nil {
			return derefStrPtr(resp.Data.MessageId), nil
		}
		return "", nil
	})
}

// sendMessageWithChain implements Option A relay delivery:
// 1. Reply(ChainAnchorID) if distinct from OriginMessageID
// 2. Fallback Reply(OriginMessageID) on non-permission rejection
// 3. Fallback Create(chat_id / open_id) on non-permission rejection
// Permission denied codes (230002, 230006, 230027, 230035, 230050) NEVER degrade to Create.
func (c *OpenLarkFeishuClient) sendMessageWithChain(ctx context.Context, target FeishuReplyTarget, msgType, contentJSON, idemKey string) (string, error) {
	if err := target.private(); err != nil {
		return "", err
	}
	baseKey := strings.TrimSpace(idemKey)
	replyInThread := strings.TrimSpace(target.FeishuThreadID) != ""
	var lastErr error

	if isValidFeishuMessageID(target.ChainAnchorID) && target.ChainAnchorID != target.OriginMessageID {
		msgID, err := c.replyMessageWithRetry(ctx, target.ChainAnchorID, msgType, contentJSON, normalizeFeishuUUID(baseKey), replyInThread)
		if err == nil {
			return msgID, nil
		}
		if isFeishuPermDeniedError(err) {
			return "", err
		}
		lastErr = err
	}

	if isValidFeishuMessageID(target.OriginMessageID) {
		origUUID := ""
		if baseKey != "" {
			origUUID = normalizeFeishuUUID(baseKey + ":orig")
		}
		msgID, err := c.replyMessageWithRetry(ctx, target.OriginMessageID, msgType, contentJSON, origUUID, replyInThread)
		if err == nil {
			return msgID, nil
		}
		if isFeishuPermDeniedError(err) {
			return "", err
		}
		lastErr = err
	}

	if strings.TrimSpace(target.ChatID) != "" {
		idType := "chat_id"
		receiveID := strings.TrimSpace(target.ChatID)
		if strings.HasPrefix(receiveID, "open_id:") {
			idType = "open_id"
			receiveID = strings.TrimPrefix(receiveID, "open_id:")
		}
		createUUID := ""
		if baseKey != "" {
			createUUID = normalizeFeishuUUID(baseKey + ":create")
		}
		return c.createMessageWithRetry(ctx, idType, receiveID, msgType, contentJSON, createUUID)
	}
	if lastErr != nil {
		return "", lastErr
	}
	return "", errors.New("feishu reply target missing chat_id and valid message_id")
}

// EnsureLoadingImageKey uploads the generated 12-frame spinner GIF once per client lifecycle and caches its image_key.
func (c *OpenLarkFeishuClient) EnsureLoadingImageKey(ctx context.Context) string {
	c.mu.Lock()
	if c.loadingImgTried {
		k := c.loadingImgKey
		c.mu.Unlock()
		return k
	}
	c.mu.Unlock()

	gifBytes, err := generateFeishuSpinnerGIF()
	if err != nil || len(gifBytes) == 0 {
		c.mu.Lock()
		c.loadingImgTried = true
		c.mu.Unlock()
		return ""
	}

	key, _ := c.UploadPicture(ctx, bytes.NewReader(gifBytes))
	c.mu.Lock()
	c.loadingImgTried = true
	if key != "" {
		c.loadingImgKey = key
	}
	c.mu.Unlock()
	return key
}

// UploadPicture has Feishu keep a picture for a card to show.
func (c *OpenLarkFeishuClient) UploadPicture(ctx context.Context, picture io.Reader) (key string, err error) {
	resp, err := c.client.Im.Image.Create(ctx, larkim.NewCreateImageReqBuilder().
		Body(larkim.NewCreateImageReqBodyBuilder().ImageType("message").Image(picture).Build()).Build())
	if err != nil {
		return "", feishuUnreached("upload image", err)
	}
	if !resp.Success() || resp.Data == nil {
		return "", newFeishuAPIError("upload image", resp.ApiResp, resp.Code, resp.Msg)
	}
	return strings.TrimSpace(derefStrPtr(resp.Data.ImageKey)), nil
}

// SendFile sends a file as a message of its own.
func (c *OpenLarkFeishuClient) SendFile(ctx context.Context, target FeishuReplyTarget, name string, data io.Reader, idemKey string) error {
	if err := target.private(); err != nil {
		return err
	}
	kind := "stream" // as the document has it for all others; a video sent as one is no file message
	if ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), ".")); slices.Contains([]string{"pdf", "doc", "xls", "ppt"}, ext) {
		kind = ext
	}
	resp, err := c.files.Im.File.Create(ctx, larkim.NewCreateFileReqBuilder().
		Body(larkim.NewCreateFileReqBodyBuilder().FileType(kind).FileName(name).File(data).Build()).Build())
	if err != nil {
		return feishuUnreached("upload file", err)
	}
	if !resp.Success() || resp.Data == nil {
		return newFeishuAPIError("upload file", resp.ApiResp, resp.Code, resp.Msg)
	}
	content, _ := json.Marshal(map[string]string{"file_key": derefStrPtr(resp.Data.FileKey)})
	var api *feishuAPIError
	if _, err = c.sendMessageWithChain(ctx, target, "file", string(content), idemKey); err != nil && !errors.As(err, &api) {
		err = feishuUnreached("send file", err)
	}
	return err
}

func feishuUnreached(what string, err error) error {
	feishuLog("%s: %v", what, err)
	return say.Errorf("没能传到飞书，过一会儿再试")
}

// OpenTurnCard creates a streaming CardKit v1 card and replies with a card ref; if CardKit is unavailable
// (e.g. missing cardkit:card:write scope), it seamlessly falls back to IM Message Reply + Patch.
func (c *OpenLarkFeishuClient) OpenTurnCard(ctx context.Context, target FeishuReplyTarget, snap FeishuTurnCardSnapshot, opts FeishuTurnCardOptions) (FeishuTurnCardSession, error) {
	if err := target.private(); err != nil {
		return nil, err
	}
	if opts.LoadingImageKey == "" && snap.State == FeishuTurnStateRunning {
		opts.LoadingImageKey = c.EnsureLoadingImageKey(ctx)
	}
	if opts.Brand == "" {
		opts.Brand = c.brand
	}
	if opts.WebBaseURL == "" {
		opts.WebBaseURL = target.WebBaseURL
	}
	if opts.LinkOpenMode == "" {
		opts.LinkOpenMode = target.LinkOpenMode
	}

	card := BuildFeishuTurnCard(snap, opts)
	cardJSON, err := FeishuCardJSON(card)
	if err != nil {
		return nil, err
	}
	originOrFreshID := strings.TrimSpace(target.OriginMessageID)
	if originOrFreshID == "" {
		originOrFreshID = domain.NewID("trn")
	}
	baseSeed := fmt.Sprintf("%s:%s:%s", originOrFreshID, snap.ThreadID, snap.SessionID)
	if opts.Again != 0 {
		baseSeed += fmt.Sprint(":", opts.Again)
	}
	ckKey := normalizeFeishuUUID("turn:" + baseSeed)
	fbKey := normalizeFeishuUUID("turn-fb:" + baseSeed)

	// Prefer CardKit v1 entity streaming path.
	createReq := larkcardkit.NewCreateCardReqBuilder().
		Body(larkcardkit.NewCreateCardReqBodyBuilder().
			Type("card_json").
			Data(cardJSON).
			Build()).
		Build()
	createResp, createErr := c.client.Cardkit.V1.Card.Create(ctx, createReq)
	if createErr == nil && createResp != nil && createResp.Success() && createResp.Data != nil {
		if cardID := strings.TrimSpace(derefStrPtr(createResp.Data.CardId)); cardID != "" {
			refJSON, _ := json.Marshal(map[string]any{
				"type": "card",
				"data": map[string]string{"card_id": cardID},
			})
			msgID, replyErr := c.sendMessageWithChain(ctx, target, "interactive", string(refJSON), ckKey)
			if replyErr == nil {
				return &cardKitTurnSession{
					client:        c,
					target:        target,
					cardID:        cardID,
					messageID:     msgID,
					lastStructSig: FeishuTurnSnapshotStructSig(snap),
					lastBodyMD:    BuildFeishuTurnBodyMarkdown(snap, opts),
				}, nil
			}
		}
	}

	// Seamless fallback to standard IM interactive card + PatchCard updates.
	msgID, err := c.sendMessageWithChain(ctx, target, "interactive", cardJSON, fbKey)
	if err != nil {
		return nil, err
	}
	return &patchTurnCardSession{
		client:    c,
		target:    target,
		messageID: msgID,
		lastJSON:  cardJSON,
	}, nil
}

// ReopenTurnCard goes on with a card that another process opened. Feishu takes
// an update only if its number is higher than the last one, which is not known
// here. The age in hundredths of a second is, as a card changes less often.
func (c *OpenLarkFeishuClient) ReopenTurnCard(target FeishuReplyTarget, cardID, messageID string, age time.Duration) FeishuTurnCardSession {
	if cardID == "" {
		return &patchTurnCardSession{client: c, target: target, messageID: messageID}
	}
	return &cardKitTurnSession{client: c, target: target, cardID: cardID, messageID: messageID, seq: int(age / (10 * time.Millisecond))}
}

func (c *OpenLarkFeishuClient) updateCardElementContent(ctx context.Context, cardID, elementID, content string, seq int, uuid string) error {
	_, err := withFeishuRetry(ctx, func() (struct{}, error) {
		bodyBuilder := larkcardkit.NewContentCardElementReqBodyBuilder().
			Content(content).
			Sequence(seq)
		if uuid != "" {
			bodyBuilder.Uuid(uuid)
		}
		req := larkcardkit.NewContentCardElementReqBuilder().
			CardId(cardID).
			ElementId(elementID).
			Body(bodyBuilder.Build()).
			Build()
		resp, err := c.client.Cardkit.V1.CardElement.Content(ctx, req)
		if err != nil {
			return struct{}{}, err
		}
		if !resp.Success() {
			return struct{}{}, newFeishuAPIError("cardkit element content", resp.ApiResp, resp.Code, resp.Msg)
		}
		return struct{}{}, nil
	})
	return err
}

func (c *OpenLarkFeishuClient) updateCardFull(ctx context.Context, cardID, cardJSON string, seq int, uuid string) error {
	_, err := withFeishuRetry(ctx, func() (struct{}, error) {
		bodyBuilder := larkcardkit.NewUpdateCardReqBodyBuilder().
			Card(larkcardkit.NewCardBuilder().
				Type("card_json").
				Data(cardJSON).
				Build()).
			Sequence(seq)
		if uuid != "" {
			bodyBuilder.Uuid(uuid)
		}
		req := larkcardkit.NewUpdateCardReqBuilder().
			CardId(cardID).
			Body(bodyBuilder.Build()).
			Build()
		resp, err := c.client.Cardkit.V1.Card.Update(ctx, req)
		if err != nil {
			return struct{}{}, err
		}
		if !resp.Success() {
			return struct{}{}, newFeishuAPIError("cardkit update", resp.ApiResp, resp.Code, resp.Msg)
		}
		return struct{}{}, nil
	})
	return err
}

type cardKitTurnSession struct {
	client    *OpenLarkFeishuClient
	target    FeishuReplyTarget
	cardID    string
	messageID string

	mu            sync.Mutex
	seq           int
	lastStructSig string
	lastBodyMD    string
}

func (s *cardKitTurnSession) MessageID() string { return s.messageID }
func (s *cardKitTurnSession) CardID() string    { return s.cardID }

func (s *cardKitTurnSession) Update(ctx context.Context, snap FeishuTurnCardSnapshot, opts FeishuTurnCardOptions) error {
	if err := s.target.private(); err != nil {
		return err
	}
	sig := FeishuTurnSnapshotStructSig(snap)
	bodyMD := BuildFeishuTurnBodyMarkdown(snap, opts)

	s.mu.Lock()
	useFastPath := snap.State == FeishuTurnStateRunning && s.lastStructSig != "" && sig == s.lastStructSig
	if useFastPath && bodyMD == s.lastBodyMD {
		s.mu.Unlock()
		return nil
	}
	if useFastPath {
		s.seq++
		seq := s.seq
		s.mu.Unlock()
		uuid := normalizeFeishuUUID(fmt.Sprintf("ck-%s-%d", s.cardID, seq))
		if err := s.client.updateCardElementContent(ctx, s.cardID, "final_output", bodyMD, seq, uuid); err == nil {
			s.mu.Lock()
			s.lastBodyMD = bodyMD
			s.mu.Unlock()
			return nil
		}
		// Fast-path failure falls through cleanly to full Card.Update.
	} else {
		s.mu.Unlock()
	}

	card := BuildFeishuTurnCard(snap, opts)
	cardJSON, err := FeishuCardJSON(card)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.seq++
	seq := s.seq
	s.mu.Unlock()
	uuid := normalizeFeishuUUID(fmt.Sprintf("cku-%s-%d", s.cardID, seq))
	if err := s.client.updateCardFull(ctx, s.cardID, cardJSON, seq, uuid); err != nil {
		return err
	}
	s.mu.Lock()
	s.lastStructSig = sig
	s.lastBodyMD = bodyMD
	s.mu.Unlock()
	return nil
}

type patchTurnCardSession struct {
	client    *OpenLarkFeishuClient
	target    FeishuReplyTarget
	messageID string

	mu       sync.Mutex
	lastJSON string
}

func (s *patchTurnCardSession) MessageID() string { return s.messageID }
func (s *patchTurnCardSession) CardID() string    { return "" }

func (s *patchTurnCardSession) Update(ctx context.Context, snap FeishuTurnCardSnapshot, opts FeishuTurnCardOptions) error {
	if err := s.target.private(); err != nil {
		return err
	}
	card := BuildFeishuTurnCard(snap, opts)
	cardJSON, err := FeishuCardJSON(card)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if cardJSON == s.lastJSON {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	if err := s.client.patchCardJSON(ctx, s.messageID, cardJSON); err != nil {
		return err
	}
	s.mu.Lock()
	s.lastJSON = cardJSON
	s.mu.Unlock()
	return nil
}

// SendReplyCards delivers 1..3 Schema 2.0 reply cards sequentially using Option A relay chaining.
func (c *OpenLarkFeishuClient) SendReplyCards(ctx context.Context, target FeishuReplyTarget, cards []map[string]any, idemKey string) (string, error) {
	if len(cards) == 0 {
		return "", nil
	}
	cur := target
	var lastMsgID string
	for i, card := range cards {
		cardJSON, err := FeishuCardJSON(card)
		if err != nil {
			return lastMsgID, err
		}
		partKey := ""
		if idemKey != "" {
			if len(cards) > 1 {
				partKey = normalizeFeishuUUID(fmt.Sprintf("%s:p%d", idemKey, i+1))
			} else {
				partKey = normalizeFeishuUUID(idemKey)
			}
		}
		msgID, err := c.sendMessageWithChain(ctx, cur, "interactive", cardJSON, partKey)
		if err != nil {
			return lastMsgID, err
		}
		if msgID != "" {
			lastMsgID = msgID
			cur.ChainAnchorID = msgID
		}
	}
	return lastMsgID, nil
}

// SendInteractiveCard sends a single interactive Schema 2.0 card using Option A relay chaining.
func (c *OpenLarkFeishuClient) SendInteractiveCard(ctx context.Context, target FeishuReplyTarget, card map[string]any, idemKey string) (string, error) {
	cardJSON, err := FeishuCardJSON(card)
	if err != nil {
		return "", err
	}
	return c.sendMessageWithChain(ctx, target, "interactive", cardJSON, idemKey)
}

// PatchCard replaces an existing interactive card message payload in place.
func (c *OpenLarkFeishuClient) PatchCard(ctx context.Context, target FeishuReplyTarget, messageID string, card map[string]any) error {
	if err := target.private(); err != nil {
		return err
	}
	cardJSON, err := FeishuCardJSON(card)
	if err != nil {
		return err
	}
	return c.patchCardJSON(ctx, messageID, cardJSON)
}

func (c *OpenLarkFeishuClient) patchCardJSON(ctx context.Context, messageID, cardJSON string) error {
	if !isValidFeishuMessageID(messageID) {
		return fmt.Errorf("invalid feishu message_id %q", messageID)
	}
	_, err := withFeishuRetry(ctx, func() (struct{}, error) {
		req := larkim.NewPatchMessageReqBuilder().
			MessageId(messageID).
			Body(larkim.NewPatchMessageReqBodyBuilder().
				Content(cardJSON).
				Build()).
			Build()
		resp, err := c.client.Im.Message.Patch(ctx, req)
		if err != nil {
			return struct{}{}, err
		}
		if !resp.Success() {
			return struct{}{}, newFeishuAPIError("patch message", resp.ApiResp, resp.Code, resp.Msg)
		}
		return struct{}{}, nil
	})
	return err
}

// AddStatusReaction attaches a lifecycle emoji reaction to messageID and returns its reaction_id.
func (c *OpenLarkFeishuClient) AddStatusReaction(ctx context.Context, messageID string, state FeishuReactionState) (string, error) {
	emoji := feishuStatusEmoji(state)
	if emoji == "" || !isValidFeishuMessageID(messageID) {
		return "", nil
	}
	return withFeishuRetry(ctx, func() (string, error) {
		req := larkim.NewCreateMessageReactionReqBuilder().
			MessageId(messageID).
			Body(larkim.NewCreateMessageReactionReqBodyBuilder().
				ReactionType(larkim.NewEmojiBuilder().
					EmojiType(emoji).
					Build()).
				Build()).
			Build()
		resp, err := c.client.Im.MessageReaction.Create(ctx, req)
		if err != nil {
			return "", err
		}
		if !resp.Success() {
			return "", newFeishuAPIError("create reaction", resp.ApiResp, resp.Code, resp.Msg)
		}
		if resp.Data != nil {
			return derefStrPtr(resp.Data.ReactionId), nil
		}
		return "", nil
	})
}

// RemoveReaction deletes a bot-owned reaction_id from messageID.
func (c *OpenLarkFeishuClient) RemoveReaction(ctx context.Context, messageID, reactionID string) error {
	if !isValidFeishuMessageID(messageID) || strings.TrimSpace(reactionID) == "" {
		return nil
	}
	_, err := withFeishuRetry(ctx, func() (struct{}, error) {
		req := larkim.NewDeleteMessageReactionReqBuilder().
			MessageId(messageID).
			ReactionId(reactionID).
			Build()
		resp, err := c.client.Im.MessageReaction.Delete(ctx, req)
		if err != nil {
			return struct{}{}, err
		}
		if !resp.Success() {
			return struct{}{}, newFeishuAPIError("delete reaction", resp.ApiResp, resp.Code, resp.Msg)
		}
		return struct{}{}, nil
	})
	return err
}

// FeishuTestRequest describes optional override credentials for POST /api/v1/channels/feishu/test.
type FeishuTestRequest struct {
	Brand     string `json:"brand,omitempty"`
	AppID     string `json:"app_id,omitempty"`
	AppSecret string `json:"app_secret,omitempty"`
}

// FeishuTestResult is returned by POST /api/v1/channels/feishu/test.
type FeishuTestResult struct {
	OK        bool   `json:"ok"`
	Brand     string `json:"brand"`
	BotName   string `json:"bot_name,omitempty"`
	BotOpenID string `json:"bot_open_id,omitempty"`
	Error     string `json:"error,omitempty"`
	Hint      string `json:"hint,omitempty"`
	Code      int    `json:"code,omitempty"`
}

func mapFeishuErrorHint(code int, msg string) string {
	low := strings.ToLower(msg)
	switch {
	case code == 10003 || code == 10014 || strings.Contains(low, "invalid app_id") || strings.Contains(low, "app secret"):
		return say.T("请检查 App ID 与 App Secret 是否填写正确且未包含多余空格。")
	case code == 99991663 || code == 99991672 || strings.Contains(low, "permission") || strings.Contains(low, "scope"):
		return say.T("请确认已在开放平台导入所需权限、开启「机器人」能力并点击「创建版本并发布」。")
	case strings.Contains(low, "bot") && strings.Contains(low, "disable"):
		return say.T("请在开放平台「应用能力」中开启「机器人」并重新发布版本。")
	default:
		return say.T("请核对开放平台应用状态、权限发布状态及本机出站网络连通性。")
	}
}

// TestFeishuConnection validates tenant token exchange and bot/v3/info against Feishu/Lark OpenAPI.
func (h *Hub) TestFeishuConnection(ctx context.Context, req FeishuTestRequest) FeishuTestResult {
	saved := h.GetFeishuConfig(ctx)
	brand := normalizeFeishuBrand(req.Brand)
	if strings.TrimSpace(req.Brand) == "" && saved.Brand != "" {
		brand = normalizeFeishuBrand(saved.Brand)
	}
	appID := strings.TrimSpace(req.AppID)
	if appID == "" {
		appID = saved.AppID
	}
	appSecret := strings.TrimSpace(req.AppSecret)
	if appSecret == "" && h.vault != nil {
		if sec, _, err := h.vault.GetSecret(ctx, feishuAppSecretVaultKey); err == nil {
			appSecret = strings.TrimSpace(sec)
		}
	}
	if appID == "" || appSecret == "" {
		return FeishuTestResult{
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
		openBase = feishuOpenBaseURL(brand)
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
		return FeishuTestResult{OK: false, Brand: brand, Error: err.Error()}
	}
	tokReq.Header.Set("Content-Type", "application/json")
	tokResp, err := httpClient.Do(tokReq)
	if err != nil {
		return FeishuTestResult{OK: false, Brand: brand, Error: err.Error(), Hint: say.T("请检查本机能否访问飞书/Lark 开放平台域名。")}
	}
	defer func() { _ = tokResp.Body.Close() }()
	tokRaw, _ := io.ReadAll(io.LimitReader(tokResp.Body, 256*1024))
	var tokOut struct {
		Code              int    `json:"code"`
		Msg               string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
	}
	if err := json.Unmarshal(tokRaw, &tokOut); err != nil {
		return FeishuTestResult{OK: false, Brand: brand, Error: say.T("无效响应: %v", err)}
	}
	if tokOut.Code != 0 || tokOut.TenantAccessToken == "" {
		return FeishuTestResult{
			OK:    false,
			Brand: brand,
			Code:  tokOut.Code,
			Error: tokOut.Msg,
			Hint:  mapFeishuErrorHint(tokOut.Code, tokOut.Msg),
		}
	}

	botReq, err := http.NewRequestWithContext(ctx, http.MethodGet, openBase+"/open-apis/bot/v3/info", nil)
	if err != nil {
		return FeishuTestResult{OK: false, Brand: brand, Error: err.Error()}
	}
	botReq.Header.Set("Authorization", "Bearer "+tokOut.TenantAccessToken)
	botResp, err := httpClient.Do(botReq)
	if err != nil {
		return FeishuTestResult{OK: false, Brand: brand, Error: err.Error(), Hint: say.T("获取机器人信息失败，请检查网络连通性。")}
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
		return FeishuTestResult{OK: false, Brand: brand, Error: say.T("无效机器人响应: %v", err)}
	}
	if botOut.Code != 0 || botOut.Bot == nil {
		return FeishuTestResult{
			OK:    false,
			Brand: brand,
			Code:  botOut.Code,
			Error: botOut.Msg,
			Hint:  mapFeishuErrorHint(botOut.Code, botOut.Msg),
		}
	}

	if saved.AppID == appID && botOut.Bot.OpenID != "" && saved.BotOpenID != botOut.Bot.OpenID {
		saved.BotOpenID = botOut.Bot.OpenID
		_, _ = h.SaveFeishuConfigWithSecret(ctx, saved, "", false)
	}

	return FeishuTestResult{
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
	secret, _, err := h.vault.GetSecret(ctx, feishuAppSecretVaultKey)
	if err != nil || strings.TrimSpace(secret) == "" {
		return say.Errorf("未在 vault 中找到飞书 App Secret")
	}
	h.feishuMgr.mu.Lock()
	openBase := h.feishuMgr.openBaseURL
	activeCli := h.feishuMgr.activeClient
	h.feishuMgr.mu.Unlock()

	cli := activeCli
	if cli == nil {
		cli = NewOpenLarkFeishuClientWithBaseURL(cfg.Brand, cfg.AppID, secret, openBase)
	}
	botName := cfg.DisplayName
	if botName == "" {
		botName = "Alex"
	}
	card := BuildFeishuTestCard(botName, webBase(h), cfg.Brand)
	_, err = cli.SendInteractiveCard(ctx, FeishuReplyTarget{ChatID: "open_id:" + cfg.OwnerOpenID, ChatType: "p2p"}, card, "test-card-"+domain.NewID("fsh"))
	return err
}

func feishuMentionsBot(mentions []*larkim.MentionEvent, botOpenID string) bool {
	if len(mentions) == 0 {
		return false
	}
	for _, m := range mentions {
		if m != nil && m.Id != nil && botOpenID != "" && strings.TrimSpace(derefStrPtr(m.Id.OpenId)) == botOpenID {
			return true
		}
	}
	return false
}

func stopFromCard(ctx context.Context, h *Hub, tid domain.ThreadID) *callback.CardActionTriggerResponse {
	note, err := h.InterruptThread(ctx, tid, "feishu card interrupt")
	toast := &callback.Toast{Type: "info", Content: note}
	if err != nil {
		toast = &callback.Toast{Type: "error", Content: err.Error()}
	}
	return &callback.CardActionTriggerResponse{Toast: toast}
}

const (
	defaultFeishuCardActionSyncBudget = 2500 * time.Millisecond
	feishuCardActionAsyncTimeout      = time.Minute // what was picked may wait for a device, see waitForReturn
)

func (h *Hub) handleFeishuCardActionWithBudget(ctx context.Context, bot *botConnection, event *callback.CardActionTriggerEvent, syncBudget time.Duration) (*callback.CardActionTriggerResponse, error) {
	if syncBudget <= 0 {
		syncBudget = defaultFeishuCardActionSyncBudget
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
	if !feishuFromOwner(known, operatorOpenID) {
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

	case callOffLimit:
		return noNeedFromCard(ctx, h, OutboxPayload{BotScope: bot.scopeID(), OwnerScope: feishuOwnerBinding(cfg), ChatType: "p2p"}, event), nil

	case "send":
		return sendFromCard(ctx, h, val, syncBudget), nil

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
			bgCtx, bgCancel := context.WithTimeout(asyncBase, feishuCardActionAsyncTimeout)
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
			bgCtx, bgCancel := context.WithTimeout(asyncBase, feishuCardActionAsyncTimeout)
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
		thTitle = cleanThreadTitle(th.Title)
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
	return BuildFeishuResolvedApprovalCard(FeishuApprovalResolution{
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
	}, FeishuCardLinkOptions{
		WebBaseURL:   pubURL,
		Brand:        cfg.Brand,
		LinkOpenMode: feishuLinkOpenSidebarSemi,
	})
}

func (h *Hub) buildOpenLarkEventDispatcher(cfg domain.FeishuConfig, botOpenID string) *dispatcher.EventDispatcher {
	return h.botDispatcher(cfg, botOpenID, nil)
}
func (h *Hub) botDispatcher(cfg domain.FeishuConfig, botOpenID string, bot *botConnection) *dispatcher.EventDispatcher {
	var hear func(evCtx context.Context, senderType, senderOpenID string, msg *larkim.EventMessage) error
	hear = func(evCtx context.Context, senderType, senderOpenID string, msg *larkim.EventMessage) error {
		if strings.EqualFold(senderType, "app") {
			return nil
		}
		chatType := strings.ToLower(derefStrPtr(msg.ChatType))
		botID := botOpenID
		if botID == "" && chatType != "p2p" && len(msg.Mentions) > 0 {
			// Feishu could not be asked when the connection opened.
			if client, ok := h.botClient(evCtx, bot.scopeID()).(FeishuRichClient); ok {
				botID = ownNumber(evCtx, h, bot, "", client.GetBotOpenID)
			}
		}
		isMention := feishuMentionsBot(msg.Mentions, botID)
		if chatType != "p2p" && !isMention {
			client, ok := h.botClient(evCtx, bot.scopeID()).(*OpenLarkFeishuClient)
			said, topic := sentAt(msg.CreateTime), ""
			if !ok || botID == "" || said.IsZero() || !answersIn(evCtx, h, bot, derefStrPtr(msg.ChatId)) {
				return nil
			}
			if derefStrPtr(msg.RootId) != "" { // the list of a group leaves these out
				topic = derefStrPtr(msg.ThreadId)
			}
			waitForMention(evCtx, h, bot, cmp.Or(topic, derefStrPtr(msg.ChatId)), derefStrPtr(msg.MessageId), said, func(ctx context.Context, since time.Time) (map[string]func() error, error) {
				list, err := client.mentionedSince(ctx, derefStrPtr(msg.ChatId), topic, botID, since)
				found := map[string]func() error{}
				for _, m := range list {
					found[derefStrPtr(m.MessageId)] = func() error {
						return hear(ctx, derefStrPtr(m.Sender.SenderType), strings.TrimSpace(derefStrPtr(m.Sender.Id)), asHeard(m, chatType))
					}
				}
				return found, err
			})
			if on, err := answersUnasked(evCtx, h, bot.scopeID(), derefStrPtr(msg.ChatId)); err != nil || !on {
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
		msgType := derefStrPtr(msg.MessageType)
		names := map[string]string{}
		for _, m := range msg.Mentions {
			key, name := derefStrPtr(m.Key), derefStrPtr(m.Name)
			if self := m.Id != nil && strings.TrimSpace(derefStrPtr(m.Id.OpenId)) == botID; self && chatType != "p2p" {
				names[key] = ""
			} else if botID != "" && !self && name != "" {
				names[key] = name
			}
		}
		text := withNames(extractFeishuContentText(msgType, derefStrPtr(msg.Content)), names)
		// An error here makes Feishu deliver the message again.
		_, _, err := hearFeishu(evCtx, h, FeishuInboundEvent{bot: bot, resources: messageResources(derefStrPtr(msg.MessageId), msgType, derefStrPtr(msg.Content)),
			ownerBinding: feishuOwnerBinding(owned),
			sentAt:       sentAt(msg.CreateTime),
			MessageID:    derefStrPtr(msg.MessageId),
			ChatID:       derefStrPtr(msg.ChatId),
			ParentID:     cmp.Or(derefStrPtr(msg.ParentId), derefStrPtr(msg.RootId)),
			RootID:       derefStrPtr(msg.RootId),
			ChatType:     chatType,
			ThreadID:     derefStrPtr(msg.ThreadId),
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
				senderType = derefStrPtr(event.Event.Sender.SenderType)
				if event.Event.Sender.SenderId != nil {
					senderOpenID = strings.TrimSpace(derefStrPtr(event.Event.Sender.SenderId.OpenId))
				}
			}
			return hear(evCtx, senderType, senderOpenID, event.Event.Message)
		}).
		OnP2MessageRecalledV1(func(evCtx context.Context, event *larkim.P2MessageRecalledV1) error {
			if event == nil || event.Event == nil {
				return nil
			}
			if msgID := derefStrPtr(event.Event.MessageId); msgID != "" {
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
				by = derefStrPtr(who.OpenId)
			}
			return joinGroup(evCtx, h, bot, derefStrPtr(event.Event.ChatId), derefStrPtr(event.Event.Name), by)
		}).
		OnP2ChatMemberBotDeletedV1(func(evCtx context.Context, event *larkim.P2ChatMemberBotDeletedV1) error {
			if event == nil || event.Event == nil {
				return nil
			}
			return leaveGroup(evCtx, h, bot.scopeID(), derefStrPtr(event.Event.ChatId))
		}).
		OnP2ChatDisbandedV1(func(evCtx context.Context, event *larkim.P2ChatDisbandedV1) error {
			if event == nil || event.Event == nil {
				return nil
			}
			return leaveGroup(evCtx, h, bot.scopeID(), derefStrPtr(event.Event.ChatId))
		}).
		OnP2CardActionTrigger(func(evCtx context.Context, event *callback.CardActionTriggerEvent) (*callback.CardActionTriggerResponse, error) {
			if bot != nil && !h.checkBot(bot.scope, bot) {
				return &callback.CardActionTriggerResponse{}, nil
			}
			return h.handleFeishuCardActionWithBudget(evCtx, bot, event, defaultFeishuCardActionSyncBudget)
		})
}

func (h *Hub) runBotWS(ctx context.Context, cfg domain.FeishuConfig, appSecret string, activeCli *OpenLarkFeishuClient, bot *botConnection) {
	botOpenID := ownNumber(ctx, h, bot, strings.TrimSpace(cfg.BotOpenID), activeCli.GetBotOpenID)

	opts := []ws.ClientOption{
		ws.WithEventHandler(h.botDispatcher(cfg, botOpenID, bot)),
		ws.WithDomain(activeCli.baseURL),
		ws.WithLogLevel(larkcore.LogLevelWarn),
	}
	if bot != nil {
		opts = append(opts, bot.watch(h)...)
	} else {
		mark := func(up bool) {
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
			bot.now(h, botFailed, whyNotConnected(err))
			return
		}
		h.recordFeishuConsumeError(true, err)
		h.bus.Publish("feishu.status", h.FeishuStatus(ctx))
	}
}

// noteLacks keeps for the page what the main bot lacks, as far as Feishu says.
func noteLacks(ctx context.Context, h *Hub, c *OpenLarkFeishuClient, app string) []string {
	lacks, err := c.lacks(ctx, app)
	if err != nil && ctx.Err() == nil {
		feishuLog("没查到主机器人缺不缺权限: %v", err)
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
