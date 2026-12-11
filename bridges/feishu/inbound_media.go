package feishu

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/open-alex/alex/pkg/plugin"
)

const (
	maxFeishuFileDownloadBytes  int64 = 16 * 1024 * 1024
	maxFeishuVideoDownloadBytes int64 = 50 * 1024 * 1024
	maxFeishuInboundAttachments       = 10
	feishuErrMissingScope             = 99991672
)

type resourceFetcher func(ctx context.Context, messageID, fileKey, resType string, maxBytes int64) (data []byte, filename string, err error)

type parsedInbound struct {
	Text              string
	Attachments       []plugin.RawInboundAttachment
	Warnings          []string
	UnsupportedNotice string
}

func (p *Plugin) extractInboundMessage(ctx context.Context, msgID, msgType, rawContent string, mentions []*larkim.MentionEvent) parsedInbound {
	return parseFeishuInbound(ctx, msgID, msgType, rawContent, mentions, p.downloadMessageResource)
}

func parseFeishuInbound(
	ctx context.Context,
	msgID, msgType, rawContent string,
	mentions []*larkim.MentionEvent,
	fetch resourceFetcher,
) parsedInbound {
	kind := strings.ToLower(strings.TrimSpace(msgType))
	switch kind {
	case "text":
		var body struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(rawContent), &body); err != nil {
			return parsedInbound{}
		}
		return parsedInbound{Text: stripFeishuMentions(body.Text, mentions)}

	case "post":
		res := parseFeishuPost(ctx, msgID, rawContent, mentions, fetch)
		res.Text = stripFeishuMentions(res.Text, mentions)
		return res

	case "image":
		var body struct {
			ImageKey string `json:"image_key"`
		}
		if err := json.Unmarshal([]byte(rawContent), &body); err != nil || strings.TrimSpace(body.ImageKey) == "" {
			return parsedInbound{UnsupportedNotice: "无法解析该飞书图片消息（缺少 image_key）。"}
		}
		key := strings.TrimSpace(body.ImageKey)
		data, fname, err := fetch(ctx, msgID, key, "image", maxFeishuFileDownloadBytes)
		if err != nil {
			return parsedInbound{UnsupportedNotice: "下载飞书图片失败：" + formatFeishuResourceError(err)}
		}
		mediaType := http.DetectContentType(data)
		name := ensureAttachmentName(fname, key, mediaType, ".png")
		return parsedInbound{
			Attachments: []plugin.RawInboundAttachment{{
				Kind:      "image",
				Name:      name,
				MediaType: mediaType,
				Data:      data,
				SourceKey: key,
			}},
		}

	case "file":
		var body struct {
			FileKey  string `json:"file_key"`
			FileName string `json:"file_name"`
		}
		if err := json.Unmarshal([]byte(rawContent), &body); err != nil || strings.TrimSpace(body.FileKey) == "" {
			return parsedInbound{UnsupportedNotice: "无法解析该飞书文件消息（缺少 file_key）。"}
		}
		key := strings.TrimSpace(body.FileKey)
		data, fname, err := fetch(ctx, msgID, key, "file", maxFeishuFileDownloadBytes)
		if err != nil {
			return parsedInbound{UnsupportedNotice: "下载飞书文件失败：" + formatFeishuResourceError(err)}
		}
		preferred := strings.TrimSpace(body.FileName)
		if preferred == "" {
			preferred = fname
		}
		mediaType := http.DetectContentType(data)
		name := ensureAttachmentName(preferred, key, mediaType, ".bin")
		return parsedInbound{
			Attachments: []plugin.RawInboundAttachment{{
				Kind:      "file",
				Name:      name,
				MediaType: mediaType,
				Data:      data,
				SourceKey: key,
			}},
		}

	case "audio":
		var body struct {
			FileKey  string `json:"file_key"`
			Duration int64  `json:"duration"`
		}
		if err := json.Unmarshal([]byte(rawContent), &body); err != nil || strings.TrimSpace(body.FileKey) == "" {
			return parsedInbound{UnsupportedNotice: "无法解析该飞书语音消息（缺少 file_key）。"}
		}
		key := strings.TrimSpace(body.FileKey)
		data, fname, err := fetch(ctx, msgID, key, "file", maxFeishuFileDownloadBytes)
		if err != nil {
			return parsedInbound{UnsupportedNotice: "下载飞书语音失败：" + formatFeishuResourceError(err)}
		}
		name := ensureAttachmentName(fname, key, "audio/opus", ".opus")
		return parsedInbound{
			Attachments: []plugin.RawInboundAttachment{{
				Kind:       "audio",
				Name:       name,
				MediaType:  "audio/opus",
				Data:       data,
				DurationMS: body.Duration,
				SourceKey:  key,
			}},
		}
	case "media":
		return parsedInbound{UnsupportedNotice: "暂未启用飞书视频消息接入，请稍后重试或改发文字/截图。"}
	case "merge_forward":
		return parsedInbound{UnsupportedNotice: "暂未启用飞书合并转发消息解析，请稍后重试或直接复制关键内容。"}
	default:
		if kind == "" {
			kind = "unknown"
		}
		return parsedInbound{UnsupportedNotice: fmt.Sprintf("暂不支持 %s 类型的飞书消息。", kind)}
	}
}

