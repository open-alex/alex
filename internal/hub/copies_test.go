package hub

import (
	"context"
	"encoding/json"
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

func newCopyRig(t *testing.T) *copyRig {
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	const id = domain.NodeID("nod_studio")
	if err := h.store.UpsertNode(t.Context(), domain.Node{ID: id, Name: "local-workstation", AuthTokenHash: store.HashToken("t"), Status: domain.NodeOffline}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(h.nodes.ServeWS))
	t.Cleanup(srv.Close)
	hand := &copyAdapter{handAdapter: handAdapter{events: make(chan protocol.AdapterEvent, 16)}, began: make(chan protocol.AdapterStartRequest, 4)}
	d, err := node.NewDaemon(t.Context(), node.DaemonConfig{NodeID: string(id), NodeName: "local-workstation", NodeDir: t.TempDir(), BearerToken: "t",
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
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &copyRig{t: t, h: h, hand: hand, repo: repo}
	r.git("init -q; git config user.name t; git config user.email t@t; echo start > a.txt; git add .; git commit -qm start; echo half > draft.txt")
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
	case <-r.t.Context().Done():
		r.t.Fatal("it never began")
		return res, protocol.AdapterStartRequest{}
	}
}

func (r *copyRig) ends(res SendResult) {
	r.t.Helper()
	r.hand.events <- protocol.AdapterEvent{SessionID: res.SessionID, Kind: "message", Text: "好了"}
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
	r.calls(second, http.MethodPost, "merge", nil, http.StatusConflict, "还有另一条对话没做完")
	r.put(r.repo, "台账.md", "写好了\n")
	r.ends(first)

	r.calls(second, http.MethodPost, "merge", nil, http.StatusOK, "放回去了 1 个文件")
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
	if w := webCall(t, r.h, http.MethodPost, undo, map[string]any{"turn": plan.Turn}, nil); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	r.wantLine(again, "上面这次改动撤销了：周报.md 已经改回那之前的样子")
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
}

func TestTheDirectoryNobodyChoseIsNamed(t *testing.T) {
	r := newCopyRig(t)
	res, req := r.say("帮我看看", map[string]any{"cwd": ""})
	r.hand.events <- protocol.AdapterEvent{SessionID: res.SessionID, Kind: "started", CLISessionID: "native"}
	r.ends(res)
	w := webCall(t, r.h, http.MethodGet, "/api/v1/threads/"+string(res.ThreadID), nil, nil)
	var detail struct {
		StartedIn string `json:"started_in"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil || !filepath.IsAbs(detail.StartedIn) || detail.StartedIn != req.CWD || !strings.Contains(req.LedgerBlock, "完整路径") {
		t.Fatalf("began in %q, told %q: %s", req.CWD, detail.StartedIn, req.LedgerBlock)
	}
}
