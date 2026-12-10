// Package feishu implements Alex's official OpenLark-backed Feishu/Lark Channel Plugin.
// It communicates with Feishu solely via OpenLark OpenAPI + WebSocket long connection
// (zero lark-cli dependency) and talks to Alex Hub strictly via pkg/plugin (Events/SSE + MCP).
package feishu

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	toml "github.com/pelletier/go-toml/v2"
)

const (
	defaultFeishuAccountsDomain = "accounts.feishu.cn"
	defaultLarkAccountsDomain   = "accounts.larksuite.com"
	registrationEndpointPath    = "/oauth/v1/app/registration"
	defaultRegistrationTimeout  = 10 * time.Minute
	maxRegistrationRespBytes    = 1 * 1024 * 1024
)

// DefaultInstanceKey is used when a CLI caller omits --instance.
const DefaultInstanceKey = "personal"

// Config stores persisted configuration for one Feishu/Lark Bot bridge instance.
type Config struct {
	DisplayName         string `toml:"display_name,omitempty"`
	AppID               string `toml:"app_id"`
	AppSecret           string `toml:"app_secret"`
	Brand               string `toml:"brand"` // "feishu" | "lark"
	OwnerOpenID         string `toml:"owner_open_id,omitempty"`
	OwnerChatID         string `toml:"owner_chat_id,omitempty"`
	HubURL              string `toml:"hub_url"`
	HubToken            string `toml:"hub_token,omitempty"`
	WebURL              string `toml:"web_url,omitempty"`
	LinkOpenMode        string `toml:"link_open_mode,omitempty"` // "sidebar-semi" | "window" | "external"
	DefaultSpaceID      string `toml:"default_space_id,omitempty"`
	DefaultHarness      string `toml:"default_harness,omitempty"`
	DefaultModel        string `toml:"default_model,omitempty"`
	DefaultWorkdir      string `toml:"default_workdir,omitempty"`
	ShowProcess         *bool  `toml:"show_process,omitempty"`
	ReceiveUnboundGates *bool  `toml:"receive_unbound_gates,omitempty"`
	RequireGroupMention bool   `toml:"require_group_mention"`
}

// ShowProcessEnabled returns whether thinking/tool trace cards are enabled by default (defaults to false for natural borderless replies).
func (c Config) ShowProcessEnabled() bool {
	if c.ShowProcess == nil {
		return false
	}
	return *c.ShowProcess
}

func normalizeInstanceKey(instanceKey string) (string, error) {
	key := strings.ToLower(strings.TrimSpace(instanceKey))
	if key == "" {
		return DefaultInstanceKey, nil
	}
	if len(key) > 48 {
		return "", fmt.Errorf("feishu: instance key %q exceeds 48 characters", instanceKey)
	}
	for i, r := range key {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || (i > 0 && (r == '-' || r == '_'))
		if !ok {
			return "", fmt.Errorf("feishu: invalid instance key %q (allowed: [a-z0-9][a-z0-9_-]*)", instanceKey)
		}
	}
	return key, nil
}

// InstanceDir returns $ALEX_HOME/bridges/feishu/<instanceKey>.
func InstanceDir(alexHome, instanceKey string) (string, error) {
	key, err := normalizeInstanceKey(instanceKey)
	if err != nil {
		return "", err
	}
	return filepath.Join(alexHome, "bridges", "feishu", key), nil
}

// InstanceConfigPath returns $ALEX_HOME/bridges/feishu/<instanceKey>/config.toml.
func InstanceConfigPath(alexHome, instanceKey string) (string, error) {
	dir, err := InstanceDir(alexHome, instanceKey)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.toml"), nil
}

// InstanceStateDir returns $ALEX_HOME/bridges/feishu/<instanceKey>/state.
func InstanceStateDir(alexHome, instanceKey string) (string, error) {
	dir, err := InstanceDir(alexHome, instanceKey)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "state"), nil
}

// SaveInstanceConfig atomically writes cfg to $ALEX_HOME/bridges/feishu/<instanceKey>/config.toml with 0600 permissions.
func SaveInstanceConfig(alexHome, instanceKey string, cfg Config) (retErr error) {
	dir, err := InstanceDir(alexHome, instanceKey)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("feishu.save_config.mkdir: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("feishu.save_config.open_root: %w", err)
	}
	defer func() {
		if closeErr := root.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("feishu.save_config.close_root: %w", closeErr)
		}
	}()

	raw, err := toml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("feishu.save_config.marshal: %w", err)
	}
	tmp := "config.toml.tmp"
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("feishu.save_config.open_tmp: %w", err)
	}
	if _, err := f.Write(raw); err != nil {
		return errors.Join(fmt.Errorf("feishu.save_config.write: %w", err), f.Close())
	}
	if err := f.Sync(); err != nil {
		return errors.Join(fmt.Errorf("feishu.save_config.sync: %w", err), f.Close())
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("feishu.save_config.close: %w", err)
	}
	if err := root.Rename(tmp, "config.toml"); err != nil {
		return fmt.Errorf("feishu.save_config.rename: %w", err)
	}
	return nil
}

