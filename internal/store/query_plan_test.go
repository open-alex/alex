package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"sync"
	"testing"
	"time"

	"modernc.org/sqlite"
)

// heard keeps what a store asks its database, so that a test looks at the query that is
// really sent and not at a copy of it.
type heard struct {
	mu   sync.Mutex
	said []sentQuery
}

type sentQuery struct {
	text string
	args []driver.NamedValue
}

type heardConn struct {
	driver.Conn
	by *heard
}

type heardDriver struct{ by *heard }

func (d heardDriver) Open(name string) (driver.Conn, error) {
	c, err := (&sqlite.Driver{}).Open(name)
	return heardConn{c, d.by}, err
}

func (c heardConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.by.mu.Lock()
	c.by.said = append(c.by.said, sentQuery{q, args})
	c.by.mu.Unlock()
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}

var hearing = sync.OnceValue(func() *heard {
	h := &heard{}
	sql.Register("sqlite-heard", heardDriver{h})
	return h
})

// plansOf tells how the database goes about everything that do asks it.
func plansOf(t *testing.T, s *Store, do func(*Store)) (plans []string) {
	t.Helper()
	h := hearing()
	reader, err := sql.Open("sqlite-heard", "file:"+s.path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	h.said = nil
	do(&Store{path: s.path, writer: s.writer, reader: reader})
	said := h.said
	for _, q := range said {
		args := make([]any, len(q.args))
		for i, a := range q.args {
			args[i] = a.Value
		}
		rows, err := s.reader.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+q.text, args...)
		if err != nil {
			t.Fatal(err)
		}
		var steps []string
		for rows.Next() {
			var id, parent, unused int
			var step string
			if err := rows.Scan(&id, &parent, &unused, &step); err != nil {
				t.Fatal(err)
			}
			steps = append(steps, step)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		plans = append(plans, strings.Join(steps, "; "))
	}
	return plans
}

// What is under way is a handful of rows in tables that keep everything there ever was.
// It is asked for with every page and every stop, and may not cost what the past holds.
func TestWhatIsUnderWayIsFoundWithoutReadingThePast(t *testing.T) {
	s, _ := openTestStore(t)
	for name, tc := range map[string]struct {
		index string
		ask   func(*Store)
	}{
		"turns":                   {"idx_instruction_live", func(s *Store) { _, _ = s.LiveTurns(t.Context(), "") }},
		"turns of a conversation": {"idx_instruction_live", func(s *Store) { _, _ = s.LiveTurns(t.Context(), "thr_1") }},
		"turns to deliver":        {"idx_instruction_live", func(s *Store) { _, _ = s.OpenDeliveries(t.Context()) }},
		"words that wait":         {"idx_followup_live", func(s *Store) { _, _ = s.Followups(t.Context(), "thr_1") }},
		"steps of a session":      {"idx_tool_runs_open", func(s *Store) { _, _ = s.OpenToolRuns(t.Context(), "ses_1") }},
		"steps to end":            {"idx_tool_runs_open", func(s *Store) { _, _ = s.FinalizeRunningToolRuns(t.Context(), "ses_1", "", time.Now()) }},
		"steps left by a crash":   {"idx_tool_runs_open", func(s *Store) { _, _ = s.FinalizeOrphanedToolRuns(t.Context(), time.Now()) }},
		"messages to send":        {"idx_outbox_waiting", func(s *Store) { _, _ = s.ListOutbox(t.Context(), "pending") }},
	} {
		plans := plansOf(t, s, tc.ask)
		if len(plans) != 1 || !strings.Contains(plans[0], tc.index) {
			t.Errorf("%s: %q does not go by %s", name, plans, tc.index)
		}
	}
}
