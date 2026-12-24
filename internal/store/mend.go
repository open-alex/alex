package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// MendHalf leaves of half an answer keep and what stays of the rest, with what has
// to end it, once stays can tell. A message that is left with nothing goes, unless
// there are steps in it. key is where the wait for that is kept.
func (s *Store) MendHalf(ctx context.Context, key string, id domain.MessageID, keep string, stays func(cut string) (more, end string, ok bool)) (bool, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var content string
	var holds bool
	err = tx.QueryRowContext(ctx, `SELECT content,EXISTS(SELECT 1 FROM tool_runs WHERE message_id=m.id) OR COALESCE(attachments_json,'[]')<>'[]'
 FROM messages m WHERE id=? AND unfinished=1 AND recalled=0`, id).Scan(&content, &holds)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil // it is not kept yet
	}
	if err != nil {
		return false, err
	}
	cut, same := strings.CutPrefix(content, keep)
	if same {
		more, end, ok := stays(cut)
		if !ok {
			return false, nil
		}
		content = strings.TrimSpace(keep + more)
		if end != "" && content != "" {
			content += "\n" + end
		}
		if content == "" && !holds {
			_, err = tx.ExecContext(ctx, `DELETE FROM messages WHERE id=?`, id)
		} else if _, err = tx.ExecContext(ctx, `UPDATE messages SET content=?,unfinished=0,token_estimate=? WHERE id=?`, content, domain.EstimateTokens(content), id); err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE messages_fts SET content=? WHERE message_id=?`, content, id)
		}
		if err != nil {
			return false, err
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM system_state WHERE key=?`, key); err != nil {
		return false, err
	}
	return same, tx.Commit()
}
