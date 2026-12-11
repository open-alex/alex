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
	"strconv"
	"strings"
	"time"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/open-alex/alex/pkg/plugin"
)

const (
	maxFeishuFileDownloadBytes  int64 = 16 * 1024 * 1024
	maxFeishuVideoDownloadBytes int64 = 50 * 1024 * 1024
	maxFeishuInboundAttachments       = 10
	maxFeishuForwardDepth             = 3
	maxFeishuForwardMessages          = 50
	feishuErrMissingScope             = 99991672
)

type resourceFetcher func(ctx context.Context, messageID, fileKey, resType string, maxBytes int64) (data []byte, filename string, err error)
type messageTreeFetcher func(ctx context.Context, messageID string) ([]*larkim.Message, error)

type parsedInbound struct {
	Text              string
	Attachments       []plugin.RawInboundAttachment
	Warnings          []string
	UnsupportedNotice string
}

func (p *Plugin) extractInboundMessage(ctx context.Context, msgID, msgType, rawContent string, mentions []*larkim.MentionEvent) parsedInbound {
	return parseFeishuInboundWithTree(ctx, msgID, msgType, rawContent, mentions, p.downloadMessageResource, p.fetchMessageTree)
}

func parseFeishuInbound(
	ctx context.Context,
	msgID, msgType, rawContent string,
	mentions []*larkim.MentionEvent,
	fetch resourceFetcher,
) parsedInbound {
	return parseFeishuInboundWithTree(ctx, msgID, msgType, rawContent, mentions, fetch, nil)
}

