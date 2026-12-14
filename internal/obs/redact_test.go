package obs_test

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/obs"
)

type secretStringer struct{ v string }

func (s secretStringer) String() string { return s.v }

func TestRedactStringAndLogger(t *testing.T) {
	t.Parallel()

	raw := strings.Join([]string{
		"token=alex_tok_0123456789abcdef",
		"node=alex_node_fedcba9876543210",
		"sess=alex_ses_abcdef0123456789",
		"auth=Bearer supersecrettokenvalue1234",
		"vault=MY_SUPER_VAULT_SECRET_999",
		"url=https://alice:topsecretpass@git.example.com/repo.git",
	}, " ")

	scrubbed := obs.RedactString(raw, "MY_SUPER_VAULT_SECRET_999")
	for _, secret := range []string{
		"alex_tok_0123456789abcdef",
		"alex_node_fedcba9876543210",
		"alex_ses_abcdef0123456789",
		"supersecrettokenvalue1234",
		"MY_SUPER_VAULT_SECRET_999",
		"topsecretpass",
	} {
		if strings.Contains(scrubbed, secret) {
			t.Fatalf("RedactString leaked %q in %q", secret, scrubbed)
		}
	}

	var buf bytes.Buffer
	logger := obs.NewLogger(&buf, slog.LevelInfo)
	logger.Error("request failed",
		"token", "alex_tok_secretvalue12345",
		"err", errors.New("Authorization: Bearer abcdefgh12345678"),
		"meta", map[string]string{"auth": "alex_node_mapsecret99999"},
		"str", secretStringer{v: "alex_ses_stringer88888"},
	)
	logged := buf.String()
	for _, secret := range []string{"alex_tok_secretvalue12345", "abcdefgh12345678", "alex_node_mapsecret99999", "alex_ses_stringer88888"} {
		if strings.Contains(logged, secret) {
			t.Fatalf("NewLogger leaked %q in log output: %s", secret, logged)
		}
	}
}

func TestRedactBytesPreservesJSONAndScrubsEscapedSecrets(t *testing.T) {
	t.Parallel()

	// Short secrets (< 8 chars) like "true" or "prod" must never corrupt JSON syntax,
	// and 64-bit integers (> 2^53) must preserve exact numeric representation.
	escapedSecret := `my"quoted\secret/value`
	payload := `{"is_error":true,"env":"prod","big_id":9007199254740993,"output":"leaked ` + `my\"quoted\\secret/value` + ` here"}`
	scrubbed := obs.RedactBytes([]byte(payload), "true", "prod", escapedSecret)

	if !strings.Contains(string(scrubbed), "9007199254740993") {
		t.Fatalf("RedactBytes lost 64-bit integer precision: %s", string(scrubbed))
	}
	var parsed map[string]any
	if err := json.Unmarshal(scrubbed, &parsed); err != nil {
		t.Fatalf("RedactBytes produced invalid JSON: %v (%s)", err, string(scrubbed))
	}
	if isErr, ok := parsed["is_error"].(bool); !ok || !isErr {
		t.Fatalf("short secret corrupted JSON boolean: %+v", parsed)
	}
	outStr, _ := parsed["output"].(string)
	if strings.Contains(outStr, "quoted") || !strings.Contains(outStr, "[REDACTED]") {
		t.Fatalf("expected JSON-escaped secret to be redacted, got %q", outStr)
	}

	// P1-2: Credentials immediately following JSON escapes (\n, \t, \/) MUST NOT slip past fast path.
	probes := []struct {
		name    string
		payload string
		extra   []string
		leak    string
	}{
		{"newline_ghp", `{"output":"line1\nghp_0123456789abcdef0123456789abcdef"}`, nil, "ghp_0123456789abcdef0123456789abcdef"},
		{"newline_alex_tok", `{"output":"x\nalex_tok_abcdef123456"}`, nil, "alex_tok_abcdef123456"},
		{"tab_sk_proj", `{"output":"x\tsk-proj-0123456789abcdefghij"}`, nil, "sk-proj-0123456789abcdefghij"},
		{"escaped_slash_secret", `{"output":"tok abc\/defgh12345 end"}`, []string{"abc/defgh12345"}, "defgh12345"},
		{"duplicate_keys_json", `{"k":"a","k":"line\nalex_tok_dupkey123456"}`, nil, "alex_tok_dupkey123456"},
	}
	for _, tc := range probes {
		got := string(obs.RedactBytes([]byte(tc.payload), tc.extra...))
		if strings.Contains(got, tc.leak) {
			t.Fatalf("probe %s leaked %q in %s", tc.name, tc.leak, got)
		}
	}
}
