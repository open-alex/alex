package adapter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// With a key among his settings Claude worked in full access and said "Not logged in"
// in every other mode, for there it does not read them.
func TestClaudeKeyAmongSettings(t *testing.T) {
	b, outsider := outsiderRoom(t)
	settings := `{"env":{"ANTHROPIC_BASE_URL":"https://example.com","ANTHROPIC_AUTH_TOKEN":"MARK-KEY","OTHER_SECRET":"MARK-OTHER"}}`
	if err := os.WriteFile(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "settings.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	grant := &protocol.WorkspaceGrant{Work: b.Work, Scratch: b.Grant.Scratch}
	path := "PATH=" + os.Getenv("PATH")
	outsider.Outsider = &b
	for name, c := range map[string]struct {
		req protocol.AdapterStartRequest
		key string
	}{
		"only reads":         {protocol.AdapterStartRequest{Grant: grant, PermissionMode: domain.PermPlan}, "MARK-KEY"},
		"auto":               {protocol.AdapterStartRequest{Grant: grant, PermissionMode: domain.PermAuto}, "MARK-KEY"},
		"a small question":   {protocol.AdapterStartRequest{Grant: grant, OneShot: true}, "MARK-KEY"},
		"a single tool":      {protocol.AdapterStartRequest{OnlyTool: "alex_kb_search"}, "MARK-KEY"},
		"reads them itself":  {protocol.AdapterStartRequest{PermissionMode: domain.PermBypass}, ""},
		"for somebody else":  {outsider, ""},
		"before another one": {protocol.AdapterStartRequest{Grant: grant, CleanEnv: []string{path, "ANTHROPIC_AUTH_TOKEN=MARK-OLD"}}, "MARK-KEY"},
	} {
		t.Run(name, func(t *testing.T) {
			told := filepath.Join(t.TempDir(), "told")
			a := NewClaudeAdapter(script(t, `{ env | grep MARK; echo "args $*"; for f in "$@"; do [ -f "$f" ] && cat "$f"; done; } >"`+told+`"
echo '{"type":"result","subtype":"success","result":"ok"}'`), "")
			defer func() { _ = a.Close(t.Context()) }()
			c.req.SessionID, c.req.CWD, c.req.UserPrompt = "ses_1", b.Work, "hi"
			if len(c.req.CleanEnv) == 0 {
				c.req.CleanEnv = []string{path}
			}
			if err := a.StartOrResume(t.Context(), c.req); err != nil {
				t.Fatal(err)
			}
			for ev := range a.Events() {
				if ev.Kind == "completed" || ev.Kind == "error" {
					break
				}
			}
			raw, err := os.ReadFile(told)
			if err != nil {
				t.Fatal(err)
			}
			env, rest, _ := strings.Cut(string(raw), "args ")
			want := ""
			if c.key != "" {
				want = "ANTHROPIC_AUTH_TOKEN=" + c.key + "\n"
			}
			if env != want || strings.Contains(rest, "MARK-KEY") || strings.Contains(rest, "MARK-OTHER") {
				t.Fatalf("env %q, want %q, and the rest %s", env, want, rest)
			}
		})
	}
}
