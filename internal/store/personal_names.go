package store

import (
	"cmp"
	"context"
	"crypto/cipher"
	"database/sql"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/larkarchive"
)

// A live source tells its conversations and people by numbers that Feishu
// shows nobody. What they are called is kept beside the archive, sealed like
// it, and goes with it. Only what is in the archive is ever asked about.
const personalNamesSQL = `
 CREATE TABLE IF NOT EXISTS personal_names(
 source TEXT NOT NULL REFERENCES personal_sources(id) ON DELETE CASCADE, object TEXT NOT NULL,
 due INTEGER NOT NULL DEFAULT 0, data BLOB NOT NULL, PRIMARY KEY(source,object)) WITHOUT ROWID;
 CREATE INDEX IF NOT EXISTS personal_names_due ON personal_names(source,due);
`

type nameBook map[[2]string]larkarchive.Name

func nameKey(source string, n larkarchive.Name) string {
	return domain.ComputeHash(source, "name", n.Kind, n.ID)
}

func unnamed(r larkarchive.Record) []larkarchive.Name {
	if r.Kind != "message" || r.Deleted {
		return nil
	}
	return []larkarchive.Name{{Kind: larkarchive.NameChat, ID: r.Chat}, {Kind: larkarchive.NamePerson, ID: r.Sender}, {Kind: larkarchive.NameApp, ID: r.App}}
}

func wantNames(ctx context.Context, tx *sql.Tx, a cipher.AEAD, source string, names []larkarchive.Name) error {
	seen := map[larkarchive.Name]bool{}
	for _, n := range names {
		if n.ID == "" || seen[n] {
			continue
		}
		seen[n] = true
		key := nameKey(source, n)
		d, e := sealPersonal(a, key, n)
		if e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, `INSERT INTO personal_names(source,object,data)
 SELECT id,?,? FROM personal_sources WHERE id=? AND locked=0 ON CONFLICT DO NOTHING`, key, d, source); e != nil {
			return e
		}
	}
	return nil
}

