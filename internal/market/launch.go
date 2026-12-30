package market

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/connector"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/plugin"
	"github.com/open-alex/alex/internal/say"
)

type Service struct {
	Name                          string
	Endpoint                      connector.Endpoint
	Ref                           connector.Ref
	Variables                     map[string]string
	RootEnv                       map[string]string
	Sensitive                     map[string]bool
	Unpinned, Remote, Unsupported bool
}
type Launch struct {
	Key, Digest string
	Endpoint    connector.Endpoint
	Environment map[string]string
	Values      map[string]string
	Request     connector.Request
}

func Run(ctx context.Context, home string, l Launch) connector.Result {
	bad := connector.Result{Error: say.T("插件文件已变化，请卸载后重新安装")}
	if !keyPattern.MatchString(l.Key) || !filepath.IsAbs(home) {
		return bad
	}
	installed := filepath.Join(folder(home), l.Key)
	work, err := os.MkdirTemp(folder(home), ".run-")
	if err != nil {
		return connector.Result{Error: say.T("临时工作区不可用")}
	}
	defer func() { _ = os.RemoveAll(work) }()
	// Copy and hash the same bytes. Never run from the retained tree.
	_, digest, err := copyAndFingerprint(installed, work)
	if err != nil || digest != l.Digest {
		return bad
	}
	for _, arg := range append(slices.Clone(l.Endpoint.Args), l.Endpoint.Command) {
		if !safeRootPath(arg, installed) {
			return bad
		}
	}
	values := maps.Clone(l.Values)
	if values == nil {
		values = map[string]string{}
	}
	for k, v := range values {
		if v == installed {
			values[k] = work
		}
	}
	return connector.RunEndpoint(ctx, l.Endpoint, l.Request, &connector.Runtime{Installed: installed, Work: work, Values: values, Secrets: l.Environment})
}

// Only accept a root token as a whole path or flag value. Do not clean
// away parent components: a symlink can change how the OS resolves them.
func safeRootPath(arg, root string) bool {
	prefix, tail, ok := strings.Cut(arg, root)
	if !ok {
		return true
	}
	if prefix != "" && !strings.HasSuffix(prefix, "=") {
		return false
	}
	if tail == "" {
		return true
	}
	if !strings.HasPrefix(tail, "/") || strings.Contains(tail, root) || strings.ContainsAny(tail, "\\\x00") {
		return false
	}
	return !slices.Contains(strings.Split(tail, "/"), "..")
}

func fingerprint(dir string) (map[string]string, string, error) { return copyAndFingerprint(dir, "") }

// Hash names, modes, link targets and regular file bytes, including files
// added by the last invocation. Never follow links or read special files.
func copyAndFingerprint(dir, work string) (map[string]string, string, error) {
	files := map[string]string{}
	remaining := int64(plugin.MaxBytes)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == dir && !d.IsDir() {
			return fs.ErrInvalid
		}
		if d.IsDir() {
			return nil
		}
		st, err := d.Info()
		if err != nil || len(files) >= plugin.MaxFiles || st.Size() > remaining {
			return fs.ErrInvalid
		}
		remaining -= st.Size()
		name, err := filepath.Rel(dir, path)
		if err != nil || !clean(name) || !utf8.ValidString(name) {
			return fs.ErrInvalid
		}
		dest := filepath.Join(work, name)
		if work != "" {
			if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
				return err
			}
		}
		h := sha256.New()
		switch {
		case st.Mode().IsRegular():
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer func() { _ = f.Close() }()
			var w io.Writer = h
			if work != "" {
				copy, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, st.Mode().Perm()|0200)
				if err != nil {
					return err
				}
				defer func() { _ = copy.Close() }()
				w = io.MultiWriter(h, copy)
			}
			n, err := io.Copy(w, io.LimitReader(f, st.Size()+1))
			if err != nil || n != st.Size() {
				return fs.ErrInvalid
			}
		case st.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if work != "" {
				if !filepath.IsLocal(target) || slices.Contains(strings.Split(target, "/"), "..") {
					return fs.ErrInvalid
				}
				if err := os.Symlink(target, dest); err != nil {
					return err
				}
			}
			_, _ = io.WriteString(h, target)
		default:
			return fs.ErrInvalid
		}
		files[name] = st.Mode().String() + hex.EncodeToString(h.Sum(nil))
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	b, _ := json.Marshal(files)
	return files, domain.ComputeHash(string(b)), nil
}

