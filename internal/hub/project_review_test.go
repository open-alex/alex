package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestDeskDispatchFiledWhileRunning(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex, domain.HarnessCC)
	r.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	r.says("分别处理两件", nil)
	turn := r.turn(1)
	event := eventAbout(t, turn, "分别处理两件")
	for i := range mostProjects {
		if _, err := r.h.store.SaveProject(t.Context(), store.Project{Name: fmt.Sprintf("Demo %d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	project, err := r.h.store.SaveProject(t.Context(), store.Project{Name: "Zebra", Description: "风筝设计"})
	if err != nil {
		t.Fatal(err)
	}
	judge := &projectJudge{sure: 0.99, word: "风筝", name: "Zebra"}
	judge.serve(t, r.h)
	id := r.starts(turn, event, 1, "调整风筝设计")
	cmd := r.work(id, 1)
	soonIn(t, r.h, id, "Zebra:alex")
	judge.mu.Lock()
	state := judge.asked[0]
	judge.mu.Unlock()
	var question struct{ Projects []struct{ Name string } }
	if json.Unmarshal([]byte(state), &question) != nil || len(question.Projects) != mostProjects || question.Projects[0].Name != "Zebra" || !strings.Contains(state, "总台派来的") {
		t.Fatalf("wrong shortlist or missing dispatch: %s", state)
	}
	out, why := r.uses(turn, protocol.DeskStartTool, map[string]any{"event_id": event, "part": 2, "title": "整理说明", "task": "整理说明", "done_when": "写完", "project_id": project})
	second, _ := out["thread_id"].(string)
	if second == "" || listedIn(t, r.h, domain.ThreadID(second)) != "Zebra:" {
		t.Fatalf("not filed as dispatched: %v %s", out, why)
	}
	w := webCall(t, r.h, "GET", "/api/v1/threads", nil, viaDomain)
	var list struct{ Threads []threadListItem }
	if json.Unmarshal(w.Body.Bytes(), &list) != nil {
		t.Fatal(w.Body)
	}
	for _, th := range list.Threads {
		if th.ID == id && th.LatestSession != nil && th.LatestSession.SessionID == cmd.SessionID {
			return
		}
	}
	t.Fatal("running child session absent from conversation list")
}

func TestProgramProjectAndManualExclusion(t *testing.T) {
	h, _ := ownerDesk(t)
	project := newProject(t, h, "Kite")
	program := func(r *http.Request) {
		r.Header.Del("X-Alex-Web")
		r.Header.Del("Origin")
		r.Header.Del("Sec-Fetch-Site")
	}
	id := speak(t, h, "/api/v1/chat/send", withCC(map[string]string{"prompt": "写说明", "project_id": project}), program).ThreadID
	if got := listedIn(t, h, id); got != "Kite:" {
		t.Fatalf("program request in %q", got)
	}
	w := webCall(t, h, "POST", "/api/v1/chat/send", withCC(map[string]string{"prompt": "写文档", "filed_in": project}), program)
	if w.Code == 200 {
		t.Fatal("program may not set the owner-only override")
	}
}

// Put a page of operational notices ahead of an old dispatch. The first pass
// must leave a cursor, the second must find the old one and support undo.
func TestUnfiledReviewContinuesAndUndoes(t *testing.T) {
	h, _ := ownerDesk(t)
	ctx := t.Context()
	project := newProject(t, h, "Kite")
	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := h.store.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "main", AgentID: ag.ID, PersonaID: per.ID})
	if err != nil {
		t.Fatal(err)
	}
	var old domain.ThreadID
	for i := 0; i <= recentThreads+1; i++ {
		th, err := h.store.CreateThread(ctx, domain.Thread{Title: "旧任务", ChatID: ch.ID, AgentID: ag.ID, PersonaID: per.ID}, store.ByOwner)
		if err != nil {
			t.Fatal(err)
		}
		sender := "hub"
		if i < 2 {
			sender = "hub-control"
		}
		if _, err = h.store.AppendMessage(ctx, domain.Message{ChatID: ch.ID, ThreadID: th.ID, SenderType: "system", SenderID: sender, Content: "调整风筝"}); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			old = th.ID
		} else if i == 1 {
			if _, err = h.store.FileInProject(ctx, th.ID, store.Filed{By: store.ByOwner.By}); err != nil {
				t.Fatal(err)
			}
		}
	}
	judge := &projectJudge{sure: 0.99, word: "风筝", name: "Kite"}
	judge.serve(t, h)
	reviewUnfiled(ctx, h, true)
	if cursor, _ := h.store.GetSystemState(ctx, reviewCursor); cursor == "" || judge.count() != 0 {
		t.Fatalf("first pass: %q, %d asked", cursor, judge.count())
	}
	reviewUnfiled(ctx, h, true)
	reviewUnfiled(ctx, h, true)
	if got := listedIn(t, h, old); got != "Kite:alex" || judge.count() != 1 {
		t.Fatalf("second page: %q, %d asked", got, judge.count())
	}
	if f := filingNow(t, h); len(f.Moved) != 1 || len(f.For) != 1 || f.For[0] != project {
		t.Fatalf("no undo record: %+v", f)
	}
	if n, err := takeBackFiling(ctx, h, project, []domain.ThreadID{old}); err != nil || n != 1 {
		t.Fatalf("undo: %d %v", n, err)
	}
	reviewUnfiled(ctx, h, true)
	if got := listedIn(t, h, old); got != "" || judge.count() != 1 {
		t.Fatalf("asked after undo: %q, %d asked", got, judge.count())
	}
}
