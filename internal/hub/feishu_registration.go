package hub

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"

	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"rsc.io/qr"
)

const (
	defaultFeishuAccountsDomain = "accounts.feishu.cn"
	defaultLarkAccountsDomain   = "accounts.larksuite.com"
	feishuRegEndpointPath       = "/oauth/v1/app/registration"
	defaultFeishuRegTimeout     = 10 * time.Minute
	maxFeishuRegRespBytes       = 1 * 1024 * 1024
)

// FeishuAppAddons declares scopes, events, and callbacks pre-filled on the Feishu one-click create page.
type FeishuAppAddons struct {
	Scopes    *feishuAddonsScopes    `json:"scopes,omitempty"`
	Events    *feishuAddonsEvents    `json:"events,omitempty"`
	Callbacks *feishuAddonsCallbacks `json:"callbacks,omitempty"`
}

type feishuAddonsScopes struct {
	Tenant []string `json:"tenant,omitempty"`
	User   []string `json:"user,omitempty"`
}

type feishuAddonsEvents struct {
	Items *feishuAddonsEventItems `json:"items,omitempty"`
}

type feishuAddonsEventItems struct {
	Tenant []string `json:"tenant,omitempty"`
	User   []string `json:"user,omitempty"`
}

type feishuAddonsCallbacks struct {
	Items []string `json:"items,omitempty"`
}

var recommendedFeishuTenantScopes = []string{
	"im:message",
	"im:message:send_as_bot",
	"im:message:readonly",
	"im:message.p2p_msg:readonly",
	"im:message.reactions:read",
	"im:message.group_at_msg:readonly",
	"im:message.group_msg",
	"im:chat:read",
	"im:chat.members:bot_access",
	"im:resource",
	"cardkit:card:write",
}

// DefaultALEXBotAddons returns the minimal recommended tenant scopes, events, and callbacks.
func DefaultALEXBotAddons() FeishuAppAddons {
	return FeishuAppAddons{
		Scopes: &feishuAddonsScopes{
			Tenant: append([]string(nil), recommendedFeishuTenantScopes...),
		},
		Events: &feishuAddonsEvents{
			Items: &feishuAddonsEventItems{
				Tenant: []string{"im.message.receive_v1", "im.message.recalled_v1", "im.message.reaction.created_v1",
					"im.chat.member.bot.added_v1", "im.chat.member.bot.deleted_v1", "im.chat.disbanded_v1"},
			},
		},
		Callbacks: &feishuAddonsCallbacks{
			Items: []string{"card.action.trigger"},
		},
	}
}

