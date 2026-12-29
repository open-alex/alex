package hub

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/testprog"
)

// builder answers as claude in a checkout. What it is told decides what it does.
const builder = `#!/bin/sh
case " $* " in *" -p "*) ;; *) echo qa; exit 0 ;; esac
# A small question: he has said nothing against a commit, and there is no name for it.
case " $* " in *" --no-session-persistence "*) echo '{"type":"result","is_error":false,"result":"{\"choice\":\"commit\",\"sure\":0.95}"}'; exit 0 ;; esac
dir=$(dirname "$0")
for word; do :; done
case $word in *修复计算结果*)
	printf 'package qa\n\nfunc result() int { return 42 }\n' >calc.go
	n=0; while [ -f "$dir/slow" ] && [ $((n+=1)) -lt 6000 ]; do sleep 0.05; done ;;
esac
case $word in *顺便加上说明*) printf 'package qa\n\n// result is the answer.\n' >doc.go ;; esac
echo turn >>"$dir/told"
echo '{"type":"system","subtype":"init","session_id":"native"}'
echo '{"type":"result","is_error":false,"result":"改好了"}'
`

// hostedSite is a project Alex looks after: a real device program works in a
// real checkout, tests what comes out and commits it. Only claude is a stand-in.
type hostedSite struct {
	*resumeSite
	repo string
}

