package feishu

import (
	"context"
	"errors"
	"strings"
	"testing"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func TestParseFeishuInboundPostAndErrors(t *testing.T) {
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	fetch := func(_ context.Context, _, fileKey, resType string, _ int64) ([]byte, string, error) {
		if fileKey == "img_ok" && resType == "image" {
			return pngBytes, "err.png", nil
		}
		return nil, "", feishuAPIError{Code: feishuErrMissingScope, Msg: "no permission"}
	}
	postJSON := `{
		"zh_cn": {
			"title": "发布异常",
			"content": [
				[
					{"tag": "text", "text": "核心服务", "style": ["bold"]},
					{"tag": "text", "text": "报错，详见"},
					{"tag": "a", "text": "监控面板", "href": "https://example.com/dash"}
				],
				[{"tag": "img", "image_key": "img_ok"}],
				[{"tag": "img", "image_key": "img_denied"}],
				[{"tag": "code_block", "language": "go", "text": "panic(\"boom\")"}]
			]
		}
	}`
	mentionKey := "@_user_1"
	got := parseFeishuInbound(context.Background(), "om_123", "post", postJSON, []*larkim.MentionEvent{{Key: &mentionKey}}, fetch)
	if len(got.Attachments) != 1 || got.Attachments[0].Name != "err.png" || got.Attachments[0].SourceKey != "img_ok" {
		t.Fatalf("unexpected attachments: %+v", got.Attachments)
	}
	if len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0], "im:resource") {
		t.Fatalf("expected im:resource warning, got %v", got.Warnings)
	}
	for _, want := range []string{
		"# 发布异常",
		"**核心服务**报错，详见[监控面板](https://example.com/dash)",
		"![err.png](attachment:0)",
		"[图片下载失败:",
		"```go\npanic(\"boom\")\n```",
	} {
		if !strings.Contains(got.Text, want) {
			t.Errorf("post markdown missing %q:\n%s", want, got.Text)
		}
	}
}

func TestParseFeishuInboundImageAndUnsupported(t *testing.T) {
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	okFetch := func(_ context.Context, _, _, _ string, _ int64) ([]byte, string, error) {
		return pngBytes, "", nil
	}
	img := parseFeishuInbound(context.Background(), "om_img", "image", `{"image_key":"img_v3_0123456789abcdef"}`, nil, okFetch)
	if len(img.Attachments) != 1 || img.Attachments[0].Kind != "image" || !strings.HasSuffix(img.Attachments[0].Name, ".png") {
		t.Fatalf("unexpected image parse result: %+v", img)
	}

	deniedFetch := func(_ context.Context, _, _, _ string, _ int64) ([]byte, string, error) {
		return nil, "", feishuAPIError{Code: feishuErrMissingScope, Msg: "Access denied"}
	}
	denied := parseFeishuInbound(context.Background(), "om_img2", "image", `{"image_key":"img_x"}`, nil, deniedFetch)
	if !strings.Contains(denied.UnsupportedNotice, "im:resource") {
		t.Fatalf("expected actionable im:resource hint, got %q", denied.UnsupportedNotice)
	}

	sticker := parseFeishuInbound(context.Background(), "om_stk", "sticker", `{}`, nil, okFetch)
	if sticker.UnsupportedNotice == "" || !strings.Contains(sticker.UnsupportedNotice, "sticker") {
		t.Fatalf("expected explicit unsupported notice for sticker, got %+v", sticker)
	}
}

func TestParseFeishuInboundAudio(t *testing.T) {
	okFetch := func(_ context.Context, _, fileKey, resType string, _ int64) ([]byte, string, error) {
		if fileKey != "file_audio_1" || resType != "file" {
			t.Fatalf("unexpected fetch args: %s %s", fileKey, resType)
		}
		return []byte("OggS\x00\x02fakeopus"), "", nil
	}
	got := parseFeishuInbound(context.Background(), "om_aud", "audio", `{"file_key":"file_audio_1","duration":4200}`, nil, okFetch)
	if len(got.Attachments) != 1 || got.Attachments[0].Kind != "audio" || got.Attachments[0].DurationMS != 4200 || !strings.HasSuffix(got.Attachments[0].Name, ".opus") {
		t.Fatalf("unexpected audio parse result: %+v", got)
	}
}

