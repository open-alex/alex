package feishu

import (
	"regexp"
	"strings"
)

var (
	ThreadDeltaTagRe             = regexp.MustCompile(`(?s)<alex_delta>.*?</alex_delta>`)
	threadUnclosedDeltaTagRe     = regexp.MustCompile(`(?s)<alex_delta>.*$`)
	ThreadExternalDataRe         = regexp.MustCompile(`(?s)<external_data[^>]*>(.*?)</external_data>`)
	threadUnclosedExternalDataRe = regexp.MustCompile(`(?s)<external_data[^>]*>(.*)$`)
)

func CleanThreadTitle(raw string) string {
	s := ThreadDeltaTagRe.ReplaceAllString(raw, " ")
	s = threadUnclosedDeltaTagRe.ReplaceAllString(s, " ")
	stripped := ThreadExternalDataRe.ReplaceAllString(s, " ")
	stripped = threadUnclosedExternalDataRe.ReplaceAllString(stripped, " ")
	stripped = strings.Join(strings.Fields(stripped), " ")
	if stripped != "" {
		return stripped
	}
	// Fallback when the entire prompt was wrapped in <external_data>...</external_data>: extract inner text.
	inner := ThreadExternalDataRe.ReplaceAllString(s, " $1 ")
	inner = threadUnclosedExternalDataRe.ReplaceAllString(inner, " $1 ")
	return strings.Join(strings.Fields(inner), " ")
}
