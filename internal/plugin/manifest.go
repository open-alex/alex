package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
)

// Manifest lists portable files relative to the plugin root. Skipped contains
// component names only; their commands and definitions are never loaded.
type Manifest struct {
	File, Name, Version, Description string
	Skills, DevAlex, Skipped         []string
	MCPServers                       map[string]Server
}

// ReadPlugin prefers the portable manifest, then Claude, then Codex.
func ReadPlugin(dir string) (Manifest, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Manifest{}, err
	}
	defer func() { _ = root.Close() }()
	r := reader{root: root}
	var doc map[string]json.RawMessage
	var m Manifest
	for _, file := range []string{"plugin.json", ".claude-plugin/plugin.json", ".codex-plugin/plugin.json"} {
		ok, err := r.readJSON(file, &doc)
		if err != nil {
			return Manifest{}, err
		}
		if ok {
			m.File = file
			break
		}
	}
	if m.File == "" {
		return Manifest{}, fmt.Errorf("plugin.json: %w", os.ErrNotExist)
	}
	for key, dst := range map[string]*string{"name": &m.Name, "version": &m.Version, "description": &m.Description} {
		if v, ok := doc[key]; ok {
			if err := json.Unmarshal(v, dst); err != nil {
				return Manifest{}, fmt.Errorf("%s: %s: %w", m.File, key, err)
			}
		}
	}
	if m.Name == "" {
		return Manifest{}, fmt.Errorf("%s: missing plugin name", m.File)
	}
	for _, key := range []string{"agents", "apps", "channels", "commands", "experimental", "hooks", "lspServers", "monitors", "outputStyles", "settings", "themes", "workflows"} {
		if _, ok := doc[key]; ok {
			m.Skipped = append(m.Skipped, key)
		}
	}
	for file, key := range map[string]string{"hooks": "hooks", "agents": "agents", "commands": "commands", "output-styles": "outputStyles", "workflows": "workflows", ".lsp.json": "lspServers", "settings.json": "settings", ".app.json": "apps"} {
		if _, err := root.Lstat(file); err == nil && !slices.Contains(m.Skipped, key) {
			m.Skipped = append(m.Skipped, key)
		}
	}
	slices.Sort(m.Skipped)
	if m.Skills, err = r.files("skills"); err != nil {
		return Manifest{}, err
	}
	if m.DevAlex, err = r.files("dev.alex"); err != nil {
		return Manifest{}, err
	}
	m.MCPServers = make(map[string]Server)
	for _, file := range []string{"mcp.json", ".mcp.json"} {
		if err := r.mcpFile(&m, file, false); err != nil {
			return Manifest{}, err
		}
	}
	if raw, ok := doc["mcpServers"]; ok {
		if err := r.declaredMCP(&m, raw); err != nil {
			return Manifest{}, fmt.Errorf("%s: mcpServers: %w", m.File, err)
		}
	}
	return m, nil
}

// Use the same aggregate budget for explicitly referenced JSON and assets,
// even for a local directory that did not pass through Fetch.
type reader struct {
	root  *os.Root
	count int
	bytes int64
}

func (r *reader) charge(size int64) error {
	r.count++
	r.bytes += size
	if r.count > MaxFiles || r.bytes > MaxBytes {
		return errors.New("plugin exceeds file count or size limit")
	}
	return nil
}

func (r *reader) readJSON(file string, dst any) (bool, error) {
	st, err := r.root.Stat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	const limit = 2 << 20
	if !st.Mode().IsRegular() || st.Size() > limit {
		return false, fmt.Errorf("%s: expected regular JSON file up to %d bytes", file, limit)
	}
	if err := r.charge(st.Size()); err != nil {
		return false, err
	}
	f, err := r.root.Open(file)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(st, actual) {
		return false, fmt.Errorf("%s changed while reading", file)
	}
	b, err := io.ReadAll(io.LimitReader(f, st.Size()+1))
	if err != nil {
		return false, err
	}
	if int64(len(b)) != st.Size() {
		return false, fmt.Errorf("%s changed while reading", file)
	}
	if err := json.Unmarshal(b, dst); err != nil {
		return false, fmt.Errorf("%s: %w", file, err)
	}
	return true, nil
}

func (r *reader) files(dir string) ([]string, error) {
	st, err := r.root.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", dir)
	}
	var files []string
	err = fs.WalkDir(r.root.FS(), dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if _, err := relative(name); err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := r.root.Stat(name)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("expected a regular file at %q", name)
		}
		if err := r.charge(info.Size()); err != nil {
			return err
		}
		files = append(files, name)
		return nil
	})
	return files, err
}

func (r *reader) declaredMCP(m *Manifest, raw json.RawMessage) error {
	items := []json.RawMessage{raw}
	if raw[0] == '[' {
		if err := json.Unmarshal(raw, &items); err != nil {
			return err
		}
	}
	for _, item := range items {
		if item[0] == '"' {
			var file string
			if err := json.Unmarshal(item, &file); err != nil {
				return err
			}
			if strings.HasSuffix(file, ".mcpb") || strings.HasSuffix(file, ".dxt") {
				m.Skipped = append(m.Skipped, "mcpServers: "+file)
				continue
			}
			name, err := relative(file)
			if err != nil {
				return err
			}
			if !strings.HasSuffix(name, ".json") {
				return fmt.Errorf("expected an MCP JSON path, got %q", file)
			}
			if err := r.mcpFile(m, name, true); err != nil {
				return err
			}
		} else if err := m.mergeServers(item); err != nil {
			return err
		}
	}
	return nil
}

func (r *reader) mcpFile(m *Manifest, file string, required bool) error {
	var raw json.RawMessage
	ok, err := r.readJSON(file, &raw)
	if err != nil {
		return err
	}
	if !ok {
		if required {
			return fmt.Errorf("%s: %w", file, os.ErrNotExist)
		}
		return nil
	}
	var wrapped struct{ MCPServers json.RawMessage }
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	if wrapped.MCPServers != nil {
		raw = wrapped.MCPServers
	}
	if err := m.mergeServers(raw); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	return nil
}
