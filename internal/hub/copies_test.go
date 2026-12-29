package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

type copyAdapter struct {
	handAdapter
	began chan protocol.AdapterStartRequest
}

func (a *copyAdapter) StartOrResume(_ context.Context, req protocol.AdapterStartRequest) error {
	a.began <- req
	return nil
}

// A copyRig is a Hub and a device program that share nothing but a connection:
// the Hub does not know that its disk is the same, let alone where to look.
type copyRig struct {
	t    *testing.T
	h    *Hub
	hand *copyAdapter
	repo string
}

func newCopyRig(t *testing.T) *copyRig { return newCopyRigWith(t, "") }

// newCopyRigWith has the device check the directory as well, by the named check.
func newCopyRigWith(t *testing.T, check string) *copyRig {
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, scratch, nodeDir := filepath.Join(top, "repo"), filepath.Join(top, "scratch"), t.TempDir()
	if err := errors.Join(os.Mkdir(repo, 0o700), os.Mkdir(scratch, 0o700)); err != nil {
		t.Fatal(err)
	}
	if check == "go-test" {
		fixtureGoCache(t, scratch)
	}
	if check != "" {
		inSettings(t, h, "auto")
		grant, _ := json.Marshal(protocol.WorkspaceGrant{Work: repo, Scratch: scratch, Checkout: repo, Verification: check, TargetBranch: "main"})
		if err := os.WriteFile(filepath.Join(nodeDir, "workspace-grant.json"), grant, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const id = domain.NodeID("nod_studio")
	if err := h.store.UpsertNode(t.Context(), domain.Node{ID: id, Name: "local-workstation", AuthTokenHash: store.HashToken("t"), Status: domain.NodeOffline}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(h.nodes.ServeWS))
	t.Cleanup(srv.Close)
	hand := &copyAdapter{handAdapter: handAdapter{events: make(chan protocol.AdapterEvent, 16)}, began: make(chan protocol.AdapterStartRequest, 4)}
	d, err := node.NewDaemon(t.Context(), node.DaemonConfig{NodeID: string(id), NodeName: "local-workstation", NodeDir: nodeDir, BearerToken: "t",
		HubWSURL: "ws" + strings.TrimPrefix(srv.URL, "http"), Harnesses: []domain.NodeHarness{{Harness: domain.HarnessFake, Status: "ready"}},
		Adapters: map[domain.HarnessKind]protocol.HarnessAdapter{domain.HarnessFake: hand}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close(context.WithoutCancel(t.Context())) })
	go func() { _ = d.Run(t.Context()) }()
	if err := d.WaitConnected(t.Context()); err != nil {
		t.Fatal(err)
	}
	r := &copyRig{t: t, h: h, hand: hand, repo: repo}
	r.git("init -q -b main; git config user.name t; git config user.email t@t; echo start > a.txt; git add .; git commit -qm start; echo half > draft.txt")
	return r
}

func (r *copyRig) git(script string) string {
	r.t.Helper()
	out, err := exec.CommandContext(r.t.Context(), "sh", "-c", "cd '"+r.repo+"'; git "+script).CombinedOutput()
	if err != nil {
		r.t.Fatalf("%s: %v %s", script, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *copyRig) say(prompt string, more map[string]any) (SendResult, protocol.AdapterStartRequest) {
	r.t.Helper()
	body := map[string]any{"prompt": prompt, "harness": "fake", "cwd": r.repo}
	for k, v := range more {
		body[k] = v
	}
	w := webCall(r.t, r.h, http.MethodPost, "/api/v1/chat/send", body, nil)
	var res SendResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || w.Code >= 300 {
		r.t.Fatalf("%d %s", w.Code, w.Body)
	}
	select {
	case req := <-r.hand.began:
		if req.SessionID != res.SessionID {
			r.t.Fatalf("another one began: %s", req.SessionID)
		}
		return res, req
	case <-time.After(time.Minute):
		list, err := r.h.store.Followups(r.t.Context(), res.ThreadID)
		turns, busy, e := underWay(r.t.Context(), r.h, res.ThreadID)
		r.t.Fatalf("it never began: %s\nkept: %+v %v\nunder way: %+v %v %v\n%+v", w.Body, list, err, turns, busy, e, messagesIn(r.t, r.h, res.ThreadID))
		return res, protocol.AdapterStartRequest{}
	}
}

func (r *copyRig) ends(res SendResult) {
	r.t.Helper()
	r.answers(res, "好了")
}

// answers ends a turn with these words.
func (r *copyRig) answers(res SendResult, text string) {
	r.t.Helper()
	r.hand.events <- protocol.AdapterEvent{SessionID: res.SessionID, Kind: "message", Text: text}
	r.hand.events <- protocol.AdapterEvent{SessionID: res.SessionID, Kind: "completed"}
	waitForCondition(r.t, 30*time.Second, func() bool { return r.h.AtRest(r.t.Context(), res.ThreadID) }, "the turn to end")
}

func (r *copyRig) calls(res SendResult, method, what string, body map[string]any, code int, want string) []byte {
	r.t.Helper()
	w := webCall(r.t, r.h, method, "/api/v1/sessions/"+string(res.SessionID)+"/worktree/"+what, body, nil)
	if w.Code != code || !strings.Contains(w.Body.String(), want) {
		r.t.Fatalf("%s: %d %s, want %q", what, w.Code, w.Body, want)
	}
	return w.Body.Bytes()
}

// wantLine looks for what the conversation says last about its files.
func (r *copyRig) wantLine(res SendResult, want string) {
	r.t.Helper()
	list, err := r.h.store.ListMessages(r.t.Context(), res.ThreadID, 100)
	if err != nil || len(list) == 0 {
		r.t.Fatal(err)
	}
	if last := list[len(list)-1]; last.SenderType != "system" || !strings.Contains(last.Content, want) {
		r.t.Fatalf("ends with %s %q, want %q", last.SenderType, last.Content, want)
	}
}

func (r *copyRig) put(dir, name, text string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *copyRig) path(res SendResult) string {
	r.t.Helper()
	sess, err := r.h.store.GetSession(r.t.Context(), res.SessionID)
	if err != nil {
		r.t.Fatal(err)
	}
	return sess.WorktreePath
}

// An undo has stopped half way there. The conversation that comes next says so, and works.
func TestWhatTheDeviceFindsHalfDoneIsInTheConversation(t *testing.T) {
	r := newCopyRig(t)
	aside := filepath.Join(r.repo, ".git", "alex", "undone", "1")
	if err := errors.Join(os.MkdirAll(aside, 0o700), os.Symlink(r.repo, aside+".under-way")); err != nil {
		t.Fatal(err)
	}
	r.put(aside, "draft.txt", "as it was\n")
	res, req := r.say("整理台账", nil)
	if req.CWD != r.repo {
		t.Fatalf("works in %s", req.CWD)
	}
	r.wantLine(res, "它们原来的内容在 "+aside+" 里")
	r.ends(res)
	list, err := r.h.store.ListMessages(t.Context(), res.ThreadID, 100)
	if err != nil || len(list) != 3 || list[2].SenderType == "system" {
		t.Fatalf("%+v %v", list, err)
	}
}

// One conversation waits for an approval, another one in the same directory gets
// a copy of it. The owner can see that, and get the work out of there.
func TestCopyIsReachedThroughItsDevice(t *testing.T) {
	r := newCopyRig(t)
	first, req := r.say("整理台账", nil)
	if req.CWD != r.repo {
		t.Fatalf("works in %s", req.CWD)
	}
	second, req := r.say("写周报", nil)
	if second.WorktreeMode != "auto" || req.CWD == r.repo || !strings.Contains(req.LedgerBlock, "你在一份副本里") || !strings.Contains(req.LedgerBlock, r.repo) {
		t.Fatalf("not told: %+v %s", second, req.LedgerBlock)
	}
	if b, err := os.ReadFile(filepath.Join(req.CWD, "draft.txt")); err != nil || string(b) != "half\n" {
		t.Fatalf("does not begin as the directory is: %q %v", b, err)
	}
	r.put(req.CWD, "周报.md", "写好了\n")
	r.calls(second, http.MethodPost, "merge", nil, http.StatusConflict, "这条对话还在做")
	r.ends(second)

	var diff worktreeDiffResp
	if err := json.Unmarshal(r.calls(second, http.MethodGet, "diff", nil, http.StatusOK, `"isolated":true`), &diff); err != nil {
		t.Fatal(err)
	}
	if len(diff.Files) != 1 || diff.Files[0].Path != "周报.md" || diff.RepoRoot != r.repo || !diff.Whole || r.path(second) == "" {
		t.Fatalf("shows %+v", diff)
	}
	for range 2 { // he presses it twice
		r.calls(second, http.MethodPost, "merge", nil, http.StatusOK, "等它做完就自动放回去")
	}
	putBackWaiting(t.Context(), r.h)
	if n := r.lines(second, "等它做完就自动放回去"); n != 1 || r.holds(r.repo, "周报.md") || !copiesOf(t.Context(), r.h, second.ThreadID)[0].Waits {
		t.Fatalf("says so %d times", n)
	}
	r.put(r.repo, "台账.md", "写好了\n")
	r.ends(first)
	putBackWaiting(t.Context(), r.h)
	if status := r.git("-c core.quotepath=off status --porcelain -uall"); status != "?? draft.txt\n?? 台账.md\n?? 周报.md" || r.path(second) != "" {
		t.Fatalf("left %q, still thinks it is in %q", status, r.path(second))
	}
	if _, err := os.Stat(req.CWD); err == nil {
		t.Fatal("the copy is still there")
	}
	r.wantLine(second, "放回去了 1 个文件") // the answer above it says the opposite
	// The first one has only its own to undo, and the second goes on where its work is now.
	w := webCall(t, r.h, http.MethodGet, "/api/v1/sessions/"+string(first.SessionID)+"/undo", nil, nil)
	var plan protocol.TurnUndone
	if err := json.Unmarshal(w.Body.Bytes(), &plan); err != nil || !slices.Equal(plan.Removed, []string{"台账.md"}) || len(plan.Back) > 0 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	again, req := r.say("再加一句", map[string]any{"thread_id": string(second.ThreadID)})
	if req.CWD != r.repo || !strings.Contains(req.LedgerBlock, "已经放回用户的目录") {
		t.Fatalf("goes on in %s: %s", req.CWD, req.LedgerBlock)
	}
	r.put(r.repo, "周报.md", "写好了，再加一句\n")
	r.ends(again)

	plan = protocol.TurnUndone{}
	undo := "/api/v1/sessions/" + string(again.SessionID) + "/undo"
	if err := json.Unmarshal(webCall(t, r.h, http.MethodGet, undo, nil, nil).Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	events, stop := r.h.Bus().Subscribe()
	if w := webCall(t, r.h, http.MethodPost, undo, map[string]any{"turn": plan.Turn}, nil); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	r.wantLine(again, "上面这次改动撤销了：周报.md 已经改回那之前的样子")
	stop()
	told := false // a page that was loaded anew in between, or on another device
	for e := range events {
		told = told || e.Type == "thread.updated" && fmt.Sprint(e.Payload) == fmt.Sprint(map[string]any{"thread_id": again.ThreadID})
	}
	if !told {
		t.Error("no page is told of that line")
	}
}

func TestCopyIsMadeWhenAskedFor(t *testing.T) {
	r := newCopyRig(t)
	res, req := r.say("加个命令", map[string]any{"write_intent": true})
	if res.WorktreeMode != "auto" || req.CWD == r.repo {
		t.Fatalf("works in %s", req.CWD)
	}
	r.put(req.CWD, "new.txt", "x\n")
	r.ends(res)

	// Another executor takes it over, with all that is there. Nobody else is kept out meanwhile.
	next, over := r.say("接着做", map[string]any{"thread_id": string(res.ThreadID), "model": "another"})
	if next.SessionID == res.SessionID || over.CWD != req.CWD {
		t.Fatalf("%s works in %s", next.SessionID, over.CWD)
	}
	beside, plain := r.say("别的事", nil)
	if beside.WorktreeMode != "none" || plain.CWD != r.repo {
		t.Fatalf("a copy for nothing: %+v", beside)
	}
	r.ends(beside)
	r.ends(next)
	r.calls(next, http.MethodGet, "diff", nil, http.StatusOK, `"path":"new.txt"`)

	// It is not wanted after all, which takes a look at what goes with it.
	r.calls(next, http.MethodPost, "clean", nil, http.StatusConflict, "new.txt")
	var diff worktreeDiffResp
	if err := json.Unmarshal(r.calls(next, http.MethodGet, "diff", nil, http.StatusOK, `"isolated":true`), &diff); err != nil {
		t.Fatal(err)
	}
	r.calls(next, http.MethodPost, "clean", map[string]any{"force": true, "agreed": diff.LossesKey}, http.StatusOK, `"cleaned":true`)
	if r.path(next) != "" || r.git("status --porcelain") != "?? draft.txt" {
		t.Fatalf("still in %q", r.path(next))
	}
	r.wantLine(next, "副本丢掉了，里面没放回去的改动也一起没了")

	// In the middle of a conversation too, with a session that begins in the copy.
	res, _ = r.say("改名", nil)
	r.ends(res)
	moved, req := r.say("这个在副本里改", map[string]any{"thread_id": string(res.ThreadID), "write_intent": true})
	if moved.SessionID == res.SessionID || req.CWD == r.repo || !strings.Contains(moved.Notice, "你要这件事在副本里改") {
		t.Fatalf("%+v in %s", moved, req.CWD)
	}
	r.ends(moved)

	w := webCall(t, r.h, http.MethodPost, "/api/v1/chat/send", map[string]any{"prompt": "改点什么", "harness": "fake", "write_intent": true}, nil)
	if w.Code < 400 || !strings.Contains(w.Body.String(), "先选一个目录") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// Somebody has put it away with other means. The page must not go on about it.
func TestCopyThatWentAnotherWay(t *testing.T) {
	r := newCopyRig(t)
	res, req := r.say("加个命令", map[string]any{"write_intent": true})
	r.put(req.CWD, "new.txt", "x\n")
	r.ends(res)
	r.git("worktree remove --force '" + req.CWD + "'")
	r.calls(res, http.MethodGet, "diff", nil, http.StatusOK, `"isolated":false`)
	if r.path(res) != "" {
		t.Fatalf("still thinks it is in %s", r.path(res))
	}
	r.calls(res, http.MethodPost, "merge", nil, http.StatusConflict, "这条对话没有自己的副本了")

	// Once the missing checkout has been noticed, he can still ask the same
	// conversation to start afresh in a copy.
	next, fresh := r.say("另开副本接着做", map[string]any{"thread_id": res.ThreadID, "write_intent": true})
	if fresh.CWD == r.repo || fresh.CWD == req.CWD || !r.holds(fresh.CWD, "draft.txt") {
		t.Fatalf("no fresh copy: %s", fresh.CWD)
	}
	r.ends(next)
}

func TestTheDirectoryNobodyChoseIsNamed(t *testing.T) {
	r := newCopyRig(t)
	res, req := r.say("帮我看看", map[string]any{"cwd": ""})
	r.hand.events <- protocol.AdapterEvent{SessionID: res.SessionID, Kind: "started", CLISessionID: "native"}
	r.ends(res)
	w := webCall(t, r.h, http.MethodGet, "/api/v1/threads/"+string(res.ThreadID), nil, nil)
	var detail struct {
		WorkDir string `json:"work_dir"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil || !filepath.IsAbs(detail.WorkDir) || detail.WorkDir != req.CWD || !strings.Contains(req.LedgerBlock, "完整路径") {
		t.Fatalf("began in %q, told %q: %s", req.CWD, detail.WorkDir, req.LedgerBlock)
	}
}

// copies are those the page offers to put back.
func (r *copyRig) copies(res SendResult) (list []copyView) {
	r.t.Helper()
	var detail struct {
		Copies []copyView `json:"copies"`
	}
	w := webCall(r.t, r.h, http.MethodGet, "/api/v1/threads/"+string(res.ThreadID), nil, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		r.t.Fatal(err)
	}
	return detail.Copies
}

func (r *copyRig) holds(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

// Whatever comes in between, the conversation goes on in its copy, and the page has it.
func TestCopyStaysWithTheConversation(t *testing.T) {
	for name, between := range map[string]func(r *copyRig, first SendResult, own string){
		"a question that only looks": func(r *copyRig, first SendResult, own string) {
			res, req := r.say("你刚才改了什么，只看不改", map[string]any{"thread_id": string(first.ThreadID), "permission_mode": "plan"})
			if req.CWD != own || !strings.Contains(req.LedgerBlock, "你在一份副本里") {
				r.t.Fatalf("looks at %s: %s", req.CWD, req.LedgerBlock)
			}
			r.ends(res)
			r.calls(res, http.MethodGet, "diff", nil, http.StatusOK, `"path":"new.txt"`)
		},
		"nobody has looked at the page since": func(r *copyRig, first SendResult, own string) {
			res, _ := r.say("你刚才改了什么，只看不改", map[string]any{"thread_id": string(first.ThreadID), "permission_mode": "plan"})
			r.ends(res)
		},
		"another directory": func(r *copyRig, first SendResult, own string) {
			res, req := r.say("顺便看看那边", map[string]any{"thread_id": string(first.ThreadID), "cwd": r.t.TempDir()})
			if req.CWD == own {
				r.t.Fatal("does not go there")
			}
			r.ends(res)
			if list := r.copies(res); len(list) != 1 || list[0].WorktreePath != own || list[0].CWD != r.repo || list[0].NodeName != "local-workstation" || list[0].SessionID != first.SessionID {
				r.t.Fatalf("the page has %+v", list)
			}
			r.calls(SendResult{SessionID: r.copies(res)[0].SessionID}, http.MethodGet, "diff", nil, http.StatusOK, `"path":"new.txt"`)
		},
		"a turn that never came as far as the device": func(r *copyRig, first SendResult, own string) {
			sess, err := r.h.store.GetSession(r.t.Context(), first.SessionID)
			if err == nil {
				sess.ID, sess.Model, sess.Status, sess.CreatedAt = "ses_never", "another", domain.SessionFailed, time.Now()
				_, err = r.h.store.CreateSession(r.t.Context(), sess)
			}
			if err != nil {
				r.t.Fatal(err)
			}
			res := SendResult{SessionID: "ses_never"}
			var diff worktreeDiffResp
			if err := json.Unmarshal(r.calls(res, http.MethodGet, "diff", nil, http.StatusOK, `"path":"new.txt"`), &diff); err != nil || !diff.Isolated || diff.WorktreePath != own || diff.CanUndo {
				r.t.Fatalf("the session that never ran lost the original copy: %v", err)
			}
		},
		"and nobody has looked at that": func(r *copyRig, first SendResult, own string) {
			sess, err := r.h.store.GetSession(r.t.Context(), first.SessionID)
			if err == nil {
				sess.ID, sess.Model, sess.Status, sess.CreatedAt = "ses_never", "another", domain.SessionFailed, time.Now()
				_, err = r.h.store.CreateSession(r.t.Context(), sess)
			}
			if err != nil {
				r.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newCopyRig(t)
			first, req := r.say("加个命令", map[string]any{"write_intent": true})
			r.put(req.CWD, "new.txt", "x\n")
			r.ends(first)
			between(r, first, req.CWD)

			again, back := r.say("回来接着做", map[string]any{"thread_id": string(first.ThreadID), "cwd": r.repo, "permission_mode": "default"})
			if back.CWD != req.CWD || !strings.Contains(back.LedgerBlock, "你在一份副本里") {
				t.Fatalf("goes on in %s: %s", back.CWD, back.LedgerBlock)
			}
			r.put(back.CWD, "again.txt", "y\n")
			r.ends(again)
			if r.holds(r.repo, "again.txt") || len(r.copies(again)) != 1 {
				t.Fatalf("went to the owner's directory, or is out of sight: %+v", r.copies(again))
			}
			r.calls(again, http.MethodPost, "merge", nil, http.StatusOK, "放回去了 2 个文件")
			if !r.holds(r.repo, "new.txt") || !r.holds(r.repo, "again.txt") || len(r.copies(again)) != 0 {
				t.Fatalf("still to be put back: %+v", r.copies(again))
			}
		})
	}
}

// It may have one of each of two directories, and goes on in the one of that it is sent to.
func TestCopyOfEachOfTwoDirectories(t *testing.T) {
	r := newCopyRig(t)
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	(&copyRig{t: t, repo: repo}).git("init -q; git config user.name t; git config user.email t@t; echo start > b.txt; git add .; git commit -qm start")
	first, one := r.say("加个命令", map[string]any{"write_intent": true})
	r.put(one.CWD, "new.txt", "x\n")
	r.ends(first)
	res, two := r.say("那边也加", map[string]any{"thread_id": string(first.ThreadID), "cwd": repo, "write_intent": true})
	r.put(two.CWD, "there.txt", "y\n")
	r.ends(res)
	for _, c := range []struct{ repo, own, file string }{{r.repo, one.CWD, "again.txt"}, {repo, two.CWD, "too.txt"}} {
		again, req := r.say("接着做", map[string]any{"thread_id": string(first.ThreadID), "cwd": c.repo})
		if req.CWD != c.own || !strings.Contains(req.LedgerBlock, "你在一份副本里："+c.own) {
			t.Fatalf("goes on in %s, want %s: %s", req.CWD, c.own, req.LedgerBlock)
		}
		r.put(req.CWD, c.file, "z\n")
		r.ends(again)
	}
	list := r.copies(first)
	if one.CWD == two.CWD || len(list) != 2 || list[0].WorktreePath != two.CWD || list[1].WorktreePath != one.CWD {
		t.Fatalf("the page has %+v", list)
	}
	for _, c := range list {
		r.calls(SendResult{SessionID: c.SessionID}, http.MethodPost, "merge", nil, http.StatusOK, "放回去了 2 个文件")
	}
	if !r.holds(r.repo, "new.txt") || !r.holds(r.repo, "again.txt") || !r.holds(repo, "there.txt") || !r.holds(repo, "too.txt") || len(r.copies(first)) != 0 {
		t.Fatalf("not there, or still to be put back: %+v", r.copies(first))
	}
}

// One that was made before the conversation went elsewhere is put back from there.
func TestCopyIsPutBackFromElsewhere(t *testing.T) {
	r := newCopyRig(t)
	first, req := r.say("加个命令", map[string]any{"write_intent": true})
	r.put(req.CWD, "new.txt", "x\n")
	r.ends(first)
	res, _ := r.say("顺便看看那边", map[string]any{"thread_id": string(first.ThreadID), "cwd": t.TempDir()})
	r.ends(res)
	r.calls(SendResult{SessionID: r.copies(res)[0].SessionID}, http.MethodPost, "merge", nil, http.StatusOK, "放回去了 1 个文件")
	if !r.holds(r.repo, "new.txt") || len(r.copies(res)) != 0 {
		t.Fatalf("not there, or still to be put back: %+v", r.copies(res))
	}
	r.wantLine(res, "放回去了 1 个文件")
}

// Without Git there is nothing to make a copy of, and he has asked for one so that
// nothing happens to the directory itself.
func TestCopyOfWhatIsNoRepository(t *testing.T) {
	r := newCopyRig(t)
	threads := func() int {
		page, err := r.h.store.ListThreadPage(t.Context(), store.ThreadFilter{Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		return page.Total
	}
	res, _ := r.say("看看", map[string]any{"cwd": t.TempDir()})
	r.ends(res)
	before := threads()
	for _, thread := range []string{"", string(res.ThreadID)} {
		dir := t.TempDir()
		w := webCall(t, r.h, http.MethodPost, "/api/v1/chat/send", map[string]any{"prompt": "改点什么", "harness": "fake", "write_intent": true, "cwd": dir, "thread_id": thread}, nil)
		if w.Code < 400 || !strings.Contains(w.Body.String(), dir+" 不是 Git 仓库，没法另开一份副本，所以没有发出去") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	select {
	case req := <-r.hand.began:
		t.Fatalf("works in %s all the same", req.CWD)
	case <-time.After(200 * time.Millisecond):
	}
	if now := threads(); now != before {
		t.Fatalf("leaves %d conversations without a word in them", now-before)
	}
}

// He sees what goes before it does, the same goes, and what does not is named with
// what is in its way. What the executor has committed comes without its commits.
func TestCopyBringsWhatItAnnounces(t *testing.T) {
	r := newCopyRig(t)
	r.git("rm -q --cached a.txt; echo old > old.txt; echo one > b.txt; git add .; git commit -qm more; git mv b.txt c.txt; git mv c.txt b.txt; echo half > draft.txt")
	res, req := r.say("整理一下", map[string]any{"write_intent": true})
	sh := func(dir, script string) {
		if out, err := exec.CommandContext(t.Context(), "sh", "-c", "cd '"+dir+"' && "+script).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", script, err, out)
		}
	}
	sh(req.CWD, "rm old.txt && echo two > b.txt && echo x > new.txt && git add -A && git commit -qm 'the executor commits'")
	r.ends(res)
	sh(r.repo, "echo mine > b.txt")
	log := r.git("log --oneline")

	var diff worktreeDiffResp
	if err := json.Unmarshal(r.calls(res, http.MethodGet, "diff", nil, http.StatusOK, `"isolated":true`), &diff); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(diff.Less, []string{"old.txt"}) || !slices.Equal(diff.Clash, []string{"b.txt"}) || diff.Why["b.txt"] == "" || diff.Key == "" {
		t.Fatalf("announces %+v", diff)
	}
	r.calls(res, http.MethodPost, "merge", nil, http.StatusConflict, "会从你的目录里删掉 old.txt")
	r.calls(res, http.MethodPost, "merge", map[string]any{"agreed": "something else"}, http.StatusConflict, "请重新看过再确认")
	if !r.holds(r.repo, "old.txt") || r.holds(r.repo, "new.txt") {
		t.Fatal("something has gone already")
	}
	r.calls(res, http.MethodPost, "merge", map[string]any{"agreed": diff.Key}, http.StatusOK, `"left":["b.txt"]`)
	if b, err := os.ReadFile(filepath.Join(r.repo, "b.txt")); err != nil || string(b) != "mine\n" {
		t.Fatalf("his own is %q %v", b, err)
	}
	if r.holds(r.repo, "old.txt") || !r.holds(r.repo, "new.txt") || r.git("log --oneline") != log {
		t.Fatalf("not what was announced: %s", r.git("log --oneline"))
	}
	for _, want := range []string{"放回去了 2 个文件", "其中从你的目录里删掉 1 个：old.txt", "你的文件原来的样子留在设备上的 ", "b.txt 没有放回去：" + diff.Why["b.txt"], "没有放回去的还在副本里"} {
		r.wantLine(res, want)
	}
	if list := r.copies(res); len(list) != 1 {
		t.Fatalf("the rest of it is out of sight: %+v", list)
	}
	sh(r.repo, "echo two > b.txt") // he takes it over himself
	r.calls(res, http.MethodPost, "merge", nil, http.StatusOK, `"cleaned":true`)
	if r.wantLine(res, "1 个提交只带回了内容，没有带提交记录"); r.git("log --oneline") != log {
		t.Fatalf("with a commit of the executor's: %s", r.git("log --oneline"))
	}
}
