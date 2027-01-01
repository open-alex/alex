package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// everyResult is all that is on record, with everything that its page shows.
func everyResult(t *testing.T, h *Hub) []resultView {
	t.Helper()
	list, _, err := resultOutlines(t.Context(), h)
	if err == nil {
		list, err = wholeResults(t.Context(), h, list)
	}
	if err != nil {
		t.Fatal(err)
	}
	return list
}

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
	list := everyResult(t, h)
	if len(list) != 1 || list[0].Title != "左栏先露出刚归的" || len(list[0].Products) != 1 {
		t.Fatalf("%+v", list)
	}
	if _, refused := calls(t, h, cmd, protocol.ProductTool, map[string]any{"result": map[string]any{"title": "刚归的看得到", "summary": "x"}, "products": []map[string]any{{"kind": "code", "title": "先露出来", "note": "x", "commit": full[:9]}}}); refused != "" {
		t.Fatal(refused)
	}
	if list = everyResult(t, h); len(list) != 1 || list[0].Title != "刚归的看得到" || len(list[0].Products) != 1 || list[0].Products[0].Commit != full {
		t.Fatalf("%+v", list)
	}
}

// What he writes down himself is there before anybody is at it, and keeps its name when
// something comes of it.
func TestWhatHeSetsUpIsAResult(t *testing.T) {
	h, mac := newerDesk(t)
	mac.answer = func(protocol.WireMessage) any { return nil }
	look := func() resultView {
		t.Helper()
		list := everyResult(t, h)
		if len(list) != 1 {
			t.Fatalf("%+v", list)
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

// The list names the goal of what was made for one, also once that goal has ended.
// Products on record from before they named it go by their conversation.
func TestResultsNameTheirGoal(t *testing.T) {
	h := newTestHub(t)
	ctx, now := t.Context(), time.Now()
	produce := func(tid domain.ThreadID, title string, mid domain.MissionID, at time.Time) string {
		t.Helper()
		id, err := h.store.ResultFor(ctx, store.NamedResult{Title: title}, tid, "", "", at)
		if err == nil {
			err = h.store.SaveProduct(ctx, store.Product{ID: domain.NewID("prd"), Thread: tid, Mission: mid, Result: id, Kind: "finding", Title: title, Path: title, State: "in_effect", At: at}, "")
		}
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	linked := func(title string, before func(domain.ThreadID)) (domain.ThreadID, domain.MissionID) {
		t.Helper()
		id := newConversation(t, h, title, "completed") //nolint:contextcheck // it reads with the context of the test
		before(id)
		th := mustThread(t, h, id) //nolint:contextcheck // it reads with the context of the test
		m, _, err := h.store.CreateLinkedMission(ctx, domain.Mission{AgentID: th.AgentID, Title: title}, title, nil, nil, "owner", "", id)
		if err != nil {
			t.Fatal(err)
		}
		return id, m.ID
	}
	want := map[string]domain.MissionID{}
	var first string
	tid, mid := linked("发布新版", func(id domain.ThreadID) { first = produce(id, "早先的", "", now.Add(-time.Hour)) })
	want[first] = ""
	want[produce(tid, "写明目标的", mid, now.Add(time.Minute))] = mid
	want[produce(tid, "没写目标的", "", now.Add(2*time.Minute))] = mid
	alone := newConversation(t, h, "没有目标", "completed")
	want[produce(alone, "单独的", "", now)] = ""
	elsewhere, other := linked("另一个目标", func(domain.ThreadID) {})
	want[produce(elsewhere, "写明目标的", other, now.Add(3*time.Minute))] = other // the same title, and another goal

	check := func(when string) {
		t.Helper()
		w := webCall(t, h, "GET", "/api/v1/results", nil, viaLocal)
		var list resultList
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Results) != len(want) {
			t.Fatalf("%s: %d %.400s", when, w.Code, w.Body)
		}
		for _, r := range list.Results {
			if r.Mission != want[r.ID] {
				t.Errorf("%s: %q is under %q, not %q", when, r.Title, r.Mission, want[r.ID])
			}
			if one, err := oneResult(ctx, h, r.ID); err != nil || one.Mission != want[r.ID] {
				t.Errorf("%s: the page of %q says %q: %v", when, r.Title, one.Mission, err)
			}
		}
	}
	check("under way")
	if err := h.store.ChangeMission(ctx, mid, store.MissionChange{Revision: 1, Action: "complete", Checked: &[]int{}}); err != nil {
		t.Fatal(err)
	}
	check("ended")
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
		list := everyResult(t, h)
		if len(list) != 1 {
			t.Fatalf("%+v", list)
		}
		is, _ := resultStanding(list[0].Result, nil, nil)
		return is
	}
	if is := try(one, "左栏", "failed"); is != resultFailed {
		t.Fatalf("the first try: %s", is)
	}
	if is := try(two, "左栏，补一行登记", "live"); is != resultDone {
		t.Fatalf("the second one: %s", is)
	}
}

// There are more of them than one page can take, and the oldest still waits for him. None
// may get lost: not on its own page, not on top of the list and not when he looks for it.
func TestNoResultGetsLostAmongMany(t *testing.T) {
	const many, each = 600, 4 // more than the lists used to take of results, and of products
	h, mac := newerDesk(t)
	now := time.Now().Add(-time.Hour)
	produce := func(tid domain.ThreadID, title string, n int) (id string) {
		t.Helper()
		for i := range n {
			now = now.Add(time.Second)
			var err error
			if id, err = h.store.ResultFor(t.Context(), store.NamedResult{ID: id, Title: title}, tid, "", "", now); err != nil {
				t.Fatal(err)
			}
			if err = h.store.SaveProduct(t.Context(), store.Product{ID: domain.NewID("prd"), Thread: tid, Result: id, Kind: "finding", Title: fmt.Sprint(title, " 产物 ", i), Note: "Napkin " + title, Path: fmt.Sprint(title, i), State: "in_effect", Checked: "看过", Unchecked: "真机", At: now}, ""); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	read := func(t *testing.T, path string, into any) {
		t.Helper()
		w := webCall(t, h, "GET", "/api/v1/results"+path, nil, viaLocal)
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), into) != nil {
			t.Fatalf("%s: %d %.300s", path, w.Code, w.Body)
		}
	}
	waits := chat(t, h, "最早的那件，断在半路", map[string]string{"harness": "cc", "cwd": "/work/site"})
	if _, err := h.store.Writer().ExecContext(t.Context(), `UPDATE messages SET created_at=? WHERE thread_id=?`, now.Add(-time.Hour).UTC().Format(time.RFC3339Nano), waits.ThreadID); err != nil { // before anything came of it
		t.Fatal(err)
	}
	oldest := produce(waits.ThreadID, "最早的一件", each)
	if err := h.store.UpdateThreadState(t.Context(), mac.dispatched(1).SessionID, domain.SlotReleased, "outcome_unknown"); err != nil {
		t.Fatal(err)
	}
	goal := newGoal(t, h, "整理一批", viaLocal)
	batch := chat(t, h, "整理一批", map[string]string{"harness": "cc", "cwd": "/work/site", "mission_id": string(goal)})
	mac.done(mac.dispatched(2))
	of := produce(batch.ThreadID, "目标里的一件", 1)
	other := chat(t, h, "再来一批", map[string]string{"harness": "cc", "cwd": "/work/site"})
	mac.done(mac.dispatched(3))
	last, before := "", ""
	for i := range many {
		before, last = last, produce(other.ThreadID, fmt.Sprint("第 ", i, " 件"), each)
	}
	const all = many + 2

	t.Run("its own page", func(t *testing.T) {
		var page resultView
		read(t, "/"+oldest, &page)
		if page.ID != oldest || page.State != resultOwner || len(page.Products) != each || page.Products[0].Checked != "看过" {
			t.Fatalf("%+v", page)
		}
		// He goes from what waits for him on to the latest that is done.
		if page.Before != nil || page.After == nil || string(page.After.ID) != last {
			t.Fatalf("beside it: %+v %+v", page.Before, page.After)
		}
		read(t, "/"+last, &page)
		if page.Before == nil || string(page.Before.ID) != oldest || page.After == nil || string(page.After.ID) != before {
			t.Fatalf("beside the latest: %+v %+v", page.Before, page.After)
		}
	})
	t.Run("all", func(t *testing.T) {
		var list resultList
		read(t, "", &list)
		if len(list.Results) != all {
			t.Fatalf("%d of %d", len(list.Results), all)
		}
		for _, r := range list.Results {
			if len(r.Products) == 0 || r.State != resultDone && r.ID != oldest {
				t.Fatalf("lost its products: %+v", r)
			}
		}
		var n struct{ Count int }
		if read(t, "/count", &n); n.Count != all {
			t.Fatalf("counted %d of %d", n.Count, all)
		}
	})
	t.Run("the top of the list", func(t *testing.T) {
		var list resultList
		read(t, "?limit=40", &list)
		if len(list.Results) != 40 || !slices.Equal(list.Groups, []resultGroup{{resultOwner, 1}, {resultDone, all - 1}}) {
			t.Fatalf("%d %+v", len(list.Results), list.Groups)
		}
		if r := list.Results[39]; r.ID != oldest || r.State != resultOwner || r.Unchecked != "真机" {
			t.Fatalf("what waits for him: %+v", r)
		}
		w := webCall(t, h, "GET", "/api/v1/results?limit=40", nil, viaLocal)
		if body := w.Body.String(); strings.Contains(body, `"checked"`) || strings.Contains(body, `"result_id"`) || len(body) > 60_000 {
			t.Fatalf("%d bytes: %.900s", len(body), body)
		}
	})
	t.Run("search", func(t *testing.T) {
		for _, words := range []string{"最早的一件 产物 3", "napkin 最早", "断在半路", " 最早的一件 "} {
			var list resultList
			read(t, "?limit=40&q="+url.QueryEscape(words), &list)
			if len(list.Results) != 1 || list.Results[0].ID != oldest || !slices.Equal(list.Groups, []resultGroup{{resultOwner, 1}}) {
				t.Errorf("%s: %+v", words, list)
			}
		}
		var list resultList
		if read(t, "?limit=40&q=NAPKIN", &list); len(list.Results) != 40 || list.Groups[1].Count != all-1 {
			t.Errorf("%d %+v", len(list.Results), list.Groups)
		}
		if read(t, "?limit=40&q=none", &list); len(list.Results) != 0 || len(list.Groups) != 0 {
			t.Errorf("%+v", list)
		}
	})
	t.Run("what its mission made", func(t *testing.T) {
		var list resultList
		if read(t, "?mission="+string(goal), &list); len(list.Results) != 1 || list.Results[0].ID != of {
			t.Fatalf("%+v", list)
		}
	})
	t.Run("the progress page", func(t *testing.T) {
		var list resultList
		read(t, "?for=progress", &list)
		if list.Made != all-1 || len(list.Results) < latestMade || len(list.Results) > latestMade+1 || list.Results[0].ID != last || slices.ContainsFunc(list.Results, func(r listedResult) bool { return r.ID == oldest }) {
			t.Fatalf("%d made, %d sent", list.Made, len(list.Results))
		}
		if err := switchDesk(t.Context(), h, true); err != nil {
			t.Fatal(err)
		}
		if read(t, "?for=progress", &list); !slices.ContainsFunc(list.Results, func(r listedResult) bool { return r.ID == oldest }) {
			t.Fatal("the desk has a row for the oldest")
		}
	})
}
