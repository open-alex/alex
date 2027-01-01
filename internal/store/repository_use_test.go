package store

import (
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestWorkAt(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	if _, err := s.writer.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
		t.Fatal(err)
	}
	for _, one := range []struct{ thread, cwd, archived string }{
		{"a", "/w/app", ""}, {"a", "/w/app/web", ""}, {"b", "/w/application", ""}, {"c", "/w/app", "2027-01-01T00:00:00Z"}, {"d", "/w/app/x", ""},
	} {
		if _, err := s.writer.ExecContext(ctx, `INSERT OR IGNORE INTO threads(id,chat_id,agent_id,archived_at,created_at,updated_at) VALUES(?,'c','a',?,'','')`, one.thread, one.archived); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateSession(ctx, domain.Session{ThreadID: domain.ThreadID(one.thread), NodeID: "n", Harness: domain.HarnessFake, CWD: one.cwd}); err != nil {
			t.Fatal(err)
		}
	}
	if busy, talks, err := s.WorkAt(ctx, "n", "/w/app"); err != nil || busy || talks != 2 {
		t.Fatal(busy, talks, err)
	}
	if _, talks, err := s.WorkAt(ctx, "m", "/w/app"); err != nil || talks != 0 {
		t.Fatal(talks, err)
	}
}
