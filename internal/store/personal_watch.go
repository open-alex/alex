package store

import (
	"cmp"
	"context"
	"crypto/cipher"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/larkarchive"
)

// A message that the owner wants looked at waits in personal_queue until a model
// saw it. What comes of it is a matter: one thing somebody wants or tells, over
// as many messages as it took. Both hold no words in the clear.
const personalWatchSQL = `
 CREATE TABLE IF NOT EXISTS personal_queue(
 source TEXT NOT NULL, object TEXT NOT NULL, kind TEXT NOT NULL, lane TEXT NOT NULL, at INTEGER NOT NULL,
 tries INTEGER NOT NULL DEFAULT 0, retry INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(source,object),
 FOREIGN KEY(source,object) REFERENCES personal_records(source,object) ON DELETE CASCADE) WITHOUT ROWID;
 CREATE TABLE IF NOT EXISTS personal_matters(
 source TEXT NOT NULL REFERENCES personal_sources(id) ON DELETE CASCADE, id TEXT NOT NULL, lane TEXT NOT NULL,
 at INTEGER NOT NULL, need INTEGER NOT NULL, state TEXT NOT NULL DEFAULT 'open', data BLOB NOT NULL, PRIMARY KEY(source,id)) WITHOUT ROWID;
 CREATE INDEX IF NOT EXISTS personal_matters_open ON personal_matters(source,state,at DESC);
 DROP TABLE IF EXISTS personal_work;
`

// What a message is looked at for.
const (
	WatchAt     = "at"   // somebody called the owner in a group
	WatchDirect = "dm"   // somebody wrote to him alone
	WatchRoom   = "room" // it was said in a group he picked
)

// What became of a matter.
const (
	MatterOpen     = "open"
	MatterDone     = "done"     // he put it away
	MatterAnswered = "answered" // he answered in Feishu
)

// PersonalWatch is what the owner wants a model to go through for him. Since is
// when he turned it on, and nothing from before is handed over.
type PersonalWatch struct {
	At, Direct bool          `json:",omitempty"`
	Rooms      []WatchedRoom `json:",omitempty"`
	Since      int64         `json:",omitempty"`
}

// WatchedRoom is a group of which he wants what matters. Want says what that is,
// in his words, and is empty when it is left to the model.
type WatchedRoom struct {
	Chat string
	Want string `json:",omitempty"`
}

func (w PersonalWatch) On() bool { return w.At || w.Direct || len(w.Rooms) > 0 }

func (w PersonalWatch) Room(chat string) (WatchedRoom, bool) {
	i := slices.IndexFunc(w.Rooms, func(r WatchedRoom) bool { return r.Chat == chat })
	if i < 0 {
		return WatchedRoom{}, false
	}
	return w.Rooms[i], true
}

func (w PersonalWatch) has(kind, chat string) bool {
	switch kind {
	case WatchAt:
		return w.At
	case WatchDirect:
		return w.Direct
	case WatchRoom:
		_, ok := w.Room(chat)
		return ok
	}
	return false
}

// kindOf tells what a message of somebody else is looked at for, if at all.
func (w PersonalWatch) kindOf(r larkarchive.Record) string {
	kind := WatchRoom
	if r.Private {
		kind = WatchDirect
	} else if r.ToMe && w.At {
		kind = WatchAt
	}
	if !w.has(kind, r.Chat) {
		return ""
	}
	return kind
}

// MatterReply is one thing he could answer. When names the decision behind it
// if there is one to take.
type MatterReply struct{ When, Text string }

type PersonalMatter struct {
	ID, Kind, Chat, Title string
	Thread                string `json:",omitempty"`
	Need                  bool   // somebody waits for his answer
	Failed                bool   `json:",omitempty"` // no model could say what it is about
	Replies               []MatterReply
	Keys, IDs             []string // the messages, by object and by the number of Feishu
	At, Made              int64
	// Filled in when it is read.
	Source   string           `json:",omitempty"`
	State    string           `json:",omitempty"`
	Messages []PersonalRecord `json:",omitempty"`
}

// Take counts a message among those of the matter.
func (m *PersonalMatter) Take(r PersonalRecord) {
	if slices.Contains(m.Keys, r.Key) {
		return
	}
	m.Keys, m.IDs = append(m.Keys, r.Key), append(m.IDs, r.ID)
	if r.At >= m.At {
		m.At, m.Thread = r.At, r.Thread
	}
}

const (
	watchKept  = 24 * time.Hour // what nobody could look at by then is no news any more
	matterSeen = 72 * time.Hour // what only was to be known goes by itself
)

func laneOf(source, chat string) string { return domain.ComputeHash(source, "lane", chat) }

