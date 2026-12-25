package store

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestOwnersWords(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	at := map[string]domain.MessageID{}
	var in []domain.ThreadID
	for _, id := range []domain.ThreadID{"thr_a", "thr_b", "thr_c"} {
		if _, err := s.CreateThread(ctx, domain.Thread{ID: id}, ByOwner); err != nil {
			t.Fatal(err)
		}
		in = append(in, id)
	}
	for _, m := range []struct{ thread, by, text string }{
		{"thr_a", "owner", "早先的话"}, {"thr_a", "", "好。"}, {"thr_a", "owner", "按钮改大"}, {"thr_b", "owner", "标题改短"}, {"thr_c", "owner", "别的对话"},
		{"thr_a", "", "改好了，要提交吗？"}, {"thr_a", "feishu", "别人说的"}, {"thr_a", "owner", "先别提交"}, {"thr_b", "owner", "说错了"}, {"thr_b", "old", "没记是谁说的"}, {"thr_a", "owner", "可以了"},
	} {
		msg := domain.Message{ThreadID: domain.ThreadID(m.thread), SenderType: "user", Content: m.text}
		if m.by == "" {
			msg.SenderType = "assistant"
		}
		got, err := s.AppendMessage(ctx, msg)
		if err == nil && m.by != "" && m.by != "old" {
			err = s.MarkSaidBy(ctx, got.ID, m.by)
		}
		if err != nil {
			t.Fatal(err)
		}
		at[m.text] = got.ID
	}
	if _, err := s.writer.ExecContext(ctx, `UPDATE messages SET recalled=1 WHERE content='说错了'`); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		threads     []domain.ThreadID
		from, after string
		want        string
	}{
		{in[:2], "按钮改大", "", "按钮改大（好。） 标题改短 先别提交（改好了，要提交吗？） 没记是谁说的 可以了（改好了，要提交吗？）"},
		{in[:2], "按钮改大", "先别提交", "没记是谁说的 可以了（改好了，要提交吗？）"},
		{in[:2], "", "可以了", ""},
		{in[1:2], "", "", "标题改短 没记是谁说的"},
	} {
		words, err := s.OwnersWords(ctx, "owner", c.threads, at[c.from], at[c.after])
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, w := range words {
			if text := w.Text; w.Before != "" {
				got = append(got, text+"（"+w.Before+"）")
			} else {
				got = append(got, text)
			}
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("from %q after %q: %q", c.from, c.after, got)
		}
	}
	if last, err := s.LastSaid(ctx, in[1:]); err != nil || last != at["没记是谁说的"] {
		t.Errorf("%s %v", last, err)
	}
}
