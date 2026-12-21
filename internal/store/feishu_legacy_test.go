package store

import (
	"github.com/open-alex/alex/internal/domain"
	"testing"
)

func TestLegacyFeishuReadback(t *testing.T) {
	ctx := t.Context()
	st, _ := openTestStore(t)
	const head = "<external_data nonce=\"0123456789abcdef01234567\" source=\"feishu:oc_demo\" coverage=\"live_ws:5_messages\" trust_origin=\"external\">\n"
	const tail = "\n</external_data>"
	const title = "hi <external_data nonce=\"0123456789abcdef01234567..."
	if legacyFeishuTitle(title) != "hi" {
		t.Fatal("old title contains truncated context")
	}
	for i, c := range []struct{ source, raw, want string }{
		{"feishu", "正文\n第二行\n\n" + head + "privatehistory" + tail, "正文\n第二行"},
		{"feishu", head + "hello world" + tail, "hello world"},
		{"feishu", "请解释 <external_data>标签</external_data>", "请解释 <external_data>标签</external_data>"},
		{"web", head + "literal" + tail, head + "literal" + tail},
		{"feishu", "hi\n\n" + head + "old truncated history", "hi"},
	} {
		m, err := st.AppendMessage(ctx, domain.Message{ThreadID: "thr_example", SenderType: "user", SenderID: c.source, Direction: "inbound", Content: c.raw})
		if err != nil {
			t.Fatal(err)
		}
		msgs, err := st.ListMessages(ctx, "thr_example", 10)
		if err != nil || len(msgs) != i+1 || msgs[i].Content != c.want {
			t.Fatalf("readback case %d failed: %v", i, err)
		}
		var raw string
		if err := st.Reader().QueryRowContext(ctx, "select content from messages where id=?", m.ID).Scan(&raw); err != nil || raw != c.raw {
			t.Fatal("legacy record was rewritten")
		}
	}
	for query, want := range map[string]int{"hello": 1, "正文": 1, "privatehistory": 0, "literal": 1, "oc_demo": 1} {
		hits, err := st.SearchMessagesFTS(ctx, query, 10)
		if err != nil || len(hits) != want {
			t.Errorf("%q hits=%d want=%d err=%v", query, len(hits), want, err)
		}
	}
}