// watchMessage takes a message as it is archived: into the queue, or as the
// owner's answer to what was open.
func (v *Vault) watchMessage(ctx context.Context, tx *sql.Tx, a cipher.AEAD, s PersonalSource, r larkarchive.Record, key string, now time.Time) error {
	if !s.Enabled || !s.Watch.On() || r.Kind != "message" || r.Metadata || r.Sender == "" || r.At/1000 < s.Watch.Since/1000 || r.At < now.Add(-watchKept).UnixMilli() {
		return nil
	}
	kind, lane := s.Watch.kindOf(r), laneOf(s.ID, r.Chat)
	if r.Sender == s.Binding.Account {
		open, e := openMatters(ctx, tx, a, s.ID, lane)
		if e != nil {
			return e
		}
		kind = ""
		for _, m := range open {
			if !m.Need || m.At > r.At {
				continue
			}
			if r.Private || r.Parent != "" && slices.Contains(m.IDs, r.Parent) || r.Thread != "" && r.Thread == m.Thread {
				if _, e = tx.ExecContext(ctx, "UPDATE personal_matters SET state=? WHERE source=? AND id=?", MatterAnswered, s.ID, m.ID); e != nil {
					return e
				}
			} else if kind != WatchAt { // he said something there, and only a reader can tell to what
				kind = m.Kind
			}
		}
	}
	if kind == "" {
		return nil
	}
	_, e := tx.ExecContext(ctx, "INSERT INTO personal_queue(source,object,kind,lane,at) VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING", s.ID, key, kind, lane, r.At)
	return e
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func openMatters(ctx context.Context, q querier, a cipher.AEAD, source, lane string) ([]PersonalMatter, error) {
	return readMatters(ctx, q, a, source, "SELECT id,state,data FROM personal_matters WHERE source=? AND state='open' AND lane=? ORDER BY at", source, lane)
}

func readMatters(ctx context.Context, q querier, a cipher.AEAD, source, query string, args ...any) (list []PersonalMatter, err error) {
	rows, e := q.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, e
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, state string
		var d []byte
		var m PersonalMatter
		if e = rows.Scan(&id, &state, &d); e != nil {
			return nil, e
		}
		if e = openPersonal(a, "matter/"+id, d, &m); e != nil {
			return nil, e
		}
		m.Source, m.State = source, state
		list = append(list, m)
	}
	return list, rows.Err()
}

// dropWatched forgets what waits for something he turned off.
func (v *Vault) dropWatched(ctx context.Context, tx *sql.Tx, s PersonalSource, now time.Time) error {
	rooms := []string{}
	if s.Enabled {
		for _, r := range s.Watch.Rooms {
			rooms = append(rooms, laneOf(s.ID, r.Chat))
		}
	}
	lanes, _ := json.Marshal(rooms)
	_, e := tx.ExecContext(ctx, `DELETE FROM personal_queue WHERE source=? AND (at<? OR NOT (kind='at' AND ? OR kind='dm' AND ? OR kind='room' AND lane IN (SELECT value FROM json_each(?))))`,
		s.ID, now.Add(-watchKept).UnixMilli(), s.Enabled && s.Watch.At, s.Enabled && s.Watch.Direct, string(lanes))
	return e
}

// WatchBatch is what one question to a model is about: what is new in one
// conversation, what was said around it, and what is open there.
type WatchBatch struct {
	Kind, Chat, Want string
	Me               string           // what Feishu calls the owner, as others write it after an @
	Around           []PersonalRecord // in the order it was said
	New              map[string]bool  // by object
	Open             []PersonalMatter
	Tries            int
}

const (
	aroundMost = 60
	aroundSpan = 6 * time.Hour
)

// ready tells whether a conversation has settled enough to be read. Groups that
// are only watched are read in one go now and then.
func ready(kind string, first, last int64, n int, now time.Time) bool {
	quiet, longest := now.UnixMilli()-last, now.UnixMilli()-first
	if kind == WatchRoom {
		return longest >= (15*time.Minute).Milliseconds() || n >= 30
	}
	return quiet >= (20*time.Second).Milliseconds() || longest >= (90*time.Second).Milliseconds()
}

