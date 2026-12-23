package main

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/open-alex/alex/internal/hub"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// Only include live Hub data. Never package node tokens, recovery.key, the
// derived FTS cache, forgotten entries, repo history or previous backups.
const bundleDB = "alex.db"
const botsFile = "feishu-bots.json"

// A bundle holds every part there was, so a missing one means there was none. The
// first format came from programs that did not know of botsFile and left it out
// without a word. They turn the current one down as an unknown format.
const (
	bundleVersion  = "alex-hub-v2"
	oldBundle      = "alex-hub-v1"
	bundleVersions = "alex-hub-v"
)

func portableFile(name string) bool {
	if !fs.ValidPath(name) || strings.Contains(name, "\\") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") {
			return false
		}
	}
	return name == bundleDB || name == "hub/identity/owner.md" || name == botsFile ||
		(strings.HasPrefix(name, "hub/knowledge/") && strings.HasSuffix(strings.ToLower(name), ".md")) ||
		strings.HasPrefix(name, "hub/blobs/assets/")
}

func copyPrivateFile(path string, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_EXCL|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	return errors.Join(err, f.Sync(), f.Close())
}

func checkBackupDestination(cfg appConfig, out string) error {
	dir := filepath.Dir(out)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if dst, err := os.Stat(out); err == nil {
		for _, path := range []string{cfg.dbPath(), cfg.dbPath() + "-wal", cfg.dbPath() + "-shm", cfg.recoveryKeyPath(), filepath.Join(cfg.Home, ".hub.lock"), filepath.Join(cfg.Home, "owner-access.db"), filepath.Join(cfg.Home, botsFile)} {
			src, err := os.Stat(path)
			if err == nil && os.SameFile(src, dst) {
				return fmt.Errorf("backup target is live Hub data")
			}
		}
	}
	// A backup inside the source tree can overwrite live content or
	// recursively include a previous archive, even through a directory alias.
	for _, sub := range []string{"hub/identity", "hub/knowledge", "hub/knowledge.audit", "hub/blobs", "hub/cache", "nodes"} {
		source, err := os.Stat(filepath.Join(cfg.Home, sub))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		current, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		current, err = filepath.EvalSymlinks(current)
		if err != nil {
			return err
		}
		for ; current != filepath.Dir(current); current = filepath.Dir(current) {
			fi, err := os.Stat(current)
			if err != nil {
				return err
			}
			if os.SameFile(fi, source) {
				return fmt.Errorf("backup target is inside live Hub data")
			}
		}
	}
	return nil
}

