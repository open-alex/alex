package main

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/store"
)

func TestHubBackupMovesPersonalData(t *testing.T) {
	ctx := t.Context()
	src, dst := appConfig{Home: t.TempDir()}, appConfig{Home: t.TempDir()}
	snapshot := filepath.Join(t.TempDir(), "backup.db")
	if err := runHubCmd(ctx, src, []string{"init"}); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"hub/identity/owner.md":                   "synthetic profile",
		"hub/knowledge/agents/a/memories/demo.md": "---\nid: demo\nagent_id: a\nkind: memory\ntrust_origin: owner\nstatus: active\n---\n\nWeekend schedule",
		"hub/blobs/assets/2026/12/ast_one":        "attachment",
		"feishu-bots.json":                        `[{"name":"Second"}]`,
	}
	for name, body := range files {
		path := filepath.Join(src.Home, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := runHubCmd(ctx, src, []string{"backup", "--out", snapshot}); err != nil {
		t.Fatal(err)
	}
	if err := runHubCmd(ctx, dst, []string{"restore", "--from", snapshot}); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		got, err := os.ReadFile(filepath.Join(dst.Home, name))
		if err != nil || string(got) != body {
			t.Errorf("restore failed for %s: %v", name, err)
		}
	}
	if _, err := os.Stat(dst.recoveryKeyPath()); !os.IsNotExist(err) {
		t.Fatal("key must travel separately")
	}
	idx, err := sag2.Open(ctx, filepath.Join(dst.Home, "hub/cache/sag2.db"), filepath.Join(dst.Home, "hub/knowledge"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	hits, err := idx.OwnerMemories(ctx, "a", "weekend")
	if err != nil || len(hits) != 1 || !strings.Contains(hits[0], "schedule") {
		t.Errorf("missing index: %v %v", hits, err)
	}
	st, err := store.Open(ctx, dst.dbPath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	flag, _ := st.GetSystemState(ctx, "restore_flag")
	if flag != "1" {
		t.Fatal("safe restore state missing")
	}
	if err := st.SetSystemState(ctx, "sentinel", "keep"); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(t.TempDir(), "corrupt")
	if err := os.WriteFile(bad, []byte("bad snapshot"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runHubCmd(ctx, dst, []string{"restore", "--from", bad}); err == nil {
		t.Fatal("corrupt snapshot accepted")
	}
	if v, err := st.GetSystemState(ctx, "sentinel"); err != nil || v != "keep" {
		t.Fatal("failed restore damaged existing data")
	}
}

func TestHubLegacySnapshot(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "original.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if _, err := st.CreateSession(ctx, domain.Session{ID: "ses_1", Status: domain.SessionRunning}); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(t.TempDir(), "legacy.db")
	if err := st.Backup(ctx, snap); err != nil {
		t.Fatal(err)
	}
	dst := appConfig{Home: t.TempDir()}
	if err := runHubCmd(ctx, dst, []string{"restore", "--from", snap}); err != nil {
		t.Fatal(err)
	}
	restored, err := store.Open(ctx, dst.dbPath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restored.Close() }()
	session, err := restored.GetSession(ctx, "ses_1")
	if err != nil || session.Status != domain.SessionOutcomeUnknown {
		t.Fatalf("legacy safe restore failed: %v", err)
	}
}

func TestHubRestoreRefusesBusyHome(t *testing.T) {
	cfg := appConfig{Home: t.TempDir()}
	lock, err := lockHubHome(cfg.Home)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if err = runHubCmd(t.Context(), cfg, []string{"restore", "--from", "ignored"}); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("unexpected lock result: %v", err)
	}
}

func TestBackupDestinationAndEmptyBundle(t *testing.T) {
	ctx := t.Context()
	cfg := appConfig{Home: t.TempDir()}
	if err := runHubCmd(ctx, cfg, []string{"init"}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(cfg.recoveryKeyPath())
	if err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(t.TempDir(), "empty.zip")
	if err := runHubCmd(ctx, cfg, []string{"backup", "--out", bundle}); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"hub/knowledge/stale.md", "hub/identity/owner.md", "hub/blobs/assets/stale", "feishu-bots.json"} {
		path := filepath.Join(cfg.Home, file)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("old owner"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, target := range []string{cfg.recoveryKeyPath(), path} {
			for _, dbOnly := range []string{"--db-only=false", "--db-only=true"} {
				if err := runHubCmd(ctx, cfg, []string{"backup", dbOnly, "--out", target}); err == nil {
					t.Fatal("live target accepted")
				}
			}
		}
	}
	rollback, err := restoreHub(ctx, cfg, bundle)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"hub/knowledge/stale.md", "hub/identity/owner.md", "hub/blobs/assets/stale", "feishu-bots.json"} {
		if _, err := os.Stat(filepath.Join(cfg.Home, file)); !os.IsNotExist(err) {
			t.Fatalf("stale %s retained", file)
		}
		if body, err := os.ReadFile(filepath.Join(rollback, file)); err != nil || string(body) != "old owner" {
			t.Fatal("missing rollback copy")
		}
	}
	if after, err := os.ReadFile(cfg.recoveryKeyPath()); err != nil || string(before) != string(after) {
		t.Fatal("recovery key changed")
	}
}

func TestRestoredKnowledgeUsesCorrectedVersion(t *testing.T) {
	ctx := t.Context()
	src, dst := appConfig{Home: t.TempDir()}, appConfig{Home: t.TempDir()}
	if err := runHubCmd(ctx, src, []string{"init"}); err != nil {
		t.Fatal(err)
	}
	open := func(home string) *sag2.Index {
		idx, e := sag2.Open(ctx, filepath.Join(home, "hub/cache/sag2.db"), filepath.Join(home, "hub/knowledge"))
		if e != nil {
			t.Fatal(e)
		}
		return idx
	}
	idx := open(src.Home)
	_, _, err := idx.WriteDoc(ctx, sag2.Document{Title: "例会", Body: "周五开会", AgentID: "a", Kind: "memory", TrustOrigin: "owner", VisibilityRank: 2}, 1)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := idx.Inventory(ctx, "a")
	if err != nil || len(rows) != 1 {
		t.Fatal(err)
	}
	if _, err = idx.Correct(ctx, "a", rows[0].ID, rows[0].Version, "周一开会"); err != nil {
		t.Fatal(err)
	}
	if err = idx.Close(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "sample.zip")
	if err = runHubCmd(ctx, src, []string{"backup", "--out", file}); err != nil {
		t.Fatal(err)
	}
	if err = runHubCmd(ctx, dst, []string{"restore", "--from", file}); err != nil {
		t.Fatal(err)
	}
	idx = open(dst.Home)
	defer func() { _ = idx.Close() }()
	got, err := idx.OwnerMemories(ctx, "a", "例会")
	if err != nil || len(got) != 1 || got[0] != "周一开会" {
		t.Fatalf("invalid restore: %v %v", got, err)
	}
}

func TestRefuseRestoreAfterForget(t *testing.T) {
	ctx := t.Context()
	cfg := appConfig{Home: t.TempDir()}
	if e := runHubCmd(ctx, cfg, []string{"init"}); e != nil {
		t.Fatal(e)
	}
	idx, e := sag2.Open(ctx, filepath.Join(cfg.Home, "hub/cache/sag2.db"), filepath.Join(cfg.Home, "hub/knowledge"))
	if e != nil {
		t.Fatal(e)
	}
	d, _, e := idx.WriteDoc(ctx, sag2.Document{AgentID: "a", Title: "sample", Body: "outdated", Kind: "memory", VisibilityRank: 2}, 1)
	if e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(t.TempDir(), "before.zip")
	if e = runHubCmd(ctx, cfg, []string{"backup", "--out", file}); e != nil {
		t.Fatal(e)
	}
	if _, e = idx.Forget(ctx, d.ID); e != nil {
		t.Fatal(e)
	}
	if e = idx.Close(); e != nil {
		t.Fatal(e)
	}
	if _, e = restoreHub(ctx, cfg, file); e == nil || !strings.Contains(e.Error(), "阻止覆盖") {
		t.Fatal("stale recovery not blocked", e)
	}
}

// A Hub keeps running on the schema it started with. A newer program that
// backs it up must not upgrade the database underneath it.
func TestBackupLeavesTheRunningDatabaseAlone(t *testing.T) {
	ctx := t.Context()
	cfg := appConfig{Home: t.TempDir()}
	if err := runHubCmd(ctx, cfg, []string{"init"}); err != nil {
		t.Fatal(err)
	}
	live, err := sql.Open("sqlite", "file:"+cfg.dbPath()+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Close() }()
	live.SetMaxOpenConns(1)
	set := func(version string) {
		t.Helper()
		if _, err := live.ExecContext(ctx, "UPDATE system_state SET value=? WHERE key='schema_version'", version); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := live.ExecContext(ctx, "DROP TABLE project_repositories"); err != nil {
		t.Fatal(err)
	}
	set("5")
	files := func() (all []byte) {
		t.Helper()
		for _, suffix := range []string{"", "-wal"} {
			data, err := os.ReadFile(cfg.dbPath() + suffix)
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, data...)
		}
		return all
	}
	before := files()
	for _, mode := range []string{"--db-only=true", "--db-only=false"} {
		out := filepath.Join(t.TempDir(), "backup")
		if err := runHubCmd(ctx, cfg, []string{"backup", mode, "--out", out}); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, files()) {
			t.Fatalf("backup %s changed the running database", mode)
		}
		if err := runHubCmd(ctx, appConfig{Home: t.TempDir()}, []string{"restore", "--from", out}); err != nil {
			t.Fatalf("backup %s of an older database cannot be restored: %v", mode, err)
		}
	}

	set("999")
	out := filepath.Join(t.TempDir(), "backup")
	err = runHubCmd(ctx, cfg, []string{"backup", "--out", out})
	if err == nil || !strings.Contains(err.Error(), "数据库是第 999 版，这个程序只认识到第 6 版") {
		t.Fatalf("newer database: %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("refused backup left a file")
	}
}

func TestBackupDoesNotCreateAMissingDatabase(t *testing.T) {
	cfg := appConfig{Home: t.TempDir()}
	err := runHubCmd(t.Context(), cfg, []string{"backup", "--out", filepath.Join(t.TempDir(), "backup")})
	if err == nil || !strings.Contains(err.Error(), "没有找到数据库") {
		t.Fatalf("missing database: %v", err)
	}
	if _, err := os.Stat(cfg.dbPath()); !os.IsNotExist(err) {
		t.Fatal("backup created an empty database")
	}
}

// What a bundle leaves out has to be brought by hand, so restoring says what.
func TestRestoreSaysWhatIsLeftToDo(t *testing.T) {
	ctx := t.Context()
	src, dst := appConfig{Home: t.TempDir()}, appConfig{Home: t.TempDir()}
	bundle := filepath.Join(t.TempDir(), "backup.zip")
	command(t, src.Home, "init")
	st, err := store.Open(ctx, src.dbPath())
	if err != nil {
		t.Fatal(err)
	}
	key, err := store.LoadRecoveryKeyFile(src.recoveryKeyPath())
	if err != nil {
		t.Fatal(err)
	}
	vault, err := store.NewVault(st, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.CreateTrigger(ctx, domain.Trigger{ID: "trg_1", AgentID: "a", Kind: "cron", ScheduleExpr: "0 9 * * *", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err = errors.Join(vault.SetSecret(ctx, "feishu", "channel", "made up"),
		st.UpsertNode(ctx, domain.Node{Name: "local", Labels: defaultLocalLabels()}),
		st.UpsertNode(ctx, domain.Node{Name: "书房电脑", AuthTokenHash: "x"}),
		st.Close()); err != nil {
		t.Fatal(err)
	}
	command(t, src.Home, "backup", "--out", bundle)
	if _, err = restoreHub(ctx, dst, bundle); err != nil {
		t.Fatal(err)
	}

	left := strings.Join(leftToDo(ctx, dst, bundle, ""), "\n")
	for _, want := range []string{"1 项加密保存的密钥", dst.recoveryKeyPath(), "不要运行 alex hub init", "1 个定时任务", "书房电脑", "owner-access.db"} {
		if !strings.Contains(left, want) {
			t.Errorf("%q is not mentioned in:\n%s", want, left)
		}
	}
	if strings.Contains(left, "local") {
		t.Errorf("this machine connects by itself:\n%s", left)
	}
	report := func() doctorReport {
		return runDoctorChecks(ctx, dst, doctorDeps{})
	}
	verdict := func(rep doctorReport) (status, hint string) {
		for _, c := range rep.Checks {
			if c.Name == "recovery_key" {
				return c.Status, c.FixHint
			}
		}
		return "", ""
	}
	if status, hint := verdict(report()); status != "fail" || strings.Contains(hint, "run `alex hub init`") {
		t.Errorf("doctor without the key: %s %q", status, hint)
	}

	// A new key would open none of the old secrets.
	if err = runHubCmd(ctx, dst, []string{"init"}); err == nil || !strings.Contains(err.Error(), "--new-key") {
		t.Fatalf("made another key without asking: %v", err)
	}
	if _, err = os.Stat(dst.recoveryKeyPath()); !os.IsNotExist(err) {
		t.Fatal("a key was written")
	}
	other := filepath.Join(t.TempDir(), "other.key")
	command(t, dst.Home, "init", "--new-key", "--recovery-key", other)
	body, err := os.ReadFile(other)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(dst.recoveryKeyPath(), body, 0600); err != nil {
		t.Fatal(err)
	}
	if status, _ := verdict(report()); status != "fail" {
		t.Errorf("doctor takes a key that does not fit: %s", status)
	}

	if body, err = os.ReadFile(src.recoveryKeyPath()); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(dst.recoveryKeyPath(), body, 0600); err != nil {
		t.Fatal(err)
	}
	if status, _ := verdict(report()); status != "ok" {
		t.Errorf("doctor with the old key: %s", status)
	}
	if left := strings.Join(leftToDo(ctx, dst, bundle, ""), "\n"); strings.Contains(left, "密钥") {
		t.Errorf("still asks for the key:\n%s", left)
	}
}

// Backups made before the additional Feishu apps were part of them say nothing
// about those apps. Restoring one must not take them away without a word.
func TestABackupThatLeavesOutTheFeishuAppsKeepsThem(t *testing.T) {
	src := appConfig{Home: t.TempDir()}
	command(t, src.Home, "init")
	const bots = "feishu-bots.json"
	save := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	save(filepath.Join(src.Home, bots), "in the backup")
	made := filepath.Join(t.TempDir(), "made.zip")
	command(t, src.Home, "backup", "--out", made)
	// as is what an older or newer program would have made of the same data.
	as := func(comment string, withBots bool) string {
		t.Helper()
		from, err := zip.OpenReader(made)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = from.Close() }()
		if from.Comment == "alex-hub-v1" {
			t.Error("a program that does not know this file takes the backup for one of its own")
		}
		to, err := os.Create(filepath.Join(t.TempDir(), "as.zip"))
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(to)
		for _, f := range from.File {
			if f.Name != bots || withBots {
				if err := z.Copy(f); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := errors.Join(z.SetComment(comment), z.Close(), to.Close()); err != nil {
			t.Fatal(err)
		}
		return to.Name()
	}
	restore := func(from, existing string) (body, said string, rollback []string) {
		t.Helper()
		home := t.TempDir()
		if existing != "" {
			save(filepath.Join(home, bots), existing)
		}
		said = printed(t, func() error {
			return runHubCmd(t.Context(), appConfig{Home: home}, []string{"restore", "--from", from})
		})
		raw, _ := os.ReadFile(filepath.Join(home, bots))
		rollback, _ = filepath.Glob(filepath.Join(home, "before-restore-*", bots))
		return string(raw), said, rollback
	}

	if body, said, moved := restore(as("alex-hub-v1", false), "from before"); body != "from before" || len(moved) != 0 || !strings.Contains(said, bots) {
		t.Errorf("an older backup took the Feishu apps away: %q %v\n%s", body, moved, said)
	}
	if body, said, _ := restore(as("alex-hub-v1", false), ""); body != "" || !strings.Contains(said, bots) {
		t.Errorf("does not say that the Feishu apps are missing: %q\n%s", body, said)
	}
	if body, said, moved := restore(as("alex-hub-v1", true), "from before"); body != "in the backup" || len(moved) != 1 || strings.Contains(said, bots) {
		t.Errorf("the Feishu apps of the backup are not used: %q %v\n%s", body, moved, said)
	}
	if body, said, _ := restore(made, "from before"); body != "in the backup" || strings.Contains(said, bots) {
		t.Errorf("a new backup: %q\n%s", body, said)
	}
	if err := runHubCmd(t.Context(), appConfig{Home: t.TempDir()}, []string{"restore", "--from", as("alex-hub-v9", true)}); err == nil || !strings.Contains(err.Error(), "更新") {
		t.Errorf("a backup of a newer program: %v", err)
	}
}

func TestBackupFollowsALinkedListOfFeishuApps(t *testing.T) {
	home, moved, elsewhere, bundle := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "bots.json"), filepath.Join(t.TempDir(), "backup.zip")
	command(t, home, "init")
	if err := os.Symlink(elsewhere, filepath.Join(home, "feishu-bots.json")); err != nil {
		t.Fatal(err)
	}
	command(t, home, "backup", "--out", bundle) // there is nothing behind the link yet
	if err := os.WriteFile(elsewhere, []byte("kept elsewhere"), 0o600); err != nil {
		t.Fatal(err)
	}
	command(t, home, "backup", "--out", bundle)
	command(t, moved, "restore", "--from", bundle)
	if body, err := os.ReadFile(filepath.Join(moved, "feishu-bots.json")); err != nil || string(body) != "kept elsewhere" {
		t.Errorf("the list was not moved: %q %v", body, err)
	}
}
