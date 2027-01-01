package hub

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func boardAt(t *testing.T, h *Hub, name string) string {
	t.Helper()
	dir := filepath.Join(h.cfg.HomeDir, publishingDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, name+".json")
}

func writeBoard(t *testing.T, h *Hub, name, repository string, items ...map[string]any) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"repository": repository, "items": items})
	if err == nil {
		err = os.WriteFile(boardAt(t, h, name), raw, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// Each project has a file of its own, and is known by its repository. What cannot be told
// for sure goes by the name of the file.
func TestEachReleaseSaysWhoseItIs(t *testing.T) {
	h := stagingHub(t)
	h.cfg.HomeDir = t.TempDir()
	save := func(name, id, remote string) string {
		t.Helper()
		pid, err := h.store.SaveProject(t.Context(), store.Project{Name: name, Repositories: []store.RepositoryLink{{ID: id, Name: name, Alias: name, Remote: remote, Primary: true, MetadataOnly: true}}})
		if err != nil {
			t.Fatal(err)
		}
		return pid
	}
	shop := save("小店", strings.Repeat("1", 24), "github.com/me/shop")
	save("甲", strings.Repeat("2", 24), "github.com/me/shared")
	save("乙", strings.Repeat("2", 24), "github.com/me/shared")
	one := map[string]any{"commit": strings.Repeat("a", 40), "title": "x", "state": "queued", "project": "made up", "project_ids": []string{"made up"}}
	writeBoard(t, h, "shop-tool", "github.com/Me/shop.git", one)
	writeBoard(t, h, "shared", "github.com/me/shared", one)
	writeBoard(t, h, "nobody", "", one)
	if err := os.WriteFile(boardAt(t, h, "broken"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out struct{ Items []publishingItem }
	if err := json.Unmarshal(webCall(t, h, "GET", "/api/v1/publishing", nil, nil).Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	got := map[string]publishingItem{}
	for _, it := range out.Items {
		got[it.Board] = it
	}
	if len(got) != 3 || got["shop-tool"].Project != "小店" || !slices.Equal(got["shop-tool"].ProjectIDs, []string{shop}) ||
		got["shared"].Project != "shared" || len(got["shared"].ProjectIDs) != 2 || got["nobody"].Project != "nobody" || len(got["nobody"].ProjectIDs) != 0 {
		t.Fatalf("%+v", out.Items)
	}
}

// A conversation that waits for a release goes on whichever way that went, and is told.
func TestAReleaseIsWaitedForUntilItsToolIsDone(t *testing.T) {
	commit := strings.Repeat("abc1234567", 4)
	for state, says := range map[string]string{releaseLive: "已上线，版本 v7", releaseFailed: "没过检查，没有上线。原因：用例红了", releaseHeld: "被扣住，没有上线。原因：用例红了"} {
		h, mac := newerDesk(t)
		h.cfg.HomeDir = t.TempDir()
		now := time.Now()
		h.SetClock(func() time.Time { return now })
		res := chat(t, h, "上线以后核对", map[string]string{"harness": "cc", "cwd": "/work/site"})
		cmd, ask := mac.dispatched(1), map[string]any{"action": "wait", "until": "release", "commit": commit[:9], "then": "核对线上版本"}
		if _, refused := calls(t, h, cmd, "alex_owner_request", ask); !strings.Contains(refused, "发布记录里没有这个提交") {
			t.Fatalf("nobody releases it: %q", refused)
		}
		item := map[string]any{"commit": commit, "title": "换图标", "state": "queued"}
		writeBoard(t, h, "site", "", item)
		asks(t, h, cmd, ask)
		mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
		look := func() (store.MissionControl, waitRequest, conditionStatus) {
			t.Helper()
			th, err := h.store.GetThread(t.Context(), res.ThreadID)
			if err != nil {
				t.Fatal(err)
			}
			c, err := h.store.Control(t.Context(), th.MissionID)
			if err != nil {
				t.Fatal(err)
			}
			q, err := waitSpec(t.Context(), h, c.WaitID)
			if err != nil {
				t.Fatal(err)
			}
			return c, q, h.checkCondition(t.Context(), th.MissionID, c, q)
		}
		if _, q, status := look(); q.Board != "site" || status.ready || status.ask {
			t.Fatalf("%+v %+v", q, status)
		}
		item["state"], item["version"] = state, "v7"
		if state != releaseLive {
			item["reason"] = "用例红了"
		}
		writeBoard(t, h, "site", "", item)
		if _, _, status := look(); !status.ready || !strings.Contains(status.note, says) {
			t.Fatalf("%s: %+v", state, status)
		}
		now = now.Add(2 * conditionInterval)
		h.tickControls(t.Context())
		if next := mac.dispatched(2); !strings.Contains(next.UserPrompt, says) {
			t.Fatalf("%s: %s", state, next.UserPrompt)
		}
	}
}

func TestReleasesAreReadFromAFileOfSomebodyElse(t *testing.T) {
	h, mac := newerDesk(t)
	mac.answer = func(msg protocol.WireMessage) any {
		if msg.Method == protocol.MethodFindCommit {
			return protocol.CommitPlace{Repository: "/work/site"}
		}
		return nil
	}
	h.cfg.HomeDir = t.TempDir()
	path := boardAt(t, h, "site")
	shown := func() (items []publishingItem) {
		t.Helper()
		w := webCall(t, h, "GET", "/api/v1/publishing", nil, nil)
		var out struct{ Items []publishingItem }
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 || out.Items == nil {
			t.Fatalf("%d %s %v", w.Code, w.Body, err)
		}
		return out.Items
	}
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := shown(); len(got) != 0 {
		t.Fatalf("no file: %+v", got)
	}
	for _, broken := range []string{"", "{", "[]", `{"items":"none"}`, strings.Repeat(" ", publishingBytes) + `{"items":[{"title":"x"}]}`} {
		if write(broken); len(shown()) != 0 {
			t.Fatalf("%.20q is shown", broken)
		}
	}

	commit := strings.Repeat("abc1234567", 4)
	res := chat(t, h, "上线以后核对", map[string]string{"harness": "cc", "cwd": "/work/site"})
	asks(t, h, mac.dispatched(1), map[string]any{"action": "wait", "until": "commit", "commit": commit[:9], "branch": "origin/main", "then": "核对线上版本"})
	raw, _ := json.Marshal(map[string]any{"items": []any{
		map[string]any{"commit": strings.ToUpper(commit), "title": "waited for", "group": "checkout", "state": "held", "reason": "first\nsecond", "at": "2026-12-30T10:00:00+08:00", "thread_id": "thr_made_up"},
		map[string]any{"commit": strings.Repeat("d", 40), "title": strings.Repeat("长", 900), "state": "exploded", "reason": strings.Repeat("因", 20000), "at": "yesterday", "thread_id": "thr_made_up"},
		map[string]any{"title": 12}, "text", nil, map[string]any{"commit": "../../etc", "state": "live"},
	}})
	write(string(raw))
	got := shown()
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	if it := got[0]; it.Thread != res.ThreadID || it.Group != "checkout" || it.State != "held" || it.Reason != "first\nsecond" || it.At == "" {
		t.Fatalf("%+v", it)
	}
	if it := got[1]; it.Thread != "" || it.State != "unknown" || it.At != "" || len([]rune(it.Title)) != 201 || len([]rune(it.Reason)) != 8001 {
		t.Fatalf("%q %q %q %d %d", it.Thread, it.State, it.At, len(it.Title), len(it.Reason))
	}

	for name, from := range map[string]func(*http.Request){
		"another device":   func(r *http.Request) { r.RemoteAddr = "192.0.2.5:1234" },
		"no page":          func(r *http.Request) { r.Header.Del("X-Alex-Web") },
		"another site":     func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"the command line": func(r *http.Request) { r.Header.Set(fromTheCommandLine, "1") },
	} {
		if w := webCall(t, h, "GET", "/api/v1/publishing", nil, from); w.Code != http.StatusForbidden && w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "waited for") {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := webCall(t, h, "GET", "/api/v1/publishing", nil, viaDomain); w.Code != 200 {
		t.Fatalf("his own site: %d %s", w.Code, w.Body)
	}
}

func TestOpenPagesHearOfAnotherReleaseFile(t *testing.T) {
	h := stagingHub(t)
	h.cfg.HomeDir = t.TempDir()
	events, stop := h.bus.Subscribe()
	defer stop()
	go watchPublishing(t.Context(), h, nil)
	time.Sleep(100 * time.Millisecond) // it has looked once by then
	if err := os.WriteFile(boardAt(t, h, "site"), []byte(`{"items":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for late := time.After(3 * publishingLook); ; {
		select {
		case ev := <-events:
			if ev.Type == "publishing.updated" {
				return
			}
		case <-late:
			t.Fatal("nobody was told")
		}
	}
}
