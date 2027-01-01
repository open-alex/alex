package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func deleteFrom(t *testing.T) (*Store, context.Context, domain.ChatID) {
	t.Helper()
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "work.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ch, err := s.UpsertChat(t.Context(), domain.Chat{Channel: "web", ExternalChatID: "main", AgentID: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	return s, t.Context(), ch.ID
}

// The owner clears a mission from his lists, and gets it back just as it was.
func TestAMissionIsDeletedAndRestoredAsItWas(t *testing.T) {
	for _, was := range []domain.MissionStatus{domain.MissionActive, domain.MissionCompleted, "paused"} {
		t.Run(string(was), func(t *testing.T) {
			s, ctx, _ := deleteFrom(t)
			project, err := s.SaveProject(ctx, Project{Name: "试用"})
			if err != nil {
				t.Fatal(err)
			}
			m, _, err := s.CreateLinkedMission(ctx, domain.Mission{AgentID: "agent", Title: "残留"}, "测试", nil, nil, "owner", project, "")
			if err != nil {
				t.Fatal(err)
			}
			if err = s.UpdateMissionStatus(ctx, m.ID, was); err != nil {
				t.Fatal(err)
			}
			listed := func() (total, inProject int) {
				t.Helper()
				page, err := s.ListMissionPage(ctx, "", "", 10)
				if err != nil {
					t.Fatal(err)
				}
				projects, err := s.ListProjects(ctx)
				if err != nil {
					t.Fatal(err)
				}
				return page.Total, len(projects[0].MissionIDs)
			}
			change := func(action string) error {
				return s.ChangeMission(ctx, m.ID, MissionChange{Revision: 1, Action: action})
			}
			if change("restore") == nil {
				t.Error("restored what was never deleted")
			}
			if err = change("delete"); err != nil {
				t.Fatal(err)
			}
			if total, in := listed(); total != 0 || in != 0 {
				t.Errorf("still listed: %d, %d in the project", total, in)
			}
			if change("delete") == nil || change("reopen") == nil {
				t.Error("a deleted mission was changed")
			}
			if err = change("restore"); err != nil {
				t.Fatal(err)
			}
			if got, revs, err := s.GetMission(ctx, m.ID); err != nil || got.Status != was || len(revs) != 1 {
				t.Errorf("%+v, %d revisions, %v", got, len(revs), err)
			}
			if total, in := listed(); total != 1 || in != 1 {
				t.Errorf("not listed again: %d, %d in the project", total, in)
			}
		})
	}
}

func TestAMissionAtWorkIsNotDeleted(t *testing.T) {
	s, ctx, ch := deleteFrom(t)
	for name, busy := range map[string]string{
		"a turn runs":    `UPDATE threads SET slot_state='running' WHERE mission_id=?`,
		"it waits":       `INSERT INTO mission_workspace(mission_id,control_json) VALUES(?,'{"revision":1,"wait_id":"trg_1"}') ON CONFLICT(mission_id) DO UPDATE SET control_json=excluded.control_json`,
		"it is to begin": `INSERT INTO mission_workspace(mission_id,control_json) VALUES(?,'{"revision":1,"phase":"queued"}') ON CONFLICT(mission_id) DO UPDATE SET control_json=excluded.control_json`,
	} {
		th, err := s.CreateThread(ctx, domain.Thread{ChatID: ch, AgentID: "agent", Title: name}, ByOwner)
		if err != nil {
			t.Fatal(err)
		}
		m, _, err := s.CreateLinkedMission(ctx, domain.Mission{AgentID: "agent", Title: name}, name, nil, nil, "owner", "", th.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.writer.ExecContext(ctx, busy, m.ID); err != nil {
			t.Fatal(err)
		}
		if s.ChangeMission(ctx, m.ID, MissionChange{Revision: 1, Action: "delete"}) == nil {
			t.Errorf("deleted while %s", name)
		}
		if got, _, err := s.GetMission(ctx, m.ID); err != nil || got.Status != domain.MissionActive {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

// What he only set up is a result too. It goes and comes back with the mission, and is
// done when the mission is.
func TestAResultWithNothingMadeFollowsItsMission(t *testing.T) {
	s, ctx, chat := deleteFrom(t)
	m, _, err := s.CreateLinkedMission(ctx, domain.Mission{AgentID: "agent", Title: "残留"}, "测试", nil, nil, "owner", "", "")
	if err != nil {
		t.Fatal(err)
	}
	thread, err := s.CreateThread(ctx, domain.Thread{ChatID: chat}, Origin{By: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetUpResult(ctx, m, thread.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	listed := func() []Result {
		t.Helper()
		list, err := s.ResultOutlines(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	if list := listed(); len(list) != 1 || list[0].Reached {
		t.Fatalf("set up: %+v", list)
	}
	if err = s.UpdateMissionStatus(ctx, m.ID, domain.MissionCompleted); err != nil {
		t.Fatal(err)
	}
	if list := listed(); len(list) != 1 || !list[0].Reached {
		t.Fatalf("completed: %+v", list)
	}
	if err = s.ChangeMission(ctx, m.ID, MissionChange{Revision: 1, Action: "delete"}); err != nil {
		t.Fatal(err)
	}
	if list := listed(); len(list) != 0 {
		t.Fatalf("deleted: %+v", list)
	}
	if err = s.ChangeMission(ctx, m.ID, MissionChange{Revision: 1, Action: "restore"}); err != nil {
		t.Fatal(err)
	}
	if list := listed(); len(list) != 1 || !list[0].Reached {
		t.Fatalf("restored: %+v", list)
	}
}

func TestDeskResumeOnlyReportsCompletionForSameRevision(t *testing.T) {
	s, ctx, ch := deleteFrom(t)
	th, err := s.CreateThread(ctx, domain.Thread{ChatID: ch, AgentID: "agent", Title: "整理记录"}, ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := s.CreateLinkedMission(ctx, domain.Mission{AgentID: "agent", Title: th.Title}, th.Title, nil, nil, "owner", "", th.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"complete", "shelve", "complete"} {
		change := MissionChange{Action: action, Revision: m.CurrentRevisionNo}
		if action == "complete" {
			change.Checked = &[]int{}
		}
		if err := s.ChangeMission(ctx, m.ID, change); err != nil {
			t.Fatal(err)
		}
		closed, _, err := s.GetMission(ctx, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		msg, err := s.AppendMessage(ctx, domain.Message{ChatID: ch, ThreadID: th.ID, SenderType: "user", SenderID: "web", Content: "再看看"})
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := s.ResumeDeskMission(ctx, m.ID, th.ID, msg.ID); err != nil || !ok {
			t.Fatalf("resume %s: %v", action, err)
		}
		if ok, err := s.ResumeDeskMission(ctx, m.ID, th.ID, msg.ID); err != nil || ok {
			t.Fatalf("duplicate resume %s: %v", action, err)
		}
		at, err := s.CompletedBeforeResume(ctx, m)
		if err != nil || action == "complete" && !at.Equal(closed.UpdatedAt) || action == "shelve" && !at.IsZero() {
			t.Fatalf("%s: %v %v", action, at, err)
		}
	}
	revised, _, err := s.ReviseMission(ctx, m.ID, "重订目标", nil, nil, "owner", "修改要求")
	if err != nil {
		t.Fatal(err)
	}
	if at, err := s.CompletedBeforeResume(ctx, revised); err != nil || !at.IsZero() {
		t.Fatalf("new revision inherited completion: %v %v", at, err)
	}
}
