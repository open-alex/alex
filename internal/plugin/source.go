// Package plugin reads static plugin metadata and materializes pinned Git trees.
// It never installs plugins, starts servers or evaluates manifest commands.
package plugin

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// GitSource selects a directory within one commit. A pin takes precedence over
// the branch or tag, even if the ref has since moved.
type GitSource struct {
	URL, Ref, SHA, Subdir string
}

var (
	commitID   = regexp.MustCompile("^[0-9a-f]{40}$")
	githubRepo = regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9_.-]*/[.]*[A-Za-z0-9_-][A-Za-z0-9_.-]*$")
	scpSSH     = regexp.MustCompile("^git@[A-Za-z0-9][A-Za-z0-9.-]*:[A-Za-z0-9_./-]+$")
	control    = regexp.MustCompile("[[:cntrl:]]")
)

func relative(name string) (string, error) {
	p := strings.TrimSuffix(strings.TrimPrefix(name, "./"), "/")
	if name == "./" {
		p = "."
	}
	if !fs.ValidPath(p) || !filepath.IsLocal(p) || strings.ContainsAny(p, "\\:\x00") {
		return "", fmt.Errorf("unsafe relative path %q", name)
	}
	for part := range strings.SplitSeq(p, "/") {
		if strings.EqualFold(part, ".git") {
			return "", fmt.Errorf("reserved Git path %q", name)
		}
	}
	return p, nil
}

func ValidURL(raw string) bool { return (GitSource{URL: raw}).validate() == nil }

func (s GitSource) validate() error {
	if s.Subdir != "" {
		if _, err := relative(s.Subdir); err != nil {
			return err
		}
	}
	if s.SHA != "" && !commitID.MatchString(s.SHA) {
		return fmt.Errorf("sha must be a full lowercase 40-digit commit ID")
	}
	if r := s.Ref; r != "" {
		if control.MatchString(r) || strings.ContainsAny(r, " ~^:?*[\\") || strings.Contains(r, "..") ||
			strings.Contains(r, "@{") || strings.ContainsAny(r[:1], "-+./") || strings.HasSuffix(r, ".") {
			return fmt.Errorf("invalid Git ref %q", r)
		}
		for part := range strings.SplitSeq(r, "/") {
			if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
				return fmt.Errorf("invalid Git ref %q", r)
			}
		}
	}
	if scpSSH.MatchString(s.URL) {
		return nil
	}
	u, err := url.Parse(s.URL)
	if err != nil || strings.HasPrefix(s.URL, "-") || !strings.HasPrefix(s.URL, u.Scheme+"://") ||
		u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(u.Path, "\x00\r\n") {
		return fmt.Errorf("invalid Git URL (expected https, ssh or file)")
	}
	switch u.Scheme {
	case "https", "ssh":
		if forbiddenUserinfo(u) {
			return fmt.Errorf("remove HTTPS user information or SSH password from Git URL")
		}
		if u.Hostname() == "" || strings.HasPrefix(u.Hostname(), "-") || strings.HasPrefix(u.User.Username(), "-") {
			return fmt.Errorf("invalid Git host or username")
		}
	case "file":
		if u.User != nil || (u.Host != "" && u.Host != "localhost") || !filepath.IsAbs(u.Path) {
			return fmt.Errorf("file URL must identify a local repository")
		}
	default:
		return fmt.Errorf("unsupported Git protocol %q (expected https, ssh or file)", u.Scheme)
	}
	return nil
}

func forbiddenUserinfo(u *url.URL) bool {
	_, password := u.User.Password()
	return u.User != nil && (u.Scheme != "ssh" || password)
}

type Marketplace struct {
	Name, File string
	Plugins    []Entry
}

// For relative and local entries Source.Subdir is relative to the marketplace.
// Unsupported entries stay in order. Credentials are never retained.
// A nil Strict means true. Components are interpreted only when the plugin
// directory is available and we know whether it has its own manifest.
type Entry struct {
	Name, Version, Description string
	Kind                       string
	Source                     GitSource
	UnsupportedReason          string
	RawSource                  json.RawMessage
	Strict                     *bool
	Components                 map[string]json.RawMessage
}

