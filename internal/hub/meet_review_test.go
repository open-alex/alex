package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func TestMeetReviewIsSeparateFromTheProfile(t *testing.T) {
	f := newMeeting(t)
	const old = "配合时提供两种方案。"
	if w := webCall(t, f.h, "PUT", "/api/v1/settings", map[string]any{"revision": "new", "preferences": old, "on": true}, nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	before := f.profile()
	m, writer := f.writes()
	if !m.Again || !strings.Contains(writer.UserPrompt, "story") {
		t.Fatal("missing portrait instruction")
	}
	const proposed = "我更喜欢先听结论，再看细节。"
	const edit = "这句仅在试写时出现，后续不能带上。"
	const fact = "建议先给个人判断"
	message := map[string]any{"action": "draft", "story": proposed, "lines": []map[string]any{
		{"section": "working", "text": fact, "replaces": old, "basis": []map[string]string{{"quote": "先说结论", "device": "desk"}, {"quote": "没有这句"}}},
	}}
	if got := f.tool(f.desk, writer, protocol.MeetTool, message); !got.Allowed {
		t.Fatal(got.Reason)
	}
	f.desk.answers(writer, "请看草稿。")
	draft := f.reaches(meetDraft)
	if draft.DraftID == "" || draft.Story != proposed || len(draft.Draft) != 1 || len(draft.Draft[0].Basis) != 1 {
		t.Fatalf("unexpected draft: %+v", draft)
	}
	f.press(409, map[string]any{"action": "skip", "thread_id": m.Thread, "draft_id": "old"})
	done := f.press(200, map[string]any{"action": "skip", "thread_id": m.Thread, "draft_id": draft.DraftID, "story": edit, "out": []string{fact}})
	if done.State != meetSkipped || len(done.Draft) != 0 || done.Story != "" || len(done.Devices) > 0 || f.profile() != before || len(keptBefore(f.h.profileVersions())) != 0 {
		t.Fatalf("skip modified personal settings or left a live card: %+v", done)
	}
	summary, ok := meetingHistoryFor(t.Context(), f.h, m.Thread)
	if !ok || summary.State != meetSkipped || summary.Thread != m.Thread || len(summary.Devices) == 0 || summary.Devices[0].Thread == "" || summary.Devices[0].Report != "" {
		t.Fatalf("lost summary or copied report: %+v", summary)
	}
	url := "/api/v1/settings/meet?review=" + string(m.Thread)
	list := "/api/v1/settings/meet?history=1"
	for _, path := range []string{url, list} {
		if w := webCall(t, f.h, "GET", path, nil, notThePage); w.Code != http.StatusForbidden {
			t.Fatalf("readable off the owner page: %d", w.Code)
		}
	}
	clear := map[string]any{"action": "clear_review", "thread_id": m.Thread}
	if w := webCall(t, f.h, "POST", "/api/v1/settings/meet", clear, notThePage); w.Code != http.StatusForbidden {
		t.Fatalf("cleared off the owner page: %d", w.Code)
	}
	f.h = New(f.h.store, f.h.vault, f.h.cfg)
	w := webCall(t, f.h, "GET", url, nil, nil)
	var saved meetReview
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &saved) != nil || saved.Story != proposed || saved.Edited != edit || len(saved.Draft) != 1 || len(saved.Draft[0].Basis) != 1 || saved.Draft[0].Basis[0].Quote != "先说结论" || saved.Draft[0].Replaces != old {
		t.Fatalf("wrong review: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), `"report":`) {
		t.Fatal("raw device report copied into history")
	}
	index := webCall(t, f.h, "GET", list, nil, nil)
	if index.Code != 200 || !strings.Contains(index.Body.String(), string(m.Thread)) {
		t.Fatal(index.Body)
	}
	next := f.press(200, map[string]any{"action": "begin"})
	if next.Thread == m.Thread {
		t.Fatal("old meeting reopened")
	}
	for _, content := range []string{edit, proposed, fact} {
		for where, s := range map[string]string{"index": index.Body.String(), "profile": f.h.ownerProfile(), "original chat": openThread(t, f.h, m.Thread).said(), "writer": writingWordsFor(f.h, next.meeting)} {
			if strings.Contains(s, content) {
				t.Errorf("%s contains unapproved proposal %q", where, content)
			}
		}
	}
	f.press(409, map[string]any{"action": "save", "thread_id": m.Thread, "draft_id": draft.DraftID, "story": edit})
	for range 2 {
		f.press(200, clear)
	}
	if raw, err := f.h.store.GetSystemState(t.Context(), meetKey); err != nil || strings.Contains(raw, fact) {
		t.Fatal("cleared draft remained in the live meeting")
	}
	if _, ok := meetingHistoryFor(t.Context(), f.h, m.Thread); ok {
		t.Fatal("cleared metadata still visible")
	}
	if w := webCall(t, f.h, "GET", url, nil, nil); w.Code != http.StatusNotFound {
		t.Fatal(w.Code)
	}
	if f.profile() != before || f.look().Thread != next.Thread || !strings.Contains(openThread(t, f.h, m.Thread).said(), "叫我小林") {
		t.Fatal("clearing history affected unrelated data")
	}
}

func TestMeetReviewAdoptsOnlyConfirmedText(t *testing.T) {
	f := newMeeting(t)
	m, writer := f.writes()
	const proposal = "我希望结论先行。"
	const approved = "我在做产品交付。\n\n请把风险写在开头。"
	const origin = "先说结论"
	rows := []map[string]any{{"section": "working", "text": origin}}
	if got := f.tool(f.desk, writer, protocol.MeetTool, map[string]any{"action": "draft", "lines": rows, "story": "password=auTJ2atw492XA7"}); got.Allowed {
		t.Fatal("secret reached draft")
	}
	if got := f.tool(f.desk, writer, protocol.MeetTool, map[string]any{"action": "draft", "lines": rows, "story": proposal}); !got.Allowed {
		t.Fatal(got.Reason)
	}
	f.desk.answers(writer, "请看草稿")
	current := f.reaches(meetDraft)
	f.press(409, map[string]any{"action": "save", "thread_id": "other", "story": approved})
	f.press(200, map[string]any{"action": "save", "thread_id": m.Thread, "draft_id": current.DraftID, "story": approved, "lines": rows})
	if p := f.profile(); p.Preferences != approved || !p.On {
		t.Fatalf("wrong profile %+v", p)
	}
	if text := f.h.ownerProfile(); !strings.Contains(text, approved) || strings.Contains(text, proposal) || strings.Contains(text, origin) {
		t.Fatal(text)
	}
	f.press(409, map[string]any{"action": "save", "thread_id": m.Thread, "story": proposal})
	if v, ok := meetingHistoryFor(t.Context(), f.h, m.Thread); !ok || v.State != meetDone {
		t.Fatal("missing saved state")
	}
	off := f.profile()
	off.On = false
	if w := webCall(t, f.h, "PUT", "/api/v1/settings", off, nil); w.Code != 200 || f.h.ownerProfile() != "" {
		t.Fatal("disabled profile remained active")
	}
	if f.profile().Preferences != approved {
		t.Fatal("profile changed on disable")
	}
}

func TestMeetReviewRejectsStaleAndUnknownDrafts(t *testing.T) {
	f := newMeeting(t)
	m, writer := f.writes()
	if got := f.tool(f.desk, writer, protocol.MeetTool, map[string]any{"action": "draft", "lines": []draftLine{{Section: "working", Text: "先说结论"}}}); !got.Allowed {
		t.Fatal(got.Reason)
	}
	f.desk.answers(writer, "请看草稿")
	current := f.reaches(meetDraft)
	if w := webCall(t, f.h, "PUT", "/api/v1/settings", map[string]any{"revision": "new", "preferences": "新的设置"}, nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	f.press(400, map[string]any{"action": "save", "thread_id": m.Thread, "draft_id": current.DraftID, "story": "先说结论"})
	if f.profile().Preferences != "新的设置" {
		t.Fatal("stale proposal overwrote the current profile")
	}
	if _, ok := meetingHistoryFor(t.Context(), f.h, m.Thread); ok {
		t.Fatal("rejected save recorded as success")
	}
	if _, ok := meetingHistoryFor(t.Context(), f.h, domain.ThreadID("old")); ok {
		t.Fatal("fabricated review")
	}
}
