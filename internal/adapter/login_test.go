package adapter

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

// What the programs answer was taken from Claude Code 2.1.354 and Codex 0.179.0.
func TestAProgramSaysWhoIsSignedIn(t *testing.T) {
	t.Parallel()
	claude := func(says string) func(*testing.T) protocol.HarnessAdapter {
		return func(t *testing.T) protocol.HarnessAdapter {
			return NewClaudeAdapter(program(t, `case "$*" in *'"CLAUDE_CODE_OAUTH_TOKEN":""'*) token=;; *) token=$CLAUDE_CODE_OAUTH_TOKEN;; esac
case "$*" in '--settings {"apiKeyHelper":"","env":{"ANTHROPIC_API_KEY":"","ANTHROPIC_AUTH_TOKEN":""'*'}} auth status --json');; *) exit 9;; esac
`+says), "")
		}
	}
	codex := func(says string) func(*testing.T) protocol.HarnessAdapter {
		return func(t *testing.T) protocol.HarnessAdapter {
			return NewCodexAdapter(program(t, `[ "$*" = "app-server --stdio" ] || exit 9
while read -r line; do case "$line" in
*'"initialize"'*) echo '{"id":1,"result":{}}'; echo '{"method":"remoteControl/status/changed","params":{}}';;
*'"account/read"'*) case "$line" in *'"refreshToken":false'*) echo '`+says+`';; esac;;
esac; done`), "")
		}
	}
	const his = "mark-address@example.com"
	for name, tc := range map[string]struct {
		ad      func(*testing.T) protocol.HarnessAdapter
		env     string
		address string
		untold  bool
	}{
		"Claude, a subscription":           {claude(`echo '{"loggedIn":true,"authMethod":"claude.ai","email":"` + his + `"}'`), "", his, false},
		"Claude, a token goes before it":   {claude(`[ -z "$token" ] && echo '{"loggedIn":true,"authMethod":"claude.ai","email":"` + his + `"}'`), "CLAUDE_CODE_OAUTH_TOKEN=k", his, false},
		"Claude, a token without a name":   {claude(`[ -z "$token" ] || { echo '{"loggedIn":true,"authMethod":"oauth_token"}'; exit; }; echo '{"loggedIn":false,"authMethod":"none"}'; exit 1`), "CLAUDE_CODE_OAUTH_TOKEN=k", "", true},
		"Claude, nobody or a key":          {claude(`echo '{"loggedIn":false,"authMethod":"none"}'; exit 1`), "", "", false},
		"Claude, a subscription of nobody": {claude(`echo '{"loggedIn":true,"authMethod":"claude.ai","email":null}'`), "", "", true},
		"Claude, too old":                  {claude(`echo 'unknown command' >&2; exit 1`), "", "", true},
		"Codex, a subscription":            {codex(`{"id":2,"result":{"account":{"type":"chatgpt","email":"` + his + `","planType":"pro"},"requiresOpenaiAuth":true}}`), "", his, false},
		"Codex, a key":                     {codex(`{"id":2,"result":{"account":{"type":"apiKey"},"requiresOpenaiAuth":true}}`), "", "", false},
		"Codex, nobody":                    {codex(`{"id":2,"result":{"account":null,"requiresOpenaiAuth":true}}`), "", "", false},
		"Codex, a token without a name":    {codex(`{"id":2,"result":{"account":null}}`), "CODEX_ACCESS_TOKEN=k", "", true},
		"Codex, a subscription of nobody":  {codex(`{"id":2,"result":{"account":{"type":"chatgpt","email":null},"requiresOpenaiAuth":true}}`), "", "", true},
		"Codex, no network":                {codex(`{"id":2,"error":{"code":-32603,"message":"unauthorized"}}`), "", "", true},
		"Codex, too old":                   {func(t *testing.T) protocol.HarnessAdapter { return NewCodexAdapter(program(t, "exit 1"), "") }, "", "", true},
		"not here":                         {func(t *testing.T) protocol.HarnessAdapter { return NewClaudeAdapter(t.TempDir()+"/claude", "") }, "", "", false},
		"no such account":                  {func(*testing.T) protocol.HarnessAdapter { return NewPiAdapter("", "", PiProviderConfig{}, nil) }, "", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := []string{"PATH=/usr/bin:/bin"}
			if tc.env != "" {
				env = append(env, tc.env)
			}
			got, err := SignedInWith(t.Context(), tc.ad(t), env)
			if got != tc.address || (err != nil) != tc.untold {
				t.Fatalf("%q, %v", got, err)
			}
			if err != nil && strings.Contains(err.Error(), "@") {
				t.Fatal("an address in an error")
			}
		})
	}
}