// ReadMarketplaces returns all present catalogs in Claude, Codex order.
func ReadMarketplaces(dir string) ([]Marketplace, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	var markets []Marketplace
	r := reader{root: root}
	for _, file := range []string{".claude-plugin/marketplace.json", ".agents/plugins/marketplace.json"} {
		var doc struct {
			Name     string
			Metadata struct{ PluginRoot string }
			Plugins  []json.RawMessage
		}
		ok, err := r.readJSON(file, &doc)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		m := Marketplace{Name: doc.Name, File: file}
		for _, raw := range doc.Plugins {
			var item struct {
				Name, Version, Description string
				Source                     json.RawMessage
				Strict                     *bool
			}
			if err := json.Unmarshal(raw, &item); err != nil {
				return nil, fmt.Errorf("%s: plugin entry: %w", file, err)
			}
			e := Entry{Name: item.Name, Version: item.Version, Description: item.Description, RawSource: item.Source, Strict: item.Strict}
			if err := json.Unmarshal(raw, &e.Components); err != nil {
				return nil, err
			}
			for key := range e.Components {
				if key != "skills" && key != "mcpServers" && !slices.Contains(skippedComponents, key) {
					delete(e.Components, key)
				}
			}
			if err := e.parseSource(doc.Metadata.PluginRoot); err != nil {
				e.UnsupportedReason = err.Error()
			} else if e.Source.URL == "" {
				// A missing directory may belong to a sparse catalog. Do not
				// follow an existing link outside the marketplace.
				st, err := root.Stat(e.Source.Subdir)
				if err != nil && !os.IsNotExist(err) {
					e.UnsupportedReason = err.Error()
				} else if err == nil && !st.IsDir() {
					e.UnsupportedReason = "local source is not a directory"
				}
			}
			m.Plugins = append(m.Plugins, e)
		}
		markets = append(markets, m)
	}
	if len(markets) == 0 {
		return nil, fmt.Errorf("marketplace.json: %w", os.ErrNotExist)
	}
	return markets, nil
}

func (e *Entry) parseSource(prefix string) error {
	var raw struct{ Source, Repo, URL, Path, Ref, SHA string }
	var local string
	if json.Unmarshal(e.RawSource, &local) == nil && local != "" {
		e.Kind = "relative"
		if local != "." && !strings.HasPrefix(local, "./") {
			if prefix == "" || strings.Contains(local, "/") {
				return fmt.Errorf("relative source must start with ./")
			}
			local = strings.TrimSuffix(prefix, "/") + "/" + local
		}
		var err error
		e.Source.Subdir, err = relative(local)
		return err
	}
	if err := json.Unmarshal(e.RawSource, &raw); err != nil {
		return fmt.Errorf("invalid plugin source")
	}
	e.Kind = raw.Source
	// Do not retain a rejected credential-bearing URL in the raw entry,
	// even when another field (such as the ref or path) is also invalid.
	if u, err := url.Parse(raw.URL); !scpSSH.MatchString(raw.URL) && (err != nil || forbiddenUserinfo(u)) {
		e.RawSource = nil
	}
	s := GitSource{URL: raw.URL, Ref: raw.Ref, SHA: raw.SHA}
	switch raw.Source {
	case "local":
		var err error
		e.Source.Subdir, err = relative(raw.Path)
		return err
	case "github":
		if !githubRepo.MatchString(raw.Repo) {
			return fmt.Errorf("github source requires owner/repository")
		}
		s.URL = "https://github.com/" + raw.Repo
	case "url":
	case "git-subdir":
		var err error
		s.Subdir, err = relative(raw.Path)
		if err != nil {
			return err
		}
		if githubRepo.MatchString(s.URL) {
			s.URL = "https://github.com/" + s.URL
		}
	default:
		return fmt.Errorf("unsupported plugin source type %q", raw.Source)
	}
	if err := s.validate(); err != nil {
		return err
	}
	e.Source = s
	return nil
}
