package store

import (
	"encoding/json"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

// What a message was told before must not dress up the answer it gets after all.
func TestAReopenedAnswerRowForgetsWhatItSaidBefore(t *testing.T) {
	s, _ := openTestStore(t)
	for _, status := range []string{"sent", "canceled", "pending"} {
		row, err := s.CreateOutbox(t.Context(), domain.OutboxEntry{Channel: "feishu", IdempotencyKey: "feishu-reply-" + status, Status: status,
			PayloadJSON: `{"reply_to":"om_a","text":"没有发出去","shown":{"turn":"msg_a","state":"unsent"}}`})
		if err != nil {
			t.Fatal(err)
		}
		for n := 1; n < 3; n++ {
			if again, err := s.ReopenOutbox(t.Context(), row.ID); err != nil || again != n {
				t.Fatalf("opened again %d times, not %d: %v", again, n, err)
			}
		}
		var left struct {
			Text  *string
			Shown map[string]any
		}
		row, err = s.OutboxByKey(t.Context(), row.IdempotencyKey)
		if err != nil || json.Unmarshal([]byte(row.PayloadJSON), &left) != nil || row.Status != "pending" {
			t.Fatalf("%+v %v", row, err)
		}
		if left.Text != nil || len(left.Shown) != 2 || left.Shown["turn"] != "msg_a" || left.Shown["again"] != 2. {
			t.Errorf("%s: %s", status, row.PayloadJSON)
		}
	}
}
