package feishu

import (
	"strings"
	"testing"
)

func TestWrapAppLink(t *testing.T) {
	t.Parallel()

	base := "https://alex.example.com"
	tests := []struct {
		name  string
		raw   string
		base  string
		brand string
		mode  string
		want  string
	}{
		{
			name:  "wraps own domain with sidebar-semi by default",
			raw:   "https://alex.example.com/?t=th-123",
			base:  base,
			brand: "feishu",
			mode:  "",
			want:  "https://applink.feishu.cn/client/web_url/open?mode=sidebar-semi&url=https%3A%2F%2Falex.example.com%2F%3Ft%3Dth-123",
		},
		{
			name:  "supports lark international applink host and window mode",
			raw:   "https://alex.example.com/p/pub-1",
			base:  base,
			brand: "lark",
			mode:  LinkOpenWindow,
			want:  "https://applink.larksuite.com/client/web_url/open?mode=window&width=1180&height=800&url=https%3A%2F%2Falex.example.com%2Fp%2Fpub-1",
		},
		{
			name:  "external mode leaves own domain untouched",
			raw:   "https://alex.example.com/?m=m-1",
			base:  base,
			brand: "feishu",
			mode:  LinkOpenExternal,
			want:  "https://alex.example.com/?m=m-1",
		},
		{
			name:  "third-party link is never wrapped",
			raw:   "https://github.com/open-alex/alex/pull/2",
			base:  base,
			brand: "feishu",
			mode:  LinkOpenSidebarSemi,
			want:  "https://github.com/open-alex/alex/pull/2",
		},
		{
			name:  "already wrapped applink is idempotent",
			raw:   "https://applink.feishu.cn/client/web_url/open?mode=sidebar-semi&url=https%3A%2F%2Falex.example.com",
			base:  base,
			brand: "feishu",
			mode:  LinkOpenSidebarSemi,
			want:  "https://applink.feishu.cn/client/web_url/open?mode=sidebar-semi&url=https%3A%2F%2Falex.example.com",
		},
		{
			name:  "matches explicit default https port",
			raw:   "https://alex.example.com:443/?t=abc",
			base:  base,
			brand: "feishu",
			mode:  LinkOpenSidebarSemi,
			want:  "https://applink.feishu.cn/client/web_url/open?mode=sidebar-semi&url=https%3A%2F%2Falex.example.com%3A443%2F%3Ft%3Dabc",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := WrapAppLink(tc.raw, tc.base, tc.brand, tc.mode)
			if got != tc.want {
				t.Fatalf("WrapAppLink(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestRewriteMarkdownAppLinks(t *testing.T) {
	t.Parallel()

	md := strings.Join([]string{
		"请看 [报告页面](https://alex.example.com/p/rpt-1) 和 [PR #2](https://github.com/open-alex/alex/pull/2)。",
		"```markdown",
		"[示例](https://alex.example.com/should-not-change)",
		"```",
	}, "\n")

	got := RewriteMarkdownAppLinks(md, "https://alex.example.com", "feishu", LinkOpenSidebarSemi)
	if !strings.Contains(got, "[报告页面](https://applink.feishu.cn/client/web_url/open?mode=sidebar-semi&url=https%3A%2F%2Falex.example.com%2Fp%2Frpt-1)") {
		t.Fatalf("expected own-domain markdown link to be wrapped, got:\n%s", got)
	}
	if !strings.Contains(got, "[PR #2](https://github.com/open-alex/alex/pull/2)") {
		t.Fatalf("expected external link untouched, got:\n%s", got)
	}
	if !strings.Contains(got, "[示例](https://alex.example.com/should-not-change)") {
		t.Fatalf("expected fenced code block untouched, got:\n%s", got)
	}
}
