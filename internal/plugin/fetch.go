package plugin

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	MaxFiles = 4096
	MaxBytes = 64 << 20
)

type Snapshot struct {
	Dir, SHA string
}

// Fetch publishes an immutable snapshot under the caller's private cache.
// Limits apply to the selected tree, including link text, before publication.
// Only the temporary bare repository sees Git metadata. No checkout, archive
// expansion, working tree filters or submodule initialization takes place.
func Fetch(ctx context.Context, src GitSource, cache string) (Snapshot, error) {
	if err := src.validate(); err != nil {
		return Snapshot{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	if err := os.MkdirAll(cache, 0700); err != nil {
		return Snapshot{}, err
	}
	tmp, err := os.MkdirTemp(cache, ".fetch-*")
	if err != nil {
		return Snapshot{}, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	g := gitRepo{ctx, tmp}
	if _, err = g.run("init", "--bare", "--template=", "--quiet", "."); err != nil {
		return Snapshot{}, err
	}
	want := cmp.Or(src.SHA, src.Ref, "HEAD")
	if _, err = g.run("fetch", "--quiet", "--depth=1", "--no-tags", "--no-recurse-submodules", "--no-auto-maintenance", "--", src.URL, want); err != nil {
		return Snapshot{}, fmt.Errorf("cannot fetch Git revision %q: %w", want, err)
	}
	sha, err := g.run("rev-parse", "--verify", "FETCH_HEAD^{commit}")
	if err != nil {
		return Snapshot{}, err
	}
	if !commitID.MatchString(sha) || src.SHA != "" && sha != src.SHA {
		return Snapshot{}, fmt.Errorf("expected commit %q, got %q", src.SHA, sha)
	}
	subdir, _ := relative(cmp.Or(src.Subdir, "."))
	spec := sha + "^{tree}"
	if subdir != "." {
		spec = sha + ":" + subdir
	}
	tree, err := g.run("rev-parse", "--verify", spec)
	if err != nil {
		return Snapshot{}, fmt.Errorf("cannot resolve Git directory %q: %w", subdir, err)
	}
	if !commitID.MatchString(tree) {
		return Snapshot{}, fmt.Errorf("invalid Git tree ID for %q", subdir)
	}
	snap := Snapshot{filepath.Join(cache, sha+"-"+tree), sha}
	if ok, err := cached(snap.Dir); err != nil {
		return Snapshot{}, err
	} else if ok {
		return snap, nil
	}
	dest := filepath.Join(tmp, "snapshot")
	if err := os.Mkdir(dest, 0700); err != nil {
		return Snapshot{}, err
	}
	if err := g.extract(tree, dest); err != nil {
		return Snapshot{}, fmt.Errorf("extract %q: %w", subdir, err)
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	if err := os.Rename(dest, snap.Dir); err != nil {
		// A concurrent fetch of the same tree may have won the rename.
		if ok, _ := cached(snap.Dir); !ok {
			return Snapshot{}, err
		}
	}
	return snap, nil
}

func cached(dir string) (bool, error) {
	st, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !st.IsDir() {
		return false, fmt.Errorf("invalid plugin cache entry %q", dir)
	}
	return true, nil
}

type gitRepo struct {
	ctx context.Context
	dir string
}

func (g gitRepo) command(args ...string) *exec.Cmd {
	options := []string{"-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false",
		"-c", "credential.interactive=false", "-c", "fetch.fsckObjects=true", "-c", "submodule.recurse=false"}
	cmd := exec.CommandContext(g.ctx, "git", append(options, args...)...)
	cmd.Dir = g.dir
	// Keep HOME, credential helpers and the SSH agent. Never inherit the
	// caller's repository, index or object store.
	for _, v := range cmd.Environ() {
		key, _, _ := strings.Cut(v, "=")
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_CONFIG", "GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS":
			continue
		}
		cmd.Env = append(cmd.Env, v)
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=false", "SSH_ASKPASS_REQUIRE=never", "GCM_INTERACTIVE=never",
		"GIT_SSH_COMMAND=ssh -o BatchMode=yes -o ConnectTimeout=10", "GIT_ALLOW_PROTOCOL=https:ssh:file", "GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	return cmd
}

// Do not echo Git stderr: it can contain credentials or remote-controlled text.
func (g gitRepo) run(args ...string) (string, error) {
	cmd := g.command(args...)
	var out bytes.Buffer
	if args[0] == "rev-parse" {
		cmd.Stdout = &out
	}
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w", args[0], cmp.Or(g.ctx.Err(), err))
	}
	return strings.TrimSpace(out.String()), nil
}

func (g gitRepo) stream(input string, read func(*bufio.Reader) error, args ...string) error {
	cmd := g.command(args...)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return cmp.Or(g.ctx.Err(), err)
	}
	err = read(bufio.NewReaderSize(out, 16<<10))
	if err != nil {
		_ = cmd.Cancel()
	}
	wait := cmd.Wait()
	if err = cmp.Or(g.ctx.Err(), err, wait); err != nil {
		return fmt.Errorf("git %s: %w", args[0], err)
	}
	return nil
}

type blob struct{ mode, id, name string }

func (g gitRepo) extract(tree, dir string) error {
	var files []blob
	var ids strings.Builder
	err := g.stream("", func(r *bufio.Reader) error {
		for {
			line, err := r.ReadSlice(0)
			if errors.Is(err, io.EOF) && len(line) == 0 {
				return nil
			}
			if err != nil {
				return err
			}
			header, name, ok := strings.Cut(string(line[:len(line)-1]), "\t")
			fields := strings.Fields(header)
			if !ok || len(fields) != 3 || !commitID.MatchString(fields[2]) {
				return errors.New("malformed Git tree")
			}
			if fields[0] == "160000" { // gitlink
				continue
			}
			if len(files) >= MaxFiles {
				return fmt.Errorf("file count exceeds %d", MaxFiles)
			}
			if p, err := relative(name); err != nil || p != name || p == "." {
				return fmt.Errorf("unsafe Git path %q", name)
			}
			files = append(files, blob{fields[0], fields[2], name})
			ids.WriteString(fields[2] + "\n")
		}
	}, "ls-tree", "-rz", tree)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return g.stream(ids.String(), func(r *bufio.Reader) error {
		remaining := int64(MaxBytes)
		var links []string
		for _, f := range files {
			line, err := r.ReadSlice('\n')
			if err != nil {
				return err
			}
			fields := strings.Fields(string(line))
			if len(fields) != 3 || fields[0] != f.id || fields[1] != "blob" {
				return fmt.Errorf("invalid blob %q", f.name)
			}
			n, err := strconv.ParseInt(fields[2], 10, 64)
			if err != nil || n < 0 || n > remaining {
				return fmt.Errorf("plugin size exceeds %d bytes at %q", MaxBytes, f.name)
			}
			remaining -= n
			if err := root.MkdirAll(path.Dir(f.name), 0700); err != nil {
				return err
			}
			if f.mode == "120000" {
				if n > 4096 {
					return fmt.Errorf("oversize symlink %q", f.name)
				}
				b := make([]byte, n)
				if _, err := io.ReadFull(r, b); err != nil {
					return err
				}
				if _, err := relative(string(b)); err != nil {
					return fmt.Errorf("unsafe symlink %q: %w", f.name, err)
				}
				if err := root.Symlink(string(b), f.name); err != nil {
					return err
				}
				links = append(links, f.name)
			} else if err := f.write(root, r, n); err != nil {
				return err
			}
			if sep, err := r.ReadByte(); err != nil || sep != '\n' {
				return errors.New("truncated Git blob")
			}
		}
		for _, name := range links {
			if _, err := root.Stat(name); err != nil {
				return fmt.Errorf("invalid symlink %q: %w", name, err)
			}
		}
		return nil
	}, "cat-file", "--batch")
}

func (f blob) write(root *os.Root, r io.Reader, n int64) error {
	mode := os.FileMode(0600)
	switch f.mode {
	case "100755":
		mode = 0700
	case "100644":
	default:
		return fmt.Errorf("invalid Git mode %q", f.mode)
	}
	file, err := root.OpenFile(f.name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.CopyN(file, r, n)
	return errors.Join(err, file.Close())
}
