package hub

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

const learningPath = "/api/v1/settings/knowledge/learning"

// learns answers for the model that reads his messages. What it is told to forget soon
// (临时) is nothing to keep, and what takes back something known replaces it.
func learns(t *testing.T, h *Hub) *scribe {
	t.Helper()
	return newScribe(t, h, func(material string) []knowledgeNote {
		var in struct {
			Said, Report string
			Known        []knownPoint
		}
		if err := json.Unmarshal([]byte(material), &in); err != nil {
			t.Error(err)
		}
		text := in.Said + in.Report
		if strings.HasPrefix(text, "临时") {
			return nil
		}
		n := knowledgeNote{Kind: "requirement", Title: aboutIn(text), Text: "写明：" + text, Words: []string{"invoice"}, From: text}
		switch {
		case in.Report != "":
			n.Kind = "pitfall"
		case strings.Contains(text, "以后回答"):
			n.Kind = "preference"
		case len(in.Known) > 0:
			n.Over = in.Known[0].Number
		}
		return []knowledgeNote{n}
	})
}

// aboutIn stands for a title that a model gives.
func aboutIn(text string) string {
	for _, about := range []string{"发票", "结算凭证", "回答", "故障"} {
		if strings.Contains(text, about) {
			return about + "的约定"
		}
	}
	return "其他约定"
}

