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
	after := func(in map[domain.ThreadID]string) map[domain.ThreadID]domain.MessageID {
		out := map[domain.ThreadID]domain.MessageID{}
		for tid, text := range in {
			out[tid] = at[text]
		}
		return out
	}
	list := func(in map[domain.ThreadID]domain.MessageID) string {
		words, err := s.OwnersWords(ctx, "owner", in)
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
		return strings.Join(got, " ")
	}
	for want, in := range map[string]map[domain.ThreadID]string{
		"按钮改大（好。） 标题改短 先别提交（改好了，要提交吗？） 没记是谁说的 可以了（改好了，要提交吗？）": {"thr_a": "早先的话", "thr_b": ""},
		"按钮改大（好。） 先别提交（改好了，要提交吗？） 没记是谁说的 可以了（改好了，要提交吗？）":      {"thr_a": "早先的话", "thr_b": "标题改短"}, // in each of them from somewhere else
		"没记是谁说的 可以了（改好了，要提交吗？）":                               {"thr_a": "先别提交", "thr_b": "先别提交"},
		"标题改短 没记是谁说的": {"thr_b": ""},
		"":            {"thr_a": "可以了"},
	} {
		if got := list(after(in)); got != want {
			t.Errorf("after %v: %q, not %q", in, got, want)
		}
	}
	if got := list(nil); got != "" {
		t.Errorf("%q", got)
	}
	last, err := s.LastSaid(ctx, in[1:])
	if err != nil || len(last) != 2 || last["thr_b"] != at["没记是谁说的"] || last["thr_c"] != at["别的对话"] {
		t.Errorf("%v %v", last, err)
	}

	// What he says about a change begins after the last one that was committed, but not
	// after what its own turn carries out.
	before := func(tid domain.ThreadID, turn string, most int) string {
		id, err := s.Before(ctx, "owner", tid, at[turn], most)
		if err != nil {
			t.Fatal(err)
		}
		return list(map[domain.ThreadID]domain.MessageID{tid: id})
	}
	const all = "早先的话 按钮改大（好。） 先别提交（改好了，要提交吗？） 可以了（改好了，要提交吗？）"
	if got := before("thr_a", "先别提交", 40); got != all {
		t.Errorf("%q", got)
	}
	if got := before("thr_a", "先别提交", 2); got != "先别提交（改好了，要提交吗？） 可以了（改好了，要提交吗？）" {
		t.Errorf("%q", got)
	}
	if err = s.Committed(ctx, after(map[domain.ThreadID]string{"thr_a": "先别提交", "thr_b": ""})); err != nil {
		t.Fatal(err)
	}
	for turn, want := range map[string]string{
		"可以了":  "可以了（改好了，要提交吗？）",
		"":     "可以了（改好了，要提交吗？）",
		"按钮改大": "按钮改大（好。） 先别提交（改好了，要提交吗？） 可以了（改好了，要提交吗？）",
	} {
		if got := before("thr_a", turn, 40); got != want {
			t.Errorf("by the turn %q: %q", turn, got)
		}
	}
	if got := before("thr_b", "标题改短", 40); got != "标题改短 没记是谁说的" {
		t.Errorf("%q", got)
	}
	if err = s.MarkOrder(ctx, at["按钮改大"]); err != nil {
		t.Fatal(err)
	}
	if got := list(after(map[domain.ThreadID]string{"thr_a": "早先的话"})); strings.Contains(got, "按钮改大") {
		t.Errorf("an order was carried out, and is still read: %q", got)
	}
}