func parseFeishuPost(
	ctx context.Context,
	msgID, rawContent string,
	mentions []*larkim.MentionEvent,
	fetch resourceFetcher,
) parsedInbound {
	var post map[string]any
	if err := json.Unmarshal([]byte(rawContent), &post); err != nil {
		return parsedInbound{}
	}
	body := unwrapPostLocale(post)
	mentionNames := make(map[string]string, len(mentions))
	for _, m := range mentions {
		if m != nil && m.Key != nil && *m.Key != "" {
			mentionNames[*m.Key] = strings.TrimSpace(derefStr(m.Name))
		}
	}

	var (
		res   parsedInbound
		lines []string
	)
	if title := strings.TrimSpace(mapStr(body, "title")); title != "" {
		lines = append(lines, "# "+title, "")
	}
	rows, ok := body["content"].([]any)
	if !ok {
		rows = nil
	}
	for _, row := range rows {
		items, ok := row.([]any)
		if !ok {
			continue
		}
		var line strings.Builder
		for _, rawItem := range items {
			m, ok := rawItem.(map[string]any)
			if !ok {
				continue
			}
			tag := strings.ToLower(strings.TrimSpace(mapStr(m, "tag")))
			switch tag {
			case "", "text":
				line.WriteString(formatPostStyledText(mapStr(m, "text"), m["style"]))
			case "a":
				label := strings.TrimSpace(mapStr(m, "text"))
				href := strings.TrimSpace(mapStr(m, "href"))
				switch {
				case href != "" && label != "":
					fmt.Fprintf(&line, "[%s](%s)", label, href)
				case href != "":
					line.WriteString(href)
				default:
					line.WriteString(label)
				}
			case "at":
				userKey := strings.TrimSpace(mapStr(m, "user_id"))
				// Drop explicit bot mention key tokens via stripFeishuMentions when they appear in mention list.
				if _, isMentionKey := mentionNames[userKey]; isMentionKey {
					continue
				}
				name := strings.TrimSpace(mapStr(m, "user_name"))
				if name == "" {
					name = strings.TrimSpace(mapStr(m, "text"))
				}
				if name != "" {
					line.WriteString("@" + name)
				}
			case "code_block":
				lang := strings.TrimSpace(mapStr(m, "language"))
				code := mapStr(m, "text")
				if line.Len() > 0 {
					lines = append(lines, line.String())
					line.Reset()
				}
				lines = append(lines, "```"+lang, strings.TrimRight(code, "\n"), "```")
			case "md":
				line.WriteString(mapStr(m, "text"))
			case "hr":
				if line.Len() > 0 {
					lines = append(lines, line.String())
					line.Reset()
				}
				lines = append(lines, "---")
			case "emotion":
				emoji := strings.TrimSpace(mapStr(m, "emoji_type"))
				if emoji != "" {
					fmt.Fprintf(&line, "[%s]", emoji)
				}
			case "img":
				imgKey := strings.TrimSpace(mapStr(m, "image_key"))
				if imgKey == "" {
					continue
				}
				if len(res.Attachments) >= maxFeishuInboundAttachments {
					warn := fmt.Sprintf("富文本图片数量超过上限（最多 %d 个附件），已忽略多余图片。", maxFeishuInboundAttachments)
					if !slices.Contains(res.Warnings, warn) {
						res.Warnings = append(res.Warnings, warn)
					}
					line.WriteString("[图片已省略]")
					continue
				}
				if fetch == nil {
					res.Warnings = append(res.Warnings, "图片下载器未初始化")
					line.WriteString("[图片下载失败]")
					continue
				}
				data, fname, err := fetch(ctx, msgID, imgKey, "image", maxFeishuFileDownloadBytes)
				if err != nil {
					reason := formatFeishuResourceError(err)
					res.Warnings = append(res.Warnings, fmt.Sprintf("富文本图片 %s 下载失败：%s", imgKey, reason))
					fmt.Fprintf(&line, "[图片下载失败: %s]", reason)
					continue
				}
				mediaType := http.DetectContentType(data)
				name := ensureAttachmentName(fname, imgKey, mediaType, ".png")
				idx := len(res.Attachments)
				res.Attachments = append(res.Attachments, plugin.RawInboundAttachment{
					Kind:      "image",
					Name:      name,
					MediaType: mediaType,
					Data:      data,
					SourceKey: imgKey,
				})
				fmt.Fprintf(&line, "![%s](attachment:%d)", name, idx)
			default:
				if t := mapStr(m, "text"); t != "" {
					line.WriteString(t)
				}
			}
		}
		lines = append(lines, line.String())
	}
	res.Text = strings.TrimSpace(strings.Join(lines, "\n"))
	return res
}

