package feishu

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const (
	ConfigKey           = "feishu_config"
	AppSecretVaultKey   = "feishu_app_secret"
	PlaceholderCardText = "[机器人交互卡片]"
)

var (
	MentionPrefixRe = regexp.MustCompile(`^(?:@_user_\d+\s*)+`)
)

type Message struct {
	MessageID string `json:"message_id"`
	ChatID    string `json:"chat_id"`
	ParentID  string `json:"parent_id,omitempty"`
	RootID    string `json:"root_id,omitempty"`
	ThreadID  string `json:"thread_id,omitempty"` // the topic it is in, or that somebody opened on it
	SenderID  string `json:"sender_id"`
	Sender    string `json:"sender_name,omitempty"`
	MsgType   string `json:"msg_type"` // "text" | "audio" | ...
	Content   string `json:"content"`
	CreatedAt string `json:"created_at,omitempty"`
}

type Mention struct {
	ID   json.RawMessage `json:"id"` // lark-cli gives the open_id itself, Feishu wraps it
	Name string          `json:"name"`
	Key  string          `json:"key"` // what stands for it in the text
}

func (m Mention) OpenID() string {
	var id string
	if json.Unmarshal(m.ID, &id) != nil {
		var wrapped struct {
			OpenID string `json:"open_id"`
		}
		_ = json.Unmarshal(m.ID, &wrapped)
		id = wrapped.OpenID
	}
	return id
}

// ErrSearchNeedsChat is what a connection says that cannot search across chats.
var ErrSearchNeedsChat = errors.New("search needs a chat_id")

// NotSearched tells the model so. As an error it would look like a missing permission,
// as an empty result like nothing found.
func NotSearched() map[string]any {
	return map[string]any{
		"searched": false,
		"note":     "没有搜。当前的飞书连接没有跨会话搜索能力，不能据此说没找到，也不是缺权限，不用申请。带上 chat_id 再调用一次，会搜那个会话最近 50 条消息。不知道是哪个会话就问本人，请他给出会话 ID（oc_ 开头）。",
	}
}

// Client abstracts live IM API calls (never cached into Hub SQLite).
type Client interface {
	GetMessage(ctx context.Context, msgID string) (Message, error)
	ListRecentMessages(ctx context.Context, chatID string, limit int) (msgs []Message, coverage string, err error)
	SearchMessages(ctx context.Context, query string, limit int) (msgs []Message, coverage string, err error)
	// ReplyMessage is for private messages, like all that sends but PostGroup.
	ReplyMessage(ctx context.Context, to ReplyTarget, text string) error
}

// HTTPClient talks to a Feishu-compatible HTTP endpoint (or deterministic Mock Feishu server in G23-G25).
type HTTPClient struct {
	BaseURL string
	Token   string
	Client  *http.Client
}

func (c *HTTPClient) httpClient() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return &http.Client{Timeout: 8 * time.Second}
}

