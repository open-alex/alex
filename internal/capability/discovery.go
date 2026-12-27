// Package capability reads a fixed set of local configuration files. Scanning
// never connects to an endpoint, loads plugins, or runs a native hook.
package capability

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/open-alex/alex/internal/connector"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/extension"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
	"github.com/pelletier/go-toml/v2"
)

const Method = "node.discover_capabilities"

type Query struct{ Kind, Pick string }
type Entry struct{ ID, Name, Source, File, Kind, Reason string }
type Result struct {
	Items  []Entry
	Issues []string
	Ref    *connector.Ref  `json:",omitempty"`
	Spec   *extension.Spec `json:",omitempty"`
}
type source struct{ dir, file, label string }

var safeName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)

func read(src source) ([]byte, error) {
	home, e := os.UserHomeDir()
	if e != nil {
		return nil, e
	}
	base, e := filepath.EvalSymlinks(home)
	if e != nil {
		return nil, e
	}
	dir := filepath.Join(base, src.dir)
	env := "CODEX_HOME"
	if src.dir == ".claude" {
		env = "CLAUDE_CONFIG_DIR"
	}
	if src.dir != "" && os.Getenv(env) != "" {
		dir = filepath.Clean(os.Getenv(env))
	}
	if !filepath.IsAbs(dir) || !filepath.IsLocal(filepath.Join(".", src.file)) {
		return nil, os.ErrInvalid
	}
	rel, e := filepath.Rel(base, dir)
	if e != nil || !filepath.IsLocal(rel) {
		return nil, os.ErrInvalid
	}
	actual, e := filepath.EvalSymlinks(dir)
	if e != nil {
		return nil, e
	}
	if actual != dir {
		return nil, os.ErrInvalid
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return nil, e
	}
	defer func() { _ = root.Close() }()
	st, e := root.Lstat(src.file)
	if e != nil {
		return nil, e
	}
	if !st.Mode().IsRegular() || st.Size() > 2<<20 {
		return nil, os.ErrInvalid
	}
	f, e := root.Open(src.file)
	if e != nil {
		return nil, e
	}
	defer func() { _ = f.Close() }()
	fi, e := f.Stat()
	if e != nil || !os.SameFile(st, fi) {
		return nil, os.ErrInvalid
	}
	b, e := io.ReadAll(io.LimitReader(f, (2<<20)+1))
	if len(b) > 2<<20 {
		return nil, os.ErrInvalid
	}
	return b, e
}

