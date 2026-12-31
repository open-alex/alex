package hub

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
)

func (h *Hub) feishuRegBases(brand string) (primary, larkBase string, client *http.Client) {
	h.feishuMgr.mu.Lock()
	overrideBase := h.feishuMgr.regBaseURL
	overrideLark := h.feishuMgr.regLarkURL
	overrideClient := h.feishuMgr.regHTTPClient
	h.feishuMgr.mu.Unlock()

	feishuBase := feishu.NormalizeHTTPSBaseURL(feishu.DefaultAccountsDomain)
	if overrideBase != "" {
		feishuBase = feishu.NormalizeHTTPSBaseURL(overrideBase)
	}
	larkBase = feishu.NormalizeHTTPSBaseURL(feishu.DefaultLarkAccountsDomain)
	if overrideLark != "" {
		larkBase = feishu.NormalizeHTTPSBaseURL(overrideLark)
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

// startRegistration begins Feishu's official RFC 8628 one-click flow. It makes a
// new application, or adds to the one there is already what it lacks: Feishu
// asks the owner about the difference, and its groups stay.
func startRegistration(ctx context.Context, h *Hub, botName, brand, profile, app string) (feishu.RegistrationStartView, error) {
	brand = feishu.NormalizeBrand(brand)
	botName = strings.TrimSpace(botName)
	if botName == "" {
		botName = say.T("Alex 助理")
	}
	baseURL, larkURL, client := h.feishuRegBases(brand)
	if profile != "" {
		if standIn := feishuStandIn(h, h.GetFeishuConfig(ctx)); standIn != "" {
			baseURL = feishu.NormalizeHTTPSBaseURL(standIn)
			larkURL = baseURL
		}
	}

	var beginRes feishu.RegistrationBeginResponse
	if err := feishu.PostRegistrationForm(ctx, client, baseURL+feishu.RegistrationEndpointPath, url.Values{
		"action":            {"begin"},
		"archetype":         {"PersonalAgent"},
		"auth_method":       {"client_secret"},
		"request_user_info": {"open_id"},
	}, &beginRes); err != nil {
		return feishu.RegistrationStartView{}, say.Errorf("飞书一键创建初始化失败: %w", err)
	}
	if beginRes.Error != "" {
		return feishu.RegistrationStartView{}, say.Errorf("飞书一键创建返回错误: %s (%s)", beginRes.Error, beginRes.ErrorDescription)
	}
	if beginRes.DeviceCode == "" || beginRes.VerificationURIComplete == "" {
		return feishu.RegistrationStartView{}, say.Errorf("飞书一键创建返回缺少 device_code 或确认链接")
	}

	u, err := url.Parse(beginRes.VerificationURIComplete)
	if err != nil {
		return feishu.RegistrationStartView{}, say.Errorf("解析确认链接失败: %w", err)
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
	encoded, err := feishu.EncodeAddons(feishu.DefaultALEXBotAddons())
	if err != nil {
		return feishu.RegistrationStartView{}, err
	}
	q.Set("addons", encoded)
	u.RawQuery = q.Encode()
	createURL := u.String()

	qrSVG, err := feishu.RenderQRSVG(createURL)
	if err != nil {
		return feishu.RegistrationStartView{}, err
	}

	interval := time.Duration(beginRes.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	expiresIn := time.Duration(beginRes.ExpiresIn) * time.Second
	if expiresIn <= 0 {
		expiresIn = feishu.DefaultRegistrationTimeout
	}
	now := h.now()
	expiresAt := now.Add(expiresIn)
	sessID := domain.NewID("freg")

	h.feishuMgr.mu.Lock()
	if h.feishuMgr.regSessions == nil {
		h.feishuMgr.regSessions = make(map[string]*feishu.RegistrationSession)
	}
	for k, s := range h.feishuMgr.regSessions {
		if now.After(s.ExpiresAt) {
			delete(h.feishuMgr.regSessions, k)
		}
	}
	h.feishuMgr.regSessions[sessID] = &feishu.RegistrationSession{
		ID:         sessID,
		DeviceCode: beginRes.DeviceCode,
		BaseURL:    baseURL,
		LarkURL:    larkURL,
		Brand:      brand,
		BotName:    botName,
		Profile:    profile,
		App:        app,
		ExpiresAt:  expiresAt,
		Interval:   interval,
	}
	h.feishuMgr.mu.Unlock()

	domainHost := feishu.DefaultAccountsDomain
	if parsed, err := url.Parse(baseURL); err == nil && parsed.Host != "" {
		domainHost = parsed.Host
	}

	return feishu.RegistrationStartView{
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
func (h *Hub) PollFeishuRegistration(ctx context.Context, sessionID string) (feishu.RegistrationPollView, error) {
	h.feishuMgr.mu.Lock()
	s := h.feishuMgr.regSessions[sessionID]
	httpClient := h.feishuMgr.regHTTPClient
	h.feishuMgr.mu.Unlock()

	if s == nil {
		return feishu.RegistrationPollView{Status: "expired", Error: say.T("注册会话不存在或已过期")}, nil
	}
	if h.now().After(s.ExpiresAt) {
		h.feishuMgr.mu.Lock()
		delete(h.feishuMgr.regSessions, sessionID)
		h.feishuMgr.mu.Unlock()
		return feishu.RegistrationPollView{Status: "expired"}, nil
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}

	baseURL := s.BaseURL
	for attempt := range 2 {
		var res feishu.RegistrationPollResponse
		if err := feishu.PostRegistrationForm(ctx, httpClient, baseURL+feishu.RegistrationEndpointPath, url.Values{
			"action":      {"poll"},
			"device_code": {s.DeviceCode},
		}, &res); err != nil {
			return feishu.RegistrationPollView{}, say.Errorf("查询飞书创建状态失败: %w", err)
		}
		if res.UserInfo != nil && res.UserInfo.TenantBrand == "lark" && baseURL != s.LarkURL && attempt == 0 {
			baseURL = s.LarkURL
			h.feishuMgr.mu.Lock()
			s.BaseURL = s.LarkURL
			s.Brand = "lark"
			h.feishuMgr.mu.Unlock()
			continue
		}
		if res.ClientID != "" && res.ClientSecret != "" {
			brand := s.Brand
			ownerOpenID := ""
			if res.UserInfo != nil {
				ownerOpenID = strings.TrimSpace(res.UserInfo.OpenID)
				if res.UserInfo.TenantBrand != "" {
					brand = feishu.NormalizeBrand(res.UserInfo.TenantBrand)
				}
			}
			if s.App != "" && strings.TrimSpace(res.ClientID) != s.App {
				h.feishuMgr.mu.Lock()
				delete(h.feishuMgr.regSessions, sessionID)
				h.feishuMgr.mu.Unlock()
				return feishu.RegistrationPollView{}, say.Errorf("你确认的是另一个应用，这个机器人没有动。请重新取二维码，确认时不要换应用")
			}
			if s.Profile != "" {
				bot := domain.ProfileBot{AppID: strings.TrimSpace(res.ClientID), Brand: brand, Owner: ownerOpenID}
				err := takeProfileBot(ctx, h, s.Profile, bot, res.ClientSecret)
				h.feishuMgr.mu.Lock()
				delete(h.feishuMgr.regSessions, sessionID)
				h.feishuMgr.mu.Unlock()
				return feishu.RegistrationPollView{Status: "completed", AppID: bot.AppID, OwnerOpenID: bot.Owner, Brand: brand, DisplayName: s.BotName}, err
			}
			cur := h.GetFeishuConfig(ctx)
			cur.Enabled = true
			cur.Mode = "ws"
			cur.Brand = brand
			if s.App == "" || cur.DisplayName == "" {
				cur.DisplayName = s.BotName
			}
			if cur.AppID != strings.TrimSpace(res.ClientID) {
				cur.BotOpenID = "" // every app numbers its bot differently
			}
			cur.AppID = strings.TrimSpace(res.ClientID)
			cur.OwnerOpenID = ownerOpenID
			if _, err := h.SaveFeishuConfigWithSecret(ctx, cur, res.ClientSecret, true); err != nil {
				return feishu.RegistrationPollView{}, err
			}
			h.feishuMgr.mu.Lock()
			delete(h.feishuMgr.regSessions, sessionID)
			h.feishuMgr.mu.Unlock()

			var lacks []string
			if client, ok := h.getFeishuClient(ctx).(*feishu.OpenLarkClient); ok && s.App != "" {
				lacks = noteLacks(ctx, h, client, cur.AppID)
			}
			st := h.FeishuStatus(ctx)
			return feishu.RegistrationPollView{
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
			return feishu.RegistrationPollView{
				Status:      "pending",
				IntervalSec: int(s.Interval / time.Second),
			}, nil
		case "slow_down":
			h.feishuMgr.mu.Lock()
			s.Interval += 5 * time.Second
			nextSec := int(s.Interval / time.Second)
			h.feishuMgr.mu.Unlock()
			return feishu.RegistrationPollView{
				Status:      "pending",
				IntervalSec: nextSec,
			}, nil
		case "access_denied":
			h.feishuMgr.mu.Lock()
			delete(h.feishuMgr.regSessions, sessionID)
			h.feishuMgr.mu.Unlock()
			return feishu.RegistrationPollView{Status: "denied"}, nil
		case "expired_token":
			h.feishuMgr.mu.Lock()
			delete(h.feishuMgr.regSessions, sessionID)
			h.feishuMgr.mu.Unlock()
			return feishu.RegistrationPollView{Status: "expired"}, nil
		default:
			return feishu.RegistrationPollView{}, say.Errorf("飞书创建失败: %s (%s)", res.Error, res.ErrorDescription)
		}
	}
	return feishu.RegistrationPollView{Status: "pending", IntervalSec: int(s.Interval / time.Second)}, nil
}
