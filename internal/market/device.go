// Package market handles non-executing, device-local marketplace operations.
// A fresh fetch directory is used even on retries. A previous process may
// have changed anything in its installation, including the manifest.
package market

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/plugin"
	"github.com/open-alex/alex/internal/protocol"
)

const rootToken = "${CLAUDE_PLUGIN_ROOT}"
const Method = protocol.MethodMarket
const RunMethod = protocol.MethodMarketRun
const Official = "https://github.com/open-alex/alex-ext"

type Query struct {
	Action, URL, Entry, MarketSHA, SHA, Key, Review string
}
type Entry struct{ ID, Name, Description, Kind, Reason, Version, Source string }
type Result struct {
	Error, MarketSHA string
	Entries          []Entry
	Package          Package
	Skills           []map[string]string
	SkillPaths       []string
	InvalidSkills    []string
}
type Package struct {
	Key, MarketSHA, SHA, Name, Version, Digest, Review string
	Files                                              map[string]string
	Services                                           []Service
	Skipped                                            []string
}

var keyPattern = regexp.MustCompile("^[a-f0-9]{64}$")
var unsafeURL = regexp.MustCompile(`(?i)(https?|ssh)://[^/\s]*@`)

func clean(s string) bool {
	return !unsafeURL.MatchString(s) && protocol.MaskText(s, len(s)) == s
}
func folder(home string) string { return filepath.Join(home, "node", "plugins") }

func Device(ctx context.Context, home string, q Query) Result {
	fail := func(code string) Result { return Result{Error: code} }
	if !filepath.IsAbs(home) {
		return fail("storage")
	}
	dir := folder(home)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fail("storage")
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return fail("storage")
	}
	if q.Action == "remove" {
		if !keyPattern.MatchString(q.Key) || os.RemoveAll(filepath.Join(dir, q.Key)) != nil {
			return fail("storage")
		}
		return Result{}
	}
	ctx, cancel := context.WithTimeout(ctx, 110*time.Second)
	defer cancel()
	tmp, err := os.MkdirTemp(dir, ".read-")
	if err != nil {
		return fail("storage")
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	root, err := plugin.Fetch(ctx, plugin.GitSource{URL: q.URL, SHA: q.MarketSHA}, tmp)
	if err != nil {
		return fail("fetch")
	}
	catalogs, err := plugin.ReadMarketplaces(root.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return fail("missing")
	}
	if err != nil {
		return fail("invalid")
	}
	out := Result{MarketSHA: root.SHA}
	var selected plugin.Entry
	for _, cat := range catalogs {
		for _, e := range cat.Plugins {
			id := domain.ComputeHash(cat.File, e.Name)
			row := Entry{ID: id, Name: e.Name, Description: e.Description, Version: e.Version, Kind: e.Kind, Source: e.Source.URL}
			if e.UnsupportedReason != "" || e.Name == "" || strings.HasPrefix(e.Source.URL, "file:") && !strings.HasPrefix(q.URL, "file:") {
				row.Reason = "source"
				if strings.HasPrefix(e.UnsupportedReason, "unsupported plugin source type") {
					row.Reason = "kind"
				}
				row.Source = ""
			}
			if !clean(row.Name + row.Description + row.Kind + row.Version + row.Source) {
				row = Entry{ID: id, Reason: "source"}
			}
			if id == q.Entry {
				if row.Reason != "" || selected.Name != "" {
					return fail("source")
				}
				selected = e
			}
			out.Entries = append(out.Entries, row)
		}
	}
	if q.Action == "browse" {
		return out
	}
	if selected.Name == "" || (q.Action != "preview" && q.Action != "install") {
		return fail("source")
	}
	src := selected.Source
	if src.URL == "" {
		src.URL = q.URL
		src.SHA = root.SHA
	}
	if q.SHA != "" {
		if src.SHA != "" && q.SHA != src.SHA {
			return fail("changed")
		}
		src.SHA = q.SHA
	}
	snap, err := plugin.Fetch(ctx, src, tmp)
	if err != nil {
		return fail("pluginFetch")
	}
	m, err := plugin.ReadPluginWithEntry(snap.Dir, selected)
	if err != nil || !clean(m.Name+m.Version) {
		return fail("invalid")
	}
	// Only newly fetched files are sealed. Verification must never change
	// the retained copy or repair a file that did not match.
	if err := filepath.WalkDir(snap.Dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.Chmod(path, info.Mode().Perm()&^0222)
	}); err != nil {
		return fail("storage")
	}
	p := Package{MarketSHA: root.SHA, SHA: snap.SHA, Name: m.Name, Version: m.Version}
	p.Files, p.Digest, err = fingerprint(snap.Dir)
	if err != nil {
		return fail("invalid")
	}
	// Two commits can select exactly the same plugin. Include effective
	// manifest inputs supplied by the catalog even if absent from the tree.
	definitions := map[string]json.RawMessage{}
	for name, s := range m.MCPServers {
		definitions[name] = s.Raw
	}
	inputs, _ := json.Marshal([]any{definitions, m.UserConfig, m.Skills})
	p.Key = domain.ComputeHash(q.Key, p.Digest, string(inputs))
	dest := filepath.Join(dir, p.Key)
	p.Services, p.Skipped = services(m, dest)
	err = out.readSkills(snap.Dir, m.Skills, dest)
	if err != nil {
		return fail("skills")
	}
	b, _ := json.Marshal(p)
	p.Review = domain.ComputeHash(string(b))
	if q.Action == "install" {
		if q.Review != p.Review {
			return fail("changed")
		}
		if err := os.Rename(snap.Dir, dest); err != nil {
			if _, digest, e := fingerprint(dest); e != nil || digest != p.Digest {
				return fail("storage")
			}
		}
	}
	out.Package = p
	out.Entries = nil
	return out
}

func (out *Result) readSkills(dir string, files []string, dest string) error {
	remaining := protocol.MaxBundleBytes
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, f := range files {
		if filepath.Base(f) != "SKILL.md" {
			continue
		}
		set, size, err := readSkill(root, files, strings.TrimSuffix(f, "SKILL.md"), dest, remaining)
		if err != nil {
			out.InvalidSkills = append(out.InvalidSkills, f)
			continue
		}
		out.Skills = append(out.Skills, set)
		out.SkillPaths = append(out.SkillPaths, f)
		remaining -= size
	}
	return nil
}

func readSkill(root *os.Root, files []string, prefix, dest string, remaining int) (map[string]string, int, error) {
	set := map[string]string{}
	size := 0
	for _, path := range files {
		name, ok := strings.CutPrefix(path, prefix)
		if !ok || name != "SKILL.md" && !protocol.ValidSkillFile(name) {
			continue
		}
		st, err := root.Stat(path)
		if err != nil || st.Size() > int64(remaining-size) || name == "SKILL.md" && st.Size() > 36000 {
			return nil, 0, fs.ErrInvalid
		}
		b, err := root.ReadFile(path)
		if err != nil || !utf8.Valid(b) {
			return nil, 0, fs.ErrInvalid
		}
		text := strings.ReplaceAll(string(b), rootToken, dest)
		size += len(text)
		if size > remaining {
			return nil, 0, fs.ErrInvalid
		}
		set[name] = text
	}
	md := set["SKILL.md"]
	delete(set, "SKILL.md")
	if _, err := protocol.CheckSkillFiles(set); err != nil {
		return nil, 0, err
	}
	set["SKILL.md"] = md
	return set, size, nil
}
