package store

import (
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

// Nobody noted it before. It shows in where the conversation had been when it put its goal off.
func TestOlderGoalsInTheDefaultProjectAreToldApart(t *testing.T) {
	ctx := t.Context()
	s, dir := openTestStore(t)
	project := map[string]string{}
	for name, policy := range map[string]string{"home": `{"default":true}`, "other": `{"default":false}`, "plain": ""} {
		id, err := s.SaveProject(ctx, Project{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.writer.ExecContext(ctx, `UPDATE projects SET policy_json=? WHERE id=?`, policy, id); err != nil {
			t.Fatal(err)
		}
		project[name] = id
	}
	chat, err := s.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "web:1"})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]domain.MissionID{}
	for _, one := range []struct{ name, project, cwd, control string }{
		{"nobody said", "home", ".", `{"put_off":true}`},
		{"in its directory", "home", "/work/app", `{"put_off":true}`},
		{"not put off", "home", ".", `{}`},
		{"no control", "home", ".", ""},
		{"not the default", "other", ".", `{"put_off":true}`},
		{"no policy", "plain", ".", `{"put_off":true}`},
	} {
		m, _, err := s.CreateLinkedMission(ctx, domain.Mission{Title: one.name, AgentID: "a"}, one.name, nil, nil, "owner", project[one.project], "")
		if err != nil {
			t.Fatal(err)
		}
		th, err := s.CreateThread(ctx, domain.Thread{ChatID: chat.ID, MissionID: m.ID}, ByOther)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO sessions(id,thread_id,node_id,harness,cwd,created_at,updated_at) VALUES(?,?,'n','cc',?,'2026-01-01T00:00:00Z','')`, []any{"before " + one.name, th.ID, one.cwd}},
			{`INSERT INTO sessions(id,thread_id,node_id,harness,cwd,created_at,updated_at) VALUES(?,?,'n','cc','/work/app','2999-01-01T00:00:00Z','')`, []any{"woken " + one.name, th.ID}},
			{`UPDATE mission_workspace SET control_json=? WHERE mission_id=?`, []any{one.control, m.ID}},
		} {
			if _, err = s.writer.ExecContext(ctx, q.sql, q.args...); err != nil {
				t.Fatal(err)
			}
		}
		ids[one.name] = m.ID
	}
	if _, err = s.writer.ExecContext(ctx, `ALTER TABLE mission_workspace DROP COLUMN by_default`); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(ctx, dir+"/alex.db"); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	got, err := s.InDefaultProject(ctx)
	if err != nil || len(got) != 1 || !got[ids["nobody said"]] {
		t.Fatalf("%v of %v, %v", got, ids, err)
	}
}
