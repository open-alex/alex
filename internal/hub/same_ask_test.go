package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// leftWith has each of these conversations end its turn with something for him to do.
func leftWith(t *testing.T, h *Hub, mac *stopDevice, from int, notes ...decide.ToDo) []domain.ThreadID {
	t.Helper()
	var threads []domain.ThreadID
	for i, n := range notes {
		tid := chat(t, h, n.From, map[string]string{"thread_id": ""}).ThreadID
		cmd := mac.dispatched(from + i)
		mac.works(cmd, "work")
		asks(t, h, cmd, map[string]any{"action": "wrap", "need_owner": []string{n.Asks}})
		mac.answers(cmd, "还差你这一步："+n.Asks)
		threads = append(threads, tid)
	}
	return threads
}

// comparer stands in for the local model. Doing the first of a pair settles the other one, and nothing else does.
type comparer struct {
	mu    sync.Mutex
	pairs [][2]decide.ToDo
	sure  float64
	asked int
}

func compares(t *testing.T, h *Hub, pairs ...[2]decide.ToDo) *comparer {
	t.Helper()
	c := &comparer{pairs: pairs, sure: .99}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			State     string         `json:"state"`
			Questions map[string]any `json:"questions"`
		}
		var of struct{ Done, Other decide.ToDo }
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil || q.Questions["covers"] == nil || json.Unmarshal([]byte(q.State), &of) != nil {
			http.Error(w, "not asked here", http.StatusBadGateway)
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		c.asked++
		choice, sure := "open", .99
		if slices.Contains(c.pairs, [2]decide.ToDo{of.Done, of.Other}) {
			choice, sure = decide.NothingLeft, c.sure
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": map[string]any{"covers": map[string]any{"choice": choice, "confidence": sure, "probabilities": map[string]float64{choice: sure}}}})
	}))
	t.Cleanup(srv.Close)
	if err := writeClassifier(t.Context(), h, Classifier{On: true, Candidates: []ClassifierCandidate{{Endpoint: srv.URL + "/v1/systemone", ModelCandidate: domain.ModelCandidate{Model: "test-model"}}}}); err != nil {
		t.Fatal(err)
	}
	return c
}

func openAsks(t *testing.T, h *Hub) map[string]deskMatter {
	t.Helper()
	out := map[string]deskMatter{}
	for _, r := range homeRows(t, h) {
		if r.State == resultOwner {
			out[r.Title] = r
		}
	}
	return out
}

func settleRow(t *testing.T, h *Hub, r deskMatter, action string, how int) {
	t.Helper()
	var same []store.DeskSource
	for _, one := range r.Same {
		same = append(same, store.DeskSource{Thread: one.Thread, ID: one.ID, Version: one.Version})
	}
	w := webCall(t, h, http.MethodPatch, "/api/v1/threads/"+string(r.Thread), map[string]any{"settle": action, "remainder_id": r.ID, "remainder_version": r.Version, "same": same}, viaLocal)
	if w.Code != how {
		t.Fatalf("%s: %d %s", action, w.Code, w.Body)
	}
}

const wideAsk, narrowAsk = "把甲机、乙机、丙机升级到 2.4", "给甲机和乙机点升级"

var wideToDo, narrowToDo = decide.ToDo{From: "登录误报排查", Asks: wideAsk}, decide.ToDo{From: "状态没有更新", Asks: narrowAsk}

func TestSameAskIsListedOnce(t *testing.T) {
	for _, action := range []string{"complete", "shelve"} {
		t.Run(action, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			threads := leftWith(t, h, mac, 1, narrowToDo, wideToDo, decide.ToDo{From: "风扇一直响", Asks: "把甲机重启一次"})
			if got := openAsks(t, h); len(got) != 3 {
				t.Fatalf("nobody has compared them yet: %+v", got)
			}
			compares(t, h, [2]decide.ToDo{wideToDo, narrowToDo})
			compareAsks(t.Context(), h)
			got := openAsks(t, h)
			row := got[wideAsk]
			if len(got) != 2 || len(got["把甲机重启一次"].Same) != 0 || row.Thread != threads[1] || len(row.Same) != 1 {
				t.Fatalf("%+v", got)
			}
			one := row.Same[0]
			if one.Thread != threads[0] || one.Title != narrowAsk || one.Source == "" || one.Reply == "" || one.Quote == "" || !row.Since.Equal(one.Since) {
				t.Fatalf("the way to the other conversation: %+v", one)
			}
			settleRow(t, h, row, action, 200)
			if got = openAsks(t, h); len(got) != 1 || got["把甲机重启一次"].ID == "" {
				t.Fatalf("what is left: %+v", got)
			}
			for _, tid := range threads[:2] {
				if left := must(h.store.DeskRemainders(t.Context(), tid)); len(left) != 0 {
					t.Fatalf("still open there: %+v", left)
				}
			}
			var how int
			if err := h.store.Reader().QueryRowContext(t.Context(), `SELECT count(*) FROM desk_remainders WHERE closed=?`, action).Scan(&how); err != nil || how != 2 {
				t.Fatal(how, err)
			}
		})
	}
}

