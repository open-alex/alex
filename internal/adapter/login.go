package adapter

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/version"
)

// FakeLogin is what the fake executor says that its owner signs in with.
const FakeLogin = "owner@example.com"

// signedInPatience is for one program. Codex asks its server for the account.
const signedInPatience = 10 * time.Second

// SignedInWith asks an executor which address its owner signs in with, the way he
// would himself. It never looks at what the program keeps. Without an address
// there is none: he uses a key, nobody is signed in or the program is not here.
// Whatever else keeps it from saying so is an error.
func SignedInWith(ctx context.Context, ad protocol.HarnessAdapter, env []string) (address string, err error) {
	ctx, cancel := context.WithTimeout(ctx, signedInPatience)
	defer cancel()
	name := ""
	switch ad := ad.(type) {
	case *FakeAdapter:
		return FakeLogin, nil
	case *ClaudeAdapter:
		name = "Claude"
		address, err = claudeAccount(ctx, ad.BinaryPath, env)
	case *CodexAdapter:
		name = "Codex"
		address, err = codexAccount(ctx, ad.BinaryPath, env)
	}
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil { // what it said itself may have the address in it
		return "", say.Errorf("%s 没有说出它登录用的是哪个账号", name)
	}
	return address, nil
}

var errNameless = errors.New("an account without an address")

// claudeAccount has keys and tokens switched off first, for Claude would tell of
// those instead of a login that it keeps. If there is no such login, a token may
// still be that of an account, and nobody says whose.
func claudeAccount(ctx context.Context, binPath string, env []string) (string, error) {
	keys := map[string]string{"ANTHROPIC_API_KEY": "", "ANTHROPIC_AUTH_TOKEN": ""}
	all := map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": ""}
	maps.Copy(all, keys)
	for _, off := range []map[string]string{all, keys} {
		settings, err := json.Marshal(map[string]any{"apiKeyHelper": "", "env": off})
		if err != nil {
			return "", err
		}
		cmd := exec.CommandContext(ctx, binPath, "--settings", string(settings), "auth", "status", "--json")
		StopWithTree(ctx, cmd)
		cmd.Env, cmd.Dir = env, os.TempDir()
		out, err := cmd.Output()
		var is struct {
			LoggedIn *bool  `json:"loggedIn"`
			Email    string `json:"email"`
		}
		switch {
		case json.Unmarshal(out, &is) != nil || is.LoggedIn == nil:
			return "", errors.Join(err, errors.New("no status"))
		case is.Email != "":
			return is.Email, nil
		case *is.LoggedIn:
			return "", errNameless
		} // it ends with 1 if nobody is signed in
	}
	return "", nil
}

func codexAccount(ctx context.Context, binPath string, env []string) (string, error) {
	raw, err := askCodex(ctx, binPath, env, "account/read", map[string]any{"refreshToken": false})
	var is struct {
		Account *struct {
			Type  string `json:"type"`
			Email string `json:"email"`
		} `json:"account"`
	}
	if err == nil {
		err = json.Unmarshal(raw, &is)
	}
	if err != nil {
		return "", err
	}
	token := slices.ContainsFunc(env, func(pair string) bool {
		name, value, _ := strings.Cut(pair, "=")
		return name == "CODEX_ACCESS_TOKEN" && value != ""
	})
	switch a := is.Account; {
	case a != nil && a.Email != "":
		return a.Email, nil
	case a == nil && !token || a != nil && (a.Type == "apiKey" || a.Type == "amazonBedrock"):
		return "", nil
	}
	return "", errNameless
}

// askCodex puts one question to an app-server that has no conversation open.
func askCodex(ctx context.Context, binPath string, env []string, method string, params any) (json.RawMessage, error) {
	cmd := exec.CommandContext(ctx, binPath, "app-server", "--stdio")
	StopWithTree(ctx, cmd) // the npm package starts the real program and leaves it the pipe
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	defer func() { _ = stdin.Close() }()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	for _, msg := range []map[string]any{
		{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{
			"clientInfo":   map[string]any{"name": "alex-probe", "version": version.Version},
			"capabilities": map[string]any{"experimentalApi": true},
		}},
		{"jsonrpc": "2.0", "method": "notifications/initialized"},
		{"jsonrpc": "2.0", "id": 2, "method": method, "params": params},
	} {
		if err = json.NewEncoder(stdin).Encode(msg); err != nil {
			return nil, err
		}
	}
	lines := bufio.NewScanner(stdout)
	lines.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for lines.Scan() {
		var got struct {
			ID     *int            `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(lines.Bytes(), &got) != nil || got.ID == nil || *got.ID != 2 {
			continue
		}
		if got.Error != nil {
			return nil, errors.New(got.Error.Message)
		}
		return got.Result, nil
	}
	return nil, errors.Join(lines.Err(), ctx.Err(), errors.New("no answer"))
}
