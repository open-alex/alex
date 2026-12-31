package hub

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
)

type userSessions struct {
	mu    sync.Mutex
	rooms map[domain.ThreadID]*userRoom
}

type userRoom struct {
	id, app, brand, owner, name, email string
	dm                                 *feishu.UserDM
	timer                              *time.Timer
}

func (s *userSessions) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.rooms {
		r.timer.Stop()
	}
	s.rooms = nil
}

// Expiry, revocation and request handling are serialized. An old timer can
// neither keep the credential alive nor dismiss a later authorization.
func (s *userSessions) expire(thread domain.ThreadID, r *userRoom) {
	if r.timer != nil {
		r.timer.Stop()
	}
	id, until := r.id, r.dm.Expires()
	r.timer = time.AfterFunc(time.Until(until), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if cur := s.rooms[thread]; cur != nil && cur.id == id && cur.dm.Expires().Equal(until) {
			delete(s.rooms, thread)
		}
	})
}

// An unknown delivery blocks another send for this task and peer even
// across OAuth renewal. Neither a new access token nor changing senders
// is evidence that the original message failed.
func userDeliveryKey(thread domain.ThreadID, email string) string {
	return "feishu-user-delivery:" + domain.ComputeHash(string(thread), strings.ToLower(email))
}

func checkUserDelivery(ctx context.Context, h *Hub, thread domain.ThreadID, email string) error {
	_, e := h.store.GetSystemState(ctx, userDeliveryKey(thread, email))
	if errors.Is(e, sql.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	return feishu.ErrUserDeliveryUnknown
}

type userContact struct {
	Action string `json:"action"`
	App    string `json:"app"`
	Email  string `json:"email"`
}

func userConfig(ctx context.Context, h *Hub, q userContact) (domain.FeishuConfig, error) {
	if err := feishu.CheckDMAddress(q.Email); err != nil {
		return domain.FeishuConfig{}, err
	}
	if strings.TrimSpace(q.App) == "" || len(q.App) > 256 || strings.ContainsAny(q.App, "\r\n") {
		return domain.FeishuConfig{}, say.Errorf("请指定飞书应用名")
	}
	cfg, err := readFeishuConfig(ctx, h)
	if err != nil || !cfg.Enabled || cfg.Mode != "ws" || cfg.AppID == "" || !cfg.HasAppSecret || !feishu.KnowsOwner(cfg) {
		return domain.FeishuConfig{}, say.Errorf("请先绑定并启用飞书应用和本人账号")
	}
	return cfg, nil
}

func (r *userRoom) matches(cfg domain.FeishuConfig, q userContact) bool {
	return r != nil && r.app == cfg.AppID && r.brand == cfg.Brand && r.owner == cfg.OwnerOpenID && r.name == q.App && r.email == q.Email && time.Now().Before(r.dm.Expires())
}

func (c *builtinCall) UserAuth(ctx context.Context) (any, error) {
	h := c.g.hub
	var q userContact
	if c.trustDomain != domain.TrustDomainOwner || !h.extensionOwner(ctx, c.sess) || json.Unmarshal(c.args, &q) != nil {
		return nil, say.Errorf("只有本人可以连接飞书用户账号")
	}
	s, thread := &h.feishuMgr.userDMs, c.th.ID
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg, err := userConfig(ctx, h, q)
	if err != nil {
		return nil, err
	}
	room := s.rooms[thread]
	if room != nil && !time.Now().Before(room.dm.Expires()) {
		delete(s.rooms, thread)
		room = nil
	}
	if room != nil && !room.matches(cfg, q) {
		return nil, say.Errorf("本对话已有其他收件人或应用，请先断开原授权")
	}
	if q.Action == "close" {
		if room != nil {
			delete(s.rooms, thread)
			room.timer.Stop()
			if err := room.dm.Close(ctx); err != nil {
				return nil, err
			}
		}
		return map[string]any{"status": "closed"}, nil
	}
	client, ok := h.getFeishuClient(ctx).(*feishu.OpenLarkClient)
	if !ok || cfg.Brand != client.Brand() {
		return nil, say.Errorf("无法使用绑定的飞书应用")
	}
	if err = client.CheckUserApp(ctx, cfg.AppID, q.App); err != nil {
		return nil, err
	}
	switch q.Action {
	case "status":
		if e := checkUserDelivery(ctx, h, thread, q.Email); e != nil {
			return nil, e
		}
		if room == nil {
			return map[string]any{"status": "not_connected", "app_user_scopes": client.UserScopeStatus(ctx)}, nil
		}
	case "start":
		if room == nil {
			dm, e := client.BeginUserDM(ctx, cfg.OwnerOpenID, q.Email)
			if e != nil {
				return nil, e
			}
			room = &userRoom{id: domain.NewID("dm"), app: cfg.AppID, brand: cfg.Brand, owner: cfg.OwnerOpenID, name: q.App, email: q.Email, dm: dm}
			if s.rooms == nil {
				s.rooms = make(map[domain.ThreadID]*userRoom)
			}
			s.rooms[thread] = room
			s.expire(thread, room)
		}
	case "finish":
		if room == nil {
			return nil, say.Errorf("请先开始一次本人授权")
		}
		if err = room.dm.Complete(ctx); err != nil {
			if room.dm.VerificationURL() == "" {
				delete(s.rooms, thread)
				room.timer.Stop()
			}
			return nil, err
		}
		s.expire(thread, room)
	default:
		return nil, say.Errorf("未知的飞书授权操作")
	}
	result := map[string]any{"status": "ready", "expires_at": room.dm.Expires()}
	if !room.dm.Ready() {
		result["status"] = "pending"
		if q.Action == "start" {
			result["verification_url"] = room.dm.VerificationURL()
		}
	}
	return result, nil
}

type userDMRequest struct {
	userContact
	Text      string `json:"text,omitempty"`
	Picture   string `json:"picture,omitempty"`
	MessageID string `json:"message_id,omitempty"`
}

type userDMGrant struct {
	userDMRequest
	Authorization string `json:"authorization_id"`
	Asset         string `json:"asset_id,omitempty"`
}

func bindUserDM(ctx context.Context, h *Hub, thread domain.ThreadID, raw json.RawMessage) (json.RawMessage, error) {
	var q userDMRequest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if !json.Valid(raw) || dec.Decode(&q) != nil {
		return nil, say.Errorf("飞书单聊参数无效")
	}
	s := &h.feishuMgr.userDMs
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bind(ctx, h, thread, q)
}

func (s *userSessions) bind(ctx context.Context, h *Hub, thread domain.ThreadID, q userDMRequest) (json.RawMessage, error) {
	cfg, err := userConfig(ctx, h, q.userContact)
	if err != nil {
		return nil, err
	}
	room := s.rooms[thread]
	if !room.matches(cfg, q.userContact) || !room.dm.Ready() {
		return nil, say.Errorf("本对话与该联系人之间没有有效的飞书本人授权")
	}
	if q.Action == "send" {
		if e := checkUserDelivery(ctx, h, thread, q.Email); e != nil {
			return nil, e
		}
	}
	grant := userDMGrant{userDMRequest: q, Authorization: room.id}
	switch {
	case q.Action == "send" && q.MessageID == "" && q.Text == "" && q.Picture != "":
		raw, _ := json.Marshal(privateImageRequest{Email: q.Email, Picture: q.Picture, Bot: q.App})
		bound, e := bindPrivateImage(ctx, h, thread, raw)
		if e != nil {
			return nil, e
		}
		var pic privateImageGrant
		if json.Unmarshal(bound, &pic) != nil || pic.App != room.app || pic.Asset == "" {
			return nil, say.Errorf("图片或应用发生变化")
		}
		grant.Asset = pic.Asset
	case q.Action == "send" && q.MessageID == "" && q.Picture == "" && strings.TrimSpace(q.Text) != "":
		if len(q.Text) > 2000 || scrub(q.Text) != q.Text || strings.Contains(q.Text, "://") {
			return nil, say.Errorf("单聊内容过长或含链接、凭据，请修改后再申请")
		}
	case q.Action == "replies" && q.Text == "" && q.Picture == "" && room.dm.HasSent(q.MessageID):
	default:
		return nil, say.Errorf("请选择一张图片、一条文字或本次发送的一条消息的回复")
	}
	return json.Marshal(grant)
}

func (c *builtinCall) UserDM(ctx context.Context) (any, error) {
	h := c.g.hub
	var q userDMGrant
	if c.trustDomain != domain.TrustDomainOwner || !h.extensionOwner(ctx, c.sess) || json.Unmarshal(c.args, &q) != nil || q.Authorization == "" {
		return nil, say.Errorf("只有本人可以要求飞书代发或读取回复")
	}
	s := &h.feishuMgr.userDMs
	s.mu.Lock()
	defer s.mu.Unlock()
	bound, err := s.bind(ctx, h, c.th.ID, q.userDMRequest)
	if err != nil || !bytes.Equal(bound, c.args) {
		return nil, say.Errorf("授权、图片或联系人已变化，请重新确认")
	}
	room := s.rooms[c.th.ID]
	if q.Action == "replies" {
		replies, e := room.dm.Replies(ctx, q.MessageID)
		if e != nil {
			return nil, e
		}
		return map[string]any{"trust_origin": "external", "replies": replies, "coverage": "direct quoted text only"}, nil
	}
	var name string
	var data []byte
	if q.Asset != "" {
		name, data, err = approvedPicture(ctx, h, q.Asset)
		if err != nil {
			return nil, err
		}
	}
	key := userDeliveryKey(c.th.ID, q.Email)
	if !h.store.ClaimAction(ctx, key) {
		return nil, feishu.ErrUserDeliveryUnknown
	}
	r, err := room.dm.Send(ctx, q.Text, name, data, domain.NewID("send"))
	if errors.Is(err, feishu.ErrUserDeliveryUnknown) {
		return nil, err
	}
	// Only a definite rejection or a validated receipt closes the attempt.
	if removed, e := h.store.TakeSystemState(context.WithoutCancel(ctx), key, "pending"); e != nil || !removed {
		return nil, feishu.ErrUserDeliveryUnknown
	}
	if err != nil {
		return nil, err
	}
	return map[string]string{"status": "sent", "as": "user", "message_id": r.ID}, nil
}