func backupHub(ctx context.Context, cfg appConfig, st *store.Store, out string) error {
	tmp, err := os.MkdirTemp(filepath.Dir(out), ".alex-backup-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	snap := filepath.Join(tmp, bundleDB)
	if err := st.Backup(ctx, snap); err != nil {
		return err
	}
	bundle := filepath.Join(tmp, "bundle")
	f, err := os.OpenFile(bundle, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	z := zip.NewWriter(f)
	err = writeBundle(ctx, z, cfg.Home, snap)
	if err = errors.Join(err, z.Close(), f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(bundle, out)
}

func writeBundle(ctx context.Context, z *zip.Writer, home, snap string) error {
	if err := z.SetComment(bundleVersion); err != nil {
		return err
	}
	add := func(name string, src *os.File) error {
		defer func() { _ = src.Close() }()
		if err := ctx.Err(); err != nil {
			return err
		}
		dst, err := z.Create(name)
		if err != nil {
			return err
		}
		_, err = io.Copy(dst, src)
		return err
	}
	db, err := os.Open(snap)
	if err != nil {
		return err
	}
	if err = add(bundleDB, db); err != nil {
		return err
	}
	// The Hub reads this one through a link, so the link may lead anywhere.
	if bots, err := os.Open(filepath.Join(home, botsFile)); err == nil {
		if err = add(botsFile, bots); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, prefix := range []string{"hub/identity", "hub/knowledge", "hub/blobs/assets"} {
		if _, err := root.Lstat(prefix); os.IsNotExist(err) {
			continue
		}
		err := fs.WalkDir(root.FS(), prefix, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if strings.HasPrefix(d.Name(), ".") {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("refusing symlink in Hub data: %s", path)
			}
			if d.IsDir() || !portableFile(path) {
				return nil
			}
			if !d.Type().IsRegular() {
				return fmt.Errorf("not a regular file: %s", path)
			}
			src, err := root.Open(path)
			if err != nil {
				return err
			}
			return add(path, src)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func stageSnapshot(from, stage string) (bool, error) {
	archive, err := zip.OpenReader(from)
	if errors.Is(err, zip.ErrFormat) {
		// Legacy SQLite-only backups remain restorable.
		f, e := os.Open(from)
		if e != nil {
			return false, e
		}
		defer func() { _ = f.Close() }()
		return false, copyPrivateFile(filepath.Join(stage, bundleDB), f)
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = archive.Close() }()
	if archive.Comment != bundleVersion && archive.Comment != oldBundle {
		if strings.HasPrefix(archive.Comment, bundleVersions) {
			return false, say.Errorf("这个备份是更新的 Alex 做的，先把这里的程序更新到那一版再恢复")
		}
		return false, say.Errorf("%s 不是 Alex 的备份", from)
	}
	for _, file := range archive.File {
		if !portableFile(file.Name) || !file.Mode().IsRegular() {
			return false, fmt.Errorf("invalid backup entry %q", file.Name)
		}
		src, err := file.Open()
		if err != nil {
			return false, err
		}
		err = copyPrivateFile(filepath.Join(stage, filepath.FromSlash(file.Name)), src)
		if err = errors.Join(err, src.Close()); err != nil {
			return false, err
		}
	}
	return true, nil
}

// leavesOutBots tells whether a backup cannot say which additional Feishu apps there were.
func leavesOutBots(from string) bool {
	archive, err := zip.OpenReader(from)
	if err != nil {
		return false
	}
	defer func() { _ = archive.Close() }()
	return archive.Comment == oldBundle && !slices.ContainsFunc(archive.File, func(f *zip.File) bool { return f.Name == botsFile })
}

// The serving Hub and restore must never open the same home concurrently.
func lockHubHome(home string) (*os.File, error) {
	if err := os.MkdirAll(home, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(home, ".hub.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("hub home busy, stop the Hub before restoring: %w", err)
	}
	return f, nil
}

// hubRuns tells whether a Hub serves this home right now.
func hubRuns(home string) bool {
	f, err := os.Open(filepath.Join(home, ".hub.lock"))
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	return errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}

// hubAt is the address of the Hub that serves this home right now, or empty. The Hub
// writes it into its lock as soon as it listens.
func hubAt(home string) string {
	if !hubRuns(home) {
		return ""
	}
	return readLine(home, ".hub.lock")
}

// Prepare every artifact off to the side. Only publish a migrated, safe-landing
// database after validating the archive and rebuilding all derived indexes.
func restoreHub(ctx context.Context, cfg appConfig, from string) (string, error) {
	if err := os.MkdirAll(cfg.Home, 0700); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(cfg.Home, ".alex-stage-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	full, err := stageSnapshot(from, stage)
	if err != nil {
		return "", err
	}
	snap := filepath.Join(stage, bundleDB)
	ready := filepath.Join(stage, "ready")
	st, err := store.Restore(ctx, snap, filepath.Join(ready, bundleDB))
	if err != nil {
		return "", err
	}
	if err = st.Close(); err != nil {
		return "", err
	}
	targets := []string{}
	if full {
		parts := []string{"hub/identity/owner.md", "hub/knowledge", "hub/blobs/assets"}
		if !leavesOutBots(from) {
			parts = append(parts, botsFile)
		}
		for _, rel := range parts {
			src := filepath.Join(stage, rel)
			targets = append(targets, rel)
			if _, err := os.Stat(src); os.IsNotExist(err) {
				// Missing in a full bundle means empty. Never mix an earlier
				// owner's identity, index or attachments into the restored Hub.
				if filepath.Ext(rel) != "" {
					continue
				}
				if err := os.MkdirAll(src, 0700); err != nil {
					return "", err
				}
			}
			if err := os.MkdirAll(filepath.Dir(filepath.Join(ready, rel)), 0700); err != nil {
				return "", err
			}
			if err := os.Rename(src, filepath.Join(ready, rel)); err != nil {
				return "", err
			}
			if rel == "hub/knowledge" {
				if err := sag2.ValidateRestore(filepath.Join(cfg.Home, rel), filepath.Join(ready, rel)); err != nil {
					return "", err
				}
				idx, err := sag2.Open(ctx, filepath.Join(ready, "hub/cache/sag2.db"), filepath.Join(ready, rel))
				if err != nil {
					return "", err
				}
				_, err = idx.Rebuild(ctx)
				if err = errors.Join(err, idx.Close()); err != nil {
					return "", err
				}
				targets = append(targets, "hub/cache/sag2.db-wal", "hub/cache/sag2.db-shm", "hub/cache/sag2.db")
			}
		}
	}
	return installRestore(cfg.Home, ready, append(targets, bundleDB+"-wal", bundleDB+"-shm", bundleDB))
}

// Restore is offline. Keep displaced files in a private rollback directory,
// including WAL/SHM companions; reverse completed renames on any install error.
func installRestore(home, ready string, targets []string) (rollback string, err error) {
	var undo []func() error
	defer func() {
		if err != nil {
			for i := len(undo) - 1; i >= 0; i-- {
				err = errors.Join(err, undo[i]())
			}
		}
	}()
	for _, rel := range targets {
		src, dst := filepath.Join(ready, rel), filepath.Join(home, rel)
		for dir := filepath.Dir(rel); dir != "."; dir = filepath.Dir(dir) {
			if fi, e := os.Lstat(filepath.Join(home, dir)); e == nil && !fi.IsDir() {
				return rollback, fmt.Errorf("unsafe restore directory: %s", dir)
			}
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return rollback, err
		}
		if _, statErr := os.Lstat(dst); statErr == nil {
			if rollback == "" {
				rollback, err = os.MkdirTemp(home, "before-restore-")
				if err != nil {
					return rollback, err
				}
			}
			old := filepath.Join(rollback, rel)
			if err := os.MkdirAll(filepath.Dir(old), 0700); err != nil {
				return rollback, err
			}
			if err := os.Rename(dst, old); err != nil {
				return rollback, err
			}
			undo = append(undo, func() error { return os.Rename(old, dst) })
		} else if !os.IsNotExist(statErr) {
			return rollback, statErr
		}
		if _, e := os.Stat(src); os.IsNotExist(e) && rel != bundleDB {
			continue
		}
		if err := os.Rename(src, dst); err != nil {
			return rollback, err
		}
		undo = append(undo, func() error { return os.Rename(dst, src) })
	}
	return rollback, nil
}

// unopened counts the secrets in the database that the key in this file does not open.
func unopened(ctx context.Context, st *store.Store, keyPath string) (int, error) {
	key, err := store.LoadRecoveryKeyFile(keyPath)
	if err != nil {
		key = make([]byte, 32) // opens none
	}
	vault, err := store.NewVault(st, key)
	if err != nil {
		return 0, err
	}
	secrets, err := vault.ListSecrets(ctx)
	n := 0
	for _, s := range secrets {
		if _, _, err := vault.GetSecret(ctx, s.Name); err != nil {
			n++
		}
	}
	return n, err
}

// leftToDo tells the owner what a restored Hub still needs from them. Other devices
// are to come to hubURL, or to this computer when that is empty.
func leftToDo(ctx context.Context, cfg appConfig, from, hubURL string) (steps []string) {
	st, err := store.OpenReadOnly(ctx, cfg.dbPath())
	if err != nil {
		return nil
	}
	defer func() { _ = st.Close() }()
	if n, _ := unopened(ctx, st, cfg.recoveryKeyPath()); n > 0 {
		steps = append(steps, say.T("有 %d 项加密保存的密钥，要用原来那台电脑上的 recovery.key 才能打开。把它放到 %s，不要运行 alex hub init，那会另生成一把", n, cfg.recoveryKeyPath()))
	}
	if _, err := os.Stat(filepath.Join(cfg.Home, "owner-access.db")); err != nil {
		steps = append(steps, say.T("用域名登录的话，把原来的 owner-access.db 也放到 %s", cfg.Home))
	}
	if leavesOutBots(from) {
		file := filepath.Join(cfg.Home, botsFile)
		if _, err := os.Stat(file); err == nil {
			steps = append(steps, say.T("这个备份是旧版程序做的，里面没有写额外接的飞书应用。这里原有的 %s 没有动，打开它看看里面的应用还要不要", file))
		} else {
			steps = append(steps, say.T("这个备份是旧版程序做的，里面没有写额外接的飞书应用。接过的话，把原来那台电脑上的 feishu-bots.json 放到 %s", cfg.Home))
		}
	}
	triggers, _ := st.ListTriggers(ctx)
	if len(triggers) > 0 {
		steps = append(steps, say.T("%d 个定时任务都停着，到「自动化」页核对后逐个打开", len(triggers)))
	}
	if hubURL = strings.TrimRight(strings.TrimSpace(hubURL), "/"); hubURL == "" {
		hubURL = "http://" + say.T("这台电脑的地址") + ":9740"
		if found, _ := hub.DetectHostURLs("0.0.0.0:9740"); len(found) > 0 {
			hubURL = found[0]
		}
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	nodes, _ := st.ListNodes(ctx)
	var away strings.Builder
	for _, n := range nodes {
		if n.Labels["local"] == "true" {
			continue
		}
		folder := string(n.ID) // as the pairing page names it
		if strings.HasPrefix(folder, "nod_") {
			folder = n.Name
		}
		fmt.Fprintf(&away, "\n     %s\n       alex node up --node-id %s --name %s --hub-url %s", n.Name, quote(folder), quote(n.Name), quote(hubURL))
	}
	if away.Len() > 0 {
		steps = append(steps, say.T("这些设备还连着原来的地址。Alex 的地址变了的话，在每台上先停掉正在跑的 alex，再运行它那一行，以后启动也用新地址。这里写的是 %s，不对就先改掉：", hubURL)+away.String())
	}
	return steps
}
