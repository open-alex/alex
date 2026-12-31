package feishu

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

	"rsc.io/qr"

	"github.com/open-alex/alex/internal/say"
)

const (
	DefaultAccountsDomain      = "accounts.feishu.cn"
	DefaultLarkAccountsDomain  = "accounts.larksuite.com"
	RegistrationEndpointPath   = "/oauth/v1/app/registration"
	DefaultRegistrationTimeout = 10 * time.Minute
	maxFeishuRegRespBytes      = 1 * 1024 * 1024
)

// AppAddons declares scopes, events, and callbacks pre-filled on the Feishu one-click create page.
type AppAddons struct {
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
func DefaultALEXBotAddons() AppAddons {
	return AppAddons{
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

// RecommendedScopesJSON returns formatted JSON suitable for Feishu Developer Console batch import.
func RecommendedScopesJSON() string {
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

func EncodeAddons(addons AppAddons) (string, error) {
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

type RegistrationSession struct {
	ID         string
	DeviceCode string
	BaseURL    string
	LarkURL    string
	Brand      string
	BotName    string
	Profile    string // whose bot it becomes, empty for the main one
	App        string // the application there is already, empty for a new one
	ExpiresAt  time.Time
	Interval   time.Duration
}

// RegistrationStartView is returned by POST /api/v1/channels/feishu/register/start.
type RegistrationStartView struct {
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

// RegistrationPollView is returned by POST /api/v1/channels/feishu/register/{sessionId}.
// It NEVER exposes the bot App Secret.
type RegistrationPollView struct {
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

type RegistrationBeginResponse struct {
	DeviceCode              string `json:"device_code"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	UserCode                string `json:"user_code"`
	Interval                int    `json:"interval"`
	ExpiresIn               int    `json:"expires_in"`
	Error                   string `json:"error"`
	ErrorDescription        string `json:"error_description"`
}

type RegistrationPollResponse struct {
	ClientID         string `json:"client_id"`
	ClientSecret     string `json:"client_secret"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
	UserInfo         *struct {
		OpenID      string `json:"open_id"`
		TenantBrand string `json:"tenant_brand"`
	} `json:"user_info"`
}

func NormalizeBrand(brand string) string {
	if strings.EqualFold(strings.TrimSpace(brand), "lark") {
		return "lark"
	}
	return "feishu"
}

func NormalizeHTTPSBaseURL(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		return trimmed
	}
	return "https://" + trimmed
}

func PostRegistrationForm(ctx context.Context, client *http.Client, endpoint string, form url.Values, out any) error {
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
