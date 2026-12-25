package store

import (
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestANewConversationSaysWhoseIdeaItWas(t *testing.T) {
	ctx := t.Context()
	s, _ := openTestStore(t)
	if th, err := s.CreateThread(ctx, domain.Thread{Title: "没说清"}, Origin{From: "thr_x"}); err == nil {
		t.Fatalf("%s was opened without saying whose idea it was", th.ID)
	}
	first, err := s.CreateThread(ctx, domain.Thread{Title: "接手"}, ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.CreateThread(ctx, domain.Thread{Title: "升级依赖"}, Origin{By: "owner", From: first.ID})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Origins(ctx, []domain.ThreadID{first.ID, second.ID, "thr_gone"})
	if err != nil || len(got) != 2 || got[first.ID] != ByOwner || got[second.ID] != (Origin{By: "owner", From: first.ID}) {
		t.Fatalf("%+v %v", got, err)
	}
}

// Nobody noted it before. Only a scheduled task is certain by its chat.
func TestOlderConversationsStayOpenAndUnguessed(t *testing.T) {
	ctx := t.Context()
	s, dir := openTestStore(t)
	ids := map[string]domain.ThreadID{}
	for _, channel := range []string{"web", "trigger", "feishu"} {
		chat, err := s.UpsertChat(ctx, domain.Chat{Channel: channel, ExternalChatID: channel + ":1"})
		if err != nil {
			t.Fatal(err)
		}
		th, err := s.CreateThread(ctx, domain.Thread{ChatID: chat.ID, Title: channel}, ByOther)
		if err != nil {
			t.Fatal(err)
		}
		ids[channel] = th.ID
	}
	for _, col := range []string{"begun_by", "came_from"} {
		if _, err := s.writer.ExecContext(ctx, "ALTER TABLE threads DROP COLUMN "+col); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, dir+"/alex.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	got, err := s.Origins(ctx, []domain.ThreadID{ids["web"], ids["trigger"], ids["feishu"]})
	if err != nil || len(got) != 3 || got[ids["web"]] != (Origin{}) || got[ids["feishu"]] != (Origin{}) || got[ids["trigger"]] != BySchedule {
		t.Fatalf("%+v %v", got, err)
	}
	for channel, id := range ids {
		if th, err := s.GetThread(ctx, id); err != nil || th.Title != channel {
			t.Fatalf("%s: %+v %v", channel, th, err)
		}
	}
}
