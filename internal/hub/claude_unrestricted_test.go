package hub

import (
	"cmp"
	"encoding/json"
	"errors"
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

// claudeAtHome answers as claude and keeps its conversations where the real one
// does, below the settings directory it is given. "starts" has a line for every
// turn: whether the device holds it to its directories, the tier, and whether it
// goes on with a conversation. "told" is all that it hears the last time.
const claudeAtHome = `#!/bin/sh
case " $* " in *" -p "*) ;; *) exit 0 ;; esac
for word; do
	[ "$word" = -- ] && break
	case $last in
	--permission-mode) mode=$word ;;
	--resume) given=$word ;;
	esac
	[ "$word" = --restricted ] && held=held
	last=$word
done
ref=${given:-native-$$}
echo "${held:-free}-$mode${given:+-again}" >>'DIR/starts'
{
	printf '%s\n' "$*"
	for word; do case $word in *alex-context-*) cat "$(printf '%s' "$word" | sed "s/.*cat '\([^']*\)'.*/\1/")" ;; esac; done
	cat
} >'DIR/told'
[ -z "$given" ] || [ -f "$CLAUDE_CONFIG_DIR/$ref" ] || { echo "No conversation found with session ID: $given" >&2; exit 1; }
: >"$CLAUDE_CONFIG_DIR/$ref"
echo '{"type":"system","subtype":"init","session_id":"'$ref'","permissionMode":"'$mode'"}'
[ ! -e 'DIR/busy' ] || sleep 60
echo '{"type":"result","is_error":false,"result":"记下了"}'
`

// limitedSite is a device with a grant, in which the owner may say that it does not
// hold Claude. The device program, the Hub and the adapter are the real ones.
type limitedSite struct {
	*resumeSite
	grant protocol.WorkspaceGrant
}

func newLimitedSite(t *testing.T) *limitedSite {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	s := &limitedSite{resumeSite: newResumeSite(t, "本机", domain.HarnessCC)}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.grant = protocol.WorkspaceGrant{Work: filepath.Join(root, "work"), Scratch: filepath.Join(root, "scratch")}
	if err := errors.Join(os.Mkdir(s.grant.Work, 0o700), os.Mkdir(s.grant.Scratch, 0o700),
		testprog.WriteFile(filepath.Join(s.dir, "claude"), []byte(strings.ReplaceAll(claudeAtHome, "DIR", s.dir)), 0o700)); err != nil {
		t.Fatal(err)
	}
	return s
}

// lets writes the owner's word into the grant and starts the device again with it.
func (s *limitedSite) lets(claude bool) {
	s.Helper()
	s.leave()
	s.grant.ClaudeUnrestricted = claude
	raw, _ := json.Marshal(s.grant)
	if err := os.WriteFile(filepath.Join(s.dir, "node", "workspace-grant.json"), raw, 0o600); err != nil {
		s.Fatal(err)
	}
	s.arrive()
}

func (s *limitedSite) wantStarts(want ...string) {
	s.Helper()
	if got := s.read("starts"); !slices.Equal(got, want) {
		s.Fatalf("Claude was started as %v, want %v", got, want)
	}
}

// The owner changes his mind about Claude on a device. What he settled with it
// before is kept somewhere else on that device, and still every conversation goes on.
func TestTalksWithClaudeGoOnWhenTheOwnerStopsRestrictingIt(t *testing.T) {
	s := newLimitedSite(t)
	s.lets(false)
	tid := s.say("", "先定下端口用 8080").ThreadID
	s.ends(tid, domain.SessionCompleted)
	s.say(tid, "再定下用 HTTPS")
	s.ends(tid, domain.SessionCompleted)
	starts := []string{"held-default", "held-default-again"}
	s.wantStarts(starts...)

	const why = "已换新会话，原因是Claude Code 在这台设备上能动的范围和上一轮不同。最初的要求、改过的文件和最近几轮对话已经带过去。"
	for n, c := range []struct {
		lets  bool
		start string
	}{{true, "free-auto"}, {false, "held-default"}} {
		s.lets(c.lets)
		s.say(tid, "继续")
		v := s.ends(tid, domain.SessionCompleted, domain.SessionFailed)
		if starts = append(starts, c.start); v.Session.Status != domain.SessionCompleted || strings.Count(v.said(), why) != n+1 {
			t.Fatalf("ended as %s:\n%s", v.Session.Status, v.said())
		}
		s.wantStarts(starts...)
		told, _ := os.ReadFile(filepath.Join(s.dir, "told"))
		for _, what := range []string{"先定下端口用 8080", "再定下用 HTTPS"} {
			if !strings.Contains(string(told), what) {
				t.Errorf("it does not know of %q:\n%s", what, told)
			}
		}
		s.say(tid, "再看一眼")
		if v = s.ends(tid, domain.SessionCompleted, domain.SessionFailed); v.Session.Status != domain.SessionCompleted {
			t.Fatalf("ended as %s:\n%s", v.Session.Status, v.said())
		}
		starts = append(starts, c.start+"-again")
		s.wantStarts(starts...)
	}
}

// The device goes away while Claude only looks at something, and is back.
func TestUnrestrictedClaudeGoesOnOnceItsDeviceIsBack(t *testing.T) {
	s := newLimitedSite(t)
	s.lets(true)
	busy := filepath.Join(s.dir, "busy")
	if err := os.WriteFile(busy, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), "sh", "-c", "cd '"+s.grant.Work+"'; git init -q; git -c user.name=t -c user.email=t@t commit -q --allow-empty -m start").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	h := s.hub.Load()
	res := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看", "harness": "cc", "node": "mac", "cwd": s.grant.Work, "permission_mode": "plan"}, viaLocal)
	waitForCondition(t, 10*time.Second, func() bool {
		sess, err := h.store.GetSession(t.Context(), res.SessionID)
		return err == nil && sess.CLISessionRef != ""
	}, "Claude to open its conversation")
	s.leave()
	if err := os.Remove(busy); err != nil {
		t.Fatal(err)
	}
	s.arrive()
	if v := s.ends(res.ThreadID, domain.SessionCompleted, domain.SessionFailed, domain.SessionInterrupted); v.Session.Status != domain.SessionCompleted || v.Session.ID != res.SessionID {
		t.Fatalf("ended as %s:\n%s", v.Session.Status, v.said())
	}
	s.wantStarts("free-plan", "free-plan-again")
}

