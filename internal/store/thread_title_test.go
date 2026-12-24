package store

import (
	"strings"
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
		th, err := s.CreateThread(t.Context(), domain.Thread{Title: "在吗", MissionID: c.mission})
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
		for _, back := range []struct{ id, want string }{{"om_3_", "报税退回的原因"}, {"om_2_", "在吗"}} {
			if _, err := s.RecallMessageByExternalID(t.Context(), back.id+string(th.ID)); err != nil {
				t.Fatal(err)
			}
			if got := title(); got != back.want {
				t.Errorf("without %s: called %q", back.id, got)
			}
		}
		if v, _ := s.GetSystemState(t.Context(), namedAfter+string(th.ID)); strings.Contains(v, "报税") {
			t.Errorf("kept %s", v)
		}
	}
}