// NextWatched is the next conversation to be read, or nil.
func (v *Vault) NextWatched(ctx context.Context, s PersonalSource, now time.Time) (*WatchBatch, error) {
	if !s.Enabled || !s.Watch.On() {
		return nil, nil
	}
	rows, e := v.store.reader.QueryContext(ctx, `SELECT kind,lane,min(at),max(at),count(*),max(tries) FROM personal_queue WHERE source=? AND at>=? GROUP BY kind,lane
 HAVING max(retry)<=? ORDER BY kind='room',min(at)`, s.ID, now.Add(-watchKept).UnixMilli(), now.UnixMilli())
	if e != nil {
		return nil, e
	}
	var b *WatchBatch
	var lane string
	var first int64
	for b == nil && rows.Next() {
		var kind, at string
		var from, last int64
		var n, tries int
		if e = rows.Scan(&kind, &at, &from, &last, &n, &tries); e != nil {
			break
		}
		if ready(kind, from, last, n, now) {
			b, lane, first = &WatchBatch{Kind: kind, Tries: tries, New: map[string]bool{}}, at, from
		}
	}
	if e = errors.Join(e, rows.Err(), rows.Close()); e != nil || b == nil {
		return nil, e
	}
	a, e := v.personalCipher(s.ID)
	if e != nil {
		return nil, e
	}
	book, e := v.nameBook(ctx, s)
	if e != nil {
		return nil, e
	}
	b.Me = book[[2]string{larkarchive.NamePerson, s.Binding.Account}].Name
	fresh, e := v.records(ctx, a, book, `SELECT r.object,r.data FROM personal_queue q JOIN personal_records r ON r.source=q.source AND r.object=q.object
 WHERE q.source=? AND q.kind=? AND q.lane=? AND r.data IS NOT NULL ORDER BY q.at,q.object LIMIT ?`, s.ID, b.Kind, lane, aroundMost)
	if e != nil {
		return nil, e
	}
	if b.Kind == WatchDirect { // what a bot tells him alone is a notice, and nobody waits for an answer
		fresh = slices.DeleteFunc(fresh, func(r PersonalRecord) bool { return r.SenderIs == "bot" || r.SenderIs == "agent" })
	}
	for _, r := range fresh {
		b.New[r.Key], b.Chat = true, r.Chat
	}
	if len(fresh) == 0 { // or all of it was taken back
		_, e = v.store.writer.ExecContext(ctx, "DELETE FROM personal_queue WHERE source=? AND kind=? AND lane=?", s.ID, b.Kind, lane)
		return nil, e
	}
	last := fresh[len(fresh)-1]
	near, e := v.records(ctx, a, book, `SELECT object,data FROM personal_records WHERE source=? AND data IS NOT NULL AND at BETWEEN ? AND ? ORDER BY at DESC LIMIT 3000`,
		s.ID, max(first-aroundSpan.Milliseconds(), s.Watch.Since), now.UnixMilli())
	if e != nil {
		return nil, e
	}
	room := aroundMost - len(fresh)
	for _, r := range near {
		if r.Chat != b.Chat || r.Kind != "message" || b.New[r.Key] || b.Kind == WatchAt && last.Thread != "" && r.Thread != last.Thread {
			continue
		}
		if room--; room < 0 {
			break
		}
		fresh = append(fresh, r)
	}
	slices.SortFunc(fresh, asSaid)
	b.Around = fresh
	if w, ok := s.Watch.Room(b.Chat); ok && b.Kind == WatchRoom {
		b.Want = w.Want
	}
	b.Open, e = openMatters(ctx, v.store.reader, a, s.ID, lane)
	// Who called him there is a matter of its own. What else goes on in the group never takes its place.
	b.Open = slices.DeleteFunc(b.Open, func(m PersonalMatter) bool { return m.Kind != b.Kind })
	return b, e
}

// asSaid orders messages. Feishu counts in whole seconds, and its numbers grow.
func asSaid(a, b PersonalRecord) int {
	return cmp.Or(cmp.Compare(a.At, b.At), cmp.Compare(len(a.ID), len(b.ID)), cmp.Compare(a.ID, b.ID))
}

func (v *Vault) records(ctx context.Context, a cipher.AEAD, book nameBook, query string, args ...any) (list []PersonalRecord, err error) {
	rows, e := v.store.reader.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, e
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key string
		var d []byte
		var r PersonalRecord
		if e = rows.Scan(&key, &d); e != nil {
			return nil, e
		}
		if e = openPersonal(a, key, d, &r); e != nil {
			return nil, e
		}
		book.onto(&r)
		book.read(&r)
		list = append(list, r)
	}
	return list, rows.Err()
}

// current reads the source under the writer lock, so that what he turned off
// while a model was reading comes to nothing.
func current(ctx context.Context, tx *sql.Tx, a cipher.AEAD, id string) (s PersonalSource, err error) {
	var d []byte
	if err = tx.QueryRowContext(ctx, "SELECT data FROM personal_sources WHERE id=? AND locked=0", id).Scan(&d); err == nil {
		err = openPersonal(a, "source", d, &s)
	}
	return s, err
}

// Watching tells whether what is asked about may still be handed to somebody.
func (v *Vault) Watching(ctx context.Context, s PersonalSource, b *WatchBatch) bool {
	list, e := v.PersonalSources(ctx)
	i := slices.IndexFunc(list, func(o PersonalSource) bool { return o.ID == s.ID })
	return e == nil && i >= 0 && list[i].Enabled && list[i].Watch.has(b.Kind, b.Chat)
}