func unwrapPostLocale(post map[string]any) map[string]any {
	if _, hasContent := post["content"]; hasContent {
		return post
	}
	for _, preferred := range []string{"zh_cn", "en_us", "ja_jp"} {
		if nested, ok := post[preferred].(map[string]any); ok {
			if _, ok := nested["content"]; ok {
				return nested
			}
		}
	}
	for _, v := range post {
		if nested, ok := v.(map[string]any); ok {
			if _, ok := nested["content"]; ok {
				return nested
			}
		}
	}
	return post
}

func formatPostStyledText(text string, rawStyle any) string {
	if text == "" {
		return ""
	}
	styleList, ok := rawStyle.([]any)
	if !ok || len(styleList) == 0 {
		return text
	}
	out := text
	has := func(target string) bool {
		for _, item := range styleList {
			if s, ok := item.(string); ok && strings.EqualFold(s, target) {
				return true
			}
		}
		return false
	}
	if has("codeInline") {
		out = "`" + strings.ReplaceAll(out, "`", "\\`") + "`"
	}
	if has("bold") {
		out = "**" + out + "**"
	}
	if has("italic") {
		out = "*" + out + "*"
	}
	if has("lineThrough") {
		out = "~~" + out + "~~"
	}
	return out
}

func stripFeishuMentions(text string, mentions []*larkim.MentionEvent) string {
	for _, m := range mentions {
		if m != nil && m.Key != nil && *m.Key != "" {
			text = strings.ReplaceAll(text, *m.Key, "")
		}
	}
	return strings.TrimSpace(text)
}

type feishuAPIError struct {
	Code int
	Msg  string
}

func (e feishuAPIError) Error() string {
	return fmt.Sprintf("feishu api error %d: %s", e.Code, e.Msg)
}

func formatFeishuResourceError(err error) string {
	if err == nil {
		return ""
	}
	var apiErr feishuAPIError
	if errors.As(err, &apiErr) && apiErr.Code == feishuErrMissingScope {
		return "飞书应用缺少获取消息资源权限（im:resource），请在飞书开放平台开通并发布版本后重试。"
	}
	return err.Error()
}

func (p *Plugin) downloadMessageResource(ctx context.Context, messageID, fileKey, resType string, maxBytes int64) ([]byte, string, error) {
	if p.client == nil {
		return nil, "", fmt.Errorf("feishu client not initialized")
	}
	req := larkim.NewGetMessageResourceReqBuilder().
		MessageId(messageID).
		FileKey(fileKey).
		Type(resType).
		Build()
	resp, err := p.client.Im.MessageResource.Get(ctx, req)
	if err != nil {
		return nil, "", err
	}
	if !resp.Success() {
		return nil, "", feishuAPIError{Code: resp.Code, Msg: strings.TrimSpace(resp.Msg)}
	}
	if resp.File == nil {
		return nil, "", fmt.Errorf("empty resource stream")
	}
	if closer, ok := resp.File.(io.Closer); ok {
		defer func() { _ = closer.Close() }() //nolint:errcheck // close downloaded Feishu resource reader
	}
	data, err := io.ReadAll(io.LimitReader(resp.File, maxBytes+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > maxBytes {
		return nil, "", fmt.Errorf("附件体积超过上限（最大 %d MiB）", maxBytes/(1024*1024))
	}
	if len(data) == 0 {
		return nil, "", fmt.Errorf("附件内容为空")
	}
	return data, strings.TrimSpace(resp.FileName), nil
}

func ensureAttachmentName(preferred, fallbackKey, mediaType, defaultExt string) string {
	name := strings.TrimSpace(filepath.Base(strings.ReplaceAll(preferred, "\\", "/")))
	if name == "" || name == "." || name == "/" {
		ext := defaultExt
		if mt, _, err := mime.ParseMediaType(mediaType); err == nil {
			switch mt {
			case "image/jpeg":
				ext = ".jpg"
			case "image/png":
				ext = ".png"
			case "image/gif":
				ext = ".gif"
			case "image/webp":
				ext = ".webp"
			case "audio/ogg":
				ext = ".ogg"
			case "audio/mpeg":
				ext = ".mp3"
			case "audio/wav":
				ext = ".wav"
			case "video/mp4":
				ext = ".mp4"
			case "application/pdf":
				ext = ".pdf"
			}
		}
		base := strings.TrimSpace(fallbackKey)
		if len(base) > 16 {
			base = base[len(base)-16:]
		}
		if base == "" {
			base = "media"
		}
		name = base + ext
	}
	return name
}
