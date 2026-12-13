package server

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestTopicPagedHandoff(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	scope := domain.DefaultAuthScope()
	space := domain.SeedDefaultSpaceID
	path := filepath.Join(t.TempDir(), "history.db")
	var s *Server
	open := func() {
		m := obs.NewMetrics()
		st, err := sqlite.Open(ctx, path, m)
		if err != nil {
			t.Fatal(err)
		}
		s = &Server{store: st, engine: engine.NewService(st, m)}
	}
	closeDB := func() {
		s.engine.Close()
		if err := s.store.Close(); err != nil {
			t.Fatal(err)
		}
	}
	open()
	defer closeDB()
	thread := func(name string) domain.Thread {
		th, err := s.engine.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: space, Title: name, Topic: "handoff"})
		if err != nil {
			t.Fatal(err)
		}
		return th
	}
	anchor := thread("交接")
	lines := []domain.Thread{thread("核对收支"), thread("新手体验"), thread("上线准备")}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	id := func(n int) string { return fmt.Sprintf("row-%04d", n) }
	add := func(i int, kind, body string) {
		ok, err := s.store.Threads().AddTopicEntry(ctx, scope, domain.TopicEntry{SpaceID: space, Topic: anchor.Topic, ThreadID: anchor.ID, ID: id(i), CreatedAt: at, Kind: kind, Body: body})
		if err != nil || !ok {
			t.Fatal(i, err)
		}
	}
	for i := 1; i <= 103; i++ {
		switch i {
		case 1:
			add(i, "question", "仍待确认范围 /?t="+lines[0].ID)
		case 2:
			add(i, "conclusion", "早期愿景")
		case 3:
			add(i, "conclusion", "旧决定")
		case 4:
			add(i, "conclusion", "三项 /?t="+lines[0].ID+" /?t="+lines[1].ID+" /?t="+lines[2].ID)
		case 100:
			add(i, "conclusion", "重复来源 /?t="+lines[0].ID)
		case 103:
			add(i, "conclusion", "新决定")
		default:
			add(i, "conclusion", fmt.Sprintf("日志 %d", i))
		}
	}
	page := func(cursor string, plans bool) []openapi.TopicEntryDTO {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, "GET", fmt.Sprintf("/api/v1/threads/%s/topic-entries?plans=%t&cursor=%s", anchor.ID, plans, cursor), nil)
		req.SetPathValue("id", anchor.ID)
		rec := httptest.NewRecorder()
		s.handleTopicEntries(rec, req, scope)
		var rows []openapi.TopicEntryDTO
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &rows) != nil {
			t.Fatal(rec.Code, rec.Body.String())
		}
		return rows
	}
	first := page("", false)
	if len(first) != 50 {
		t.Fatal(len(first))
	}
	add(104, "conclusion", "增量记录")
	mid := page(first[49].Id, false)
	if len(mid) != 50 || mid[0].Id != id(53) {
		t.Fatal("cursor", len(mid))
	}
	tail := page(mid[49].Id, false)
	if len(tail) != 3 || tail[2].Id != id(1) {
		t.Fatal("tail", len(tail))
	}
	t.Log("ordinary pages 50/50/3, simultaneous insert stable")
	if err := s.engine.ChangeGoals(ctx, scope, space, "parent", []domain.GoalChange{{Action: "create", Name: "阶段", Standard: "可回读", Next: "核对", Due: "2035-01-01"}}); err != nil {
		t.Fatal(err)
	}
	current := func() domain.GoalRevision {
		rows, err := s.engine.Goals(ctx, scope, space, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range rows {
			if g.Name == "阶段" {
				return g
			}
		}
		t.Fatal("parent missing")
		return domain.GoalRevision{}
	}
	confirm := func(key, cursor string, rows []openapi.TopicEntryDTO, want int) {
		t.Helper()
		g := current()
		var reviews []openapi.GoalEntryReview
		for _, e := range rows {
			role := "log"
			if e.Kind == "question" || strings.HasSuffix(e.Body, "决定") {
				role = e.Kind
			}
			reviews = append(reviews, openapi.GoalEntryReview{Entry: e.Id, Role: role, Plans: e.Plans})
		}
		raw, err := json.Marshal(map[string]any{"key": key, "changes": []any{map[string]any{"action": "share", "id": g.Id, "thread": anchor.ID, "entry": rows[0].Id, "cursor": cursor, "version": g.Version, "reviews": reviews}}})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(ctx, "POST", "/api/v1/spaces/"+space+"/goals", bytes.NewReader(raw))
		req.SetPathValue("space", space)
		rec := httptest.NewRecorder()
		s.handleGoals(rec, req, scope)
		if rec.Code != want {
			t.Fatalf("%s got %d want %d %s", key, rec.Code, want, rec.Body)
		}
	}
	head := page("", true)
	var found bool
	for _, e := range head {
		for _, p := range e.Plans {
			if p.Thread == lines[0].ID {
				found = strings.Contains(p.QuestionBodies[id(1)], "待确认范围")
			}
		}
	}
	if !found {
		t.Fatal("earliest issue invisible on first page")
	}
	confirm("head", "", head, 204)
	checkBlocked := func() {
		rows, err := s.engine.Goals(ctx, scope, space, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range rows {
			if g.PlanSource == lines[0].ID {
				if g.Blocker == "" || strings.Count(g.Pending, "待确认范围") != 1 {
					t.Fatal("dependency lost", g.Pending)
				}
				return
			}
		}
		t.Fatal("linked plan missing")
	}
	checkBlocked()
	closeDB()
	open()
	second := page(head[49].Id, true)
	confirm("second", head[49].Id, second, 204)
	last := page(second[49].Id, true)
	if len(last) != 4 || last[3].Id != id(1) {
		t.Fatal("missing earliest records")
	}
	confirm("last", second[49].Id, last, 204)
	checkBlocked()
	g := current()
	if g.Version != 105 || g.Decision != "新决定" || g.Previous != "旧决定" || !strings.Contains(g.Pending, "待确认范围") {
		t.Fatal("historical overwrite", g.Version, g.Previous, g.Decision)
	}
	closeDB()
	open()
	confirm("reopen", second[49].Id, page(second[49].Id, true), 204)
	if current().Version != 105 {
		t.Fatal("replayed page changed version")
	}
	stale := page("", true)
	add(105, "conclusion", "最终决定")
	add(106, "question", "增量阻塞 /?t="+lines[1].ID)
	confirm("stale", "", stale, 409)
	increment := page("", true)
	for i := range increment {
		increment[i].Plans = nil
	}
	confirm("increment", "", increment, 204)
	linked, err := s.engine.Goals(ctx, scope, space, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(linked, func(g domain.GoalRevision) bool {
		return g.PlanSource == lines[1].ID && g.Blocker != "" && strings.Count(g.Pending, "增量阻塞") == 1
	}) {
		t.Fatal("increment did not block existing plan")
	}
	g = current()
	if g.Version != 107 || g.Decision != "最终决定" || g.Previous != "新决定" {
		t.Fatal("bad incremental decision", g.Version, g.Decision)
	}
	// An ID valid in another space must not even serve as a cursor here.
	if _, err := s.engine.CreateSpace(ctx, scope, engine.CreateSpaceInput{ID: "other", Name: "other"}); err != nil {
		t.Fatal(err)
	}
	foreign, err := s.engine.CreateThread(ctx, scope, engine.CreateThreadInput{Title: "other", Topic: anchor.Topic, SpaceID: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.store.Threads().AddTopicEntry(ctx, scope, domain.TopicEntry{ID: "foreign", Topic: anchor.Topic, SpaceID: "other", ThreadID: foreign.ID, CreatedAt: at, Kind: "question", Body: "private /?t=" + lines[0].ID}); err != nil || !ok {
		t.Fatal(err)
	}
	if _, err := s.store.Threads().ListTopicEntries(ctx, scope, space, anchor.Topic, "foreign"); err == nil {
		t.Fatal("foreign cursor accepted")
	}
	if _, err := s.store.Threads().ListTopicEntries(ctx, domain.AuthScope{TenantID: scope.TenantID, UserID: "other"}, space, anchor.Topic, id(55)); err == nil {
		t.Fatal("wrong owner cursor")
	}
	for _, e := range page("", true) {
		for _, p := range e.Plans {
			if _, ok := p.QuestionBodies["foreign"]; ok {
				t.Fatal("foreign question")
			}
		}
	}
	seen := map[string]bool{}
	for before := 0; ; {
		history, err := s.engine.Goals(ctx, scope, space, g.Id, before)
		if err != nil || len(history) == 0 {
			t.Fatal("history gap", err)
		}
		for _, r := range history {
			if r.Action != "share" {
				continue
			}
			if seen[r.Entry] || r.Thread != anchor.ID {
				t.Fatal("duplicate or wrong origin", r.Entry)
			}
			seen[r.Entry] = true
			if r.Entry == id(2) && r.Note != "早期愿景" {
				t.Fatal("lost vision")
			}
			if r.Entry == id(3) && r.ShareRole != "conclusion" {
				t.Fatal("decision no longer discoverable")
			}
		}
		before = history[len(history)-1].Version
		if before <= 1 {
			break
		}
	}
	if len(seen) != 106 || !seen[id(1)] || !seen[id(2)] {
		t.Fatal("incomplete migration", len(seen))
	}
	for _, th := range lines {
		ms, err := s.store.Matters().ListMattersByOriginThread(ctx, scope, th.ID)
		if err != nil || len(ms) != 1 {
			t.Fatal("wrong source count", len(ms), err)
		}
		runs, err := s.store.Runs().ListRunsByMatter(ctx, scope, ms[0].ID)
		if err != nil || len(runs) != 0 {
			t.Fatal("unexpected run", err)
		}
	}
	gates, err := s.store.Gates().ListOpenGates(ctx, scope, space, 100)
	if err != nil || len(gates) > 0 {
		t.Fatal("unexpected gate", err)
	}
	tasks, err := s.store.Outbox().LeaseDueOutbox(ctx, time.Now().Add(time.Minute), time.Minute, 200)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		if task.Topic == engine.OutboxTopicNodeStartRun {
			t.Fatal("unauthorized dispatch")
		}
	}
	t.Logf("unique=%d matters=3 gates=0 runs=0", len(seen))
}