// SaveWatched keeps what a model made of a batch. A matter it knew already keeps
// its number unless he has put it away since.
func (v *Vault) SaveWatched(ctx context.Context, s PersonalSource, b *WatchBatch, matters []PersonalMatter, now time.Time) error {
	a, e := v.personalCipher(s.ID)
	if e != nil {
		return e
	}
	tx, e := v.store.writer.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer func() { _ = tx.Rollback() }()
	is, e := current(ctx, tx, a, s.ID)
	if e != nil {
		return e
	}
	if !is.Enabled || !is.Watch.has(b.Kind, b.Chat) || !is.Permits(larkarchive.Record{Kind: "message", Chat: b.Chat}) {
		return ErrPersonalChanged
	}
	lane := laneOf(s.ID, b.Chat)
	for _, m := range matters {
		state := MatterOpen
		if m.State == MatterAnswered {
			state = MatterAnswered
		}
		known := m.ID != ""
		if !known {
			m.ID, m.Made = domain.NewID("matter"), now.UnixMilli()
		}
		m.Kind, m.Chat, m.Source, m.State, m.Messages = b.Kind, b.Chat, "", "", nil
		d, e := sealPersonal(a, "matter/"+m.ID, m)
		if e != nil {
			return e
		}
		if known {
			_, e = tx.ExecContext(ctx, "UPDATE personal_matters SET at=?,need=?,state=?,data=? WHERE source=? AND id=? AND state='open'", m.At, m.Need, state, d, s.ID, m.ID)
		} else if state == MatterOpen {
			_, e = tx.ExecContext(ctx, "INSERT INTO personal_matters(source,id,lane,at,need,data) VALUES(?,?,?,?,?,?)", s.ID, m.ID, lane, m.At, m.Need, d)
		}
		if e != nil {
			return e
		}
	}
	for key := range b.New {
		if _, e = tx.ExecContext(ctx, "DELETE FROM personal_queue WHERE source=? AND object=?", s.ID, key); e != nil {
			return e
		}
	}
	return tx.Commit()
}

// WatchLater puts a batch off after a failure.
func (v *Vault) WatchLater(ctx context.Context, s PersonalSource, b *WatchBatch, until time.Time) error {
	_, e := v.store.writer.ExecContext(ctx, "UPDATE personal_queue SET tries=tries+1,retry=? WHERE source=? AND kind=? AND lane=?", until.UnixMilli(), s.ID, b.Kind, laneOf(s.ID, b.Chat))
	return e
}

// PersonalMatters are the open ones, those that wait for him first and the latest
// of each first.
func (v *Vault) PersonalMatters(ctx context.Context, s PersonalSource, needOnly bool, now time.Time) ([]PersonalMatter, error) {
	a, e := v.personalCipher(s.ID)
	if e != nil {
		return nil, e
	}
	list, e := readMatters(ctx, v.store.reader, a, s.ID, `SELECT id,state,data FROM personal_matters
 WHERE source=? AND state='open' AND at>=? AND (need OR NOT ? AND at>=?) ORDER BY need DESC,at DESC LIMIT 200`,
		s.ID, now.AddDate(0, 0, -s.Days).UnixMilli(), needOnly, now.Add(-matterSeen).UnixMilli())
	if e != nil || len(list) == 0 {
		return list, e
	}
	book, e := v.nameBook(ctx, s)
	if e != nil {
		return nil, e
	}
	out := list[:0]
	for _, m := range list {
		if !s.Permits(larkarchive.Record{Kind: "message", Chat: m.Chat}) {
			continue
		}
		keys, _ := json.Marshal(m.Keys)
		if m.Messages, e = v.records(ctx, a, book, `SELECT object,data FROM personal_records WHERE source=? AND data IS NOT NULL AND object IN (SELECT value FROM json_each(?)) ORDER BY at,object`, s.ID, string(keys)); e != nil {
			return nil, e
		}
		slices.SortFunc(m.Messages, asSaid)
		if len(m.Messages) > 0 { // all of it was taken back otherwise
			out = append(out, m)
		}
	}
	return out, nil
}

// SettleMatter puts one away, or back.
func (v *Vault) SettleMatter(ctx context.Context, s PersonalSource, id string, done bool) error {
	from, to := MatterDone, MatterOpen
	if done {
		from, to = to, from
	}
	ok, e := changed(v.store.writer.ExecContext(ctx, "UPDATE personal_matters SET state=? WHERE source=? AND id=? AND state=?", to, s.ID, id, from))
	if e == nil && !ok {
		e = sql.ErrNoRows
	}
	return e
}