func learningPage(t *testing.T, h *Hub, change any) learningView {
	t.Helper()
	method := "GET"
	if change != nil {
		method = "POST"
	}
	w := webCall(t, h, method, learningPath, change, viaDomain)
	var page learningView
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil {
		t.Fatalf("learning page %d: %.240s", w.Code, w.Body)
	}
	return page
}
func TestLearnProjectRequirements(t *testing.T) {
	h, mac := ownerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	const words = "项目里的发票默认导出为PDF"
	a := opened(t, h, mac, 1, words, "")
	b := opened(t, h, mac, 2, "临时核对发票格式", "")
	other := opened(t, h, mac, 3, "临时核对发票格式", "")
	if _, err := h.store.CreateProjectFor(ctx, "报账", []domain.ThreadID{a, b}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.CreateProjectFor(ctx, "其他", []domain.ThreadID{other}); err != nil {
		t.Fatal(err)
	}
	learns(t, h)
	run := func() learningView {
		t.Helper()
		if err := learnBatch(ctx, h); err != nil {
			t.Fatal(err)
		}
		return learningPage(t, h, nil)
	}
	v := run()
	if len(v.Points) != 1 || v.Points[0].Text != "写明："+words || v.Points[0].Quote != words || v.Points[0].Project != "报账" || v.Points[0].Subject != "发票的约定" || v.Done != 3 || v.Calls != 4 || v.Model != "writer" {
		t.Fatalf("unexpected: %+v", v)
	}
	if got := run(); got.Calls != v.Calls {
		t.Fatal("replayed completed source")
	}
	ask := func(i int, tid domain.ThreadID, msg string) string {
		t.Helper()
		chat(t, h, msg, map[string]string{"thread_id": string(tid), "harness": "cc"})
		c := mac.dispatched(i)
		mac.answers(c, "已答复")
		return c.LedgerBlock
	}
	if got := ask(4, other, "临时再看发票导出"); strings.Contains(got, words) {
		t.Fatalf("wrong project: %s", got)
	}
	if got := ask(5, b, "临时核对发票导出"); !strings.Contains(got, "发票的约定：写明："+words) {
		t.Fatalf("missing: %s", got)
	}
	const correction = "发票导出改为图片，不再使用原格式"
	ask(6, a, correction)
	v = run()
	if len(v.Points) != 2 || v.Points[0].Text != "写明："+correction || v.Points[1].State != "replaced" {
		t.Fatalf("correction: %+v", v)
	}
	if got := ask(7, b, "临时查看发票导出"); strings.Contains(got, words) || !strings.Contains(got, correction) {
		t.Fatalf("stale: %s", got)
	}
	p := v.Points[0]
	v = learningPage(t, h, map[string]string{"Action": "forget", "ID": p.ID, "Revision": p.Revision})
	if len(v.Points) > 0 {
		t.Fatal("survived forgetting")
	}
	if got := ask(8, b, "临时核对发票导出"); strings.Contains(got, correction) {
		t.Fatal("still injected")
	}
}

func TestLearnConflictAndIsolation(t *testing.T) {
	h, mac := ownerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	a := opened(t, h, mac, 1, "发票需要纸质存档", "")
	learns(t, h)
	if err := learnBatch(ctx, h); err != nil {
		t.Fatal(err)
	}
	// What he has put right himself, no model takes back.
	v := learningPage(t, h, nil)
	learningPage(t, h, map[string]any{"Action": "correct", "ID": v.Points[0].ID, "Revision": v.Points[0].Revision, "Text": "发票只留纸质版"})
	b := opened(t, h, mac, 2, "发票只留电子版", a)
	if err := learnBatch(ctx, h); err != nil {
		t.Fatal(err)
	}
	v = learningPage(t, h, nil)
	if len(v.Points) != 2 || v.Points[0].State != "conflict" || v.Points[1].State != "conflict" {
		t.Fatalf("conflict: %+v", v)
	}
	th, _ := h.store.GetThread(ctx, b)
	if ps, e := availablePoints(ctx, h, th); e != nil || len(ps) != 0 {
		t.Fatal("unsettled conflict used", e)
	}
	p := v.Points[0]
	change := map[string]string{"Action": "accept", "ID": p.ID, "Revision": p.Revision}
	v = learningPage(t, h, change)
	if v.Points[1].State != "replaced" || v.Points[0].State != "active" {
		t.Fatalf("choice: %+v", v)
	}
	if w := webCall(t, h, "POST", learningPath, change, viaDomain); w.Code != 409 {
		t.Fatal("stale choice accepted")
	}
	if _, err := h.store.Writer().ExecContext(ctx, "UPDATE messages SET recalled=1 WHERE id=?", p.Message); err != nil {
		t.Fatal(err)
	}
	if ps, e := availablePoints(ctx, h, th); e != nil || len(ps) > 0 {
		t.Fatal("revived after recall", e)
	}
}

func TestLearnHistoryAndBudget(t *testing.T) {
	h, mac := ownerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	a := opened(t, h, mac, 1, "项目里的发票都要有水印", "")
	pr, err := h.store.CreateProjectFor(ctx, "账务", []domain.ThreadID{a})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.store.Writer().ExecContext(ctx, "DELETE FROM learn_sources"); err != nil {
		t.Fatal(err)
	}
	learns(t, h)
	q := map[string]any{"Action": "history", "Project": pr, "Days": 7}
	page := learningPage(t, h, q)
	if page.Preview == nil || page.Preview.Count != 1 || page.Pending != 0 || page.Calls != 0 {
		t.Fatalf("preview side effect: %+v", page)
	}
	q["Receipt"] = "outdated"
	if w := webCall(t, h, "POST", learningPath, q, viaDomain); w.Code != 409 {
		t.Fatal("stale preview imported")
	}
	q["Receipt"] = page.Preview.Receipt
	if v := learningPage(t, h, q); v.Pending != 1 {
		t.Fatal("not queued")
	}
	configure := func(paused bool) {
		learningPage(t, h, map[string]any{"Action": "settings", "Config": learningSettings{Limit: 1, Paused: paused}})
	}
	configure(true)
	if err = learnBatch(ctx, h); err != nil || learningPage(t, h, nil).Calls != 0 {
		t.Fatal("paused", err)
	}
	configure(false)
	if err = learnBatch(ctx, h); err != errLearningPaused || learningPage(t, h, nil).Calls != 1 {
		t.Fatal("expected pause between draft and reading", err)
	}
	if v := learningPage(t, h, nil); len(v.Points) != 0 || v.Pending != 1 {
		t.Fatalf("kept what nobody has read: %+v", v)
	}
	learningPage(t, h, map[string]any{"Action": "settings", "Config": learningSettings{Limit: 3}})
	if err = learnBatch(ctx, h); err != nil {
		t.Fatal(err)
	}
	page = learningPage(t, h, nil)
	if len(page.Points) != 1 || page.Points[0].State != "review" || page.Calls != 3 {
		t.Fatalf("history: %+v", page)
	}
	p := page.Points[0]
	learningPage(t, h, map[string]string{"Action": "forget", "ID": p.ID, "Revision": p.Revision})
	delete(q, "Receipt")
	if v := learningPage(t, h, q); v.Preview.Count != 0 {
		t.Fatal("forgotten source offered again")
	}
	opened(t, h, mac, 2, "不应再次调用模型", "")
	if err = learnBatch(ctx, h); err != errLearningPaused {
		t.Fatalf("exceeded budget: %v", err)
	}
}

func TestLearnPreferenceAndCheckedResult(t *testing.T) {
	h, mac := ownerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	a := opened(t, h, mac, 1, "以后回答先给结论", "")
	b := opened(t, h, mac, 2, "临时查下故障", "")
	learns(t, h)
	if _, err := h.store.Writer().ExecContext(ctx, `INSERT INTO products(id,thread_id,message_id,place,kind,title,note,state,checked,created_at,changed_at)
 SELECT 'result',thread_id,id,'place','finding','回读','故障由磁盘空间不足引起','ready','临时检查','2026-12-31','2026-12-31' FROM messages WHERE thread_id=? AND sender_type='user'`, b); err != nil {
		t.Fatal(err)
	}
	if err := learnBatch(ctx, h); err != nil {
		t.Fatal(err)
	}
	v := learningPage(t, h, nil)
	var pref string
	for _, p := range v.Points {
		if p.Kind == "preference" {
			pref = p.ID
			if p.State != "review" {
				t.Fatal("automatically active")
			}
		}
	}
	if pref == "" || len(v.Points) != 2 {
		t.Fatalf("missing points %+v", v)
	}
	th, _ := h.store.GetThread(ctx, b)
	if ps, e := availablePoints(ctx, h, th); e != nil || len(ps) != 0 {
		t.Fatalf("unexpected %+v %v", ps, e)
	}
	for _, p := range v.Points {
		if p.State != "review" {
			t.Fatalf("unexpected state %+v", p)
		}
		if p.ID == pref || p.Product != "" {
			learningPage(t, h, map[string]string{"Action": "accept", "ID": p.ID, "Revision": p.Revision})
		}
	}
	if ps, e := availablePoints(ctx, h, th); e != nil || len(ps) != 2 {
		t.Fatalf("missing approved preference %+v %v", ps, e)
	}
	if _, err := h.store.Writer().ExecContext(ctx, "UPDATE messages SET recalled=1 WHERE thread_id=?", a); err != nil {
		t.Fatal(err)
	}
	if ps, e := availablePoints(ctx, h, th); e != nil || len(ps) != 1 {
		t.Fatal("revoked preference")
	}
}

func TestLearnScopeCorrectionAndRevocation(t *testing.T) {
	h, mac := ownerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	a := opened(t, h, mac, 1, "结算凭证统一用PDF", "")
	b := opened(t, h, mac, 2, "临时看一下", "")
	if _, err := h.store.CreateProjectFor(ctx, "单据", []domain.ThreadID{a, b}); err != nil {
		t.Fatal(err)
	}
	learns(t, h)
	th, _ := h.store.GetThread(ctx, b)
	ps, err := relatedPoints(ctx, h, th, "查看结算凭证", true)
	if err != nil || len(ps) != 1 || ps[0].Kind != "pending" {
		t.Fatalf("latest correction before batch: %+v %v", ps, err)
	}
	if err := learnBatch(ctx, h); err != nil {
		t.Fatal(err)
	}
	p := learningPage(t, h, nil).Points[0]
	v := learningPage(t, h, map[string]any{"Action": "correct", "ID": p.ID, "Revision": p.Revision, "Text": "结算凭证导出为图片", "Local": true})
	if v.Points[0].Original != p.Text || !v.Points[0].Local {
		t.Fatal("lost source or scope")
	}
	if ps, e := availablePoints(ctx, h, th); e != nil || len(ps) > 0 {
		t.Fatal("escaped topic", e)
	}
	from, _ := h.store.GetThread(ctx, a)
	if ps, e := availablePoints(ctx, h, from); e != nil || len(ps) != 1 || ps[0].Text != "结算凭证导出为图片" {
		t.Fatal("correction lost", e)
	}
	learningPage(t, h, map[string]any{"Action": "settings", "Config": learningSettings{Limit: 30, Hide: true}})
	if ps, e := availablePoints(ctx, h, from); e != nil || len(ps) != 0 {
		t.Fatal("still available", e)
	}
	if w := webCall(t, h, "GET", learningPath, nil, noOwner); w.Code == 200 || strings.Contains(w.Body.String(), p.Text) {
		t.Fatal("unverified reader")
	}
}
