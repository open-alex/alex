package store

import (
	"slices"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func (m *matters) offers(title, question string) Choice {
	m.t.Helper()
	c, err := m.AskChoice(m.t.Context(), Choice{ID: domain.NewID("cho"), Thread: m.ids[title], Turn: "cmd_" + title, Question: question,
		Options: []ChoiceOption{{"甲", "快"}, {"乙", "慢"}}, Recommended: -1, At: time.Now()})
	if err != nil {
		m.t.Fatal(err)
	}
	return c
}

func (m *matters) state(id string) ChoiceState {
	m.t.Helper()
	c, err := m.GetChoice(m.t.Context(), id)
	if err != nil {
		m.t.Fatal(err)
	}
	return c.State
}

func TestAChoiceIsMadeOnce(t *testing.T) {
	m := newMatters(t).opens("导出", "")
	ctx, now := t.Context(), time.Now()
	c := m.offers("导出", "哪个？")
	if again := m.offers("导出", "哪个？"); again.ID != c.ID || len(again.Options) != 2 || again.Title != "导出" {
		t.Fatalf("%+v", again)
	}
	for i, want := range []bool{true, false} {
		if ok, err := m.PickChoice(ctx, c.ID, i, "web", "the answer", now); ok != want || err != nil {
			t.Fatal(i, ok, err)
		}
	}
	unsent := func(before time.Time) int {
		list, err := m.UnsentChoices(ctx, before)
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	if unsent(now) != 0 || unsent(now.Add(time.Minute)) != 1 {
		t.Fatal("which answers have not gone out")
	}
	// It could not be said, so it is still to be answered.
	if err := m.ReopenChoice(ctx, c.ID); err != nil || m.state(c.ID) != ChoiceOpen {
		t.Fatal(err, m.state(c.ID))
	}
	if ok, err := m.PickChoice(ctx, c.ID, 1, "web", "the answer", now); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := m.ChoiceSent(ctx, c.ID); err != nil || unsent(now.Add(time.Minute)) != 0 {
		t.Fatal(err)
	}
	if err := m.ReopenChoice(ctx, c.ID); err != nil || m.state(c.ID) != ChoicePicked {
		t.Fatal("asked again although the answer is there", err)
	}
	if id, err := m.EndChoice(ctx, c.Thread, ChoiceTyped, now); id != "" || err != nil {
		t.Fatal(id, err)
	}
}

func TestAConversationHasOneOpenChoice(t *testing.T) {
	m := newMatters(t).opens("导出", "").opens("文档", "")
	first, other := m.offers("导出", "哪个？"), m.offers("文档", "哪个？")
	next := m.offers("导出", "那这个呢？")
	if m.state(first.ID) != ChoiceReplaced || m.state(next.ID) != ChoiceOpen || m.state(other.ID) != ChoiceOpen {
		t.Fatal(m.state(first.ID), m.state(next.ID), m.state(other.ID))
	}
	// If the answer to the first cannot be said by now, the second one stands.
	if _, err := m.writer.ExecContext(t.Context(), `UPDATE owner_choices SET state='picked', request='x' WHERE id=?`, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.ReopenChoice(t.Context(), first.ID); err != nil || m.state(first.ID) != ChoicePicked || m.state(next.ID) != ChoiceOpen {
		t.Fatal(err, m.state(first.ID))
	}
}

func TestAChoiceEndsWithItsConversationOrGoal(t *testing.T) {
	m := newMatters(t)
	ctx, goal := t.Context(), m.goal("发布")
	m.opens("归档的", "").begins("做完的", domain.Thread{MissionID: goal}, "").opens("别的", "")
	away, done, other := m.offers("归档的", "哪个？"), m.offers("做完的", "哪个？"), m.offers("别的", "哪个？")
	yes := true
	if err := m.ChangeThread(ctx, m.ids["归档的"], "", &yes); err != nil {
		t.Fatal(err)
	}
	if err := m.UpdateMissionStatus(ctx, goal, domain.MissionActive); err != nil || m.state(done.ID) != ChoiceOpen {
		t.Fatal(err, m.state(done.ID))
	}
	if err := m.UpdateMissionStatus(ctx, goal, domain.MissionCompleted); err != nil {
		t.Fatal(err)
	}
	if m.state(away.ID) != ChoiceClosed || m.state(done.ID) != ChoiceClosed || m.state(other.ID) != ChoiceOpen {
		t.Fatal(m.state(away.ID), m.state(done.ID), m.state(other.ID))
	}
	if c, _ := m.GetChoice(ctx, away.ID); time.Since(c.Ended).Abs() > time.Minute {
		t.Fatalf("ended %s", c.Ended)
	}
	// A question brings back what was put away.
	m.offers("归档的", "再问一个？")
	var archived string
	if err := m.reader.QueryRowContext(ctx, `SELECT archived_at FROM threads WHERE id=?`, m.ids["归档的"]).Scan(&archived); err != nil || archived != "" {
		t.Fatal(archived, err)
	}
	open, err := m.OpenChoices(ctx, "")
	if err != nil || len(open) != 2 || !slices.ContainsFunc(open, func(c Choice) bool { return c.ID == other.ID }) {
		t.Fatalf("%+v %v", open, err)
	}
}
