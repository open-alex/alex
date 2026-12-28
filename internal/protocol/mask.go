package protocol

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

var secretRe = regexp.MustCompile(`(?i)(Bearer\s+[A-Za-z0-9._\-+/=]{12,}|sk-[A-Za-z0-9\-_]{12,}|ghp_[A-Za-z0-9]{16,}|(?:alex_(?:node|boot|pair|tok|ses)|c3[pbn])_[A-Za-z0-9_-]{16,})`)

// Each alternative in secretRe needs a hyphen, an underscore, or one
// of the five ASCII whitespace bytes matched by Go's \s. Large opaque
// fields without any of these cannot match. Scan the whole field before
// clipping: a secret can straddle the byte limit.
const secretSeparators = "-_ \t\n\f\r"

// CoverAndCut hides common secret tokens and keeps what fits, up to a rune
// boundary. rest is how many characters it left out.
func CoverAndCut(s string, maxBytes int) (kept string, rest int) {
	kept = s
	if len(s) <= 4096 || strings.ContainsAny(s, secretSeparators) {
		kept = secretRe.ReplaceAllString(s, "[REDACTED]")
	}
	if len(kept) <= maxBytes {
		return kept, 0
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(kept[end]) {
		end--
	}
	return kept[:end], utf8.RuneCountInString(kept[end:])
}

// MaskText is for text that is shown as it is, with a note where it was cut.
func MaskText(s string, maxBytes int) string {
	kept, rest := CoverAndCut(s, maxBytes)
	if rest > 0 {
		kept += "\n...[clipped]"
	}
	return kept
}

// MaskApproval makes a request fit to be stored and shown. How much was cut from
// which field is counted under "hidden", for the owner has to know that there is
// more. A second pass changes nothing.
func MaskApproval(payload string) string {
	var body map[string]any
	dec := json.NewDecoder(strings.NewReader(payload))
	dec.UseNumber()
	if !json.Valid([]byte(payload)) || dec.Decode(&body) != nil || body == nil {
		return MaskText(payload, MaxApprovalFieldBytes)
	}
	hidden, _ := body["hidden"].(map[string]any)
	delete(body, "hidden")
	var mask func(field string, v any) any
	mask = func(field string, v any) any {
		switch v := v.(type) {
		case string:
			kept, rest := CoverAndCut(v, MaxApprovalFieldBytes)
			if rest > 0 {
				if hidden == nil {
					hidden = map[string]any{}
				}
				before, _ := hidden[field].(int)
				hidden[field] = before + rest
			}
			return kept
		case []any:
			for i := range v {
				v[i] = mask(field, v[i])
			}
		case map[string]any:
			for key := range v {
				v[key] = mask(field, v[key])
			}
		}
		return v
	}
	for key, v := range body {
		if args, ok := v.(map[string]any); ok && key == "args" {
			for name := range args {
				args[name] = mask(name, args[name])
			}
			continue
		}
		body[key] = mask(key, v)
	}
	if hidden != nil {
		body["hidden"] = hidden
	}
	b, err := json.Marshal(body)
	if err != nil {
		return MaskText(payload, MaxApprovalFieldBytes)
	}
	return string(b)
}
