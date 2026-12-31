package hub

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/sag2"
)

func archiveDesk(t *testing.T) (*reviewDesk, domain.AgentID, *sag2.Index) {
	t.Helper()
	d := reviewableMission(t)
	d.h.cfg.HomeDir = t.TempDir()
	ag, _, err := d.h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	idx := d.h.gateway.sag2()
	if idx == nil {
		t.Fatal("index missing")
	}
	t.Cleanup(func() { _ = idx.Close() })
	return d, ag.ID, idx
}

func TestCompletedArchiveEvidenceAndAccess(t *testing.T) {
	d, agent, idx := archiveDesk(t)
	h, ctx := d.h, t.Context()
	d.post("workspace", map[string]any{"action": "complete", "revision": 1, "checked": []int{0, 1, 2, 3}, "result_id": d.item.ReplyID}, 200)
	archive := func(since time.Time, n int) {
		t.Helper()
		if got, err := h.archiveCompleted(ctx, agent, idx, since); err != nil || got != n {
			t.Fatalf("got %d: %v", got, err)
		}
	}
	start := time.Now().Add(-time.Hour)
	archive(time.Time{}, 0)
	archive(time.Now().Add(time.Hour), 0)
	archive(start, 1)
	archive(start, 0)
	docs, err := idx.Inventory(ctx, string(agent))
	if err != nil || len(docs) != 1 {
		t.Fatal(err, len(docs))
	}
	doc := docs[0]
	if !strings.Contains(doc.Content, "已整理值班说明") || !strings.Contains(doc.Source, string(d.item.ReplyID)) || !strings.Contains(doc.Source, string(d.item.ThreadID)) || doc.Visibility != domain.VisibilityPrivate {
		t.Errorf("missing source or result: %+v", doc)
	}
	if allowed, _, err := idx.Shelf(ctx, string(agent), map[string]string{doc.ID: doc.Digest}); err != nil || len(allowed) != 0 {
		t.Error("an archive became a group source", err)
	}
	read := func() string { return webCall(t, h, "GET", "/api/v1/settings/knowledge", nil, viaDomain).Body.String() }
	if !strings.Contains(read(), "已整理值班说明") {
		t.Error("owner did not see result")
	}
	if w := webCall(t, h, "GET", "/api/v1/settings/knowledge", nil, noOwner); w.Code == 200 || strings.Contains(w.Body.String(), "已整理值班说明") {
		t.Error("visitor saw archive")
	}
	commands := 1
	check := func(own, want bool) {
		t.Helper()
		via := noOwner
		if own {
			via = viaDomain
		}
		speak(t, h, "/api/v1/chat/send", map[string]string{"harness": "cc", "prompt": "核对完成记录"}, via)
		commands++
		cmd := d.mac.dispatched(commands)
		if strings.Contains(cmd.PrefixBlock+cmd.LedgerBlock+cmd.UserPrompt, "已整理值班说明") {
			t.Fatal("archive automatically injected without a search")
		}
		d.mac.works(cmd, "kb-"+cmd.CommandID)
		res, why := calls(t, h, cmd, "alex_kb_search", map[string]any{"query": "已整理值班说明"})
		encoded, _ := json.Marshal(res)
		if strings.Contains(string(encoded), "已整理值班说明") != want || (want && !strings.Contains(string(encoded), "已完结")) {
			t.Errorf("search own=%t want=%t %s: %s", own, want, why, encoded)
		}
		found, why := calls(t, h, cmd, "alex_kb_read", map[string]any{"doc_id": doc.ID})
		if (why == "") != want {
			t.Errorf("read own=%t want=%t got=%v %s", own, want, found, why)
		}
		d.mac.answers(cmd, "核对完毕")
		settled(t, h, cmd.ThreadID)
	}
	check(true, true)
	check(false, false)
	if _, e := h.store.Writer().ExecContext(ctx, "UPDATE messages SET recalled=1 WHERE id=?", d.item.ReplyID); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(read(), "已整理值班说明") {
		t.Error("recalled result remains in knowledge")
	}
	check(true, false)
	if err = idx.ForgetOwned(ctx, string(agent), doc.ID, doc.Version); err != nil {
		t.Fatal(err)
	}
	archive(start, 0)
	if err = idx.PurgeForgotten(ctx, string(agent), doc.ID, doc.Version); err != nil {
		t.Fatal(err)
	}
	// A database-only restore can lose the Hub receipt. The independent
	// local knowledge ledger must still prevent recreation after a purge.
	if _, e := h.store.Writer().ExecContext(ctx, "DELETE FROM system_state WHERE key LIKE 'knowledge-archived:%'"); e != nil {
		t.Fatal(e)
	}
	archive(start, 0)
	if entries, e := idx.Inventory(ctx, string(agent)); e != nil || len(entries) > 0 {
		t.Fatal("purged result recreated", entries, e)
	}
}

