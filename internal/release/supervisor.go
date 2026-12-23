package release

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/open-alex/alex/internal/say"
)

// Driver belongs to the supervisor process. It is never called by a model
// or by a process it is responsible for restarting.
type Driver interface {
	Idle(context.Context) (bool, error)
	Stop(context.Context) error
	Start(context.Context) error
	Healthy(context.Context, string) error
}

type Supervisor struct {
	Root     string
	Services Driver
	Timeout  time.Duration
}

type switchRecord struct {
	Previous string    `json:"previous"`
	Phase    string    `json:"phase"`
	Started  time.Time `json:"started"`
}

func (s Supervisor) Tick(ctx context.Context) error {
	if err := rootPath(s.Root); err != nil {
		return err
	}
	queue, err := privateDir(s.Root, "upgrades")
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(queue)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !jobPattern.MatchString(entry.Name()) {
			continue
		}
		folder := filepath.Join(queue, entry.Name())
		if _, err = os.Lstat(filepath.Join(folder, "result.json")); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		data, e := os.ReadFile(filepath.Join(folder, "intent.json"))
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		var req Intent
		if e != nil || json.Unmarshal(data, &req) != nil || !req.valid() || req.Job != entry.Name() {
			return fmt.Errorf("invalid intent in %s", entry.Name())
		}
		say.Use(req.Language)
		return s.process(ctx, folder, req)
	}
	return nil
}

func (s Supervisor) point(target string) error {
	if !oldTargetPattern.MatchString(target) {
		return fmt.Errorf("unsafe release path")
	}
	absolute := filepath.Join(s.Root, target)
	if path, e := filepath.EvalSymlinks(absolute); e != nil || path != absolute {
		return fmt.Errorf("release directory has changed")
	}
	temp, err := os.MkdirTemp(s.Root, ".switch-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp) }()
	next := filepath.Join(temp, "current")
	if err = os.Symlink(target, next); err != nil {
		return err
	}
	defer func() { _ = os.Remove(next) }()
	return os.Rename(next, filepath.Join(s.Root, "current"))
}

func validateDB(ctx context.Context, path string, snapshot string) error {
	if real, err := filepath.EvalSymlinks(path); err != nil || real != path {
		return say.Errorf("数据库不在已登记的位置")
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var result string
	if err = db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&result); err != nil || result != "ok" {
		return say.Errorf("数据库完整性检查失败")
	}
	if snapshot != "" {
		if _, err = db.ExecContext(ctx, "VACUUM INTO ?", snapshot); err != nil {
			return err
		}
		if err = os.Chmod(snapshot, 0600); err != nil {
			return err
		}
		return validateDB(ctx, snapshot, "")
	}
	return nil
}

func (s Supervisor) health(ctx context.Context, rev string) error {
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 75 * time.Second
	}
	check, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return s.Services.Healthy(check, rev)
}

func (s Supervisor) process(ctx context.Context, folder string, req Intent) error {
	marker := filepath.Join(folder, "switch.json")
	snapshot := filepath.Join(folder, "previous.db")
	db := filepath.Join(s.Root, "home", "alex.db")
	state := switchRecord{}
	done := func(passed, rollback bool, text string) error {
		return writeJSON(filepath.Join(folder, "result.json"), Result{Intent: req, Passed: passed, RolledBack: rollback, Detail: text, Previous: state.Previous, Finished: time.Now().UTC()})
	}
	next := "releases/" + req.Commit
	installed := filepath.Join(s.Root, next, "bin", "alex")
	current, err := os.Readlink(filepath.Join(s.Root, "current"))
	if err != nil || !oldTargetPattern.MatchString(current) {
		return say.Errorf("无法核实当前演练版本")
	}
	mark := func(phase string) error { state.Phase = phase; return writeJSON(marker, state) }
	restore := func(reason string) error {
		// A failed new database must not be opened by the older program. Keep
		// it, including its WAL, next to the snapshot for later inspection.
		recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		if err := s.Services.Stop(recovery); err != nil {
			return err
		}
		if state.Phase == "switching" || state.Phase == "restoring" {
			if err := validateDB(recovery, snapshot, ""); err != nil {
				return err
			}
			if err := mark("restoring"); err != nil {
				return err
			}
			failed, err := os.MkdirTemp(folder, "unverified-")
			if err != nil {
				return err
			}
			for _, suffix := range []string{"-wal", "-shm", ""} {
				if e := os.Rename(db+suffix, filepath.Join(failed, "alex.db"+suffix)); e != nil && !errors.Is(e, os.ErrNotExist) {
					return e
				}
			}
			data, err := os.ReadFile(snapshot)
			if err != nil {
				return err
			}
			if err = os.WriteFile(db, data, 0600); err != nil {
				return err
			}
			if err = validateDB(recovery, db, ""); err != nil {
				return err
			}
		}
		if err := s.point(state.Previous); err != nil {
			return err
		}
		if err := s.Services.Start(recovery); err != nil {
			return err
		}
		if err := s.health(recovery, strings.TrimPrefix(state.Previous, "releases/")); err != nil {
			return say.Errorf("旧版回读失败: %w", err)
		}
		return done(false, true, say.T("%s。已恢复并回读旧版，切换期间未确认的数据保留在升级记录旁。", reason))
	}
	if b, e := os.ReadFile(marker); e == nil {
		if json.Unmarshal(b, &state) != nil || !oldTargetPattern.MatchString(state.Previous) {
			return say.Errorf("切换日志无效")
		}
		if state.Phase == "switching" && current == next && s.health(ctx, req.Commit) == nil {
			return done(true, false, say.T("看护进程恢复后已核对目标提交和在线设备"))
		}
		return restore(say.T("上次切换没有完整回执"))
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if got, e := FileHash(installed); e != nil || got != req.SHA256 {
		return done(false, false, say.T("候选构建校验失败，未切换"))
	}
	if current == next {
		if err = s.health(ctx, req.Commit); err != nil {
			return err
		}
		return done(true, false, say.T("目标版本已在线，回读通过"))
	}
	available, err := s.Services.Idle(ctx)
	if err != nil || !available {
		return err
	}
	state.Previous = current
	state.Started = time.Now().UTC()
	if err = mark("draining"); err != nil {
		return err
	}
	if err = s.Services.Stop(ctx); err != nil {
		return restore(say.T("服务未正常停止"))
	}
	if err = validateDB(ctx, db, snapshot); err != nil {
		return restore(say.T("无法取得一致的数据库快照"))
	}
	if err = mark("switching"); err != nil {
		return restore(say.T("写切换记录失败"))
	}
	if err = s.point(next); err != nil {
		return restore(say.T("切换版本失败"))
	}
	if err = s.Services.Start(ctx); err != nil {
		return restore(say.T("新版启动失败"))
	}
	if err = s.health(ctx, req.Commit); err != nil {
		return restore(say.T("新版健康检查未通过"))
	}
	return done(true, false, say.T("演练站已切换到 %s，健康、运行提交和在线设备回读通过", req.Commit[:9]))
}