// The word is for him and for what Alex does for him. Nobody else gets more by it,
// and neither does the step that only settles what a goal does next.
func TestForWhomClaudeIsNotRestricted(t *testing.T) {
	s := newLimitedSite(t)
	s.lets(true)
	h := s.hub.Load()
	turn := func(req SendRequest) func() domain.ThreadID {
		return func() domain.ThreadID {
			req.Prompt, req.NodeName, req.Harness, req.CWD, req.Channel = "看看", "mac", domain.HarnessCC, ".", cmp.Or(req.Channel, "trigger")
			res, err := h.startTurn(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			return res.ThreadID
		}
	}
	page := func(tier string, via func(*http.Request)) func() domain.ThreadID {
		return func() domain.ThreadID {
			return speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看", "harness": "cc", "node": "mac", "cwd": ".", "permission_mode": tier}, via).ThreadID
		}
	}
	var want []string
	for _, c := range []struct {
		who, start string
		say        func() domain.ThreadID
	}{
		{"the owner, who wants to be asked", "free-default", page("default", viaLocal)},
		{"the owner", "free-auto", page("auto", viaLocal)},
		{"the owner from outside", "free-auto", page("auto", viaDomain)},
		{"the owner, only to look", "free-plan", page("plan", viaLocal)},
		{"a program on this machine", "held-default", page("auto", noOwner)},
		{"Alex, for a schedule of his", "free-auto", turn(SendRequest{by: speaker{Name: itself}, PermissionMode: domain.PermAuto})},
		{"a model that carries out what he said", "free-auto", turn(SendRequest{by: speaker{Name: "model", Helps: true}, PermissionMode: domain.PermAuto})},
		{"any other model", "held-default", turn(SendRequest{by: speaker{Name: "model"}, PermissionMode: domain.PermAuto})},
		{"nobody known", "held-default", turn(SendRequest{PermissionMode: domain.PermAuto})},
		{"the next step of a goal", "held-plan", turn(SendRequest{by: speaker{Name: itself}, settles: true, PermissionMode: domain.PermPlan})},
	} {
		tid := c.say()
		if v := s.ends(tid, domain.SessionCompleted, domain.SessionFailed); v.Session.Status != domain.SessionCompleted {
			t.Errorf("%s: ended as %s:\n%s", c.who, v.Session.Status, v.said())
		}
		want = append(want, c.start)
		if got := s.read("starts"); !slices.Equal(got, want) {
			t.Errorf("%s: started as %v, want %v", c.who, got, want)
			want = got
		}
	}
	w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "看看", "harness": "cc", "node": "mac", "cwd": ".", "permission_mode": "bypass", "confirmed": true}, viaLocal)
	if w.Code < 400 || !strings.Contains(w.Body.String(), "限定了目录，不能用「完全放开」") {
		t.Errorf("full access: %d %s", w.Code, w.Body)
	}
	s.wantStarts(want...)
}

