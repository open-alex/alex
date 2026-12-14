package obs

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
)

const (
	redactedMarker    = "[REDACTED]"
	minExtraSecretLen = 8
)

var (
	reAlexCredential = regexp.MustCompile(`\b(?:alex_tok|alex_node|alex_ses|alex_pair)_[A-Za-z0-9._-]{6,}\b`)
	reBearerToken    = regexp.MustCompile(`(?i)\b(Bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
	reOpenAIKey      = regexp.MustCompile(`\bsk-(?:proj-|ant-)?[A-Za-z0-9_-]{16,}\b`)
	reGitHubToken    = regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9_]{20,}\b`)
	reAWSKey         = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
	reSlackToken     = regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)
	reURLBasicAuth   = regexp.MustCompile(`(https?://|ssh://)[^/\s:@]+:[^/\s@]+@`)
)

func normalizedExtraSecrets(extraSecrets []string) []string {
	if len(extraSecrets) == 0 {
		return nil
	}
	uniq := make([]string, 0, len(extraSecrets)*2)
	add := func(cand string) {
		if len(cand) < minExtraSecretLen {
			return
		}
		if !slices.Contains(uniq, cand) {
			uniq = append(uniq, cand)
		}
	}
	for _, sec := range extraSecrets {
		sec = strings.TrimSpace(sec)
		if len(sec) < minExtraSecretLen {
			continue
		}
		add(sec)
		// Also include the JSON-escaped literal representation (without outer quotes)
		// so non-JSON wire fragments containing escaped quotes/backslashes are scrubbed.
		if encoded, err := json.Marshal(sec); err == nil && len(encoded) >= 2 {
			escaped := string(encoded[1 : len(encoded)-1])
			if escaped != sec {
				add(escaped)
			}
		}
	}
	// Sort longest-first so shorter substrings cannot partially mask longer secrets.
	slices.SortFunc(uniq, func(a, b string) int {
		return len(b) - len(a)
	})
	return uniq
}

func redactWithNormalized(s string, uniq []string) string {
	if s == "" {
		return ""
	}
	out := s
	for _, sec := range uniq {
		if strings.Contains(out, sec) {
			out = strings.ReplaceAll(out, sec, redactedMarker)
		}
	}
	out = reAlexCredential.ReplaceAllString(out, redactedMarker)
	out = reBearerToken.ReplaceAllString(out, "${1}"+redactedMarker)
	out = reOpenAIKey.ReplaceAllString(out, redactedMarker)
	out = reGitHubToken.ReplaceAllString(out, redactedMarker)
	out = reAWSKey.ReplaceAllString(out, redactedMarker)
	out = reSlackToken.ReplaceAllString(out, redactedMarker)
	out = reURLBasicAuth.ReplaceAllString(out, "${1}"+redactedMarker+"@")
	return out
}

// RedactString scrubs explicit secret values (at least 8 characters, such as Vault SecretEnv
// and per-run MCPToken) as well as Alex credential tokens and common API key patterns from text
// intended for logs, transcripts, SQLite events, or error messages.
func RedactString(s string, extraSecrets ...string) string {
	if s == "" {
		return ""
	}
	return redactWithNormalized(s, normalizedExtraSecrets(extraSecrets))
}

func redactJSONStream(trimmed []byte, uniq []string) ([]byte, bool, error) {
	dec := jsontext.NewDecoder(
		bytes.NewReader(trimmed),
		jsontext.AllowDuplicateNames(true),
		jsontext.AllowInvalidUTF8(true),
	)
	var out bytes.Buffer
	out.Grow(len(trimmed))
	enc := jsontext.NewEncoder(
		&out,
		jsontext.AllowDuplicateNames(true),
		jsontext.AllowInvalidUTF8(true),
	)
	changed := false
	for {
		tok, err := dec.ReadToken()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, false, err
		}
		if tok.Kind() == '"' {
			orig := tok.String()
			scrubbed := redactWithNormalized(orig, uniq)
			if scrubbed != orig {
				changed = true
				tok = jsontext.String(scrubbed)
			}
		}
		if err := enc.WriteToken(tok); err != nil {
			return nil, false, err
		}
	}
	return bytes.TrimSpace(out.Bytes()), changed, nil
}

// RedactBytes scrubs secrets from raw JSON/wire payloads while preserving valid JSON structure,
// key order, exact numeric tokens (via encoding/json/jsontext streaming), and a fast-path skip
// when no secret matches and no JSON backslash escape can mask word boundaries or secret characters.
func RedactBytes(raw []byte, extraSecrets ...string) []byte {
	if len(raw) == 0 {
		return raw
	}
	uniq := normalizedExtraSecrets(extraSecrets)
	in := string(raw)
	fastOut := redactWithNormalized(in, uniq)
	trimmed := bytes.TrimSpace(raw)
	isJSON := len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[')
	// Fast path: only skip JSON token decoding when the raw scan found no match AND the JSON
	// payload contains NO backslash escape (`\n`, `\t`, `\/`, `\"`, `\uXXXX`, etc.) that could
	// hide a word boundary or split an explicit secret literal.
	if fastOut == in && (!isJSON || bytes.IndexByte(trimmed, '\\') < 0) {
		return raw
	}
	if isJSON {
		if encoded, changed, err := redactJSONStream(trimmed, uniq); err == nil {
			if !changed {
				return raw
			}
			return encoded
		}
	}
	if fastOut == in {
		return raw
	}
	return []byte(fastOut)
}
