package hub

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/store"
)

func archiveDesk(t *testing.T) (*reviewDesk, domain.AgentID, *sag2.Index) {
	t.Helper()
	d := reviewableMission(t)
	d.h.cfg.HomeDir = t.TempDir()
	ag, _, err := d.h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	newScribe(t, d.h, retells)
	idx := d.h.gateway.sag2()
	if idx == nil {
		t.Fatal("index missing")
	}
	t.Cleanup(func() { _ = idx.Close() })
	return d, ag.ID, idx
}

// written has every finished matter written up. It is filed by the caller.
func written(ctx context.Context, t *testing.T, h *Hub, agent domain.AgentID, since time.Time) {
	t.Helper()
	rows, err := h.store.Reader().QueryContext(ctx, `SELECT m.id,m.title,r.id,r.goal,k.finished,k.reply`+archivePending+` AND k.note=''`, agent, since.UTC().Format(time.RFC3339Nano))
	if err != nil {
		t.Fatal(err)
	}
	var all []finishedMatter
	for rows.Next() {
		var c finishedMatter
		if err := rows.Scan(&c.mid, &c.title, &c.rid, &c.goal, &c.at, &c.reply); err != nil {
			t.Fatal(err)
		}
		all = append(all, c)
	}
	if err := errors.Join(rows.Close(), rows.Err()); err != nil {
		t.Fatal(err)
	}
	for _, c := range all {
		note, err := writeMatter(ctx, h, agent, c)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.store.Writer().ExecContext(ctx, "UPDATE knowledge_completions SET note=? WHERE revision=?", note, c.rid); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCompletedArchiveEvidenceAndAccess(t *testing.T) {
	d, agent, idx := archiveDesk(t)
	h, ctx := d.h, t.Context()
	d.post("workspace", map[string]any{"action": "complete", "revision": 1, "checked": []int{0, 1, 2, 3}, "result_id": d.item.ReplyID}, 200)
	archive := func(since time.Time, n int) {
		t.Helper()
		written(ctx, t, h, agent, since)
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
			// Without an answer that holds there is nothing to know, and it is not asked again.
			for range 2 {
				written(ctx, t, d.h, id, time.Now().Add(-time.Hour))
				if n, e := d.h.archiveCompleted(ctx, id, idx, time.Now().Add(-time.Hour)); e != nil || n != 0 {
					t.Fatal(n, e)
				}
			}
			if docs, e := idx.Inventory(ctx, string(id)); e != nil || len(docs) != 0 {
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
	written(ctx, t, h, agent, time.Now().Add(-time.Hour))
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
	result := "已完整核验，" + secret + "。" + strings.Repeat("测试", 2000) + "最后这句是结论"
	if _, e := h.store.Writer().ExecContext(ctx, "UPDATE messages SET content=? WHERE id=?", result, d.item.ReplyID); e != nil {
		t.Fatal(e)
	}
	if err := h.store.UpdateMissionStatus(ctx, d.mid, domain.MissionCompleted); err != nil {
		t.Fatal(err)
	}
	since := time.Now().Add(-time.Hour)
	written(ctx, t, h, id, since)
	if n, e := h.archiveCompleted(ctx, id, idx, since); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	docs, e := idx.Inventory(ctx, string(id))
	if e != nil || len(docs) != 1 {
		t.Fatal(e, len(docs))
	}
	got := docs[0].Content
	if !strings.Contains(got, "已完整核验") || strings.Contains(got, secret) || !strings.Contains(got, "[REDACTED]") {
		t.Fatal("not masked", got)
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
	written(ctx, t, h, agent, time.Now().Add(-time.Hour))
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
	if _, err = h.store.Writer().ExecContext(ctx, `UPDATE knowledge_completions SET note='[{"title":"同名事项","text":"只保存本人已完成的目标"}]'`); err != nil {
		t.Fatal(err)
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
	written(ctx, t, h, id, time.Now().Add(-time.Hour))
	if n, e := h.archiveCompleted(ctx, id, idx, time.Now().Add(-time.Hour)); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	docs, e := idx.Inventory(ctx, string(id))
	if e != nil || len(docs) != 1 || !strings.Contains(docs[0].Content, "已整理值班说明") || strings.Contains(docs[0].Content, "过程内容") || strings.Contains(docs[0].Content, "后来重新提的要求") {
		t.Fatal("did not pin accepted turn", e, docs)
	}
}

// What was filed as a copy of an order and an answer is written again, in its place. The
// copy stays behind it. One that he has forgotten does not come back.
func TestCopiedArchivesAreWrittenAgain(t *testing.T) {
	for _, forgotten := range []bool{false, true} {
		d, id, idx := archiveDesk(t)
		h, ctx := d.h, t.Context()
		if err := h.store.UpdateMissionStatus(ctx, d.mid, domain.MissionCompleted); err != nil {
			t.Fatal(err)
		}
		var rid string
		if err := h.store.Reader().QueryRowContext(ctx, "SELECT revision FROM knowledge_completions").Scan(&rid); err != nil {
			t.Fatal(err)
		}
		old := sag2.Document{AgentID: string(id), ID: "archive_" + domain.ComputeHash(string(id), string(d.mid), rid), Kind: "archive", Title: "好，施工吧", Body: "事项标记完成 · 第 1 版",
			VisibilityRank: domain.VisibilityPrivate, TrustOrigin: domain.TrustDomainOwner, SourceRef: "mission:" + string(d.mid) + "#" + rid}
		if _, err := idx.ArchiveOnce(ctx, old); err != nil {
			t.Fatal(err)
		}
		if err := h.store.SetSystemState(ctx, "knowledge-archived:"+rid, old.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := h.store.Writer().ExecContext(ctx, "ALTER TABLE knowledge_completions DROP COLUMN note; ALTER TABLE knowledge_completions DROP COLUMN retry; ALTER TABLE knowledge_completions DROP COLUMN copied"); err != nil {
			t.Fatal(err)
		}
		db, err := store.Open(ctx, h.store.Path())
		if err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
		docs, _ := idx.Inventory(ctx, string(id))
		if forgotten {
			if err := idx.ForgetOwned(ctx, string(id), docs[0].ID, docs[0].Version); err != nil {
				t.Fatal(err)
			}
		}
		if err := h.savePatrol(ctx, id, patrolState{knowledgePatrol: knowledgePatrol{Since: time.Now().Add(-time.Hour)}}); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := writeArchives(ctx, h); err != nil {
				t.Fatal(err)
			}
		}
		docs, err = idx.Inventory(ctx, string(id))
		if err != nil {
			t.Fatal(err)
		}
		if forgotten {
			if len(docs) != 1 || docs[0].Status != "forgotten" {
				t.Fatalf("came back: %+v", docs)
			}
			continue
		}
		if len(docs) != 2 || docs[0].ID != old.ID || docs[0].Title != "办公室值班表的写法" || docs[1].Status != "superseded" || docs[1].Title != old.Title || !slices.Equal(docs[0].Words, []string{"轮值"}) {
			t.Fatalf("%+v", docs)
		}
		// A word that stands in neither the title nor the text finds it.
		hits, err := idx.Search(ctx, sag2.SearchRequest{AgentID: string(id), Query: "轮值", MaxVisibilityRank: domain.VisibilityPrivate, IncludeArchive: true})
		if err != nil || len(hits.Hits) != 1 || hits.Hits[0].DocID != old.ID {
			t.Fatalf("%+v %v", hits, err)
		}
		if hits, _ = idx.Search(ctx, sag2.SearchRequest{AgentID: string(id), Query: "施工", MaxVisibilityRank: domain.VisibilityPrivate, IncludeArchive: true}); len(hits.Hits) != 0 {
			t.Fatal("the copy is still found")
		}
	}
}

// A model that does not answer leaves the matter for later, and no copy in its place.
func TestArchiveWaitsForAWriter(t *testing.T) {
	d := reviewableMission(t)
	h, ctx := d.h, t.Context()
	h.cfg.HomeDir = t.TempDir()
	ag, _, _ := h.EnsureDefaults(ctx)
	now := time.Now()
	h.SetClock(func() time.Time { return now })
	if err := h.savePatrol(ctx, ag.ID, patrolState{knowledgePatrol: knowledgePatrol{Since: now.Add(-time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.UpdateMissionStatus(ctx, d.mid, domain.MissionCompleted); err != nil {
		t.Fatal(err)
	}
	waiting := func() int {
		t.Helper()
		var p knowledgePatrol
		if w := webCall(t, h, "GET", "/api/v1/settings/knowledge/patrol", nil, viaDomain); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil {
			t.Fatal(w.Code, w.Body)
		}
		return p.Waiting
	}
	s := newScribe(t, h, retells)
	s.breaks = true
	if err := writeArchives(ctx, h); err == nil || waiting() != 1 {
		t.Fatal("not waiting", err)
	}
	s.breaks = false
	if err := writeArchives(ctx, h); err != nil || waiting() != 1 || len(s.asked()) != 1 {
		t.Fatal("asked again at once", err)
	}
	now = now.Add(learnAgain + time.Second)
	if err := writeArchives(ctx, h); err != nil || waiting() != 0 {
		t.Fatal("not written", err)
	}
}
