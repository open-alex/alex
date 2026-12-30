package plugin

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// Server retains the original config (including env and headers). Flags are
// advisory only; neither parsing nor flagging runs or rewrites the command.
type Server struct {
	Command, URL, Type           string
	Args                         []string
	Raw                          json.RawMessage `json:"-"`
	UnpinnedDownload, RemoteHTTP bool            `json:"-"`
}

func (m *Manifest) mergeServers(raw json.RawMessage) error {
	var configs map[string]json.RawMessage
	if err := json.Unmarshal(raw, &configs); err != nil {
		return err
	}
	if configs == nil {
		return fmt.Errorf("expected MCP server map")
	}
	for name, b := range configs {
		var server Server
		if err := json.Unmarshal(b, &server); err != nil {
			return fmt.Errorf("server %q: %w", name, err)
		}
		server.Raw = b
		server.UnpinnedDownload = unpinned(server.Command, server.Args)
		u := strings.ToLower(server.URL)
		server.RemoteHTTP = strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") || server.Type == "http" || server.Type == "sse" || server.Type == "streamable-http"
		m.MCPServers[name] = server
	}
	return nil
}

var (
	npmPin = regexp.MustCompile("@[0-9]+[.][0-9]+[.][0-9]+([-+][a-zA-Z0-9.+-]+)?$")
	uvPin  = regexp.MustCompile("(@|==)[0-9]+([.][0-9]+)*([a-z]+[0-9]+)?([+.-][a-zA-Z0-9.-]+)?$")
)

// Inspect the package operand, not version-looking arguments to the server.
func unpinned(command string, args []string) bool {
	runner := filepath.Base(command)
	if runner != "npx" && runner != "uvx" {
		return false
	}
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		switch arg {
		case "-p", "--package", "--from":
			if len(args) == 0 {
				return true
			}
			arg = args[0]
		case "--registry", "--cache", "--python", "--index-url", "--index", "--directory":
			if len(args) > 0 {
				args = args[1:]
			}
			continue
		default:
			if strings.HasPrefix(arg, "--package=") || strings.HasPrefix(arg, "--from=") {
				_, arg, _ = strings.Cut(arg, "=")
			} else if strings.HasPrefix(arg, "-") {
				continue
			}
		}
		if runner == "npx" {
			return !npmPin.MatchString(arg)
		}
		return !uvPin.MatchString(arg)
	}
	return true
}