func parseFeishuInboundWithTree(
	ctx context.Context,
	msgID, msgType, rawContent string,
	mentions []*larkim.MentionEvent,
	fetch resourceFetcher,
	fetchTree messageTreeFetcher,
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
		var body struct {
			FileKey  string `json:"file_key"`
			ImageKey string `json:"image_key"`
			FileName string `json:"file_name"`
			Duration int64  `json:"duration"`
		}
		if err := json.Unmarshal([]byte(rawContent), &body); err != nil || strings.TrimSpace(body.FileKey) == "" {
			return parsedInbound{UnsupportedNotice: "无法解析该飞书视频消息（缺少 file_key）。"}
		}
		key := strings.TrimSpace(body.FileKey)
		data, fname, err := fetch(ctx, msgID, key, "file", maxFeishuVideoDownloadBytes)
		if err != nil {
			return parsedInbound{UnsupportedNotice: "下载飞书视频失败：" + formatFeishuResourceError(err)}
		}
		preferred := strings.TrimSpace(body.FileName)
		if preferred == "" {
			preferred = fname
		}
		mediaType := http.DetectContentType(data)
		if !strings.HasPrefix(mediaType, "video/") {
			mediaType = "video/mp4"
		}
		att := plugin.RawInboundAttachment{
			Kind:       "video",
			Name:       ensureAttachmentName(preferred, key, mediaType, ".mp4"),
			MediaType:  mediaType,
			Data:       data,
			DurationMS: body.Duration,
			SourceKey:  key,
		}
		if coverKey := strings.TrimSpace(body.ImageKey); coverKey != "" {
			if coverData, coverName, cErr := fetch(ctx, msgID, coverKey, "image", maxFeishuFileDownloadBytes); cErr == nil && len(coverData) > 0 {
				att.PosterData = coverData
				att.PosterName = ensureAttachmentName(coverName, coverKey, http.DetectContentType(coverData), ".jpg")
			}
		}
		return parsedInbound{Attachments: []plugin.RawInboundAttachment{att}}

	case "merge_forward":
		if fetchTree == nil {
			return parsedInbound{UnsupportedNotice: "合并转发消息拉取器未初始化，请直接复制关键内容。"}
		}
		md, count, preview, err := buildMergeForwardMarkdown(ctx, msgID, fetchTree)
		if err != nil {
			return parsedInbound{UnsupportedNotice: "读取飞书合并转发消息失败：" + formatFeishuResourceError(err)}
		}
		return parsedInbound{
			Attachments: []plugin.RawInboundAttachment{{
				Kind:           "forward",
				Name:           "merged-forward.md",
				MediaType:      "text/markdown; charset=utf-8",
				Data:           []byte(md),
				SourceKey:      msgID,
				ForwardCount:   count,
				ForwardPreview: preview,
			}},
		}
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
			case "media":
				fileKey := strings.TrimSpace(mapStr(m, "file_key"))
				if fileKey == "" {
					continue
				}
				if len(res.Attachments) >= maxFeishuInboundAttachments {
					line.WriteString("[视频已省略]")
					continue
				}
				if fetch == nil {
					line.WriteString("[视频下载失败]")
					continue
				}
				data, fname, err := fetch(ctx, msgID, fileKey, "file", maxFeishuVideoDownloadBytes)
				if err != nil {
					reason := formatFeishuResourceError(err)
					res.Warnings = append(res.Warnings, fmt.Sprintf("富文本视频 %s 下载失败：%s", fileKey, reason))
					fmt.Fprintf(&line, "[视频下载失败: %s]", reason)
					continue
				}
				mediaType := http.DetectContentType(data)
				if !strings.HasPrefix(mediaType, "video/") {
					mediaType = "video/mp4"
				}
				name := ensureAttachmentName(fname, fileKey, mediaType, ".mp4")
				att := plugin.RawInboundAttachment{
					Kind:      "video",
					Name:      name,
					MediaType: mediaType,
					Data:      data,
					SourceKey: fileKey,
				}
				if coverKey := strings.TrimSpace(mapStr(m, "image_key")); coverKey != "" {
					if coverData, coverName, cErr := fetch(ctx, msgID, coverKey, "image", maxFeishuFileDownloadBytes); cErr == nil && len(coverData) > 0 {
						att.PosterData = coverData
						att.PosterName = ensureAttachmentName(coverName, coverKey, http.DetectContentType(coverData), ".jpg")
					}
				}
				idx := len(res.Attachments)
				res.Attachments = append(res.Attachments, att)
				fmt.Fprintf(&line, "[视频: %s](attachment:%d)", name, idx)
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

func (p *Plugin) fetchMessageTree(ctx context.Context, messageID string) ([]*larkim.Message, error) {
	if p.client == nil {
		return nil, fmt.Errorf("feishu client not initialized")
	}
	req := larkim.NewGetMessageReqBuilder().
		MessageId(messageID).
		WithSenderName(true).
		Build()
	resp, err := p.client.Im.Message.Get(ctx, req)
	if err != nil {
		return nil, err
	}
	if !resp.Success() {
		return nil, feishuAPIError{Code: resp.Code, Msg: strings.TrimSpace(resp.Msg)}
	}
	if resp.Data == nil {
		return nil, nil
	}
	return resp.Data.Items, nil
}

func buildMergeForwardMarkdown(ctx context.Context, rootID string, fetchTree messageTreeFetcher) (markdown string, count int, preview []string, err error) {
	items, err := fetchTree(ctx, rootID)
	if err != nil {
		return "", 0, nil, err
	}
	childrenByUpper := make(map[string][]*larkim.Message)
	indexByID := make(map[string]*larkim.Message)
	for _, it := range items {
		if it == nil {
			continue
		}
		id := strings.TrimSpace(derefStr(it.MessageId))
		if id != "" {
			indexByID[id] = it
		}
		upper := strings.TrimSpace(derefStr(it.UpperMessageId))
		if upper == "" {
			if id == rootID {
				continue
			}
			upper = rootID
		}
		childrenByUpper[upper] = append(childrenByUpper[upper], it)
	}
	for k := range childrenByUpper {
		slices.SortStableFunc(childrenByUpper[k], func(a, b *larkim.Message) int {
			return strings.Compare(derefStr(a.CreateTime), derefStr(b.CreateTime))
		})
	}

	var (
		sb        strings.Builder
		truncated bool
	)
	sb.WriteString("# 合并转发的聊天记录\n\n")
	visited := map[string]bool{rootID: true}

	var walk func(parentID string, depth int)
	walk = func(parentID string, depth int) {
		kids := childrenByUpper[parentID]
		if len(kids) == 0 && parentID != rootID && depth <= maxFeishuForwardDepth {
			if sub, sErr := fetchTree(ctx, parentID); sErr == nil {
				for _, it := range sub {
					if it == nil {
						continue
					}
					sid := strings.TrimSpace(derefStr(it.MessageId))
					if sid == parentID {
						continue
					}
					up := strings.TrimSpace(derefStr(it.UpperMessageId))
					if up == "" {
						up = parentID
					}
					childrenByUpper[up] = append(childrenByUpper[up], it)
				}
				kids = childrenByUpper[parentID]
			}
		}
		indent := strings.Repeat("> ", max(0, depth-1))
		for _, m := range kids {
			if count >= maxFeishuForwardMessages {
				truncated = true
				return
			}
			mid := strings.TrimSpace(derefStr(m.MessageId))
			mType := strings.ToLower(strings.TrimSpace(derefStr(m.MsgType)))
			sender := formatForwardSender(m.Sender)
			ts := formatForwardTimestamp(derefStr(m.CreateTime))
			bodyRaw := ""
			if m.Body != nil {
				bodyRaw = derefStr(m.Body.Content)
			}
			if m.Deleted != nil && *m.Deleted {
				bodyRaw = ""
			}
			summary := summarizeForwardBody(mType, bodyRaw, m.Deleted != nil && *m.Deleted)
			count++
			if len(preview) < 2 && summary != "" {
				firstLine := strings.SplitN(summary, "\n", 2)[0]
				preview = append(preview, fmt.Sprintf("%s：%s", sender, truncateForwardRunes(firstLine, 80)))
			}
			header := fmt.Sprintf("%s**%s**", indent, sender)
			if ts != "" {
				header += " · " + ts
			}
			sb.WriteString(header)
			sb.WriteByte('\n')
			for line := range strings.SplitSeq(summary, "\n") {
				sb.WriteString(indent)
				sb.WriteString(line)
				sb.WriteByte('\n')
			}
			sb.WriteByte('\n')

			if mType == "merge_forward" && mid != "" && !visited[mid] {
				visited[mid] = true
				if depth >= maxFeishuForwardDepth {
					truncated = true
					sb.WriteString(indent + "> *（更深层级合并转发已截断）*\n\n")
					continue
				}
				walk(mid, depth+1)
			}
		}
	}
	walk(rootID, 1)
	if count == 0 && len(indexByID) <= 1 {
		sb.WriteString("（合并转发中无可读取的子消息）\n")
	}
	if truncated {
		fmt.Fprintf(&sb, "---\n*提示：为控制上下文体积，已截断至最多 %d 层 / %d 条消息。*\n", maxFeishuForwardDepth, maxFeishuForwardMessages)
	}
	return strings.TrimSpace(sb.String()) + "\n", count, preview, nil
}

func formatForwardSender(s *larkim.Sender) string {
	if s == nil {
		return "成员"
	}
	if name := strings.TrimSpace(derefStr(s.SenderName)); name != "" {
		return name
	}
	if id := strings.TrimSpace(derefStr(s.Id)); id != "" {
		if len(id) > 10 {
			return id[:10]
		}
		return id
	}
	return "成员"
}

func formatForwardTimestamp(rawMS string) string {
	ms, err := strconv.ParseInt(strings.TrimSpace(rawMS), 10, 64)
	if err != nil || ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).In(time.Local).Format("2006-01-02 15:04")
}