func TestParseFeishuInboundVideoAndMergeForward(t *testing.T) {
	fetch := func(_ context.Context, _, key, resType string, _ int64) ([]byte, string, error) {
		if key == "file_vid" && resType == "file" {
			return []byte{0, 0, 0, 20, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0}, "demo.mp4", nil
		}
		if key == "img_cover" && resType == "image" {
			return []byte{0xff, 0xd8, 0xff, 0xd9}, "cover.jpg", nil
		}
		t.Fatalf("unexpected fetch: %s (%s)", key, resType)
		return nil, "", nil
	}
	vid := parseFeishuInbound(context.Background(), "om_vid", "media", `{"file_key":"file_vid","image_key":"img_cover","duration":6500}`, nil, fetch)
	if len(vid.Attachments) != 1 || vid.Attachments[0].Kind != "video" || vid.Attachments[0].DurationMS != 6500 || len(vid.Attachments[0].PosterData) == 0 {
		t.Fatalf("unexpected video parse result: %+v", vid)
	}

	strPtr := func(s string) *string { return &s }
	fetchTree := func(_ context.Context, msgID string) ([]*larkim.Message, error) {
		if msgID != "om_fwd" {
			return nil, nil
		}
		return []*larkim.Message{
			{MessageId: strPtr("om_fwd"), MsgType: strPtr("merge_forward")},
			{
				MessageId:      strPtr("om_c1"),
				UpperMessageId: strPtr("om_fwd"),
				MsgType:        strPtr("text"),
				CreateTime:     strPtr("1735689600000"),
				Sender:         &larkim.Sender{SenderName: strPtr("Alice")},
				Body:           &larkim.MessageBody{Content: strPtr(`{"text":"接口延迟升高了"}`)},
			},
			{
				MessageId:      strPtr("om_c2"),
				UpperMessageId: strPtr("om_fwd"),
				MsgType:        strPtr("image"),
				CreateTime:     strPtr("1735689660000"),
				Sender:         &larkim.Sender{SenderName: strPtr("Bob")},
				Body:           &larkim.MessageBody{Content: strPtr(`{"image_key":"img_1"}`)},
			},
		}, nil
	}
	fwd := parseFeishuInboundWithTree(context.Background(), "om_fwd", "merge_forward", `{}`, nil, fetch, fetchTree)
	if len(fwd.Attachments) != 1 {
		t.Fatalf("expected 1 forward attachment, got %+v", fwd)
	}
	att := fwd.Attachments[0]
	if att.Kind != "forward" || att.ForwardCount != 2 || len(att.ForwardPreview) != 2 {
		t.Fatalf("unexpected forward metadata: %+v", att)
	}
	md := string(att.Data)
	for _, want := range []string{"Alice", "接口延迟升高了", "Bob", "[图片]"} {
		if !strings.Contains(md, want) {
			t.Errorf("forward markdown missing %q:\n%s", want, md)
		}
	}
}

