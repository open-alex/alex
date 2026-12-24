package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

var (
	ErrProfileChanged = say.Errorf("这份 profile 刚刚在别处改过，请看过最新的内容再保存")
	ErrProfileBotUsed = say.Errorf("这个机器人已经属于另一份 profile")
)

// ProfileOwn as StyleOf or SourcesOf ends the sharing of that half.
const ProfileOwn = "own"

// ProfileSave is what the owner submits. StyleOf and SourcesOf name another
// profile to share that half with, empty leaves it as it is. What he submits
// for a half he starts to share is not kept: the other one's holds.
type ProfileSave struct {
	domain.ProfileContent
	Base      int64  `json:"base"`
	StyleOf   string `json:"style_of"`
	SourcesOf string `json:"sources_of"`
}

// migrateProfiles leaves personas.agent_id in place, since the release before
// this one still asks for it after a step back. Nothing here reads it.
func (s *Store) migrateProfiles(ctx context.Context) error {
	for _, c := range [][2]string{{"agents", "tools_json"}, {"agents", "repos_json"}, {"agents", "docs_json"}, {"personas", "skills_json"}} {
		if err := s.ensureColumn(ctx, c[0], c[1], fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s TEXT NOT NULL DEFAULT '[]'`, c[0], c[1])); err != nil {
			return fmt.Errorf("migrate %s.%s: %w", c[0], c[1], err)
		}
	}
	_, err := s.writer.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS profiles(
   id TEXT PRIMARY KEY, agent_id TEXT NOT NULL, persona_id TEXT NOT NULL,
   name TEXT NOT NULL, solves TEXT NOT NULL, not_for TEXT NOT NULL,
   code_details INTEGER NOT NULL, wait_minutes INTEGER NOT NULL,
   devices_json TEXT NOT NULL, models_json TEXT NOT NULL,
   app_id TEXT NOT NULL DEFAULT '', brand TEXT NOT NULL DEFAULT '',
   owner_open_id TEXT NOT NULL DEFAULT '', secret_ref TEXT NOT NULL DEFAULT '',
   enabled INTEGER NOT NULL DEFAULT 1, revision INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL
 );
 CREATE UNIQUE INDEX IF NOT EXISTS idx_profile_app ON profiles(app_id) WHERE app_id<>'';
 CREATE TABLE IF NOT EXISTS profile_versions(
   profile_id TEXT NOT NULL, revision INTEGER NOT NULL, content_json TEXT NOT NULL,
   agent_id TEXT NOT NULL, persona_id TEXT NOT NULL, sources_with_json TEXT NOT NULL, style_with_json TEXT NOT NULL, at TEXT NOT NULL,
   PRIMARY KEY(profile_id, revision)
 );`)
	if err != nil {
		return fmt.Errorf("create profiles: %w", err)
	}
	return nil
}

const profileRow = `SELECT p.id,p.agent_id,p.persona_id,p.name,p.solves,p.not_for,p.code_details,p.wait_minutes,p.devices_json,p.models_json,
 p.app_id,p.brand,p.owner_open_id,p.secret_ref,p.enabled,p.revision,p.updated_at,r.style_prompt,r.skills_json,a.tools_json,a.repos_json,a.docs_json
 FROM profiles p JOIN agents a ON a.id=p.agent_id JOIN personas r ON r.id=p.persona_id `

func readProfiles(ctx context.Context, r instructionReader, where string, args ...any) ([]domain.Profile, error) {
	rows, err := r.QueryContext(ctx, profileRow+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	list := []domain.Profile{}
	for rows.Next() {
		var p domain.Profile
		var at, devices, models, skills, tools, repos, docs string
		if err = rows.Scan(&p.ID, &p.AgentID, &p.PersonaID, &p.Name, &p.Solves, &p.NotFor, &p.CodeDetails, &p.WaitMinutes, &devices, &models,
			&p.Bot.AppID, &p.Bot.Brand, &p.Bot.Owner, &p.Bot.Secret, &p.Enabled, &p.Revision, &at, &p.Style, &skills, &tools, &repos, &docs); err != nil {
			return nil, err
		}
		for _, part := range []struct {
			raw  string
			into any
		}{{devices, &p.Devices}, {models, &p.Models}, {skills, &p.Skills}, {tools, &p.Tools}, {repos, &p.Repos}, {docs, &p.Docs}} {
			if err = json.Unmarshal([]byte(part.raw), part.into); err != nil {
				return nil, fmt.Errorf("profile %s: %w", p.ID, err)
			}
		}
		p.UpdatedAt = parseTime(at)
		list = append(list, p)
	}
	return list, rows.Err()
}

func readProfile(ctx context.Context, r instructionReader, id string) (domain.Profile, error) {
	list, err := readProfiles(ctx, r, `WHERE p.id=?`, id)
	if err == nil && len(list) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return domain.Profile{}, err
	}
	return list[0], nil
}

func (s *Store) ListProfiles(ctx context.Context) ([]domain.Profile, error) {
	return readProfiles(ctx, s.reader, `ORDER BY p.id`)
}

func (s *Store) GetProfile(ctx context.Context, id string) (domain.Profile, error) {
	return readProfile(ctx, s.reader, id)
}

// ProfileVersions lists the newest first.
func (s *Store) ProfileVersions(ctx context.Context, id string) ([]domain.ProfileVersion, error) {
	return readProfileVersions(ctx, s.reader, id)
}

func readProfileVersions(ctx context.Context, r instructionReader, id string) ([]domain.ProfileVersion, error) {
	others, err := readProfiles(ctx, r, `WHERE p.id<>? ORDER BY p.id`, id)
	if err != nil {
		return nil, err
	}
	rows, err := r.QueryContext(ctx, `SELECT revision,content_json,agent_id,persona_id,sources_with_json,style_with_json,at FROM profile_versions WHERE profile_id=? ORDER BY revision DESC`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	list := []domain.ProfileVersion{}
	for rows.Next() {
		var v domain.ProfileVersion
		var agent domain.AgentID
		var persona domain.PersonaID
		var content, sources, style, at string
		if err = rows.Scan(&v.Revision, &content, &agent, &persona, &sources, &style, &at); err != nil {
			return nil, err
		}
		if err = errors.Join(json.Unmarshal([]byte(content), &v.ProfileContent), json.Unmarshal([]byte(sources), &v.SourcesWith), json.Unmarshal([]byte(style), &v.StyleWith)); err != nil {
			return nil, err
		}
		// It can only be shared again as long as nobody has said anything else there since.
		v.BackSourcesWith = whoHas(others, func(p domain.Profile) bool {
			return p.AgentID == agent && sameSources(p.ProfileContent, v.ProfileContent)
		})
		v.BackStyleWith = whoHas(others, func(p domain.Profile) bool {
			return p.PersonaID == persona && sameStyle(p.ProfileContent, v.ProfileContent)
		})
		v.At = parseTime(at)
		list = append(list, v)
	}
	return list, rows.Err()
}

func whoHas(list []domain.Profile, it func(domain.Profile) bool) []domain.ProfileItem {
	who := []domain.ProfileItem{}
	for _, p := range list {
		if it(p) {
			who = append(who, domain.ProfileItem{ID: p.ID, Name: p.Name})
		}
	}
	return who
}

func sameStyle(a, b domain.ProfileContent) bool {
	return a.Style == b.Style && reflect.DeepEqual(a.Skills, b.Skills)
}

func sameSources(a, b domain.ProfileContent) bool {
	return reflect.DeepEqual(a.Tools, b.Tools) && reflect.DeepEqual(a.Repos, b.Repos) && reflect.DeepEqual(a.Docs, b.Docs)
}

func (s *Store) CreateProfile(ctx context.Context, in ProfileSave) (domain.Profile, error) {
	return s.writeProfile(ctx, func(tx *sql.Tx) (domain.Profile, error) {
		return saveProfile(ctx, tx, domain.Profile{ID: domain.NewID("prf")}, in)
	})
}

func (s *Store) SaveProfile(ctx context.Context, id string, in ProfileSave) (domain.Profile, error) {
	return s.writeProfile(ctx, func(tx *sql.Tx) (domain.Profile, error) {
		now, err := readProfile(ctx, tx, id)
		if err != nil {
			return now, err
		}
		return saveProfile(ctx, tx, now, in)
	})
}

// ReturnProfile makes an earlier version the newest one. It is about this
// profile alone, so what it shared then and is not the same any more becomes its own.
func (s *Store) ReturnProfile(ctx context.Context, id string, base, revision int64) (domain.Profile, error) {
	return s.writeProfile(ctx, func(tx *sql.Tx) (domain.Profile, error) {
		now, err := readProfile(ctx, tx, id)
		if err != nil {
			return now, err
		}
		versions, err := readProfileVersions(ctx, tx, id)
		if err != nil {
			return now, err
		}
		for _, v := range versions {
			if v.Revision != revision {
				continue
			}
			in := ProfileSave{ProfileContent: v.ProfileContent, Base: base, StyleOf: ProfileOwn, SourcesOf: ProfileOwn}
			if len(v.BackStyleWith) > 0 {
				in.StyleOf = v.BackStyleWith[0].ID
			}
			if len(v.BackSourcesWith) > 0 {
				in.SourcesOf = v.BackSourcesWith[0].ID
			}
			return saveProfile(ctx, tx, now, in)
		}
		return now, sql.ErrNoRows
	})
}

func (s *Store) writeProfile(ctx context.Context, change func(*sql.Tx) (domain.Profile, error)) (domain.Profile, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Profile{}, err
	}
	defer func() { _ = tx.Rollback() }()
	p, err := change(tx)
	if err != nil {
		return p, err
	}
	return p, tx.Commit()
}

// profileHalf is what two profiles can have in common.
type profileHalf struct{ column, prefix, create, drop string }

var (
	profileSources = profileHalf{"agent_id", "agt",
		`INSERT INTO agents(id,name,created_at) VALUES(?1,?1,?2)`,
		`DELETE FROM agents WHERE id=?1 AND NOT EXISTS(SELECT 1 FROM profiles WHERE agent_id=?1) AND NOT EXISTS(SELECT 1 FROM chats WHERE agent_id=?1)
 AND NOT EXISTS(SELECT 1 FROM threads WHERE agent_id=?1) AND NOT EXISTS(SELECT 1 FROM missions WHERE agent_id=?1)`}
	// The owner may do there what he may do with Alex. Others are held back by
	// where they write from.
	profileStyle = profileHalf{"persona_id", "per",
		`INSERT INTO personas(id,agent_id,name,tool_allow_json,created_at) VALUES(?1,'',?1,'["read","write"]',?2)`,
		`DELETE FROM personas WHERE id=?1 AND NOT EXISTS(SELECT 1 FROM profiles WHERE persona_id=?1) AND NOT EXISTS(SELECT 1 FROM chats WHERE persona_id=?1)
 AND NOT EXISTS(SELECT 1 FROM threads WHERE persona_id=?1)`}
)

// ProfileVoice tells the way a profile talks, which is all it changes for the
// owner, from another role he gave to Alex. Its row has no name but its ID.
func ProfileVoice(per domain.Persona) bool { return per.Name == string(per.ID) }

// pick answers which row this half lives in from now on, and whether that row
// belongs to the profile the owner wants to share with.
func (half profileHalf) pick(ctx context.Context, tx *sql.Tx, id, row, of string) (string, bool, error) {
	switch {
	case of == "" && row != "":
		return row, false, nil
	case of == ProfileOwn && row != "":
		var others int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM profiles WHERE `+half.column+`=? AND id<>?`, row, id).Scan(&others); err != nil || others == 0 {
			return row, false, err
		}
	case of != "" && of != ProfileOwn:
		var theirs string
		err := tx.QueryRowContext(ctx, `SELECT `+half.column+` FROM profiles WHERE id=? AND id<>?`, of, id).Scan(&theirs)
		if errors.Is(err, sql.ErrNoRows) {
			err = say.Errorf("要沿用的那份 profile 不在了")
		}
		return theirs, true, err
	}
	fresh := domain.NewID(half.prefix)
	_, err := tx.ExecContext(ctx, half.create, fresh, nowRFC3339())
	return fresh, false, err
}

func saveProfile(ctx context.Context, tx *sql.Tx, now domain.Profile, in ProfileSave) (domain.Profile, error) {
	if in.Base != now.Revision {
		return now, ErrProfileChanged
	}
	var same int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM profiles WHERE name=? AND id<>?`, in.Name, now.ID).Scan(&same); err != nil {
		return now, err
	}
	if same > 0 {
		return now, say.Errorf("已经有一份 profile 叫「%s」", in.Name)
	}
	agent, taken, err := profileSources.pick(ctx, tx, now.ID, string(now.AgentID), in.SourcesOf)
	if err != nil {
		return now, err
	}
	if !taken {
		if _, err = tx.ExecContext(ctx, `UPDATE agents SET tools_json=?,repos_json=?,docs_json=? WHERE id=?`,
			jsonList(in.Tools), jsonList(in.Repos), jsonList(in.Docs), agent); err != nil {
			return now, err
		}
	}
	persona, taken, err := profileStyle.pick(ctx, tx, now.ID, string(now.PersonaID), in.StyleOf)
	if err != nil {
		return now, err
	}
	if !taken {
		if _, err = tx.ExecContext(ctx, `UPDATE personas SET style_prompt=?,skills_json=? WHERE id=?`, in.Style, jsonList(in.Skills), persona); err != nil {
			return now, err
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO profiles(id,agent_id,persona_id,name,solves,not_for,code_details,wait_minutes,devices_json,models_json,updated_at)
 VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET agent_id=excluded.agent_id,persona_id=excluded.persona_id,name=excluded.name,
 solves=excluded.solves,not_for=excluded.not_for,code_details=excluded.code_details,wait_minutes=excluded.wait_minutes,
 devices_json=excluded.devices_json,models_json=excluded.models_json`,
		now.ID, agent, persona, in.Name, in.Solves, in.NotFor, in.CodeDetails, in.WaitMinutes, jsonList(in.Devices), jsonList(in.Models), nowRFC3339()); err != nil {
		return now, err
	}
	if err = dropProfileHalves(ctx, tx, now); err != nil {
		return now, err
	}
	touched, err := readProfiles(ctx, tx, `WHERE p.agent_id=? OR p.persona_id=?`, agent, persona)
	if err != nil {
		return now, err
	}
	for _, p := range touched {
		if err = keepVersion(ctx, tx, p); err != nil {
			return now, err
		}
	}
	return readProfile(ctx, tx, now.ID)
}

func dropProfileHalves(ctx context.Context, tx *sql.Tx, p domain.Profile) error {
	if _, err := tx.ExecContext(ctx, profileSources.drop, p.AgentID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, profileStyle.drop, p.PersonaID)
	return err
}

func jsonList[T any](list []T) string {
	if len(list) == 0 {
		return "[]"
	}
	raw, _ := json.Marshal(list)
	return string(raw)
}

// keepVersion adds a version when there is something to go back from. That
// another profile joins in or drops out is no change of this one.
func keepVersion(ctx context.Context, tx *sql.Tx, p domain.Profile) error {
	content, err := json.Marshal(p.ProfileContent)
	if err != nil {
		return err
	}
	var last string
	var agent domain.AgentID
	var persona domain.PersonaID
	err = tx.QueryRowContext(ctx, `SELECT content_json,agent_id,persona_id FROM profile_versions WHERE profile_id=? AND revision=?`, p.ID, p.Revision).Scan(&last, &agent, &persona)
	if err == nil && last == string(content) && agent == p.AgentID && persona == p.PersonaID {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	others, err := readProfiles(ctx, tx, `WHERE p.id<>? ORDER BY p.id`, p.ID)
	if err != nil {
		return err
	}
	sources := whoHas(others, func(o domain.Profile) bool { return o.AgentID == p.AgentID })
	style := whoHas(others, func(o domain.Profile) bool { return o.PersonaID == p.PersonaID })
	at := nowRFC3339()
	if _, err = tx.ExecContext(ctx, `INSERT INTO profile_versions(profile_id,revision,content_json,agent_id,persona_id,sources_with_json,style_with_json,at) VALUES(?,?,?,?,?,?,?,?)`,
		p.ID, p.Revision+1, string(content), p.AgentID, p.PersonaID, jsonList(sources), jsonList(style), at); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE profiles SET revision=revision+1,updated_at=? WHERE id=?`, at, p.ID)
	return err
}

func (s *Store) SetProfileEnabled(ctx context.Context, id string, on bool) error {
	_, err := s.writeProfile(ctx, func(tx *sql.Tx) (domain.Profile, error) {
		p, err := readProfile(ctx, tx, id)
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE profiles SET enabled=? WHERE id=?`, on, id)
		}
		return p, err
	})
	return err
}

// SetProfileBot gives the profile its bot and forgets the key of the one before.
func (s *Store) SetProfileBot(ctx context.Context, id string, bot domain.ProfileBot) error {
	_, err := s.writeProfile(ctx, func(tx *sql.Tx) (domain.Profile, error) {
		p, err := readProfile(ctx, tx, id)
		if err != nil {
			return p, err
		}
		var others int
		if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM profiles WHERE app_id=? AND id<>?`, bot.AppID, id).Scan(&others); err != nil {
			return p, err
		}
		if others > 0 {
			return p, ErrProfileBotUsed
		}
		if _, err = tx.ExecContext(ctx, `UPDATE profiles SET app_id=?,brand=?,owner_open_id=?,secret_ref=? WHERE id=?`, bot.AppID, bot.Brand, bot.Owner, bot.Secret, id); err != nil {
			return p, err
		}
		if p.Bot.Secret != bot.Secret {
			_, err = tx.ExecContext(ctx, `DELETE FROM vault_secrets WHERE name=?`, p.Bot.Secret)
		}
		return p, err
	})
	return err
}

// DeleteProfile removes the profile, its versions and the key of its bot.
// Conversations stay, and so does what they or another profile still use.
func (s *Store) DeleteProfile(ctx context.Context, id string) error {
	_, err := s.writeProfile(ctx, func(tx *sql.Tx) (domain.Profile, error) {
		p, err := readProfile(ctx, tx, id)
		if err != nil {
			return p, err
		}
		for _, q := range []struct{ do, arg string }{
			{`DELETE FROM profiles WHERE id=?`, id},
			{`DELETE FROM profile_versions WHERE profile_id=?`, id},
			{`DELETE FROM vault_secrets WHERE name=?`, p.Bot.Secret},
		} {
			if _, err = tx.ExecContext(ctx, q.do, q.arg); err != nil {
				return p, err
			}
		}
		return p, dropProfileHalves(ctx, tx, p)
	})
	return err
}