// What Claude changes there is checked and committed like anybody's, in the checkout
// itself and by way of a copy.
func TestWhatUnrestrictedClaudeChangesIsCheckedAndCommitted(t *testing.T) {
	for name, apart := range map[string]bool{"in the checkout": false, "in a copy": true} {
		t.Run(name, func(t *testing.T) {
			s := newHostedSite(t)
			s.leave()
			file := filepath.Join(s.dir, "node", "workspace-grant.json")
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			noted := strings.Replace(builder, `echo turn >>`, `echo "$*" >>"$dir/args"; pwd >"$dir/at"; echo turn >>`, 1)
			if err := errors.Join(os.WriteFile(file, []byte(strings.Replace(string(raw), "{", `{"claude_unrestricted":true,`, 1)), 0o600),
				testprog.WriteFile(filepath.Join(s.dir, "claude"), []byte(noted), 0o700)); err != nil {
				t.Fatal(err)
			}
			s.arrive()
			h := s.hub.Load()
			body := map[string]any{"prompt": "修复计算结果", "harness": "cc", "node": "mac", "cwd": s.repo, "write_intent": apart}
			w := webCall(t, h, "POST", "/api/v1/chat/send", body, viaLocal)
			var res SendResult
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			s.ends(res.ThreadID, domain.SessionCompleted)
			args, _ := os.ReadFile(filepath.Join(s.dir, "args"))
			if strings.Contains(string(args), "--restricted") || !strings.Contains(string(args), "--permission-mode auto") {
				t.Fatalf("started with %s", args)
			}
			if at := strings.Join(s.read("at"), " "); (at == s.repo) == apart {
				t.Fatalf("works in %s", at)
			}
			if apart {
				if s.git("status", "--porcelain") != "" {
					t.Fatal("the copy is not apart")
				}
				if w := webCall(t, h, "POST", "/api/v1/sessions/"+string(res.SessionID)+"/worktree/merge", nil, nil); w.Code != 200 {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
				if left := s.git("status", "--porcelain"); left != "M calc.go" {
					t.Fatalf("put back: %q", left)
				}
				return
			}
			if got := s.goal(res.ThreadID, "the goal to be done", func(c store.MissionControl) bool { return c.Phase == "done" }); got.Asked {
				t.Fatalf("the owner is asked: %s", got.Detail)
			}
			if n, files := s.git("rev-list", "--count", "HEAD"), s.git("show", "--name-only", "--format=", "HEAD"); n != "2" || files != "calc.go" {
				t.Fatalf("%s commits, the last with %s", n, files)
			}
		})
	}

}
