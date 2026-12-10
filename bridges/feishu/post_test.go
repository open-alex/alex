package feishu

import (
	"encoding/json/v2"
	"strings"
	"testing"

	"github.com/open-alex/alex/pkg/plugin"
)

func TestBuildPostContent(t *testing.T) {
	t.Parallel()

	raw, err := BuildPostContent(plugin.RichMessage{
		Title:    "PR #2 CI 已全绿",
		Markdown: "已补充 `scheduled_timers` 统计，详情见 [工作台](https://alex.example.com/?t=th-1) 与 [PR #2](https://github.com/open-alex/alex/pull/2)。",
		FooterLinks: []plugin.MessageLink{
			{Label: "查看详情", URL: "https://alex.example.com/?t=th-1"},
		},
	}, "https://alex.example.com", "feishu", LinkOpenSidebarSemi)
	if err != nil {
		t.Fatalf("BuildPostContent failed: %v", err)
	}

	var parsed struct {
		ZhCN struct {
			Title   string             `json:"title"`
			Content [][]map[string]any `json:"content"`
		} `json:"zh_cn"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("unmarshal post JSON: %v", err)
	}
	if parsed.ZhCN.Title != "PR #2 CI 已全绿" {
		t.Fatalf("unexpected title: %q", parsed.ZhCN.Title)
	}
	if len(parsed.ZhCN.Content) != 2 {
		t.Fatalf("expected 2 paragraphs (md + footer link), got %d", len(parsed.ZhCN.Content))
	}
	if len(parsed.ZhCN.Content[0]) != 1 || parsed.ZhCN.Content[0][0]["tag"] != "md" {
		t.Fatalf("expected first paragraph to be sole md element, got %+v", parsed.ZhCN.Content[0])
	}
	mdText, _ := parsed.ZhCN.Content[0][0]["text"].(string)
	if !strings.Contains(mdText, "https://applink.feishu.cn/client/web_url/open?mode=sidebar-semi&url=https%3A%2F%2Falex.example.com%2F%3Ft%3Dth-1") {
		t.Fatalf("expected inline own-domain link wrapped in AppLink, got: %s", mdText)
	}
	if !strings.Contains(mdText, "https://github.com/open-alex/alex/pull/2") {
		t.Fatalf("expected external github link untouched, got: %s", mdText)
	}
	footerLink := parsed.ZhCN.Content[1][0]
	if footerLink["tag"] != "a" || footerLink["text"] != "查看详情" {
		t.Fatalf("unexpected footer link element: %+v", footerLink)
	}
	href, _ := footerLink["href"].(string)
	if !strings.HasPrefix(href, "https://applink.feishu.cn/client/web_url/open?mode=sidebar-semi&url=") {
		t.Fatalf("expected footer link wrapped in AppLink, got: %s", href)
	}
}

func TestBuildPostContentExtractsLeadingHeading(t *testing.T) {
	t.Parallel()

	raw, err := BuildPostContent(plugin.RichMessage{
		Markdown: "# 晚间巡检结论\n\n四台节点在线，无失败任务。",
	}, "https://alex.example.com", "feishu", LinkOpenSidebarSemi)
	if err != nil {
		t.Fatalf("BuildPostContent failed: %v", err)
	}
	var parsed struct {
		ZhCN struct {
			Title   string             `json:"title"`
			Content [][]map[string]any `json:"content"`
		} `json:"zh_cn"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("unmarshal post JSON: %v", err)
	}
	if parsed.ZhCN.Title != "晚间巡检结论" {
		t.Fatalf("expected leading heading promoted to title, got %q", parsed.ZhCN.Title)
	}
	mdText, _ := parsed.ZhCN.Content[0][0]["text"].(string)
	if mdText != "四台节点在线，无失败任务。" {
		t.Fatalf("unexpected body after heading extraction: %q", mdText)
	}
}
