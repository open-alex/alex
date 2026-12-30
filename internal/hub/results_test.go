package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

// One conversation brings about two things he can check off, and a second conversation goes
// on with one of them. Each has its own products, its own words of his and its own state.
func TestAConversationBringsAboutSeveralResults(t *testing.T) {
	const one, two = "32f450b17006bc467928f0f24762baffcd38b4b2", "51c0538b3aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	h, mac := newerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	mac.answer = func(msg protocol.WireMessage) any {
		switch msg.Method {
		case protocol.MethodCommitFacts:
			var q protocol.CommitAsk
			_ = json.Unmarshal(msg.Params, &q)
			for _, id := range []string{one, two} {
				if strings.HasPrefix(id, q.Commit) {
					f := protocol.CommitFacts{Repository: "/work/site", Commit: id, Files: []protocol.TurnFile{{Path: "a.go", Added: 1}}, Count: 1, Added: 1}
					if q.File != "" {
						f.Diff = "+" + q.File
					}
					return f
				}
			}
		case protocol.MethodFindCommit:
			return protocol.CommitPlace{Repository: "/work/site", Subject: "单独等的那次提交"}
		}
		return nil
	}
	first := chat(t, h, "把别处聊的会话登记进来，左栏也要看得到", map[string]string{"harness": "cc", "cwd": "/work/site"})
	cmd := mac.dispatched(1)
	record := func(cmd protocol.DispatchCommandParams, result map[string]any, products ...map[string]any) map[string]any {
		t.Helper()
		out, refused := calls(t, h, cmd, protocol.ProductTool, map[string]any{"result": result, "products": products})
		if refused != "" {
			t.Fatal(refused)
		}
		return out
	}
	scan := record(cmd, map[string]any{"title": "会话都登记好了", "summary": "79 条"}, map[string]any{"kind": "change", "title": "登记", "note": "79 条", "state": "in_effect"})
	record(cmd, map[string]any{"title": "左栏看得到", "summary": "排在一起"}, map[string]any{"kind": "code", "title": "左栏", "note": "x", "commit": one[:9]})

	var got struct{ Results []resultView }
	look := func() {
		t.Helper()
		w := webCall(t, h, "GET", "/api/v1/results", nil, viaLocal)
		got.Results = nil
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	at := func(title string) resultView {
		t.Helper()
		for _, r := range got.Results {
			if r.Title == title {
				return r
			}
		}
		t.Fatalf("no %s in %+v", title, got.Results)
		return resultView{}
	}
	look()
	// The conversation is still at work, for what it was at last.
	if len(got.Results) != 2 || at("左栏看得到").State != resultDoing || at("会话都登记好了").State != resultDone {
		t.Fatalf("%+v", got.Results)
	}
	if said := at("左栏看得到").Said; !strings.Contains(said, "左栏也要看得到") {
		t.Fatalf("his words: %q", said)
	}

	// Waiting for a commit that is on record makes nothing new, whatever the goal is called.
	if _, refused := calls(t, h, cmd, "alex_owner_request", map[string]any{"action": "wait", "until": "commit", "commit": one[:9], "branch": "origin/main", "then": "运行 python3 看结果"}); refused != "" {
		t.Fatal(refused)
	}
	if look(); len(got.Results) != 2 || len(at("左栏看得到").Products) != 1 {
		t.Fatalf("a wait is not a result: %+v", got.Results)
	}
	mac.done(cmd)

	// Another conversation goes on with the first of them.
	other := chat(t, h, "再扫一遍 MacBook", map[string]string{"harness": "cc", "cwd": "/work/site"})
	record(mac.dispatched(2), map[string]any{"id": scan["result_id"], "title": "", "summary": "新扫到的也在"}, map[string]any{"kind": "code", "title": "重扫不重复", "note": "x", "commit": two[:9]})
	look()
	if r := at("会话都登记好了"); len(r.Threads) != 2 || len(r.Products) != 2 || r.Summary != "新扫到的也在" || r.State != resultDoing || r.Threads[0].ID == r.Threads[1].ID {
		t.Fatalf("over two conversations: %+v, other %s", r, other.ThreadID)
	}

	// Its own page has the files, the other results of the conversation, and the changes.
	id := at("左栏看得到").ID
	var page resultView
	if w := webCall(t, h, "GET", "/api/v1/results/"+id, nil, viaLocal); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Products[0].Files) != 1 || len(page.Beside) != 1 {
		t.Fatalf("page: %d %s", w.Code, w.Body)
	}
	if w := webCall(t, h, "GET", "/api/v1/products/"+page.Products[0].ID+"/diff?file=a.go", nil, viaLocal); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"diff":"+a.go"`) {
		t.Fatalf("diff: %d %s", w.Code, w.Body)
	}

	// He is done with one, and does not want the other. What is dropped is off the list.
	if w := webCall(t, h, "POST", "/api/v1/results/"+id, map[string]any{"closed": "dropped"}, viaLocal); w.Code != http.StatusOK {
		t.Fatalf("drop: %d %s", w.Code, w.Body)
	}
	if look(); len(got.Results) != 1 {
		t.Fatalf("%+v", got.Results)
	}
	if w := webCall(t, h, "POST", "/api/v1/results/res_none", map[string]any{"closed": "done"}, viaLocal); w.Code != http.StatusNotFound {
		t.Fatalf("none: %d", w.Code)
	}
	_ = first
}

// A commit that nobody named a result for gets one, which goes away once it is known what
// the commit belongs to.
func TestAGuessedResultGivesWay(t *testing.T) {
	const full = "32f450b17006bc467928f0f24762baffcd38b4b2"
	h, mac := newerDesk(t)
	mac.answer = func(msg protocol.WireMessage) any {
		switch msg.Method {
		case protocol.MethodFindCommit:
			return protocol.CommitPlace{Repository: "/work/site", Subject: "左栏先露出刚归的"}
		case protocol.MethodCommitFacts:
			return protocol.CommitFacts{Repository: "/work/site", Commit: full, Count: 1}
		}
		return nil
	}
	chat(t, h, "改完等它进主干", map[string]string{"harness": "cc", "cwd": "/work/site"})
	cmd := mac.dispatched(1)
	if _, refused := calls(t, h, cmd, "alex_owner_request", map[string]any{"action": "wait", "until": "commit", "commit": full[:9], "branch": "origin/main", "then": "核对"}); refused != "" {
		t.Fatal(refused)
	}
	list, err := h.store.Results(t.Context(), "")
	if err != nil || len(list) != 1 || list[0].Title != "左栏先露出刚归的" || len(list[0].Products) != 1 {
		t.Fatalf("%+v %v", list, err)
	}
	if _, refused := calls(t, h, cmd, protocol.ProductTool, map[string]any{"result": map[string]any{"title": "刚归的看得到", "summary": "x"}, "products": []map[string]any{{"kind": "code", "title": "先露出来", "note": "x", "commit": full[:9]}}}); refused != "" {
		t.Fatal(refused)
	}
	if list, err = h.store.Results(t.Context(), ""); err != nil || len(list) != 1 || list[0].Title != "刚归的看得到" || len(list[0].Products) != 1 || list[0].Products[0].Commit != full {
		t.Fatalf("%+v %v", list, err)
	}
}

// What he writes down himself is there before anybody is at it, and keeps its name when
// something comes of it.
func TestWhatHeSetsUpIsAResult(t *testing.T) {
	h, mac := newerDesk(t)
	mac.answer = func(protocol.WireMessage) any { return nil }
	look := func() resultView {
		t.Helper()
		list, err := resultViews(t.Context(), h, "")
		if err != nil || len(list) != 1 {
			t.Fatalf("%+v %v", list, err)
		}
		return list[0]
	}
	mid := newGoal(t, h, "整理交接说明", viaLocal)
	if r := look(); r.Title != "整理交接说明" || r.State != resultIdle || r.Mission != mid || len(r.Threads) != 0 {
		t.Fatalf("%+v", r)
	}
	res := chat(t, h, "先列一版", map[string]string{"harness": "cc", "cwd": "/work/site", "mission_id": string(mid)})
	if _, refused := calls(t, h, mac.dispatched(1), protocol.ProductTool, map[string]any{"result": map[string]any{"title": "别的名字", "summary": "列好了"}, "products": []map[string]any{{"kind": "finding", "title": "提纲", "note": "分四节"}}}); refused != "" {
		t.Fatal(refused)
	}
	if r := look(); r.Title != "整理交接说明" || r.Summary != "列好了" || len(r.Products) != 1 || len(r.Threads) != 1 || r.Threads[0].ID != res.ThreadID || r.State != resultDoing {
		t.Fatalf("%+v", r)
	}
}

// What did not go live is tried again with another commit. The second try is what counts.
func TestALaterTryCounts(t *testing.T) {
	const one, two = "32f450b17006bc467928f0f24762baffcd38b4b2", "51c0538b3aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	h, mac := newerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	mac.answer = func(msg protocol.WireMessage) any {
		var q protocol.CommitAsk
		if _ = json.Unmarshal(msg.Params, &q); msg.Method != protocol.MethodCommitFacts {
			return nil
		}
		if strings.HasPrefix(one, q.Commit) {
			return protocol.CommitFacts{Repository: "/work/site", Commit: one, Count: 1}
		}
		return protocol.CommitFacts{Repository: "/work/site", Commit: two, Count: 1}
	}
	chat(t, h, "改左栏", map[string]string{"harness": "cc", "cwd": "/work/site"})
	cmd := mac.dispatched(1)
	try := func(commit, title, state string) string {
		t.Helper()
		if _, refused := calls(t, h, cmd, protocol.ProductTool, map[string]any{"result": map[string]any{"title": "左栏", "summary": "x"}, "products": []map[string]any{{"kind": "code", "title": title, "note": "x", "commit": commit[:9]}}}); refused != "" {
			t.Fatal(refused)
		}
		writeBoard(t, h, "site", "", map[string]any{"commit": commit, "title": "x", "state": state})
		followReleases(t.Context(), h)
		list, err := h.store.Results(t.Context(), "")
		if err != nil || len(list) != 1 {
			t.Fatalf("%+v %v", list, err)
		}
		is, _ := resultStanding(list[0], nil, nil)
		return is
	}
	if is := try(one, "左栏", "failed"); is != resultFailed {
		t.Fatalf("the first try: %s", is)
	}
	if is := try(two, "左栏，补一行登记", "live"); is != resultDone {
		t.Fatalf("the second one: %s", is)
	}
}
