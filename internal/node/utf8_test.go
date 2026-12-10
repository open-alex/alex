package node

import (
	"testing"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	"github.com/open-alex/alex/api/gen/nodepb"
)

func TestSanitizeEnvelopeUTF8PreventsProtobufMarshalPoisonPill(t *testing.T) {
	t.Parallel()
	// Simulate a CJK UTF-8 byte sequence sliced mid-rune (the exact failure mode from byte truncation).
	corrupted := "全仓测试已完成" + string([]byte{0xe4, 0xbc}) + "..."
	if utf8.ValidString(corrupted) {
		t.Fatalf("test setup expected invalid UTF-8 input")
	}

	env := &nodepb.Envelope{
		ProtocolVersion: ProtocolVersion,
		Payload: &nodepb.Envelope_RunJournalEvent{
			RunJournalEvent: &nodepb.RunJournalEvent{
				RunId:        "r1",
				Kind:         "message",
				Summary:      corrupted,
				ErrorMessage: corrupted,
				ChangedFiles: []string{corrupted},
			},
		},
	}

	sanitizeEnvelopeUTF8(env)
	raw, err := proto.Marshal(env)
	if err != nil {
		t.Fatalf("proto.Marshal failed after sanitizeEnvelopeUTF8: %v", err)
	}
	if len(raw) == 0 {
		t.Fatalf("expected non-empty marshaled protobuf payload")
	}
	if !utf8.ValidString(env.GetRunJournalEvent().Summary) {
		t.Fatalf("expected sanitized summary to be valid UTF-8")
	}
}
