package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/larkarchive"
)

// Only opaque handles, deadlines and the time a model call was reserved
// belong here. That time is negative when it was about something else, which
// uses up nothing of what the rule may write. The instruction, scope, draft and message stay encrypted.
const personalWorkSQL = `
 CREATE TABLE IF NOT EXISTS personal_work(
 source TEXT NOT NULL, object TEXT NOT NULL, rule TEXT NOT NULL, due INTEGER NOT NULL,
 claimed INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(source,object),
 FOREIGN KEY(source,object) REFERENCES personal_records(source,object) ON DELETE CASCADE);
 CREATE INDEX IF NOT EXISTS personal_work_claims ON personal_work(source,rule,claimed);
`

type PersonalRule struct {
	ID, Label            string
	Tier                 string        // who drafts, in the order of that tier
	Executor             domain.NodeID // the only device it may go to, or empty
	Profile, ProfileName string
	ProfileVersion       int64
	// Without a conversation it is any of them, without a sender anybody in it.
	Chat, Sender, Thread, Anchor, Instruction string
	When                                      string // what it has to be about, for the model to tell
	Bots                                      bool   // those of bots and digital employees count as well
	Since, Until                              int64
	DelaySeconds, Hourly                      int
	Once                                      bool
}

// Preserve an existing single, indefinite, draft-only grant. Never convert
// it to a new audience or infer a stronger permission during migration.
func (s *PersonalSource) LoadRules() {
	if s.Rule.Chat != "" {
		old := s.Rule
		old.ID = domain.ComputeHash("legacy-personal", s.ID, old.Chat, old.Sender)
		s.Rules = append(s.Rules, old)
		s.Rule = PersonalRule{}
	}
}

func (r PersonalRule) Active(at int64) bool {
	return r.ID != "" && at > r.Since && (r.Until == 0 || at < r.Until)
}

// Matches leaves it to who asks that it is none of the owner's own.
func (r PersonalRule) Matches(m larkarchive.Record) bool {
	if r.Chat == "" && r.Sender == "" || m.Kind != "message" || !m.Incoming && !r.Bots || m.Metadata || m.Deleted || m.Sender == "" ||
		r.Chat != "" && m.Chat != r.Chat || r.Sender != "" && m.Sender != r.Sender {
		return false
	}
	if r.Anchor != "" {
		return m.Parent == r.Anchor
	}
	return r.Thread == "" || m.Thread == r.Thread
}

func (s PersonalSource) Match(m larkarchive.Record, now time.Time) (PersonalRule, bool) {
	if !s.Enabled || !s.Agent || s.Gap || s.Resuming || !s.Permits(m) || !m.Live && !m.Fresh || m.Sender == s.Binding.Account || m.At > now.UnixMilli() || m.At < now.Add(-5*time.Minute).UnixMilli() {
		return PersonalRule{}, false
	}
	// Feishu counts in whole seconds.
	if n := len(s.Breaks); n > 0 && m.At/1000 < s.Breaks[n-1].To/1000 {
		return PersonalRule{}, false
	}
	var pick PersonalRule
	for _, rule := range s.Rules {
		if !m.Live && !rule.Bots || !rule.Matches(m) || !rule.Active(m.At) || !rule.Active(now.UnixMilli()) {
			continue
		}
		if pick.ID != "" {
			return PersonalRule{}, false
		}
		pick = rule
	}
	return pick, pick.ID != ""
}

func (s PersonalSource) RuleByID(id string) (PersonalRule, bool) {
	for _, r := range s.Rules {
		if r.ID == id && id != "" {
			return r, true
		}
	}
	return PersonalRule{}, false
}

// The rule set is saved in the same transaction as any cancellation. A
// stopped job can never become eligible again under a newly-created rule.
func stopPersonalWork(ctx context.Context, tx *sql.Tx, s PersonalSource, now time.Time) error {
	ids := []string{}
	if s.Enabled && s.Agent && !s.Gap {
		for _, rule := range s.Rules {
			if rule.Until == 0 || rule.Until > now.UnixMilli() {
				ids = append(ids, rule.ID)
			}
		}
	}
	raw, _ := json.Marshal(ids)
	_, e := tx.ExecContext(ctx, `UPDATE personal_records AS r SET task='review'
 WHERE source=? AND task IN ('pending','running')
 AND NOT EXISTS(SELECT 1 FROM personal_work w WHERE w.source=r.source AND w.object=r.object
 AND w.rule IN (SELECT value FROM json_each(?)))`, s.ID, string(raw))
	return e
}

