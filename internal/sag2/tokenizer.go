package sag2

import (
	"strings"
	"unicode"
)

// Tokenize produces deterministic pure-Go search tokens combining:
// - CJK overlapping bigrams + unigrams
// - code identifiers preserved whole AND split on '_', '-', '.'
// - lowercased ASCII/Unicode word tokens
func Tokenize(text string) []string {
	var out []string
	var cjkRun []rune
	var wordRun []rune

	flushCJK := func() {
		if len(cjkRun) == 0 {
			return
		}
		for i := 0; i < len(cjkRun)-1; i++ {
			out = append(out, string(cjkRun[i:i+2]))
		}
		for _, r := range cjkRun {
			out = append(out, string(r))
		}
		cjkRun = cjkRun[:0]
	}

	flushWord := func() {
		if len(wordRun) == 0 {
			return
		}
		raw := strings.ToLower(string(wordRun))
		raw = strings.Trim(raw, "_-.")
		if raw != "" {
			out = append(out, raw)
			if strings.ContainsAny(raw, "_-.") {
				parts := strings.FieldsFunc(raw, func(r rune) bool {
					return r == '_' || r == '-' || r == '.'
				})
				for _, p := range parts {
					if p != "" && p != raw {
						out = append(out, p)
					}
				}
			}
		}
		wordRun = wordRun[:0]
	}

	for _, r := range text {
		switch {
		case isCJK(r):
			flushWord()
			cjkRun = append(cjkRun, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.':
			flushCJK()
			wordRun = append(wordRun, r)
		default:
			flushCJK()
			flushWord()
		}
	}
	flushCJK()
	flushWord()
	return out
}

// BuildFTSQuery constructs a safe FTS5 MATCH expression preferring multi-rune
// tokens (bigrams/words) and falling back to unigrams when none exist.
func BuildFTSQuery(query string) string {
	all := Tokenize(query)
	if len(all) == 0 {
		return ""
	}
	seen := make(map[string]bool, len(all))
	var multi, single []string
	for _, tok := range all {
		if seen[tok] {
			continue
		}
		seen[tok] = true
		esc := `"` + strings.ReplaceAll(tok, `"`, `""`) + `"`
		if len([]rune(tok)) >= 2 {
			multi = append(multi, esc)
		} else {
			single = append(single, esc)
		}
	}
	chosen := multi
	if len(chosen) == 0 {
		chosen = single
	}
	return strings.Join(chosen, " OR ")
}

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}

// TokenOverlap computes Jaccard similarity over unique multi-rune tokens for
// 0ms anti-rot duplicate detection.
func TokenOverlap(a, b string) float64 {
	setA := uniqueTokens(a)
	setB := uniqueTokens(b)
	if len(setA) == 0 || len(setB) == 0 {
		return 0
	}
	inter := 0
	for k := range setA {
		if setB[k] {
			inter++
		}
	}
	union := len(setA) + len(setB) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func uniqueTokens(s string) map[string]bool {
	toks := Tokenize(s)
	out := make(map[string]bool, len(toks))
	for _, t := range toks {
		if len([]rune(t)) >= 2 {
			out[t] = true
		}
	}
	if len(out) == 0 {
		for _, t := range toks {
			out[t] = true
		}
	}
	return out
}
