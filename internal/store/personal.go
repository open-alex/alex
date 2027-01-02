package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/say"
)

// Personal records deliberately have no chat, thread, SAG2 or vault_secrets
// projection. Only the owner gateway can request their plaintext.
func (s *Store) migratePersonal(ctx context.Context) error {
	_, err := s.writer.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS personal_sources(
 id TEXT PRIMARY KEY, account TEXT NOT NULL, version INTEGER NOT NULL, locked INTEGER NOT NULL DEFAULT 0, data BLOB NOT NULL);
 CREATE UNIQUE INDEX IF NOT EXISTS personal_active_account ON personal_sources(account) WHERE locked=0;
 CREATE TABLE IF NOT EXISTS personal_records(
 source TEXT NOT NULL REFERENCES personal_sources(id) ON DELETE CASCADE, object TEXT NOT NULL, at INTEGER NOT NULL,
 data BLOB, task TEXT NOT NULL DEFAULT '', PRIMARY KEY(source,object));
 CREATE TABLE IF NOT EXISTS personal_terms(
 source TEXT NOT NULL, object TEXT NOT NULL, term TEXT NOT NULL, PRIMARY KEY(source,term,object),
 FOREIGN KEY(source,object) REFERENCES personal_records(source,object) ON DELETE CASCADE) WITHOUT ROWID;
 CREATE INDEX IF NOT EXISTS personal_object ON personal_terms(source,object);
 CREATE TRIGGER IF NOT EXISTS personal_reindex AFTER UPDATE OF data ON personal_records
 BEGIN DELETE FROM personal_terms WHERE source=old.source AND object=old.object; END;
 CREATE INDEX IF NOT EXISTS personal_recent ON personal_records(source,at DESC);
 CREATE INDEX IF NOT EXISTS personal_tasks ON personal_records(source,task,at);
 `+personalKnowledgeSQL+personalWorkSQL+personalNamesSQL)
	return err
}

// PersonalBreak is when a live source may have missed something. From is 0 when
// nobody knows since when.
type PersonalBreak struct{ From, To int64 }

const breaksKept = 20

// Broke notes that the line was cut and is there again. Delegations go on from
// then. What breaks off again within a minute is one break.
func (s *PersonalSource) Broke(from, to int64) {
	if n := len(s.Breaks); n > 0 && from-s.Breaks[n-1].To < time.Minute.Milliseconds() {
		s.Breaks[n-1].To = to
		return
	}
	s.Breaks = append(s.Breaks, PersonalBreak{from, to})
	s.Breaks = s.Breaks[max(0, len(s.Breaks)-breaksKept):]
}

type PersonalSource struct {
	Breaks        []PersonalBreak `json:",omitempty"` // of a live-only source, which has no Gap to hold it back
	Broken        bool            `json:",omitempty"` // the last page told of one
	RuleEpoch     string
	Rules         []PersonalRule
	Progress      map[string]RuleProgress `json:",omitempty"`
	Called        map[string]string       `json:",omitempty"` // only for the page, like Progress
	DeniedChats   map[string]bool
	Online        bool
	Coverage      larkarchive.Coverage
	Partial       string
	Resuming      bool
	LastResources int64
	// What a live-only source may keep starts here. Feishu pushes a device what it
	// missed for days, and the owner agreed only to what comes after he turned it on.
	Since int64 `json:",omitempty"`

	Epoch               string // changes with the owner grant, not with sync progress
	ID                  string
	Node                domain.NodeID
	Binding             larkarchive.Binding
	Version             int
	Cursor              string
	Days                int
	Enabled, Agent, Gap bool
	Rule                PersonalRule
	Updated             int64
	Problem             string
}
type PersonalTransfer struct {
	ID, Epoch, Connection, Chat, By, Room, Summary, Receipt, VoiceEpoch string
	Until                                                               int64
}
type PersonalRecord struct {
	RuleID         string `json:",omitempty"`
	Due            int64  `json:",omitempty"`
	NoteID, Review string `json:",omitempty"`
	Transfer       PersonalTransfer
	larkarchive.Record
	Key, Task, Draft string
	// Filled in when it is read, never sealed with the message.
	ChatName, ChatOpen, SenderName string `json:",omitempty"`
	SenderIs, SenderMail, AppName  string `json:",omitempty"`
	Direct                         bool   `json:",omitempty"`
	// The message as words, and what it is when it is more than that.
	Look, Shown string `json:",omitempty"`
	Cut         bool   `json:",omitempty"`
}

func (v *Vault) personalCipher(id string) (cipher.AEAD, error) {
	key, e := hkdf.Key(sha256.New, v.masterKey, nil, "alex/feishu/archive/v1/"+id, 32)
	if e != nil {
		return nil, e
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	return cipher.NewGCMWithRandomNonce(block)
}
func sealPersonal(a cipher.AEAD, k string, obj any) ([]byte, error) {
	raw, e := json.Marshal(obj)
	if e != nil {
		return nil, e
	}
	return a.Seal(nil, nil, raw, []byte(k)), nil
}
func openPersonal(a cipher.AEAD, k string, data []byte, obj any) error {
	raw, e := a.Open(nil, nil, data, []byte(k))
	if e != nil {
		return e
	}
	return json.Unmarshal(raw, obj)
}

func (v *Vault) PersonalSources(ctx context.Context) ([]PersonalSource, error) {
	rows, e := v.store.reader.QueryContext(ctx, "SELECT id,version,data FROM personal_sources WHERE locked=0 ORDER BY rowid")
	if e != nil {
		return nil, e
	}
	defer func() { _ = rows.Close() }()
	list := []PersonalSource{}
	for rows.Next() {
		var id string
		var version int
		var data []byte
		if e = rows.Scan(&id, &version, &data); e != nil {
			return nil, e
		}
		a, e := v.personalCipher(id)
		if e != nil {
			return nil, e
		}
		var s PersonalSource
		if e = openPersonal(a, "source", data, &s); e != nil {
			return nil, e
		}
		if s.ID != id || s.Version != version {
			return nil, errors.New("personal source version mismatch")
		}
		s.LoadRules()
		list = append(list, s)
	}
	return list, rows.Err()
}

var ErrPersonalChanged = say.Errorf("档案授权或同步进度已经变化，请刷新")

func (v *Vault) SavePersonal(ctx context.Context, s PersonalSource, records []larkarchive.Record, now time.Time) error {
	if s.Days < 1 || s.Days > 3650 || s.ID == "" || s.Binding.Pin == "" {
		return ErrPersonalChanged
	}
	a, e := v.personalCipher(s.ID)
	if e != nil {
		return e
	}
	tx, e := v.store.writer.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer func() { _ = tx.Rollback() }()
	s.LoadRules()
	s.Progress, s.Called = nil, nil
	s.Version++
	data, e := sealPersonal(a, "source", s)
	if e != nil {
		return e
	}
	if (!s.CanUseNotes() || len(s.DeniedChats) > 0) && s.Version > 1 {
		var old PersonalSource
		var previous []byte
		if err := tx.QueryRowContext(ctx, "SELECT data FROM personal_sources WHERE id=? AND version=? AND locked=0", s.ID, s.Version-1).Scan(&previous); err != nil {
			return ErrPersonalChanged
		}
		if err := openPersonal(a, "source", previous, &old); err != nil {
			return err
		}
		if old.CanUseNotes() && (!s.CanUseNotes() || len(old.DeniedChats) != len(s.DeniedChats)) {
			if err := invalidateNoteSessions(ctx, tx, s.ID); err != nil {
				return err
			}
		}
	}
	var ok bool
	if s.Version == 1 {
		ok, e = changed(tx.ExecContext(ctx, "INSERT OR IGNORE INTO personal_sources(id,account,version,data) VALUES(?,?,?,?)", s.ID, domain.ComputeHash(s.Binding.Tenant, s.Binding.Account), s.Version, data))
	} else {
		ok, e = changed(tx.ExecContext(ctx, "UPDATE personal_sources SET version=?,data=? WHERE id=? AND version=? AND locked=0", s.Version, data, s.ID, s.Version-1))
	}
	if e != nil {
		return e
	}
	if !ok {
		return ErrPersonalChanged
	}
	cutoff := now.AddDate(0, 0, -s.Days).UnixMilli()
	// Tombstones survive late history, including after the retention window.
	if _, e = tx.ExecContext(ctx, "UPDATE personal_records SET data=NULL,task='' WHERE source=? AND at<? AND data IS NOT NULL", s.ID, cutoff); e != nil {
		return e
	}
	if !s.Agent {
		if _, e = tx.ExecContext(ctx, "UPDATE personal_records SET task='review' WHERE source=? AND task='extracting'", s.ID); e != nil {
			return e
		}
	}
	if e = stopPersonalWork(ctx, tx, s, now); e != nil {
		return e
	}
	for _, r := range records {
		if r.Kind == "message" && s.DeniedChats[r.Chat] && !r.Deleted {
			continue
		}
		if !s.Binding.Allows(r) || r.ID == "" || len(r.Text) > 512<<10 {
			return ErrPersonalChanged
		}
		key := domain.ComputeHash(s.ID, r.Kind, r.ID)
		if r.Deleted {
			_, e = tx.ExecContext(ctx, `INSERT INTO personal_records(source,object,at) VALUES(?,?,?)
   ON CONFLICT(source,object) DO UPDATE SET data=NULL,task=''`, s.ID, key, now.UnixMilli())
			if e != nil {
				return e
			}
			continue
		}
		if r.At == 0 {
			r.At = now.UnixMilli()
		}
		if r.At < cutoff {
			continue
		}
		entry := PersonalRecord{Record: r, Key: key}
		task := ""
		if rule, ok := s.Match(r, now); ok {
			entry.RuleID = rule.ID
			entry.Due = r.At + int64(rule.DelaySeconds)*1000
			task = "pending"
		}
		d, e := sealPersonal(a, key, entry)
		if e != nil {
			return e
		}
		// Only a new object can start a task. An edit invalidates an old draft.
		ok, e = changed(tx.ExecContext(ctx, `INSERT INTO personal_records(source,object,at,data,task) VALUES(?,?,?,?,?)
  ON CONFLICT(source,object) DO UPDATE SET at=excluded.at,data=excluded.data,task=''
  WHERE personal_records.data IS NOT NULL AND excluded.at>personal_records.at`, s.ID, key, r.At, d, task))
		if ok && e == nil && task == "pending" {
			_, e = tx.ExecContext(ctx, `INSERT INTO personal_work(source,object,rule,due)
 SELECT source,object,?,? FROM personal_records WHERE source=? AND object=? AND task='pending'
 ON CONFLICT(source,object) DO NOTHING`, entry.RuleID, entry.Due, s.ID, key)
		}
		if ok && e == nil {
			e = v.indexPersonal(ctx, tx, s.ID, key, PersonalRecord{Record: r})
		}
		if ok && e == nil && s.Binding.LiveOnly {
			e = wantNames(ctx, tx, a, s.ID, unnamed(r))
		}
		if e != nil {
			return e
		}
	}
	return tx.Commit()
}

// Read directly from the encrypted account partition. Filter before returning
// anything, even if the sweeper hasn't run since retention changed.
func (v *Vault) PersonalSearch(ctx context.Context, s PersonalSource, query string, pending bool, now time.Time) ([]PersonalRecord, error) {
	return v.searchPersonal(ctx, s, query, "", "", pending, now)
}
func (v *Vault) SearchPersonalChat(ctx context.Context, s PersonalSource, query, chat string, now time.Time) ([]PersonalRecord, error) {
	return v.searchPersonal(ctx, s, query, chat, "", false, now)
}
func (v *Vault) PersonalWork(ctx context.Context, s PersonalSource, rule string, now time.Time) ([]PersonalRecord, error) {
	if _, ok := s.RuleByID(rule); !ok {
		return nil, ErrPersonalChanged
	}
	return v.searchPersonal(ctx, s, "", "", rule, false, now)
}
func (v *Vault) searchPersonal(ctx context.Context, s PersonalSource, query, chat, rule string, pending bool, now time.Time) ([]PersonalRecord, error) {
	a, e := v.personalCipher(s.ID)
	if e != nil {
		return nil, e
	}
	sqlText := `SELECT object,r.data,task,coalesce((SELECT id FROM personal_knowledge k WHERE k.source=r.source AND k.object=r.object),'')
 FROM personal_records r JOIN personal_sources s ON s.id=r.source
 WHERE s.locked=0 AND s.version=? AND source=? AND r.data IS NOT NULL AND at>=?`
	query = strings.ToLower(strings.TrimSpace(query))
	args := []any{s.Version, s.ID, now.AddDate(0, 0, -s.Days).UnixMilli()}
	book := nameBook{}
	if !pending {
		if book, e = v.nameBook(ctx, s); e != nil {
			return nil, e
		}
	}
	if q := []rune(query); len(q) >= 2 && !book.mention(query) {
		terms := v.terms(s.ID, string(q[:2]))
		sqlText += " AND object IN (SELECT object FROM personal_terms WHERE source=? AND term IN (?, 'scan'))"
		args = append(args, s.ID, terms[0])
	}
	if rule != "" {
		sqlText += " AND object IN (SELECT object FROM personal_work WHERE source=? AND rule=?)"
		args = append(args, s.ID, rule)
	}
	if pending {
		sqlText += ` AND task='pending' AND object IN (
 SELECT object FROM (
 SELECT w.object, row_number() OVER (PARTITION BY w.rule ORDER BY w.due,w.object) AS position
 FROM personal_work w JOIN personal_records m ON w.source=m.source AND w.object=m.object
 WHERE w.source=? AND w.due<=? AND m.task='pending' AND m.data IS NOT NULL
 ) WHERE position=1
 ) ORDER BY at,object LIMIT 32`
		args = append(args, s.ID)
		args = append(args, now.UnixMilli())
	} else {
		sqlText += " ORDER BY at DESC,object"
	}
	rows, e := v.store.reader.QueryContext(ctx, sqlText, args...)
	if e != nil {
		return nil, e
	}
	defer func() { _ = rows.Close() }()
	out := []PersonalRecord{}

	for rows.Next() {
		var d []byte
		var key, task, note string
		if e = rows.Scan(&key, &d, &task, &note); e != nil {
			return nil, e
		}
		var r PersonalRecord
		if e = openPersonal(a, key, d, &r); e != nil {
			return nil, e
		}
		book.onto(&r)
		words := strings.Join([]string{r.Text, r.Chat, r.Sender, r.Draft, r.ChatName, r.ChatOpen, r.SenderName, r.SenderMail, r.AppName}, " ")
		if rule != "" && rule != r.RuleID || chat != "" && chat != r.Chat && chat != r.ChatOpen || !s.Permits(r.Record) || !strings.Contains(strings.ToLower(words), query) {
			continue
		}
		r.Task, r.NoteID = task, note
		r.Review = r.ReviewVersion()
		book.read(&r)
		out = append(out, r)
		if len(out) >= 50 {
			break
		}
	}
	return out, rows.Err()
}

// Compare the revision and state under the writer lock before and after any
// external computation. A revoked grant, an edit or recall discards the result.
func (v *Vault) PersonalTask(ctx context.Context, s PersonalSource, r PersonalRecord, from, to string) error {
	return v.PersonalTaskAt(ctx, s, r, from, to, time.Now())
}
func (v *Vault) PersonalTaskAt(ctx context.Context, s PersonalSource, r PersonalRecord, from, to string, now time.Time) error {
	r.NoteID, r.Review = "", ""
	r.ChatName, r.ChatOpen, r.SenderName, r.Direct = "", "", "", false
	r.SenderIs, r.SenderMail, r.AppName = "", "", ""
	r.Look, r.Shown, r.Cut = "", "", false
	a, e := v.personalCipher(s.ID)
	if e != nil {
		return e
	}
	data, e := sealPersonal(a, r.Key, r)
	if e != nil {
		return e
	}
	tx, e := v.store.writer.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer func() { _ = tx.Rollback() }()
	// A background sync may update the cursor while the model works. Check
	// authorization again instead of pinning task completion to that cursor.
	var blob []byte
	if e = tx.QueryRowContext(ctx, "SELECT data FROM personal_sources WHERE id=? AND locked=0", s.ID).Scan(&blob); e != nil {
		return e
	}
	var current PersonalSource
	if e = openPersonal(a, "source", blob, &current); e != nil {
		return e
	}
	current.LoadRules()
	if from == "pending" && to == "running" {
		if e = reservePersonalWork(ctx, tx, current, r, now); e != nil {
			return e
		}
	}
	if from == "running" {
		rule, found := current.RuleByID(r.RuleID)
		if !found || !current.Enabled || current.Gap || current.Resuming || current.Epoch != s.Epoch || !rule.Active(now.UnixMilli()) || !rule.Matches(r.Record) {
			if _, e = tx.ExecContext(ctx, "UPDATE personal_records SET task='review' WHERE source=? AND object=? AND task='running'", s.ID, r.Key); e != nil {
				return e
			}
			if e = tx.Commit(); e != nil {
				return e
			}
			return ErrPersonalChanged
		}
	}
	if from == "staged" {
		var saved PersonalRecord
		if e = tx.QueryRowContext(ctx, "SELECT data FROM personal_records WHERE source=? AND object=?", s.ID, r.Key).Scan(&blob); e != nil {
			return e
		}
		if e = openPersonal(a, r.Key, blob, &saved); e != nil {
			return e
		}
		if to == "unknown" && saved.RuleID != "" {
			rule, ok := current.RuleByID(saved.RuleID)
			if !ok || !rule.Active(now.UnixMilli()) {
				return ErrPersonalChanged
			}
		}
		if to == "unknown" && (saved.Transfer != r.Transfer || !current.Enabled || current.Gap || current.Problem != "" || current.Partial != "" || current.Resuming) {
			return ErrPersonalChanged
		}
	}
	if from == "extracting" && s.Epoch != current.Epoch {
		if _, e = tx.ExecContext(ctx, "UPDATE personal_records SET task='review' WHERE source=? AND object=? AND task='extracting'", s.ID, r.Key); e != nil {
			return e
		}
		if e = tx.Commit(); e != nil {
			return e
		}
		return ErrPersonalChanged
	}
	if !current.Agent || !current.Permits(r.Record) || current.Binding.Pin != s.Binding.Pin || s.Epoch != current.Epoch {
		return ErrPersonalChanged
	}
	ok, e := changed(tx.ExecContext(ctx, `UPDATE personal_records SET task=?,data=? WHERE source=? AND object=? AND task=? AND data IS NOT NULL AND at=?`, to, data, s.ID, r.Key, from, r.At))
	if e != nil {
		return e
	}
	if !ok {
		return ErrPersonalChanged
	}
	if to == "passed" {
		if _, e = tx.ExecContext(ctx, "UPDATE personal_work SET claimed=-abs(claimed) WHERE source=? AND object=?", s.ID, r.Key); e != nil {
			return e
		}
	}
	if e = v.indexPersonal(ctx, tx, s.ID, r.Key, r); e != nil {
		return e
	}
	return tx.Commit()
}
