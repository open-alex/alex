package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
)

func TestMissionLinksExistingConversation(t *testing.T) {
	sb := NewSandbox(t, 2, false)
	ag, _, err := sb.Hub.EnsureDefaults(sb.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	makeMission := func() domain.Mission {
		m, _, err := sb.Store.CreateMission(sb.Ctx, domain.Mission{AgentID: ag.ID, Title: "网页发布"}, "上线前完成检查", nil, nil, "owner")
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	mission := makeMission()
	ordinary, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{Channel: "web", Harness: domain.HarnessFake, NodeName: "host-a", Prompt: "第一次讨论"})
	if err != nil {
		t.Fatal(err)
	}
	sb.WaitThreadStatus(ordinary.ThreadID, "completed")
	req := hub.MissionInstructRequest{Instruction: "核对发布清单", ThreadID: ordinary.ThreadID, Harness: domain.HarnessFake, NodeName: "host-a"}
	if _, err := sb.Hub.InstructMission(sb.Ctx, mission.ID, req); err == nil {
		sb.WaitThreadStatus(ordinary.ThreadID, "completed")
		th, _ := sb.Store.GetThread(sb.Ctx, ordinary.ThreadID)
		items, _ := sb.Store.ListMissionMailbox(sb.Ctx, mission.ID)
		t.Fatalf("unlinked thread accepted; thread mission=%q, mailbox=%s", th.MissionID, items[0].Status)
	}
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1/api/v1/missions/"+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:3456"
		r.Header.Set("Origin", "http://127.0.0.1")
		r.Header.Set("X-Alex-Web", "1")
		rr := httptest.NewRecorder()
		sb.Hub.Handler().ServeHTTP(rr, r)
		return rr
	}
	attach := func(m domain.Mission) *httptest.ResponseRecorder {
		return call(http.MethodPost, string(m.ID)+"/threads", `{"thread_id":"`+string(ordinary.ThreadID)+`"}`)
	}
	for range 2 {
		if got := attach(mission); got.Code != 200 {
			t.Fatalf("attach %d %s", got.Code, got.Body)
		}
	}
	other := makeMission()
	if got := attach(other); got.Code != 409 {
		t.Fatalf("reparent %d", got.Code)
	}
	if _, err := sb.Hub.InstructMission(sb.Ctx, other.ID, req); err == nil {
		t.Fatal("cross-mission instruction accepted")
	}
	check := func() {
		rr := call(http.MethodGet, string(mission.ID), "")
		var out struct {
			Threads []domain.Thread `json:"threads"`
		}
		if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &out) != nil || len(out.Threads) != 1 || out.Threads[0].ID != ordinary.ThreadID || out.Threads[0].MissionID != mission.ID {
			t.Fatalf("mission details %s", rr.Body)
		}
	}
	check()
	messages, _ := sb.Store.ListMessages(sb.Ctx, ordinary.ThreadID, 10)
	if len(messages) != 2 {
		t.Fatal("association unexpectedly dispatched work")
	}
	res, err := sb.Hub.InstructMission(sb.Ctx, mission.ID, req)
	if err != nil || !res.Dispatched || res.SendResult == nil || res.SendResult.ThreadID != ordinary.ThreadID || res.SendResult.SessionID != ordinary.SessionID {
		t.Fatalf("cannot continue existing session: %+v %v", res, err)
	}
	sb.WaitThreadStatus(ordinary.ThreadID, "completed")
	check()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		items, _ := sb.Store.ListMissionMailbox(sb.Ctx, mission.ID)
		if len(items) == 1 && items[0].Status == "done" && items[0].SessionID == ordinary.SessionID {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("finished conversation left instruction in flight")
}
