package node

import (
	"context"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// ReadJournalAnswers finds the whole of the answers that older versions kept
// without their middle. The device still has every piece as it was said.
func ReadJournalAnswers(ctx context.Context, path string, sid domain.SessionID, cut []string) (map[string]string, error) {
	db, err := openToRead(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(ctx, `SELECT event_type,coalesce(json_extract(payload_json,'$.text'),'') FROM outbound_events
		WHERE session_id=? AND event_type IN ('assistant.delta','assistant.message','session.started','session.error') ORDER BY node_event_seq`, sid)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	whole, said := map[string]string{}, ""
	for rows.Next() {
		var event, text string
		if err = rows.Scan(&event, &text); err != nil {
			return nil, err
		}
		switch event {
		case protocol.EventAssistantDelta:
			said += text
			continue
		case protocol.EventSessionStarted, protocol.EventSessionError: // what an earlier try had written
			said = ""
			continue
		}
		head, rest, _ := strings.Cut(text, "\n\n...[truncated ")
		_, tail, ok := strings.Cut(rest, "]...\n\n")
		from, to := strings.Index(said, head), strings.LastIndex(said, tail)
		if ok && slices.Contains(cut, text) && from >= 0 && to >= from+len(head) {
			whole[text] = said[from : to+len(tail)]
		}
		said = ""
	}
	return whole, rows.Err()
}