func (c *HTTPClient) getJSON(ctx context.Context, path string, out any) error {
	url := strings.TrimRight(c.BaseURL, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("feishu HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return json.Unmarshal(raw, out)
}

func (c *HTTPClient) GetMessage(ctx context.Context, msgID string) (Message, error) {
	var msg Message
	if err := c.getJSON(ctx, "/im/v1/messages/"+msgID, &msg); err != nil {
		return Message{}, err
	}
	return msg, nil
}

func (c *HTTPClient) ListRecentMessages(ctx context.Context, chatID string, limit int) ([]Message, string, error) {
	if limit <= 0 {
		limit = 10
	}
	var resp struct {
		Messages []Message `json:"messages"`
		Coverage string    `json:"coverage"`
	}
	path := fmt.Sprintf("/im/v1/messages?chat_id=%s&limit=%d", chatID, limit)
	if err := c.getJSON(ctx, path, &resp); err != nil {
		return nil, "unavailable", err
	}
	cov := resp.Coverage
	if cov == "" {
		cov = fmt.Sprintf("live:%d_messages", len(resp.Messages))
	}
	return resp.Messages, cov, nil
}

func (c *HTTPClient) SearchMessages(ctx context.Context, query string, limit int) ([]Message, string, error) {
	if limit <= 0 {
		limit = 10
	}
	var resp struct {
		Messages []Message `json:"messages"`
		Coverage string    `json:"coverage"`
	}
	path := fmt.Sprintf("/im/v1/messages/search?q=%s&limit=%d", strings.ReplaceAll(query, " ", "+"), limit)
	if err := c.getJSON(ctx, path, &resp); err != nil {
		return nil, "unavailable", err
	}
	cov := resp.Coverage
	if cov == "" {
		cov = fmt.Sprintf("live_search:%d_hits", len(resp.Messages))
	}
	return resp.Messages, cov, nil
}

func (c *HTTPClient) ReplyMessage(ctx context.Context, to ReplyTarget, text string) error {
	if err := to.Private(); err != nil {
		return err
	}
	return c.sendText(ctx, to.ChatID, to.OriginMessageID, text)
}

func (c *HTTPClient) sendText(ctx context.Context, chatID, replyToMsgID, text string) error {
	url := strings.TrimRight(c.BaseURL, "/") + "/im/v1/messages/reply"
	b, _ := json.Marshal(map[string]any{
		"chat_id":         chatID,
		"reply_to_msg_id": replyToMsgID,
		"text":            text,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("feishu reply HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

func (c *HTTPClient) GroupNames(ctx context.Context) (map[string]string, error) {
	var resp struct {
		Items []struct {
			ChatID string `json:"chat_id"`
			Name   string `json:"name"`
		} `json:"items"`
	}
	if err := c.getJSON(ctx, "/im/v1/chats", &resp); err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, chat := range resp.Items {
		names[chat.ChatID] = chat.Name
	}
	return names, nil
}

// LarkCLIClient delegates live Feishu API calls to the authenticated local `lark-cli` binary.
type LarkCLIClient struct {
	BinaryPath string
}

func (c *LarkCLIClient) bin() string {
	if c.BinaryPath != "" {
		return c.BinaryPath
	}
	return "lark-cli"
}

func (c *LarkCLIClient) GetMessage(ctx context.Context, msgID string) (Message, error) {
	cmd := exec.CommandContext(ctx, c.bin(), "api", "GET", "/open-apis/im/v1/messages/"+msgID)
	out, err := cmd.Output()
	if err != nil {
		return Message{}, fmt.Errorf("lark-cli get message: %w", err)
	}
	var msg Message
	msg.MessageID = msgID
	msg.Content = string(out)
	return msg, nil
}

func (c *LarkCLIClient) ListRecentMessages(ctx context.Context, chatID string, limit int) ([]Message, string, error) {
	if limit <= 0 {
		limit = 10
	}
	path := fmt.Sprintf("/open-apis/im/v1/messages?container_id_type=chat&container_id=%s&page_size=%d", chatID, limit)
	cmd := exec.CommandContext(ctx, c.bin(), "api", "GET", path)
	out, err := cmd.Output()
	if err != nil {
		return nil, "unavailable", fmt.Errorf("lark-cli list messages: %w", err)
	}
	var resp struct {
		Data struct {
			Items []struct {
				MessageID string `json:"message_id"`
				ChatID    string `json:"chat_id"`
				ParentID  string `json:"parent_id"`
				MsgType   string `json:"msg_type"`
				Body      struct {
					Content string `json:"content"`
				} `json:"body"`
				Sender struct {
					ID string `json:"id"`
				} `json:"sender"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, "parse_error", err
	}
	msgs := make([]Message, 0, len(resp.Data.Items))
	for _, it := range resp.Data.Items {
		msgs = append(msgs, Message{
			MessageID: it.MessageID,
			ChatID:    it.ChatID,
			ParentID:  it.ParentID,
			SenderID:  it.Sender.ID,
			MsgType:   it.MsgType,
			Content:   it.Body.Content,
		})
	}
	return msgs, fmt.Sprintf("live_lark_cli:%d_messages", len(msgs)), nil
}

func (c *LarkCLIClient) SearchMessages(ctx context.Context, query string, limit int) ([]Message, string, error) {
	if limit <= 0 {
		limit = 10
	}
	cmd := exec.CommandContext(ctx, c.bin(), "im", "+messages-search", "--query", query, "--page-size", fmt.Sprintf("%d", limit))
	out, err := cmd.Output()
	if err != nil {
		return nil, "unavailable", fmt.Errorf("lark-cli search messages: %w", err)
	}
	return []Message{{Content: strings.TrimSpace(string(out))}}, "live_lark_cli_search", nil
}

func (c *LarkCLIClient) ReplyMessage(ctx context.Context, to ReplyTarget, text string) error {
	if err := to.Private(); err != nil {
		return err
	}
	return c.sendText(ctx, to.ChatID, to.OriginMessageID, text)
}

func (c *LarkCLIClient) sendText(ctx context.Context, chatID, replyToMsgID, text string) error {
	args := []string{"im", "+send", "--text", text}
	if replyToMsgID != "" {
		args = append(args, "--reply-to", replyToMsgID)
	} else if chatID != "" {
		args = append(args, "--chat-id", chatID)
	}
	cmd := exec.CommandContext(ctx, c.bin(), args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("lark-cli reply: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// GetBotOpenID asks lark-cli and not the settings: the same bot has another
// number in every app, and the saved one may come from another connection.
func (c *LarkCLIClient) GetBotOpenID(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, c.bin(), "api", "GET", "/open-apis/bot/v3/info", "--as", "bot").Output()
	if err != nil {
		return "", fmt.Errorf("lark-cli bot info: %w", err)
	}
	type bot struct {
		OpenID string `json:"open_id"`
	}
	var info struct {
		Data bot `json:"data"`
		Bot  bot `json:"bot"` // as Feishu itself answers
	}
	if err := json.Unmarshal(out, &info); err != nil {
		return "", fmt.Errorf("lark-cli bot info: %w", err)
	}
	return cmp.Or(info.Data.OpenID, info.Bot.OpenID), nil
}

type RuntimeStatus struct {
	Running      bool   `json:"running"`
	Configured   bool   `json:"configured"`
	Mode         string `json:"mode"`
	Brand        string `json:"brand,omitempty"`
	DisplayName  string `json:"display_name,omitempty"`
	AppID        string `json:"app_id,omitempty"`
	OwnerOpenID  string `json:"owner_open_id,omitempty"`
	BotOpenID    string `json:"bot_open_id,omitempty"`
	HasAppSecret bool   `json:"has_app_secret"`
	LastError    string `json:"last_error,omitempty"`
	StartedAt    string `json:"started_at,omitempty"`
	ScopesJSON   string `json:"scopes_json,omitempty"`
	// Without the owner's account nobody gets a private answer, the owner included.
	NeedsOwner bool `json:"needs_owner,omitempty"`
	// Nameless is why the bot does not know whether it was mentioned in a group.
	Nameless string `json:"nameless,omitempty"`
	// Lacks is what the main bot was not made with.
	Lacks []string `json:"lacks,omitempty"`
	// RefusedDM is filled in only for the owner's own page.
	RefusedDM *RefusedDM `json:"refused_dm,omitempty"`
}

// ParseRecallLine extracts a recalled message_id from either nested v2 or flat payloads.
func ParseRecallLine(line string) (string, bool) {
	line = strings.TrimSpace(line)
	if line == "" {
		return "", false
	}
	var raw struct {
		MessageID string `json:"message_id"`
		Event     *struct {
			MessageID string `json:"message_id"`
			Message   struct {
				MessageID string `json:"message_id"`
			} `json:"message"`
		} `json:"event"`
	}
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return "", false
	}
	if raw.Event != nil {
		if raw.Event.MessageID != "" {
			return raw.Event.MessageID, true
		}
		if raw.Event.Message.MessageID != "" {
			return raw.Event.Message.MessageID, true
		}
	}
	if raw.MessageID != "" {
		return raw.MessageID, true
	}
	return "", false
}

func ExtractContentText(msgType, content string) string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return ""
	}
	// CardKit downgrade readbacks can be typed as post rather than interactive.
	if strings.HasPrefix(trimmed, "{") && strings.Contains(trimmed, "请升级至最新版本客户端") {
		var card struct {
			Elements []json.RawMessage `json:"elements"`
		}
		if json.Unmarshal([]byte(trimmed), &card) == nil && len(card.Elements) > 0 {
			return PlaceholderCardText
		}
	}
	if msgType == "interactive" {
		if strings.Contains(trimmed, "请升级至最新版本客户端") {
			return PlaceholderCardText
		}
		if strings.HasPrefix(trimmed, "{") {
			var obj map[string]any
			if json.Unmarshal([]byte(trimmed), &obj) == nil {
				if title, ok := obj["title"].(string); ok && strings.TrimSpace(title) != "" {
					if strings.Contains(title, "请升级至最新版本客户端") {
						return PlaceholderCardText
					}
					return strings.TrimSpace(title)
				}
			}
		}
		return PlaceholderCardText
	}
	if strings.HasPrefix(trimmed, "{") {
		var obj map[string]any
		if json.Unmarshal([]byte(trimmed), &obj) == nil {
			if txt, ok := obj["text"].(string); ok {
				return txt
			}
			if msgType == "post" {
				if parts := collectPostText(obj); len(parts) > 0 {
					return strings.TrimSpace(strings.Join(parts, ""))
				}
			}
		}
	}
	return trimmed
}

func CommandFields(msgType, text string) []string {
	if msgType != "" && msgType != "text" {
		return nil
	}
	clean := MentionPrefixRe.ReplaceAllString(strings.TrimSpace(text), "")
	if !strings.HasPrefix(clean, "/") {
		return nil
	}
	fields := strings.Fields(clean)
	fields[0] = strings.ToLower(fields[0])
	switch fields[0] {
	case "/process", "/thinking", "/stop", "/status", "/help":
		return fields
	}
	return nil
}

func collectPostText(node any) []string {
	var out []string
	switch v := node.(type) {
	case map[string]any:
		switch v["tag"] {
		case "text", "a", "code_block", "md":
			if txt, ok := v["text"].(string); ok && txt != "" {
				out = append(out, txt)
			}
		case "at":
			if id, _ := v["user_id"].(string); feishuNumberRe.MatchString(id) {
				out = append(out, id+" ") // its name is told besides
			} else if name, _ := v["user_name"].(string); name != "" {
				out = append(out, "@"+name+" ")
			}
		}
		if title, ok := v["title"].(string); ok && title != "" {
			out = append(out, title+"\n")
		}
		if content, ok := v["content"].([]any); ok {
			out = append(out, collectPostText(content)...)
		}
	case []any:
		for _, elem := range v {
			out = append(out, collectPostText(elem)...)
			if _, line := elem.([]any); line {
				out = append(out, "\n")
			}
		}
	}
	return out
}
