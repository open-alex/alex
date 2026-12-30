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
	Unpinned, Remote, Unsupported bool
}
type Launch struct {
	Key, Digest string
	Endpoint    connector.Endpoint
	Environment map[string]string
	Request     connector.Request
}

func Run(ctx context.Context, home string, l Launch) connector.Result {
	bad := connector.Result{Error: say.T("插件文件已变化，请卸载后重新安装")}
	if !keyPattern.MatchString(l.Key) || !filepath.IsAbs(home) {
		return bad
	}
	_, digest, err := fingerprint(filepath.Join(folder(home), l.Key))
	if err != nil || digest != l.Digest {
		return bad
	}
	if l.Environment == nil {
		l.Environment = map[string]string{}
	}
	return connector.RunEndpoint(ctx, l.Endpoint, l.Request, l.Environment)
}

// Hash names, modes, link targets and regular file bytes, including files
// added by the last invocation. Never follow links or read special files.
func fingerprint(dir string) (map[string]string, string, error) {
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
		h := sha256.New()
		switch {
		case st.Mode().IsRegular():
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			n, err := io.Copy(h, io.LimitReader(f, st.Size()+1))
			_ = f.Close()
			if err != nil || n != st.Size() {
				return fs.ErrInvalid
			}
		case st.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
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
	replace := func(raw string) string { return strings.ReplaceAll(raw, "${CLAUDE_PLUGIN_ROOT}", dir) }
	e := cfg.Endpoint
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
		e.Args[i] = replace(arg)
		if strings.Contains(e.Args[i], "${") || !clean(e.Args[i]) {
			return false
		}
	}
	s.Variables = map[string]string{}
	for _, key := range e.Env {
		s.Variables[key] = key
	}
	s.RootEnv = map[string]string{}
	for key, value := range cfg.EnvMap {
		if value == "${CLAUDE_PLUGIN_ROOT}" {
			s.RootEnv[key] = dir
			continue
		}
		// Prompt for all referenced values, including non-sensitive fields.
		// A missing sensitivity flag must never cause plaintext persistence.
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