// RecommendedFeishuScopesJSON returns formatted JSON suitable for Feishu Developer Console batch import.
func RecommendedFeishuScopesJSON() string {
	b, err := json.MarshalIndent(map[string]any{
		"scopes": map[string]any{
			"tenant": recommendedFeishuTenantScopes,
			"user":   []string{},
		},
	}, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(b)
}

func encodeFeishuAddons(addons FeishuAppAddons) (string, error) {
	raw, err := json.Marshal(addons)
	if err != nil {
		return "", fmt.Errorf("encode addons marshal: %w", err)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		_ = gz.Close()
		return "", fmt.Errorf("encode addons gzip: %w", err)
	}
	if err := gz.Close(); err != nil {
		return "", fmt.Errorf("encode addons gzip close: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf.Bytes()), nil
}

// RenderQRSVG generates a crisp self-contained SVG QR code with a white quiet zone.
func RenderQRSVG(content string) (string, error) {
	code, err := qr.Encode(content, qr.M)
	if err != nil {
		return "", fmt.Errorf("encode qr: %w", err)
	}
	const quiet = 3
	n := code.Size
	total := n + quiet*2
	var b strings.Builder
	b.WriteString(say.T(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" role="img" aria-label="飞书一键创建二维码" shape-rendering="crispEdges">`, total, total))
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#ffffff"/>`, total, total)
	b.WriteString(`<path fill="#171717" d="`)
	for y := range n {
		for x := range n {
			if code.Black(x, y) {
				fmt.Fprintf(&b, "M%d,%dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}

type feishuRegSession struct {
	id         string
	deviceCode string
	baseURL    string
	larkURL    string
	brand      string
	botName    string
	profile    string // whose bot it becomes, empty for the main one
	app        string // the application there is already, empty for a new one
	expiresAt  time.Time
	interval   time.Duration
}

// FeishuRegistrationStartView is returned by POST /api/v1/channels/feishu/register/start.
type FeishuRegistrationStartView struct {
	SessionID   string `json:"session_id"`
	CreateURL   string `json:"create_url"`
	QRSVG       string `json:"qr_svg"`
	UserCode    string `json:"user_code,omitempty"`
	ExpiresAt   string `json:"expires_at"`
	IntervalSec int    `json:"interval_sec"`
	Brand       string `json:"brand"`
	BotName     string `json:"bot_name"`
	Domain      string `json:"domain"`
}

// FeishuRegistrationPollView is returned by POST /api/v1/channels/feishu/register/{sessionId}.
// It NEVER exposes the bot App Secret.
type FeishuRegistrationPollView struct {
	Status      string   `json:"status"` // "pending" | "completed" | "expired" | "denied"
	IntervalSec int      `json:"interval_sec,omitempty"`
	AppID       string   `json:"app_id,omitempty"`
	OwnerOpenID string   `json:"owner_open_id,omitempty"`
	Brand       string   `json:"brand,omitempty"`
	DisplayName string   `json:"display_name,omitempty"`
	Running     bool     `json:"running,omitempty"`
	LastError   string   `json:"last_error,omitempty"`
	Lacks       []string `json:"lacks,omitempty"` // of what was confirmed once more
	Error       string   `json:"error,omitempty"`
}

type feishuRegBeginResp struct {
	DeviceCode              string `json:"device_code"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	UserCode                string `json:"user_code"`
	Interval                int    `json:"interval"`
	ExpiresIn               int    `json:"expires_in"`
	Error                   string `json:"error"`
	ErrorDescription        string `json:"error_description"`
}

type feishuRegPollResp struct {
	ClientID         string `json:"client_id"`
	ClientSecret     string `json:"client_secret"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
	UserInfo         *struct {
		OpenID      string `json:"open_id"`
		TenantBrand string `json:"tenant_brand"`
	} `json:"user_info"`
}

func normalizeFeishuBrand(brand string) string {
	if strings.EqualFold(strings.TrimSpace(brand), "lark") {
		return "lark"
	}
	return "feishu"
}

func normalizeHTTPSBaseURL(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		return trimmed
	}
	return "https://" + trimmed
}

func (h *Hub) feishuRegBases(brand string) (primary, larkBase string, client *http.Client) {
	h.feishuMgr.mu.Lock()
	overrideBase := h.feishuMgr.regBaseURL
	overrideLark := h.feishuMgr.regLarkURL
	overrideClient := h.feishuMgr.regHTTPClient
	h.feishuMgr.mu.Unlock()

	feishuBase := normalizeHTTPSBaseURL(defaultFeishuAccountsDomain)
	if overrideBase != "" {
		feishuBase = normalizeHTTPSBaseURL(overrideBase)
	}
	larkBase = normalizeHTTPSBaseURL(defaultLarkAccountsDomain)
	if overrideLark != "" {
		larkBase = normalizeHTTPSBaseURL(overrideLark)
	}
	if overrideClient != nil {
		client = overrideClient
	} else {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	if brand == "lark" {
		return larkBase, larkBase, client
	}
	return feishuBase, larkBase, client
}

func postFeishuRegForm(ctx context.Context, client *http.Client, endpoint string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxFeishuRegRespBytes))
	if err != nil {
		return err
	}
	// RFC 8628 returns HTTP 400 with JSON payloads for authorization_pending / slow_down.
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("HTTP %d: invalid JSON response: %w", resp.StatusCode, err)
	}
	return nil
}

// startRegistration begins Feishu's official RFC 8628 one-click flow. It makes a
// new application, or adds to the one there is already what it lacks: Feishu
// asks the owner about the difference, and its groups stay.
func startRegistration(ctx context.Context, h *Hub, botName, brand, profile, app string) (FeishuRegistrationStartView, error) {
	brand = normalizeFeishuBrand(brand)
	botName = strings.TrimSpace(botName)
	if botName == "" {
		botName = say.T("Alex 助理")
	}
	baseURL, larkURL, client := h.feishuRegBases(brand)
	if profile != "" {
		if standIn := feishuStandIn(h, h.GetFeishuConfig(ctx)); standIn != "" {
			baseURL = normalizeHTTPSBaseURL(standIn)
			larkURL = baseURL
		}
	}

	var beginRes feishuRegBeginResp
	if err := postFeishuRegForm(ctx, client, baseURL+feishuRegEndpointPath, url.Values{
		"action":            {"begin"},
		"archetype":         {"PersonalAgent"},
		"auth_method":       {"client_secret"},
		"request_user_info": {"open_id"},
	}, &beginRes); err != nil {
		return FeishuRegistrationStartView{}, say.Errorf("飞书一键创建初始化失败: %w", err)
	}
	if beginRes.Error != "" {
		return FeishuRegistrationStartView{}, say.Errorf("飞书一键创建返回错误: %s (%s)", beginRes.Error, beginRes.ErrorDescription)
	}
	if beginRes.DeviceCode == "" || beginRes.VerificationURIComplete == "" {
		return FeishuRegistrationStartView{}, say.Errorf("飞书一键创建返回缺少 device_code 或确认链接")
	}

	u, err := url.Parse(beginRes.VerificationURIComplete)
	if err != nil {
		return FeishuRegistrationStartView{}, say.Errorf("解析确认链接失败: %w", err)
	}
	q := u.Query()
	q.Set("from", "sdk")
	q.Set("source", "alex")
	q.Set("tp", "sdk")
	if app != "" {
		q.Set("clientID", app)
	} else {
		q.Set("name", botName)
		q.Set("desc", "Alex Multi-Node Agent Development Environment")
		q.Set("createOnly", "true")
	}
	encoded, err := encodeFeishuAddons(DefaultALEXBotAddons())
	if err != nil {
		return FeishuRegistrationStartView{}, err
	}
	q.Set("addons", encoded)
	u.RawQuery = q.Encode()
	createURL := u.String()

	qrSVG, err := RenderQRSVG(createURL)
	if err != nil {
		return FeishuRegistrationStartView{}, err
	}

	interval := time.Duration(beginRes.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	expiresIn := time.Duration(beginRes.ExpiresIn) * time.Second
	if expiresIn <= 0 {
		expiresIn = defaultFeishuRegTimeout
	}
	now := h.now()
	expiresAt := now.Add(expiresIn)
	sessID := domain.NewID("freg")

	h.feishuMgr.mu.Lock()
	if h.feishuMgr.regSessions == nil {
		h.feishuMgr.regSessions = make(map[string]*feishuRegSession)
	}
	for k, s := range h.feishuMgr.regSessions {
		if now.After(s.expiresAt) {
			delete(h.feishuMgr.regSessions, k)
		}
	}
	h.feishuMgr.regSessions[sessID] = &feishuRegSession{
		id:         sessID,
		deviceCode: beginRes.DeviceCode,
		baseURL:    baseURL,
		larkURL:    larkURL,
		brand:      brand,
		botName:    botName,
		profile:    profile,
		app:        app,
		expiresAt:  expiresAt,
		interval:   interval,
	}
	h.feishuMgr.mu.Unlock()

	domainHost := defaultFeishuAccountsDomain
	if parsed, err := url.Parse(baseURL); err == nil && parsed.Host != "" {
		domainHost = parsed.Host
	}

	return FeishuRegistrationStartView{
		SessionID:   sessID,
		CreateURL:   createURL,
		QRSVG:       qrSVG,
		UserCode:    beginRes.UserCode,
		ExpiresAt:   expiresAt.Format(time.RFC3339),
		IntervalSec: int(interval / time.Second),
		Brand:       brand,
		BotName:     botName,
		Domain:      domainHost,
	}, nil
}

// PollFeishuRegistration performs one non-blocking RFC 8628 poll check.
// On completion, AppSecret is encrypted straight into Hub Vault and never returned to HTTP callers.
func (h *Hub) PollFeishuRegistration(ctx context.Context, sessionID string) (FeishuRegistrationPollView, error) {
	h.feishuMgr.mu.Lock()
	s := h.feishuMgr.regSessions[sessionID]
	httpClient := h.feishuMgr.regHTTPClient
	h.feishuMgr.mu.Unlock()

	if s == nil {
		return FeishuRegistrationPollView{Status: "expired", Error: say.T("注册会话不存在或已过期")}, nil
	}
	if h.now().After(s.expiresAt) {
		h.feishuMgr.mu.Lock()
		delete(h.feishuMgr.regSessions, sessionID)
		h.feishuMgr.mu.Unlock()
		return FeishuRegistrationPollView{Status: "expired"}, nil
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}

	baseURL := s.baseURL
	for attempt := range 2 {
		var res feishuRegPollResp
		if err := postFeishuRegForm(ctx, httpClient, baseURL+feishuRegEndpointPath, url.Values{
			"action":      {"poll"},
			"device_code": {s.deviceCode},
		}, &res); err != nil {
			return FeishuRegistrationPollView{}, say.Errorf("查询飞书创建状态失败: %w", err)
		}
		if res.UserInfo != nil && res.UserInfo.TenantBrand == "lark" && baseURL != s.larkURL && attempt == 0 {
			baseURL = s.larkURL
			h.feishuMgr.mu.Lock()
			s.baseURL = s.larkURL
			s.brand = "lark"
			h.feishuMgr.mu.Unlock()
			continue
		}
		if res.ClientID != "" && res.ClientSecret != "" {
			brand := s.brand
			ownerOpenID := ""
			if res.UserInfo != nil {
				ownerOpenID = strings.TrimSpace(res.UserInfo.OpenID)
				if res.UserInfo.TenantBrand != "" {
					brand = normalizeFeishuBrand(res.UserInfo.TenantBrand)
				}
			}
			if s.app != "" && strings.TrimSpace(res.ClientID) != s.app {
				h.feishuMgr.mu.Lock()
				delete(h.feishuMgr.regSessions, sessionID)
				h.feishuMgr.mu.Unlock()
				return FeishuRegistrationPollView{}, say.Errorf("你确认的是另一个应用，这个机器人没有动。请重新取二维码，确认时不要换应用")
			}
			if s.profile != "" {
				bot := domain.ProfileBot{AppID: strings.TrimSpace(res.ClientID), Brand: brand, Owner: ownerOpenID}
				err := takeProfileBot(ctx, h, s.profile, bot, res.ClientSecret)
				h.feishuMgr.mu.Lock()
				delete(h.feishuMgr.regSessions, sessionID)
				h.feishuMgr.mu.Unlock()
				return FeishuRegistrationPollView{Status: "completed", AppID: bot.AppID, OwnerOpenID: bot.Owner, Brand: brand, DisplayName: s.botName}, err
			}
			cur := h.GetFeishuConfig(ctx)
			cur.Enabled = true
			cur.Mode = "ws"
			cur.Brand = brand
			if s.app == "" || cur.DisplayName == "" {
				cur.DisplayName = s.botName
			}
			if cur.AppID != strings.TrimSpace(res.ClientID) {
				cur.BotOpenID = "" // every app numbers its bot differently
			}
			cur.AppID = strings.TrimSpace(res.ClientID)
			cur.OwnerOpenID = ownerOpenID
			if _, err := h.SaveFeishuConfigWithSecret(ctx, cur, res.ClientSecret, true); err != nil {
				return FeishuRegistrationPollView{}, err
			}
			h.feishuMgr.mu.Lock()
			delete(h.feishuMgr.regSessions, sessionID)
			h.feishuMgr.mu.Unlock()

			var lacks []string
			if client, ok := h.getFeishuClient(ctx).(*OpenLarkFeishuClient); ok && s.app != "" {
				lacks = noteLacks(ctx, h, client, cur.AppID)
			}
			st := h.FeishuStatus(ctx)
			return FeishuRegistrationPollView{
				Status:      "completed",
				AppID:       cur.AppID,
				OwnerOpenID: ownerOpenID,
				Brand:       brand,
				DisplayName: cur.DisplayName,
				Running:     st.Running,
				LastError:   st.LastError,
				Lacks:       lacks,
			}, nil
		}

		switch res.Error {
		case "", "authorization_pending":
			return FeishuRegistrationPollView{
				Status:      "pending",
				IntervalSec: int(s.interval / time.Second),
			}, nil
		case "slow_down":
			h.feishuMgr.mu.Lock()
			s.interval += 5 * time.Second
			nextSec := int(s.interval / time.Second)
			h.feishuMgr.mu.Unlock()
			return FeishuRegistrationPollView{
				Status:      "pending",
				IntervalSec: nextSec,
			}, nil
		case "access_denied":
			h.feishuMgr.mu.Lock()
			delete(h.feishuMgr.regSessions, sessionID)
			h.feishuMgr.mu.Unlock()
			return FeishuRegistrationPollView{Status: "denied"}, nil
		case "expired_token":
			h.feishuMgr.mu.Lock()
			delete(h.feishuMgr.regSessions, sessionID)
			h.feishuMgr.mu.Unlock()
			return FeishuRegistrationPollView{Status: "expired"}, nil
		default:
			return FeishuRegistrationPollView{}, say.Errorf("飞书创建失败: %s (%s)", res.Error, res.ErrorDescription)
		}
	}
	return FeishuRegistrationPollView{Status: "pending", IntervalSec: int(s.interval / time.Second)}, nil
}
