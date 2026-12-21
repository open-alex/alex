package store

import (
	"regexp"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// Only recognize the nonce-bearing envelope emitted by older Feishu connectors.
// The user's own XML examples, other channels, and assistant code stay intact.
var oldFeishuEnvelope = regexp.MustCompile(`(?s)(^|\n\n)<external_data nonce="[0-9a-f]{24}" source="feishu:[^"\n]*" coverage="[^"\n]*" trust_origin="external">\n`)

// Old titles were capped at 48 runes, sometimes in the middle of the nonce.
func legacyFeishuTitle(title string) string {
	if before, after, ok := strings.Cut(title, "<external_data nonce="); ok && strings.HasSuffix(after, "...") && !strings.Contains(after, ">") {
		return strings.TrimSpace(before)
	}
	return title
}

func legacyFeishuText(raw string) string {
	if !strings.Contains(raw, "<external_data nonce=") {
		return raw
	}
	at := oldFeishuEnvelope.FindStringIndex(raw)
	if at == nil {
		return raw
	}
	if at[0] > 0 {
		return raw[:at[0]]
	}
	// Without history, the connector enclosed the user's own text.
	text := strings.TrimSuffix(raw[at[1]:], "\n</external_data>")
	return strings.NewReplacer("&lt;external_data", "<external_data", "&lt;/external_data", "</external_data").Replace(text)
}

func readConversationMessage(m *domain.Message) {
	if m.SenderType != "user" || (m.SenderID != "feishu" && m.SenderID != "handoff") || m.Recalled {
		return
	}
	if visible := legacyFeishuText(m.Content); visible != m.Content {
		m.Content = visible
		m.TokenEstimate = domain.EstimateTokens(visible)
	}
}

// FTS5 inserts the two marker bytes around matches. Count original byte offsets
// so a query matching a tag (even the tag itself) cannot break envelope parsing.
func hasVisibleMatch(marked string, start, end int) bool {
	offset := 0
	for i := 0; i < len(marked); i++ {
		switch marked[i] {
		case 1:
			if offset >= start && offset < end {
				return true
			}
		case 2:
		default:
			offset++
		}
	}
	return false
}
