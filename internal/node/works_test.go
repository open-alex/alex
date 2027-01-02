package node

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// hearsWire is a connection whose other end passes on all that is written to it.
func hearsWire(t *testing.T) (*websocket.Conn, chan protocol.WireMessage) {
	t.Helper()
	heard := make(chan protocol.WireMessage, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		for {
			_, raw, err := c.Read(r.Context())
			if err != nil {
				return
			}
			var msg protocol.WireMessage
			_ = json.Unmarshal(raw, &msg)
			heard <- msg
		}
	}))
	t.Cleanup(srv.Close)
	c, resp, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	return c, heard
}

// A request that nobody has sorted would run where neither the owner nor an upgrade sees it.
func TestEveryRequestSaysWhatBecomesOfIt(t *testing.T) {
	for method := range requests {
		if !slices.Contains([]string{protocol.WorkAgain, protocol.WorkFinishes, protocol.WorkLooks}, protocol.Works[method]) {
			t.Errorf("say in protocol.Works what becomes of %s when the program ends while it runs", method)
		}
	}
	for method := range protocol.Works {
		if requests[method] == nil {
			t.Errorf("protocol.Works sorts %s, and this device does not know it", method)
		}
	}
	if len(requests) < 30 {
		t.Fatal(slices.Sorted(maps.Keys(requests)))
	}
}

// Words and approvals for a turn go past the list, because the turn is on it. Nothing else may.
func TestNothingBeginsPastTheList(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "daemon.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	begun := 0
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "handleWire" {
			ast.Inspect(fn, func(n ast.Node) bool {
				if call, ok := n.(*ast.GoStmt); ok {
					if f, ok := call.Call.Fun.(*ast.SelectorExpr); !ok || f.Sel.Name != "oneAtATime" {
						t.Error("handleWire begins something itself. Add it to requests and to protocol.Works, so that it is on the list of what the device is at")
					}
					begun++
				}
				return true
			})
		}
	}
	if begun != 2 {
		t.Errorf("handleWire begins %d things, not the two it may", begun)
	}
}

func TestWhatIsAskedDecidesWhatBecomesOfIt(t *testing.T) {
	for _, c := range []struct {
		method string
		params any
		want   string
	}{
		{protocol.MethodSpareRepo, protocol.SpareRepoRequest{Step: protocol.SpareUpdate}, protocol.WorkAgain},
		{protocol.MethodSpareRepo, protocol.SpareRepoRequest{Step: protocol.SpareClose}, protocol.WorkFinishes},
		{protocol.MethodProjectDir, protocol.ProjectDirRequest{Path: "/x"}, protocol.WorkLooks},
		{protocol.MethodProjectDir, protocol.ProjectDirRequest{Path: "/x", Make: true}, protocol.WorkFinishes},
		{protocol.MethodRepositoryChange, protocol.RepositoryChange{Do: protocol.RepositoryLook}, protocol.WorkLooks},
		{protocol.MethodRepositoryChange, protocol.RepositoryChange{Do: protocol.RepositoryDelete}, protocol.WorkFinishes},
		{protocol.MethodMarket, map[string]string{"Action": "browse"}, protocol.WorkAgain},
		{protocol.MethodMarket, map[string]string{"Action": "install"}, protocol.WorkFinishes},
		{protocol.MethodTurnUndo, nil, protocol.WorkFinishes},
	} {
		raw, _ := json.Marshal(c.params)
		if got := protocol.ClassOf(c.method, raw); got != c.want {
			t.Errorf("%s %s is %q, not %q", c.method, raw, got, c.want)
		}
	}
}

func TestTheDeviceTellsWhatItIsAt(t *testing.T) {
	c, heard := hearsWire(t)
	d := &Daemon{cfg: DaemonConfig{NodeDir: t.TempDir()}, conn: c, nodeID: "nod_mac", access: map[domain.SessionID]sessionAccess{"ses_one": {}}}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go d.tellWorks(ctx)
	soon(t, "it does not listen", func() bool { d.jobs.mu.Lock(); defer d.jobs.mu.Unlock(); return d.jobs.changed != nil })
	over := make(chan struct{})
	d.starts(protocol.Activity{Kind: protocol.MethodAskOnce, Class: protocol.WorkAgain, For: "knowledge"}, func() { <-over })
	d.starts(protocol.Activity{Kind: protocol.MethodTurnUndo, Class: protocol.WorkFinishes}, func() { <-over })
	tells := func(n int) []protocol.Activity {
		t.Helper()
		for {
			select {
			case msg := <-heard:
				var got protocol.NodeActivity
				if msg.Method != protocol.MethodNodeActivity || json.Unmarshal(msg.Params, &got) != nil {
					t.Fatalf("%+v", msg)
				}
				if len(got.Activities) == n {
					return got.Activities
				}
			case <-time.After(4 * time.Second):
				t.Fatal("it told nothing")
			}
		}
	}
	got := tells(3)
	if got[0].Kind != protocol.KindTurn || got[0].For != "ses_one" || got[1].For != "knowledge" || got[2].Class != protocol.WorkFinishes || got[2].Since.IsZero() {
		t.Fatalf("%+v", got)
	}
	// Whoever restarts it by hand reads the same.
	var file finishingFile
	raw, err := os.ReadFile(finishingPath(d.cfg.NodeDir))
	if err != nil || json.Unmarshal(raw, &file) != nil || file.Pid != os.Getpid() || len(file.List) != 1 {
		t.Fatal(string(raw), err)
	}
	close(over)
	tells(1)
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	d.starts(protocol.Activity{Kind: "late", Class: protocol.WorkFinishes}, func() { t.Error("it began something while it ends") })
	d.jobs.Wait()
}

// A fetch that is cut off must not keep the next one out.
func TestACutOffGitLeavesNoLock(t *testing.T) {
	dir := t.TempDir()
	tool, done := filepath.Join(dir, "remote"), filepath.Join(dir, "done")
	if out, err := exec.CommandContext(t.Context(), "git", "init", "--quiet", dir).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	// Git runs it as an alias, in place of a remote that does not answer.
	script := "!trap 'rm -f " + tool + "; touch " + done + "; exit 1' TERM; touch " + tool + "; while :; do sleep 0.05; done; :"
	ctx, cut := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_, _ = spareGit(ctx, dir, "-c", "alias.hangs="+script, "hangs")
	}()
	soon(t, "it did not begin", func() bool { _, err := os.Stat(tool); return err == nil })
	cut()
	<-ended
	soon(t, "it was not given the time to clean up", func() bool { _, err := os.Stat(done); return err == nil })
}
