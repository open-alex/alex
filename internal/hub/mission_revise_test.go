package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestMissionReviseFields(t *testing.T) {
	ctx := t.Context()
	h := newTestHub(t)
	handler := h.Handler()
	m, first, err := h.store.CreateMission(ctx, domain.Mission{AgentID: "a", Title: "test"}, "initial",
		[]string{"c1", "c2"}, []string{"m1", "m2"}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	history := []domain.MissionRevision{first}
	for _, step := range []struct {
		body                    string
		constraints, milestones []string
	}{
		{`{"goal":"replace C","constraints":["c3"]}`, []string{"c3"}, first.Milestones},
		{`{"goal":"replace M","milestones":["m3"]}`, []string{"c3"}, []string{"m3"}},
		{`{"goal":"omit"}`, []string{"c3"}, []string{"m3"}},
		{`{"goal":"null","constraints":null,"milestones":null}`, []string{"c3"}, []string{"m3"}},
		{`{"goal":"clear C","constraints":[],"milestones":null}`, []string{}, []string{"m3"}},
		{`{"goal":"restore C","constraints":["c4"]}`, []string{"c4"}, []string{"m3"}},
		{`{"goal":"clear M","milestones":[]}`, []string{"c4"}, []string{}},
		{`{"goal":"keep clear","constraints":null}`, []string{"c4"}, []string{}},
	} {
		req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/missions/"+string(m.ID)+"/revise", strings.NewReader(step.body))
		asOwner(req)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d: %s", step.body, rec.Code, rec.Body)
		}
		var out struct{ Revision domain.MissionRevision }
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		got := out.Revision
		if !reflect.DeepEqual(got.Constraints, step.constraints) || !reflect.DeepEqual(got.Milestones, step.milestones) {
			t.Errorf("%s: constraints=%#v milestones=%#v, want %#v and %#v", step.body, got.Constraints, got.Milestones, step.constraints, step.milestones)
		}
		history = append(history, got)
	}
	head, revs, err := h.store.GetMission(ctx, m.ID)
	if err != nil || head.CurrentRevisionNo != len(history) || !reflect.DeepEqual(revs, history) {
		t.Fatalf("stored revisions differ from responses: %+v, err=%v", revs, err)
	}
}

func TestMissionReviseGoalEntrypoints(t *testing.T) {
	for _, entry := range []string{"instruct", "mcp"} {
		t.Run(entry, func(t *testing.T) {
			ctx := t.Context()
			h := newTestHub(t)
			m, first, err := h.store.CreateMission(ctx, domain.Mission{AgentID: "a", Title: "test"}, "old",
				[]string{"c1", "c2"}, []string{"m1", "m2"}, "owner")
			if err != nil {
				t.Fatal(err)
			}
			switch entry {
			case "instruct":
				h.missionDispatchFn = func(context.Context, SendRequest) (SendResult, error) {
					return SendResult{ThreadID: "thr_test", SessionID: "ses_test"}, nil
				}
				_, err = h.InstructMission(ctx, m.ID, MissionInstructRequest{Goal: "new", Instruction: "continue"})
			case "mcp":
				_, err = h.Gateway().execute(ctx, domain.Session{ID: "ses_test"}, domain.Thread{MissionID: m.ID}, "owner",
					"alex_mission_revise", json.RawMessage(`{"goal":"new","reason":"adjust"}`))
			}
			if err != nil {
				t.Fatal(err)
			}
			_, revs, err := h.store.GetMission(ctx, m.ID)
			if err != nil || len(revs) != 2 {
				t.Fatalf("revisions=%+v err=%v", revs, err)
			}
			got := revs[1]
			if got.Goal != "new" || !reflect.DeepEqual(got.Constraints, first.Constraints) || !reflect.DeepEqual(got.Milestones, first.Milestones) {
				t.Fatalf("goal=%q constraints=%#v milestones=%#v", got.Goal, got.Constraints, got.Milestones)
			}
		})
	}
}
