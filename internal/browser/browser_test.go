package browser

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Once the owner has signed in anew, the next step in a browser that runs already has
// that, and the executor hears nothing of the change.
func TestABrowserThatRunsGetsNewSignIns(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	signIn := func(who string) {
		for path, content := range map[string]string{"Default/Cookies": who, "Default/Cache/big": "x", saved: who} {
			path = filepath.Join(ownerProfile(dir), path)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	signIn("first")
	in, tell := io.Pipe()
	hear, out := io.Pipe()
	b := &bridge{dir: dir, session: "ses_a", self: "/opt/it's/alex", out: out, start: func(profile string) *exec.Cmd {
		return exec.Command("sh", "-c", `while read -r line; do case $line in
*'"initialize"'*) echo '{"id":1,"result":{}}';;
*tools/list*) echo '{"id":2,"result":{"tools":["look"]}}';;
*tools/call*) echo "{\"id\":2,\"who\":\"$(cat "$0/Default/Cookies")\"}";;
esac; done`, profile)
	}}
	ended := make(chan error, 1)
	go func() { ended <- b.serve(in) }()
	answers := bufio.NewScanner(hear)
	ask := func(line, want string) {
		t.Helper()
		if _, err := io.WriteString(tell, line+"\n"); err != nil {
			t.Fatal(err)
		}
		if !answers.Scan() || !strings.Contains(answers.Text(), want) {
			t.Fatalf("%s: got %q, want %q", line, answers.Text(), want)
		}
	}
	ask(`{"id":1,"method":"initialize"}`, `'/opt/it'\\''s/alex' 'browser' 'login'`)
	ask(`{"id":2,"method":"tools/list"}`, `"look"`)
	if isDir(filepath.Join(sessionDir(dir, "ses_a"), "profile")) {
		t.Error("the browser runs before it is used")
	}
	ask(`{"id":2,"method":"tools/call"}`, "first")
	signIn("second")
	ask(`{"id":2,"method":"tools/call"}`, "second")
	if isDir(filepath.Join(sessionDir(dir, "ses_a"), "profile", "Default", "Cache")) {
		t.Error("the cache was copied as well")
	}
	_ = tell.Close()
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
}