// LoadInstanceConfig reads $ALEX_HOME/bridges/feishu/<instanceKey>/config.toml safely via os.Root.
func LoadInstanceConfig(alexHome, instanceKey string) (cfg Config, retErr error) {
	dir, err := InstanceDir(alexHome, instanceKey)
	if err != nil {
		return Config{}, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Config{}, fmt.Errorf("feishu.load_config.open_root: %w", err)
	}
	defer func() {
		if closeErr := root.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("feishu.load_config.close_root: %w", closeErr)
		}
	}()

	raw, err := root.ReadFile("config.toml")
	if err != nil {
		return Config{}, fmt.Errorf("feishu.load_config.read: %w", err)
	}
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		return Config{}, fmt.Errorf("feishu.load_config.unmarshal: %w", err)
	}
	if cfg.Brand == "" {
		cfg.Brand = "feishu"
	}
	return cfg, nil
}

// AppPreset pre-fills the Feishu one-click bot creation landing page.
type AppPreset struct {
	Name   string
	Desc   string
	Avatar string
}

// AppAddons declares incremental scopes, events, and callbacks pre-filled on the confirm page.
type AppAddons struct {
	Preset    *bool           `json:"preset,omitempty"`
	Scopes    *AddonsScopes   `json:"scopes,omitempty"`
	Events    *AddonsEvents   `json:"events,omitempty"`
	Callbacks *AddonsCallback `json:"callbacks,omitempty"`
}

// AddonsScopes holds tenant and user scope lists.
type AddonsScopes struct {
	Tenant []string `json:"tenant,omitempty"`
	User   []string `json:"user,omitempty"`
}

// AddonsEvents holds event subscription lists.
type AddonsEvents struct {
	Items *AddonsEventItems `json:"items,omitempty"`
}

// AddonsEventItems holds tenant and user event keys.
type AddonsEventItems struct {
	Tenant []string `json:"tenant,omitempty"`
	User   []string `json:"user,omitempty"`
}

// AddonsCallback holds callback keys such as card.action.trigger.
type AddonsCallback struct {
	Items []string `json:"items,omitempty"`
}

// DefaultAlexBotAddons returns the minimal recommended tenant scopes, events, and callbacks
// for an Alex personal/enterprise bot with streaming cards and interactive approval callbacks.
func DefaultAlexBotAddons() AppAddons {
	return AppAddons{
		Scopes: &AddonsScopes{
			Tenant: []string{
				"im:message",
				"im:message:send_as_bot",
				"im:message:readonly",
				"im:message.p2p_msg:readonly",
				"im:message.group_at_msg:readonly",
				"im:chat:read",
				"im:resource",
				"cardkit:card:write",
			},
		},
		Events: &AddonsEvents{
			Items: &AddonsEventItems{
				Tenant: []string{"im.message.receive_v1"},
			},
		},
		Callbacks: &AddonsCallback{
			Items: []string{"card.action.trigger"},
		},
	}
}