func summarizeForwardBody(msgType, rawContent string, deleted bool) string {
	if deleted {
		return "[消息已撤回]"
	}
	switch msgType {
	case "text":
		var body struct {
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(rawContent), &body) == nil && strings.TrimSpace(body.Text) != "" {
			return strings.TrimSpace(body.Text)
		}
		return "[空文本]"
	case "post":
		if txt := extractPostPlainText(rawContent); txt != "" {
			return txt
		}
		return "[富文本消息]"
	case "image":
		return "[图片]"
	case "file":
		var body struct {
			FileName string `json:"file_name"`
		}
		if json.Unmarshal([]byte(rawContent), &body) == nil && strings.TrimSpace(body.FileName) != "" {
			return "[文件: " + strings.TrimSpace(body.FileName) + "]"
		}
		return "[文件]"
	case "audio":
		return "[语音]"
	case "media":
		var body struct {
			FileName string `json:"file_name"`
		}
		if json.Unmarshal([]byte(rawContent), &body) == nil && strings.TrimSpace(body.FileName) != "" {
			return "[视频: " + strings.TrimSpace(body.FileName) + "]"
		}
		return "[视频]"
	case "merge_forward":
		return "[合并转发消息]"
	default:
		if msgType == "" {
			return "[消息]"
		}
		return fmt.Sprintf("[%s]", msgType)
	}
}

func truncateForwardRunes(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen {
		return string(r)
	}
	return string(r[:maxLen]) + "…"
}
