package node

import (
	"path/filepath"
	"strings"
	"testing"
)

// A device keeps every event it ever sent, and the Hub confirms each one. What a
// confirmation costs must not grow with all that was said before.
func TestConfirmingAnEventDoesNotReadTheWholeJournal(t *testing.T) {
	ctx := t.Context()
	j, err := OpenJournal(ctx, filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Close() }()
	for _, q := range []string{
		`UPDATE outbound_events SET hub_acked=1 WHERE node_event_seq <= 1 AND hub_acked=0`,
		`SELECT node_event_seq FROM outbound_events WHERE node_event_seq > 1 AND hub_acked=0 ORDER BY node_event_seq ASC`,
	} {
		rows, err := j.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+q)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if said := strings.Join(plan, "; "); !strings.Contains(said, "idx_outbound_unacked") {
			t.Fatalf("%s\nreads what was confirmed long ago: %s", q, said)
		}
	}
}