// The smaller of the two done is not the larger one done, so it is never the smaller one that stands for both.
func TestSameAskOnlyOneWay(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	// 甲乙丙 settles both others, which have nothing to do with each other.
	a, b := decide.ToDo{From: "甲的事", Asks: "升级甲机"}, decide.ToDo{From: "乙的事", Asks: "升级乙机"}
	leftWith(t, h, mac, 1, a, b, wideToDo)
	compares(t, h, [2]decide.ToDo{wideToDo, a}, [2]decide.ToDo{wideToDo, b})
	compareAsks(t.Context(), h)
	if got := openAsks(t, h); len(got) != 1 || len(got[wideAsk].Same) != 2 {
		t.Fatalf("%+v", got)
	}

	h = newTestHub(t)
	mac = newStopDevice(t, h, "mac")
	// A settles B and B settles C. That A settles C was denied, so C is not closed with A.
	a, b, c := decide.ToDo{From: "一", Asks: "甲"}, decide.ToDo{From: "二", Asks: "乙"}, decide.ToDo{From: "三", Asks: "丙"}
	leftWith(t, h, mac, 1, a, b, c)
	compares(t, h, [2]decide.ToDo{a, b}, [2]decide.ToDo{b, c})
	compareAsks(t.Context(), h)
	for _, r := range openAsks(t, h) {
		for _, one := range r.Same {
			if r.Title == "甲" && one.Title == "丙" {
				t.Fatalf("closed by hearsay: %+v", r)
			}
		}
	}
	if got := openAsks(t, h); len(got) != 2 {
		t.Fatalf("%+v", got)
	}
}

// The same words about two things, and no answer at all, leave both.
func TestLookAlikeAsksStayApart(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	one, two := decide.ToDo{From: "导出页改版", Asks: "看过方案后告诉我能不能开工"}, decide.ToDo{From: "登录页改版", Asks: "看过方案后告诉我能不能开工"}
	leftWith(t, h, mac, 1, one, two)
	count := func() (n int) {
		for _, r := range homeRows(t, h) {
			if r.State == resultOwner && len(r.Same) == 0 {
				n++
			}
		}
		return n
	}
	compareAsks(t.Context(), h)
	if count() != 2 {
		t.Fatal("joined without being asked")
	}
	d := compares(t, h)
	compareAsks(t.Context(), h)
	if count() != 2 || d.asked != 2 {
		t.Fatalf("joined by their words, or asked %d times", d.asked)
	}
	d = compares(t, h, [2]decide.ToDo{one, two})
	if _, err := h.store.Writer().ExecContext(t.Context(), `DELETE FROM desk_covers`); err != nil {
		t.Fatal(err)
	}
	d.sure = .8
	compareAsks(t.Context(), h)
	if count() != 2 {
		t.Fatal("joined on a doubt")
	}
}

func TestSameAskTakenApartOrMovedOn(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	threads := leftWith(t, h, mac, 1, narrowToDo, wideToDo)
	compares(t, h, [2]decide.ToDo{wideToDo, narrowToDo})
	compareAsks(t.Context(), h)
	row := openAsks(t, h)[wideAsk]
	if len(row.Same) != 1 {
		t.Fatalf("%+v", row)
	}
	say := func(n int, title string) {
		t.Helper()
		chat(t, h, "怎么样了", map[string]string{"thread_id": string(threads[0])})
		cmd := mac.dispatched(n)
		mac.works(cmd, "work")
		asks(t, h, cmd, map[string]any{"action": "wrap", "need_owner": []string{"#" + row.Same[0].ID[4:12] + " " + title}})
		mac.answers(cmd, "还差你这一步："+title)
	}
	// It asks for something else by now. What he sees on a page from before closes neither of them.
	say(3, "给丁机点升级")
	settleRow(t, h, row, "complete", 409)
	if got := openAsks(t, h); len(got) != 2 || len(got[wideAsk].Same) != 0 {
		t.Fatalf("half of it was closed, or the old answer was kept: %+v", got)
	}
	// What an agent marks as done in one of them leaves the other one to him.
	say(4, narrowAsk)
	compareAsks(t.Context(), h)
	row = openAsks(t, h)[wideAsk]
	if len(row.Same) != 1 {
		t.Fatalf("%+v", row)
	}
	settleRow(t, h, row, "split", 200)
	compareAsks(t.Context(), h)
	if got := openAsks(t, h); len(got) != 2 {
		t.Fatalf("joined again: %+v", got)
	}
	say(5, narrowAsk+"，很快")
	compares(t, h, [2]decide.ToDo{wideToDo, {From: narrowToDo.From, Asks: narrowAsk + "，很快"}})
	compareAsks(t.Context(), h)
	if got := openAsks(t, h); len(got) != 2 {
		t.Fatalf("joined again after other words: %+v", got)
	}
	say(6, "! 已经自己升级好了")
	if got := openAsks(t, h); len(got) != 1 || got[wideAsk].Thread != threads[1] {
		t.Fatalf("%+v", got)
	}
}

// Questions with buttons stay where they are asked, whatever a note says.
func TestChoicesAreNeverJoined(t *testing.T) {
	r := newChoiceRig(t)
	for _, text := range []string{"发布甲", "发布乙"} {
		r.asks(r.begins(text))
	}
	d := compares(t, r.h)
	compareAsks(t.Context(), r.h)
	n := 0
	for _, row := range homeRows(t, r.h) {
		if row.State == resultOwner && len(row.Same) == 0 {
			n++
		}
	}
	if n != 2 || d.asked != 0 {
		t.Fatalf("%d rows, compared %d", n, d.asked)
	}
}