func newHostedSite(t *testing.T) *hostedSite {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	s := &hostedSite{resumeSite: newResumeSite(t, "本机", domain.HarnessCC)}
	t.Setenv("PATH", s.dir+string(os.PathListSeparator)+os.Getenv("PATH")) // small questions go to the claude found there
	s.leave()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.repo = filepath.Join(root, "work", "repo")
	for _, dir := range []string{s.repo, filepath.Join(root, "scratch")} {
		if err = os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	fixtureGoCache(t, filepath.Join(root, "scratch"))
	grant, _ := json.Marshal(protocol.WorkspaceGrant{Work: filepath.Join(root, "work"), Scratch: filepath.Join(root, "scratch"), Checkout: s.repo, Verification: "go-test", TargetBranch: "main"})
	for name, text := range map[string]string{
		filepath.Join(s.dir, "claude"):                       builder,
		filepath.Join(s.dir, "node", "workspace-grant.json"): string(grant),
		filepath.Join(s.repo, "go.mod"):                      "module qa\n\ngo 1.23\n",
		filepath.Join(s.repo, "calc.go"):                     "package qa\n\nfunc result() int { return 0 }\n",
		// The check takes as long as the test needs it to.
		filepath.Join(s.repo, "calc_test.go"): `package qa

import (
	"os"
	"testing"
	"time"
)

func TestResult(t *testing.T) {
	_ = os.WriteFile("` + s.dir + `/checking", nil, 0o600)
	for i := 0; i < 600; i++ {
		if _, err := os.Stat("` + s.dir + `/hold"); err != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if result() != 42 {
		t.Fatal("calculation mismatch")
	}
}
`,
	} {
		if err = testprog.WriteFile(name, []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	s.git("init", "-q", "-b", "main")
	s.git("add", ".")
	s.git("-c", "user.name=qa", "-c", "user.email=qa@local", "commit", "-qm", "initial")
	h := s.hub.Load()
	id, err := h.store.SaveProject(t.Context(), store.Project{Name: "计算库", Folders: []store.ProjectFolder{{NodeID: "nod_mac", Path: s.repo, VCS: "git"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = h.store.SetProjectPolicy(t.Context(), id, &store.ProjectPolicy{NodeID: "nod_mac", Repository: s.repo, Check: "go-test", Finish: "commit", Branch: "main", Default: true}); err != nil {
		t.Fatal(err)
	}
	s.arrive()
	return s
}

func (s *hostedSite) git(args ...string) string {
	s.Helper()
	out, err := exec.CommandContext(s.Context(), "git", append([]string{"-c", "core.hooksPath=/dev/null", "-C", s.repo}, args...)...).CombinedOutput()
	if err != nil {
		s.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (s *hostedSite) flag(name string, on bool) {
	s.Helper()
	file := filepath.Join(s.dir, name)
	if !on {
		_ = os.Remove(file)
	} else if err := os.WriteFile(file, nil, 0o600); err != nil {
		s.Fatal(err)
	}
}

// say is what the page sends: once a conversation is open, how it was run before.
func (s *hostedSite) say(tid domain.ThreadID, text string, via func(*http.Request)) SendResult {
	s.Helper()
	body := map[string]string{"prompt": text, "tier": "workhorse"}
	if tid != "" {
		delete(body, "tier")
		was := openThread(s.T, s.hub.Load(), tid).Session
		body["thread_id"], body["node"], body["harness"], body["cwd"], body["permission_mode"] = string(tid), "mac", string(was.Harness), was.CWD, string(was.PermissionMode)
	}
	return speak(s.T, s.hub.Load(), "/api/v1/chat/send", body, via)
}

func (s *hostedSite) told(n int) {
	s.Helper()
	waitForCondition(s.T, 15*time.Second, func() bool { return len(s.read("told")) >= n }, "claude to be told")
}

// goal finds the mission of the conversation and lets the Hub go on with it
// until it is as far as wanted.
func (s *hostedSite) goal(tid domain.ThreadID, what string, far func(store.MissionControl) bool) store.MissionControl {
	s.Helper()
	h := s.hub.Load()
	var c store.MissionControl
	defer func() {
		if s.Failed() {
			s.Logf("%s: phase=%s asked=%v %s\n%s\n%s", what, c.Phase, c.Asked, c.Detail, s.git("log", "--stat", "--oneline"), openThread(s.T, h, tid).said())
		}
	}()
	waitForCondition(s.T, 60*time.Second, func() bool {
		h.tickControls(s.Context())
		if th, err := h.store.GetThread(s.Context(), tid); err == nil && th.MissionID != "" {
			c, _ = h.store.Control(s.Context(), th.MissionID)
		}
		return far(c) || c.Asked
	}, what)
	return c
}

// More is said about work that is being tested or committed. It belongs to it:
// one commit has both, and nobody is asked to sort out the workspace.
func TestWordsWhileTheWorkIsCheckedJoinIt(t *testing.T) {
	page := func(via func(*http.Request)) func(*hostedSite, domain.ThreadID, string) {
		return func(s *hostedSite, tid domain.ThreadID, text string) { s.say(tid, text, via) }
	}
	goalPage := func(open bool) func(*hostedSite, domain.ThreadID, string) {
		return func(s *hostedSite, tid domain.ThreadID, text string) {
			s.Helper()
			th, err := s.hub.Load().store.GetThread(s.Context(), tid)
			if err != nil {
				s.Fatal(err)
			}
			body := map[string]string{"instruction": text, "thread_id": string(tid)}
			if open {
				body = map[string]string{"instruction": text, "tier": "workhorse", "node": "mac", "cwd": s.repo}
			}
			if w := webCall(s.T, s.hub.Load(), "POST", "/api/v1/missions/"+string(th.MissionID)+"/instruct", body, viaLocal); w.Code != 200 {
				s.Fatalf("%d %s", w.Code, w.Body)
			}
		}
	}
	const more, ask = "顺便加上说明", "现在怎么样"
	for _, c := range []struct {
		name  string
		early bool // while the first turn still works
		say   func(*hostedSite, domain.ThreadID, string)
		text  string
		files []string
	}{
		{"还在做时补一句", true, page(viaLocal), more, []string{"calc.go", "doc.go"}},
		{"检查时在对话里补一句", false, page(viaLocal), more, []string{"calc.go", "doc.go"}},
		{"检查时从域名补一句", false, page(viaDomain), more, []string{"calc.go", "doc.go"}},
		{"检查时在事项里追加一条", false, goalPage(false), more, []string{"calc.go", "doc.go"}},
		{"检查时在事项里另开一条对话", false, goalPage(true), more, []string{"calc.go", "doc.go"}},
		{"检查时只问一句", false, page(viaLocal), ask, []string{"calc.go"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newHostedSite(t)
			inSettings(t, s.hub.Load(), "auto")
			s.flag("hold", true)
			s.flag("slow", c.early)
			first := s.say("", "修复计算结果", viaLocal)
			if c.early {
				waitForCondition(t, 10*time.Second, func() bool {
					raw, _ := os.ReadFile(filepath.Join(s.repo, "calc.go"))
					return strings.Contains(string(raw), "42")
				}, "work to begin")
				c.say(s, first.ThreadID, c.text)
				s.flag("slow", false)
			} else {
				s.goal(first.ThreadID, "the check to begin", func(store.MissionControl) bool { return exists(filepath.Join(s.dir, "checking")) })
				c.say(s, first.ThreadID, c.text)
			}
			s.told(2)
			s.ends(first.ThreadID, domain.SessionCompleted)
			s.flag("hold", false)
			if got := s.goal(first.ThreadID, "the goal to be done", func(c store.MissionControl) bool { return c.Phase == "done" }); got.Asked {
				t.Fatalf("the owner is asked: %s", got.Detail)
			}
			if n := s.git("rev-list", "--count", "HEAD"); n != "2" {
				t.Fatalf("%s commits", n)
			}
			if files := strings.Fields(s.git("show", "--name-only", "--format=", "HEAD")); !slices.Equal(files, c.files) {
				t.Fatalf("committed %v, want %v", files, c.files)
			}
			if left := s.git("status", "--porcelain"); left != "" {
				t.Fatalf("left behind: %s", left)
			}
		})
	}
}

func exists(name string) bool {
	_, err := os.Stat(name)
	return err == nil
}

// Only the synthetic Go repositories built by these tests share their compiler
// cache. Checkouts and workspaces stay private and tests still use -count=1.
func fixtureGoCache(t *testing.T, scratch string) {
	t.Helper()
	// The check would build the standard library anew for every test.
	built, err := exec.CommandContext(t.Context(), "go", "env", "GOCACHE").Output()
	if err == nil {
		err = os.Symlink(strings.TrimSpace(string(built)), filepath.Join(scratch, "go-build"))
	}
	if err != nil {
		t.Fatal(err)
	}
}
