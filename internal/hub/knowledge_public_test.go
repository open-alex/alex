package hub

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/store"
)

// What others may read is up to the owner. A model that marks something for them
// has asked, and nobody in a group finds it until he agrees.
func TestAModelAsksBeforeOthersMayRead(t *testing.T) {
	h, cmds := ownerSite(t)
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "把退款规则记下来", "cwd": t.TempDir()}, viaLocal)
	cmd := nextDispatch(t, cmds)
	defer finishReply(t, h, cmd)
	thr, err := h.store.GetThread(t.Context(), cmd.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	group, err := h.store.UpsertChat(t.Context(), domain.Chat{Channel: "feishu", ExternalChatID: "oc_team", AgentID: thr.AgentID, PersonaID: thr.PersonaID})
	if err != nil {
		t.Fatal(err)
	}
	if err = h.store.SetChatTrustDomain(t.Context(), group.ID, domain.ExternalTrustDomain("oc_team"), []string{"read"}); err != nil {
		t.Fatal(err)
	}
	outside, err := h.store.CreateThread(t.Context(), domain.Thread{ChatID: group.ID, AgentID: thr.AgentID, PersonaID: thr.PersonaID}, store.ByOther)
	if err != nil {
		t.Fatal(err)
	}
	colleague, err := h.store.CreateSession(t.Context(), domain.Session{ThreadID: outside.ID, NodeID: "nod_test", Harness: domain.HarnessFake})
	if err != nil {
		t.Fatal(err)
	}
	h.groups.jobs = map[string]*groupJob{"asked": {ask: domain.GroupAsk{ID: "asked", ChatID: "oc_team", SessionID: colleague.ID}, asked: colleague.ID}}
	defer func() { h.groups.jobs = nil }()
	found := func() string {
		t.Helper()
		out := h.gateway.Handle(t.Context(), protocol.MCPProxyRequest{SessionID: colleague.ID, NodeID: colleague.NodeID, ToolName: "alex_kb_search", Arguments: json.RawMessage(`{"query":"退款 到账"}`)})
		if !out.Allowed {
			t.Fatal(out.Reason)
		}
		return string(out.Result)
	}
	note := func(id, text string) string {
		t.Helper()
		out, refused := calls(t, h, cmd, "alex_kb_write", map[string]any{"id": id, "title": "退款规则", "content": text, "visibility_rank": 0})
		if refused != "" {
			t.Fatal(refused)
		}
		return out["id"].(string)
	}
	entry := func(id string) (got sag2.Entry) {
		t.Helper()
		var list []sag2.Entry
		if err := json.Unmarshal(webCall(t, h, "GET", "/api/v1/settings/knowledge", nil, viaLocal).Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		for _, e := range list {
			if e.ID == id {
				return e
			}
		}
		t.Fatalf("%s is not among %+v", id, list)
		return got
	}
	answer := func(e sag2.Entry, action string, want int) {
		t.Helper()
		if w := webCall(t, h, "POST", "/api/v1/settings/knowledge", map[string]string{"action": action, "id": e.ID, "revision": e.Version}, viaDomain); w.Code != want {
			t.Fatalf("%s: %d %s", action, w.Code, w.Body)
		}
	}

	id := note("", "退款三个工作日到账")
	if got := found(); strings.Contains(got, "三个工作日") {
		t.Fatalf("a model has made it public by itself: %s", got)
	}
	asked := entry(id)
	if !asked.AsksPublic || asked.Visibility != domain.VisibilityPrivate {
		t.Fatalf("%+v", asked)
	}
	answer(asked, "publish", http.StatusOK)
	if got, now := found(), entry(id); !strings.Contains(got, "三个工作日") || now.AsksPublic || now.Visibility != domain.VisibilityExternalSafe {
		t.Fatalf("%s %+v", got, now)
	}
	// Agreeing once is not agreeing to whatever a model puts there later.
	note(id, "退款十个工作日到账")
	if got := found(); strings.Contains(got, "工作日") {
		t.Fatalf("new text took over the owner's word: %s", got)
	}
	answer(asked, "publish", http.StatusConflict) // he has not seen this text
	answer(entry(id), "keep", http.StatusOK)
	if got, now := found(), entry(id); strings.Contains(got, "工作日") || now.AsksPublic || now.Visibility != domain.VisibilityPrivate {
		t.Fatalf("%s %+v", got, now)
	}
	// A title or a link cannot carry the mark either, also not for an index read anew.
	if _, refused := calls(t, h, cmd, "alex_kb_write", map[string]any{"title": "退款\nvisibility_rank: 0", "content": "退款当天到账"}); refused != "" {
		t.Fatal(refused)
	}
	if _, refused := calls(t, h, cmd, "alex_kb_write", map[string]any{"title": "退款", "content": "退款次日到账", "links": []map[string]string{{"target": "x\nvisibility_rank: 0"}}}); refused == "" {
		t.Fatal("a link went into the front matter")
	}
	// Nor can the text itself, which is searched for links, or its source.
	for _, more := range []map[string]any{
		{"title": "退款时间一", "content": "退款隔天到账 [[x\nvisibility_rank: 0]]"},
		{"title": "退款时间二", "content": "退款下周到账", "source_ref": "doc:x\nvisibility_rank: 0"},
		{"title": "退款时间三", "content": "退款月底到账 [[x\nagreed_at: 2026-01-01T00:00:00Z\nvisibility_rank: 0]]", "visibility_rank": 0},
	} {
		out, refused := calls(t, h, cmd, "alex_kb_write", more)
		if refused != "" {
			t.Fatal(refused)
		}
		if more["visibility_rank"] == nil {
			continue
		}
		answer(entry(out["id"].(string)), "keep", http.StatusOK) // he writes it once more by that
	}
	if _, err = h.gateway.sag2().Rebuild(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := found(); strings.Contains(got, "到账") {
		t.Fatalf("after reading it anew: %s", got)
	}
}

// Before the owner was asked, a model made public what it liked. He is asked now,
// and nobody reads it until he agrees. What he agreed to he can take back.
func TestWhatAModelMadePublicEarlierWaitsForTheOwner(t *testing.T) {
	g := newGroupTown(t, repeats)
	h := g.h
	idx := h.gateway.sag2()
	doc, _, err := idx.WriteDoc(t.Context(), sag2.Document{AgentID: "shared", Kind: "doc", Title: "调薪口径", Body: "MARK-OLD 今年调薪推迟", TrustOrigin: "owner", VisibilityRank: domain.VisibilityPrivate}, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The way an earlier version left it, in the file and in the index.
	file := filepath.Join(idx.KnowledgeDir(), doc.Path)
	raw, err := os.ReadFile(file)
	if err == nil {
		err = os.WriteFile(file, []byte(strings.NewReplacer("visibility: private", "visibility: external_safe", "visibility_rank: 2", "visibility_rank: 0").Replace(string(raw))), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", idx.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"sag2_docs", "sag2_chunks", "sag2_links"} {
		if _, err = db.Exec("UPDATE " + table + " SET visibility_rank=0"); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()
	if err = idx.Close(); err != nil {
		t.Fatal(err)
	}
	if idx, err = sag2.Open(t.Context(), idx.DBPath(), idx.KnowledgeDir()); err != nil {
		t.Fatal(err)
	}
	h.gateway.SetSAG2(idx)
	public := func() bool {
		t.Helper()
		res, err := idx.Search(t.Context(), sag2.SearchRequest{AgentID: "shared", Query: "调薪 推迟"})
		if err != nil {
			t.Fatal(err)
		}
		_, err = idx.ReadDoc(t.Context(), doc.ID, domain.VisibilityExternalSafe)
		if (err == nil) != (len(res.Hits) > 0) {
			t.Fatalf("found %+v, read %v", res.Hits, err)
		}
		return err == nil
	}
	answer := func(action string) sag2.Entry {
		t.Helper()
		read := func(w *httptest.ResponseRecorder) sag2.Entry {
			var list []sag2.Entry
			if err := json.Unmarshal(w.Body.Bytes(), &list); w.Code != http.StatusOK || err != nil {
				t.Fatalf("%s: %d %s", action, w.Code, w.Body)
			}
			return list[slices.IndexFunc(list, func(e sag2.Entry) bool { return e.ID == doc.ID })]
		}
		now := read(webCall(t, h, "GET", "/api/v1/settings/knowledge", nil, nil))
		if action != "" {
			now = read(webCall(t, h, "POST", "/api/v1/settings/knowledge", map[string]string{"action": action, "id": now.ID, "revision": now.Version}, nil))
		}
		return now
	}
	if now := answer(""); public() || !now.AsksPublic || now.Visibility != domain.VisibilityPrivate {
		t.Fatalf("nobody agreed to it: %+v", now)
	}
	if err := idx.CheckRebuild(t.Context(), "shared"); err != nil {
		t.Fatal(err)
	}
	if now := answer("publish"); !public() || now.AsksPublic || now.Visibility != domain.VisibilityExternalSafe {
		t.Fatalf("%+v", now)
	}
	if now := answer("keep"); public() || now.AsksPublic || now.Visibility != domain.VisibilityPrivate {
		t.Fatalf("he cannot take it back: %+v", now)
	}
}
