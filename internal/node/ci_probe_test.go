package node

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

// fakeGH puts a gh in PATH that answers with the files of a directory and notes how it was
// called. No test goes to a real host.
func fakeGH(t *testing.T) (dir string) {
	t.Helper()
	dir = t.TempDir()
	script := `#!/bin/sh
here=$(dirname "$0")
printf '%s\n' "$*" >>"$here/calls"
[ -z "$GH_ENTERPRISE_TOKEN" ] || echo leaked >>"$here/calls"
if [ "$1" = auth ]; then [ -f "$here/in" ] && echo secret; exit; fi
cat "$here/err" >&2 2>/dev/null
cat "$here/answer"
[ ! -s "$here/err" ]
`
	if err := testprog.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_ENTERPRISE_TOKEN", "secret")
	return dir
}

func ciSays(rollup, suites, flows string) string {
	if rollup != "null" {
		rollup = `{"state":"` + rollup + `"}`
	}
	return `{"data":{"repository":{"commit":{"statusCheckRollup":` + rollup + `,"checkSuites":{"nodes":[` + suites + `]}},"flows":` + flows + `}}}`
}

func TestCIOfTheCommitThatIsCheckedOut(t *testing.T) {
	const flows = `{"entries":[{"name":"ci.yml"}]}`
	run := func(event, status, conclusion string) string {
		return `{"status":"` + status + `","conclusion":"` + conclusion + `","workflowRun":{"event":"` + event + `"}}`
	}
	w := newTown(t)
	w.git(w.work, "remote", "set-url", "origin", "git@github.com:open-alex/demo.git")
	gh := fakeGH(t)
	find := func() (protocol.CIPlace, error) {
		res, err := w.d.findCI(t.Context())(protocol.CIQuery{Dirs: []string{w.at, w.wt, w.hosted}})
		place, _ := res.(protocol.CIPlace)
		return place, err
	}
	if _, err := find(); err == nil || !strings.Contains(err.Error(), "没有登录 github.com") {
		t.Fatalf("not signed in: %v", err)
	}
	put(t, gh, "in", "")
	for name, tc := range map[string]struct {
		answer, err   string
		ready, failed bool
		refused       string // what a new wait hears
	}{
		"passed":                       {answer: ciSays("SUCCESS", run("push", "COMPLETED", "SUCCESS")+`,{"status":"QUEUED","workflowRun":null},`+run("schedule", "IN_PROGRESS", ""), flows), ready: true},
		"a later job has not begun":    {answer: ciSays("SUCCESS", run("push", "IN_PROGRESS", ""), flows)},
		"running":                      {answer: ciSays("PENDING", "", flows)},
		"just pushed":                  {answer: ciSays("null", "", flows)},
		"failed":                       {answer: ciSays("FAILURE", "", flows), failed: true, refused: "没有通过"},
		"a workflow that cannot start": {answer: ciSays("null", run("push", "COMPLETED", "STARTUP_FAILURE"), flows), failed: true, refused: "没有通过"},
		"no CI":                        {answer: ciSays("null", "", "null"), refused: "没有任何 CI 检查"},
		"not pushed":                   {answer: `{"data":{"repository":{"commit":null,"flows":null}}}`, refused: "先推上去"},
		"no such repository":           {answer: `{"data":{"repository":null},"errors":[{"type":"NOT_FOUND"}]}`, err: "gh: no", refused: "看不到它"},
		"signed out":                   {answer: `{"message":"Bad credentials"}`, err: "gh: Bad credentials (HTTP 401)", refused: "没有登录"},
		"no connection":                {err: "error connecting", refused: "没能从 github.com 查到"},
	} {
		t.Run(name, func(t *testing.T) {
			put(t, gh, "answer", tc.answer)
			put(t, gh, "err", tc.err)
			place, err := find()
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Errorf("%+v %v", place, err)
				}
			} else if err != nil || place != (protocol.CIPlace{Repository: w.work, Commit: w.sha1, Subject: "the change"}) {
				t.Errorf("%+v %v", place, err)
			}
			got, err := w.d.projectProbe(t.Context(), protocol.ProjectProbe{Kind: protocol.ProbeCI, Repository: w.work, Commit: w.sha1})
			if got.Ready != tc.ready || got.Failed != tc.failed || (err != nil) != (tc.err != "") {
				t.Errorf("%+v %v", got, err)
			}
		})
	}
	calls, _ := os.ReadFile(filepath.Join(gh, "calls"))
	if s := string(calls); strings.Contains(s, "leaked") || !strings.Contains(s, "-f owner=open-alex -f name=demo -f commit="+w.sha1) {
		t.Fatal(s)
	}

	// What the owner installed under that name goes first.
	w.d.grant.Checkout, w.d.grant.Probes = w.work, map[string][]string{"ci": {"/usr/bin/true"}}
	if place, err := find(); err != nil || place != (protocol.CIPlace{Repository: w.work}) {
		t.Fatalf("%+v %v", place, err)
	}
	w.d.grant.Probes = nil

	q := protocol.ProjectProbe{Kind: protocol.ProbeCI, Repository: w.work, Commit: "--help"}
	if _, err := w.d.projectProbe(t.Context(), q); err == nil {
		t.Fatal("an option was taken for a commit")
	}
	w.d.grant.FullAccess = false
	if _, err := find(); err == nil || !strings.Contains(err.Error(), "不让 Alex 连网") {
		t.Fatal(err)
	}
	w.d.grant.FullAccess = true
	w.git(w.work, "remote", "set-url", "origin", w.bare)
	if _, err := find(); err == nil || !strings.Contains(err.Error(), "不是代码托管网站") {
		t.Fatal(err)
	}
}

func TestCIWithoutTheGitHubCLI(t *testing.T) {
	w := newTown(t)
	w.git(w.work, "remote", "set-url", "origin", "https://github.com/open-alex/demo")
	git := findTool("git")
	bin := t.TempDir()
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	was := toolDirs
	toolDirs = nil
	defer func() { toolDirs = was }()
	if _, err := w.d.findCI(t.Context())(protocol.CIQuery{Dirs: []string{w.wt}}); err == nil || !strings.Contains(err.Error(), "没有安装 GitHub CLI") {
		t.Fatal(err)
	}
}

func TestWhereARepositoryIsHosted(t *testing.T) {
	for remote, want := range map[string]string{
		"https://github.com/a/b.git":             "github.com a b",
		"https://user:pw@GitHub.com/a/b/":        "github.com a b",
		"git@github.com:a/b.c.git":               "github.com a b.c",
		"ssh://git@ssh.github.com:443/a/b.git":   "github.com a b",
		"ssh://git@git.example.com:2222/a/b.git": "git.example.com a b",
		"/srv/a/b.git":                           "",
		"file:///srv/a.git":                      "",
		"../b":                                   "",
		"git@gitlab.com:a/group/b.git":           "",
		"git@--help:a/b":                         "",
		"https://github.com/-f/b":                "",
	} {
		host, owner, name, ok := hostedAt(remote)
		if got := host + " " + owner + " " + name; ok != (want != "") || ok && got != want {
			t.Errorf("%s: %q %v", remote, got, ok)
		}
	}
}
