package hub

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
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

// The device goes away while Claude only looks at something, and is back. It has to
// start again to hear of the owner's word, so that may be new. The turn goes on as it
// began, or else its conversation would not be found.
func TestClaudeGoesOnOnceItsDeviceIsBack(t *testing.T) {
	for name, c := range map[string]struct {
		lets bool
		want []string
	}{
		"free":           {true, []string{"free-plan", "free-plan-again"}},
		"held, then not": {false, []string{"held-plan", "held-plan-again"}},
	} {
		t.Run(name, func(t *testing.T) { goesOnAfter(t, c.lets, c.want...) })
	}
}

func goesOnAfter(t *testing.T, lets bool, want ...string) {
	t.Helper()
	s := newLimitedSite(t)
	s.lets(lets)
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
	s.lets(true)
	if v := s.ends(res.ThreadID, domain.SessionCompleted, domain.SessionFailed, domain.SessionInterrupted); v.Session.Status != domain.SessionCompleted || v.Session.ID != res.SessionID {
		t.Fatalf("ended as %s:\n%s", v.Session.Status, v.said())
	}
	s.wantStarts(want...)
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
		{"Alex, for a schedule of his", "free-auto", turn(SendRequest{by: speaker{Name: itself, Proved: true}, PermissionMode: domain.PermAuto})},
		{"a model that carries out what he said", "free-auto", turn(SendRequest{by: speaker{Name: "model", Helps: true, Proved: true}, PermissionMode: domain.PermAuto})},
		{"a model that carries out what may not be his", "held-default", turn(SendRequest{by: speaker{Name: "model", Helps: true}, PermissionMode: domain.PermAuto})},
		{"any other model", "held-default", turn(SendRequest{by: speaker{Name: "model", Proved: true}, PermissionMode: domain.PermAuto})},
		{"nobody known", "held-default", turn(SendRequest{PermissionMode: domain.PermAuto})},
		{"the next step of a goal", "held-plan", turn(SendRequest{by: speaker{Name: itself, Proved: true}, settles: true, PermissionMode: domain.PermPlan})},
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

// viaCommand is what the alex command sends with a request in the owner's name. A model
// can run it.
func viaCommand(r *http.Request) {
	r.Header.Del("Sec-Fetch-Site")
	r.Header.Set(fromTheCommandLine, "1")
}

// decides has the stand-in answer as a goal wants it: whoever only looks says what is
// to be done, and whoever does it says that it is.
func (s *limitedSite) decides() {
	s.Helper()
	program := strings.Replace(claudeAtHome, `echo '{"type":"result","is_error":false,"result":"记下了"}'`, `case $mode in
plan) echo '{"type":"result","is_error":false,"result":"{\"action\":\"work\",\"task\":\"改标题\",\"check\":\"标题变了\"}"}' ;;
*) echo '{"type":"result","is_error":false,"result":"{\"action\":\"passed\",\"summary\":\"改好了\",\"evidence\":\"cat title\"}"}' ;;
esac`, 1)
	if err := testprog.WriteFile(filepath.Join(s.dir, "claude"), []byte(strings.ReplaceAll(program, "DIR", s.dir)), 0o700); err != nil {
		s.Fatal(err)
	}
}

// A goal goes on in the owner's name, whoever pushes it. That is not enough for Claude
// to work as it likes: the push has to come from his page. What only settles the next
// step is held in any case.
func TestAGoalFreesClaudeOnlyWhenPushedOnThePage(t *testing.T) {
	for _, c := range []struct {
		name string
		via  func(*http.Request)
		work string
	}{
		{"the page", viaLocal, "free-auto"},
		{"the page from outside", viaDomain, "free-auto"},
		{"the alex command", viaCommand, "held-default"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newLimitedSite(t)
			s.lets(true)
			s.decides()
			h := s.hub.Load()
			starts := func(want ...string) {
				t.Helper()
				waitForCondition(t, 20*time.Second, func() bool { return len(s.read("starts")) >= len(want) }, "Claude to begin")
				s.wantStarts(want...)
			}
			if code, body := tellGoal(t, h, newGoal(t, h, "日志都理好", c.via), map[string]any{"instruction": "跑一遍检查", "harness": "cc", "node": "mac", "cwd": "."}, c.via); code != 200 {
				t.Fatalf("%d %s", code, body)
			}
			starts(c.work)
			body := AdvanceRequest{Revision: 1, RequestID: "r1", Node: "mac", Harness: domain.HarnessCC, CWD: s.grant.Work, Steps: 2}
			if w := webCall(t, h, "POST", "/api/v1/missions/"+string(newGoal(t, h, "标题改好", c.via))+"/advance", body, c.via); w.Code != http.StatusAccepted {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			starts(c.work, "held-plan", c.work, "held-plan", c.work, "held-plan") // two steps, each settled before, and a last look
		})
	}
}

// What a turn puts off, hands on or plans is done by other turns, and they are held
// where that one was. Nothing gets free by way of a wait or a schedule.
func TestWhatATurnLeadsToIsHeldLikeIt(t *testing.T) {
	const then = "把旧的都删了"
	post := func(w *tierDesk, mid domain.MissionID, action string, body any, via func(*http.Request)) {
		w.Helper()
		if got := webCall(w.T, w.h, "POST", "/api/v1/missions/"+string(mid)+"/"+action, body, via); got.Code != 200 {
			w.Fatalf("%s: %d %s", action, got.Code, got.Body)
		}
	}
	type way struct {
		name string
		run  func(w *tierDesk, id domain.ThreadID, mid domain.MissionID, via func(*http.Request)) protocol.DispatchCommandParams
	}
	// pushed has the goal go on, and a turn begin in its conversation.
	pushed := func(w *tierDesk, id domain.ThreadID, mid domain.MissionID, via func(*http.Request)) protocol.DispatchCommandParams {
		w.Helper()
		post(w, mid, "instruct", MissionInstructRequest{ThreadID: id, Instruction: "接着理"}, via)
		return w.begun()
	}
	for _, way := range []way{
		{"the step itself", pushed},
		{"the model waits", func(w *tierDesk, id domain.ThreadID, mid domain.MissionID, via func(*http.Request)) protocol.DispatchCommandParams {
			w.putOff(pushed(w, id, mid, via), then)
			return w.wakes()
		}},
		{"the model makes a schedule", func(w *tierDesk, id domain.ThreadID, mid domain.MissionID, via func(*http.Request)) protocol.DispatchCommandParams {
			cmd := pushed(w, id, mid, via)
			made := asks(w.T, w.h, cmd, map[string]any{"action": "schedule", "what": "do", "then": then, "cron": "0 3 * * *"})
			w.mac.done(cmd)
			settled(w.T, w.h, id)
			comesDue(w.T, w.h, domain.TriggerID(made["schedule_id"].(string)))
			return w.next()
		}},
		{"the model takes over what is open", func(w *tierDesk, id domain.ThreadID, mid domain.MissionID, via func(*http.Request)) protocol.DispatchCommandParams {
			open, _ := w.conversation(domain.PermAuto)
			tell(w.T, w.h, open, then, nil)
			w.mac.event(w.begun().SessionID, protocol.EventSessionError, ending(w.mac.dispatched(w.seen), map[string]any{"error_class": domain.ErrProtocol, "message": "exit 1"}))
			cmd := pushed(w, id, mid, via)
			asks(w.T, w.h, cmd, map[string]any{"action": "take_over"})
			w.mac.done(cmd)
			settled(w.T, w.h, id)
			carryOn(w.Context(), w.h)
			return w.next()
		}},
		{"a wait on the page of the goal", func(w *tierDesk, id domain.ThreadID, mid domain.MissionID, via func(*http.Request)) protocol.DispatchCommandParams {
			post(w, mid, "wait", map[string]any{"kind": "time", "at": w.h.now().Add(time.Minute), "thread_id": id, "instruction": then}, via)
			return w.wakes()
		}},
		{"an answer on the page of the goal", func(w *tierDesk, id domain.ThreadID, mid domain.MissionID, via func(*http.Request)) protocol.DispatchCommandParams {
			w.mac.done(w.asksOwner(id))
			w.overdue(id)
			_, c := w.control(id)
			post(w, mid, "answer", ownerAnswer{Generation: c.Generation, Instruction: then}, via)
			return w.next()
		}},
	} {
		for who, via := range map[string]func(*http.Request){"by the owner": viaLocal, "by a command": viaCommand} {
			t.Run(way.name+", "+who, func(t *testing.T) {
				t.Parallel()
				w := newTierDesk(t)
				id, _ := w.conversation(domain.PermAuto)
				mid := w.goalIn(id, w.runs(id))
				settled(t, w.h, id)
				if cmd := way.run(w, id, mid, via); (cmd.By == "") != (who == "by a command") {
					t.Fatalf("the device hears that it is a turn of %q: %s", cmd.By, cmd.UserPrompt)
				}
			})
		}
	}
}

// The repair after a failed check is held if any of the turns was that it goes back to.
func TestARepairIsHeldLikeTheWorkBeforeIt(t *testing.T) {
	for _, c := range []struct {
		name string
		via  []func(*http.Request) // who has the goal go on after its first turn
		free bool
	}{
		{"the owner's work", nil, true},
		{"the owner goes on with it", []func(*http.Request){viaLocal}, true},
		{"a command goes on with it", []func(*http.Request){viaCommand}, false},
		{"and then the owner again", []func(*http.Request){viaCommand, viaLocal}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			tid, mid, turn := s.goal("登录页你盯到上线", "登录页上线")
			for n, via := range c.via {
				s.edit("login.go", strconv.Itoa(n+2))
				s.ends(turn, "failed")
				if code, body := tellGoal(t, s.h, mid, map[string]any{"instruction": "接着做", "thread_id": tid}, via); code != 200 {
					t.Fatalf("%d %s", code, body)
				}
				s.settle()
				if turn = s.running(); turn == nil {
					t.Fatal("nobody goes on with it")
				}
			}
			s.edit("login.go", "fixed")
			s.ends(turn, "done")
			s.checks("failed")
			s.settle()
			s.wants(mid, "正在做", "repairing", "正在进行第 1 次返修")
			if by := s.running().cmd.By; (by != "") != c.free {
				t.Fatalf("the device hears that the repair is a turn of %q", by)
			}
		})
	}
}

