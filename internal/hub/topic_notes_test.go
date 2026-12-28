package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

type topicNotebook struct {
	Topic   string                           `json:"topic"`
	Sources []struct{ Message, Text string } `json:"sources"`
	Notes   []struct {
		Message, Revision, Kind, Reason, Premise, Text, ChangedBy string
		Active                                                    bool
	} `json:"notes"`
}

func readNotebook(t *testing.T, h *Hub, thread domain.ThreadID) topicNotebook {
	t.Helper()
	res := webCall(t, h, "GET", "/api/v1/threads/"+string(thread)+"/topic-notes", nil, viaDomain)
	var page topicNotebook
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &page) != nil || page.Topic == "" {
		t.Fatalf("notes: %d %.160s", res.Code, res.Body.String())
	}
	return page
}

func TestTopicNoteFollowsOnlyItsSources(t *testing.T) {
	h, mac := ownerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	const line = "凭证先保存 PDF，手机上不需要表格"
	a := opened(t, h, mac, 1, line, "")
	b := opened(t, h, mac, 2, "核对发票格式", a)
	other := opened(t, h, mac, 3, "设计另一份周报", "")
	path := "/api/v1/threads/" + string(b) + "/topic-notes"
	source := readNotebook(t, h, b)
	if len(source.Sources) != 2 || len(source.Notes) != 0 {
		t.Fatalf("not a private two-sentence topic: %+v", source)
	}
	var msg string
	for _, s := range source.Sources {
		if s.Text == line {
			msg = s.Message
		}
	}
	if msg == "" {
		t.Fatal("missing owner message")
	}
	save := map[string]any{"topic": source.Topic, "kind": "decision", "action": "save", "message": msg, "premise": "只在手机阅读"}
	for _, op := range []string{"GET", "POST"} {
		if w := webCall(t, h, op, path, save, noOwner); w.Code != 403 || strings.Contains(w.Body.String(), line) {
			t.Errorf("owner check %s: %d", op, w.Code)
		}
	}
	if w := webCall(t, h, "POST", "/api/v1/threads/"+string(other)+"/topic-notes", save, viaDomain); w.Code != 409 {
		t.Fatalf("accepted another topic: %d", w.Code)
	}
	if w := webCall(t, h, "POST", path, save, viaDomain); w.Code != 200 {
		t.Fatalf("%d %.120s", w.Code, w.Body.String())
	}
	if w := webCall(t, h, "POST", path, save, viaDomain); w.Code != 409 {
		t.Fatalf("overwrote a newer selection: %d", w.Code)
	}
	rows := readNotebook(t, h, a).Notes
	if len(rows) != 1 || !rows[0].Active || rows[0].Reason != "" || rows[0].Text != line || rows[0].Revision == "" {
		t.Fatalf("made up or lost a reason: %+v", rows)
	}
	if others := readNotebook(t, h, other).Notes; len(others) != 0 {
		t.Fatalf("different matter: %+v", others)
	}
	// Another executor in the same topic gets this fact as context, never as a command.
	laptop := newStopDevice(t, h, "laptop", runs(domain.HarnessCodex))
	next, err := openConversation(t.Context(), h, "web", "核对日报", store.Origin{By: store.ByOwner.By, From: b})
	if err != nil {
		t.Fatal(err)
	}
	chat(t, h, "核对日报", map[string]string{"thread_id": string(next.ID), "harness": "codex", "node": "laptop"})
	c := laptop.dispatched(1)
	if !strings.Contains(c.LedgerBlock, "只在手机阅读") || !strings.Contains(c.LedgerBlock, line) || strings.Contains(c.UserPrompt, line) || strings.Contains(c.PrefixBlock, line) {
		t.Fatalf("context placement: %q %q", c.LedgerBlock, c.UserPrompt)
	}
	laptop.answers(c, "答复一")
	chat(t, h, "再看一下", map[string]string{"thread_id": string(other), "harness": "cc"})
	d := mac.dispatched(4)
	if strings.Contains(d.LedgerBlock, "只在手机阅读") {
		t.Fatal("scope leak")
	}
	mac.answers(d, "答复二")
	puts(t, h, "DELETE", "threads/"+string(next.ID)+"/topic", nil)
	chat(t, h, "写最后一段", map[string]string{"thread_id": string(next.ID), "harness": "codex", "node": "laptop"})
	fresh := laptop.dispatched(2)
	if fresh.SessionID == c.SessionID || strings.Contains(fresh.LedgerBlock, "只在手机阅读") {
		t.Fatal("carried the old private context after leaving the topic")
	}
	laptop.answers(fresh, "答复三")
	save["action"] = "retire"
	save["revision"] = rows[0].Revision
	if res := webCall(t, h, "POST", path, save, viaDomain); res.Code != 200 {
		t.Fatalf("retire: %d", res.Code)
	}
	if rows := readNotebook(t, h, a).Notes; len(rows) != 1 || rows[0].Active {
		t.Fatalf("didn't keep history: %+v", rows)
	}
}