func TestArchiveReplyRequiresCurrentEvidence(t *testing.T) {
	for _, tc := range []struct{ name, change string }{
		{"truncated", "UPDATE messages SET truncated=1 WHERE id=?"},
		{"unfinished", "UPDATE messages SET unfinished=1 WHERE id=?"},
		{"withdrawn", "UPDATE messages SET recalled=1 WHERE id=?"},
		{"no_proof", "UPDATE instructions SET item=json_remove(item,'$.proved') WHERE json_extract(item,'$.reply_message_id')=?"},
		{"other", "UPDATE instructions SET item=json_set(item,'$.others',json('true')) WHERE json_extract(item,'$.reply_message_id')=?"},
		{"earlier_goal", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, id, idx := archiveDesk(t)
			ctx := t.Context()
			if tc.change != "" {
				if _, err := d.h.store.Writer().ExecContext(ctx, tc.change, d.item.ReplyID); err != nil {
					t.Fatal(err)
				}
			} else if _, _, err := d.h.store.ReviseMission(ctx, d.mid, "只核对外包项目", nil, nil, "owner", "重新指定目标"); err != nil {
				t.Fatal(err)
			}
			if err := d.h.store.UpdateMissionStatus(ctx, d.mid, domain.MissionCompleted); err != nil {
				t.Fatal(err)
			}
			if n, e := d.h.archiveCompleted(ctx, id, idx, time.Now().Add(-time.Hour)); e != nil || n != 1 {
				t.Fatal(n, e)
			}
			docs, e := idx.Inventory(ctx, string(id))
			if e != nil || len(docs) != 1 || strings.Contains(docs[0].Content, "已整理值班说明") || !strings.Contains(docs[0].Content, "没有可核验") || strings.Contains(docs[0].Source, string(d.item.ReplyID)) {
				t.Fatalf("stale evidence: %+v, %v", docs, e)
			}
		})
	}
}

func TestArchiveIsolationOnAccountChange(t *testing.T) {
	d, agent, idx := archiveDesk(t)
	h, ctx := d.h, t.Context()
	if err := h.store.UpdateMissionStatus(ctx, d.mid, domain.MissionCompleted); err != nil {
		t.Fatal(err)
	}
	if n, e := h.archiveCompleted(ctx, agent, idx, time.Now().Add(-time.Hour)); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	docs, e := idx.Inventory(ctx, string(agent))
	if e != nil || len(docs) != 1 {
		t.Fatal(e, len(docs))
	}
	sayInFeishu(t, h, "", "/new 核对归档")
	cmd := d.mac.dispatched(2)
	d.mac.works(cmd, "owner-search")
	check := func(want bool) {
		t.Helper()
		found, why := calls(t, h, cmd, "alex_kb_search", map[string]any{"query": "已整理值班说明"})
		data, _ := json.Marshal(found)
		if strings.Contains(string(data), "已整理值班说明") != want {
			t.Fatalf("owner=%v search: %s %s", want, data, why)
		}
		_, why = calls(t, h, cmd, "alex_kb_read", map[string]any{"doc_id": docs[0].ID})
		if (why == "") != want {
			t.Errorf("direct read owner=%v: %s", want, why)
		}
	}
	check(true)
	bindTo(t, h, "ou_new")
	check(false)
	d.mac.answers(cmd, "核对完毕")
}

func TestCompletedArchiveCoversOnlyPermittedContent(t *testing.T) {
	d, id, idx := archiveDesk(t)
	h, ctx := d.h, t.Context()
	secret := "Bearer " + strings.Repeat("q", 22)
	result := "已完整核验，\r\n" + secret + "。" + strings.Repeat("测试", 400) + "最后这句不在摘录中"
	if _, e := h.store.Writer().ExecContext(ctx, "UPDATE messages SET content=? WHERE id=?", result, d.item.ReplyID); e != nil {
		t.Fatal(e)
	}
	if err := h.store.UpdateMissionStatus(ctx, d.mid, domain.MissionCompleted); err != nil {
		t.Fatal(err)
	}
	since := time.Now().Add(-time.Hour)
	if n, e := h.archiveCompleted(ctx, id, idx, since); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	docs, e := idx.Inventory(ctx, string(id))
	if e != nil || len(docs) != 1 {
		t.Fatal(e, len(docs))
	}
	got := docs[0].Content
	if !strings.Contains(got, "已完整核验") || strings.Contains(got, secret) || !strings.Contains(got, "[REDACTED]") || strings.Contains(got, "最后这句") || !strings.Contains(got, "[clipped]") {
		t.Fatal("excerpt not masked or bounded")
	}
	if err := idx.CheckRebuild(ctx, string(id)); err != nil {
		t.Fatal(err)
	}
	// Simulate losing the last receipt after the Markdown write, before the Hub committed it.
	if _, e = h.store.Writer().ExecContext(ctx, "DELETE FROM system_state WHERE key LIKE 'knowledge-archived:%'"); e != nil {
		t.Fatal(e)
	}
	if n, e := h.archiveCompleted(ctx, id, idx, since); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	if e = idx.ForgetOwned(ctx, string(id), docs[0].ID, docs[0].Version); e != nil {
		t.Fatal(e)
	}
	if n, e := h.archiveCompleted(ctx, id, idx, since); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	if e = idx.Restore(ctx, string(id), docs[0].ID); e != nil {
		t.Fatal(e)
	}
	if n, e := h.archiveCompleted(ctx, id, idx, since); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	if after, e := idx.Inventory(ctx, string(id)); e != nil || len(after) != 1 || after[0].Content != got {
		t.Fatal("restore changed archive", e)
	}
}

