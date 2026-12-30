package node

import (
	"net/url"
	"slices"
	"strings"
)

var forbiddenPrefixes = []string{
	"ALEX_",
	"HUB_",
	"VAULT_",
	"AWS_SECRET",
	"AWS_SESSION_TOKEN",
	"GITHUB_TOKEN",
	"GH_TOKEN",
	"FEISHU_",
	"LARK_",
}

var allowedExact = map[string]bool{
	"PATH":          true,
	"HOME":          true,
	"USER":          true,
	"LOGNAME":       true,
	"SHELL":         true,
	"TERM":          true,
	"LANG":          true,
	"TMPDIR":        true,
	"HTTP_PROXY":    true,
	"HTTPS_PROXY":   true,
	"NO_PROXY":      true,
	"http_proxy":    true,
	"https_proxy":   true,
	"no_proxy":      true,
	"SSL_CERT_FILE": true,
	"SSL_CERT_DIR":  true,
	"TZ":            true,

	"GOPATH":           true,
	"GOMODCACHE":       true,
	"GOCACHE":          true,
	"CARGO_HOME":       true,
	"RUSTUP_HOME":      true,
	"npm_config_cache": true,
	"PIP_CACHE_DIR":    true,
	"UV_CACHE_DIR":     true,
}

// buildDirs are where the owner's own tools keep what they have fetched and built.
// An executor under a grant has a home of its own and may not write to these.
var buildDirs = []string{"GOPATH", "GOMODCACHE", "GOCACHE", "CARGO_HOME", "RUSTUP_HOME", "npm_config_cache", "PIP_CACHE_DIR", "UV_CACHE_DIR"}

// alwaysSet keeps a command from waiting for a password that nobody can type, and
// from colouring what a model reads.
var alwaysSet = []string{"GIT_TERMINAL_PROMPT=0", "NO_COLOR=1"}

var allowedPrefixes = []string{
	"LC_",
	"XDG_",
	"ANTHROPIC_",
	"CLAUDE_",
	"OPENAI_",
	"CODEX_",
	"GOOGLE_",
	"GEMINI_",
}

// BuildCleanEnv creates an allowlisted child process environment that preserves
// user CLI subscriptions/OAuth helpers while stripping all Alex / Vault / Cloud tokens.
func BuildCleanEnv(baseEnv []string, extra map[string]string) []string {
	merged := make(map[string]string)
	for _, kv := range baseEnv {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !isAllowedKey(k) {
			continue
		}
		merged[k] = v
	}
	for k, v := range extra {
		if isForbiddenKey(k) {
			continue
		}
		merged[k] = v
	}
	out := make([]string, 0, len(merged))
	for k, v := range merged {
		out = append(out, k+"="+v)
	}
	slices.Sort(out)
	return out
}

// executorEnv is what an executor of this device runs with. If it calls the alex
// command by itself, that has to reach the Hub this work came from. Left to its
// default, the command would talk to whichever Alex listens on this machine.
func (d *Daemon) executorEnv(baseEnv []string) []string {
	env := append(BuildCleanEnv(baseEnv, nil), alwaysSet...)
	u, err := url.Parse(d.cfg.HubWSURL)
	if err != nil || u.Host == "" {
		return env
	}
	hub := url.URL{Scheme: "http", Host: u.Host}
	if u.Scheme == "wss" {
		hub.Scheme = "https"
	}
	return append(env, "ALEX_HUB="+hub.String())
}

func isForbiddenKey(k string) bool {
	up := strings.ToUpper(k)
	for _, bad := range forbiddenPrefixes {
		if strings.HasPrefix(up, bad) {
			return true
		}
	}
	return false
}

func isAllowedKey(k string) bool {
	if isForbiddenKey(k) {
		return false
	}
	if allowedExact[k] {
		return true
	}
	for _, p := range allowedPrefixes {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}
