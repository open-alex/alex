package store

import (
	"cmp"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

// A title takes a while to come, and the conversation goes on in the meantime.
func TestNameThreadLooksAgainWhenItWrites(t *testing.T) {
	s, _ := openTestStore(t)
	for what, c := range map[string]struct {
		mission  domain.MissionID
		openedBy string // a mission just for it
		called   string // which is
		goal     string // if it is not in the same words
		before   func(domain.ThreadID)
		want     string
	}{
		"nothing happened":                      {want: "报税退回的原因"},
		"it joined a mission":                   {mission: "mis_tax", want: "在吗"},
		"a small thing was opened for a change": {openedBy: "coordinator", called: "在吗", want: "报税退回的原因"},
		"that has a name of its own":            {openedBy: "coordinator", called: "撤销「税号」", want: "在吗"},
		"he made it a goal":                     {openedBy: "owner", called: "在吗", want: "在吗"},
		"a long one is cut":                     {openedBy: "owner", called: "在吗…", goal: "在吗，在就把税单都退回来", want: "在吗…"},
		"it is to wait for something":           {openedBy: "owner", called: "在吗", goal: "把税号改对", want: "报税退回的原因"},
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
		if c.openedBy != "" {
			m, _, err := s.CreateMission(t.Context(), domain.Mission{Title: c.called}, cmp.Or(c.goal, "在吗"), nil, nil, c.openedBy)
			if err != nil {
				t.Fatal(err)
			}
			c.mission = m.ID
		}
		first := "在吗"
		if c.goal != "" {
			first = c.called
		}
		th, err := s.CreateThread(t.Context(), domain.Thread{Title: first, MissionID: c.mission}, ByOwner)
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
		if ask, err := s.AskForTitle(t.Context(), th.ID, of[2]); err != nil || ask != (c.want == "报税退回的原因" || c.before != nil) {
			t.Errorf("%s: asked %v %v", what, ask, err)
		}
		if err := s.NameChange(t.Context(), c.mission, "税号改对"); err != nil { // not yet, or not at all
			t.Fatal(err)
		}
		ok, err := s.NameThread(t.Context(), th.ID, of[:2], first, "报税退回的原因")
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
		if c.openedBy != "" {
			if m, _, err := s.GetMission(t.Context(), c.mission); err != nil || ok && m.Title != c.want || !ok && m.Title != c.called {
				t.Errorf("%s: the mission is called %q %v", what, m.Title, err)
			}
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