// Whatever runs on this machine can send what his page sends. An executor that does so
// is known by whose child it is, as it is when it wants a schedule. Where nothing hangs
// on it nobody asks, and all is as it was.
func TestAnExecutorThatPassesForThePageDoesNotFreeClaude(t *testing.T) {
	s := newLimitedSite(t)
	s.lets(true)
	h := s.hub.Load()
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const said = `{"prompt":"看看","harness":"cc","node":"mac","cwd":"."}`
	byExecutor := func(path, body string) (code string, res SendResult) {
		t.Helper()
		cmd := exec.Command(self)
		cmd.Args, cmd.Env = []string{"alex", "node", "up"}, append(os.Environ(), "ALEX_TEST_CALLS="+srv.URL, "ALEX_TEST_ORIGIN="+srv.URL, "ALEX_TEST_PROGRAM="+self, "ALEX_TEST_PATH="+path, "ALEX_TEST_BODY="+body)
		out, err := cmd.CombinedOutput()
		code, rest, _ := strings.Cut(string(out), " ")
		if err != nil || json.Unmarshal([]byte(rest), &res) != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return code, res
	}
	saidBy := func(res SendResult) string {
		t.Helper()
		s.ends(res.ThreadID, domain.SessionCompleted)
		return must(h.store.SaidBy(t.Context(), messagesIn(t, h, res.ThreadID)[0].ID))
	}
	code, res := byExecutor("/api/v1/chat/send", said)
	if by := saidBy(res); code != "200" || by != "cli" {
		t.Fatalf("%s, said by %q", code, by)
	}
	s.wantStarts("held-default")
	mid := newGoal(t, h, "日志都理好", viaLocal)
	if code, _ = byExecutor("/api/v1/missions/"+string(mid)+"/instruct", `{"instruction":"跑一遍检查","harness":"cc","node":"mac","cwd":"."}`); code != "200" {
		t.Fatal(code)
	}
	waitForCondition(t, 20*time.Second, func() bool { return len(s.read("starts")) > 1 }, "Claude to begin")
	s.wantStarts("held-default", "held-default")

	s.lets(false)
	if _, res = byExecutor("/api/v1/chat/send", said); saidBy(res) != theOwner {
		t.Fatalf("said by %q where the switch is off", saidBy(res))
	}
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
