package store

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestAGroupIsRememberedAsTheOwnerLeftIt(t *testing.T) {
	st, _ := openTestStore(t)
	ctx, now := t.Context(), time.Now().UTC().Truncate(time.Second)
	join := func(g domain.Group) domain.Group {
		t.Helper()
		g.Bot, g.ChatID, g.JoinedAt = "bot", "oc_1", now
		got, err := st.JoinGroup(ctx, g)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	join(domain.Group{ProfileID: "p", Name: "发布群", AddedBy: "ou_a"})
	if first, err := st.GreetGroup(ctx, "bot", "oc_1", now); !first || err != nil {
		t.Fatal(first, err)
	}
	if again, err := st.GreetGroup(ctx, "bot", "oc_1", now); again || err != nil {
		t.Fatal("greeted twice", err)
	}
	if err := st.SwitchGroup(ctx, "bot", "oc_1", now); err != nil {
		t.Fatal(err)
	}
	// Somebody mentions it, which says neither who added it nor how the group is called.
	if g := join(domain.Group{ProfileID: "p"}); g.Name != "发布群" || g.AddedBy != "ou_a" || !g.ClosedAt.Equal(now) || g.GreetedAt.IsZero() {
		t.Fatalf("%+v", g)
	}
	if err := st.LeaveGroup(ctx, "bot", "oc_1", now); err != nil {
		t.Fatal(err)
	}
	if g := join(domain.Group{AddedBy: "ou_b"}); g.AddedBy != "ou_b" || g.ClosedAt.IsZero() || !g.GreetedAt.IsZero() || !g.LeftAt.IsZero() {
		t.Fatalf("back in it: %+v", g)
	}
	if err := st.SwitchGroup(ctx, "bot", "oc_2", now); err == nil {
		t.Fatal("switched a group nobody knows")
	}
}

func TestAQuestionMovesOnlyFromWhereItStands(t *testing.T) {
	st, _ := openTestStore(t)
	ctx, now := t.Context(), time.Now().UTC()
	ask := func(key, bot, chat string, ago time.Duration) domain.GroupAsk {
		t.Helper()
		a, err := st.TakeAsk(ctx, domain.GroupAsk{Key: key, Bot: bot, ChatID: chat, Topic: key, MessageID: key, Asker: "ou_a", Question: "问 " + key, State: domain.AskWaiting, CreatedAt: now.Add(-ago)})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	first, second, other := ask("k1", "b", "c", 3*time.Hour), ask("k2", "b", "c", time.Minute), ask("k3", "b2", "c2", time.Second)
	if _, err := st.TakeAsk(ctx, domain.GroupAsk{Key: "k1"}); !errors.Is(err, ErrAskTaken) {
		t.Fatalf("taken twice: %v", err)
	}
	if n, told, err := st.AskedSince(ctx, "c", "ou_a", now.Add(-time.Hour)); n != 1 || told || err != nil {
		t.Fatal(n, told, err)
	}
	open, err := st.OpenAsks(ctx)
	if err != nil || !slices.EqualFunc(open, []string{first.ID, second.ID, other.ID}, func(a domain.GroupAsk, id string) bool { return a.ID == id }) {
		t.Fatalf("%+v %v", open, err)
	}
	first.State, first.Draft, first.Why, first.Found, first.Tokens, first.EndedAt = domain.AskUnsure, "稿", "因", []domain.AskFinding{{Kind: "secret", Text: "句"}}, 7, now
	if moved, err := st.MoveAsk(ctx, first, domain.AskWorking); moved || err != nil {
		t.Fatal("it was not worked on", err)
	}
	if moved, err := st.MoveAsk(ctx, first, domain.AskWaiting, domain.AskWorking); !moved || err != nil {
		t.Fatal(err)
	}
	if mine, err := st.AsksForOwner(ctx, now); err != nil || len(mine) != 1 || mine[0].Draft != "稿" || mine[0].Found[0].Text != "句" || mine[0].Tokens != 7 || !mine[0].EndedAt.Equal(now) {
		t.Fatalf("%+v %v", mine, err)
	}
	if open, err := st.WithdrawAsk(ctx, first.ID, now); !open || err != nil {
		t.Fatal(open, err)
	}
	if gone, err := st.GetAsk(ctx, first.ID); err != nil || gone.State != domain.AskWithdrawn || gone.Question+gone.Draft != "" || len(gone.Found) != 0 {
		t.Fatalf("%+v %v", gone, err)
	}
	if stopped, err := st.StopAsks(ctx, "b", "", "关了", now, domain.AskWaiting, domain.AskWorking); err != nil || len(stopped) != 1 || stopped[0].ID != second.ID {
		t.Fatalf("%+v %v", stopped, err)
	}
	if still, err := st.GetAsk(ctx, other.ID); err != nil || still.State != domain.AskWaiting {
		t.Fatalf("the other bot was stopped, too: %+v %v", still, err)
	}
	other.State = domain.AskAnswered
	if _, err := st.MoveAsk(ctx, other, domain.AskWaiting); err != nil {
		t.Fatal(err)
	}
	uses, err := st.GroupUsesSince(ctx, now.Add(-24*time.Hour))
	if err != nil || uses[[2]string{"b", "c"}] != (GroupUse{Tokens: 7}) || uses[[2]string{"b2", "c2"}] != (GroupUse{Answered: 1}) {
		t.Fatalf("%+v %v", uses, err)
	}
}

func TestHowDraftsWereLookedAtIsKeptForAMonth(t *testing.T) {
	st, _ := openTestStore(t)
	now := time.Now().UTC()
	look := EgressCheck{AskID: "ask_1", Look: 1, Hash: "h", Sure: map[string]float64{"private": 0.3}, Found: []string{"private"}, Took: 1500 * time.Millisecond, CameTo: "rewrite", At: now.Add(-31 * 24 * time.Hour)}
	if err := st.AddEgressChecks(t.Context(), []EgressCheck{look}); err != nil {
		t.Fatal(err)
	}
	if list, err := st.EgressChecks(t.Context(), "ask_1"); err != nil || len(list) != 1 || list[0].Sure["private"] != 0.3 || list[0].Took != look.Took {
		t.Fatalf("%+v %v", list, err)
	}
	look.AskID, look.At = "ask_2", now
	if err := st.AddEgressChecks(t.Context(), []EgressCheck{look}); err != nil {
		t.Fatal(err)
	}
	if list, err := st.EgressChecks(t.Context(), "ask_1"); err != nil || len(list) != 0 {
		t.Fatalf("still there: %+v %v", list, err)
	}
}
