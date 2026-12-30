package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// What he had put in a project with the program before counts as filed when the new
// one first starts, and only then. A suggestion does not.
func TestFiledBeforeTheTimeWasNoted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alex.db")
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.UpsertNode(t.Context(), domain.Node{ID: "mac", Name: "mac"}); err != nil {
		t.Fatal(err)
	}
	list := []protocol.DeviceSession{{Source: "codex", ID: "his"}, {Source: "codex", ID: "guess"}, {Source: "codex", ID: "none"}}
	if err = s.SaveDeviceSessions(t.Context(), "mac", protocol.DeviceSessions{Sessions: list, Sources: []protocol.SessionSource{{Source: "codex"}}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err = s.writer.Exec(`UPDATE device_sessions SET project_id='prj',project_by=iif(session_id='his','owner','suggested') WHERE session_id<>'none';
 ALTER TABLE device_sessions DROP COLUMN filed_at`); err != nil {
		t.Fatal(err)
	}
	var first time.Time
	for range 2 {
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
		if s, err = Open(t.Context(), path); err != nil {
			t.Fatal(err)
		}
		page, err := s.DeviceSessions(t.Context(), DeviceSessionQuery{Node: "mac", Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		for _, one := range page.Sessions {
			if one.Filed.IsZero() == (one.ID == "his") {
				t.Errorf("%s was filed at %v", one.ID, one.Filed)
			}
			if one.ID == "his" && first.IsZero() {
				first = one.Filed
			} else if one.ID == "his" && !one.Filed.Equal(first) {
				t.Errorf("filed anew at every start: %v, %v", first, one.Filed)
			}
		}
	}
	if time.Since(first).Abs() > time.Minute {
		t.Errorf("filed at %v", first)
	}
	_ = s.Close()
}

// Better reading of the records reaches what is here already, once, and nothing is
// lost while the device has not answered.
func TestImportedWordsAreReadOnceMore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alex.db")
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err = s.UpsertNode(t.Context(), domain.Node{ID: "mac", Name: "mac"}); err != nil {
		t.Fatal(err)
	}
	one := protocol.DeviceSession{Source: "cursor", ID: "his", Updated: time.Now().UTC().Truncate(time.Second)}
	if err = s.SaveDeviceSessions(t.Context(), "mac", protocol.DeviceSessions{Sessions: []protocol.DeviceSession{one}, Sources: []protocol.SessionSource{{Source: "cursor"}}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = s.SaveSessionWords(t.Context(), "mac", one, []protocol.SpokenLine{{Mine: true, Text: "as before"}}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err = s.writer.Exec(`DELETE FROM system_state WHERE key='device_words_reread'`); err != nil {
		t.Fatal(err)
	}
	reopen := func(want int) {
		t.Helper()
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
		if s, err = Open(t.Context(), path); err != nil {
			t.Fatal(err)
		}
		left, err := s.WordsToImport(t.Context(), "mac")
		if err != nil || len(left) != want {
			t.Fatalf("to read: %v %v, want %d", left, err, want)
		}
		lines, err := s.SessionWords(t.Context(), "mac", "cursor", "his", 0, 10)
		if err != nil || len(lines) != 1 {
			t.Fatalf("lines: %v %v", lines, err)
		}
	}
	reopen(1)
	if err = s.SaveSessionWords(t.Context(), "mac", one, []protocol.SpokenLine{{Mine: true, Text: "read anew"}}, ""); err != nil {
		t.Fatal(err)
	}
	reopen(0)
}
