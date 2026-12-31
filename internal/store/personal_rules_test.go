package store

import (
	"errors"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/larkarchive"
)

func TestPersonalDelegationsWaitClaimAndHandover(t *testing.T) {
	st, _ := openTestStore(t)
	v, e := NewVault(st, make([]byte, 32))
	if e != nil {
		t.Fatal(e)
	}
	ctx, now := t.Context(), time.Now()
	s := PersonalSource{ID: "owner", Days: 7, Binding: larkarchive.Binding{Pin: "p", Account: "me"}, Agent: true, Enabled: true}
	makeRule := func(id string) PersonalRule {
		return PersonalRule{ID: id, Chat: "team", Sender: "person", Since: now.Add(-time.Hour).UnixMilli(), Until: now.Add(4 * time.Hour).UnixMilli(), Hourly: 1}
	}
	a, b, d := makeRule("a"), makeRule("b"), makeRule("d")
	a.Thread, a.DelaySeconds = "operations", 90
	b.Thread = "training"
	d.Chat, d.Anchor, d.Once = "direct", "request", true
	s.Rules = []PersonalRule{a, b, d}
	msg := func(id, topic string) larkarchive.Record {
		return larkarchive.Record{Kind: "message", ID: id, At: now.UnixMilli(), Text: "message-" + id, Chat: "team", Thread: topic, Sender: "person", Incoming: true, Live: true}
	}
	save := func(rows ...larkarchive.Record) {
		t.Helper()
		if e := v.SavePersonal(ctx, s, rows, now); e != nil {
			t.Fatal(e)
		}
		s.Version++
	}
	next := func() PersonalRecord {
		r, e := v.PersonalSearch(ctx, s, "", true, now)
		if e != nil {
			t.Fatal(e)
		}
		if len(r) == 0 {
			return PersonalRecord{}
		}
		return r[0]
	}
	source := msg("a1", "operations")
	other := msg("other", "training")
	other.Sender = "another person"
	own := source
	own.ID = "mine"
	own.Incoming = false
	old := source
	old.ID = "old"
	old.Live = false
	bad := msg("unlinked", "")
	bad.Chat = "direct"
	bad.Parent = "some-other-request"
	save(source, msg("b1", "training"), msg("unknown", "other"), other, own, old, bad, source)
	first := next()
	if first.RuleID != "b" || first.ID != "b1" {
		t.Fatal(first)
	}
	reserve := func(r PersonalRecord) error { return v.PersonalTaskAt(ctx, s, r, "pending", "running", now) }
	if e = reserve(first); e != nil {
		t.Fatal(e)
	}
	if e = reserve(first); e == nil {
		t.Fatal("claimed twice")
	}
	if next().ID != "" {
		t.Fatal("too early")
	}
	// A restart must not grant a second attempt or lose a delayed job.
	if e = v.RecoverPersonal(ctx); e != nil {
		t.Fatal(e)
	}
	list, e := v.PersonalSources(ctx)
	if e != nil || len(list) != 1 {
		t.Fatal(e)
	}
	s = list[0]
	now = now.Add(90 * time.Second)
	delayed := next()
	if delayed.ID != "a1" || delayed.RuleID != "a" {
		t.Fatal(delayed)
	}
	if e = reserve(delayed); e != nil {
		t.Fatal(e)
	}
	if rows, e := v.PersonalWork(ctx, s, a.ID, now); e != nil || len(rows) != 1 || rows[0].ID != "a1" {
		t.Fatal("mix of rule histories", rows, e)
	}
	prior := s
	s.Rules = []PersonalRule{b, d}
	save(msg("b2", "training"))
	delayed.Draft = "a late result"
	if e = v.PersonalTaskAt(ctx, prior, delayed, "running", "draft", now); !errors.Is(e, ErrPersonalChanged) {
		t.Fatal("late draft after takeover", e)
	}
	hit := next()
	if hit.ID != "b2" || !errors.Is(reserve(hit), ErrPersonalLimit) {
		t.Fatal("quota not durable", hit)
	}
	if e = v.PersonalTaskAt(ctx, s, hit, "pending", "review", now); e != nil {
		t.Fatal(e)
	}
	direct := msg("reply", "")
	direct.Chat, direct.Parent = "direct", "request"
	save(direct)
	if e = reserve(next()); e != nil {
		t.Fatal(e)
	}
	now = now.Add(2 * time.Hour)
	direct.At, direct.ID = now.UnixMilli(), "later"
	save(direct)
	if !errors.Is(reserve(next()), ErrPersonalLimit) {
		t.Fatal("one-shot rearmed")
	}
	progress, e := v.PersonalProgress(ctx, s)
	if e != nil || progress["b"].Calls != 1 || progress["d"].Calls != 1 {
		t.Fatal(progress, e)
	}
	now = now.Add(3 * time.Hour)
	save(msg("expired", "training"))
	if next().ID != "" {
		t.Fatal("expired rule ran")
	}
}

func TestPersonalRuleAmbiguityAndLegacy(t *testing.T) {
	now := time.Now()
	s := PersonalSource{ID: "a", Enabled: true, Agent: true, Rule: PersonalRule{Chat: "c", Sender: "peer", Since: 1}}
	s.LoadRules()
	s.LoadRules()
	m := larkarchive.Record{Kind: "message", Chat: "c", Sender: "peer", Incoming: true, Live: true, At: now.UnixMilli()}
	if _, ok := s.Match(m, now); !ok || len(s.Rules) != 1 {
		t.Fatal("old grant not preserved")
	}
	s.Rules = append(s.Rules, s.Rules[0])
	if _, ok := s.Match(m, now); ok {
		t.Fatal("ambiguous match")
	}
}
