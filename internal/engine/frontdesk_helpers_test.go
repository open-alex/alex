package engine

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestProjectMentionedAndShortFragment(t *testing.T) {
	t.Parallel()
	proj := domain.Project{Title: "Alex", Slug: "alex"}
	mentionCases := []struct {
		prompt string
		want   bool
	}{
		{"github 上 alex 的 pr 合一下，然后本地upgrade", true},
		{"修一下 alex 前端的 bug", true},
		{"在 Alex 项目里加个测试", true},
		{"alexander bug fix", false},
		{"问一下 alex 今天天气怎么样", false},
	}
	for _, tc := range mentionCases {
		if got := projectMentionedInPrompt(strings.ToLower(tc.prompt), proj); got != tc.want {
			t.Errorf("projectMentionedInPrompt(%q) = %v, want %v", tc.prompt, got, tc.want)
		}
	}

	fragCases := []struct {
		prompt string
		want   bool
	}{
		{"github", true},
		{"docker-compose", true},
		{"/status", false},
		{"fix bug", false},
		{"帮我查节点状态", false},
		{"https://example.com", false},
	}
	for _, tc := range fragCases {
		if got := isAmbiguousShortFragment(tc.prompt); got != tc.want {
			t.Errorf("isAmbiguousShortFragment(%q) = %v, want %v", tc.prompt, got, tc.want)
		}
	}
}
