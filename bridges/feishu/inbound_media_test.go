package feishu

import (
	"context"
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
