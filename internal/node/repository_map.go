package node

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/open-alex/alex/internal/history"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

var gitSegment = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
var branchName = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,150}$`)

// Only the normalized host and repository path participate in identity. A URL
// with embedded credentials, a query, an ambiguous port or local path is never
// projected. URL userinfo and raw config are never returned to the Hub.
func remoteIdentity(raw string) string {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		if !strings.HasPrefix(raw, "git@") {
			return ""
		}
		host, rest, ok := strings.Cut(strings.TrimPrefix(raw, "git@"), ":")
		if !ok || strings.Contains(host, "/") {
			return ""
		}
		raw = "ssh://git@" + host + "/" + rest
	}
	u, e := url.Parse(raw)
	if e != nil || !slices.Contains([]string{"https", "ssh", "git", "http"}, u.Scheme) || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return ""
	}
	if u.User != nil && u.User.String() != "git" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if !gitSegment.MatchString(host) {
		return ""
	}
	defaults := map[string]string{"ssh": "22", "http": "80", "https": "443", "git": "9418"}
	if port := u.Port(); port != "" && defaults[u.Scheme] != port {
		host += ":" + port
	}
	path := strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git")
	parts := strings.Split(path, "/")
	if len(parts) < 2 || len(path) > 300 {
		return ""
	}
	for _, part := range parts {
		if part == "." || part == ".." || !gitSegment.MatchString(part) {
			return ""
		}
	}
	if host == "github.com" {
		path = strings.ToLower(path)
	}
	return host + "/" + path
}
func readRepoFile(root *os.Root, name string, maxSize int64) string {
	fi, e := root.Lstat(name)
	if e != nil || !fi.Mode().IsRegular() || fi.Size() > maxSize {
		return ""
	}
	f, e := root.Open(name)
	if e != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	b, e := io.ReadAll(io.LimitReader(f, maxSize+1))
	if e != nil || int64(len(b)) > maxSize {
		return ""
	}
	return strings.TrimSpace(string(b))
}
func originRemote(config string) string {
	origin := false
	found := ""
	for _, line := range strings.Split(config, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			origin = strings.EqualFold(line, `[remote "origin"]`)
			continue
		}
		if !origin {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if ok && strings.EqualFold(strings.TrimSpace(key), "url") {
			if found != "" {
				return ""
			}
			found = strings.Trim(strings.TrimSpace(val), "\"")
		}
	}
	return remoteIdentity(found)
}
func repoInfo(root *os.Root, base, path string) (protocol.RepositoryIdentity, bool) {
	info := protocol.RepositoryIdentity{Path: path, Main: path}
	rel, e := filepath.Rel(base, path)
	if e != nil || !filepath.IsLocal(rel) {
		return info, false
	}
	dot := filepath.Join(rel, ".git")
	fi, e := root.Lstat(dot)
	if e != nil {
		return info, false
	}
	meta := dot
	if fi.Mode().IsRegular() {
		// Linked worktrees must point at a reciprocal worktrees/<id> entry
		// within this same authorized root. Never follow an arbitrary gitfile.
		gitdir, ok := strings.CutPrefix(readRepoFile(root, dot, 4096), "gitdir: ")
		if !ok {
			return info, false
		}
		if !filepath.IsAbs(gitdir) {
			gitdir = filepath.Join(path, gitdir)
		}
		gitdir = filepath.Clean(gitdir)
		meta, e = filepath.Rel(base, gitdir)
		if e != nil || !filepath.IsLocal(meta) || filepath.Base(filepath.Dir(meta)) != "worktrees" {
			return info, false
		}
		dot = filepath.Dir(filepath.Dir(meta))
		if filepath.Base(dot) != ".git" || readRepoFile(root, filepath.Join(meta, "commondir"), 256) != "../.." || readRepoFile(root, filepath.Join(meta, "gitdir"), 4096) != filepath.Join(path, ".git") {
			return info, false
		}
		info.Main = filepath.Dir(filepath.Join(base, dot))
	} else if !fi.IsDir() {
		return info, false
	}
	for _, part := range []string{dot, meta, filepath.Join(dot, "objects"), filepath.Join(dot, "refs")} {
		st, e := root.Lstat(part)
		if e != nil || !st.IsDir() {
			return info, false
		}
	}
	head := readRepoFile(root, filepath.Join(meta, "HEAD"), 512)
	if head == "" {
		return info, false
	}
	if branch, ok := strings.CutPrefix(head, "ref: refs/heads/"); ok && branchName.MatchString(branch) {
		info.Branch = branch
	} else {
		info.Branch = "detached"
	}
	info.Remote = originRemote(readRepoFile(root, filepath.Join(dot, "config"), 128<<10))
	for _, m := range []struct{ file, tool string }{{"go.mod", "Go"}, {"package.json", "Node.js"}, {"pyproject.toml", "Python"}, {"requirements.txt", "Python"}, {"Cargo.toml", "Rust"}, {"pom.xml", "Java"}, {"Dockerfile", "Docker"}, {"Makefile", "Make"}} {
		if f, e := root.Lstat(filepath.Join(rel, m.file)); e == nil && f.Mode().IsRegular() && !slices.Contains(info.Tools, m.tool) {
			info.Tools = append(info.Tools, m.tool)
		}
	}
	return info, true
}

// mapPatience is for the whole inventory of one device.
const mapPatience = 75 * time.Second

func repositoryMap(ctx context.Context, dir string, queries []protocol.SessionDirs) protocol.RepositoryInventory {
	var out protocol.RepositoryInventory
	roots, e := inTime(ctx, folderPatience, func() ([]string, error) { return projectRoots(dir) })
	if errors.Is(e, os.ErrDeadlineExceeded) {
		out.Problem = directoryError(e).Error()
		return out
	}
	if ctx.Err() != nil {
		out.Limited, out.Problem = true, say.T("扫描超时")
		return out
	}
	if e != nil {
		out.Problem = say.T("本机未授权项目目录")
		return out
	}
	roots = slices.Compact(roots)
	if len(roots) > 24 {
		out.Problem = say.T("授权目录过多，请缩小范围")
		return out
	}
	refs := map[string]int{}
	extras := map[string]protocol.RepositoryIdentity{}
	// A device with years of conversations takes long to go through them. The
	// repositories are found without.
	begun := time.Now()
	talked := make(chan map[string]int, len(queries))
	for _, q := range queries {
		go func() {
			ctx, cancel := context.WithTimeout(ctx, mapPatience/2)
			defer cancel()
			talked <- history.Dirs(ctx, time.Now().AddDate(0, 0, -q.Days))
		}()
	}
	scans, closed := make([]protocol.RepoScan, len(roots)), make([]bool, len(roots))
	// Directories that give no answer. Nothing below them is asked for, or each of the
	// conversations held there would wait again.
	var silent []string
	walking, stop := context.WithTimeout(ctx, mapPatience*2/3)
	defer stop()
	for i, base := range roots {
		// Where everything is open, his home is looked through. The system and what other
		// people have on the disk is not, but for the places he worked in.
		from := base
		if base == everything {
			from = ownHome()
		}
		var e error
		if scans[i], e = scanRepositories(walking, dir, from); e != nil && walking.Err() == nil {
			scans[i].Skipped = 1
			closed[i] = base != everything
		}
		silent = append(silent, scans[i].Silent...)
	}
	late := time.After(max(folderPatience, time.Until(begun.Add(mapPatience/2+folderPatience))))
	for _, q := range queries {
		var said map[string]int
		select {
		case said = <-talked:
		case <-late:
			out.Limited = true
		}
		for cwd, n := range said {
			if withinProjectRoot(roots, cwd) == "" {
				out.Outside += n
				if q.DiscoveryOnce && len(extras) < 500 && ctx.Err() == nil && withinProjectRoot(silent, cwd) == "" {
					info, err := inTime(ctx, folderPatience, func() (protocol.RepositoryIdentity, error) {
						info, ok := sessionRepoMetadata(cwd)
						if !ok {
							return info, os.ErrNotExist
						}
						return info, nil
					})
					if errors.Is(err, os.ErrDeadlineExceeded) {
						silent = append(silent, cwd)
					}
					if err == nil {
						info.Sessions = extras[info.Path].Sessions + n
						extras[info.Path] = info
					}
				}
				continue
			}
			refs[cwd] += n
		}
	}
	visited := map[string]bool{}
	at := map[string]int{} // in out.Copies
	for i, base := range roots {
		scan := scans[i]
		out.Limited = out.Limited || scan.Limited
		out.Skipped += scan.Skipped
		for _, dir := range scan.Unread {
			if !slices.Contains(out.Unread, dir) && len(out.Unread) < 20 {
				out.Unread = append(out.Unread, dir)
			}
		}
		if closed[i] {
			continue
		}
		open := openRoot
		root, e := inTime(ctx, folderPatience, func() (*os.Root, error) { return open(base) })
		if e != nil {
			out.Skipped++
			continue
		}
		out.Roots++
		candidates := append(scan.Paths, scan.Worktrees...)
		for p := range refs {
			if withinProjectRoot([]string{base}, p) == "" || base == everything && passing(p) || withinProjectRoot(silent, p) != "" || ctx.Err() != nil {
				continue
			}
			at, err := inTime(ctx, folderPatience, func() (string, error) { return repositoryAbove(root, base, p), nil })
			if errors.Is(err, os.ErrDeadlineExceeded) {
				silent = append(silent, p)
			}
			if at != "" {
				candidates = append(candidates, at)
			}
		}
		for _, path := range candidates {
			if visited[path] || withinProjectRoot(silent, path) != "" {
				continue
			}
			if len(out.Copies) >= mostRepositories || ctx.Err() != nil {
				out.Limited = true
				break
			}
			info, err := inTime(ctx, folderPatience, func() (protocol.RepositoryIdentity, error) {
				info, ok := repoInfo(root, base, path)
				if !ok {
					return info, os.ErrInvalid
				}
				if rel, err := filepath.Rel(base, path); err == nil && filepath.IsLocal(rel) {
					collectManifestFacts(root, rel, &info)
				}
				return info, nil
			})
			if err != nil {
				if errors.Is(err, os.ErrDeadlineExceeded) {
					silent = append(silent, path)
				}
				out.Skipped++
				continue
			}
			visited[path] = true
			at[path] = len(out.Copies)
			out.Copies = append(out.Copies, info)
		}
		_ = root.Close()
	}
	// A repository can lie in another one. What was said there is not said of both.
	for cwd, n := range refs {
		for ; ; cwd = filepath.Dir(cwd) {
			if i, ok := at[cwd]; ok {
				out.Copies[i].Sessions += n
			} else if cwd != filepath.Dir(cwd) {
				continue
			}
			break
		}
	}
	for path, c := range extras {
		if visited[path] {
			continue
		}
		if len(out.Copies) >= mostRepositories {
			out.Limited = true
			break
		}
		out.Copies = append(out.Copies, c)
	}
	out.Limited = out.Limited || len(silent) > 0
	sort.Slice(out.Copies, func(i, j int) bool { return out.Copies[i].Path < out.Copies[j].Path })
	if ctx.Err() != nil {
		out.Problem = say.T("扫描超时")
	}
	return out
}

// repositoryAbove is the working directory that one belongs to, or nothing.
func repositoryAbove(root *os.Root, base, dir string) string {
	for cwd := filepath.Clean(dir); ; cwd = filepath.Dir(cwd) {
		rel, err := filepath.Rel(base, cwd)
		if err != nil || !filepath.IsLocal(rel) {
			return ""
		}
		if _, err = root.Lstat(filepath.Join(rel, ".git")); err == nil {
			return cwd
		}
		if cwd == base || cwd == filepath.Dir(cwd) {
			return ""
		}
	}
}

// temporary is where programs put what they do not keep.
var temporary = func() []string {
	tmp, _ := filepath.EvalSymlinks(os.TempDir())
	return []string{os.TempDir(), tmp, "/tmp", "/private/tmp"}
}

// passing tells of a directory that a program made for itself: a hidden or a temporary one.
func passing(path string) bool {
	return strings.Contains(path, "/.") || withinProjectRoot(temporary(), path) != ""
}

func (d *Daemon) serveRepositoryMap(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) {
	defer func() { <-d.dirSlots }()
	ctx, cancel := context.WithTimeout(ctx, mapPatience)
	defer cancel()
	reply := protocol.WireMessage{ID: msg.ID}
	var q []protocol.SessionDirs
	if json.Unmarshal(msg.Params, &q) != nil || len(q) > 1 {
		reply.Error = wireError(-32602, say.Errorf("范围无效"))
	} else {
		reply.Result, _ = json.Marshal(repositoryMap(ctx, d.cfg.NodeDir, q))
	}
	_ = d.writeWire(ctx, c, reply)
}

// A one-off inventory may only follow an already selected native session to
// the nearest Git root in this user's home. It never walks siblings, accepts
// paths from the Hub, changes project grants, or registers a workdir.
func sessionRepoMetadata(cwd string) (protocol.RepositoryIdentity, bool) {
	var empty protocol.RepositoryIdentity
	home, e := os.UserHomeDir()
	if e != nil || !filepath.IsAbs(cwd) || filepath.Clean(cwd) != cwd {
		return empty, false
	}
	base, e := filepath.EvalSymlinks(home)
	if e != nil || base == "/" {
		return empty, false
	}
	if rel, e := filepath.Rel(home, cwd); e == nil && filepath.IsLocal(rel) {
		cwd = filepath.Join(base, rel)
	}
	rel, e := filepath.Rel(base, cwd)
	if e != nil || !filepath.IsLocal(rel) || rel == "." {
		return empty, false
	}
	root, e := os.OpenRoot(base)
	if e != nil {
		return empty, false
	}
	defer func() { _ = root.Close() }()
	cur := "."
	for _, segment := range strings.Split(rel, string(filepath.Separator)) {
		if strings.HasPrefix(segment, ".") || strings.ContainsAny(segment, "\r\n") {
			return empty, false
		}
		cur = filepath.Join(cur, segment)
		st, err := root.Lstat(cur)
		if err != nil || !st.IsDir() {
			return empty, false
		}
	}
	for cur != "." {
		st, e := root.Lstat(filepath.Join(cur, ".git"))
		if e == nil {
			if st.Mode()&os.ModeSymlink != 0 {
				return empty, false
			}
			info, ok := repoInfo(root, base, filepath.Join(base, cur))
			if !ok {
				return empty, false
			}
			info.DiscoveryOnly = true
			return info, true
		}
		if !os.IsNotExist(e) {
			return empty, false
		}
		cur = filepath.Dir(cur)
	}
	return empty, false
}
