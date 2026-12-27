package store

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
)

func (m *matters) saysAndHears(name, entry string) {
	m.t.Helper()
	for _, who := range []string{"user", "assistant"} {
		msg, err := m.AppendMessage(m.t.Context(), domain.Message{ThreadID: m.ids[name], SenderType: who, Content: name + " " + who})
		if err != nil {
			m.t.Fatal(err)
		}
		if who == "user" && entry != "" {
			if err = m.MarkOwnerWord(m.t.Context(), msg.ID, entry, ""); err != nil {
				m.t.Fatal(err)
			}
		}
	}
}

func TestTopicReviewsRespectBoundaries(t *testing.T) {
	m := newMatters(t)
	ctx := t.Context()
	m.opens("正常", "").opens("没验证", "").opens("终端接管", "").opens("已经交接", "")
	m.begins("别的入口", domain.Thread{ChatID: m.chat("web", "other", "owner")}, "")
	m.begins("外部群", domain.Thread{ChatID: m.chat("feishu", "ext:group", "ext:group")}, "")
	m.begins("定时", domain.Thread{ChatID: m.chat("trigger", "trigger:schedule", "owner")}, "")
	m.begins("进度", domain.Thread{ChatID: m.chat("web", ProgressChat, "owner")}, "")
	m.asks("回顾", decide.Recap, "")
	m.asks("闲聊", decide.Chat, "")
	if err := m.SetSystemState(ctx, coverageKey(m.ids["已经交接"]), "{}"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateSession(ctx, domain.Session{ThreadID: m.ids["终端接管"], Status: domain.SessionDetachedExternal}); err != nil {
		t.Fatal(err)
	}
	for key := range m.ids {
		m.saysAndHears(key, "web")
	}
	m.saysAndHears("没验证", "")
	m.opens("新对话", "")
	m.saysAndHears("新对话", "web")
	d, others, err := m.TopicDrafts(ctx, m.ids["新对话"], "")
	if err != nil || len(others) != 1 || others[0].ID != m.ids["正常"] {
		t.Fatalf("candidates: %+v, error: %v", others, err)
	}
	for _, key := range []string{"没验证", "终端接管", "已经交接", "外部群", "定时", "进度", "回顾", "闲聊"} {
		if _, _, err := m.TopicDrafts(ctx, m.ids[key], ""); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("%s: %v", key, err)
		}
	}
	ok, err := m.BeginTopicReview(ctx, d)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err = m.BeginTopicReview(ctx, d); ok || err != nil {
		t.Fatal("asked twice", err)
	}
	m.saysAndHears("新对话", "web")
	if err = m.FinishTopicReview(ctx, d, others[0], "", nil, 1, true); !errors.Is(err, ErrChangedSince) {
		t.Fatal("stale answer", err)
	}
	d, others, err = m.TopicDrafts(ctx, m.ids["新对话"], "")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err = m.BeginTopicReview(ctx, d); !ok || err != nil {
		t.Fatal("next answer", err)
	}
	m.did(m.FileThread(ctx, d.ID, others[0].ID))
	m.did(m.SplitThread(ctx, d.ID))
	if err = m.FinishTopicReview(ctx, d, others[0], "", nil, 1, true); !errors.Is(err, ErrChangedSince) {
		t.Fatal("replaced owner choice", err)
	}
	m.are()
}

func TestAutomaticTopicCorrectionsAndSuspension(t *testing.T) {
	ctx := t.Context()
	m := newMatters(t)
	m.opens("手册", "")
	m.saysAndHears("手册", "web")
	for i := range 4 {
		name := fmt.Sprintf("补充%d", i)
		m.opens(name, "")
		m.saysAndHears(name, "web")
		d, others, err := m.TopicDrafts(ctx, m.ids[name], "")
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := m.BeginTopicReview(ctx, d); !ok || err != nil {
			t.Fatal(ok, err)
		}
		a := others[0]
		if err := m.FinishTopicReview(ctx, d, a, "", []domain.ThreadID{a.ID}, 1, true); err != nil {
			t.Fatal(err)
		}
		actions, err := m.TopicAdviceFor(ctx, []domain.ThreadID{d.ID})
		one := actions[d.Last]
		if err != nil || one.ID != a.ID || (one.Change != "") != (i < 3) {
			t.Fatal(i, actions, err)
		}
		switch i {
		case 3:
			if err = m.DismissTopicAdvice(ctx, d.ID, a.ID); err != nil {
				t.Fatal(err)
			}
		case 1:
			m.did(m.SplitThread(ctx, d.ID))
		default:
			for range 2 {
				if _, err := m.UndoTopicChange(ctx, one.Change); err != nil {
					t.Fatal(err)
				}
			}
		}
		if paused, err := m.TopicPaused(ctx); err != nil || paused != (i >= 2) {
			t.Fatal(i, paused, err)
		}
		m.saysAndHears(name, "web")
		if _, _, err = m.TopicDrafts(ctx, d.ID, ""); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("owner correction ignored", err)
		}
		m.are()
	}
}

func TestTopicAdviceStopsAfterThreeAnswers(t *testing.T) {
	m := newMatters(t)
	ctx := t.Context()
	m.opens("早先", "").opens("后来", "")
	m.saysAndHears("早先", "web")
	for i := range 4 {
		m.saysAndHears("后来", "web")
		d, _, err := m.TopicDrafts(ctx, m.ids["后来"], "")
		if i == 3 {
			if !errors.Is(err, sql.ErrNoRows) {
				t.Fatal("asked a fourth time", err)
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := m.BeginTopicReview(ctx, d); !ok || err != nil {
			t.Fatal(i, ok, err)
		}
	}
}