// EncodeAddons encodes AppAddons using Feishu's official chain: JSON -> gzip -> base64url (no padding).
func EncodeAddons(addons AppAddons) (string, error) {
	raw, err := json.Marshal(addons)
	if err != nil {
		return "", fmt.Errorf("feishu.encode_addons.marshal: %w", err)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		return "", errors.Join(fmt.Errorf("feishu.encode_addons.gzip: %w", err), gz.Close())
	}
	if err := gz.Close(); err != nil {
		return "", fmt.Errorf("feishu.encode_addons.gzip_close: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf.Bytes()), nil
}

// RegistrationSession holds an active RFC 8628 one-click Feishu Bot registration flow.
type RegistrationSession struct {
	DeviceCode string
	QRURL      string
	ExpiresIn  time.Duration
	Interval   time.Duration
	BaseURL    string
	LarkURL    string
	Client     *http.Client
}

// RegistrationResult contains the newly minted dedicated Bot credentials.
type RegistrationResult struct {
	AppID       string
	AppSecret   string
	OwnerOpenID string
	TenantBrand string // "feishu" | "lark"
}

// RegistrationOptions configures StartBotRegistration.
type RegistrationOptions struct {
	AccountsDomain string // defaults to accounts.feishu.cn
	LarkDomain     string // defaults to accounts.larksuite.com
	Source         string // defaults to "alex"
	CreateOnly     bool   // defaults to true when starting via StartAlexBotRegistration
	Preset         AppPreset
	Addons         *AppAddons
	HTTPClient     *http.Client
}

type beginResponse struct {
	DeviceCode              string `json:"device_code"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	VerificationURI         string `json:"verification_uri"`
	UserCode                string `json:"user_code"`
	Interval                int    `json:"interval"`
	ExpiresIn               int    `json:"expires_in"`
	Error                   string `json:"error"`
	ErrorDescription        string `json:"error_description"`
}

type pollResponse struct {
	ClientID         string `json:"client_id"`
	ClientSecret     string `json:"client_secret"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
	UserInfo         *struct {
		OpenID      string `json:"open_id"`
		TenantBrand string `json:"tenant_brand"`
	} `json:"user_info"`
}

// StartAlexBotRegistration initiates Feishu's official one-click PersonalAgent bot creation flow
// with CreateOnly=true and Alex's recommended scopes/events/callbacks pre-filled.
func StartAlexBotRegistration(ctx context.Context, botName string) (*RegistrationSession, error) {
	if strings.TrimSpace(botName) == "" {
		botName = "Alex"
	}
	addons := DefaultAlexBotAddons()
	return StartBotRegistration(ctx, RegistrationOptions{
		Source:     "alex",
		CreateOnly: true,
		Preset: AppPreset{
			Name: botName,
			Desc: "Personal Context Hub & Multi-Harness Coding Assistant",
		},
		Addons: &addons,
	})
}

// StartBotRegistration calls Feishu's /oauth/v1/app/registration (action=begin) and constructs
// the full clickable/QR creation link.
func StartBotRegistration(ctx context.Context, opts RegistrationOptions) (*RegistrationSession, error) {
	domain := strings.TrimSpace(opts.AccountsDomain)
	if domain == "" {
		domain = defaultFeishuAccountsDomain
	}
	larkDomain := strings.TrimSpace(opts.LarkDomain)
	if larkDomain == "" {
		larkDomain = defaultLarkAccountsDomain
	}
	baseURL := normalizeHTTPSBase(domain)
	larkURL := normalizeHTTPSBase(larkDomain)
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}

	var beginRes beginResponse
	if err := postFormRegistration(ctx, httpClient, baseURL+registrationEndpointPath, url.Values{
		"action":            {"begin"},
		"archetype":         {"PersonalAgent"},
		"auth_method":       {"client_secret"},
		"request_user_info": {"open_id"},
	}, &beginRes); err != nil {
		return nil, fmt.Errorf("feishu.registration.begin: %w", err)
	}
	if beginRes.Error != "" {
		return nil, fmt.Errorf("feishu.registration.begin: %s (%s)", beginRes.Error, beginRes.ErrorDescription)
	}
	if beginRes.DeviceCode == "" || beginRes.VerificationURIComplete == "" {
		return nil, errors.New("feishu.registration.begin: empty device_code or verification_uri_complete")
	}

	qrURL, err := url.Parse(beginRes.VerificationURIComplete)
	if err != nil {
		return nil, fmt.Errorf("feishu.registration.parse_url: %w", err)
	}
	q := qrURL.Query()
	q.Set("from", "sdk")
	source := strings.TrimSpace(opts.Source)
	if source == "" {
		source = "alex"
	}
	q.Set("source", "alex-go/"+source)
	q.Set("tp", "sdk")
	if opts.Preset.Name != "" {
		q.Set("name", opts.Preset.Name)
	}
	if opts.Preset.Desc != "" {
		q.Set("desc", opts.Preset.Desc)
	}
	if opts.Preset.Avatar != "" {
		q.Set("avatar", opts.Preset.Avatar)
	}
	if opts.CreateOnly {
		q.Set("createOnly", "true")
	}
	if opts.Addons != nil {
		encoded, err := EncodeAddons(*opts.Addons)
		if err != nil {
			return nil, err
		}
		q.Set("addons", encoded)
	}
	qrURL.RawQuery = q.Encode()

	interval := time.Duration(beginRes.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	expiresIn := time.Duration(beginRes.ExpiresIn) * time.Second
	if expiresIn <= 0 {
		expiresIn = defaultRegistrationTimeout
	}

	return &RegistrationSession{
		DeviceCode: beginRes.DeviceCode,
		QRURL:      qrURL.String(),
		ExpiresIn:  expiresIn,
		Interval:   interval,
		BaseURL:    baseURL,
		LarkURL:    larkURL,
		Client:     httpClient,
	}, nil
}

// PollOnce performs a single non-blocking poll attempt for Web wizard integration.
// Returned status is one of: "pending", "completed", "expired", "denied".
func (s *RegistrationSession) PollOnce(ctx context.Context) (string, RegistrationResult, error) {
	if s.BaseURL == "" {
		s.BaseURL = normalizeHTTPSBase(defaultFeishuAccountsDomain)
	}
	if s.LarkURL == "" {
		s.LarkURL = normalizeHTTPSBase(defaultLarkAccountsDomain)
	}
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	for attempt := range 2 {
		var res pollResponse
		if err := postFormRegistration(ctx, client, s.BaseURL+registrationEndpointPath, url.Values{
			"action":      {"poll"},
			"device_code": {s.DeviceCode},
		}, &res); err != nil {
			return "", RegistrationResult{}, fmt.Errorf("feishu.registration.poll: %w", err)
		}
		if res.UserInfo != nil && res.UserInfo.TenantBrand == "lark" && s.BaseURL != s.LarkURL && attempt == 0 {
			s.BaseURL = s.LarkURL
			continue
		}
		if res.ClientID != "" && res.ClientSecret != "" {
			out := RegistrationResult{
				AppID:       res.ClientID,
				AppSecret:   res.ClientSecret,
				TenantBrand: "feishu",
			}
			if res.UserInfo != nil {
				out.OwnerOpenID = res.UserInfo.OpenID
				if res.UserInfo.TenantBrand != "" {
					out.TenantBrand = res.UserInfo.TenantBrand
				}
			}
			return "completed", out, nil
		}
		switch res.Error {
		case "", "authorization_pending":
			return "pending", RegistrationResult{}, nil
		case "slow_down":
			s.Interval += 5 * time.Second
			return "pending", RegistrationResult{}, nil
		case "access_denied":
			return "denied", RegistrationResult{}, nil
		case "expired_token":
			return "expired", RegistrationResult{}, nil
		default:
			return "", RegistrationResult{}, fmt.Errorf("feishu registration failed: %s (%s)", res.Error, res.ErrorDescription)
		}
	}
	return "pending", RegistrationResult{}, nil
}

// Poll waits until the user completes the Feishu QR/link bot creation flow or ctx/expiry ends.
func (s *RegistrationSession) Poll(ctx context.Context, onStatus func(status string)) (RegistrationResult, error) {
	pollCtx, cancel := context.WithTimeout(ctx, s.ExpiresIn)
	defer cancel()

	baseURL := s.BaseURL
	interval := s.Interval
	domainSwitched := false

	for {
		var res pollResponse
		if err := postFormRegistration(pollCtx, s.Client, baseURL+registrationEndpointPath, url.Values{
			"action":      {"poll"},
			"device_code": {s.DeviceCode},
		}, &res); err != nil {
			return RegistrationResult{}, fmt.Errorf("feishu.registration.poll: %w", err)
		}

		if res.UserInfo != nil && res.UserInfo.TenantBrand == "lark" && !domainSwitched {
			baseURL = s.LarkURL
			domainSwitched = true
			if onStatus != nil {
				onStatus("domain_switched")
			}
			continue
		}

		if res.ClientID != "" && res.ClientSecret != "" {
			out := RegistrationResult{
				AppID:       res.ClientID,
				AppSecret:   res.ClientSecret,
				TenantBrand: "feishu",
			}
			if res.UserInfo != nil {
				out.OwnerOpenID = res.UserInfo.OpenID
				if res.UserInfo.TenantBrand != "" {
					out.TenantBrand = res.UserInfo.TenantBrand
				}
			}
			return out, nil
		}

		switch res.Error {
		case "", "authorization_pending":
			if onStatus != nil {
				onStatus("waiting")
			}
		case "slow_down":
			interval += 5 * time.Second
			if onStatus != nil {
				onStatus("slow_down")
			}
		case "access_denied":
			return RegistrationResult{}, errors.New("feishu registration was rejected by user")
		case "expired_token":
			return RegistrationResult{}, errors.New("feishu registration QR link expired; please run setup again")
		default:
			return RegistrationResult{}, fmt.Errorf("feishu registration failed: %s (%s)", res.Error, res.ErrorDescription)
		}

		timer := time.NewTimer(interval)
		select {
		case <-pollCtx.Done():
			timer.Stop()
			if errors.Is(ctx.Err(), context.Canceled) {
				return RegistrationResult{}, ctx.Err()
			}
			return RegistrationResult{}, errors.New("feishu registration timed out waiting for confirmation")
		case <-timer.C:
		}
	}
}

func postFormRegistration(ctx context.Context, client *http.Client, endpoint string, form url.Values, out any) (retErr error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil && retErr == nil {
			retErr = closeErr
		}
	}()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxRegistrationRespBytes))
	if err != nil {
		return err
	}
	// RFC 8628 returns HTTP 400 with JSON error payloads for authorization_pending / slow_down.
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("status %d: invalid JSON response: %w", resp.StatusCode, err)
	}
	return nil
}

func normalizeHTTPSBase(domainOrURL string) string {
	if strings.HasPrefix(domainOrURL, "http://") || strings.HasPrefix(domainOrURL, "https://") {
		return strings.TrimRight(domainOrURL, "/")
	}
	return "https://" + strings.TrimRight(domainOrURL, "/")
}
