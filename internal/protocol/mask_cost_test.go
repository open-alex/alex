package protocol

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// The unfiltered path is the reference for both redaction and byte cuts.
func regexpCoverAndCut(text string, limit int) (string, int) {
	masked := secretRe.ReplaceAllString(text, "[REDACTED]")
	end := min(limit, len(masked))
	for end > 0 && end < len(masked) && !utf8.RuneStart(masked[end]) {
		end--
	}
	return masked[:end], utf8.RuneCountInString(masked[end:])
}

func TestCoverAndCutMatchesUnfiltered(t *testing.T) {
	check := func(text, want string, limits ...int) {
		t.Helper()
		for _, limit := range limits {
			kept, hidden := CoverAndCut(text, limit)
			ref, missing := regexpCoverAndCut(text, limit)
			if kept != ref || hidden != missing || limit >= len(text) && kept != want {
				t.Fatalf("limit %d: got %d bytes and %d hidden, expected %d bytes and %d hidden", limit, len(kept), hidden, len(ref), missing)
			}
		}
	}
	// The token may be the only punctuation in a long field. In particular
	// the delimiter after Bearer need not be a space or a single byte.
	prefix := strings.Repeat("z", 6<<10)
	for _, ws := range []string{" ", "\t", "\n", "\f", "\r", "\r\n\t  "} {
		// This bearer value contains no '-' or '_' to trigger another rule.
		token := "bEaReR" + ws + "Abz7..+/=e84"
		check(prefix+token, prefix+"[REDACTED]", len(prefix)+4, len(prefix)+len(token))
	}
	for _, start := range []string{"sk-", "SK-", "ſK-", "GHP_", "alex_node_", "ALEX_BOOT_", "alex_pair_", "alex_tok_", "alex_ses_", "alex_ſeſ_", "c3p_", "c3b_", "C3N_"} {
		size := 16
		if strings.HasSuffix(start, "-") {
			size = 12
		}
		token := start + strings.Repeat("x", size)
		check(prefix+token, prefix+"[REDACTED]", len(prefix)+1, len(prefix)+len(token))
		check(token[:len(token)-1], token[:len(token)-1], len(token))
	}
	for _, text := range []string{"", "a中🌐e\u0301", "abc\xff\x80xyz", "Bearer\vabcdefghijkl", "Bearer\u00a0abcdefghijkl"} {
		for limit := 0; limit <= len(text)+1; limit++ {
			check(text, text, limit)
		}
	}
	// Exercise rune boundaries on the long, separator-free path too.
	plain := prefix + "a中🌐e\u0301"
	for limit := len(prefix); limit <= len(plain); limit++ {
		check(plain, plain, limit)
	}
	text := "长sk-" + strings.Repeat("_-", 6) + "，c3p_" + strings.Repeat("a_", 8) + "。"
	for limit := 0; limit <= len(text); limit++ {
		check(text, "长[REDACTED]，[REDACTED]。", limit)
	}
}

func TestApprovalLongCommandRetainsHiddenCount(t *testing.T) {
	command := strings.Repeat("a", 270000)
	ref, missing := regexpCoverAndCut(command, MaxApprovalFieldBytes)
	if ref != command[:MaxApprovalFieldBytes] || missing != len(command)-MaxApprovalFieldBytes {
		t.Fatal("unexpected reference cut")
	}
	masked := MaskApproval(`{"command":"` + command + `"}`)
	var result struct {
		Command string
		Hidden  map[string]int
	}
	if err := json.Unmarshal([]byte(masked), &result); err != nil {
		t.Fatal(err)
	}
	if result.Command != ref || result.Hidden["command"] != missing || MaskApproval(masked) != masked {
		t.Fatal("approval must retain the cut and hidden count after repeated masking")
	}
}

// Match the oversize command in TestFeishuApprovalFromPreview, including the
// work of counting hidden characters for display and the approval decision.
func BenchmarkCoverAndCutApproval(b *testing.B) {
	text := strings.Repeat("a", 270000)
	for _, tc := range []struct {
		name  string
		cover func(string, int) (string, int)
	}{
		{"unfiltered", regexpCoverAndCut},
		{"current", CoverAndCut},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(text)))
			for b.Loop() {
				tc.cover(text, MaxApprovalFieldBytes)
			}
		})
	}
}