func Discover(q Query) Result {
	var out Result
	// The picker exposes names and sources only. Both native formats already
	// resolve to the same pinned endpoint or restricted event specification.
	// Merge only equal, admissible configurations on this one device.
	type found struct {
		Entry
		ref  *connector.Ref
		spec *extension.Spec
	}
	var rows []found
	limited := false
	byConfig := map[string]int{}
	var sources []source
	switch q.Kind {
	case "mcp":
		sources = []source{{".codex", "config.toml", "Codex"}, {"", ".claude.json", "Claude Code"}, {".claude", "settings.json", "Claude Code"}}
	case "hooks":
		sources = []source{{".claude", "settings.json", "Claude Code"}, {".codex", "hooks.json", "Codex"}}
	default:
		return out
	}
	for _, src := range sources {
		b, e := read(src)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		var cfg struct {
			MCP   map[string]any `json:"mcpServers" toml:"mcp_servers"`
			Hooks map[string][]struct {
				Matcher string
				Hooks   []json.RawMessage
			} `json:"hooks" toml:"-"`
		}
		if e == nil {
			if src.file == "config.toml" {
				e = toml.Unmarshal(b, &cfg)
			} else {
				e = json.Unmarshal(b, &cfg)
			}
		}
		if e != nil {
			out.Issues = append(out.Issues, say.T("%s · %s 无法读取或格式有误", src.label, src.file))
			continue
		}
		add := func(entry Entry, ref *connector.Ref, spec *extension.Spec) {
			entry.Source = src.label
			entry.File = src.file
			key := ""
			if entry.Reason == "" {
				if ref != nil {
					key = domain.ComputeHash(ref.Name, ref.Kind, ref.Pin)
				} else if spec != nil {
					key = domain.ComputeHash(spec.Event, spec.Script)
				}
			}
			if i, ok := byConfig[key]; ok {
				prev := &rows[i]
				// A change to any contributor invalidates the combined selection.
				prev.ID = domain.ComputeHash(prev.ID, entry.ID)
				if !strings.Contains(prev.Source, src.label) {
					prev.Source += " / " + src.label
				}
				prev.File += " / " + src.file
				if prev.spec != nil {
					prev.Name = "hook-" + strings.ToLower(prev.Kind) + "-" + prev.ID[:6]
					prev.spec.Name = prev.Name
				}
				return
			}
			if len(rows) >= 128 {
				if !limited && len(out.Issues) < 4 {
					limited = true
					out.Issues = append(out.Issues, say.T("已达 128 项预览上限"))
				}
				return
			}
			if key != "" {
				byConfig[key] = len(rows)
			}
			rows = append(rows, found{entry, ref, spec})
		}
		if q.Kind == "mcp" {
			// Scanning and selecting must see the same first 128 entries.
			for _, name := range slices.Sorted(maps.Keys(cfg.MCP)) {
				server := cfg.MCP[name]
				if !safeName.MatchString(name) || store.RedactAndBoundPreview(name, len(name)) != name {
					continue
				}
				raw, e := json.Marshal(map[string]any{"mcpServers": map[string]any{name: server}})
				if e != nil {
					continue
				}
				ref, e := connector.Parse(string(raw))
				row := Entry{Name: name, ID: domain.ComputeHash(src.label, src.file, string(raw)), Kind: ref.Kind}
				if e != nil || store.RedactAndBoundPreview(string(raw), len(raw)) != string(raw) {
					row.Reason = say.T("含不支持的字段或内嵌凭据，请移除后手动导入")
				}
				add(row, &ref, nil)
			}
			continue
		}
		for _, event := range slices.Sorted(maps.Keys(cfg.Hooks)) {
			groups := cfg.Hooks[event]
			if !safeName.MatchString(event) {
				continue
			}
			for gi, group := range groups {
				for hi, raw := range group.Hooks {
					var hook struct{ Type, Script string }
					id := domain.ComputeHash(src.label, src.file, event, group.Matcher, fmt.Sprint(gi, "/", hi), string(raw))
					name := strings.ToLower(strings.Fields(src.label)[0]) + "-" + strings.ToLower(event) + "-" + id[:6]
					spec := extension.Spec{Name: name, Event: event}
					row := Entry{ID: id, Name: name, Kind: event}
					dec := json.NewDecoder(strings.NewReader(string(raw)))
					dec.DisallowUnknownFields()
					if dec.Decode(&hook) != nil || hook.Type != "starlark" || event == "Plugin" || group.Matcher != "" && group.Matcher != "*" {
						row.Reason = say.T("原生命令或条件无法安全映射，仅展示来源")
					} else {
						spec.Script = hook.Script
						if !spec.Valid() || store.RedactAndBoundPreview(spec.Script, len(spec.Script)) != spec.Script {
							row.Reason = say.T("不符合受限 Hook 规则")
						}
					}
					add(row, nil, &spec)
				}
			}
		}
	}
	for _, row := range rows {
		if q.Pick != "" && row.ID != q.Pick {
			continue
		}
		out.Items = append(out.Items, row.Entry)
		if q.Pick != "" && row.Reason == "" {
			out.Ref, out.Spec = row.ref, row.spec
		}
	}
	sort.Slice(out.Items, func(i, j int) bool { return out.Items[i].Name < out.Items[j].Name })
	return out
}
