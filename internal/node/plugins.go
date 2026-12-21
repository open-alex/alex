package node

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var validPluginSegment = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

// PluginManifest describes an installed Node-side plugin stored in the isolated plugins directory (G34).
type PluginManifest struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	SHA256       string   `json:"sha256"`
	Description  string   `json:"description,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	Restricted   bool     `json:"restricted,omitempty"`
	InstallDir   string   `json:"install_dir,omitempty"`
}

// PluginManager isolates all plugin files strictly under `<nodeHome>/plugins/<id>@<version>`.
// Path traversal (`..`), absolute paths, and symlink escapes outside the plugins root are rejected.
type PluginManager struct {
	root string
}

// NewPluginManager initializes an isolated plugins directory rooted at filepath.Join(baseDir, "plugins").
func NewPluginManager(baseDir string) (*PluginManager, error) {
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, err
	}
	root := filepath.Join(absBase, "plugins")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	return &PluginManager{root: resolved}, nil
}

// Root returns the canonical absolute path of the isolated plugins directory.
func (pm *PluginManager) Root() string { return pm.root }

func validatePluginIdent(id, version string) error {
	if !validPluginSegment.MatchString(id) || strings.Contains(id, "..") {
		return fmt.Errorf("invalid plugin id %q", id)
	}
	if !validPluginSegment.MatchString(version) || strings.Contains(version, "..") {
		return fmt.Errorf("invalid plugin version %q", version)
	}
	return nil
}

func ensureContained(root, target string) error {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("path %q escapes isolated plugin root", target)
	}
	return nil
}

func validateRelBundlePath(rel string) (string, error) {
	if rel == "" || filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) {
		return "", fmt.Errorf("plugin file path %q must be relative", rel)
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.IsAbs(clean) {
		return "", fmt.Errorf("plugin file path %q contains invalid traversal", rel)
	}
	return clean, nil
}

// Install writes plugin files strictly inside `<root>/<id>@<version>` and persists manifest.json.
func (pm *PluginManager) Install(manifest PluginManifest, files map[string][]byte) (PluginManifest, error) {
	if err := validatePluginIdent(manifest.ID, manifest.Version); err != nil {
		return PluginManifest{}, err
	}
	dirName := manifest.ID + "@" + manifest.Version
	pluginDir := filepath.Join(pm.root, dirName)
	if err := ensureContained(pm.root, pluginDir); err != nil {
		return PluginManifest{}, err
	}
	if fi, err := os.Lstat(pluginDir); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return PluginManifest{}, fmt.Errorf("plugin target %q must not be a symlink", pluginDir)
	}
	if err := os.MkdirAll(pluginDir, 0o700); err != nil {
		return PluginManifest{}, err
	}
	resolvedDir, err := filepath.EvalSymlinks(pluginDir)
	if err != nil {
		return PluginManifest{}, err
	}
	if err := ensureContained(pm.root, resolvedDir); err != nil {
		return PluginManifest{}, err
	}

	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	h := sha256.New()
	for _, k := range keys {
		cleanRel, err := validateRelBundlePath(k)
		if err != nil {
			return PluginManifest{}, err
		}
		target := filepath.Join(resolvedDir, cleanRel)
		if err := ensureContained(resolvedDir, target); err != nil {
			return PluginManifest{}, err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return PluginManifest{}, err
		}
		// Re-check resolved parent dir to block intermediate symlink escapes.
		resolvedParent, err := filepath.EvalSymlinks(filepath.Dir(target))
		if err != nil {
			return PluginManifest{}, err
		}
		if err := ensureContained(resolvedDir, resolvedParent); err != nil {
			return PluginManifest{}, err
		}
		if fi, err := os.Lstat(target); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			return PluginManifest{}, fmt.Errorf("plugin file %q must not be a symlink", cleanRel)
		}
		data := files[k]
		if err := os.WriteFile(target, data, 0o600); err != nil {
			return PluginManifest{}, err
		}
		_, _ = h.Write([]byte(cleanRel))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(data)
		_, _ = h.Write([]byte{0})
	}

	manifest.SHA256 = hex.EncodeToString(h.Sum(nil))
	manifest.InstallDir = resolvedDir
	b, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return PluginManifest{}, err
	}
	if err := os.WriteFile(filepath.Join(resolvedDir, "manifest.json"), b, 0o600); err != nil {
		return PluginManifest{}, err
	}
	return manifest, nil
}

// ReadFile reads a single file strictly from inside `<root>/<id>@<version>`.
func (pm *PluginManager) ReadFile(id, version, relPath string) ([]byte, error) {
	if err := validatePluginIdent(id, version); err != nil {
		return nil, err
	}
	cleanRel, err := validateRelBundlePath(relPath)
	if err != nil {
		return nil, err
	}
	pluginDir := filepath.Join(pm.root, id+"@"+version)
	resolvedDir, err := filepath.EvalSymlinks(pluginDir)
	if err != nil {
		return nil, err
	}
	if err := ensureContained(pm.root, resolvedDir); err != nil {
		return nil, err
	}
	target := filepath.Join(resolvedDir, cleanRel)
	resolvedTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return nil, err
	}
	if err := ensureContained(resolvedDir, resolvedTarget); err != nil {
		return nil, err
	}
	return os.ReadFile(resolvedTarget)
}

// List returns all installed plugin manifests under the isolated root.
func (pm *PluginManager) List() ([]PluginManifest, error) {
	entries, err := os.ReadDir(pm.root)
	if err != nil {
		return nil, err
	}
	out := make([]PluginManifest, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(pm.root, e.Name(), "manifest.json"))
		if err != nil {
			continue
		}
		var m PluginManifest
		if json.Unmarshal(raw, &m) == nil && m.ID != "" {
			out = append(out, m)
		}
	}
	return out, nil
}
