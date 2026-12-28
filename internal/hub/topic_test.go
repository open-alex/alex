package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// topicsInList is what the list says about topics: each with its name, how many
// conversations it has and which of them are listed, the latest first.
func topicsInList(t *testing.T, h *Hub, query string) string {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/threads"+query, nil, viaDomain)
	var v struct{ Threads []threadListItem }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatal(w.Code, w.Body)
	}
	var out []string
	for _, th := range v.Threads {
		out = append(out, inTopic(th.Title, th.Topic))
	}
	return strings.Join(out, " ")
}

func inTopic(title string, in *store.Topic) string {
	if in == nil {
		return title
	}
	return fmt.Sprintf("%s(%s·%d)", title, in.Title, in.N)
}

func topicsOnTimeline(rows []*timelineRow) string {
	var out []string
	for _, r := range rows {
		if r.Kind == "said" {
			out = append(out, inTopic(r.Text, r.Thread.Topic))
		}
	}
	return strings.Join(out, " ")
}

func puts(t *testing.T, h *Hub, method, path string, body any) (out regrouped) {
	t.Helper()
	w := webCall(t, h, method, "/api/v1/"+path, body, viaDomain)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Change == "" || len(out.Moved) == 0 {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	return out
}

// opened is a conversation that was opened from another one and has been answered.
func opened(t *testing.T, h *Hub, mac *stopDevice, turn int, text string, from domain.ThreadID) domain.ThreadID {
	t.Helper()
	th, err := openConversation(t.Context(), h, "web", text, store.Origin{By: store.ByOwner.By, From: from})
	if err != nil {
		t.Fatal(err)
	}
	chat(t, h, text, map[string]string{"thread_id": string(th.ID), "harness": "cc"})
	mac.answers(mac.dispatched(turn), text+"，好了。")
	return th.ID
}

func TestTheOwnerSaysWhatBelongsTogether(t *testing.T) {
	h, mac := ownerDesk(t)
	a := chat(t, h, "整理手册", withCC(nil)).ThreadID
	mac.answers(mac.dispatched(1), "手册整理好了。")
	b := opened(t, h, mac, 2, "核对联系人", a)
	c := opened(t, h, mac, 3, "补上电话", b)
	d := opened(t, h, mac, 4, "写周报", "")
	topicOf := func(id domain.ThreadID) string { return "threads/" + string(id) + "/topic" }
	const three = "写周报 补上电话(整理手册·3) 核对联系人(整理手册·3) 整理手册(整理手册·3)"
	is := func(list, line string) {
		t.Helper()
		if got := topicsInList(t, h, ""); got != list {
			t.Fatalf("listed as %s\nnot as %s", got, list)
		}
		if got := topicsOnTimeline(timelineOf(t, h, "").Rows); got != line {
			t.Fatalf("on the timeline as %s\nnot as %s", got, line)
		}
	}
	is(three, "整理手册(整理手册·3) 核对联系人(整理手册·3) 补上电话(整理手册·3) 写周报")

	// The timeline of one matter, asked for by any of its conversations, page by page.
	only := func(id domain.ThreadID) (out []string) {
		for before := ""; ; {
			page := timelineOf(t, h, "?limit=2&topic="+string(id)+before)
			if page.Seen != nil || page.Away != nil || page.GoesOn != nil {
				t.Fatalf("%+v", page)
			}
			for _, r := range slices.Backward(page.Rows) {
				out = append(out, r.Text)
			}
			if page.Before == "" {
				return out
			}
			before = "&before=" + page.Before
		}
	}
	busy := chat(t, h, "再加一节", map[string]string{"thread_id": string(d), "harness": "cc"})
	mac.dispatched(5)
	chat(t, h, "还有结尾", map[string]string{"thread_id": string(busy.ThreadID), "harness": "cc"})
	for _, id := range []domain.ThreadID{a, c} {
		if got := only(id); !slices.Equal(got, []string{"补上电话，好了。", "补上电话", "核对联系人，好了。", "核对联系人", "手册整理好了。", "整理手册"}) {
			t.Fatal(got)
		}
	}
	if got := only(d); !slices.Contains(got, "还有结尾") || slices.Contains(got, "整理手册") || slices.Contains(got, "补上电话") {
		t.Fatal(got)
	}
	mac.answers(mac.dispatched(5), "加好了。")
	mac.answers(mac.dispatched(6), "结尾也有了。")

	// "This is another matter": what was opened from it goes along.
	const line = " 写周报 再加一节 还有结尾"
	out := puts(t, h, "DELETE", topicOf(b), nil)
	if !slices.Equal(out.Moved, []domain.ThreadID{b, c}) || out.Topic == nil || out.Topic.ID != b || out.Topic.N != 2 {
		t.Fatalf("%+v", out)
	}
	is("写周报 补上电话(核对联系人·2) 核对联系人(核对联系人·2) 整理手册", "整理手册 核对联系人(核对联系人·2) 补上电话(核对联系人·2)"+line)
	undo := func(out regrouped) {
		t.Helper()
		puts(t, h, "POST", "topics/changes/"+out.Change+"/undo", nil)
		is(three, "整理手册(整理手册·3) 核对联系人(整理手册·3) 补上电话(整理手册·3)"+line)
	}
	undo(out)

	// The first one leaves.
	if out = puts(t, h, "DELETE", topicOf(a), nil); out.Topic != nil {
		t.Fatalf("%+v", out)
	}
	is("写周报 补上电话(核对联系人·2) 核对联系人(核对联系人·2) 整理手册", "整理手册 核对联系人(核对联系人·2) 补上电话(核对联系人·2)"+line)
	undo(out)

	// One goes to another, and then a whole topic.
	out = puts(t, h, "PUT", topicOf(d), map[string]any{"with": c})
	is("写周报(整理手册·4) 补上电话(整理手册·4) 核对联系人(整理手册·4) 整理手册(整理手册·4)", "整理手册(整理手册·4) 核对联系人(整理手册·4) 补上电话(整理手册·4) 写周报(整理手册·4) 再加一节(整理手册·4) 还有结尾(整理手册·4)")
	undo(out)
	out = puts(t, h, "POST", "topics/"+string(a)+"/merge", map[string]any{"into": d})
	if len(out.Moved) != 3 || out.Topic.ID != d {
		t.Fatalf("%+v", out)
	}
	is("写周报(写周报·4) 补上电话(写周报·4) 核对联系人(写周报·4) 整理手册(写周报·4)", "整理手册(写周报·4) 核对联系人(写周报·4) 补上电话(写周报·4) 写周报(写周报·4) 再加一节(写周报·4) 还有结尾(写周报·4)")
	undo(out)

	// It goes by the name of its first conversation, also when that is put away.
	for _, change := range []map[string]any{{"title": "值班手册"}, {"archived": true}} {
		if w := webCall(t, h, "PATCH", "/api/v1/threads/"+string(a), change, viaDomain); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
	}
	is("写周报 补上电话(值班手册·3) 核对联系人(值班手册·3)", "整理手册(值班手册·3) 核对联系人(值班手册·3) 补上电话(值班手册·3)"+line)
	if got := topicsInList(t, h, "?archived=1"); got != "值班手册(值班手册·3)" {
		t.Fatal(got)
	}
	var page struct{ Topic *store.Topic }
	if w := webCall(t, h, "GET", "/api/v1/threads/"+string(c), nil, viaDomain); json.Unmarshal(w.Body.Bytes(), &page) != nil || page.Topic == nil || *page.Topic != (store.Topic{ID: a, Title: "值班手册", N: 3}) {
		t.Fatal(w.Body)
	}
	// B was opened directly from the archived conversation, C from B.
	// Both still use A's name, but only C has an active parent to open.
	for _, id := range []domain.ThreadID{b, c} {
		detail := webCall(t, h, "GET", "/api/v1/threads/"+string(id), nil, viaDomain)
		for where, raw := range map[string]string{"list": inTheList(t, h, id), "detail": detail.Body.String()} {
			var row threadListItem
			if json.Unmarshal([]byte(raw), &row) != nil || row.Topic == nil || *row.Topic != *page.Topic {
				t.Fatalf("%s: missing historical topic on %s", where, id)
			}
			if id == b && row.CameFrom != nil || id == c && (row.CameFrom == nil || row.CameFrom.ID != b) {
				t.Fatalf("%s: unexpected origin for %s: %+v", where, id, row.CameFrom)
			}
		}
	}
}

// A sentence that quotes says which matter that was about, though only the other
// matter is asked for.
func TestAQuoteTellsItsMatter(t *testing.T) {
	h, mac := ownerDesk(t)
	a := chat(t, h, "整理手册", withCC(nil)).ThreadID
	mac.answers(mac.dispatched(1), "手册整理好了。")
	opened(t, h, mac, 2, "核对联系人", a)
	d := opened(t, h, mac, 3, "写周报", "")
	answer := timelineOf(t, h, "").Rows[1]
	quoting(t, h, inTheirOwn, "把这句写进去", answer.ID, map[string]any{"thread_id": d})
	mac.answers(mac.dispatched(4), "写进去了。")
	quoting(t, h, inTheirOwn, "再短一点", answer.ID, map[string]any{"thread_id": d})
	mac.dispatched(5)
	quoting(t, h, inTheirOwn, "还要标题", answer.ID, map[string]any{"thread_id": d})
	var got []string
	for _, r := range timelineOf(t, h, "?topic="+string(d)).Rows {
		if r.Quote != nil {
			got = append(got, r.Text+" "+r.State+" "+inTopic(r.Quote.Text, r.Quote.Thread.Topic))
		}
	}
	if s := strings.Join(got, "; "); s != "把这句写进去 done 手册整理好了。(整理手册·2); 再短一点 running 手册整理好了。(整理手册·2); 还要标题 queued 手册整理好了。(整理手册·2)" {
		t.Error(s)
	}
}

func TestOnlyTheOwnerSaysWhatBelongsTogether(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	d.knows(map[string][2]string{"今天真冷": {decide.Chat}})
	a, small := chat(t, h, "整理手册", withCC(nil)).ThreadID, sayOnWeb(viaLocal)(t, h, "", "今天真冷").ThreadID
	mac.answers(mac.dispatched(1), "好了。")
	b := opened(t, h, mac, 3, "核对联系人", a)
	ag, per, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	group, err := h.store.UpsertChat(t.Context(), domain.Chat{Channel: "feishu", ExternalChatID: "ext:oc_ops", AgentID: ag.ID, PersonaID: per.ID})
	if err == nil {
		err = h.store.SetChatTrustDomain(t.Context(), group.ID, "ext:oc_ops", nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	there, err := h.store.CreateThread(t.Context(), domain.Thread{ChatID: group.ID, AgentID: ag.ID, PersonaID: per.ID, Title: "群里问的"}, store.Origin{By: "other", From: a})
	if err != nil {
		t.Fatal(err)
	}
	if raw := inTheList(t, h, there.ID); strings.Contains(raw, `"topic"`) {
		t.Fatal(raw)
	}
	// The page offers none of those, so it has to know which they are.
	const none = `"no_matter":true`
	for id, want := range map[domain.ThreadID]bool{a: false, small: true, there.ID: true} {
		if got := strings.Contains(inTheList(t, h, id), none); got != want {
			t.Error("in the list", id, got)
		}
		if w := webCall(t, h, "GET", "/api/v1/threads/"+string(id), nil, viaDomain); strings.Contains(w.Body.String(), none) != want {
			t.Error("by itself", id, w.Body)
		}
		if w := webCall(t, h, "GET", "/api/v1/threads/"+string(id), nil, noOwner); w.Code != 200 || strings.Contains(w.Body.String(), none) {
			t.Error("told to others", id, w.Code, w.Body)
		}
	}
	for _, r := range timelineOf(t, h, "").Rows {
		if r.Thread.NoMatter != (r.Thread.ID == small) {
			t.Errorf("on the timeline: %+v", r.Thread)
		}
	}
	at := func(id domain.ThreadID) string { return "threads/" + string(id) + "/topic" }
	for _, c := range []struct {
		method, path string
		body         any
		via          func(*http.Request)
		code         int
		say          string
	}{
		{"DELETE", at(b), nil, noOwner, 403, "只有本人"},
		{"PUT", at(b), map[string]any{"with": there.ID}, viaDomain, 409, "群里"},
		{"PUT", at(there.ID), map[string]any{"with": a}, viaDomain, 409, "群里"},
		{"PUT", at(small), map[string]any{"with": a}, viaDomain, 409, "闲聊"},
		{"POST", "topics/" + string(a) + "/merge", map[string]any{"into": small}, viaDomain, 409, "闲聊"},
		{"PUT", at(b), map[string]any{"with": a}, viaDomain, 409, "本来就是"},
		{"PUT", at(b), map[string]any{}, viaDomain, 400, "哪一件"},
		{"PUT", at("thr_gone"), map[string]any{"with": a}, viaDomain, 404, "没有找到"},
		{"DELETE", at(small), nil, viaDomain, 409, "闲聊"},
		{"POST", "topics/changes/top_gone/undo", nil, viaDomain, 404, "没有找到"},
	} {
		if w := webCall(t, h, c.method, "/api/v1/"+c.path, c.body, c.via); w.Code != c.code || !strings.Contains(w.Body.String(), c.say) {
			t.Errorf("%s %s %v: %d %s", c.method, c.path, c.body, w.Code, w.Body)
		}
	}
	if w := webCall(t, h, "GET", "/api/v1/timeline?topic=thr_gone", nil, viaDomain); w.Code != 404 {
		t.Error(w.Code, w.Body)
	}
	for _, path := range []string{"threads", "threads/" + string(a)} {
		if w := webCall(t, h, "GET", "/api/v1/"+path, nil, viaDomain); w.Code != 200 || !strings.Contains(w.Body.String(), `"topic"`) {
			t.Error(path, w.Code, w.Body)
		}
		if w := webCall(t, h, "GET", "/api/v1/"+path, nil, noOwner); w.Code != 200 || strings.Contains(w.Body.String(), `"topic"`) {
			t.Error(path, w.Code, w.Body)
		}
	}
	first := puts(t, h, "DELETE", at(b), nil)
	puts(t, h, "PUT", at(b), map[string]any{"with": a})
	if w := webCall(t, h, "POST", "/api/v1/topics/changes/"+first.Change+"/undo", nil, viaDomain); w.Code != 409 || !strings.Contains(w.Body.String(), "又改过") {
		t.Error(w.Code, w.Body)
	}
}

// What was handed over in one sentence is still about different things.
func TestWhatIsHandedOverIsNotOneMatter(t *testing.T) {
	d := newOpenDesk(t)
	titles := []string{"写一页说明", "核对发布清单", "整理值班手册"}
	for _, title := range titles {
		addMission(t, d.h, title)
	}
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	begun := []domain.ThreadID{id}
	for cmd := d.carries(); ; cmd = d.carries() {
		begun = append(begun, threadOf(t, d.h, cmd))
		if d.finishes(cmd, "好了。"); len(begun) == 4 {
			break
		}
	}
	for _, tid := range begun[1:] {
		if o := originIn(t, d.h, tid); o.From != id {
			t.Fatalf("%+v", o)
		}
	}
	topics, err := topicsOf(t.Context(), d.h, begun...)
	if err != nil || len(topics) != 0 {
		t.Fatalf("%+v %v", topics, err)
	}
}

// A look back tells of a matter once, with what came of each of its conversations.
func TestLookingBackGoesByMatters(t *testing.T) {
	h, mac := ownerDesk(t)
	today := map[string]any{"from": h.now().Local().Format(time.DateOnly)}
	a := chat(t, h, "整理手册", withCC(nil)).ThreadID
	mac.answers(mac.dispatched(1), "手册整理好了，差两个电话。")
	b := opened(t, h, mac, 2, "核对联系人", a)
	opened(t, h, mac, 3, "写周报", "")
	tr := scheduled(t, h, "interval", "1h")
	for i := range 2 {
		pressed(t, h, tr.ID)
		mac.answers(mac.dispatched(4+i), "服务都正常。")
	}
	if got := topicsInList(t, h, ""); !strings.Contains(got, "(巡检·2) 写周报 ") || strings.Count(got, "(巡检·2)") != 2 {
		t.Fatal(got)
	}
	asked := chat(t, h, "随便问问", withCC(nil))
	cmd := mac.dispatched(6)
	_, rows := looksBack(t, h, cmd, today)
	if len(rows) != 3 {
		t.Fatalf("%v", rows)
	}
	book := matter(t, rows, "整理手册")
	if others, _ := json.Marshal(book["same_matter"]); book["thread_id"] != string(b) || !strings.Contains(string(others), string(a)) || !strings.Contains(string(others), "差两个电话") || !strings.Contains(string(others), "回答完了") {
		t.Fatalf("%v", book)
	}
	if runs := matter(t, rows, "巡检"); !strings.Contains(runs["scheduled"].(string), "跑了 2 次") || runs["same_matter"] != nil {
		t.Fatalf("%v", runs)
	}
	list, _ := h.store.ListThreads(t.Context(), 20)
	run := list[slices.IndexFunc(list, func(th domain.Thread) bool { return strings.Contains(th.Title, "巡检") })].ID
	merged := puts(t, h, "POST", "topics/"+string(a)+"/merge", map[string]any{"into": run})
	if _, rows = looksBack(t, h, cmd, today); len(rows) != 2 {
		t.Fatalf("%v", rows)
	}
	if others, _ := matter(t, rows, "巡检")["same_matter"].([]any); len(others) != 2 { // not the other run
		t.Fatalf("%v", rows)
	}
	puts(t, h, "POST", "topics/changes/"+merged.Change+"/undo", nil)
	if w := webCall(t, h, "PATCH", "/api/v1/threads/"+string(merged.Topic.ID), map[string]any{"title": "看看服务"}, viaDomain); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if got := topicsInList(t, h, ""); strings.Count(got, "(看看服务·2)") != 2 {
		t.Fatal(got)
	}
	puts(t, h, "DELETE", "threads/"+string(b)+"/topic", nil)
	if _, rows = looksBack(t, h, cmd, today); len(rows) != 4 || matter(t, rows, "整理手册")["same_matter"] != nil {
		t.Fatalf("%v", rows)
	}
	mac.answers(cmd, "好。")

	// A new conversation still hears how each of the others stands.
	puts(t, h, "PUT", "threads/"+string(b)+"/topic", map[string]any{"with": a})
	heard := lately(t.Context(), h, mustThread(t, h, asked.ThreadID), latelyLimit)
	for _, want := range []string{"整理手册」 回答完了：手册整理好了，差两个电话。（thread_id " + string(a), "核对联系人」 回答完了：核对联系人，好了。（thread_id " + string(b)} {
		if !strings.Contains(heard, want) {
			t.Fatalf("no %q in\n%s", want, heard)
		}
	}

	// The goal is named beside the matter.
	if ok, err := h.store.LinkMissionThread(t.Context(), addMission(t, h, "换届交接"), b); err != nil || !ok {
		t.Fatal(ok, err)
	}
	chat(t, h, "再问问", withCC(nil))
	if _, rows = looksBack(t, h, mac.dispatched(7), today); matter(t, rows, "整理手册")["goal"] != "换届交接" {
		t.Fatalf("%v", rows)
	}
}

// Nothing of a matter that failed, still goes on or waits for him is left out, how
// many conversations it may have. What came to its end is counted.
func TestLookingBackLeavesOutNothingUnfinished(t *testing.T) {
	h, mac := ownerDesk(t)
	broke := chat(t, h, "整理手册", withCC(nil)).ThreadID
	mac.fails(mac.dispatched(1), domain.ErrProtocol, "exit 1")
	waits := chat(t, h, "要批准的", withCC(nil)).ThreadID
	mac.asksLate(mac.dispatched(2).SessionID, "apr_1")
	list := []domain.ThreadID{broke, waits}
	for i := 3; i <= 9; i++ {
		list = append(list, chat(t, h, fmt.Sprintf("第%d条", i), withCC(nil)).ThreadID)
		mac.answers(mac.dispatched(i), "好了。")
	}
	chat(t, h, "随便问问", withCC(nil))
	for _, id := range list[1:] {
		puts(t, h, "PUT", "threads/"+string(id)+"/topic", map[string]any{"with": broke})
	}
	out, rows := looksBack(t, h, mac.dispatched(10), map[string]any{"from": h.now().Local().Format(time.DateOnly)})
	if len(rows) != 1 || out["also_waiting_for_him"] != nil {
		t.Fatalf("%v and besides %v", rows, out["also_waiting_for_him"])
	}
	others, _ := rows[0]["same_matter"].([]any)
	if len(others) != 5 || rows[0]["same_matter_left_out"] != "同一件事还有 3 条更早的对话没有列出，都已经结束" {
		t.Fatalf("%d of them and %v", len(others), rows[0]["same_matter_left_out"])
	}
	first, second := others[0].(map[string]any), others[1].(map[string]any)
	if first["thread_id"] != string(broke) || first["state"] != "等你" || !strings.Contains(fmt.Sprint(first["why"]), "exit 1") || second["thread_id"] != string(waits) || second["state"] != "等你" {
		t.Errorf("%v\n%v", first, second)
	}
}

// A matter is small talk only if all of it is. One that began so may belong to more by
// now, as what came out of it does.
func TestAMatterThatBeganWithSmallTalk(t *testing.T) {
	h, mac := ownerDesk(t)
	talk := chat(t, h, "今天好累", withCC(nil)).ThreadID
	mac.answers(mac.dispatched(1), "歇会儿。")
	book := opened(t, h, mac, 2, "整理手册", talk)
	chat(t, h, "随便问问", withCC(nil))
	cmd, today := mac.dispatched(3), map[string]any{"from": h.now().Local().Format(time.DateOnly)}
	if err := h.store.SaveRoute(t.Context(), store.Route{ID: "rte_talk", At: h.now(), Channel: "web", Message: "x", By: "jev", Choice: decide.Chat, ThreadID: talk}); err != nil {
		t.Fatal(err)
	}
	if _, rows := looksBack(t, h, cmd, today); len(rows) != 1 || rows[0]["about"] != nil {
		t.Fatalf("%v", rows)
	}
	puts(t, h, "DELETE", "threads/"+string(book)+"/topic", nil)
	if _, rows := looksBack(t, h, cmd, today); len(rows) != 2 || matter(t, rows, "今天好累")["about"] != "闲聊" || matter(t, rows, "整理手册")["about"] != nil {
		t.Fatalf("%v", rows)
	}
}

// What he said is told to a new conversation though a schedule was the last to speak in
// the same matter. What he said to the schedule itself is not, as before.
func TestAMatterIsNotJudgedByOneOfItsConversations(t *testing.T) {
	h, mac := ownerDesk(t)
	a := chat(t, h, "整理手册", withCC(nil)).ThreadID
	mac.answers(mac.dispatched(1), "好了。")
	tr := scheduled(t, h, "interval", "1h")
	pressed(t, h, tr.ID)
	mac.answers(mac.dispatched(2), "服务都正常。")
	list, _ := h.store.ListThreads(t.Context(), 20)
	run := list[slices.IndexFunc(list, func(th domain.Thread) bool { return strings.Contains(th.Title, "巡检") })].ID
	puts(t, h, "PUT", "threads/"+string(a)+"/topic", map[string]any{"with": run})
	chat(t, h, "磁盘也看一眼", withCC(map[string]string{"thread_id": string(run)}))
	mac.answers(mac.dispatched(3), "磁盘还有一半。")
	fresh := chat(t, h, "随便问问", withCC(nil))
	if heard := lately(t.Context(), h, mustThread(t, h, fresh.ThreadID), latelyLimit); !strings.Contains(heard, "整理手册") || strings.Contains(heard, "磁盘") {
		t.Errorf("he hears\n%s", heard)
	}
}

// A schedule that ran for a matter does not give it another name.
func TestAMatterIsNotCalledByItsSchedule(t *testing.T) {
	h, mac := ownerDesk(t)
	a := chat(t, h, "整理手册", withCC(nil)).ThreadID
	mac.answers(mac.dispatched(1), "好了。")
	pressed(t, h, scheduled(t, h, "interval", "1h").ID)
	mac.answers(mac.dispatched(2), "服务都正常。")
	chat(t, h, "随便问问", withCC(nil))
	cmd, today := mac.dispatched(3), map[string]any{"from": h.now().Local().Format(time.DateOnly)}
	_, rows := looksBack(t, h, cmd, today)
	alone := matter(t, rows, "巡检")
	if len(rows) != 2 || !strings.Contains(fmt.Sprint(alone["scheduled"]), "「巡检」") {
		t.Fatalf("%v", rows)
	}
	run := alone["thread_id"].(string)
	puts(t, h, "PUT", "threads/"+run+"/topic", map[string]any{"with": a})
	if _, rows = looksBack(t, h, cmd, today); len(rows) != 1 || rows[0]["title"] != "整理手册" || rows[0]["thread_id"] != run || rows[0]["scheduled"] != alone["scheduled"] {
		t.Errorf("%v", rows)
	}
}

// While a goal goes on, each of its conversations is told by how it stands itself. Once
// the goal is over, they all are.
func TestLookingBackTellsTheConversationsOfAGoalApart(t *testing.T) {
	h, mac := ownerDesk(t)
	mid := newGoal(t, h, "登录页上线", viaDomain)
	today := map[string]any{"from": h.now().Local().Format(time.DateOnly)}
	for i := 1; i <= 9; i++ {
		if code, body := tellGoal(t, h, mid, map[string]any{"instruction": fmt.Sprintf("第%d步", i), "harness": "cc"}, viaDomain); code != 200 {
			t.Fatal(code, body)
		}
		if cmd := mac.dispatched(i); i == 9 {
			mac.works(cmd, "cli-9")
		} else if i == 2 {
			mac.fails(cmd, domain.ErrProtocol, "exit 1")
		} else if i == 3 {
			mac.fails(cmd, domain.ErrRateLimit, "429")
		} else {
			mac.answers(cmd, "好了。")
		}
	}
	chat(t, h, "随便问问", withCC(nil))
	_, rows := looksBack(t, h, mac.dispatched(10), today)
	goal := matter(t, rows, "登录页上线")
	others, _ := json.Marshal(goal["same_matter"])
	if goal["state"] != "正在做" || goal["same_matter_left_out"] == nil || strings.Contains(string(others), "正在做") || !strings.Contains(string(others), "exit 1") || strings.Count(string(others), "回答完了") != 3 || !strings.Contains(string(others), "已中断") {
		t.Fatalf("%v %v\n%s", goal["state"], goal["same_matter_left_out"], others)
	}

	if err := h.store.UpdateMissionStatus(t.Context(), mid, domain.MissionCompleted); err != nil {
		t.Fatal(err)
	}
	chat(t, h, "再问问", withCC(nil))
	_, rows = looksBack(t, h, mac.dispatched(11), today)
	goal = matter(t, rows, "登录页上线")
	if others, _ = json.Marshal(goal["same_matter"]); goal["state"] != "刚完成" || strings.Count(string(others), "刚完成") != 5 {
		t.Fatalf("%v\n%s", goal["state"], others)
	}
}

// A topic can contain conversations outside the visible timeline page. Only the
// owner's most recent page should expose the IDs needed for its task list.
func TestTopicTaskMembership(t *testing.T) {
	h, mac := ownerDesk(t)
	a := opened(t, h, mac, 1, "第一段", "")
	b := opened(t, h, mac, 2, "第二段", a)
	other := opened(t, h, mac, 3, "另一个项目", "")
	var mid domain.MissionID
	for _, id := range []domain.ThreadID{a, other} {
		w := webCall(t, h, "POST", "/api/v1/missions", map[string]string{"title": "核对预算", "goal": "各自核对", "thread_id": string(id)}, viaDomain)
		var out struct{ Mission domain.Mission }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Mission.ID == "" {
			t.Fatal(w.Code, w.Body)
		}
		if id == a {
			mid = out.Mission.ID
		}
	}
	const path = "/api/v1/timeline"
	topic := path + "?limit=1&topic=" + string(b)
	read := func(url string) []byte {
		t.Helper()
		w := webCall(t, h, "GET", url, nil, viaDomain)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	var page struct {
		Before  string
		Members struct {
			Threads  []domain.ThreadID
			Missions []domain.MissionID
		} `json:"task_scope"`
	}
	if err := json.Unmarshal(read(topic), &page); err != nil || page.Before == "" || !slices.Equal(page.Members.Threads, []domain.ThreadID{a, b}) || !slices.Equal(page.Members.Missions, []domain.MissionID{mid}) {
		t.Fatalf("expected both conversations and only their own mission: %+v (%v)", page, err)
	}
	for _, url := range []string{path, topic + "&before=" + page.Before} {
		if strings.Contains(string(read(url)), `"task_scope"`) {
			t.Fatal("unexpected membership in", url)
		}
	}
	if w := webCall(t, h, "GET", topic, nil, noOwner); w.Code != 403 || strings.Contains(w.Body.String(), string(mid)) {
		t.Fatal(w.Code, w.Body)
	}
}
