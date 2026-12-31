package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/larkarchive"
)

func TestPersonalArchiveReplayRevocationRestore(t *testing.T) {
	st, dir := openTestStore(t)
	ctx, now := t.Context(), time.Now().UTC()
	key, _, err := GenerateRecoveryKey()
	if err != nil {
		t.Fatal(err)
	}
	v, err := NewVault(st, key)
	if err != nil {
		t.Fatal(err)
	}
	s := PersonalSource{ID: "source", Binding: larkarchive.Binding{Pin: "sealed", Account: "owner", Tenant: "tenant", Exclude: []string{"hidden"}}, Days: 30, Enabled: true}
	m := larkarchive.Record{Kind: "message", Chat: "chat", ID: "first", Text: "offline sample unique", At: now.UnixMilli(), Incoming: true, Live: true, Sender: "other"}
	save := func(args ...larkarchive.Record) {
		t.Helper()
		if err := v.SavePersonal(ctx, s, args, now); err != nil {
			t.Fatal(err)
		}
		s.Version++
	}
	read := func(pending bool) []PersonalRecord {
		t.Helper()
		rows, e := v.PersonalSearch(ctx, s, "", pending, now)
		if e != nil {
			t.Fatal(e)
		}
		return rows
	}
	save(m, m)
	if len(read(false)) != 1 || len(read(true)) != 0 {
		t.Fatal("default is not silent")
	}
	s.Agent = true
	s.Rule = PersonalRule{Chat: "chat", Sender: "other", Since: m.At - 1}
	live := m
	live.ID = "new"
	backfill := m
	backfill.ID = "old"
	backfill.Live = false
	echo := m
	echo.ID = "echo"
	echo.Incoming = false
	save(m, live, backfill, echo)
	if r := read(true); len(r) != 1 || r[0].ID != "new" {
		t.Fatal(r)
	}
	running := read(true)[0]
	if err = v.PersonalTask(ctx, s, running, "pending", "running"); err != nil {
		t.Fatal(err)
	}
	if len(read(true)) != 0 {
		t.Fatal("competing claims")
	}
	backup := filepath.Join(dir, "snap")
	if e := st.Backup(ctx, backup); e != nil {
		t.Fatal(e)
	}
	data, e := os.ReadFile(backup)
	if e != nil || bytes.Contains(data, []byte(m.Text)) {
		t.Fatal("plaintext backup", e)
	}
	restored, e := Restore(ctx, backup, filepath.Join(dir, "restored.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = restored.Close() }()
	v2, _ := NewVault(restored, key)
	if sources, e := v2.PersonalSources(ctx); e != nil || len(sources) > 0 {
		t.Fatal("restore unlocked stale source", e)
	}
	s.Agent = false
	before := s
	save()
	if e = v.PersonalTask(ctx, before, running, "running", "draft"); !errors.Is(e, ErrPersonalChanged) {
		t.Fatal(e)
	}
	removed := live
	removed.Deleted = true
	save(removed, live)
	if len(read(false)) != 3 {
		t.Fatal("replay resurrected recalled item")
	}
	blocked := m
	blocked.Chat = "hidden"
	if e = v.SavePersonal(ctx, s, []larkarchive.Record{blocked}, now); !errors.Is(e, ErrPersonalChanged) {
		t.Fatal(e)
	}
	if len(read(false)) != 3 {
		t.Fatal("partial commit")
	}
	now = now.AddDate(0, 0, 32)
	if len(read(false)) > 0 {
		t.Fatal("retention not enforced on read")
	}
}

func TestPersonalArchiveIndexAndUnknownDelivery(t *testing.T) {
	st, _ := openTestStore(t)
	ctx, now := t.Context(), time.Now()
	v, e := NewVault(st, make([]byte, 32))
	if e != nil {
		t.Fatal(e)
	}
	s := PersonalSource{ID: "a", Binding: larkarchive.Binding{Pin: "locked"}, Days: 3, Enabled: true, Agent: true}
	m := larkarchive.Record{ID: "one", Kind: "message", Text: "旧的时间", At: now.Add(-time.Minute).UnixMilli(), Chat: "x"}
	write := func() {
		if e := v.SavePersonal(ctx, s, []larkarchive.Record{m}, now); e != nil {
			t.Fatal(e)
		}
		s.Version++
	}
	write()
	m.At = now.UnixMilli()
	m.Text = "新的时间 updated"
	write()
	search := func(q string, n int) []PersonalRecord {
		t.Helper()
		list, err := v.PersonalSearch(ctx, s, q, false, now)
		if err != nil || len(list) != n {
			t.Fatal(q, err, len(list))
		}
		return list
	}
	search("旧的", 0)
	r := search("新的时间 UPDATE", 1)[0]
	r.Draft = "候选知识"
	if e := v.PersonalTask(ctx, s, r, "", "draft"); e != nil {
		t.Fatal(e)
	}
	r = search("候选", 1)[0]
	r.Transfer = PersonalTransfer{ID: "first"}
	if e := v.PersonalTask(ctx, s, r, "draft", "staged"); e != nil {
		t.Fatal(e)
	}
	if e := v.PersonalTask(ctx, s, r, "staged", "unknown"); e != nil {
		t.Fatal(e)
	}
	if e := v.RecoverPersonal(ctx); e != nil {
		t.Fatal(e)
	}
	if x := search("候选", 1)[0]; x.Task != "unknown" {
		t.Fatal("requeued unknown delivery")
	}
	if e := v.PersonalTask(ctx, s, r, "staged", "unknown"); !errors.Is(e, ErrPersonalChanged) {
		t.Fatal("replayed action", e)
	}
	if e := v.ForgetPersonal(ctx, s); e != nil {
		t.Fatal(e)
	}
	search("候选", 0)
	for _, table := range []string{"personal_terms", "personal_records"} {
		var count int
		if e := st.reader.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&count); e != nil || count != 0 {
			t.Fatal(table, count, e)
		}
	}
	if e := v.SavePersonal(ctx, s, []larkarchive.Record{m}, now); !errors.Is(e, ErrPersonalChanged) {
		t.Fatal("stale source returned", e)
	}
}
