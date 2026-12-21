package sag2

import (
	"context"
	"regexp"
	"strings"
)

// Expand identifiers in natural-language questions without a model call.
// The index already splits snake_case and dotted names, but not camelCase.
var camelBoundary = regexp.MustCompile("([a-z0-9])([A-Z])")

func LocalRewrite(ctx context.Context, query string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	query = truncateRunes(query, 512)
	split := camelBoundary.ReplaceAllString(query, "$1 $2")
	seen := uniqueTokens(query)
	var terms []string
	for _, t := range Tokenize(split) {
		if !seen[t] && len([]rune(t)) >= 2 {
			seen[t] = true
			terms = append(terms, t)
			if len(terms) == 4 {
				return terms, nil
			}
		}
	}
	return terms, nil
}

// Rank direct matches above incidental mentions, retaining BM25 as a tie-breaker.
func LocalEvidenceScore(ctx context.Context, query string, hit SearchHit) (float64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	query = truncateRunes(query, 512)
	tokens := uniqueTokens(camelBoundary.ReplaceAllString(query, "$1 $2"))
	if len(tokens) == 0 {
		return 0, nil
	}
	title := uniqueTokens(hit.Title + " " + hit.Heading)
	body := uniqueTokens(hit.Snippet)
	points := 0
	for term := range tokens {
		if title[term] {
			points += 2
		} else if body[term] {
			points++
		}
	}
	score := float64(points) / (2 * float64(len(tokens)))
	if strings.Contains(strings.ToLower(hit.Title), strings.ToLower(strings.TrimSpace(query))) {
		return 1, nil
	}
	return score, nil
}
