package hub

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

const (
	feishuConfigKey           = "feishu_config"
	feishuAppSecretVaultKey   = "feishu_app_secret"
	feishuPlaceholderCardText = "[机器人交互卡片]"
)

var (
	feishuMentionPrefixRe = regexp.MustCompile(`^(?:@_user_\d+\s*)+`)
)

type FeishuMessage struct {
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

type FeishuInboundEvent struct {
	sentAt            time.Time // trusted SDK creation time, retained only while waiting for the accompanying words
	firstPart         time.Time
	afterMissingFiles bool
	resources         []messageResource
	bot               *botConnection
	ownerBinding      string // set only by the authenticated SDK callback
	MessageID         string `json:"message_id"`
	ChatID            string `json:"chat_id"`
	ParentID          string `json:"parent_id,omitempty"`
	RootID            string `json:"root_id,omitempty"` // where the chain of replies began
	ChatType          string `json:"chat_type,omitempty"`
	ThreadID          string `json:"thread_id,omitempty"`
	SenderID          string `json:"sender_id"`
	MsgType           string `json:"msg_type"`
	Text              string `json:"text"`
	IsMention         bool   `json:"is_mention"`

	// mentions is everyone a connector says was mentioned. Whether that includes
	// the bot takes its own number, see ownNumber.
	mentions []feishuMention
}

type feishuMention struct {
	ID   json.RawMessage `json:"id"` // lark-cli gives the open_id itself, Feishu wraps it
	Name string          `json:"name"`
	Key  string          `json:"key"` // what stands for it in the text
}

func (m feishuMention) openID() string {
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

// settleMention tells a mention of the bot from a mention of anybody else.
// lark-cli has already put the bot's name in front of the text.
func (ev *FeishuInboundEvent) settleMention(bot string) {
	if len(ev.mentions) == 0 {
		return
	}
	i := slices.IndexFunc(ev.mentions, func(m feishuMention) bool { return bot != "" && m.openID() == bot })
	ev.IsMention = i >= 0
	if i >= 0 {
		if said, ok := strings.CutPrefix(strings.TrimSpace(ev.Text), "@"+ev.mentions[i].Name+" "); ok {
			ev.Text = said
		}
	}
	names := map[string]string{}
	for j, m := range ev.mentions {
		if names[m.Key] = m.Name; j == i {
			names[m.Key] = ""
		}
	}
	ev.Text = withNames(ev.Text, names)
}

// errSearchNeedsChat is what a connection says that cannot search across chats.
var errSearchNeedsChat = errors.New("search needs a chat_id")

// notSearched tells the model so. As an error it would look like a missing permission,
// as an empty result like nothing found.
func notSearched() map[string]any {
	return map[string]any{
		"searched": false,
		"note":     "没有搜。当前的飞书连接没有跨会话搜索能力，不能据此说没找到，也不是缺权限，不用申请。带上 chat_id 再调用一次，会搜那个会话最近 50 条消息。不知道是哪个会话就问本人，请他给出会话 ID（oc_ 开头）。",
	}
}

// FeishuClient abstracts live IM API calls (never cached into Hub SQLite).
type FeishuClient interface {
	GetMessage(ctx context.Context, msgID string) (FeishuMessage, error)
	ListRecentMessages(ctx context.Context, chatID string, limit int) (msgs []FeishuMessage, coverage string, err error)
	SearchMessages(ctx context.Context, query string, limit int) (msgs []FeishuMessage, coverage string, err error)
	// ReplyMessage is for private messages, like all that sends but postGroup.
	ReplyMessage(ctx context.Context, to FeishuReplyTarget, text string) error
}

// HTTPFeishuClient talks to a Feishu-compatible HTTP endpoint (or deterministic Mock Feishu server in G23-G25).
type HTTPFeishuClient struct {
	BaseURL string
	Token   string
	Client  *http.Client
}

func (c *HTTPFeishuClient) httpClient() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return &http.Client{Timeout: 8 * time.Second}
}

func (c *HTTPFeishuClient) getJSON(ctx context.Context, path string, out any) error {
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

func (c *HTTPFeishuClient) GetMessage(ctx context.Context, msgID string) (FeishuMessage, error) {
	var msg FeishuMessage
	if err := c.getJSON(ctx, "/im/v1/messages/"+msgID, &msg); err != nil {
		return FeishuMessage{}, err
	}
	return msg, nil
}

func (c *HTTPFeishuClient) ListRecentMessages(ctx context.Context, chatID string, limit int) ([]FeishuMessage, string, error) {
	if limit <= 0 {
		limit = 10
	}
	var resp struct {
		Messages []FeishuMessage `json:"messages"`
		Coverage string          `json:"coverage"`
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

func (c *HTTPFeishuClient) SearchMessages(ctx context.Context, query string, limit int) ([]FeishuMessage, string, error) {
	if limit <= 0 {
		limit = 10
	}
	var resp struct {
		Messages []FeishuMessage `json:"messages"`
		Coverage string          `json:"coverage"`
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

func (c *HTTPFeishuClient) ReplyMessage(ctx context.Context, to FeishuReplyTarget, text string) error {
	if err := to.private(); err != nil {
		return err
	}
	return c.sendText(ctx, to.ChatID, to.OriginMessageID, text)
}

func (c *HTTPFeishuClient) sendText(ctx context.Context, chatID, replyToMsgID, text string) error {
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

func (c *HTTPFeishuClient) GroupNames(ctx context.Context) (map[string]string, error) {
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

func (c *LarkCLIClient) GetMessage(ctx context.Context, msgID string) (FeishuMessage, error) {
	cmd := exec.CommandContext(ctx, c.bin(), "api", "GET", "/open-apis/im/v1/messages/"+msgID)
	out, err := cmd.Output()
	if err != nil {
		return FeishuMessage{}, fmt.Errorf("lark-cli get message: %w", err)
	}
	var msg FeishuMessage
	msg.MessageID = msgID
	msg.Content = string(out)
	return msg, nil
}

func (c *LarkCLIClient) ListRecentMessages(ctx context.Context, chatID string, limit int) ([]FeishuMessage, string, error) {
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
	msgs := make([]FeishuMessage, 0, len(resp.Data.Items))
	for _, it := range resp.Data.Items {
		msgs = append(msgs, FeishuMessage{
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

func (c *LarkCLIClient) SearchMessages(ctx context.Context, query string, limit int) ([]FeishuMessage, string, error) {
	if limit <= 0 {
		limit = 10
	}
	cmd := exec.CommandContext(ctx, c.bin(), "im", "+messages-search", "--query", query, "--page-size", fmt.Sprintf("%d", limit))
	out, err := cmd.Output()
	if err != nil {
		return nil, "unavailable", fmt.Errorf("lark-cli search messages: %w", err)
	}
	return []FeishuMessage{{Content: strings.TrimSpace(string(out))}}, "live_lark_cli_search", nil
}

func (c *LarkCLIClient) ReplyMessage(ctx context.Context, to FeishuReplyTarget, text string) error {
	if err := to.private(); err != nil {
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

type FeishuRuntimeStatus struct {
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
	RefusedDM *FeishuRefusedDM `json:"refused_dm,omitempty"`
}

type feishuManager struct {
	healthConnected, healthChecked bool

	bots          map[string]*botConnection
	syncBots      func() // nil while the main bot is not connected
	botSync       sync.Mutex
	mu            sync.Mutex
	cancel        context.CancelFunc
	running       bool
	lastError     string
	startedAt     string
	regBaseURL    string
	regLarkURL    string
	openBaseURL   string
	regHTTPClient *http.Client
	regSessions   map[string]*feishuRegSession
	activeClient  *OpenLarkFeishuClient
	refusedDM     *FeishuRefusedDM
	groupNames    map[string]groupNames           // by bot
	nameless      map[string]string               // by the scope of the bot, see ownNumber
	unmentioned   map[string]map[string]time.Time // messages by where they were said, see waitForMention
	lookEvery     time.Duration                   // set by tests
	lacks         []string                        // of the main bot, see noteLacks
}

func (h *Hub) SetFeishuClient(c FeishuClient) {
	h.mu.Lock()
	h.feishuClient = c
	h.mu.Unlock()
	if h.gateway != nil {
		h.gateway.SetFeishuClient(c)
	}
}

func (h *Hub) getFeishuClient(ctx context.Context) FeishuClient {
	h.mu.Lock()
	c := h.feishuClient
	h.mu.Unlock()
	if c != nil {
		return c
	}
	h.feishuMgr.mu.Lock()
	active := h.feishuMgr.activeClient
	openBase := h.feishuMgr.openBaseURL
	h.feishuMgr.mu.Unlock()
	if active != nil {
		return active
	}
	cfg := h.GetFeishuConfig(ctx)
	if cfg.Mode == "ws" && cfg.AppID != "" && h.vault != nil {
		if sec, _, err := h.vault.GetSecret(ctx, feishuAppSecretVaultKey); err == nil && strings.TrimSpace(sec) != "" {
			cli := NewOpenLarkFeishuClientWithBaseURL(cfg.Brand, cfg.AppID, sec, openBase)
			cli.SetWebBaseURL(webBase(h))
			if cfg.BotOpenID != "" {
				cli.SetBotOpenID(cfg.BotOpenID)
			}
			return cli
		}
	}
	if cfg.Mode == "http" && cfg.BaseURL != "" {
		return &HTTPFeishuClient{BaseURL: cfg.BaseURL}
	}
	return &LarkCLIClient{}
}

func (h *Hub) GetFeishuConfig(ctx context.Context) domain.FeishuConfig {
	cfg, _ := readFeishuConfig(ctx, h)
	return cfg
}

// readFeishuConfig returns the defaults along with an error. Those name no
// owner, so telling who sent a message has to wait until the read succeeds.
func readFeishuConfig(ctx context.Context, h *Hub) (domain.FeishuConfig, error) {
	cfg := domain.FeishuConfig{
		Mode:          "ws",
		Brand:         "feishu",
		ContextWindow: 10,
		DefaultTier:   "workhorse",
	}
	raw, err := h.store.GetSystemState(ctx, feishuConfigKey)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if err == nil && strings.TrimSpace(raw) != "" {
		var saved domain.FeishuConfig
		if err = json.Unmarshal([]byte(raw), &saved); err == nil {
			cfg.Enabled = saved.Enabled
			if saved.Mode != "" {
				cfg.Mode = saved.Mode
			}
			if saved.Brand != "" {
				cfg.Brand = normalizeFeishuBrand(saved.Brand)
			}
			cfg.DisplayName = saved.DisplayName
			cfg.AppID = saved.AppID
			cfg.OwnerOpenID = saved.OwnerOpenID
			cfg.BaseURL = saved.BaseURL
			cfg.BotOpenID = saved.BotOpenID
			if saved.ContextWindow > 0 {
				cfg.ContextWindow = saved.ContextWindow
			}
			if saved.DefaultTier != "" {
				cfg.DefaultTier = saved.DefaultTier
			}
			cfg.AllowedChatIDs = saved.AllowedChatIDs
			cfg.ShowProcess = saved.ShowProcess
			cfg.PrivateNotices = saved.PrivateNotices
			cfg.NoticePreferences = saved.NoticePreferences
		}
	}
	if h.vault != nil {
		cfg.HasAppSecret = h.vault.HasSecret(ctx, feishuAppSecretVaultKey)
	}
	return cfg, err
}

func (h *Hub) UpdateFeishuConfig(ctx context.Context, cfg domain.FeishuConfig) (domain.FeishuConfig, error) {
	return h.SaveFeishuConfigWithSecret(ctx, cfg, "", false)
}

// SaveFeishuConfigWithSecret persists Feishu settings and optionally encrypts AppSecret into Hub Vault.
func (h *Hub) SaveFeishuConfigWithSecret(ctx context.Context, cfg domain.FeishuConfig, appSecret string, startNow bool) (domain.FeishuConfig, error) {
	prev := h.GetFeishuConfig(ctx)
	if cfg.Mode == "" {
		cfg.Mode = "ws"
	}
	if cfg.Mode != "ws" && cfg.Mode != "lark_cli" && cfg.Mode != "http" {
		return domain.FeishuConfig{}, fmt.Errorf("invalid feishu mode %q (ws|lark_cli|http)", cfg.Mode)
	}
	cfg.Brand = normalizeFeishuBrand(cfg.Brand)
	cfg.DisplayName = strings.TrimSpace(cfg.DisplayName)
	cfg.AppID = strings.TrimSpace(cfg.AppID)
	cfg.OwnerOpenID = strings.TrimSpace(cfg.OwnerOpenID)
	cfg.BotOpenID = strings.TrimSpace(cfg.BotOpenID)
	if cfg.ContextWindow <= 0 {
		cfg.ContextWindow = 10
	}
	if cfg.DefaultTier == "" {
		cfg.DefaultTier = "workhorse"
	}
	if cfg.PrivateNotices == nil { // saved by something that does not know the switch
		cfg.PrivateNotices = prev.PrivateNotices
	}
	if cfg.NoticePreferences == nil { // keep preferences when an older client saves other settings
		cfg.NoticePreferences = prev.NoticePreferences
	}
	if err := checkNoticePreferences(cfg.NoticePreferences); err != nil {
		return domain.FeishuConfig{}, err
	}
	if cfg.AppID != prev.AppID {
		if err := mainBotFree(ctx, h, cfg.AppID); err != nil {
			return domain.FeishuConfig{}, err
		}
	}
	secretChanged := false
	if sec := strings.TrimSpace(appSecret); sec != "" {
		if h.vault == nil {
			return domain.FeishuConfig{}, fmt.Errorf("hub vault unavailable for storing feishu app secret")
		}
		if err := h.vault.SetSecret(ctx, feishuAppSecretVaultKey, "channel:feishu", sec); err != nil {
			return domain.FeishuConfig{}, fmt.Errorf("save feishu app secret: %w", err)
		}
		secretChanged = true
	}
	if h.vault != nil {
		cfg.HasAppSecret = h.vault.HasSecret(ctx, feishuAppSecretVaultKey)
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return domain.FeishuConfig{}, err
	}
	if err := h.store.SetSystemState(ctx, feishuConfigKey, string(b)); err != nil {
		return domain.FeishuConfig{}, err
	}
	for _, id := range prev.AllowedChatIDs {
		if !slices.Contains(cfg.AllowedChatIDs, id) {
			if err := silenceGroup(ctx, h, "", id); err != nil {
				feishuLog("群 %s 关掉了，在跑的没停干净: %v", id, err)
			}
		}
	}
	connChanged := secretChanged || prev.Mode != cfg.Mode || prev.Brand != cfg.Brand || prev.AppID != cfg.AppID || prev.BaseURL != cfg.BaseURL
	if startNow || connChanged {
		h.feishuMgr.mu.Lock()
		h.feishuMgr.healthConnected, h.feishuMgr.healthChecked = false, false
		h.feishuMgr.lacks = nil
		h.feishuMgr.activeClient = nil
		h.feishuMgr.mu.Unlock()
	}
	if h.gateway != nil {
		h.gateway.SetFeishuClient(h.getFeishuClient(ctx))
	}
	h.bus.Publish("feishu.updated", cfg)
	if startNow {
		h.StopFeishu(ctx)
		if err := h.StartFeishu(ctx); err != nil {
			return cfg, err
		}
	}
	return cfg, nil
}

// UnbindFeishu stops the Feishu listener, removes AppSecret from Vault, and clears config.
func (h *Hub) UnbindFeishu(ctx context.Context) error {
	h.StopFeishu(ctx)
	if h.vault != nil {
		_ = h.vault.DeleteSecret(ctx, feishuAppSecretVaultKey)
	}
	empty := domain.FeishuConfig{
		Mode:          "ws",
		Brand:         "feishu",
		ContextWindow: 10,
		DefaultTier:   "workhorse",
	}
	b, _ := json.Marshal(empty)
	if err := h.store.SetSystemState(ctx, feishuConfigKey, string(b)); err != nil {
		return err
	}
	h.feishuMgr.mu.Lock()
	h.feishuMgr.lastError = ""
	h.feishuMgr.startedAt = ""
	h.feishuMgr.activeClient = nil
	h.feishuMgr.mu.Unlock()
	if h.gateway != nil {
		h.gateway.SetFeishuClient(h.getFeishuClient(ctx))
	}
	h.bus.Publish("feishu.status", h.FeishuStatus(ctx))
	return nil
}

func (h *Hub) FeishuStatus(ctx context.Context) FeishuRuntimeStatus {
	cfg := h.GetFeishuConfig(ctx)
	configured := false
	switch cfg.Mode {
	case "ws":
		configured = cfg.AppID != "" && cfg.HasAppSecret
	case "http":
		configured = cfg.BaseURL != ""
	case "lark_cli":
		configured = cfg.Enabled
	}
	needsOwner := configured && !feishuKnowsOwner(cfg)
	h.feishuMgr.mu.Lock()
	defer h.feishuMgr.mu.Unlock()
	return FeishuRuntimeStatus{
		Running:      h.feishuMgr.running,
		Configured:   configured,
		Mode:         cfg.Mode,
		Brand:        cfg.Brand,
		DisplayName:  cfg.DisplayName,
		AppID:        cfg.AppID,
		OwnerOpenID:  cfg.OwnerOpenID,
		BotOpenID:    cfg.BotOpenID,
		HasAppSecret: cfg.HasAppSecret,
		LastError:    h.feishuMgr.lastError,
		StartedAt:    h.feishuMgr.startedAt,
		ScopesJSON:   RecommendedFeishuScopesJSON(),
		NeedsOwner:   needsOwner,
		Nameless:     h.feishuMgr.nameless[""],
		Lacks:        h.feishuMgr.lacks,
	}
}

// AutoStartFeishu resumes the configured Feishu connector on Hub startup if enabled and ready.
// Returns (false, mode, nil) quietly when disabled or missing required credentials.
func (h *Hub) AutoStartFeishu(ctx context.Context) (started bool, mode string, err error) {
	cfg := h.GetFeishuConfig(ctx)
	mode = cfg.Mode
	if !cfg.Enabled {
		return false, mode, nil
	}
	switch mode {
	case "ws":
		if strings.TrimSpace(cfg.AppID) == "" || !cfg.HasAppSecret {
			return false, mode, nil
		}
	case "http":
		if strings.TrimSpace(cfg.BaseURL) == "" {
			return false, mode, nil
		}
	case "lark_cli":
		// enabled already verified above
	default:
		return false, mode, nil
	}
	if err := h.StartFeishu(ctx); err != nil {
		return false, mode, err
	}
	return true, mode, nil
}

func (h *Hub) StartFeishu(ctx context.Context) error {
	cfg := h.GetFeishuConfig(ctx)
	if !feishuKnowsOwner(cfg) {
		feishuLog("没填本人的飞书账号，所有私聊、指令和卡片按钮都不会响应。请到网页「渠道」页填写。")
	}
	if cfg.Mode == "ws" {
		if cfg.AppID == "" {
			err := say.Errorf("尚未配置飞书 App ID，请先扫码一键创建或手动填写")
			h.recordFeishuConsumeError(true, err)
			return err
		}
		if h.vault == nil {
			err := say.Errorf("Hub Vault 不可用，无法读取飞书 App Secret")
			h.recordFeishuConsumeError(true, err)
			return err
		}
		secret, _, err := h.vault.GetSecret(ctx, feishuAppSecretVaultKey)
		if err != nil || strings.TrimSpace(secret) == "" {
			msgErr := say.Errorf("未在 vault 中找到飞书 App Secret，请重新填写或扫码创建")
			h.recordFeishuConsumeError(true, msgErr)
			return msgErr
		}
		h.feishuMgr.mu.Lock()
		if h.feishuMgr.cancel != nil {
			h.feishuMgr.cancel()
		}
		openBase := h.feishuMgr.openBaseURL
		activeCli := NewOpenLarkFeishuClientWithBaseURL(cfg.Brand, cfg.AppID, secret, openBase)
		activeCli.SetWebBaseURL(webBase(h))
		if cfg.BotOpenID != "" {
			activeCli.SetBotOpenID(cfg.BotOpenID)
		}
		subCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		h.feishuMgr.cancel = cancel
		h.feishuMgr.running = true
		h.feishuMgr.lastError = ""
		h.feishuMgr.startedAt = h.now().Format(time.RFC3339)
		h.feishuMgr.healthConnected, h.feishuMgr.healthChecked = false, false
		h.feishuMgr.lacks = nil
		h.feishuMgr.activeClient = activeCli
		h.feishuMgr.mu.Unlock()
		if h.gateway != nil {
			h.gateway.SetFeishuClient(activeCli)
		}

		h.StartOutboxWorker(subCtx)
		go h.runBotWS(subCtx, cfg, secret, activeCli, nil)
		openBots(subCtx, h)
		h.bus.Publish("feishu.status", h.FeishuStatus(ctx))
		return nil
	}
	if cfg.Mode == "http" {
		h.feishuMgr.mu.Lock()
		if h.feishuMgr.cancel != nil {
			h.feishuMgr.cancel()
		}
		subCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		h.feishuMgr.cancel = cancel
		h.feishuMgr.running = true
		h.feishuMgr.lastError = ""
		h.feishuMgr.startedAt = h.now().Format(time.RFC3339)
		h.feishuMgr.mu.Unlock()
		h.StartOutboxWorker(subCtx)
		openBots(subCtx, h)
		h.bus.Publish("feishu.status", h.FeishuStatus(ctx))
		return nil
	}
	h.feishuMgr.mu.Lock()
	if h.feishuMgr.running {
		h.feishuMgr.mu.Unlock()
		return nil
	}
	subCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	h.feishuMgr.cancel = cancel
	h.feishuMgr.running = true
	h.feishuMgr.lastError = ""
	h.feishuMgr.startedAt = h.now().Format(time.RFC3339)
	h.feishuMgr.mu.Unlock()

	h.StartOutboxWorker(subCtx)
	go h.consumeLarkEvents(subCtx, "im.message.receive_v1")
	go h.consumeLarkEvents(subCtx, "im.message.recalled_v1")
	openBots(subCtx, h)
	h.bus.Publish("feishu.status", h.FeishuStatus(ctx))
	return nil
}

func (h *Hub) StopFeishu(ctx context.Context) {
	h.feishuMgr.mu.Lock()
	if h.feishuMgr.cancel != nil {
		h.feishuMgr.cancel()
		h.feishuMgr.cancel = nil
	}
	h.feishuMgr.running = false
	h.feishuMgr.bots, h.feishuMgr.syncBots = nil, nil
	h.feishuMgr.activeClient = nil
	h.feishuMgr.mu.Unlock()
	h.groups.halt()
	if h.feishuLive != nil {
		h.feishuLive.Stop()
	}
	h.StopOutboxWorker()
	h.bus.Publish("feishu.status", h.FeishuStatus(ctx))
}

func (h *Hub) consumeLarkEvents(ctx context.Context, eventKey string) {
	cmd := exec.CommandContext(ctx, "lark-cli", "event", "consume", eventKey)
	isPrimary := eventKey == "im.message.receive_v1"
	// lark-cli event consume treats stdin EOF as a graceful shutdown signal for unbounded runs;
	// keep stdin open until ctx is cancelled, then close it so the child exits cleanly.
	stdin, stdinErr := cmd.StdinPipe()
	if stdinErr == nil {
		go func() {
			<-ctx.Done()
			_ = stdin.Close()
		}()
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		if stdin != nil {
			_ = stdin.Close()
		}
		h.recordFeishuConsumeError(isPrimary, err)
		return
	}
	if err := cmd.Start(); err != nil {
		if stdin != nil {
			_ = stdin.Close()
		}
		h.recordFeishuConsumeError(isPrimary, err)
		return
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	botID := ""
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if eventKey == "im.message.recalled_v1" {
			if msgID, ok := ParseFeishuRecallLine(line); ok {
				_, _ = h.HandleFeishuRecall(ctx, msgID)
			}
			continue
		}
		if ev, ok := ParseFeishuInboundLine(line); ok {
			if len(ev.mentions) > 0 && botID == "" {
				botID = ownNumber(ctx, h, nil, "", (&LarkCLIClient{}).GetBotOpenID)
			}
			ev.settleMention(botID)
			_, _, _ = hearFeishu(ctx, h, ev)
		}
	}
	waitErr := cmd.Wait()
	if stdin != nil {
		_ = stdin.Close()
	}
	if waitErr != nil && ctx.Err() == nil {
		h.recordFeishuConsumeError(isPrimary, waitErr)
	}
}

func (h *Hub) recordFeishuConsumeError(isPrimary bool, err error) {
	h.feishuMgr.mu.Lock()
	defer h.feishuMgr.mu.Unlock()
	if isPrimary {
		h.feishuMgr.lastError = err.Error()
		h.feishuMgr.running = false
	} else if h.feishuMgr.lastError == "" {
		// Note: lark-cli 1.0.99 does not register im.message.recalled_v1 in `event list --domain im`;
		// record the error without falsely marking the primary receive stream down.
		h.feishuMgr.lastError = "recall stream: " + err.Error()
	}
}

// ParseFeishuInboundLine parses one NDJSON line emitted by either:
//  1. Raw Feishu v2 webhook/event envelope (event.message.*, event.sender.sender_id.open_id, JSON content string)
//  2. Flattened `lark-cli event consume im.message.receive_v1` output (message_id, message_type, reply_to, sender_id, content, mentions)
//  3. Legacy flat FeishuInboundEvent JSON (message_id, msg_type, parent_id, sender_id, text, is_mention)
func ParseFeishuInboundLine(line string) (FeishuInboundEvent, bool) {
	line = strings.TrimSpace(line)
	if line == "" {
		return FeishuInboundEvent{}, false
	}
	var raw struct {
		// Raw Feishu V2 nested envelope
		Event *struct {
			Sender struct {
				SenderType string `json:"sender_type"`
				SenderID   struct {
					OpenID  string `json:"open_id"`
					UserID  string `json:"user_id"`
					UnionID string `json:"union_id"`
				} `json:"sender_id"`
			} `json:"sender"`
			Message struct {
				MessageID   string          `json:"message_id"`
				ChatID      string          `json:"chat_id"`
				ChatType    string          `json:"chat_type"`
				ThreadID    string          `json:"thread_id"`
				ParentID    string          `json:"parent_id"`
				RootID      string          `json:"root_id"`
				MessageType string          `json:"message_type"`
				MsgType     string          `json:"msg_type"`
				Content     string          `json:"content"`
				Mentions    []feishuMention `json:"mentions"`
			} `json:"message"`
		} `json:"event"`

		// Flattened lark-cli / legacy flat fields
		MessageID   string          `json:"message_id"`
		ID          string          `json:"id"`
		ChatID      string          `json:"chat_id"`
		ChatType    string          `json:"chat_type"`
		ThreadID    string          `json:"thread_id"`
		ParentID    string          `json:"parent_id"`
		ReplyTo     string          `json:"reply_to"`
		RootID      string          `json:"root_id"`
		SenderID    string          `json:"sender_id"`
		SenderType  string          `json:"sender_type"`
		MsgType     string          `json:"msg_type"`
		MessageType string          `json:"message_type"`
		Content     string          `json:"content"`
		Text        string          `json:"text"`
		IsMention   bool            `json:"is_mention"`
		Mentions    []feishuMention `json:"mentions"`
	}
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return FeishuInboundEvent{}, false
	}

	if raw.Event != nil && raw.Event.Message.MessageID != "" {
		if strings.EqualFold(raw.Event.Sender.SenderType, "bot") {
			return FeishuInboundEvent{}, false
		}
		m := raw.Event.Message
		msgType := m.MessageType
		if msgType == "" {
			msgType = m.MsgType
		}
		parentID := m.ParentID
		if parentID == "" {
			parentID = m.RootID
		}
		senderID := raw.Event.Sender.SenderID.OpenID
		if senderID == "" {
			senderID = raw.Event.Sender.SenderID.UserID
		}
		if senderID == "" {
			senderID = raw.Event.Sender.SenderID.UnionID
		}
		return FeishuInboundEvent{
			MessageID: m.MessageID,
			ChatID:    m.ChatID,
			ParentID:  parentID,
			RootID:    m.RootID,
			ChatType:  strings.ToLower(strings.TrimSpace(m.ChatType)),
			ThreadID:  strings.TrimSpace(m.ThreadID),
			SenderID:  senderID,
			MsgType:   msgType,
			Text:      extractFeishuContentText(msgType, m.Content),
			mentions:  m.Mentions,
		}, true
	}

	msgID := raw.MessageID
	if msgID == "" {
		msgID = raw.ID
	}
	if msgID == "" || strings.EqualFold(raw.SenderType, "bot") {
		return FeishuInboundEvent{}, false
	}
	msgType := raw.MsgType
	if msgType == "" {
		msgType = raw.MessageType
	}
	parentID := raw.ParentID
	if parentID == "" {
		parentID = raw.ReplyTo
	}
	if parentID == "" {
		parentID = raw.RootID
	}
	text := raw.Text
	if text == "" && raw.Content != "" {
		text = extractFeishuContentText(msgType, raw.Content)
	}
	return FeishuInboundEvent{
		MessageID: msgID,
		ChatID:    raw.ChatID,
		ParentID:  parentID,
		RootID:    raw.RootID,
		ChatType:  strings.ToLower(strings.TrimSpace(raw.ChatType)),
		ThreadID:  strings.TrimSpace(raw.ThreadID),
		SenderID:  raw.SenderID,
		MsgType:   msgType,
		Text:      text,
		IsMention: raw.IsMention,
		mentions:  raw.Mentions,
	}, true
}

// ParseFeishuRecallLine extracts a recalled message_id from either nested v2 or flat payloads.
func ParseFeishuRecallLine(line string) (string, bool) {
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

func extractFeishuContentText(msgType, content string) string {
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
			return feishuPlaceholderCardText
		}
	}
	if msgType == "interactive" {
		if strings.Contains(trimmed, "请升级至最新版本客户端") {
			return feishuPlaceholderCardText
		}
		if strings.HasPrefix(trimmed, "{") {
			var obj map[string]any
			if json.Unmarshal([]byte(trimmed), &obj) == nil {
				if title, ok := obj["title"].(string); ok && strings.TrimSpace(title) != "" {
					if strings.Contains(title, "请升级至最新版本客户端") {
						return feishuPlaceholderCardText
					}
					return strings.TrimSpace(title)
				}
			}
		}
		return feishuPlaceholderCardText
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

func feishuCommandFields(msgType, text string) []string {
	if msgType != "" && msgType != "text" {
		return nil
	}
	clean := feishuMentionPrefixRe.ReplaceAllString(strings.TrimSpace(text), "")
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

// tryHandleFeishuSlashCommand returns what to answer, or "" if ev is no command.
func (h *Hub) tryHandleFeishuSlashCommand(ctx context.Context, ev FeishuInboundEvent, cfg domain.FeishuConfig) (replyMD string, failure error) {
	fields := feishuCommandFields(ev.MsgType, ev.Text)
	if len(fields) == 0 {
		return "", nil
	}
	cmd := fields[0]
	arg := ""
	if len(fields) > 1 {
		arg = strings.ToLower(strings.TrimSpace(fields[1]))
	}
	if ev.bot != nil { // what he sets holds for all of his bots
		if cfg, failure = readFeishuConfig(ctx, h); failure != nil {
			return say.T("没读到设置，这次没有处理，请再发一次"), failure
		}
	}

	switch cmd {
	case "/process", "/thinking":
		switch arg {
		case "":
			if cfg.ShowProcessEnabled() {
				replyMD = say.T("当前过程显示状态：**开启（显示思考与工具过程）**\n使用 `/process on` 或 `/process off` 切换。")
			} else {
				replyMD = say.T("当前过程显示状态：**关闭（做的时候只用表情示意，做完只发结论）**\n使用 `/process on` 或 `/process off` 切换。")
			}
		case "on", "true", "1", "yes", "开", "开启":
			on := true
			cfg.ShowProcess = &on
			if _, err := h.SaveFeishuConfigWithSecret(ctx, cfg, "", false); err != nil {
				replyMD, failure = say.T("没保存成：%s", failureReason(ctx, h, err)), err
			} else {
				replyMD = say.T("已**开启**过程显示：从你的下一条消息开始生效，正在进行的任务保持原来的显示方式。")
			}
		case "off", "false", "0", "no", "关", "关闭":
			off := false
			cfg.ShowProcess = &off
			if _, err := h.SaveFeishuConfigWithSecret(ctx, cfg, "", false); err != nil {
				replyMD, failure = say.T("没保存成：%s", failureReason(ctx, h, err)), err
			} else {
				replyMD = say.T("已**关闭**过程显示：从你的下一条消息开始生效，正在进行的任务保持原来的显示方式。")
			}
		default:
			replyMD = say.T("未识别的参数。请使用 `/process`、`/process on` 或 `/process off`。")
		}

	case "/stop": // the owner's own goes to stopCommand
		replyMD = say.T("请在本人私聊中控制任务。")

	case "/status":
		st := h.FeishuStatus(ctx)
		nodes, _ := h.store.ListNodes(ctx)
		online := 0
		for _, n := range nodes {
			if h.nodes.IsOnline(n.ID) {
				online++
			}
		}
		procText := say.T("关闭（简洁结果卡片）")
		if cfg.ShowProcessEnabled() {
			procText = say.T("开启（流式过程卡片）")
		}
		wsText := say.T("已停止")
		if st.Running {
			wsText = say.T("运行中")
		}
		replyMD = say.T("**Alex 飞书状态**\n- 连接状态：%s\n- 过程显示：%s\n- 在线设备：%d/%d\n- 默认档位：`%s`", wsText, procText, online, len(nodes), cfg.DefaultTier)

	case "/help":
		replyMD = say.T("**可用指令**\n- `/process [on|off]`：查看或切换过程卡片显示\n- `/status`：查看连接、设备与默认档位状态\n- `/stop`：停止当前正在执行的任务\n- `/new`：新开一条对话，后面可以直接写要做的事\n- `/help`：显示本帮助信息")
	}
	return replyMD, failure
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

// HandleFeishuInbound takes a message in, waits for what comes of it and has
// answered under it by then.
func (h *Hub) HandleFeishuInbound(ctx context.Context, ev FeishuInboundEvent) (SendResult, error) {
	t, refused, err := hearFeishu(ctx, h, ev)
	if t == nil {
		return refused, err
	}
	<-t.done
	return t.res, ctx.Err()
}

// hearFeishu takes a message in. Feishu sends it again when it hears nothing for
// three seconds, so whatever may take longer happens afterwards. It fails only
// when the message could not be kept, so that Feishu delivers it again. A message
// that is not for Alex, or a second copy, comes to nothing.
func hearFeishu(ctx context.Context, h *Hub, ev FeishuInboundEvent) (*feishuTaken, SendResult, error) {
	bot := ev.bot
	ev.ChatType = strings.ToLower(strings.TrimSpace(ev.ChatType))
	ev.ChatID = strings.TrimSpace(ev.ChatID)
	ev.ThreadID = strings.TrimSpace(ev.ThreadID)
	main, err := readFeishuConfig(ctx, h)
	cfg := bot.settings(main)
	if err != nil {
		feishuLog("没读到飞书配置，消息 %s 没有处理: %v", ev.MessageID, err)
		return nil, SendResult{}, err
	}
	// Topic groups, and any chat type Feishu adds later, follow the group rule.
	if ev.ChatType != "p2p" {
		silent, err := hearGroup(ctx, h, main, ev)
		if err != nil {
			feishuLog("群 %s 里的消息 %s 没登记上，没有处理: %v", ev.ChatID, ev.MessageID, err)
		}
		return nil, SendResult{RouteAction: "group", RouteReason: silent}, err
	}
	if bot != nil && (!h.checkBot(bot.scope, bot) || ev.MessageID == "" || ev.ChatID == "" || bot.cfg.OwnerOpenID != ev.SenderID) {
		return nil, SendResult{RouteReason: "bot scope mismatch"}, nil
	}
	if reason := refuseFeishu(ctx, h, cfg, ev); reason != "" {
		return nil, SendResult{RouteReason: reason}, nil
	}
	if ev.sentAt.IsZero() {
		ev.sentAt = h.now()
	}
	// Keep an unreadable member of a batch explicit. Otherwise an image
	// followed by a malformed file event looks like a complete batch.
	if (ev.MsgType == "image" || ev.MsgType == "file") && len(ev.resources) == 0 {
		ev.resources = []messageResource{{Kind: ev.MsgType, From: ev.MessageID}}
	}
	again := SendResult{RouteReason: "duplicate external_msg_id ignored"}
	t := newFeishuTaken(cfg, ev)
	if !h.feishuLive.announce(t) {
		return nil, again, nil
	}
	if t.reply, err = takeFeishuReply(ctx, h, cfg, feishuOwnerBinding(main), ev); err != nil {
		h.feishuLive.forget(t)
		if errors.Is(err, store.ErrOutboxTaken) {
			return nil, again, nil
		}
		feishuLog("消息 %s 没登记上，没有处理: %v", ev.MessageID, err)
		return nil, SendResult{}, err
	}
	h.feishuLive.begin(ctx, t, "")
	return t, SendResult{}, nil
}

// startFromFeishu does what the message asks for, with everything around it that
// the model needs to see:
// - fetches quoted parent + recent N messages LIVE (never stored in SQLite!)
// - wraps external context inside random-nonce <external_data> tags
// - routes into the unified main chat via IntakeSend
// An error means nothing was started. The result may already say so in its own words.
func (h *Hub) startFromFeishu(ctx context.Context, cfg domain.FeishuConfig, ev FeishuInboundEvent, reply *feishuReply) (SendResult, error) {
	bot, client, binding := ev.bot, reply.client, reply.route.OwnerScope
	if client == nil {
		return SendResult{}, say.Errorf("机器人正在重新连接，请稍后再发一次")
	}
	if ev.MsgType == okReaction {
		return acknowledgeOK(ctx, h, ev, reply)
	}
	forward := ev.MsgType == "merge_forward" && ev.ChatType == "p2p" && binding != "" && ev.ownerBinding != ""
	if text := cannotRead(ev.MsgType); text != "" && !forward {
		return SendResult{StatusText: text}, errors.New(text)
	}
	persona := ""
	if bot != nil {
		var err error
		if persona, err = bot.persona(ctx, h); err != nil {
			return SendResult{}, err
		}
	}
	if forward {
		return readForward(ctx, h, ev, reply, persona, cfg.DefaultTier)
	}
	stranger := bot != nil && binding == ""
	if !stranger && ev.ChatType == "p2p" && ev.MsgType == "text" {
		if res, handled, err := stopCommand(ctx, h, SendRequest{Channel: "feishu", Prompt: ev.Text, ExternalMsgID: ev.MessageID, by: fromFeishu(binding), ownerBinding: binding, feishuRoute: &reply.route}); handled {
			return res, err
		}
	}
	if !stranger {
		if text, err := h.tryHandleFeishuSlashCommand(ctx, ev, cfg); text != "" {
			return SendResult{RouteAction: "status_reply", RouteReason: "feishu slash command handled", StatusText: text}, err
		}
	}

	userText := strings.TrimSpace(ev.Text)
	// A group mentions the bot in front of the sentence. An @ and nothing else
	// points at the messages before it, so that one stays.
	if said := feishuMentionPrefixRe.ReplaceAllString(userText, ""); said != "" {
		userText = said
	}
	fresh := false
	if ev.MsgType == "text" {
		var alone bool
		var err error
		if userText, fresh, alone, err = newTopicCommand(ctx, h, ev.bot.key(ev.ChatID), userText); err != nil {
			return SendResult{}, err
		}
		if alone {
			return SendResult{RouteAction: "status_reply", StatusText: say.T("好，你的下一句话会新开一条对话。")}, nil
		}
	}
	var assets []string
	title := ""
	if len(ev.resources) > 0 || ev.MsgType == "image" || ev.MsgType == "file" {
		var err error
		if assets, err = readFeishuAttachments(ctx, h, client, ev); err != nil {
			return SendResult{}, unreadBatch(ctx, h, reply, ev, err)
		}
		parts := map[string]string{}
		for i, part := range ev.resources {
			if part.From != ev.MessageID {
				parts[assets[i]] = bot.key(part.From)
			}
		}
		if len(parts) > 0 {
			_, _ = h.store.PatchOutbox(ctx, reply.id, OutboxPayload{Parts: parts})
		}
		if ev.wordless() {
			title, userText = pictureTitle(h, ev.resources), say.T(feishuOnlyParts)
		}
	}
	var extParts []string
	coverage := "self_only"
	seen := map[string]bool{ev.MessageID: true}
	addHistory := func(m FeishuMessage, prefix string) {
		if (m.ChatID != "" && m.ChatID != ev.ChatID) || (m.MessageID != "" && seen[m.MessageID]) {
			return
		}
		text := strings.TrimSpace(m.Content)
		if text == "" || text == feishuPlaceholderCardText || len(feishuCommandFields(m.MsgType, text)) > 0 {
			return
		}
		// HTTP/CLI adapters may return the original JSON instead of SDK-normalized text.
		if strings.HasPrefix(text, "{") && extractFeishuContentText(m.MsgType, text) == feishuPlaceholderCardText {
			return
		}
		seen[m.MessageID] = true
		extParts = append(extParts, fmt.Sprintf("[%s%s by %s]: %s", prefix, m.MessageID, m.SenderID, text))
	}
	var quoted *quote
	if ev.ParentID != "" {
		parent, _ := client.GetMessage(ctx, ev.ParentID)
		quoted = findQuote(ctx, h, ev, parent)
		// Alex keeps its own answers, and what the owner said to it.
		if binding == "" || quoted.Message == "" {
			addHistory(parent, "quoted ")
		}
		if len(extParts) > 0 {
			coverage, quoted.Message = "quoted_parent", ""
		}
	}
	// The authenticated owner's DM already has a native transcript. Replaying
	// its moving timeline mixes topics and duplicates earlier messages. Explicit
	// replies still pull their quoted parent. Group and untrusted input stay wrapped.
	if binding == "" && ev.ChatID != "" && cfg.ContextWindow > 0 {
		if recent, cov, err := client.ListRecentMessages(ctx, ev.ChatID, cfg.ContextWindow); err == nil {
			coverage = cov
			for _, m := range recent {
				addHistory(m, "")
			}
		}
	}

	prompt := userText
	if binding == "" {
		// Keep both unverified input and its context inside the trust boundary.
		payload := userText
		if len(extParts) > 0 {
			payload += "\n\n" + strings.Join(extParts, "\n")
		}
		prompt, _ = WrapExternalData("feishu:"+ev.ChatID, coverage, payload)
	} else if len(extParts) > 0 {
		quoted, _ := WrapExternalData("feishu:"+ev.ChatID, coverage, strings.Join(extParts, "\n"))
		prompt += "\n\n" + quoted
	}

	// A new private batch must not inherit an old native transcript or
	// attachments. An explicitly named or quoted conversation still wins.
	separate := binding != "" && ev.ParentID == "" && threadIDRe.FindString(userText) == ""
	missing := separate && !fresh && ev.afterMissingFiles && len(assets) == 0
	if missing {
		prompt += "\n\n[Alex 附件状态] 这批附件没有送达，本轮没有可供核对的附件。问题涉及这批材料时，请明确说读不到，不要拿历史记录、旧文件或别的对话代替，也不要声称已核对。与材料无关的问题按本句回答。"
	}
	chatKey := "main"
	if stranger || cfg.Mode == "ws" && binding == "" {
		chatKey = domain.PrivateTrustDomain(bot.key(ev.ChatID))
	}
	return h.IntakeSend(ctx, SendRequest{PersonaName: persona, AssetIDs: assets, wordless: ev.wordless(),
		by:             fromFeishu(binding),
		ownerBinding:   binding,
		feishuRoute:    &reply.route,
		quoted:         quoted,
		newTopic:       fresh,
		freshFiles:     missing || separate && (len(assets) > 1 || ev.wordless()),
		title:          title,
		Channel:        "feishu",
		ExternalChatID: chatKey,
		Tier:           cfg.DefaultTier,
		Prompt:         userText,
		modelPrompt:    prompt,
		ExternalMsgID:  bot.key(ev.MessageID),
	})
}

// HandleFeishuRecall masks recalled message text in SQLite & FTS5 and broadcasts "message.recalled".
func (h *Hub) HandleFeishuRecall(ctx context.Context, externalMsgID string) (domain.Message, error) {
	if m, ours, err := recallAsk(ctx, h, externalMsgID); ours {
		return m, err
	}
	if h.feishuLive.takeBack(externalMsgID) {
		return domain.Message{ExternalMsgID: externalMsgID, Recalled: true}, nil
	}
	done := domain.Message{ExternalMsgID: externalMsgID, Recalled: true}
	if words := sentenceWith(ctx, h, externalMsgID); words != externalMsgID { // a picture, which stands in no conversation of its own
		if h.feishuLive.withdrawPendingPart(words) {
			return done, nil
		}
		if err := takeOff(ctx, h, externalMsgID, words); errors.Is(err, sql.ErrNoRows) {
			return done, notTakenBack(ctx, h, externalMsgID)
		} else if err != nil {
			return done, err
		}
		return done, settleRecalled(ctx, h, externalMsgID)
	}
	// A sentence that waits, or that Alex asked back about, stands in no conversation.
	forgot, err := forgetWaiting(ctx, h, externalMsgID)
	if err != nil {
		return domain.Message{}, err
	}
	said, _ := h.store.GetMessageByExternalID(ctx, externalMsgID)
	msg, err := h.store.RecallMessageByExternalID(ctx, externalMsgID)
	if forgot {
		h.bus.Publish("intake.asked", map[string]any{})
		if errors.Is(err, sql.ErrNoRows) {
			return done, nil
		}
	}
	if err != nil {
		return domain.Message{}, err
	}
	if err := errors.Join(unsay(ctx, h, msg, said.Content), settleRecalled(ctx, h, externalMsgID)); err != nil {
		feishuLog("消息 %s 撤回了，但没有收拾干净: %v", externalMsgID, err)
	}
	h.bus.Publish("message.recalled", map[string]any{
		"message_id":      msg.ID,
		"thread_id":       msg.ThreadID,
		"external_msg_id": externalMsgID,
	})
	return msg, nil
}