var placeholder = regexp.MustCompile(`^\$\{(user_config\.)?([a-zA-Z_][a-zA-Z0-9_.-]*)\}$`)

func services(m plugin.Manifest, dir string) ([]Service, []string) {
	var list []Service
	var skipped []string
	for _, k := range m.Skipped {
		if k != "userConfig" && clean(k) {
			skipped = append(skipped, k)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(m.MCPServers)) {
		server := m.MCPServers[name]
		s := Service{Name: name, Remote: server.RemoteHTTP, Unpinned: server.UnpinnedDownload}
		if !clean(name) {
			s.Name = ""
			s.Unsupported = true
		} else if !s.prepare(server, m, dir) {
			s.Unsupported = true
			s.Endpoint = connector.Endpoint{}
			s.Variables = nil
			s.RootEnv = nil
			s.Sensitive = nil
		}
		list = append(list, s)
	}
	return list, skipped
}

func (s *Service) prepare(server plugin.Server, m plugin.Manifest, dir string) bool {
	var cfg struct {
		connector.Endpoint
		EnvMap map[string]string `json:"env"`
	}
	dec := json.NewDecoder(bytes.NewReader(server.Raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&cfg) != nil || cfg.Bearer != "" {
		return false
	}
	replace := func(raw string) string { return strings.ReplaceAll(raw, rootToken, dir) }
	e := cfg.Endpoint
	if !safeRootPath(e.Command, rootToken) {
		return false
	}
	e.Command = replace(e.Command)
	if e.Command != "" && !filepath.IsAbs(e.Command) {
		if strings.Contains(e.Command, "/") {
			return false
		}
		if path, err := exec.LookPath(e.Command); err == nil && filepath.IsAbs(path) {
			e.Command = path
		}
	}
	for i, arg := range e.Args {
		if !safeRootPath(arg, rootToken) {
			return false
		}
		e.Args[i] = replace(arg)
		if strings.Contains(e.Args[i], "${") || !clean(e.Args[i]) {
			return false
		}
	}
	s.Variables = map[string]string{}
	s.Sensitive = map[string]bool{}
	for _, key := range e.Env {
		s.Variables[key] = key
		s.Sensitive[key] = m.UserConfig[key].Sensitive
	}
	s.RootEnv = map[string]string{}
	for key, value := range cfg.EnvMap {
		if value == rootToken {
			s.RootEnv[key] = dir
			continue
		}
		parts := placeholder.FindStringSubmatch(value)
		if parts == nil {
			return false
		}
		if parts[1] != "" {
			if _, ok := m.UserConfig[parts[2]]; !ok {
				return false
			}
		}
		s.Variables[key] = parts[2]
		s.Sensitive[key] = m.UserConfig[parts[2]].Sensitive
	}
	e.Env = slices.Sorted(maps.Keys(s.Variables))
	for key := range s.RootEnv {
		e.Env = append(e.Env, key)
	}
	slices.Sort(e.Env)
	if strings.Contains(e.Command+e.URL, "${") || !clean(e.Command+e.URL) {
		return false
	}
	raw, _ := json.Marshal(map[string]any{"mcpServers": map[string]connector.Endpoint{s.Name: e}})
	ref, err := connector.Parse(string(raw))
	if err != nil {
		return false
	}
	s.Ref = ref
	s.Endpoint = e
	return true
}