// SeedPersonalNames asks for the names in what was archived before names were
// kept, and again about those of whom it was not said whether they are a bot.
func (v *Vault) SeedPersonalNames(ctx context.Context, s PersonalSource) error {
	a, e := v.personalCipher(s.ID)
	if e != nil {
		return e
	}
	rows, e := v.store.reader.QueryContext(ctx, "SELECT object,data FROM personal_records WHERE source=? AND data IS NOT NULL", s.ID)
	if e != nil {
		return e
	}
	defer func() { _ = rows.Close() }()
	known, e := v.nameBook(ctx, s)
	if e != nil {
		return e
	}
	names := []larkarchive.Name{{Kind: larkarchive.NamePerson, ID: s.Binding.Account}}
	seen := map[larkarchive.Name]bool{}
	for rows.Next() {
		var key string
		var d []byte
		var r PersonalRecord
		if e = rows.Scan(&key, &d); e != nil {
			return e
		}
		if e = openPersonal(a, key, d, &r); e != nil {
			return e
		}
		for _, n := range unnamed(r.Record) {
			if !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
	}
	if e = rows.Err(); e != nil {
		return e
	}
	tx, e := v.store.writer.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer func() { _ = tx.Rollback() }()
	if e = wantNames(ctx, tx, a, s.ID, names); e != nil {
		return e
	}
	for _, n := range known {
		if n.Kind == larkarchive.NamePerson && n.Is == "" {
			if _, e = tx.ExecContext(ctx, "UPDATE personal_names SET due=0 WHERE source=? AND object=?", s.ID, nameKey(s.ID, n)); e != nil {
				return e
			}
		}
	}
	return tx.Commit()
}

func (v *Vault) PersonalNamesDue(ctx context.Context, s PersonalSource, limit int, now time.Time) ([]larkarchive.Name, error) {
	return v.personalNames(ctx, s.ID, "SELECT object,data FROM personal_names WHERE source=? AND due<=? ORDER BY due,object LIMIT ?", s.ID, now.UnixMilli(), limit)
}

// SavePersonalNames keeps the answer to what was asked. Groups are renamed, so
// it is asked again after a week, and what had no name after a day. A plugin of
// before cannot say who is a bot, and may be updated any time.
func (v *Vault) SavePersonalNames(ctx context.Context, s PersonalSource, asked, got []larkarchive.Name, now time.Time) error {
	a, e := v.personalCipher(s.ID)
	if e != nil {
		return e
	}
	tx, e := v.store.writer.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer func() { _ = tx.Rollback() }()
	named := map[string]larkarchive.Name{}
	for _, n := range got {
		if n.Name != "" || n.Open != "" {
			named[nameKey(s.ID, n)] = n
		}
	}
	for _, n := range asked {
		key := nameKey(s.ID, n)
		if found, ok := named[key]; ok {
			d, e := sealPersonal(a, key, found)
			if e != nil {
				return e
			}
			again := now.AddDate(0, 0, 7)
			if found.Kind == larkarchive.NamePerson && found.Is == "" {
				again = now.Add(10 * time.Minute)
			}
			if _, e = tx.ExecContext(ctx, "UPDATE personal_names SET data=?,due=? WHERE source=? AND object=?", d, again.UnixMilli(), s.ID, key); e != nil {
				return e
			}
			continue
		}
		if _, e = tx.ExecContext(ctx, "UPDATE personal_names SET due=? WHERE source=? AND object=?", now.AddDate(0, 0, 1).UnixMilli(), s.ID, key); e != nil {
			return e
		}
	}
	return tx.Commit()
}

func (v *Vault) personalNames(ctx context.Context, source, query string, args ...any) ([]larkarchive.Name, error) {
	a, e := v.personalCipher(source)
	if e != nil {
		return nil, e
	}
	rows, e := v.store.reader.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, e
	}
	defer func() { _ = rows.Close() }()
	var out []larkarchive.Name
	for rows.Next() {
		var key string
		var d []byte
		var n larkarchive.Name
		if e = rows.Scan(&key, &d); e != nil {
			return nil, e
		}
		if e = openPersonal(a, key, d, &n); e != nil {
			return nil, e
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (v *Vault) nameBook(ctx context.Context, s PersonalSource) (nameBook, error) {
	list, e := v.personalNames(ctx, s.ID, "SELECT object,data FROM personal_names WHERE source=?", s.ID)
	book := nameBook{}
	for _, n := range list {
		book[[2]string{n.Kind, n.ID}] = n
	}
	return book, e
}

// CalledPersonal names the account, the conversations it was limited to and
// whom the delegations follow.
func (v *Vault) CalledPersonal(ctx context.Context, s PersonalSource) (map[string]string, error) {
	book, e := v.nameBook(ctx, s)
	if e != nil {
		return nil, e
	}
	called := map[string]string{}
	add := func(kind string, ids ...string) {
		for _, id := range ids {
			if n := book[[2]string{kind, id}]; n.Name != "" {
				called[id] = n.Name
			}
		}
	}
	add(larkarchive.NamePerson, s.Binding.Account)
	add(larkarchive.NameChat, s.Binding.Chats...)
	add(larkarchive.NameChat, s.Binding.Exclude...)
	for _, r := range s.Rules {
		add(larkarchive.NameChat, r.Chat)
		add(larkarchive.NamePerson, r.Sender)
	}
	return called, nil
}

func (b nameBook) onto(r *PersonalRecord) {
	chat := b[[2]string{larkarchive.NameChat, r.Chat}]
	r.ChatName, r.ChatOpen, r.Direct = chat.Name, chat.Open, chat.Direct
	who := b[[2]string{larkarchive.NamePerson, r.Sender}]
	r.SenderName, r.SenderIs, r.SenderMail = who.Name, who.Is, who.Mail
	r.AppName = b[[2]string{larkarchive.NameApp, r.App}].Name
}

func (b nameBook) read(r *PersonalRecord) {
	shown := larkarchive.Readable(r.Text, func(id string) string { return b[[2]string{larkarchive.NamePerson, id}].Name })
	r.Look, r.Shown, r.Cut = shown.Kind, shown.Text, shown.Cut
}

// A name is not in the words of the record, so the index knows nothing of it.
func (b nameBook) mention(query string) bool {
	if query == "" {
		return false
	}
	for _, n := range b {
		if strings.Contains(strings.ToLower(n.Name+" "+n.Open+" "+n.Mail), query) {
			return true
		}
	}
	return false
}

// PersonalKnown are the conversations, people and bots of the archive that have
// a name to pick them by.
func (v *Vault) PersonalKnown(ctx context.Context, s PersonalSource) ([]larkarchive.Name, error) {
	list, e := v.personalNames(ctx, s.ID, "SELECT object,data FROM personal_names WHERE source=?", s.ID)
	if e != nil {
		return nil, e
	}
	list = slices.DeleteFunc(list, func(n larkarchive.Name) bool {
		return n.Name == "" || n.Kind == larkarchive.NameApp || n.Kind == larkarchive.NamePerson && n.ID == s.Binding.Account ||
			n.Kind == larkarchive.NameChat && !s.Permits(larkarchive.Record{Kind: "message", Chat: n.ID})
	})
	slices.SortFunc(list, func(a, b larkarchive.Name) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
	return list, nil
}
