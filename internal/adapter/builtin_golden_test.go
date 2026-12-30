package adapter

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/mcpshim"
	"github.com/open-alex/alex/internal/protocol"
)

// Both executors see the same raw list. Outsider restrictions live in the
// launch arguments, so freeze those too, including when there is no server.
func TestBuiltinListsGolden(t *testing.T) {
	for _, harness := range []domain.HarnessKind{domain.HarnessCC, domain.HarnessCodex} {
		for _, tc := range []struct {
			name    string
			desk    bool
			only    string
			outside []string
		}{
			{name: "ordinary"}, {name: "desk", desk: true},
			{name: "history", only: protocol.HistoryTool}, {name: "meet", only: protocol.MeetTool},
			{name: "group-empty", outside: []string{}},
			{name: "group-kb", outside: []string{"alex_kb_search", "alex_kb_read"}},
			{name: "group-service", outside: []string{"alex_extension_list", "alex_extension_call"}},
			{name: "group-both", outside: []string{"alex_kb_search", "alex_kb_read", "alex_extension_list", "alex_extension_call"}},
			{name: "outsider", outside: []string{"alex_ping", "alex_im_history"}},
			{name: "no-shim"},
		} {
			t.Run(string(harness)+"/"+tc.name, func(t *testing.T) {
				b, req := outsiderRoom(t)
				req.Desk, req.OnlyTool, req.MCPSocketPath, req.CleanEnv = tc.desk, tc.only, "shim.sock", os.Environ()
				req.PermissionMode = domain.PermDefault
				if tc.name == "no-shim" {
					req.MCPSocketPath = ""
				}
				if tc.outside != nil {
					b.Alex = tc.outside
					req.Outsider = &b
				}
				// Capture the actual per-turn config before the adapter removes it.
				log := filepath.Join(t.TempDir(), "args")
				var a protocol.HarnessAdapter
				if harness == domain.HarnessCC {
					a = NewClaudeAdapter(script(t, `printf '%s\n' "$@" >"`+log+`"
for arg; do if [ "$last" = --mcp-config ]; then cat "$arg" >"`+log+`.json"; fi; last=$arg; done
echo '{"type":"result","result":"ok"}'`), "alex")
				} else {
					a = NewCodexAdapter(script(t, `if [ "$1" = mcp ]; then echo '[]'; exit; fi
printf '%s\n' "$@" >"`+log+`"
while read -r line; do case "$line" in *thread/start*) exit;; esac; done`), "alex")
				}
				closeAfter(t, a)
				if err := a.StartOrResume(t.Context(), req); err != nil {
					t.Fatal(err)
				}
				turnEnd(t, a)
				raw, err := os.ReadFile(log)
				if err != nil {
					t.Fatal(err)
				}
				args := strings.Split(strings.TrimSpace(string(raw)), "\n")
				type server struct{ Args []string }
				var servers struct {
					MCPServers map[string]server
				}
				var limits []string
				if harness == domain.HarnessCC {
					if slices.Contains(args, "--mcp-config") {
						cfg, err := os.ReadFile(log + ".json")
						if err != nil || json.Unmarshal(cfg, &servers) != nil {
							t.Fatal("bad Claude config", err)
						}
					}
					for i, arg := range args {
						if arg == "--allowedTools" || arg == "--disallowedTools" {
							limits = append(limits, arg, args[i+1])
						}
					}
				} else {
					for _, arg := range args {
						if rest, ok := strings.CutPrefix(arg, "mcp_servers.alex.args="); ok {
							var shim server
							if err := json.Unmarshal([]byte(rest), &shim.Args); err != nil {
								t.Fatal(err)
							}
							servers.MCPServers = map[string]server{"alex": shim}
						}
						if strings.HasPrefix(arg, "mcp_servers.alex.enabled_tools=") {
							limits = append(limits, arg)
						}
					}
				}
				if tc.outside != nil {
					data, err := json.Marshal(limits)
					if err != nil {
						t.Fatal(err)
					}
					checkBuiltinBytes(t, string(harness)+"-"+tc.name, data)
				}
				_, alex := servers.MCPServers["alex"]
				_, owner := servers.MCPServers["owner"]
				if alex != (req.MCPSocketPath != "" && (tc.outside == nil || len(tc.outside) > 0)) || owner != (alex && harness == domain.HarnessCC && tc.only == "" && tc.outside == nil) {
					t.Fatalf("servers: %v", servers)
				}
				for name, server := range servers.MCPServers {
					list := "ordinary"
					var only []string
					ask, desk := slices.Contains(server.Args, "--ask"), slices.Contains(server.Args, "--desk")
					if i := slices.Index(server.Args, "--only"); i >= 0 {
						only = []string{server.Args[i+1]}
					}
					switch {
					case name == "owner":
						list = "approval"
					case tc.desk || tc.only != "":
						list = tc.name
					}
					var out bytes.Buffer
					if err := mcpshim.ServeStdio(t.Context(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`), &out, "", "ses", ask, desk, only...); err != nil {
						t.Fatal(err)
					}
					checkBuiltinBytes(t, list, out.Bytes())
				}
			})
		}
	}
}

func checkBuiltinBytes(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", "builtins", name+".json")
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s changed (got %d bytes, want %d)", path, len(got), len(want))
	}
}
