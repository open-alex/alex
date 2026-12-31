package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"strconv"
	"strings"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// ErrUserDeliveryUnknown requires reconciliation, including after a restart
// or a fresh authorization. It cannot be treated as a rejected send.
var ErrUserDeliveryUnknown = say.Errorf("没有收到可核对的飞书本人消息回执，结果未知，请先核对单聊，勿重复发送")

// The chat and reply anchors come only from Feishu receipts. Never accept
// either a chat ID or a time window supplied by a model.
type UserReceipt struct {
	ID   string `json:"message_id"`
	Chat string `json:"chat_id"`
	At   int64  `json:"sent_ms"`
}

func (d *UserDM) Send(ctx context.Context, text, name string, photo []byte, idem string) (UserReceipt, error) {
	var none UserReceipt
	if !d.Ready() || CheckDMAddress(d.email) != nil || (text == "") == (len(photo) == 0) || idem == "" {
		return none, say.Errorf("需要有效的本人授权和一条文字或一张图片")
	}
	user := larkcore.WithUserAccessToken(d.token)
	kind, body := "text", map[string]string{"text": text}
	if len(photo) > 0 {
		if _, _, err := image.DecodeConfig(bytes.NewReader(photo)); err != nil || FitsACard(protocol.TurnFileResult{Name: name, Size: int64(len(photo)), Data: photo}) != nil {
			return none, say.Errorf("图片格式或大小不支持")
		}
		resp, err := d.client.client.Im.Image.Create(ctx, larkim.NewCreateImageReqBuilder().Body(larkim.NewCreateImageReqBodyBuilder().ImageType("message").Image(bytes.NewReader(photo)).Build()).Build(), user)
		if err != nil || !resp.Success() || resp.Data == nil || DerefStrPtr(resp.Data.ImageKey) == "" {
			return none, say.Errorf("图片未能以本人身份上传，未发送消息")
		}
		kind, body = "image", map[string]string{"image_key": *resp.Data.ImageKey}
	}
	content, _ := json.Marshal(body)
	req := larkim.NewCreateMessageReqBuilder().ReceiveIdType("email").Body(larkim.NewCreateMessageReqBodyBuilder().
		ReceiveId(d.email).MsgType(kind).Content(string(content)).Uuid(normalizeFeishuUUID(idem)).Build()).Build()
	resp, err := d.client.client.Im.Message.Create(ctx, req, user)
	unknown := ErrUserDeliveryUnknown
	if err != nil || resp == nil || resp.ApiResp == nil || resp.StatusCode >= 500 || resp.StatusCode == 408 {
		return none, unknown
	}
	if !resp.Success() {
		return none, say.Errorf("飞书未确认本人代发，错误码 %d", resp.Code)
	}
	m := resp.Data
	if m == nil || m.Sender == nil || DerefStrPtr(m.Sender.Id) != d.owner || DerefStrPtr(m.Sender.SenderType) != "user" || DerefStrPtr(m.MsgType) != kind {
		return none, unknown
	}
	ms, err := strconv.ParseInt(DerefStrPtr(m.CreateTime), 10, 64)
	r := UserReceipt{ID: DerefStrPtr(m.MessageId), Chat: DerefStrPtr(m.ChatId), At: ms}
	if err != nil || ms <= 0 || !IsValidMessageID(r.ID) || !strings.HasPrefix(r.Chat, "oc_") || (d.chat != "" && d.chat != r.Chat) {
		return none, unknown
	}
	d.chat = r.Chat
	d.sent[r.ID] = ms
	return r, nil
}

type UserReply struct {
	ID   string `json:"message_id"`
	Text string `json:"text"`
}

// Replies returns only the other person's text quoting a message sent for
// this task. Unrelated messages, recalled messages and files stay out.
func (d *UserDM) Replies(ctx context.Context, anchor string) ([]UserReply, error) {
	since, ok := d.sent[anchor]
	if !d.Ready() || !ok || d.chat == "" {
		return nil, say.Errorf("只能核对本次授权中已发送消息的回复")
	}
	replies := []UserReply{}
	token := ""
	for range 5 {
		b := larkim.NewListMessageReqBuilder().ContainerIdType("chat").ContainerId(d.chat).
			SortType("ByCreateTimeDesc").StartTime(strconv.FormatInt(since/1000, 10)).PageSize(50)
		if token != "" {
			b.PageToken(token)
		}
		r, err := d.client.client.Im.Message.List(ctx, b.Build(), larkcore.WithUserAccessToken(d.token))
		if err != nil || !r.Success() || r.Data == nil {
			return nil, say.Errorf("未能读取本人单聊回复，状态未知")
		}
		for _, m := range r.Data.Items {
			if m == nil || m.Sender == nil || DerefStrPtr(m.ChatId) != d.chat || DerefStrPtr(m.ParentId) != anchor ||
				DerefStrPtr(m.MsgType) != "text" || m.Body == nil || (m.Deleted != nil && *m.Deleted) {
				continue
			}
			sender := DerefStrPtr(m.Sender.Id)
			ms, e := strconv.ParseInt(DerefStrPtr(m.CreateTime), 10, 64)
			if e != nil || ms < since || !strings.HasPrefix(sender, "ou_") || sender == d.owner || DerefStrPtr(m.Sender.SenderType) != "user" {
				continue
			}
			var v struct{ Text string }
			if json.Unmarshal([]byte(DerefStrPtr(m.Body.Content)), &v) != nil || v.Text == "" {
				continue
			}
			replies = append(replies, UserReply{ID: DerefStrPtr(m.MessageId), Text: protocol.MaskText(protocol.Scrub(v.Text), 2048)})
		}
		if r.Data.HasMore == nil {
			break
		}
		if !*r.Data.HasMore {
			return replies, nil
		}
		token = DerefStrPtr(r.Data.PageToken)
		if token == "" {
			break
		}
	}
	return nil, say.Errorf("未读全对应时段的消息，无法确认全部回复")
}

func (d *UserDM) HasSent(id string) bool { _, ok := d.sent[id]; return ok }
