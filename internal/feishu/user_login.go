package feishu

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/say"
)

// Never ask for offline access. Only the Hub holds a user token, in memory,
// for one conversation with one person. Its lifetime cannot exceed Feishu's.
const UserDMScopes = "im:message im:message.send_as_user im:resource im:message.p2p_msg:get_as_user"

type UserDM struct {
	client                          *OpenLarkClient
	owner, email, code, token, chat string
	verify                          string
	expires, next                   time.Time
	interval                        time.Duration
	sent                            map[string]int64
}

func (c *OpenLarkClient) CheckUserApp(ctx context.Context, app, name string) error {
	if app == "" || app != c.appID || name == "" {
		return say.Errorf("飞书应用与绑定不符")
	}
	id, actual, err := c.botIdentity(ctx)
	if err != nil || id == "" || actual != name {
		return say.Errorf("未核实绑定的飞书应用名称，未启动用户授权")
	}
	return nil
}

func (c *OpenLarkClient) accounts() string {
	if c.brand == "lark" {
		return "https://" + DefaultLarkAccountsDomain
	}
	return "https://" + DefaultAccountsDomain
}

// Same device grant as the official CLI. A redirect or a transport error must
// never send a client secret off-site, or put a token in a diagnostic.
func (c *OpenLarkClient) deviceRequest(ctx context.Context, path string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.accounts()+path, strings.NewReader(form.Encode()))
	if err != nil {
		return say.Errorf("无法建立飞书授权请求")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if form.Get("device_code") == "" {
		req.SetBasicAuth(c.appID, c.appSecret)
	}
	return c.userResponse(req, out)
}

