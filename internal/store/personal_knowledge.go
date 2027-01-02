package store

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/larkarchive"
)

// A knowledge entry references the reviewed ciphertext instead of copying it
// into an independently shareable Markdown file. Egress and the public graph
// never see this index. One source revision can have at most one review.
const personalKnowledgeSQL = `
CREATE TABLE IF NOT EXISTS personal_knowledge (
 id TEXT NOT NULL UNIQUE, source TEXT NOT NULL, object TEXT NOT NULL,
 reviewed INTEGER NOT NULL, PRIMARY KEY(source,object),
 FOREIGN KEY(source,object) REFERENCES personal_records(source,object) ON DELETE CASCADE
);
CREATE TRIGGER IF NOT EXISTS personal_invalidate AFTER UPDATE OF data ON personal_records
 WHEN new.data IS NULL OR old.at<>new.at OR new.task IN ('extracting','running')
 BEGIN DELETE FROM personal_knowledge WHERE source=old.source AND object=old.object; END;
CREATE TRIGGER IF NOT EXISTS personal_forgotten AFTER DELETE ON personal_knowledge
 BEGIN INSERT INTO system_state(key,value) VALUES('personal-knowledge-change',hex(randomblob(16)))
 ON CONFLICT(key) DO UPDATE SET value=excluded.value; END;
`

func (r PersonalRecord) ReviewVersion() string {
	if r.Draft == "" || r.Metadata || r.Task != "draft" {
		return ""
	}
	return domain.ComputeHash("personal-review", r.Key, r.Revision, time.UnixMilli(r.At).UTC().Format(time.RFC3339Nano), r.Text, r.Draft)
}

func (s PersonalSource) Permits(r larkarchive.Record) bool {
	return s.Binding.Allows(r) && (r.Kind != "message" || !s.DeniedChats[r.Chat])
}
func (s PersonalSource) CanUseNotes() bool {
	return s.Agent && !s.Gap && s.Partial == "" && !s.Resuming
}

// Review against the exact draft displayed on the owner's page. A data
// update or new authorization while the page was open invalidates the action.
func (v *Vault) ReviewPersonal(ctx context.Context, s PersonalSource, key, version, removeID string, now time.Time) error {
	if key == "" || version == "" && removeID == "" {
		return ErrPersonalChanged
	}
	tx, e := v.store.writer.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer func() { _ = tx.Rollback() }()
	var data []byte
	var task string
	e = tx.QueryRowContext(ctx, `SELECT r.data,r.task FROM personal_sources s JOIN personal_records r ON s.id=r.source
 WHERE s.id=? AND s.version=? AND s.locked=0 AND r.object=? AND r.data IS NOT NULL AND r.at>=?`, s.ID, s.Version, key, now.AddDate(0, 0, -s.Days).UnixMilli()).Scan(&data, &task)
	if e != nil {
		return ErrPersonalChanged
	}
	if removeID != "" {
		ok, e := changed(tx.ExecContext(ctx, "DELETE FROM personal_knowledge WHERE source=? AND object=? AND id=?", s.ID, key, removeID))
		if e != nil {
			return e
		}
		if !ok {
			return ErrPersonalChanged
		}
	} else {
		a, e := v.personalCipher(s.ID)
		if e != nil {
			return e
		}
		var r PersonalRecord
		if openPersonal(a, key, data, &r) != nil {
			return ErrPersonalChanged
		}
		r.Task = task
		if !s.CanUseNotes() || !s.Permits(r.Record) || version != r.ReviewVersion() || RedactAndBoundPreview(r.Draft, len(r.Draft)) != r.Draft {
			return ErrPersonalChanged
		}
		if _, e = tx.ExecContext(ctx, `INSERT INTO personal_knowledge(id,source,object,reviewed) VALUES(?,?,?,?)
  ON CONFLICT(source,object) DO NOTHING`, domain.NewID("fsnote"), s.ID, key, now.UnixMilli()); e != nil {
			return e
		}
	}
	return tx.Commit()
}

// PersonalNotes is shared by owner-side search and exact document reads.
// Apply the same source and retention checks even with a known note ID.
func (v *Vault) PersonalNotes(ctx context.Context, s PersonalSource, query, id string, limit int, now time.Time) ([]PersonalRecord, error) {
	if !s.CanUseNotes() {
		return nil, nil
	}
	a, e := v.personalCipher(s.ID)
	if e != nil {
		return nil, e
	}
	rows, e := v.store.reader.QueryContext(ctx, `SELECT k.id,r.object,r.data,r.task FROM personal_knowledge k
 JOIN personal_sources s ON s.id=k.source JOIN personal_records r ON r.source=k.source AND r.object=k.object
 WHERE s.id=? AND s.version=? AND s.locked=0 AND r.data IS NOT NULL AND r.at>=? AND (?='' OR k.id=?) ORDER BY k.reviewed DESC`,
		s.ID, s.Version, now.AddDate(0, 0, -s.Days).UnixMilli(), id, id)
	if e != nil {
		return nil, e
	}
	defer func() { _ = rows.Close() }()
	book, e := v.nameBook(ctx, s)
	if e != nil {
		return nil, e
	}
	query = strings.ToLower(strings.TrimSpace(query))
	out := []PersonalRecord{}
	for rows.Next() {
		var key, note, task string
		var data []byte
		if e = rows.Scan(&note, &key, &data, &task); e != nil {
			return nil, e
		}
		var r PersonalRecord
		if e = openPersonal(a, key, data, &r); e != nil {
			return nil, e
		}
		if !s.Permits(r.Record) || r.Metadata || r.Draft == "" || !strings.Contains(strings.ToLower(r.Draft), query) {
			continue
		}
		r.NoteID, r.Task = note, task
		book.onto(&r)
		book.read(&r)
		out = append(out, r)
		if len(out) >= limit {
			break
		}
	}
	return out, rows.Err()
}

func invalidateNoteSessions(ctx context.Context, tx *sql.Tx, id string) error {
	_, e := tx.ExecContext(ctx, `INSERT INTO system_state(key,value) SELECT 'personal-knowledge-change',hex(randomblob(16))
 WHERE EXISTS(SELECT 1 FROM personal_knowledge WHERE source=?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, id)
	return e
}
