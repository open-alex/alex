package feishu

import "github.com/open-alex/alex/internal/domain"

// Unnamed is the key under which a conversation keeps the name it has only
// because the words it was called by were taken back.
func Unnamed(tid domain.ThreadID) string { return "unnamed:" + string(tid) }

// TitleFrom is what a conversation is called after the words that began it.
func TitleFrom(words string) string {
	title := []rune(CleanThreadTitle(words))
	if len(title) > 48 {
		return string(title[:48]) + "..."
	}
	return string(title)
}
