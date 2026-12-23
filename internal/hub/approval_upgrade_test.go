package hub

import (
	"testing"
	"time"

	"github.com/open-alex/alex/internal/store"
)

// A database from before answers were confirmed: only what a session still waits
// for goes out, and nothing that was dealt with long ago.
func TestOwedAnswersOfAnOlderDatabase(t *testing.T) {
	r := newApprovalRig(t)
	old := r.ask("apr_old")
	d := r.connect(r.sess.ID)
	r.click(old, true)
	d.decisions()
	d.leave()
	r.now = r.now.Add(time.Minute)
	owed := r.ask("apr_owed")
	r.click(owed, true)
	if _, err := r.h.store.Writer().ExecContext(t.Context(), "ALTER TABLE approvals DROP COLUMN heard_at"); err != nil {
		t.Fatal(err)
	}
	var file string
	if err := r.h.store.Reader().QueryRowContext(t.Context(), "SELECT file FROM pragma_database_list WHERE name='main'").Scan(&file); err != nil {
		t.Fatal(err)
	}
	again, err := store.Open(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Close() })
	list, err := again.OwedAnswers(t.Context(), "")
	if err != nil || len(list) != 1 || list[0].ID != owed {
		t.Fatalf("%+v %v", list, err)
	}
}
