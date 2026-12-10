package feishu

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

const (
	// LinkOpenSidebarSemi opens Alex Web URLs in Feishu's right-hand half-screen sidebar without leaving chat.
	LinkOpenSidebarSemi = "sidebar-semi"
	// LinkOpenWindow opens Alex Web URLs in a dedicated Feishu desktop window.
	LinkOpenWindow = "window"
	// LinkOpenExternal opens Alex Web URLs in the user's external system browser without AppLink wrapping.
	LinkOpenExternal = "external"

	defaultAppLinkWindowWidth  = 1180
	defaultAppLinkWindowHeight = 800
)

var mdLinkPattern = regexp.MustCompile(`\[([^\]\n]+)\]\((https?://[^\s)]+)\)`)

// NormalizeLinkOpenMode normalizes configured link_open_mode, defaulting to sidebar-semi.
func NormalizeLinkOpenMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case LinkOpenWindow:
		return LinkOpenWindow
	case LinkOpenExternal:
		return LinkOpenExternal
	case LinkOpenSidebarSemi, "":
		return LinkOpenSidebarSemi
	default:
		return LinkOpenSidebarSemi
	}
}

// WrapAppLink wraps rawURL with Feishu/Lark's official client/web_url/open AppLink protocol
// when rawURL belongs to webBaseURL's origin and mode != "external".
// Third-party URLs (e.g. github.com) and already-wrapped AppLinks are returned untouched.
func WrapAppLink(rawURL, webBaseURL, brand, mode string) string {
	target := strings.TrimSpace(rawURL)
	if target == "" {
		return ""
	}
	normMode := NormalizeLinkOpenMode(mode)
	if normMode == LinkOpenExternal {
		return target
	}
	parsedTarget, err := url.Parse(target)
	if err != nil || !parsedTarget.IsAbs() {
		return target
	}
	if isAppLinkHost(parsedTarget.Host) {
		return target
	}
	base := strings.TrimSpace(webBaseURL)
	if base == "" {
		return target
	}
	parsedBase, err := url.Parse(base)
	if err != nil || !parsedBase.IsAbs() {
		return target
	}
	if !sameOrigin(parsedTarget, parsedBase) {
		return target
	}
	host := "applink.feishu.cn"
	if strings.EqualFold(strings.TrimSpace(brand), "lark") {
		host = "applink.larksuite.com"
	}
	encoded := url.QueryEscape(target)
	if normMode == LinkOpenWindow {
		return fmt.Sprintf(
			"https://%s/client/web_url/open?mode=window&width=%d&height=%d&url=%s",
			host,
			defaultAppLinkWindowWidth,
			defaultAppLinkWindowHeight,
			encoded,
		)
	}
	return fmt.Sprintf("https://%s/client/web_url/open?mode=sidebar-semi&url=%s", host, encoded)
}

// RewriteMarkdownAppLinks rewrites inline Markdown links `[text](url)` pointing to Alex's own
// webBaseURL origin into Feishu AppLinks, leaving fenced code blocks and external URLs intact.
func RewriteMarkdownAppLinks(md, webBaseURL, brand, mode string) string {
	if strings.TrimSpace(md) == "" || strings.TrimSpace(webBaseURL) == "" || NormalizeLinkOpenMode(mode) == LinkOpenExternal {
		return md
	}
	lines := strings.Split(md, "\n")
	inFence := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if inFence || !strings.Contains(line, "](") {
			continue
		}
		lines[i] = mdLinkPattern.ReplaceAllStringFunc(line, func(match string) string {
			sub := mdLinkPattern.FindStringSubmatch(match)
			if len(sub) != 3 {
				return match
			}
			wrapped := WrapAppLink(sub[2], webBaseURL, brand, mode)
			if wrapped == sub[2] {
				return match
			}
			return "[" + sub[1] + "](" + wrapped + ")"
		})
	}
	return strings.Join(lines, "\n")
}

func sameOrigin(a, b *url.URL) bool {
	if !strings.EqualFold(a.Scheme, b.Scheme) {
		return false
	}
	return strings.EqualFold(normalizeHostPort(a), normalizeHostPort(b))
}

func normalizeHostPort(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" || (strings.EqualFold(u.Scheme, "https") && port == "443") || (strings.EqualFold(u.Scheme, "http") && port == "80") {
		return host
	}
	return host + ":" + port
}

func isAppLinkHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "applink.feishu.cn" || h == "applink.larksuite.com"
}
