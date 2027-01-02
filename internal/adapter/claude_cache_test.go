package adapter

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// After five minutes without a request Claude wrote whole conversations again.
func TestClaudeKeepsAConversationCachedForAnHour(t *testing.T) {
	b, outsider := outsiderRoom(t)
	outsider.Outsider = &b
	grant := &protocol.WorkspaceGrant{Work: b.Work, Scratch: b.Grant.Scratch}
	t.Setenv(cacheTTL, "") // the device may itself have been started by Claude
	if err := os.Unsetenv(cacheTTL); err != nil {
		t.Fatal(err)
	}
	path := "PATH=" + os.Getenv("PATH")
	for name, c := range map[string]struct {
		req  protocol.AdapterStartRequest
		want string
	}{
		"a turn":              {protocol.AdapterStartRequest{PermissionMode: domain.PermBypass, CleanEnv: []string{path}}, "1h"},
		"one that goes on":    {protocol.AdapterStartRequest{PermissionMode: domain.PermBypass, CleanEnv: []string{path}, ResumeRef: "native"}, "1h"},
		"under a grant":       {protocol.AdapterStartRequest{Grant: grant, PermissionMode: domain.PermAuto, CleanEnv: []string{path}}, "1h"},
		"for somebody else":   {outsider, "1h"},
		"with its own things": {protocol.AdapterStartRequest{PermissionMode: domain.PermBypass}, "1h"},
		"a small question":    {protocol.AdapterStartRequest{OneShot: true, CleanEnv: []string{path}}, ""},
		"the owner has said":  {protocol.AdapterStartRequest{PermissionMode: domain.PermBypass, CleanEnv: []string{path, cacheTTL + "=5m"}}, "5m"},
	} {
		t.Run(name, func(t *testing.T) {
			told := filepath.Join(t.TempDir(), "told")
			a := NewClaudeAdapter(script(t, `printf %s "$`+cacheTTL+`" >"`+told+`"
echo '{"type":"result","subtype":"success","result":"ok"}'`), "")
			defer func() { _ = a.Close(t.Context()) }()
			c.req.SessionID, c.req.CWD, c.req.UserPrompt = "ses_1", b.Work, "hi"
			if err := a.StartOrResume(t.Context(), c.req); err != nil {
				t.Fatal(err)
			}
			for ev := range a.Events() {
				if ev.Kind == "completed" || ev.Kind == "error" {
					break
				}
			}
			if got, err := os.ReadFile(told); err != nil || string(got) != c.want {
				t.Fatalf("told %q, %v, want %q", got, err, c.want)
			}
		})
	}
}
