package node

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

var (
	spareWord   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	spareCommit = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
	packRef     = regexp.MustCompile(`^refs/alex/pack/[A-Za-z0-9_-]+$`)
	spareRemote = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]+)?(/[A-Za-z0-9._-]+)+$`)
)

// spares is the repositories kept ready here. One step at a time is done to each.
type spares struct{ lines sync.Map }

func (s *spares) hold(id string) func() {
	line, _ := s.lines.LoadOrStore(id, &sync.Mutex{})
	line.(*sync.Mutex).Lock()
	return line.(*sync.Mutex).Unlock
}

// spareRoot is inside what the grant of the device lets turns work in.
func (d *Daemon) spareRoot() string {
	if d.grant != nil {
		return filepath.Join(realPath(d.grant.Work), "repos")
	}
	return filepath.Join(realPath(d.cfg.NodeDir), "repos")
}

// spareGit never asks for a password: nobody is there to give it.
func spareGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := gitCommand(ctx, SafeGitArgs(append([]string{"-C", dir}, args...)...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=https:ssh:file", "GIT_SSH_COMMAND="+cmp.Or(os.Getenv("GIT_SSH_COMMAND"), "ssh -o BatchMode=yes -o ConnectTimeout=10"))
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) } // it takes its lock files along, and the next one is not kept out
	cmd.WaitDelay = 2 * time.Second
	var out, bad strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &bad
	if err := cmd.Run(); err != nil {
		return "", failed(args[0], err, []byte(protocol.Scrub(bad.String())))
	}
	return strings.TrimSpace(out.String()), nil
}

func (d *Daemon) serveSpareRepo(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) {
	var q protocol.SpareRepoRequest
	reply := protocol.WireMessage{ID: msg.ID}
	if json.Unmarshal(msg.Params, &q) != nil {
		reply.Error = wireError(-32602, say.Errorf("目录请求格式错误"))
	} else {
		limit := time.Minute
		if q.Step == protocol.SpareUpdate || q.Step == protocol.SpareTake || q.Step == protocol.SpareResume || q.Step == protocol.SpareSync {
			limit = 10 * time.Minute // the first time it is all of the repository
		}
		if q.Step == protocol.SpareUpdate && q.Quick {
			limit = 8 * time.Second // release the repository lock for the cached open
		}
		ctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		if res, err := d.spareRepo(ctx, q); err != nil {
			reply.Error = wireError(-32003, err)
		} else {
			reply.Result, _ = json.Marshal(res)
		}
	}
	_ = d.writeWire(ctx, c, reply)
}

func (d *Daemon) spareRepo(ctx context.Context, q protocol.SpareRepoRequest) (protocol.SpareRepoResult, error) {
	var none protocol.SpareRepoResult
	bad := errors.New("invalid spare repository request")
	for _, word := range []string{q.ID, q.Name, q.Key, q.Token} {
		if word != "" && !spareWord.MatchString(word) {
			return none, bad
		}
	}
	if q.Remote != "" && !spareRemote.MatchString(q.Remote) || q.Branch != "" && (!branchName.MatchString(q.Branch) || q.Branch[0] == '-') ||
		q.Base != "" && !spareCommit.MatchString(q.Base) || q.Have != "" && !spareCommit.MatchString(q.Have) || q.Ref != "" && !packRef.MatchString(q.Ref) {
		return none, bad
	}
	switch q.Step {
	case protocol.SpareResume, protocol.SpareSync:
		if q.Key == "" || q.Name == "" || q.Base == "" || q.Branch != "alex/"+q.Key || q.Remote == "" ||
			q.ID != (protocol.RepositoryIdentity{Remote: q.Remote}).ID("") || q.Token != "" {
			return none, bad
		}
		defer d.spares.hold(q.ID)()
		if q.Step == protocol.SpareResume {
			return d.resumeSpare(ctx, q)
		}
		return d.syncSpare(ctx, q)
	case protocol.SpareUpdate, protocol.SpareOpen:
		if q.ID == "" {
			return none, bad
		}
		defer d.spares.hold(q.ID)()
		if q.Step == protocol.SpareUpdate {
			return d.updateSpare(ctx, q)
		}
		return d.openSpare(ctx, q)
	case protocol.SparePack, protocol.SpareTake, protocol.SpareClose:
		dir, err := d.spareDir(q.Dir)
		if err != nil {
			return none, err
		}
		defer d.spares.hold(dir)()
		switch q.Step {
		case protocol.SparePack:
			return d.packSpare(ctx, dir, q)
		case protocol.SpareTake:
			return d.takeSpare(ctx, dir, q)
		}
		return d.closeSpare(ctx, dir, q)
	case protocol.SpareRead, protocol.SpareWrite:
		if q.Token == "" {
			return none, bad
		}
		return d.pieceOfPack(q)
	}
	return none, bad
}

// spareDir is a repository that commits may go into or come from: one kept here, or
// any that the owner has let Alex work in.
func (d *Daemon) spareDir(dir string) (string, error) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || !filepath.IsAbs(dir) {
		return "", directoryError(cmp.Or(err, os.ErrNotExist))
	}
	if withinProjectRoot([]string{d.spareRoot()}, real) == "" && !d.mayOpen() && withinProjectRoot([]string{realPath(d.grant.Work)}, real) == "" {
		return "", errNotOpened
	}
	return real, nil
}

func (d *Daemon) packFile(token string) string { return filepath.Join(d.spareRoot(), "packs", token) }

func (d *Daemon) updateSpare(ctx context.Context, q protocol.SpareRepoRequest) (res protocol.SpareRepoResult, err error) {
	mirror := filepath.Join(d.spareRoot(), q.ID+".git")
	if err = os.MkdirAll(d.spareRoot(), 0o700); err != nil {
		return res, err
	}
	if !isDir(filepath.Join(mirror, "objects")) {
		if _, err = spareGit(ctx, d.spareRoot(), "init", "--quiet", "--bare", mirror); err != nil {
			return res, err
		}
	}
	if q.Remote != "" {
		if q.Token == "" && !d.mayAskRemote() {
			return res, say.Errorf("这台设备不允许访问共享远端")
		}
		for key, value := range map[string]string{"remote.origin.url": "https://" + q.Remote + ".git", "remote.origin.fetch": "+refs/heads/*:refs/remotes/origin/*"} {
			if _, err = spareGit(ctx, mirror, "config", key, value); err != nil {
				return res, err
			}
		}
	}
	if q.Token != "" {
		pack := d.packFile(q.Token)
		defer func() { _ = os.Remove(pack) }()
		if q.Branch == "" || q.Ref == "" {
			return res, errors.New("the pack does not say what it is of")
		}
		_, err = spareGit(ctx, mirror, "fetch", "--quiet", "--no-tags", pack, "+"+q.Ref+":refs/remotes/origin/"+q.Branch)
	} else {
		if q.Remote == "" {
			return res, say.Errorf("这个仓库没有远端")
		}
		if q.Branch == "" {
			said, e := spareGit(ctx, mirror, "ls-remote", "--symref", "origin", "HEAD")
			if e != nil {
				return res, e
			}
			line, _, _ := strings.Cut(said, "\n")
			q.Branch = strings.TrimPrefix(strings.TrimSuffix(line, "\tHEAD"), "ref: refs/heads/")
			if !branchName.MatchString(q.Branch) {
				return res, say.Errorf("远端没有默认分支，请写明从哪个分支开始")
			}
		}
		_, err = spareGit(ctx, mirror, "fetch", "--quiet", "--no-tags", "origin", "+refs/heads/"+q.Branch+":refs/remotes/origin/"+q.Branch)
	}
	if err != nil {
		return res, err
	}
	res.Branch = q.Branch
	res.Head, err = spareGit(ctx, mirror, "rev-parse", "--verify", "refs/remotes/origin/"+q.Branch+"^{commit}")
	return res, err
}

func (d *Daemon) openSpare(ctx context.Context, q protocol.SpareRepoRequest) (res protocol.SpareRepoResult, err error) {
	if q.Key == "" || q.Name == "" || q.Branch == "" {
		return res, errors.New("a spare directory needs a name, a key and a branch")
	}
	mirror := filepath.Join(d.spareRoot(), q.ID+".git")
	res.Dir, res.Branch = filepath.Join(d.spareRoot(), q.Key, q.Name), "alex/"+q.Key
	start := "refs/remotes/origin/" + q.Branch
	if q.Have != "" {
		start = q.Have
	}
	if !isDir(res.Dir) {
		if err = os.MkdirAll(filepath.Dir(res.Dir), 0o700); err != nil {
			return res, err
		}
		if _, err = spareGit(ctx, mirror, "worktree", "add", "--quiet", "--no-track", "-b", res.Branch, res.Dir, start); err != nil {
			return res, err
		}
	}
	res.Head, err = spareGit(ctx, res.Dir, "rev-parse", "--verify", "HEAD^{commit}")
	return res, err
}

// packSpare writes the commits that are neither at the remote nor on the other side.
func (d *Daemon) packSpare(ctx context.Context, dir string, q protocol.SpareRepoRequest) (res protocol.SpareRepoResult, err error) {
	from, without := "HEAD", []string{"--not", "--remotes=origin"}
	if q.Tip { // the other side cannot reach the remote
		without, from = nil, "refs/remotes/origin/"+cmp.Or(q.Branch, "HEAD")
		if q.Branch != "" { // as new as it can be had
			soon, enough := context.WithTimeout(ctx, 20*time.Second)
			_, _ = spareGit(soon, dir, "fetch", "--quiet", "--no-tags", "origin", "+refs/heads/"+q.Branch+":"+from)
			enough()
		}
		if _, e := spareGit(ctx, dir, "rev-parse", "--verify", "--quiet", from+"^{commit}"); e != nil {
			if from = "HEAD"; q.Branch != "" {
				from = "refs/heads/" + q.Branch
			}
		}
		if res.Branch = q.Branch; res.Branch == "" {
			name, e := spareGit(ctx, dir, "rev-parse", "--abbrev-ref", from)
			if name = strings.TrimPrefix(name, "origin/"); e != nil || name == "HEAD" || !branchName.MatchString(name) {
				return res, say.Errorf("请写明从哪个分支开始")
			}
			res.Branch = name
		}
	}
	if res.Head, err = spareGit(ctx, dir, "rev-parse", "--verify", from+"^{commit}"); err != nil {
		return res, err
	}
	if !q.Tip {
		said, err := spareGit(ctx, dir, "status", "--porcelain", "--untracked-files=normal")
		if err != nil {
			return res, err
		}
		if said != "" {
			res.Dirty = strings.Count(said, "\n") + 1
		}
	}
	if q.Have != "" {
		if _, e := spareGit(ctx, dir, "cat-file", "-e", q.Have+"^{commit}"); e == nil {
			if without == nil {
				without = []string{"--not"}
			}
			without = append(without, q.Have)
		}
	}
	n, err := spareGit(ctx, dir, append([]string{"rev-list", "--count", res.Head}, without...)...)
	if err != nil {
		return res, err
	}
	if res.Commits, err = strconv.Atoi(n); err != nil || res.Commits == 0 {
		return res, err
	}
	res.Token = domain.NewID("pack")
	res.Ref = "refs/alex/pack/" + res.Token
	pack := d.packFile(res.Token)
	if err = os.MkdirAll(filepath.Dir(pack), 0o700); err != nil {
		return res, err
	}
	d.dropOldPacks()
	// A pack can only name what has a name in the repository.
	if _, err = spareGit(ctx, dir, "update-ref", res.Ref, res.Head); err != nil {
		return res, err
	}
	defer func() { _, _ = spareGit(context.WithoutCancel(ctx), dir, "update-ref", "-d", res.Ref) }()
	if _, err = spareGit(ctx, dir, append([]string{"bundle", "create", "--quiet", pack, res.Ref}, without...)...); err != nil {
		return res, err
	}
	st, err := os.Stat(pack)
	if err == nil {
		res.Size = st.Size()
	}
	return res, err
}

func (d *Daemon) dropOldPacks() {
	list, _ := os.ReadDir(filepath.Join(d.spareRoot(), "packs"))
	for _, e := range list {
		if st, err := e.Info(); err == nil && time.Since(st.ModTime()) > time.Hour {
			_ = os.Remove(d.packFile(e.Name()))
		}
	}
}

func (d *Daemon) pieceOfPack(q protocol.SpareRepoRequest) (res protocol.SpareRepoResult, err error) {
	if q.Offset < 0 || len(q.Data) > protocol.SparePiece {
		return res, errors.New("not a piece of a pack")
	}
	path := d.packFile(q.Token)
	if q.Step == protocol.SpareRead {
		f, err := os.Open(path)
		if err != nil {
			return res, err
		}
		defer func() { _ = f.Close() }()
		res.Data = make([]byte, protocol.SparePiece)
		n, err := f.ReadAt(res.Data, q.Offset)
		if res.Data = res.Data[:n]; errors.Is(err, io.EOF) {
			err = nil
		}
		return res, err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return res, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = f.WriteAt(q.Data, q.Offset)
		err = errors.Join(err, f.Close())
	}
	return res, err
}

// takeSpare gives the commits a branch and leaves what is checked out alone. If the
// branch has gone another way meanwhile, they get one of their own.
func (d *Daemon) takeSpare(ctx context.Context, dir string, q protocol.SpareRepoRequest) (res protocol.SpareRepoResult, err error) {
	pack := d.packFile(q.Token)
	if q.Token == "" || q.Ref == "" || !strings.HasPrefix(q.Branch, "alex/") || q.Have == "" {
		return res, errors.New("the pack does not say what it is of")
	}
	if _, err = spareGit(ctx, dir, "bundle", "verify", "--quiet", pack); err != nil {
		// It builds on commits that have come to the remote since.
		if _, e := spareGit(ctx, dir, "fetch", "--quiet", "--no-tags", "origin"); e != nil {
			return res, errors.Join(err, e)
		}
	}
	res.Head = q.Have
	for _, res.Branch = range []string{q.Branch, q.Branch + "-" + q.Have[:8]} {
		if _, err = spareGit(ctx, dir, "fetch", "--quiet", "--no-tags", pack, q.Ref+":refs/heads/"+res.Branch); err == nil {
			_ = os.Remove(pack)
			return res, nil
		}
	}
	return res, err
}

// closeSpare removes a directory once all that was done in it is elsewhere.
func (d *Daemon) closeSpare(ctx context.Context, dir string, q protocol.SpareRepoRequest) (res protocol.SpareRepoResult, err error) {
	if withinProjectRoot([]string{d.spareRoot()}, dir) == "" || filepath.Dir(filepath.Dir(dir)) != d.spareRoot() {
		return res, errNotOpened
	}
	said, err := spareGit(ctx, dir, "status", "--porcelain")
	if err != nil {
		return res, err
	}
	more, err := spareGit(ctx, dir, "rev-list", "--count", "HEAD", "--not", "--remotes=origin")
	if err != nil {
		return res, err
	}
	if res.Head, err = spareGit(ctx, dir, "rev-parse", "HEAD"); err != nil {
		return res, err
	}
	if said != "" || more != "0" && res.Head != q.Have {
		res.Kept = true
		return res, nil
	}
	common, err := spareGit(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return res, err
	}
	if _, err = spareGit(ctx, common, "worktree", "remove", dir); err != nil {
		return res, err
	}
	_, _ = spareGit(ctx, common, "branch", "-D", "alex/"+filepath.Base(filepath.Dir(dir)))
	return res, os.Remove(filepath.Dir(dir))
}