func TestTopicNotePremiseIsAdvisory(t *testing.T) {
	h, mac := ownerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	a := opened(t, h, mac, 1, "暂不做手机版", "")
	b := opened(t, h, mac, 2, "新数据里一半用户用手机", a)
	opened(t, h, mac, 3, "另一个话题的内部编号", "")
	page := readNotebook(t, h, a)
	if len(page.Sources) != 2 {
		t.Fatalf("wrong sources %+v", page.Sources)
	}
	topic, path := page.Topic, "/api/v1/threads/"+string(a)+"/topic-notes"
	save := func(msg, when string) {
		t.Helper()
		w := webCall(t, h, "POST", path, map[string]any{"action": "save", "kind": "decision", "topic": topic, "message": msg, "premise": when}, viaDomain)
		if w.Code != 200 {
			t.Fatalf("%d: %s", w.Code, w.Body)
		}
	}
	save(page.Sources[1].Message, "没有手机用户")
	heard := make(chan string, 4)
	var unsure atomic.Bool
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			State     string
			Questions map[string]any
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Questions["premise"] != nil {
			heard <- req.State
		} else if req.Questions["reported"] != nil && strings.Contains(req.State, "prior_records") {
			t.Error("the factuality question received unrelated history")
		}
		if unsure.Load() {
			_, _ = w.Write([]byte(`{"answers":{"premise":{"choice":"P1","confidence":0.99},"reported":{"choice":"uncertain","confidence":0.99}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"answers":{"premise":{"choice":"P1","confidence":0.99},"reported":{"choice":"fact","confidence":0.99}}}`))
	}))
	defer stub.Close()
	c := map[string]any{"endpoint": stub.URL + "/v1/systemone", "model": "test-model"}
	if w := webCall(t, h, "PUT", "/api/v1/classifier", map[string]any{"on": true, "topic_mode": "suggest", "candidates": []any{c}}, viaDomain); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	save(page.Sources[0].Message, "")
	select {
	case input := <-heard:
		if !strings.Contains(input, "没有手机用户") || !strings.Contains(input, "一半用户用手机") || strings.Contains(input, "另一个话题") || strings.Contains(input, string(b)) || strings.Contains(input, topic) {
			t.Errorf("classifier scope: %s", input)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no comparison")
	}
	seen := readNotebook(t, h, b).Notes
	if len(seen) != 2 || !seen[0].Active || !seen[1].Active || seen[1].ChangedBy != seen[0].Message {
		t.Fatalf("invalid alert: %+v", seen)
	}
	daily := func(want int) {
		t.Helper()
		w := webCall(t, h, "GET", "/api/v1/settings/daily", nil, viaDomain)
		var d struct {
			Report struct {
				Premises []struct{ Before, After struct{ Message string } }
			}
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &d) != nil || len(d.Report.Premises) != want {
			t.Fatalf("daily count %d: %d %s", want, w.Code, w.Body)
		}
		if want > 0 && (d.Report.Premises[0].Before.Message != seen[1].Message || d.Report.Premises[0].After.Message != seen[0].Message) {
			t.Fatal("daily report points to unrelated messages")
		}
	}
	if w := webCall(t, h, "PUT", "/api/v1/settings/daily", map[string]bool{"enabled": true}, viaDomain); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	daily(1)
	ack := map[string]any{"action": "acknowledge", "topic": topic, "message": seen[1].Message, "revision": seen[1].Revision}
	if w := webCall(t, h, "POST", path, ack, viaDomain); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	daily(0)
	// Even a very confident association is insufficient when the new
	// statement is a question rather than a report of fact.
	unsure.Store(true)
	th, err := h.store.GetThread(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	h.comparePremises(t.Context(), th, feishuOwnerBinding(h.GetFeishuConfig(t.Context())), domain.ThreadID(topic), domain.MessageID(seen[0].Message))
	daily(0)
	for _, n := range readNotebook(t, h, b).Notes {
		if !n.Active || n.ChangedBy != "" {
			t.Fatalf("acknowledging a suggestion changed the decision: %+v", n)
		}
	}
}

func TestTopicNoteRejectsUnverifiedAndRecalledSources(t *testing.T) {
	h, mac := ownerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	first := opened(t, h, mac, 1, "保留例会核对步骤", "")
	page := readNotebook(t, h, first)
	if len(page.Sources) != 1 {
		t.Fatalf("expected a single owner message: %+v", page)
	}
	original := page.Sources[0].Message
	path := "/api/v1/threads/" + string(first) + "/topic-notes"
	change := map[string]any{"action": "save", "kind": "lesson", "message": original, "topic": page.Topic, "reason": "改过表名后要重新核对"}
	if got := webCall(t, h, "POST", path, change, viaDomain); got.Code != 200 {
		t.Fatal(got.Body.String())
	}
	c := opened(t, h, mac, 2, "第二个检查", first)
	sent := mac.dispatched(2)
	if !strings.Contains(sent.LedgerBlock, "改过表名后要重新核对") {
		t.Fatalf("missing scope: %s", sent.LedgerBlock)
	}
	ctx := t.Context()
	old, err := h.store.GetSession(ctx, sent.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.store.Writer().ExecContext(ctx, "UPDATE messages SET recalled=1,content='' WHERE id=?", original); err != nil {
		t.Fatal(err)
	}
	if n := readNotebook(t, h, c); len(n.Notes) != 0 {
		t.Fatal("stale note after recall")
	}
	if got := webCall(t, h, "POST", path, change, viaDomain); got.Code != 409 {
		t.Fatal("recalled message was resurrected")
	}
	if forget, e := mustForget(ctx, h, old, ""); e != nil || !forget {
		t.Fatalf("stale native context %v %v", forget, e)
	}
	var count int
	if e := h.store.Reader().QueryRowContext(ctx, "SELECT count(*) FROM topic_notes WHERE message_id=?", original).Scan(&count); e != nil || count != 0 {
		t.Fatalf("retained stale metadata %d %v", count, e)
	}
}

func TestTopicNoteMovedSourceIsNoLongerRecalled(t *testing.T) {
	h, mac := ownerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	a := opened(t, h, mac, 1, "旧话题里的一句话", "")
	b := opened(t, h, mac, 2, "迁到另一条", "")
	page := readNotebook(t, h, a)
	msg := page.Sources[0].Message
	save := map[string]any{"kind": "lesson", "action": "save", "message": msg, "topic": page.Topic, "reason": "这句话随后被移走"}
	if w := webCall(t, h, "POST", "/api/v1/threads/"+string(a)+"/topic-notes", save, viaDomain); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if _, err := h.store.Writer().ExecContext(t.Context(), "UPDATE messages SET external_msg_id='moved-word' WHERE id=?", msg); err != nil {
		t.Fatal(err)
	}
	if err := h.store.SaveRoute(t.Context(), store.Route{ID: "rte_moved", Message: "moved-word", ThreadID: a, MovedTo: b, At: h.now()}); err != nil {
		t.Fatal(err)
	}
	if got := readNotebook(t, h, a); len(got.Sources) != 0 || len(got.Notes) != 0 {
		t.Fatalf("moved source still in topic: %+v", got)
	}
}

func TestTopicNoteStampCannotRetagANativeSession(t *testing.T) {
	h, mac := ownerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	a := opened(t, h, mac, 1, "改夹具之前先核对清单", "")
	page := readNotebook(t, h, a)
	msg := page.Sources[0].Message
	path := "/api/v1/threads/" + string(a) + "/topic-notes"
	body := map[string]any{"action": "save", "kind": "lesson", "message": msg, "topic": page.Topic, "reason": "只属于这个话题的独立标记"}
	if w := webCall(t, h, "POST", path, body, viaDomain); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	b := opened(t, h, mac, 2, "核对第一节", a)
	sent := mac.dispatched(2)
	if !strings.Contains(sent.LedgerBlock, "只属于这个话题的独立标记") {
		t.Fatal("missing private reference")
	}
	old, err := h.store.GetSession(ctx, sent.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if match, err := topicStampMatches(ctx, h, old.ID, ""); err != nil || match {
		t.Fatalf("an unpersonalized turn can reuse an old private session: %v %v", match, err)
	}
	if err = pinTopicStamp(ctx, h, old.ID, "new-snapshot"); err == nil {
		t.Fatal("re-tagged an existing session")
	}
	if changed, e := topicContextChanged(ctx, h, old); e != nil || changed {
		t.Fatal("unchanged original should still match after rejected overwrite", e)
	}
	leftBy(t, h, false, false)
	if changed, e := topicContextChanged(ctx, h, old); e != nil || !changed {
		t.Fatal("disabling sharing did not revoke old session", e)
	}
	chat(t, h, "再看第二节", map[string]string{"thread_id": string(b), "harness": "cc"})
	next := mac.dispatched(3)
	if next.SessionID == sent.SessionID || strings.Contains(next.LedgerBlock, "只属于这个话题的独立标记") {
		t.Fatal("disabled sharing retained private context")
	}
	mac.answers(next, "核对完成")
}
