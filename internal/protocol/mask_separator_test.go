package protocol

import (
	"regexp/syntax"
	"strings"
	"testing"
)

// Reject a new pattern that could match a token on the fast path. Be
// conservative for unfamiliar constructs so the next change fails closed.
func TestEveryMaskedTokenRequiresASeparator(t *testing.T) {
	expr, err := syntax.Parse(secretRe.String(), syntax.Perl)
	if err != nil {
		t.Fatal(err)
	}
	var requiresSeparator func(*syntax.Regexp) bool
	requiresSeparator = func(re *syntax.Regexp) bool {
		switch re.Op {
		case syntax.OpLiteral:
			for _, r := range re.Rune {
				if strings.ContainsRune(secretSeparators, r) {
					return true
				}
			}
		case syntax.OpCharClass:
			for i := 0; i < len(re.Rune); i += 2 {
				for c := re.Rune[i]; c <= re.Rune[i+1]; c++ {
					if !strings.ContainsRune(secretSeparators, c) {
						return false
					}
				}
			}
			return true
		case syntax.OpCapture, syntax.OpPlus:
			return requiresSeparator(re.Sub[0])
		case syntax.OpRepeat:
			return re.Min > 0 && requiresSeparator(re.Sub[0])
		case syntax.OpConcat:
			for _, child := range re.Sub {
				if requiresSeparator(child) {
					return true
				}
			}
		case syntax.OpAlternate:
			for _, child := range re.Sub {
				if !requiresSeparator(child) {
					return false
				}
			}
			return true
		}
		return false
	}
	if !requiresSeparator(expr) {
		t.Fatal("secretRe could match text without a separator; revisit CoverAndCut")
	}
}
