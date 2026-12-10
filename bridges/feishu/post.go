package feishu

import (
	"encoding/json/v2"
	"strings"

	"github.com/open-alex/alex/pkg/plugin"
)

const (
	maxPostTitleRunes    = 120
	maxPostMarkdownRunes = 8000
)

// BuildPostContent serializes a borderless native Feishu "post" (rich text) payload using
// Feishu's official `tag: "md"` block plus optional clickable inline footer links.
// Per Feishu OpenAPI spec, each `md` element occupies its own paragraph array.
func BuildPostContent(msg plugin.RichMessage, webBaseURL, brand, linkMode string) (string, error) {
	title := strings.TrimSpace(msg.Title)
	body := strings.TrimSpace(msg.Markdown)

	// If no explicit title is provided and the message begins with a single top-level "# Heading",
	// promote that heading into Feishu's native bold post title for crisp visual hierarchy.
	if title == "" {
		if extracted, rest, ok := extractLeadingHeading(body); ok {
			title = extracted
			body = rest
		}
	}

	if title != "" {
		title = truncatePlain(stripInlineMarkdownText(title), maxPostTitleRunes)
	}

	paragraphs := make([][]map[string]any, 0, 3)
	if body != "" {
		cleaned := sanitizePostMarkdown(body, maxPostMarkdownRunes)
		cleaned = RewriteMarkdownAppLinks(cleaned, webBaseURL, brand, linkMode)
		paragraphs = append(paragraphs, []map[string]any{{
			"tag":  "md",
			"text": cleaned,
		}})
	}

	if len(msg.FooterLinks) > 0 {
		linkRow := make([]map[string]any, 0, len(msg.FooterLinks)*2)
		for _, lnk := range msg.FooterLinks {
			href := strings.TrimSpace(lnk.URL)
			if href == "" {
				continue
			}
			label := strings.TrimSpace(lnk.Label)
			if label == "" {
				label = "查看详情"
			}
			if len(linkRow) > 0 {
				linkRow = append(linkRow, map[string]any{
					"tag":  "text",
					"text": "  ·  ",
				})
			}
			linkRow = append(linkRow, map[string]any{
				"tag":  "a",
				"text": label,
				"href": WrapAppLink(href, webBaseURL, brand, linkMode),
			})
		}
		if len(linkRow) > 0 {
			paragraphs = append(paragraphs, linkRow)
		}
	}

	if len(paragraphs) == 0 {
		paragraphs = append(paragraphs, []map[string]any{{
			"tag":  "text",
			"text": "已完成。",
		}})
	}

	payload := map[string]any{
		"zh_cn": map[string]any{
			"title":   title,
			"content": paragraphs,
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func extractLeadingHeading(md string) (title, rest string, ok bool) {
	lines := strings.Split(md, "\n")
	if len(lines) < 2 {
		return "", md, false
	}
	first := strings.TrimSpace(lines[0])
	if !strings.HasPrefix(first, "# ") {
		return "", md, false
	}
	candidate := strings.TrimSpace(strings.TrimPrefix(first, "# "))
	remaining := strings.TrimSpace(strings.Join(lines[1:], "\n"))
	if candidate == "" || remaining == "" {
		return "", md, false
	}
	return candidate, remaining, true
}

func sanitizePostMarkdown(md string, maxRunes int) string {
	s := strings.ReplaceAll(md, "\r\n", "\n")
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	runes := []rune(s)
	if maxRunes > 0 && len(runes) > maxRunes {
		return strings.TrimSpace(string(runes[:maxRunes])) + "\n\n…（内容过长已截断）"
	}
	return s
}

func stripInlineMarkdownText(s string) string {
	s = mdLinkPattern.ReplaceAllString(s, "$1")
	s = strings.NewReplacer("**", "", "__", "", "`", "", "~~", "").Replace(s)
	return strings.TrimSpace(s)
}
