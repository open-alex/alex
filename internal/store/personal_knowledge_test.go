package store

import (
	"github.com/open-alex/alex/internal/larkarchive"
	"testing"
	"time"
)

func TestPersonalKnowledgeFollowsEvidence(t *testing.T) {
	for _, reason := range []string{"recalled", "edited", "expired", "access", "gap", "left", "remove", "forget", "document", "re-extract"} {
		t.Run(reason, func(t *testing.T) {
			st, _ := openTestStore(t)
			ctx, now := t.Context(), time.Now()
			v, e := NewVault(st, make([]byte, 32))
			if e != nil {
				t.Fatal(e)
			}
			s := PersonalSource{ID: "test", Binding: larkarchive.Binding{Pin: "original", DocIDs: []string{"e"}}, Agent: true, Enabled: true, Days: 1}
			m := larkarchive.Record{Kind: "message", ID: "e", Chat: "team", Text: "original", At: now.UnixMilli()}
			if reason == "document" {
				m.Kind = "document"
				m.Chat = ""
			}
			save := func(rows ...larkarchive.Record) {
				t.Helper()
				if e := v.SavePersonal(ctx, s, rows, now); e != nil {
					t.Fatal(e)
				}
				s.Version++
			}
			save(m)
			read := func() PersonalRecord {
				rows, e := v.PersonalSearch(ctx, s, "", false, now)
				if e != nil || len(rows) != 1 {
					t.Fatal(rows, e)
				}
				return rows[0]
			}
			r := read()
			r.Draft = "approved conclusion"
			if e = v.PersonalTask(ctx, s, r, "", "draft"); e != nil {
				t.Fatal(e)
			}
			r = read()
			notes := func(id string, want int) {
				t.Helper()
				rows, e := v.PersonalNotes(ctx, s, "conclusion", id, 5, now)
				if e != nil || len(rows) != want {
					t.Fatal(reason, e, rows)
				}
			}
			notes("", 0)
			if e = v.ReviewPersonal(ctx, s, r.Key, "old-review", "", now); e == nil {
				t.Fatal("stale review")
			}
			for range 2 {
				if e = v.ReviewPersonal(ctx, s, r.Key, r.Review, "", now); e != nil {
					t.Fatal(e)
				}
			}
			r = read()
			if r.NoteID == "" {
				t.Fatal("missing reference")
			}
			notes("", 1)
			notes(r.NoteID, 1)
			switch reason {
			case "remove":
				e = v.ReviewPersonal(ctx, s, r.Key, "", r.NoteID, now)
				if e != nil || read().Draft == "" {
					t.Fatal(e)
				}
			case "forget":
				if e = v.ForgetPersonal(ctx, s); e != nil {
					t.Fatal(e)
				}
			case "recalled", "document":
				m.Deleted = true
				save(m)
				m.Deleted = false
				save(m)
			case "edited":
				m.At++
				m.Text = "new"
				save(m)
			case "expired":
				now = now.Add(25 * time.Hour)
			case "access":
				s.Agent = false
				save()
			case "gap":
				s.Gap = true
				save()
			case "left":
				s.DeniedChats = map[string]bool{"team": true}
				save()
			case "re-extract":
				if e = v.PersonalTask(ctx, s, r, "draft", "extracting"); e != nil {
					t.Fatal(e)
				}
			}
			notes("", 0)
			notes(r.NoteID, 0)
		})
	}
}
