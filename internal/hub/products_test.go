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

	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// What a turn made is on record with the facts of the device, and it goes on by what the
// release tool says. Nobody goes by the words of the executor for that.
func TestWhatAConversationMadeIsOnRecord(t *testing.T) {
	const full = "32f450b17006bc467928f0f24762baffcd38b4b2"
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)
	h, mac := newerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	h.assets = feishu.NewAssetStore(h.store, filepath.Join(h.cfg.HomeDir, "assets"), 1<<20)
	mac.answer = func(msg protocol.WireMessage) any {
		switch msg.Method {
		case protocol.MethodCommitFacts:
			var q protocol.CommitAsk
			_ = json.Unmarshal(msg.Params, &q)
			if !strings.HasPrefix(full, q.Commit) {
				return &protocol.WireError{Code: -32002, Message: "/work/site 里没有提交 " + q.Commit, Ours: true}
			}
			return protocol.CommitFacts{Repository: "/work/site", Commit: full, Subject: "x", Files: []protocol.TurnFile{{Path: "a.go", Added: 3, Removed: 1}}, Count: 1, Added: 3, Removed: 1}
		case protocol.MethodTurnFile:
			var q protocol.TurnFileParams
			_ = json.Unmarshal(msg.Params, &q)
			if q.Path != "/work/site/after.png" {
				return &protocol.WireError{Code: -32003, Message: "设备上没有这个文件，可能已经改名或删掉了", Ours: true}
			}
			return protocol.TurnFileResult{Name: "after.png", Size: int64(len(png)), Data: png}
		}
		return nil
	}
	res := chat(t, h, "左栏里也要看得到", map[string]string{"harness": "cc", "cwd": "/work/site"})
	cmd := mac.dispatched(1)
	record := func(list ...map[string]any) (map[string]any, string) {
		t.Helper()
		return calls(t, h, cmd, protocol.ProductTool, map[string]any{"products": list})
	}
	made := func() []store.Product {
		t.Helper()
		list, err := h.store.ProductsIn(t.Context(), res.ThreadID)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	code := map[string]any{"kind": "code", "title": "会话进左栏", "note": "别的工具里聊的也排在一起", "commit": full[:9], "state": "in_effect"}
	out, refused := record(code,
		map[string]any{"kind": "picture", "title": "改后", "note": "左栏的样子", "path": "/work/site/after.png"},
		map[string]any{"kind": "picture", "title": "改前", "note": "没有了", "path": "/work/site/gone.png"},
		map[string]any{"kind": "code", "title": "没有的", "note": "x", "commit": "abc1234"},
		map[string]any{"kind": "page", "title": "坏链接", "note": "x", "url": "javascript:alert(1)"})
	if refused != "" || len(out["recorded"].([]any)) != 2 || len(out["not_recorded"].([]any)) != 3 {
		t.Fatalf("recorded %v, refused %q", out, refused)
	}
	list := made()
	at := func(title string) store.Product {
		t.Helper()
		i := slices.IndexFunc(list, func(p store.Product) bool { return p.Title == title })
		if i < 0 {
			t.Fatalf("no %s in %+v", title, list)
		}
		return list[i]
	}
	if p := at("会话进左栏"); p.State != store.ProductCommitted || !p.Known || p.Commit != full || p.Added != 3 || p.Count != 1 {
		t.Fatalf("the commit: %+v", p) // not in effect, as it was said to be
	}
	if p := at("改后"); p.Asset == "" || p.Media != "image/png" || p.Known {
		t.Fatalf("the picture: %+v", p)
	} else if meta, f, err := h.assets.Open(t.Context(), p.Asset, 2); err != nil || meta.SizeBytes != int64(len(png)) || meta.NodeID != mac.id {
		t.Fatalf("its copy: %+v %v", meta, err)
	} else {
		_ = f.Close()
	}

	// The board of the release tool moves it, and forgets it later. What is on record stays.
	board := func(raw string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(h.cfg.HomeDir, publishingDir), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(h.cfg.HomeDir, publishingDir, "site.json"), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		followReleases(t.Context(), h)
		list = made()
	}
	board(`{"items":[{"commit":"` + full + `","title":"x","state":"live","version":"3.0.1"},{"commit":"` + full + `","title":"x","state":"failed","reason":"先前那次"}]}`)
	if p := at("会话进左栏"); p.State != "live" || p.Version != "3.0.1" || p.Reason != "" {
		t.Fatalf("live: %+v", p)
	}
	board(`{"items":[]}`)
	if _, refused = record(code); refused != "" {
		t.Fatal(refused)
	}
	if list = made(); len(list) != 2 || at("会话进左栏").State != "live" {
		t.Fatalf("said again: %+v", list)
	}

	// A later version takes the place of an earlier one.
	if _, refused = record(map[string]any{"kind": "page", "title": "第二版", "note": "以产物为中心", "url": "https://wiki.example/v2", "state": "in_effect", "replaces": "改后"}); refused != "" {
		t.Fatal(refused)
	}
	if list = made(); at("改后").State != store.ProductReplaced || list[len(list)-1].Title != "改后" {
		t.Fatalf("replaced: %+v", list)
	}

	// The page of the conversation has them, for him alone.
	w := webCall(t, h, "GET", "/api/v1/threads/"+string(res.ThreadID), nil, viaLocal)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"products":[`) {
		t.Fatalf("page: %d %.300s", w.Code, w.Body)
	}
}

// A device with an older Alex cannot look, and the entry says that nobody did.
func TestACommitThatNobodyCouldLookUp(t *testing.T) {
	h, mac := newerDesk(t)
	mac.answer = func(msg protocol.WireMessage) any {
		if msg.Method == protocol.MethodCommitFacts {
			return &protocol.WireError{Code: protocol.CodeUnknownRequest, Message: "unknown"}
		}
		return nil
	}
	res := chat(t, h, "改一下", map[string]string{"harness": "cc", "cwd": "/work/site"})
	if _, refused := calls(t, h, mac.dispatched(1), protocol.ProductTool, map[string]any{"products": []map[string]any{{"kind": "code", "title": "改好了", "note": "x", "commit": "abc1234"}}}); refused != "" {
		t.Fatal(refused)
	}
	list, err := h.store.ProductsIn(t.Context(), res.ThreadID)
	if err != nil || len(list) != 1 || list[0].Known || list[0].State != store.ProductCommitted {
		t.Fatalf("%+v %v", list, err)
	}
}

// A commit that is waited for is on record without the executor saying so.
func TestAWaitedCommitIsOnRecord(t *testing.T) {
	h, mac := newerDesk(t)
	mac.answer = func(msg protocol.WireMessage) any {
		if msg.Method == protocol.MethodFindCommit {
			return protocol.CommitPlace{Repository: "/work/site", Subject: "左栏先露出刚归的"}
		}
		return nil
	}
	res := chat(t, h, "改完等它进主干", map[string]string{"harness": "cc", "cwd": "/work/site"})
	wait := map[string]any{"action": "wait", "until": "commit", "commit": "abc1234", "branch": "origin/main", "then": "核对线上版本"}
	if _, refused := calls(t, h, mac.dispatched(1), "alex_owner_request", wait); refused != "" {
		t.Fatal(refused)
	}
	list, err := h.store.ProductsIn(t.Context(), res.ThreadID)
	if err != nil || len(list) != 1 || list[0].Title != "左栏先露出刚归的" || list[0].Commit != "abc1234" || list[0].Repo != "/work/site" || time.Since(list[0].At) > time.Hour {
		t.Fatalf("%+v %v", list, err)
	}
}
