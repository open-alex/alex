package store

import (
	"github.com/open-alex/alex/internal/domain"
	"strings"
	"testing"
)

func TestPrivateConnectorContextNeverShown(t *testing.T) {
	st, _ := openTestStore(t)
	ctx := t.Context()
	_, e := st.AppendMessage(ctx, domain.Message{ExternalMsgID: "external", SenderID: "feishu", SenderType: "user", Direction: "inbound", Content: "<external_data nonce=\"test\">privatecontext</external_data>", ThreadID: "example"})
	if e != nil {
		t.Fatal(e)
	}
	rows, e := st.ListMessages(ctx, "example", 10)
	if e != nil || len(rows) != 1 || strings.Contains(rows[0].Content, "privatecontext") {
		t.Fatal("context exposed")
	}
	if m, err := st.GetMessageByExternalID(ctx, "external"); err != nil || m.Content != rows[0].Content {
		t.Fatalf("external lookup: %+v %v", m, err)
	}
	hits, e := st.SearchMessages(ctx, "privatecontext", 10, "")
	if e != nil || len(hits) > 0 {
		t.Fatal("context in search")
	}
}
