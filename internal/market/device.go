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

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/plugin"
	"github.com/open-alex/alex/internal/protocol"
)

const Method = "node.market"
const RunMethod = "node.market.run"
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
}
type Package struct {
	Key, MarketSHA, SHA, Name, Version, Digest, Review string
	Files                                              map[string]string
	Services                                           []Service
	Skipped                                            []string
}

var keyPattern = regexp.MustCompile("^[a-f0-9]{64}$")
var unsafeURL = regexp.MustCompile("(?i)(https?|ssh)://[^/\\s]*@")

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
	key := domain.ComputeHash(q.Key, root.SHA, snap.SHA)
	dest := filepath.Join(dir, key)
	p := Package{Key: key, MarketSHA: root.SHA, SHA: snap.SHA, Name: m.Name, Version: m.Version}
	p.Files, p.Digest, err = fingerprint(snap.Dir)
	if err != nil {
		return fail("invalid")
	}
	p.Services, p.Skipped = services(m, dest)
	out.Skills, err = readSkills(snap.Dir, m.Skills, dest)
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

func readSkills(dir string, files []string, dest string) ([]map[string]string, error) {
	var sets []map[string]string
	remaining := protocol.MaxBundleBytes
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	for _, f := range files {
		if filepath.Base(f) != "SKILL.md" {
			continue
		}
		prefix := strings.TrimSuffix(f, "SKILL.md")
		set := map[string]string{}
		for _, path := range files {
			name, ok := strings.CutPrefix(path, prefix)
			if !ok || name != "SKILL.md" && !protocol.ValidSkillFile(name) {
				continue
			}
			st, err := root.Stat(path)
			if err != nil || st.Size() > int64(remaining) {
				return nil, fs.ErrInvalid
			}
			b, err := root.ReadFile(path)
			if err != nil {
				return nil, err
			}
			set[name] = strings.ReplaceAll(string(b), "${CLAUDE_PLUGIN_ROOT}", dest)
			remaining -= len(set[name])
			if remaining < 0 {
				return nil, fs.ErrInvalid
			}
		}
		sets = append(sets, set)
	}
	return sets, nil
}
