package store

import (
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

// A title takes a while to come, and the conversation goes on in the meantime.
func TestNameThreadLooksAgainWhenItWrites(t *testing.T) {
	s, _ := openTestStore(t)
	for what, c := range map[string]struct {
		mission domain.MissionID
		before  func(domain.ThreadID)
		want    string
	}{
		"nothing happened":    {want: "报税退回的原因"},
		"it joined a mission": {mission: "mis_tax", want: "在吗"},
		"he gave it a title": {want: "今年的税", before: func(id domain.ThreadID) {
			if _, err := s.writer.ExecContext(t.Context(), `UPDATE threads SET title='今年的税' WHERE id=?`, string(id)); err != nil {
				t.Fatal(err)
			}
		}},
		"he took a sentence back": {want: "在吗", before: func(id domain.ThreadID) {
			if _, err := s.RecallMessageByExternalID(t.Context(), "om_2_"+string(id)); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		th, err := s.CreateThread(t.Context(), domain.Thread{Title: "在吗", MissionID: c.mission}, ByOwner)
		if err != nil {
			t.Fatal(err)
		}
		var of []domain.MessageID
		for i, text := range []string{"在吗", "税单怎么退回来了", "那怎么改"} {
			of = append(of, speak(t, s, domain.Message{ThreadID: th.ID, SenderType: "user", Direction: "inbound", Content: text, ExternalMsgID: "om_" + string(rune('1'+i)) + "_" + string(th.ID)}).ID)
		}
		if c.before != nil {
			c.before(th.ID)
		}
		ok, err := s.NameThread(t.Context(), th.ID, of[:2], "在吗", "报税退回的原因")
		if err != nil || ok != (c.want == "报税退回的原因") {
			t.Errorf("%s: %v %v", what, ok, err)
		}
		title := func() string {
			got, err := s.GetThread(t.Context(), th.ID)
			if err != nil {
				t.Fatal(err)
			}
			return got.Title
		}
		if got := title(); got != c.want {
			t.Errorf("%s: called %q", what, got)
		}
		if !ok {
			continue
		}
		// The name was not made of the last sentence, but it was of the second.
		for i, want := range []bool{true, true, false} {
			if named, err := s.NamedAfter(t.Context(), th.ID, of[i]); err != nil || named != want {
				t.Errorf("made of sentence %d: %v %v", i+1, named, err)
			}
		}
		if err := s.Unsay(t.Context(), th.ID, "税单怎么退回来了", "报税退回的原因", "在吗"); err != nil || title() != "在吗" {
			t.Errorf("called %q %v", title(), err)
		}
		if v, _ := s.GetSystemState(t.Context(), namedAfter+string(th.ID)); v != "" {
			t.Errorf("kept %s", v)
		}
	}
}