// ChecksMost is how many messages an hour a model may be asked about for one rule
// that goes by what they are about. Its own limit counts only what was written.
const ChecksMost = 60

var ErrPersonalLimit = errors.New("personal rule limit reached")

// Count attempted calls, including interrupted ones. A retry after a lost
// reply must not spend the same allowance a second time.
func reservePersonalWork(ctx context.Context, tx *sql.Tx, s PersonalSource, r PersonalRecord, now time.Time) error {
	rule, ok := s.RuleByID(r.RuleID)
	if !ok || !rule.Matches(r.Record) || !rule.Active(r.At) || !rule.Active(now.UnixMilli()) || !s.Enabled || s.Gap || s.Resuming || s.Partial != "" || s.Problem != "" {
		return ErrPersonalChanged
	}
	cutoff := now.Add(-time.Hour).UnixMilli()
	limit := rule.Hourly
	if rule.Once {
		cutoff = 0
		limit = 1
	}
	var count int
	if rule.When != "" {
		if e := tx.QueryRowContext(ctx, `SELECT count(*) FROM personal_work WHERE source=? AND rule=? AND abs(claimed)>?`, s.ID, rule.ID, now.Add(-time.Hour).UnixMilli()).Scan(&count); e != nil {
			return e
		}
		if count >= ChecksMost {
			return ErrPersonalLimit
		}
	}
	if limit > 0 {
		if e := tx.QueryRowContext(ctx, `SELECT count(*) FROM personal_work WHERE source=? AND rule=? AND claimed>?`, s.ID, rule.ID, cutoff).Scan(&count); e != nil {
			return e
		}
		if count >= limit {
			return ErrPersonalLimit
		}
	}
	won, e := changed(tx.ExecContext(ctx, `UPDATE personal_work SET claimed=? WHERE source=? AND object=? AND rule=? AND claimed=0 AND due<=? AND due>=?`, now.UnixMilli(), s.ID, r.Key, rule.ID, now.UnixMilli(), now.Add(-5*time.Minute).UnixMilli()))
	if e != nil {
		return e
	}
	if !won {
		return ErrPersonalChanged
	}
	return nil
}

type RuleProgress struct {
	Waiting, Running, Drafts, Review, Calls, Passed, Capped int
	Next, Last                                              int64
}

func (v *Vault) PersonalProgress(ctx context.Context, s PersonalSource) (map[string]RuleProgress, error) {
	rows, e := v.store.reader.QueryContext(ctx, `SELECT w.rule,sum(r.task='pending'),sum(r.task='running'),sum(r.task='draft'),sum(r.task='review'),
 sum(w.claimed<>0),sum(w.claimed<0),sum(r.task='capped'),coalesce(min(CASE WHEN r.task='pending' THEN w.due END),0),max(abs(w.claimed))
 FROM personal_work w JOIN personal_records r ON r.source=w.source AND r.object=w.object WHERE w.source=? GROUP BY w.rule`, s.ID)
	if e != nil {
		return nil, e
	}
	defer func() { _ = rows.Close() }()
	out := map[string]RuleProgress{}
	for rows.Next() {
		var id string
		var p RuleProgress
		if e = rows.Scan(&id, &p.Waiting, &p.Running, &p.Drafts, &p.Review, &p.Calls, &p.Passed, &p.Capped, &p.Next, &p.Last); e != nil {
			return nil, e
		}
		if _, ok := s.RuleByID(id); ok {
			out[id] = p
		}
	}
	return out, rows.Err()
}

// PersonalExample retrieves exactly one authorized source for an owner-side
// rule preview. It cannot be redirected by edits to search terms.
func (v *Vault) PersonalExample(ctx context.Context, s PersonalSource, key string, now time.Time) (PersonalRecord, error) {
	var r PersonalRecord
	var raw []byte
	e := v.store.reader.QueryRowContext(ctx, `SELECT r.data FROM personal_records r JOIN personal_sources s ON s.id=r.source
 WHERE s.id=? AND s.version=? AND s.locked=0 AND r.object=? AND r.data IS NOT NULL AND r.at>=?`, s.ID, s.Version, key, now.AddDate(0, 0, -s.Days).UnixMilli()).Scan(&raw)
	if e != nil {
		return r, e
	}
	a, e := v.personalCipher(s.ID)
	if e != nil {
		return r, e
	}
	if openPersonal(a, key, raw, &r) != nil || r.Key != key || !s.Permits(r.Record) {
		return PersonalRecord{}, ErrPersonalChanged
	}
	return r, nil
}
