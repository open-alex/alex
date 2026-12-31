package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"net/mail"
	"strings"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// SendPrivateImage has one destination. An open_id from a directory lookup
// through another app is not portable, so use the verified corporate email.
// No reply chain, chat fallback, caption, user token or other bot is involved.
func (c *OpenLarkClient) SendPrivateImage(ctx context.Context, app, bot, email, name string, data []byte, idem string) (string, error) {
	if app == "" || app != c.appID || bot == "" || CheckDMAddress(email) != nil || idem == "" {
		return "", say.Errorf("飞书应用或收件人不符，没有发送")
	}
	if _, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil || FitsACard(protocol.TurnFileResult{Name: name, Size: int64(len(data)), Data: data}) != nil {
		return "", say.Errorf("请选择不超过 10 MB 的 PNG、JPEG 或 GIF 图片")
	}
	id, actual, err := c.botIdentity(ctx)
	if err != nil || id == "" || actual != bot {
		return "", say.Errorf("无法确认绑定的飞书机器人名称，没有上传图片")
	}
	key, err := c.UploadPicture(ctx, bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	if key == "" {
		return "", say.Errorf("飞书未返回图片标识，没有发送")
	}
	content, _ := json.Marshal(map[string]string{"image_key": key})
	msg, err := c.createMessageWithRetry(ctx, "email", email, "image", string(content), normalizeFeishuUUID(idem))
	var api *APIError
	if errors.As(err, &api) {
		return "", err
	}
	if err != nil || !IsValidMessageID(msg) {
		return "", say.Errorf("未收到飞书的有效消息回执，发送结果未知，请先核对会话，避免重复发送")
	}
	return msg, nil
}

// CheckDMAddress accepts a single mailbox, never a group or an open ID.
func CheckDMAddress(email string) error {
	addr, err := mail.ParseAddress(email)
	if err != nil || len(email) > 254 || addr.Address != email || strings.ContainsAny(email, " \t\r\n,;<>") {
		return say.Errorf("私信需要一位收件人的完整企业邮箱")
	}
	return nil
}
