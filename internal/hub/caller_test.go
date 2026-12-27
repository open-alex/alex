package hub

import (
	"cmp"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The test program is also the executor's shell: it makes one call and says what
// came of it. As a device it has another one make the call.
func init() {
	url := os.Getenv("ALEX_TEST_CALLS")
	if url == "" {
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "node" {
		shell := exec.Command(os.Getenv("ALEX_TEST_PROGRAM"))
		shell.Args = []string{"alex", "trigger", "create"}
		shell.Stdout, shell.Stderr = os.Stdout, os.Stderr
		_ = shell.Run()
		os.Exit(0)
	}
	req, _ := http.NewRequest("POST", url+cmp.Or(os.Getenv("ALEX_TEST_PATH"), "/api/v1/triggers"), strings.NewReader(cmp.Or(os.Getenv("ALEX_TEST_BODY"), `{"name":"自己敲的","kind":"interval","schedule_expr":"1h","prompt":"看看","enabled":true}`)))
	req.Header.Set("X-Alex-Web", "1")
	req.Header.Set("Origin", os.Getenv("ALEX_TEST_ORIGIN"))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	fmt.Println(resp.StatusCode, string(body))
	os.Exit(0)
}

// An executor that types the command itself is turned away and told what to use.
func TestExecutorCannotScheduleByCommand(t *testing.T) {
	h, _ := ownerSite(t)
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		args   []string
		origin string
	}{
		"beside the Hub":             {[]string{"alex", "node", "up"}, srv.URL},
		"in the program of the Hub":  {[]string{"alex", "trigger", "create"}, srv.URL},
		"without passing for a page": {[]string{"alex", "trigger", "create"}, ""},
	} {
		cmd := exec.Command(self)
		cmd.Args, cmd.Env = c.args, append(os.Environ(), "ALEX_TEST_CALLS="+srv.URL, "ALEX_TEST_ORIGIN="+c.origin, "ALEX_TEST_PROGRAM="+self)
		out, err := cmd.CombinedOutput()
		if got := string(out); err != nil || !strings.HasPrefix(got, "403 ") || !strings.Contains(got, ownerRequestTool+" 的 schedule") {
			t.Errorf("%s: %s %v", name, got, err)
		}
	}
	if list, _ := h.store.ListTriggers(t.Context()); len(list) != 0 {
		t.Fatalf("%+v", list)
	}
}

func TestWhoseChildTheCallerIs(t *testing.T) {
	const tree = `
    1     0 /sbin/launchd
  100     1 /Applications/Terminal.app
  101   100 -zsh
  102   101 alex trigger list
  200     1 /Users/lin/.alex/bin/alex hub serve --addr 127.0.0.1:9740
  210   200 claude -p
  211   210 /bin/zsh -c alex trigger create
  212   211 alex trigger create
  300     1 /tmp/alex node up --hub http://127.0.0.1:9740
  310   300 codex exec
  311   310 curl -X POST http://127.0.0.1:9740/api/v1/triggers
  400   210 node playwright test
  401   400 /tmp/alex-test hub serve --addr 127.0.0.1:9800
  402   400 chromium
  403   401 codex exec
  500   101 claude how do I use hub serve
  501   500 alex trigger create
  600   999 left behind by who has gone
  700     1 /Users/lin/My Tools/alex node up --hub http://127.0.0.1:9740
  710   700 codex exec
  800   101 /bin/sh how do I use hub serve
  801   800 alex trigger create
`
	all := processes(tree)
	for _, c := range []struct {
		pid, hub int
		want     bool
		who      string
	}{
		{102, 200, false, "the owner in his terminal"},
		{501, 200, false, "a helper he started himself"},
		{212, 200, true, "an executor of the Hub's own device"},
		{311, 200, true, "an executor of a device beside it"},
		{311, 401, true, "an executor of another Alex"},
		{402, 401, false, "the page in a test that an executor runs"},
		{403, 401, true, "an executor in that test"},
		{402, 200, true, "that page, but calling the real Hub"},
		{600, 200, false, "nobody knows"},
		{710, 200, true, "an executor of a device whose program is in a folder with a space"},
		{801, 200, false, "a helper he started himself, by its full path"},
	} {
		if got := startedByDevice(c.pid, c.hub, all); got != c.want {
			t.Errorf("%s: %v", c.who, got)
		}
	}
	const open = "p212\nf5\nn127.0.0.1:50001->127.0.0.1:9740\n"
	if !atFarEnd(open, "127.0.0.1:50001") || atFarEnd(open, "127.0.0.1:9740") || atFarEnd(open, "127.0.0.1:5000") {
		t.Error("the far end of the connection is taken for another one")
	}
	const linux = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:260C 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 11 1 0 100 0 0 10 0
   1: 0100007F:C351 0100007F:260C 01 00000000:00000000 00:00000000 00000000  1000        0 12 1 0 20 4 30 10 -1
   2: 0100007F:260C 0100007F:C351 01 00000000:00000000 00:00000000 00000000  1000        0 13 1 0 20 4 30 10 -1
   3: 0200A8C0:C351 08080808:01BB 01 00000000:00000000 00:00000000 00000000  1000        0 14 1 0 20 4 30 10 -1
   0: 0000000000000000FFFF00000100007F:C352 0000000000000000FFFF00000100007F:260C 01 00000000:00000000 00:00000000 00000000  1000        0 15 1 0
   1: 00000000000000000000000001000000:C351 00000000000000000000000001000000:260C 01 00000000:00000000 00:00000000 00000000  1000        0 16 1 0
`
	for addr, want := range map[string]string{
		"127.0.0.1:50001": "socket:[12]", "127.0.0.1:50002": "socket:[15]", "[::1]:50001": "socket:[16]", "127.0.0.1:50003": "",
	} {
		if got := strings.Join(socketsFrom(linux, addr), " "); got != want {
			t.Errorf("%s is the end of %q", addr, got)
		}
	}
}

// A local tool cannot stand in for the owner when the owner is asked to
// approve a command or make a choice. The fixture has no real requests.
func TestOwnerDecisionsCheckTheCallingProcess(t *testing.T) {
	h, _ := ownerSite(t)
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/approvals/apr_local/resolve", "/api/v1/choices/local/pick", "/api/v1/choices/local/dismiss"} {
		cmd := exec.Command(self)
		cmd.Args = []string{"alex", "node", "up"}
		cmd.Env = append(os.Environ(), "ALEX_TEST_CALLS="+srv.URL, "ALEX_TEST_ORIGIN="+srv.URL, "ALEX_TEST_PROGRAM="+self, "ALEX_TEST_PATH="+path, "ALEX_TEST_BODY={}")
		if out, err := cmd.CombinedOutput(); err != nil || !strings.HasPrefix(string(out), "403 ") {
			t.Errorf("%s must be refused at the owner boundary: %s (%v)", path, out, err)
		}
	}
}