func (c *OpenLarkClient) userResponse(req *http.Request, out any) error {
	client := *c.HTTPClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	r, err := client.Do(req)
	if err != nil {
		return say.Errorf("飞书授权服务未响应")
	}
	defer func() { _ = r.Body.Close() }()
	if r.StatusCode != http.StatusOK && r.StatusCode != http.StatusBadRequest {
		return say.Errorf("飞书授权服务返回 HTTP %d", r.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		return say.Errorf("无法读取飞书授权结果")
	}
	if r.StatusCode != http.StatusOK {
		var rejected struct {
			Error string `json:"error"`
		}
		if req.URL.Path != "/oauth/v3/token" || json.Unmarshal(b, &rejected) != nil || (rejected.Error != "authorization_pending" && rejected.Error != "slow_down") {
			return say.Errorf("飞书拒绝了授权请求，请核对应用权限或重新授权")
		}
	}
	if json.Unmarshal(b, out) != nil {
		return say.Errorf("无法读取飞书授权结果")
	}
	return nil
}

func (c *OpenLarkClient) BeginUserDM(ctx context.Context, owner, email string) (*UserDM, error) {
	if owner == "" || email == "" {
		return nil, say.Errorf("缺少飞书本人或收件人")
	}
	var v struct {
		Code     string `json:"device_code"`
		Verify   string `json:"verification_uri_complete"`
		Expires  int    `json:"expires_in"`
		Interval int    `json:"interval"`
	}
	if err := c.deviceRequest(ctx, "/oauth/v1/device_authorization", url.Values{"client_id": {c.appID}, "scope": {UserDMScopes}}, &v); err != nil {
		return nil, err
	}
	u, err := url.Parse(v.Verify)
	if err != nil || u.Scheme != "https" || u.User != nil || !slices.Contains([]string{DefaultAccountsDomain, DefaultLarkAccountsDomain, "open.feishu.cn", "open.larksuite.com"}, u.Host) || v.Code == "" || v.Expires <= 0 {
		return nil, say.Errorf("飞书没有返回可验证的授权入口，请检查应用的用户权限及设备授权设置")
	}
	interval := time.Duration(min(max(v.Interval, 5), 60)) * time.Second
	return &UserDM{client: c, email: email, owner: owner, code: v.Code, verify: v.Verify, next: time.Now().Add(interval), interval: interval, expires: time.Now().Add(time.Duration(min(v.Expires, 900)) * time.Second)}, nil
}

func (d *UserDM) Expires() time.Time      { return d.expires }
func (d *UserDM) Ready() bool             { return d.token != "" && time.Now().Before(d.expires) }
func (d *UserDM) VerificationURL() string { return d.verify }

// Complete once when the owner returns. Verify the actual identity and scopes
// before the credential can be used for any IM request.
func (d *UserDM) Complete(ctx context.Context) error {
	if d.Ready() {
		return nil
	}
	if d.code == "" || !time.Now().Before(d.expires) {
		return say.Errorf("授权已失效，请重新开始")
	}
	if time.Now().Before(d.next) {
		return say.Errorf("飞书尚未到下一次核对时间")
	}
	c := d.client
	var v struct {
		Token   string `json:"access_token"`
		Expires int    `json:"expires_in"`
		Scope   string `json:"scope"`
		Error   string `json:"error"`
		Type    string `json:"token_type"`
	}
	d.next = time.Now().Add(d.interval)
	if err := c.deviceRequest(ctx, "/oauth/v3/token", url.Values{
		"client_id": {c.appID}, "client_secret": {c.appSecret}, "device_code": {d.code},
		"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"},
	}, &v); err != nil {
		return err
	}
	if v.Error == "authorization_pending" || v.Error == "slow_down" {
		if v.Error == "slow_down" {
			d.interval += 5 * time.Second
			d.next = time.Now().Add(d.interval)
		}
		return say.Errorf("还在等本人确认飞书授权")
	}
	d.code, d.verify = "", ""
	if v.Error != "" || v.Token == "" || v.Expires <= 30 || !strings.EqualFold(v.Type, "Bearer") {
		return say.Errorf("未获得有效飞书用户授权，请重新开始")
	}
	granted := strings.Fields(v.Scope)
	for _, scope := range strings.Fields(UserDMScopes) {
		if !slices.Contains(granted, scope) {
			return say.Errorf("飞书用户授权缺少 %s", scope)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/open-apis/authen/v1/user_info", nil)
	if err != nil {
		return say.Errorf("无法核实授权账号")
	}
	req.Header.Set("Authorization", "Bearer "+v.Token)
	var who struct {
		Code *int
		Data struct {
			OpenID string `json:"open_id"`
		}
	}
	if c.userResponse(req, &who) != nil || who.Code == nil || *who.Code != 0 || who.Data.OpenID != d.owner {
		return say.Errorf("授权账号与 Alex 绑定的本人不一致或未能核实")
	}
	d.expires = time.Now().Add(time.Duration(min(v.Expires, 7200)-30) * time.Second)
	d.token = v.Token
	d.sent = make(map[string]int64)
	return nil
}

// Drop the local session even when Feishu cannot confirm revocation.
func (d *UserDM) Close(ctx context.Context) error {
	c, token := d.client, d.token
	*d = UserDM{}
	if token == "" {
		return nil
	}
	form := url.Values{"client_id": {c.appID}, "client_secret": {c.appSecret}, "token": {token}, "token_type_hint": {"access_token"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.accounts()+"/oauth/v1/revoke", strings.NewReader(form.Encode()))
	if err != nil {
		return say.Errorf("本地已断开，飞书撤销未确认")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := *c.HTTPClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return say.Errorf("本地已断开，飞书撤销未确认")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return say.Errorf("本地已断开，飞书撤销未确认")
	}
	return nil
}

// A tenant grant with the same name does not imply user authorization.
func (c *OpenLarkClient) UserScopeStatus(ctx context.Context) map[string]string {
	ver, err := c.publishedVersion(ctx, c.appID)
	result := map[string]string{}
	for _, scope := range strings.Fields(UserDMScopes) {
		result[scope] = "unknown"
		if err != nil || ver == nil || ver.Scopes == nil {
			continue
		}
		result[scope] = "missing"
		for _, item := range ver.Scopes {
			if item == nil || DerefStrPtr(item.Scope) != scope {
				continue
			}
			if len(item.TokenTypes) == 0 {
				result[scope] = "unknown"
			}
			if slices.Contains(item.TokenTypes, "user") {
				result[scope] = "enabled"
				break
			}
		}
	}
	return result
}
