package node

import (
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestJournalProgressUsesOnlyAcknowledgedPublicText(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "journal.db")
	j, err := OpenJournal(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Close() }()
	appendEvent := func(session, kind, data string) int64 {
		n, e := j.AppendOutboundEvent(ctx, session, kind, data)
		if e != nil {
			t.Fatal(e)
		}
		return n
	}
	appendEvent("a", "assistant.delta", `{"text":"第一"}`)
	appendEvent("b", "assistant.delta", `{"text":"另一会话"}`)
	appendEvent("a", "session.activity", `{"kind":"thinking","text":"private"}`)
	appendEvent("a", "tool.started", `{"kind":"thinking","id":"reason"}`)
	appendEvent("a", "assistant.delta", `{"text":"段"}`)
	appendEvent("a", "tool.started", `{"kind":"command","id":"one"}`)
	appendEvent("a", "tool.started", `{"kind":"command","id":"two"}`)
	appendEvent("a", "assistant.delta", `{"text":"最后答复"}`)
	appendEvent("a", "assistant.message", `{"text":"最后答复"}`)
	appendEvent("a", "tool.started", `{"kind":"command","id":"three"}`)
	n := appendEvent("b", "tool.started", `{"kind":"command","id":"one"}`)
	if err = j.MarkHubAcked(ctx, n); err != nil {
		t.Fatal(err)
	}
	appendEvent("a", "assistant.delta", `{"text":"未确认"}`)
	appendEvent("a", "tool.started", `{"kind":"command","id":"four"}`)
	wanted := map[domain.SessionID]map[string]string{"a": {"one": "", "two": "", "three": "", "four": ""}, "b": {"one": ""}}
	if err = ReadJournalProgress(ctx, path, wanted); err != nil {
		t.Fatal(err)
	}
	if wanted["a"]["one"] != "第一段" || wanted["a"]["two"] != "" || wanted["a"]["three"] != "" || wanted["a"]["four"] != "" || wanted["b"]["one"] != "另一会话" || len(wanted["a"]) != 4 {
		t.Fatalf("%+v", wanted)
	}
}
