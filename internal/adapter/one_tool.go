package adapter

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// codexToolless takes away the tools that Codex has of its own, and the apps and
// plugins with all they bring.
func codexToolless() []string {
	var args []string
	for _, name := range []string{"apps", "goals", "hooks", "image_generation", "multi_agent", "plugins", "remote_plugin", "shell_tool", "view_image"} {
		args = append(args, "-c", "features."+name+"=false")
	}
	return append(args, "-c", `web_search="disabled"`)
}

// codexWithoutOthers also takes away the MCP servers the owner set up, which run
// outside of the sandbox. A table given with -c only adds to his, so each server
// has to be named. Whoever cannot be asked for them does not run the turn.
func codexWithoutOthers(ctx context.Context, binary string, req protocol.AdapterStartRequest) ([]string, error) {
	args := codexToolless()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second) // it gives those on the network five to answer
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, append([]string{"mcp", "list", "--json"}, args...)...)
	StopWithTree(ctx, cmd)
	cmd.Dir, cmd.Env = req.CWD, req.CleanEnv
	var servers []struct{ Name string }
	out, err := cmd.Output()
	if err == nil {
		err = json.Unmarshal(out, &servers)
	}
	if err != nil {
		return nil, say.Errorf("查不出 Codex 还接了哪些别的工具，这一轮没有开始：%w", err)
	}
	var off []string
	for _, s := range servers {
		if s.Name != "alex" { // that one is replaced below
			name, _ := json.Marshal(s.Name)
			off = append(off, string(name)+"={enabled=false}")
		}
	}
	return append(args, "-c", "mcp_servers={"+strings.Join(off, ",")+"}"), nil
}