func TestResolveQuotedMessageWith(t *testing.T) {
	t.Parallel()
	strPtr := func(s string) *string { return &s }
	pngBytes := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	fetchRes := func(_ context.Context, msgID, fileKey, resType string, _ int64) ([]byte, string, error) {
		if msgID == "om_img" && fileKey == "img_q1" && resType == "image" {
			return pngBytes, "shot.png", nil
		}
		return nil, "", errors.New("not found")
	}
	fetchTree := func(_ context.Context, msgID string) ([]*larkim.Message, error) {
		switch msgID {
		case "om_txt":
			return []*larkim.Message{{
				MessageId:  strPtr("om_txt"),
				MsgType:    strPtr("text"),
				CreateTime: strPtr("1735689600000"),
				Sender:     &larkim.Sender{SenderName: strPtr("Alice")},
				Body:       &larkim.MessageBody{Content: strPtr(`{"text":"把 MR !62 的连接池泄漏修掉"}`)},
			}}, nil
		case "om_card":
			return []*larkim.Message{{
				MessageId:  strPtr("om_card"),
				MsgType:    strPtr("interactive"),
				CreateTime: strPtr("1735689600000"),
				Sender:     &larkim.Sender{SenderType: strPtr("app")},
				Body: &larkim.MessageBody{Content: strPtr(`{
					"schema": "2.0",
					"header": {"title": {"tag": "plain_text", "content": "Review MR !62 · 已完成"}},
					"body": {"elements": [
						{"tag": "markdown", "content": "发现 1 项信号量泄漏阻塞项"},
						{"tag": "button", "text": {"tag": "plain_text", "content": "查看详情"}}
					]}
				}`)},
			}}, nil
		case "om_img":
			return []*larkim.Message{{
				MessageId: strPtr("om_img"),
				MsgType:   strPtr("image"),
				Sender:    &larkim.Sender{SenderName: strPtr("Alice")},
				Body:      &larkim.MessageBody{Content: strPtr(`{"image_key":"img_q1"}`)},
			}}, nil
		case "om_no_scope":
			return nil, feishuAPIError{Code: feishuErrMissingScope, Msg: "no permission"}
		case "om_other_chat":
			return []*larkim.Message{{
				MessageId: strPtr("om_other_chat"),
				ChatId:    strPtr("oc_foreign"),
				MsgType:   strPtr("text"),
				Body:      &larkim.MessageBody{Content: strPtr(`{"text":"secret from another chat"}`)},
			}}, nil
		case "om_id_mismatch":
			return []*larkim.Message{{
				MessageId: strPtr("om_different"),
				ChatId:    strPtr("oc_same"),
				MsgType:   strPtr("text"),
				Body:      &larkim.MessageBody{Content: strPtr(`{"text":"wrong item"}`)},
			}}, nil
		default:
			return nil, nil
		}
	}

	qTxt, atts, warns := resolveQuotedMessageWith(context.Background(), "om_txt", "oc_same", fetchTree, fetchRes, 4)
	if qTxt == nil || qTxt.Sender != "Alice" || !strings.Contains(qTxt.Text, "MR !62") || len(atts) != 0 || len(warns) != 0 {
		t.Fatalf("unexpected text quote: q=%+v atts=%d warns=%v", qTxt, len(atts), warns)
	}

	qCard, _, _ := resolveQuotedMessageWith(context.Background(), "om_card", "oc_same", fetchTree, fetchRes, 4)
	if qCard == nil || qCard.Sender != "机器人" || !strings.Contains(qCard.Text, "Review MR !62") || !strings.Contains(qCard.Text, "信号量泄漏") {
		t.Fatalf("unexpected interactive card quote: %+v", qCard)
	}
	if strings.Contains(qCard.Text, "查看详情") {
		t.Fatalf("button label should be skipped in interactive quote: %q", qCard.Text)
	}

	qImg, imgAtts, _ := resolveQuotedMessageWith(context.Background(), "om_img", "oc_same", fetchTree, fetchRes, 4)
	if qImg == nil || qImg.Text != "[图片]" || len(imgAtts) != 1 || imgAtts[0].Name != "quoted_shot.png" {
		t.Fatalf("expected quoted image attachment, got q=%+v atts=%+v", qImg, imgAtts)
	}

	qScope, _, _ := resolveQuotedMessageWith(context.Background(), "om_no_scope", "oc_same", fetchTree, fetchRes, 4)
	if qScope == nil || !strings.Contains(qScope.UnavailableReason, "im:message:readonly") {
		t.Fatalf("expected missing scope notice, got %+v", qScope)
	}

	qOtherChat, _, _ := resolveQuotedMessageWith(context.Background(), "om_other_chat", "oc_same", fetchTree, fetchRes, 4)
	if qOtherChat == nil || qOtherChat.Text != "" || !strings.Contains(qOtherChat.UnavailableReason, "不在当前会话") {
		t.Fatalf("cross-chat quote must be rejected, got %+v", qOtherChat)
	}

	qMismatch, _, _ := resolveQuotedMessageWith(context.Background(), "om_id_mismatch", "oc_same", fetchTree, fetchRes, 4)
	if qMismatch == nil || qMismatch.Text != "" || qMismatch.UnavailableReason == "" {
		t.Fatalf("mismatched message_id quote must not fall back to items[0], got %+v", qMismatch)
	}
}
