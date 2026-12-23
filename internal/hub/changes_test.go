package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
)

func TestChangesOnAnotherDevice(t *testing.T) {
	h := newTestHub(t)
	const id = domain.NodeID("studio")
	url, token := addDevice(t, h, id)
	if _, err := h.store.CreateSession(t.Context(), domain.Session{ID: "ses_far", ThreadID: "thr_far", NodeID: id, Harness: domain.HarnessFake, CWD: "/work/app"}); err != nil {
		t.Fatal(err)
	}
	look := func(code int, want ...string) {
		t.Helper()
		w := webCall(t, h, http.MethodGet, "/api/v1/sessions/ses_far/worktree/diff", nil, nil)
		if w.Code != code {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		for _, s := range want {
			if !strings.Contains(w.Body.String(), s) {
				t.Fatalf("%q is missing in %s", s, w.Body)
			}
		}
	}
	// device answers every question about changes with the given reply.
	device := func(program, reply string) {
		c, _ := signIn(t, url, string(id), token, `{"protocol_version":1,`+program+`"node_name":"Studio"}`)
		go func() {
			for {
				_, data, err := c.Read(t.Context())
				if err != nil {
					return
				}
				var msg protocol.WireMessage
				if json.Unmarshal(data, &msg) == nil && msg.Method == protocol.MethodTurnChanges && string(msg.Params) == `{"session_id":"ses_far"}` {
					_ = c.Write(t.Context(), websocket.MessageText, []byte(`{"id":"`+msg.ID+`",`+reply+`}`))
				}
			}
		}()
	}

	look(http.StatusConflict, "设备 Studio 不在线，等它连上再看")
	device(`"version":"3.0.1",`, `"result":{"worktree_path":"/work/app","branch":"main","clipped":true,"files":[{"path":"账单.md","added":1,"removed":2,"status":"modified"}],"diff":"+口径二\n"}`)
	look(http.StatusOK, `"path":"账单.md"`, `口径二`, `"branch":"main"`, `"clipped":true`, `"isolated":false`)
	device(`"version":"3.0.1",`, `"error":{"code":-32003,"message":"超出该设备允许的目录范围","ours":true}`)
	look(http.StatusConflict, "超出该设备允许的目录范围")
	device(`"version":"3.0.1",`, `"error":{"code":-32601,"message":"这台设备的版本不支持"}`)
	look(http.StatusConflict, "这台设备的程序旧，升级后可看")
	device("", "")
	look(http.StatusConflict, "这台设备的程序旧，升级后可看")
}

// "Undone" is only said when the device says so, about the turn the owner saw.
func TestUndoOnAnotherDevice(t *testing.T) {
	h := newTestHub(t)
	const id = domain.NodeID("studio")
	url, token := addDevice(t, h, id)
	if _, err := h.store.CreateSession(t.Context(), domain.Session{ID: "ses_far", ThreadID: "thr_far", NodeID: id, Harness: domain.HarnessFake, CWD: "/work/app"}); err != nil {
		t.Fatal(err)
	}
	const plan, done = `{"turn":"a1","back":["账单.md"],"removed":["new.txt"],"committed":true}`, `{"turn":"a1","back":["账单.md"],"removed":["new.txt"],"done":true}`
	for _, c := range []struct {
		program, reply, turn string
		code                 int
		want                 string
	}{
		{"", "", "", http.StatusConflict, "设备 Studio 不在线，等它连上再撤销"},
		{`"version":"3.0.1",`, `"result":` + plan, "", http.StatusOK, plan},
		{`"version":"3.0.1",`, `"result":` + done, "a1", http.StatusOK, done},
		{`"version":"3.0.1",`, `"result":{}`, "", http.StatusConflict, "设备没有说改回来了，请先核对"},
		{`"version":"3.0.1",`, `"result":` + plan, "a1", http.StatusConflict, "设备没有说改回来了，请先核对"},
		{`"version":"3.0.1",`, `"error":{"code":-32003,"message":"账单.md 在这一轮之后又改过","ours":true}`, "", http.StatusConflict, "账单.md 在这一轮之后又改过"},
		{`"version":"3.0.1",`, `"error":{"code":-32003,"message":"exit status 128"}`, "", http.StatusConflict, "设备没能算出要改回哪些文件（exit status 128），可以再试一次"},
		{`"version":"3.0.1",`, `"error":{"code":-32003,"message":"exit status 128"}`, "a1", http.StatusConflict, "没能确认改回来了（exit status 128），请先看看文件"},
		{`"version":"3.0.1",`, `"error":{"code":-32601,"message":"这台设备的版本不支持"}`, "", http.StatusConflict, "这台设备的程序旧，升级后可撤销"},
	} {
		if c.reply != "" {
			conn, _ := signIn(t, url, string(id), token, `{"protocol_version":1,`+c.program+`"node_name":"Studio"}`)
			go func() {
				for {
					_, data, err := conn.Read(t.Context())
					if err != nil {
						return
					}
					var msg protocol.WireMessage
					var q protocol.TurnUndoRequest
					if json.Unmarshal(data, &msg) == nil && msg.Method == protocol.MethodTurnUndo && json.Unmarshal(msg.Params, &q) == nil && q.SessionID == "ses_far" && q.Turn == c.turn {
						_ = conn.Write(t.Context(), websocket.MessageText, []byte(`{"id":"`+msg.ID+`",`+c.reply+`}`))
					}
				}
			}()
		}
		method, body := http.MethodGet, any(nil)
		if c.turn != "" {
			method, body = http.MethodPost, map[string]string{"turn": c.turn}
		}
		w := webCall(t, h, method, "/api/v1/sessions/ses_far/undo", body, nil)
		if w.Code != c.code || strings.TrimSpace(w.Body.String()) != c.want {
			t.Fatalf("%s: %d %s", c.reply, w.Code, w.Body)
		}
	}
	// Nothing is undone that nobody has looked at.
	if w := webCall(t, h, http.MethodPost, "/api/v1/sessions/ses_far/undo", nil, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// While a turn writes there, its directory is neither merged nor removed, not
// even by force.
func TestTheDirectoryOfARunningTurnStays(t *testing.T) {
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	turn := mac.dispatched(1)
	here, err := h.store.GetNodeByName(t.Context(), "mac")
	if err != nil {
		t.Fatal(err)
	}
	here.Labels = map[string]string{"local": "true"}
	if err := h.store.UpsertNode(t.Context(), here); err != nil {
		t.Fatal(err)
	}

	repo := t.TempDir()
	git := func(dir string, args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	put := func(dir, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git(repo, "init", "-q")
	put(repo, ".gitignore", "report\n")
	git(repo, "add", ".")
	git(repo, "commit", "-qm", "start")
	own := filepath.Join(h.cfg.HomeDir, "nodes", "local", "worktrees", string(turn.SessionID))
	if err := node.CreateWorktree(t.Context(), repo, own); err != nil {
		t.Fatal(err)
	}
	j, err := node.OpenJournal(t.Context(), filepath.Join(h.cfg.HomeDir, "nodes", "local", "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	err = j.RecordWorktree(t.Context(), own, repo, string(turn.SessionID))
	if err := errors.Join(err, j.Close()); err != nil {
		t.Fatal(err)
	}
	put(own, "手册.md", "写了一半\n")
	put(own, "report", "only here\n")

	call := func(what string, body map[string]any, code int, want string) {
		t.Helper()
		w := webCall(t, h, http.MethodPost, "/api/v1/sessions/"+string(turn.SessionID)+"/worktree/"+what, body, nil)
		if w.Code != code || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s: %d %s", what, w.Code, w.Body)
		}
	}
	call("merge", nil, http.StatusConflict, "这条对话还在做，先停下它再合并")
	call("clean", map[string]any{"force": true}, http.StatusConflict, "这条对话还在做，先停下它再清理")
	mac.done(turn)
	for !h.AtRest(t.Context(), res.ThreadID) {
		if t.Context().Err() != nil {
			t.Fatal("the turn never ended")
		}
	}

	// What goes with it is on the page, and the answer names it.
	call("merge", nil, http.StatusConflict, "report")
	call("clean", map[string]any{"force": true}, http.StatusConflict, "report")
	w := webCall(t, h, http.MethodGet, "/api/v1/sessions/"+string(turn.SessionID)+"/worktree/diff", nil, nil)
	var shown struct {
		Ignored []string `json:"ignored"`
		Key     string   `json:"ignored_key"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &shown); err != nil || !slices.Equal(shown.Ignored, []string{"report"}) {
		t.Fatalf("%s %v", w.Body, err)
	}
	call("merge", map[string]any{"agreed": shown.Key}, http.StatusOK, `"cleaned":true`)
	if b, err := os.ReadFile(filepath.Join(repo, "手册.md")); err != nil || string(b) != "写了一半\n" {
		t.Fatalf("%q %v", b, err)
	}
}