func TestCompletedArchiveNotForGroups(t *testing.T) {
	d, agent, idx := archiveDesk(t)
	h, ctx := d.h, t.Context()
	if err := h.store.UpdateMissionStatus(ctx, d.mid, domain.MissionCompleted); err != nil {
		t.Fatal(err)
	}
	if n, e := h.archiveCompleted(ctx, agent, idx, time.Now().Add(-time.Hour)); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	docs, e := idx.Inventory(ctx, string(agent))
	if e != nil || len(docs) != 1 {
		t.Fatal(e, len(docs))
	}
	choices, err := profileChoices(ctx, h)
	if err != nil || len(choices.Docs) != 0 {
		t.Fatal("archive offered to a public profile", err, choices.Docs)
	}
	// Even a saved selection from an older version must not grant access.
	var profile domain.Profile
	profile.Docs = []domain.ProfileItem{{ID: docs[0].ID, Digest: docs[0].Digest}}
	sess := domain.Session{ID: "group-test"}
	th := domain.Thread{AgentID: agent}
	h.groups.mu.Lock()
	h.groups.jobs = map[string]*groupJob{"test": {profile: profile, asked: sess.ID}}
	h.groups.mu.Unlock()
	defer func() { h.groups.mu.Lock(); h.groups.jobs = nil; h.groups.mu.Unlock() }()
	list, err := groupTool(ctx, h, sess, th, "alex_kb_search", json.RawMessage(`{"query":"值班说明"}`))
	raw, _ := json.Marshal(list)
	if err != nil || strings.Contains(string(raw), docs[0].ID) || strings.Contains(string(raw), "值班说明") {
		t.Fatal("group search", string(raw), err)
	}
	input, _ := json.Marshal(map[string]string{"doc_id": docs[0].ID})
	if _, err = groupTool(ctx, h, sess, th, "alex_kb_read", input); err == nil {
		t.Fatal("group read private archive")
	}
}

func TestCompletedArchiveBatchResume(t *testing.T) {
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	idx := h.gateway.sag2()
	defer func() { _ = idx.Close() }()
	since := time.Now().Add(-time.Hour)
	for i := 0; i < 102; i++ {
		author := "owner"
		if i == 0 {
			author = "principal:observer"
		}
		m, _, e := h.store.CreateMission(ctx, domain.Mission{AgentID: ag.ID, Title: "同名事项"}, "只保存本人已完成的目标", nil, nil, author)
		if e != nil {
			t.Fatal(e)
		}
		if e = h.store.UpdateMissionStatus(ctx, m.ID, domain.MissionCompleted); e != nil {
			t.Fatal(e)
		}
	}
	h.store.Reader().SetMaxOpenConns(1)
	until, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	for _, want := range []int{100, 1, 0} {
		if n, e := h.archiveCompleted(until, ag.ID, idx, since); e != nil || n != want {
			t.Fatalf("batch %d, want %d: %v", n, want, e)
		}
	}
	entries, err := idx.Inventory(ctx, string(ag.ID))
	if err != nil || len(entries) != 101 {
		t.Fatal("duplicate or missing archive", len(entries), err)
	}
}

func TestCompletedArchiveKeepsAcceptedVersion(t *testing.T) {
	d, id, idx := archiveDesk(t)
	h, ctx := d.h, t.Context()
	if _, e := h.store.Writer().ExecContext(ctx, `UPDATE messages SET content='过程内容'||char(10)||content WHERE id=?`, d.item.ReplyID); e != nil {
		t.Fatal(e)
	}
	if e := h.store.UpdateMissionStatus(ctx, d.mid, domain.MissionCompleted); e != nil {
		t.Fatal(e)
	}
	if e := h.store.UpdateMissionStatus(ctx, d.mid, domain.MissionActive); e != nil {
		t.Fatal(e)
	}
	if _, _, e := h.store.ReviseMission(ctx, d.mid, "后来重新提的要求", nil, nil, "owner", "新增"); e != nil {
		t.Fatal(e)
	}
	if n, e := h.archiveCompleted(ctx, id, idx, time.Now().Add(-time.Hour)); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	docs, e := idx.Inventory(ctx, string(id))
	if e != nil || len(docs) != 1 || !strings.Contains(docs[0].Content, "已整理值班说明") || strings.Contains(docs[0].Content, "过程内容") || strings.Contains(docs[0].Content, "后来重新提的要求") {
		t.Fatal("did not pin accepted turn", e, docs)
	}
}
