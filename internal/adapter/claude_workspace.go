package adapter

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/protocol"
)

// Do not pass the user's whole settings file to --settings. Even in
// --restricted mode that option re-enables permissions.additionalDirectories.
// Project code, hooks, custom permissions, environment secrets and plugins
// must not cross this boundary. The CLI still obtains its own credentials.
type claudeProvider struct {
	Helper string            `json:"apiKeyHelper,omitempty"`
	Model  string            `json:"model,omitempty"`
	Env    map[string]string `json:"env,omitempty"`
}

var helperPath = regexp.MustCompile(`^/[a-zA-Z0-9_./+-]+$`)

// claudeKeys are what the owner may have put among his settings to sign in with.
var claudeKeys = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"}

func claudeProviderConfig(req protocol.AdapterStartRequest) ([]byte, error) {
	cfg, _, err := readClaudeProvider(req)
	if err != nil || cfg.Helper == "" && cfg.Model == "" && len(cfg.Env) == 0 {
		return nil, err
	}
	return json.Marshal(cfg)
}

// claudeSignedIn is the environment for a turn of the owner's in which Claude does not
// read his settings itself. A key that he keeps there comes along, or Claude says that
// nobody is logged in. It goes before one of the same name, as it does with his settings.
// It is in no file and no argument, and is not for a turn for somebody else.
func claudeSignedIn(req protocol.AdapterStartRequest) ([]string, error) {
	_, keys, err := readClaudeProvider(req)
	if err != nil || len(keys) == 0 || req.Outsider != nil {
		return req.CleanEnv, err
	}
	env := slices.Clone(req.CleanEnv)
	if len(env) == 0 {
		env = os.Environ()
	}
	for _, name := range claudeKeys {
		if value, ok := keys[name]; ok {
			env = append(slices.DeleteFunc(env, func(pair string) bool { return strings.HasPrefix(pair, name+"=") }), name+"="+value)
		}
	}
	return env, nil
}

// readClaudeProvider tells where the owner's Claude gets its answers, and apart from
// that the keys among his settings.
func readClaudeProvider(req protocol.AdapterStartRequest) (cfg claudeProvider, keys map[string]string, err error) {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return cfg, nil, err
		}
		dir = filepath.Join(home, ".claude")
	}
	name, err := filepath.EvalSymlinks(filepath.Join(dir, "settings.json"))
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil, nil
	}
	if err != nil || !filepath.IsAbs(name) {
		return cfg, nil, fmt.Errorf("invalid provider settings path")
	}
	inWorkspace := func(path string) bool {
		return req.Grant != nil && protocol.IsWithinScopeRoots(path, []string{req.Grant.Work, req.Grant.Scratch})
	}
	if inWorkspace(name) {
		return cfg, nil, fmt.Errorf("provider settings inside a writable workspace")
	}
	f, err := os.Open(name)
	if err != nil {
		return cfg, nil, err
	}
	defer func() { _ = f.Close() }()
	if err = json.NewDecoder(f).Decode(&cfg); err != nil {
		return cfg, nil, fmt.Errorf("invalid provider settings")
	}
	if cfg.Helper != "" {
		// Support a trusted executable, optionally taking an absolute script
		// path. Do not copy arbitrary shell expressions or inline keys.
		parts := strings.Fields(cfg.Helper)
		if len(parts) < 1 || len(parts) > 2 {
			return cfg, nil, fmt.Errorf("provider helper must use absolute paths")
		}
		for _, p := range parts {
			real, e := filepath.EvalSymlinks(p)
			if e != nil || !helperPath.MatchString(p) || inWorkspace(real) {
				return cfg, nil, fmt.Errorf("invalid provider helper path")
			}
		}
		cfg.Helper = strings.Join(parts, " ")
	}
	for k, v := range cfg.Env {
		switch k {
		case "ANTHROPIC_BASE_URL":
			u, e := url.Parse(v)
			if e != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
				return cfg, nil, fmt.Errorf("invalid provider endpoint")
			}
		case "ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL":
		default:
			if slices.Contains(claudeKeys, k) {
				if keys == nil {
					keys = map[string]string{}
				}
				keys[k] = v
			}
			delete(cfg.Env, k)
		}
	}
	return cfg, keys, nil
}

// The standing instructions go through a private file, each time anew. What a turn
// is told does not belong in it: Claude forgets the file once the turn is over, and
// Alex tells it nothing twice.
func claudeWorkspaceContext(req protocol.AdapterStartRequest) ([]string, func(), error) {
	args := []string{"--strict-mcp-config", "--system-prompt-snapshot=off"}
	if req.OneShot && req.OnlyTool == "" { // which has no use for a tool of Alex, and safe mode starts no server at all
		args = append(args, "--safe-mode")
	}
	config, err := claudeProviderConfig(req)
	if err != nil {
		return nil, nil, err
	}
	var paths []string
	cleanup := func() {
		for _, p := range paths {
			_ = os.Remove(p)
		}
	}
	stage := func(flag, pattern string, data []byte) error {
		f, e := os.CreateTemp("", pattern)
		if e != nil {
			return e
		}
		paths = append(paths, f.Name())
		_, e = f.Write(data)
		if closeErr := f.Close(); e == nil {
			e = closeErr
		}
		if e == nil {
			args = append(args, flag, f.Name())
		}
		return e
	}
	if len(config) > 0 {
		err = stage("--settings", "alex-provider-*.json", config)
	}
	if standing := req.PrefixBlock + claudeOnlyReads(req); err == nil && standing != "" {
		err = stage("--append-system-prompt-file", "alex-workspace-*.txt", []byte(standing))
	}
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	return args, cleanup, nil
}
