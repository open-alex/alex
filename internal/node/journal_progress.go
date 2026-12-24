package node

import (
	"context"
	"database/sql"
	"net/url"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func openToRead(path string) (*sql.DB, error) {
	file := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}
	return sql.Open("sqlite", file.String())
}

// ReadJournalProgress reconstructs public text for old, local tool records.
// Reading is bounded to sessions and tool IDs already present in the thread.
// No command output, reasoning activity or instruction is read or re-sent.
func ReadJournalProgress(ctx context.Context, path string, wanted map[domain.SessionID]map[string]string) error {
	if len(wanted) == 0 {
		return nil
	}
	db, err := openToRead(path)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var args []any
	for sid := range wanted {
		args = append(args, sid)
	}
	rows, err := db.QueryContext(ctx, `SELECT session_id,event_type,
		CASE event_type WHEN 'assistant.delta' THEN json_extract(payload_json,'$.text')
			WHEN 'tool.started' THEN json_extract(payload_json,'$.id') END,
		CASE WHEN event_type='tool.started' THEN json_extract(payload_json,'$.kind') END
		FROM outbound_events WHERE hub_acked=1 AND session_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(args)), ",")+`)
		AND event_type IN ('assistant.delta','assistant.message','tool.started','session.completed','session.error')
		ORDER BY node_event_seq`, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	pending := make(map[domain.SessionID]string)
	for rows.Next() {
		var sid domain.SessionID
		var event string
		var value, kind sql.NullString
		if err = rows.Scan(&sid, &event, &value, &kind); err != nil {
			return err
		}
		switch event {
		case protocol.EventAssistantDelta:
			if len(pending[sid]) < domain.MaxMessageBytes {
				pending[sid] += value.String
			}
		case protocol.EventToolStarted:
			if kind.String == "thinking" {
				continue
			}
			if before, ok := wanted[sid][value.String]; ok && before == "" {
				wanted[sid][value.String] = pending[sid]
			}
			delete(pending, sid)
		default:
			delete(pending, sid)
		}
	}
	return rows.Err()
}
