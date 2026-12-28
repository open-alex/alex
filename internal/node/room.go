package node

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// commitForOthers picks what others get to see of a repository. The owner has not
// decided yet, so for now it is what he has committed where he is.
func commitForOthers(string) string { return "HEAD" }

// enterRoom gets the place ready in which a turn for an outsider runs, and
// returns the environment to start the executor with. repos are the ones the
// boundary was decided for. The executor finds its own earlier conversation
// there, but neither the owner's settings nor those of another conversation.
func (d *Daemon) enterRoom(ctx context.Context, b protocol.Boundary, harness domain.HarnessKind, model string, repos, base []string) (env []string, err error) {
	if b.By != protocol.ByOutsider || b.Home == "" || len(repos) != len(b.Read)-1 {
		return nil, errors.New("not a room for an outsider")
	}
	var login adapter.ClaudeLogin
	if harness == domain.HarnessCC {
		own, err := natives[harness].own()
		if err != nil {
			return nil, err
		}
		claude, _ := d.cfg.Adapters[harness].(*adapter.ClaudeAdapter)
		if claude == nil {
			claude = adapter.NewClaudeAdapter("", "")
		}
		if login, err = claude.LoginForOthers(ctx, BuildCleanEnv(base, nil), environ(b, base), own, model); err != nil {
			return nil, err
		}
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, leaveRoom(b))
		}
	}()
	for _, dir := range []string{filepath.Dir(b.Home), b.Home, b.Config, b.Work, b.Grant.Scratch} {
		if err = managedDir(dir); err != nil {
			return nil, err
		}
	}
	now := time.Now()
	if err = os.Chtimes(b.Home, now, now); err != nil { // see sweepRooms
		return nil, err
	}
	if err = removeCopy(filepath.Join(b.Home, "repos")); err != nil { // left by a turn that was cut off
		return nil, err
	}
	for i, repo := range repos {
		dest := b.Read[i+1]
		if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return nil, err
		}
		if _, err = copyRepo(ctx, repo, commitForOthers(repo), dest, d.grantRoots()); err != nil {
			return nil, err
		}
	}
	set := []string{"HOME=" + b.Home, "TMPDIR=" + b.Grant.Scratch}
	switch harness {
	case domain.HarnessCC, domain.HarnessFake:
		set = append(set, "CLAUDE_CONFIG_DIR="+b.Config, "CLAUDE_SECURESTORAGE_CONFIG_DIR="+b.Config,
			"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "DISABLE_AUTOUPDATER=1")
		if login.Token != "" {
			set = append(set, "CLAUDE_CODE_OAUTH_TOKEN="+login.Token)
		}
	case domain.HarnessCodex:
		own, err := natives[harness].own()
		if err != nil {
			return nil, err
		}
		if !filepath.IsAbs(own) {
			return nil, say.Errorf("登录来源必须是绝对目录")
		}
		config, err := codexConnection(own)
		if err != nil {
			return nil, err
		}
		if err = managedFile(filepath.Join(b.Config, "config.toml"), config); err != nil {
			return nil, err
		}
		if err = linkLogin(filepath.Join(own, "auth.json"), filepath.Join(b.Config, "auth.json")); err != nil {
			return nil, err
		}
		set = append(set, "CODEX_HOME="+b.Config)
	default:
		return nil, errors.New("no room for this executor")
	}
	return environ(b, base, set...), nil
}

// leaveRoom takes out what the conversation needs only while a turn runs: the
// copies, the way to the owner's login, and whatever was left lying about.
func leaveRoom(b protocol.Boundary) error {
	errs := []error{
		removeCopy(filepath.Join(b.Home, "repos")),
		os.RemoveAll(filepath.Join(b.Config, "config.toml")),
		os.RemoveAll(filepath.Join(b.Config, "shell_snapshots")), // Codex writes down the environment, keys and all
	}
	login := filepath.Join(b.Config, "auth.json")
	if st, err := os.Lstat(login); err == nil && !st.Mode().IsRegular() {
		errs = append(errs, os.Remove(login)) // one that Codex renewed itself may be the only one that still works
	}
	entries, err := os.ReadDir(b.Grant.Scratch)
	if !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, err)
	}
	for _, e := range entries {
		errs = append(errs, os.RemoveAll(filepath.Join(b.Grant.Scratch, e.Name())))
	}
	return errors.Join(errs...)
}

// closeRoom is for a conversation that is over.
func closeRoom(b protocol.Boundary) error { return removeCopy(b.Home) }

// sweepRooms closes the rooms nobody has entered since then, those of deleted
// conversations among them.
func sweepRooms(since time.Time) error {
	rooms, err := roomsDir()
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(rooms)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	errs := []error{err}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.ModTime().Before(since) {
			errs = append(errs, removeCopy(filepath.Join(rooms, e.Name())))
		}
	}
	return errors.Join(errs...)
}

// roomKnows tells whether the executor can go on with this conversation of its
// own. One it had in the owner's home, or that was swept away, it cannot.
func roomKnows(b protocol.Boundary, ref string) bool {
	found := false
	_ = filepath.WalkDir(b.Config, func(_ string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() && ref != "" && strings.HasSuffix(strings.Split(e.Name(), ".jsonl")[0], ref) {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

// linkLogin points at the owner's login file without reading it. Not having one
// is fine, the login can also be in the keychain or behind a helper.
func linkLogin(own, dest string) error {
	if st, err := os.Stat(own); err != nil || !st.Mode().IsRegular() {
		return nil
	}
	st, err := os.Lstat(dest)
	if err == nil && st.Mode().IsRegular() {
		return nil // renewed by the executor, see leaveRoom
	}
	if err == nil {
		err = os.Remove(dest)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Symlink(own, dest)
}
