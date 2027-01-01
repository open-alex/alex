package feishu

import (
	"bytes"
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
	larkapplication "github.com/larksuite/oapi-sdk-go/v3/service/application/v6"
	larkcardkit "github.com/larksuite/oapi-sdk-go/v3/service/cardkit/v1"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// ReplyTarget specifies where a Feishu card or message chain should be delivered.
type ReplyTarget struct {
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
	There           []string // the messages of this answer that an earlier try got there, in order
}

// TurnCardSession abstracts an active streaming turn card (CardKit v1 or IM Patch fallback).
type TurnCardSession interface {
	MessageID() string
	CardID() string
	Update(ctx context.Context, snap TurnCardSnapshot, opts TurnCardOptions) error
}

// RichClient extends Client with Schema 2.0 cards, CardKit streaming, and emoji reactions.
type RichClient interface {
	Client
	Brand() string
	EnsureLoadingImageKey(ctx context.Context) string
	UploadPicture(ctx context.Context, picture io.Reader) (key string, err error)
	SendFile(ctx context.Context, target ReplyTarget, name string, data io.Reader, idemKey string) error
	OpenTurnCard(ctx context.Context, target ReplyTarget, snap TurnCardSnapshot, opts TurnCardOptions) (TurnCardSession, error)
	ReopenTurnCard(target ReplyTarget, cardID, messageID string, age time.Duration) TurnCardSession
	SendReplyCards(ctx context.Context, target ReplyTarget, cards []map[string]any, idemKey string) (lastMsgID string, err error)
	SendInteractiveCard(ctx context.Context, target ReplyTarget, card map[string]any, idemKey string) (msgID string, err error)
	PatchCard(ctx context.Context, target ReplyTarget, messageID string, card map[string]any) error
	AddStatusReaction(ctx context.Context, messageID string, state ReactionState) (reactionID string, err error)
	RemoveReaction(ctx context.Context, messageID, reactionID string) error
	ReplyRichText(ctx context.Context, to ReplyTarget, text, idemKey string) error
	GetBotOpenID(ctx context.Context) (string, error)
}

func OpenBaseURL(brand string) string {
	if NormalizeBrand(brand) == "lark" {
		return lark.LarkBaseUrl
	}
	return lark.FeishuBaseUrl
}

func DerefStrPtr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

type APIError struct {
	Op         string
	StatusCode int
	Code       int
	Msg        string
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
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
	return &APIError{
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

func IsRetryableError(err error) bool {
	var apiErr *APIError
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

func IsPermDeniedError(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return isFeishuPermDeniedCode(apiErr.Code)
	}
	return false
}

// NotInThatGroup is what Feishu says to a bot that was taken out of a group.
func NotInThatGroup(err error) bool {
	var apiErr *APIError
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
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			return zero, unanswered{err}
		}
		if attempt == maxAttempts || !IsRetryableError(err) || ctx.Err() != nil {
			return zero, err
		}
		wait := backoff
		if apiErr.RetryAfter > 0 {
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
			return zero, unanswered{ctx.Err()}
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

// OpenLarkClient implements RichClient using the official OpenLark SDK v3.
type OpenLarkClient struct {
	brand      string
	BaseURL    string
	client     *lark.Client
	files      *lark.Client // has time for what is larger
	HTTPClient *http.Client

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

// NewOpenLarkClientWithBaseURL constructs an OpenLark client targeting an explicit OpenAPI base URL (e.g. httptest).
func NewOpenLarkClientWithBaseURL(brand, appID, appSecret, openBaseURL string) *OpenLarkClient {
	b := NormalizeBrand(brand)
	baseURL := strings.TrimRight(strings.TrimSpace(openBaseURL), "/")
	if baseURL == "" {
		baseURL = OpenBaseURL(b)
	}
	aid := strings.TrimSpace(appID)
	sec := strings.TrimSpace(appSecret)
	httpCli := &http.Client{Timeout: 15 * time.Second}
	cli := func(by *http.Client) *lark.Client {
		return lark.NewClient(aid, sec, lark.WithOpenBaseUrl(baseURL), lark.WithHttpClient(by), lark.WithLogLevel(larkcore.LogLevelWarn))
	}
	return &OpenLarkClient{
		brand:      b,
		BaseURL:    baseURL,
		client:     cli(httpCli),
		files:      cli(&http.Client{Timeout: SendWait}),
		HTTPClient: httpCli,
		appID:      aid,
		appSecret:  sec,
	}
}

func (c *OpenLarkClient) Brand() string {
	return c.brand
}

func (c *OpenLarkClient) SetWebBaseURL(u string) {
	c.mu.Lock()
	c.webBaseURL = strings.TrimRight(strings.TrimSpace(u), "/")
	c.mu.Unlock()
}

func (c *OpenLarkClient) getWebBaseURL() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.webBaseURL
}

func (c *OpenLarkClient) SetBotOpenID(openID string) {
	c.mu.Lock()
	c.botOpenID = strings.TrimSpace(openID)
	c.mu.Unlock()
}

func (c *OpenLarkClient) getTenantToken(ctx context.Context) (string, error) {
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/open-apis/auth/v3/tenant_access_token/internal", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTPClient.Do(req)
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
		return "", &APIError{Op: "tenant_token", StatusCode: resp.StatusCode, Code: out.Code, Msg: out.Msg}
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
func (c *OpenLarkClient) GetBotOpenID(ctx context.Context) (string, error) {
	c.mu.Lock()
	if c.botOpenID != "" {
		id := c.botOpenID
		c.mu.Unlock()
		return id, nil
	}
	c.mu.Unlock()

	id, _, err := c.botIdentity(ctx)
	return id, err
}

// botIdentity always asks Feishu. A locally configured alias is not a sender identity.
func (c *OpenLarkClient) botIdentity(ctx context.Context) (string, string, error) {
	tok, err := c.getTenantToken(ctx)
	if err != nil {
		return "", "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/open-apis/bot/v3/info", nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return "", "", err
	}
	var out struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Bot  *struct {
			OpenID string `json:"open_id"`
			Name   string `json:"app_name"`
		} `json:"bot"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", "", err
	}
	if resp.StatusCode >= 300 || out.Code != 0 || out.Bot == nil {
		return "", "", &APIError{Op: "bot_info", StatusCode: resp.StatusCode, Code: out.Code, Msg: out.Msg}
	}
	id := strings.TrimSpace(out.Bot.OpenID)
	if id != "" {
		c.SetBotOpenID(id)
	}
	return id, out.Bot.Name, nil
}

func ConvertSDKMessage(m *larkim.Message) Message {
	if m == nil {
		return Message{}
	}
	msgType := DerefStrPtr(m.MsgType)
	content := ""
	if m.Body != nil {
		names := map[string]string{}
		for _, one := range m.Mentions {
			names[DerefStrPtr(one.Key)] = DerefStrPtr(one.Name)
		}
		content = Words(msgType, DerefStrPtr(m.Body.Content), names)
	}
	senderID, sender := "", ""
	if m.Sender != nil {
		senderID, sender = DerefStrPtr(m.Sender.Id), DerefStrPtr(m.Sender.SenderName)
	}
	return Message{
		MessageID: DerefStrPtr(m.MessageId),
		ChatID:    DerefStrPtr(m.ChatId),
		ParentID:  DerefStrPtr(m.ParentId),
		RootID:    DerefStrPtr(m.RootId),
		ThreadID:  DerefStrPtr(m.ThreadId),
		SenderID:  senderID,
		Sender:    sender,
		MsgType:   msgType,
		Content:   content,
		CreatedAt: DerefStrPtr(m.CreateTime),
	}
}

func (c *OpenLarkClient) GetMessage(ctx context.Context, msgID string) (Message, error) {
	items, err := c.MessageItems(ctx, msgID)
	if err != nil {
		return Message{}, err
	}
	return ConvertSDKMessage(items[0]), nil
}

func (c *OpenLarkClient) MessageItems(ctx context.Context, msgID string) ([]*larkim.Message, error) {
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

func (c *OpenLarkClient) ListRecentMessages(ctx context.Context, chatID string, limit int) ([]Message, string, error) {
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
	out := make([]Message, 0, len(resp.Data.Items))
	for _, it := range resp.Data.Items {
		out = append(out, ConvertSDKMessage(it))
	}
	return out, fmt.Sprintf("live_ws:%d_messages", len(out)), nil
}

// MentionedSince lists what people said since then in a group, or in a topic of
// it, that mentions the bot as the message reads now.
func (c *OpenLarkClient) MentionedSince(ctx context.Context, chat, topic, bot string, since time.Time) (found []*larkim.Message, err error) {
	err = c.eachSince(ctx, chat, topic, since, func(m *larkim.Message) {
		if slices.ContainsFunc(m.Mentions, func(one *larkim.Mention) bool { return one != nil && DerefStrPtr(one.Id) == bot }) {
			found = append(found, m)
		}
	})
	return found, err
}

// SaidSince lists what was said since then in a group, or in a topic of it, the
// newest first. What was taken back is not in it.
func (c *OpenLarkClient) SaidSince(ctx context.Context, chat, topic string, since time.Time) (said []Message, err error) {
	err = c.eachSince(ctx, chat, topic, since, func(m *larkim.Message) {
		if m.Deleted == nil || !*m.Deleted {
			said = append(said, ConvertSDKMessage(m))
		}
	})
	return said, err
}

func (c *OpenLarkClient) eachSince(ctx context.Context, chat, topic string, since time.Time, hear func(*larkim.Message)) error {
	kind, id := "chat", chat
	if topic != "" {
		kind, id = "thread", topic
	}
	for page := ""; ; {
		req := larkim.NewListMessageReqBuilder().ContainerIdType(kind).ContainerId(id).SortType("ByCreateTimeDesc").PageSize(50)
		if page != "" {
			req.PageToken(page)
		}
		resp, err := withFeishuRetry(ctx, func() (*larkim.ListMessageResp, error) {
			resp, err := c.client.Im.Message.List(ctx, req.Build())
			if err == nil && !resp.Success() {
				err = newFeishuAPIError("list messages", resp.ApiResp, resp.Code, resp.Msg)
			}
			return resp, err
		})
		if err != nil {
			return err
		}
		if resp.Data == nil {
			return nil
		}
		for _, m := range resp.Data.Items {
			switch {
			case SentAt(m.CreateTime).Before(since):
				return nil
			case m.Sender == nil || m.Body == nil:
				continue
			}
			hear(m)
		}
		if page = DerefStrPtr(resp.Data.PageToken); page == "" || resp.Data.HasMore == nil || !*resp.Data.HasMore {
			return nil
		}
	}
}

// SentAt reads the milliseconds in which Feishu says when a message was sent.
func SentAt(ms *string) time.Time {
	n, err := strconv.ParseInt(DerefStrPtr(ms), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMilli(n)
}

// AsHeard puts a message that was looked up into the form in which one arrives.
func AsHeard(m *larkim.Message, chatType string) *larkim.EventMessage {
	said := &larkim.EventMessage{MessageId: m.MessageId, RootId: m.RootId, ParentId: m.ParentId, ThreadId: m.ThreadId, ChatId: m.ChatId, ChatType: &chatType, MessageType: m.MsgType, Content: m.Body.Content}
	for _, one := range m.Mentions {
		if one != nil {
			said.Mentions = append(said.Mentions, &larkim.MentionEvent{Key: one.Key, Name: one.Name, Id: &larkim.UserId{OpenId: one.Id}})
		}
	}
	return said
}

// Lacks lists what a bot made today asks Feishu for and this one does not have.
// It keeps what it was made with, and adding to it later may come to nothing:
// Feishu passes over in silence what it does not know.
func (c *OpenLarkClient) Lacks(ctx context.Context, app string) ([]string, error) {
	out, err := c.publishedVersion(ctx, app)
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, nil
	}
	has := map[string]bool{}
	for _, one := range out.Scopes {
		has[DerefStrPtr(one.Scope)] = true
	}
	for _, one := range out.EventInfos {
		has[DerefStrPtr(one.EventType)] = true
	}
	asks := DefaultALEXBotAddons()
	return slices.DeleteFunc(slices.Concat(asks.Scopes.Tenant, asks.Events.Items.Tenant), func(one string) bool { return has[one] }), nil
}

func (c *OpenLarkClient) publishedVersion(ctx context.Context, app string) (*larkapplication.ApplicationAppVersion, error) {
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
			if v == nil {
				continue
			}
			at, _ := strconv.ParseInt(DerefStrPtr(v.PublishTime), 10, 64)
			if v.Status != nil && *v.Status == larkapplication.AppVersionStatusAudited && at >= since {
				out, since = v, at
			}
		}
	}
	return out, nil
}

func (c *OpenLarkClient) SearchMessages(_ context.Context, _ string, _ int) ([]Message, string, error) {
	// A tenant bot cannot search across chats without user OAuth.
	return nil, "unavailable", ErrSearchNeedsChat
}

func (c *OpenLarkClient) ReplyMessage(ctx context.Context, to ReplyTarget, text string) error {
	return c.ReplyRichText(ctx, ReplyTarget{ChatID: to.ChatID, OriginMessageID: to.OriginMessageID, ChatType: to.ChatType}, text, "")
}

// ReplyRichText renders text as Schema 2.0 reply card(s) with non-p2p fail-closed scrubbing.
func (c *OpenLarkClient) ReplyRichText(ctx context.Context, target ReplyTarget, text, idemKey string) error {
	ct := strings.ToLower(strings.TrimSpace(target.ChatType))
	target.ChatType, target.Restricted = ct, ct != "p2p"
	target.WebBaseURL, target.LinkOpenMode = c.getWebBaseURL(), LinkOpenSidebarSemi
	cards := BuildReplyCards(ReplyCardInput{
		Markdown: text,
		ChatType: ct,
	}, CardLinkOptions{
		WebBaseURL:   target.WebBaseURL,
		Brand:        c.brand,
		LinkOpenMode: target.LinkOpenMode,
	})
	_, err := c.SendReplyCards(ctx, target, cards, idemKey)
	return err
}

// GroupNames lists the groups the bot is in. Feishu never includes private chats.
func (c *OpenLarkClient) GroupNames(ctx context.Context) (map[string]string, error) {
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
			names[DerefStrPtr(chat.ChatId)] = DerefStrPtr(chat.Name)
		}
		if page = DerefStrPtr(resp.Data.PageToken); page == "" || resp.Data.HasMore == nil || !*resp.Data.HasMore {
			return names, nil
		}
	}
}

func (c *OpenLarkClient) replyMessageWithRetry(ctx context.Context, replyToMsgID, msgType, contentJSON, uuid string, replyInThread bool) (string, error) {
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
			return DerefStrPtr(resp.Data.MessageId), nil
		}
		return "", nil
	})
}

func (c *OpenLarkClient) createMessageWithRetry(ctx context.Context, idType, receiveID, msgType, contentJSON, uuid string) (string, error) {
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
			return DerefStrPtr(resp.Data.MessageId), nil
		}
		return "", nil
	})
}

// sendMessageWithChain implements Option A relay delivery:
// 1. Reply(ChainAnchorID) if distinct from OriginMessageID
// 2. Fallback Reply(OriginMessageID) on non-permission rejection
// 3. Fallback Create(chat_id / open_id) on non-permission rejection
// Permission denied codes (230002, 230006, 230027, 230035, 230050) NEVER degrade to Create.
// Nor does what Feishu has not turned down: it may have arrived, and each way has a number of its own.
func (c *OpenLarkClient) sendMessageWithChain(ctx context.Context, target ReplyTarget, msgType, contentJSON, idemKey string) (string, error) {
	if err := target.Private(); err != nil {
		return "", err
	}
	baseKey := strings.TrimSpace(idemKey)
	replyInThread := strings.TrimSpace(target.FeishuThreadID) != ""
	var lastErr error

	if IsValidMessageID(target.ChainAnchorID) && target.ChainAnchorID != target.OriginMessageID {
		msgID, err := c.replyMessageWithRetry(ctx, target.ChainAnchorID, msgType, contentJSON, normalizeFeishuUUID(baseKey), replyInThread)
		if err == nil {
			return msgID, nil
		}
		if IsPermDeniedError(err) || Outage(err) {
			return "", err
		}
		lastErr = err
	}

	if IsValidMessageID(target.OriginMessageID) {
		origUUID := ""
		if baseKey != "" {
			origUUID = normalizeFeishuUUID(baseKey + ":orig")
		}
		msgID, err := c.replyMessageWithRetry(ctx, target.OriginMessageID, msgType, contentJSON, origUUID, replyInThread)
		if err == nil {
			return msgID, nil
		}
		if IsPermDeniedError(err) || Outage(err) {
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
func (c *OpenLarkClient) EnsureLoadingImageKey(ctx context.Context) string {
	c.mu.Lock()
	if c.loadingImgTried {
		k := c.loadingImgKey
		c.mu.Unlock()
		return k
	}
	c.mu.Unlock()

	gifBytes, err := GenerateSpinnerGIF()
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
func (c *OpenLarkClient) UploadPicture(ctx context.Context, picture io.Reader) (key string, err error) {
	resp, err := c.client.Im.Image.Create(ctx, larkim.NewCreateImageReqBuilder().
		Body(larkim.NewCreateImageReqBodyBuilder().ImageType("message").Image(picture).Build()).Build())
	if err != nil {
		return "", feishuUnreached("upload image", err)
	}
	if !resp.Success() || resp.Data == nil {
		return "", newFeishuAPIError("upload image", resp.ApiResp, resp.Code, resp.Msg)
	}
	return strings.TrimSpace(DerefStrPtr(resp.Data.ImageKey)), nil
}

// SendFile sends a file as a message of its own.
func (c *OpenLarkClient) SendFile(ctx context.Context, target ReplyTarget, name string, data io.Reader, idemKey string) error {
	if err := target.Private(); err != nil {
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
	content, _ := json.Marshal(map[string]string{"file_key": DerefStrPtr(resp.Data.FileKey)})
	var api *APIError
	if _, err = c.sendMessageWithChain(ctx, target, "file", string(content), idemKey); err != nil && !errors.As(err, &api) {
		err = feishuUnreached("send file", err)
	}
	return err
}

func feishuUnreached(what string, err error) error {
	Log("%s: %v", what, err)
	return say.Errorf("没能传到飞书，过一会儿再试")
}

// OpenTurnCard creates a streaming CardKit v1 card and replies with a card ref; if CardKit is unavailable
// (e.g. missing cardkit:card:write scope), it seamlessly falls back to IM Message Reply + Patch.
func (c *OpenLarkClient) OpenTurnCard(ctx context.Context, target ReplyTarget, snap TurnCardSnapshot, opts TurnCardOptions) (TurnCardSession, error) {
	if err := target.Private(); err != nil {
		return nil, err
	}
	if opts.LoadingImageKey == "" && snap.State == TurnStateRunning {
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

	card := BuildTurnCard(snap, opts)
	cardJSON, err := CardJSON(card)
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
		if cardID := strings.TrimSpace(DerefStrPtr(createResp.Data.CardId)); cardID != "" {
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
					lastStructSig: TurnSnapshotStructSig(snap),
					lastBodyMD:    BuildTurnBodyMarkdown(snap, opts),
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
func (c *OpenLarkClient) ReopenTurnCard(target ReplyTarget, cardID, messageID string, age time.Duration) TurnCardSession {
	if cardID == "" {
		return &patchTurnCardSession{client: c, target: target, messageID: messageID}
	}
	return &cardKitTurnSession{client: c, target: target, cardID: cardID, messageID: messageID, seq: int(age / (10 * time.Millisecond))}
}

func (c *OpenLarkClient) updateCardElementContent(ctx context.Context, cardID, elementID, content string, seq int, uuid string) error {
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

func (c *OpenLarkClient) updateCardFull(ctx context.Context, cardID, cardJSON string, seq int, uuid string) error {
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
	client    *OpenLarkClient
	target    ReplyTarget
	cardID    string
	messageID string

	mu            sync.Mutex
	seq           int
	lastStructSig string
	lastBodyMD    string
}

func (s *cardKitTurnSession) MessageID() string { return s.messageID }
func (s *cardKitTurnSession) CardID() string    { return s.cardID }

func (s *cardKitTurnSession) Update(ctx context.Context, snap TurnCardSnapshot, opts TurnCardOptions) error {
	if err := s.target.Private(); err != nil {
		return err
	}
	sig := TurnSnapshotStructSig(snap)
	bodyMD := BuildTurnBodyMarkdown(snap, opts)

	s.mu.Lock()
	useFastPath := snap.State == TurnStateRunning && s.lastStructSig != "" && sig == s.lastStructSig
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

	card := BuildTurnCard(snap, opts)
	cardJSON, err := CardJSON(card)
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
	client    *OpenLarkClient
	target    ReplyTarget
	messageID string

	mu       sync.Mutex
	lastJSON string
}

func (s *patchTurnCardSession) MessageID() string { return s.messageID }
func (s *patchTurnCardSession) CardID() string    { return "" }

func (s *patchTurnCardSession) Update(ctx context.Context, snap TurnCardSnapshot, opts TurnCardOptions) error {
	if err := s.target.Private(); err != nil {
		return err
	}
	card := BuildTurnCard(snap, opts)
	cardJSON, err := CardJSON(card)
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
func (c *OpenLarkClient) SendReplyCards(ctx context.Context, target ReplyTarget, cards []map[string]any, idemKey string) (string, error) {
	if len(cards) == 0 {
		return "", nil
	}
	cur := target
	var lastMsgID string
	for i, card := range cards {
		if i < len(target.There) {
			lastMsgID = target.There[i]
			cur.ChainAnchorID = lastMsgID
			continue
		}
		cardJSON, err := CardJSON(card)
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
			if i > 0 {
				err = partly{err}
			}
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
func (c *OpenLarkClient) SendInteractiveCard(ctx context.Context, target ReplyTarget, card map[string]any, idemKey string) (string, error) {
	cardJSON, err := CardJSON(card)
	if err != nil {
		return "", err
	}
	return c.sendMessageWithChain(ctx, target, "interactive", cardJSON, idemKey)
}

// PatchCard replaces an existing interactive card message payload in place.
func (c *OpenLarkClient) PatchCard(ctx context.Context, target ReplyTarget, messageID string, card map[string]any) error {
	if err := target.Private(); err != nil {
		return err
	}
	cardJSON, err := CardJSON(card)
	if err != nil {
		return err
	}
	return c.patchCardJSON(ctx, messageID, cardJSON)
}

func (c *OpenLarkClient) patchCardJSON(ctx context.Context, messageID, cardJSON string) error {
	if !IsValidMessageID(messageID) {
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
func (c *OpenLarkClient) AddStatusReaction(ctx context.Context, messageID string, state ReactionState) (string, error) {
	emoji := feishuStatusEmoji(state)
	if emoji == "" || !IsValidMessageID(messageID) {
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
			return DerefStrPtr(resp.Data.ReactionId), nil
		}
		return "", nil
	})
}

// RemoveReaction deletes a bot-owned reaction_id from messageID.
func (c *OpenLarkClient) RemoveReaction(ctx context.Context, messageID, reactionID string) error {
	if !IsValidMessageID(messageID) || strings.TrimSpace(reactionID) == "" {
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

// TestRequest describes optional override credentials for POST /api/v1/channels/feishu/test.
type TestRequest struct {
	Brand     string `json:"brand,omitempty"`
	AppID     string `json:"app_id,omitempty"`
	AppSecret string `json:"app_secret,omitempty"`
}

// TestResult is returned by POST /api/v1/channels/feishu/test.
type TestResult struct {
	OK        bool   `json:"ok"`
	Brand     string `json:"brand"`
	BotName   string `json:"bot_name,omitempty"`
	BotOpenID string `json:"bot_open_id,omitempty"`
	Error     string `json:"error,omitempty"`
	Hint      string `json:"hint,omitempty"`
	Code      int    `json:"code,omitempty"`
}

func MapErrorHint(code int, msg string) string {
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

func MentionsBot(mentions []*larkim.MentionEvent, botOpenID string) bool {
	if len(mentions) == 0 {
		return false
	}
	for _, m := range mentions {
		if m != nil && m.Id != nil && botOpenID != "" && strings.TrimSpace(DerefStrPtr(m.Id.OpenId)) == botOpenID {
			return true
		}
	}
	return false
}

const (
	DefaultCardActionSyncBudget = 2500 * time.Millisecond
	CardActionAsyncTimeout      = time.Minute // what was picked may wait for a device, see waitForReturn
)
