package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/mail"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
)

// A title can be reused, and a bot can be rebound while a decision is pending.
// Only the Hub fills in the immutable identifiers on the approval.
type privateImageRequest struct {
	Email   string `json:"email"`
	Picture string `json:"picture"`
	Bot     string `json:"bot"`
}

type privateImageGrant struct {
	privateImageRequest
	Asset string `json:"asset_id"`
	App   string `json:"app_id"`
	Brand string `json:"brand"`
}

func bindPrivateImage(ctx context.Context, h *Hub, thread domain.ThreadID, raw json.RawMessage) (json.RawMessage, error) {
	var q privateImageRequest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if !json.Valid(raw) || dec.Decode(&q) != nil ||
		strings.TrimSpace(q.Bot) == "" || strings.TrimSpace(q.Picture) == "" ||
		len(q.Bot) > 256 || len(q.Picture) > 512 || strings.ContainsAny(q.Bot+q.Picture, "\r\n") {
		return nil, say.Errorf("请指定飞书机器人、一个收件人的企业邮箱和本对话中的图片标题")
	}
	if err := checkDMAddress(q.Email); err != nil {
		return nil, err
	}
	cfg, err := readFeishuConfig(ctx, h)
	if err != nil || !cfg.Enabled || cfg.Mode != "ws" || cfg.AppID == "" || !cfg.HasAppSecret || !feishu.KnowsOwner(cfg) {
		return nil, say.Errorf("请先绑定并启用本人的飞书机器人")
	}
	items, err := h.store.ProductsIn(ctx, thread)
	if err != nil {
		return nil, err
	}
	grant := privateImageGrant{privateImageRequest: q, App: cfg.AppID, Brand: cfg.Brand}
	for _, p := range items {
		if p.Title != q.Picture || p.Kind != "picture" || (p.State != "ready" && p.State != "in_effect") {
			continue
		}
		if grant.Asset != "" || p.Asset == "" {
			return nil, say.Errorf("需要本对话里标题唯一、有留存副本的图片")
		}
		grant.Asset = p.Asset
	}
	if grant.Asset == "" || h.assets == nil {
		return nil, say.Errorf("本对话中没有这张已备好的图片")
	}
	return json.Marshal(grant)
}

func (c *builtinCall) PrivateImage(ctx context.Context) (any, error) {
	h := c.g.hub
	var q privateImageGrant
	if c.trustDomain != domain.TrustDomainOwner || !h.extensionOwner(ctx, c.sess) || json.Unmarshal(c.args, &q) != nil || q.Asset == "" {
		return nil, say.Errorf("只有本人可以要求私发图片")
	}
	raw, _ := json.Marshal(q.privateImageRequest)
	bound, err := bindPrivateImage(ctx, h, c.th.ID, raw)
	if err != nil || !bytes.Equal(bound, c.args) {
		return nil, say.Errorf("机器人或图片已变化，请重新确认")
	}
	name, data, err := approvedPicture(ctx, h, q.Asset)
	if err != nil {
		return nil, err
	}
	client, ok := h.getFeishuClient(ctx).(*feishu.OpenLarkClient)
	if !ok || client.Brand() != q.Brand {
		return nil, say.Errorf("当前飞书连接不支持机器人私发图片")
	}
	id, err := client.SendPrivateImage(ctx, q.App, q.Bot, q.Email, name, data, "private-image:"+string(c.th.ID)+":"+string(bound))
	if err != nil {
		return nil, err
	}
	return map[string]string{"message_id": id, "status": "sent"}, nil
}

func checkDMAddress(email string) error {
	addr, err := mail.ParseAddress(email)
	if err != nil || len(email) > 254 || addr.Address != email || strings.ContainsAny(email, " \t\r\n,;<>") {
		return say.Errorf("私信需要一位收件人的完整企业邮箱")
	}
	return nil
}

func approvedPicture(ctx context.Context, h *Hub, asset string) (string, []byte, error) {
	meta, f, err := h.assets.Open(ctx, asset, domain.VisibilityPrivate)
	if err != nil {
		return "", nil, say.Errorf("读不到已批准的图片，没有发送")
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, feishu.MaxPicture+1))
	sum := sha256.Sum256(data)
	if err != nil || int64(len(data)) != meta.SizeBytes || hex.EncodeToString(sum[:]) != meta.SHA256 {
		return "", nil, say.Errorf("图片太大或与留存副本不符，没有发送")
	}
	return meta.Name, data, nil
}
