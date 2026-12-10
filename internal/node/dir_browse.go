package node

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/open-alex/alex/internal/driver"
)

const (
	defaultBrowseMaxEntries = 200
	hardBrowseMaxEntries    = 500
)

// ListNodeDirRequest mirrors nodepb.ListNodeDirCommand.
type ListNodeDirRequest struct {
	Path          string
	IncludeHidden bool
	MaxEntries    int
}

// DirEntry summarizes one browsable subdirectory without spawning external git subprocesses.
type DirEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsGit bool   `json:"is_git"`
}

// ListNodeDirResult is serialized inside CommandAck.result_json for ListNodeDirCommand.
type ListNodeDirResult struct {
	OK        bool       `json:"ok"`
	Path      string     `json:"path"`
	HomeDir   string     `json:"home_dir,omitempty"`
	Parent    string     `json:"parent,omitempty"`
	IsGit     bool       `json:"is_git"`
	Entries   []DirEntry `json:"entries"`
	More      bool       `json:"more,omitempty"`
	ErrorCode string     `json:"error_code,omitempty"`
	Message   string     `json:"message,omitempty"`
}

func resolveBestEffort(p string) string {
	clean := filepath.Clean(strings.TrimSpace(p))
	if clean == "" || clean == "." {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	return clean
}

// isBrowseBlocked allows read-only traversal of "/" and the node user's own home directory
// (so DirBrowser opens "~" and follows breadcrumbs) unless that exact directory is configured
// as alexHome. Mounting/verification still enforces driver.IsSensitiveHostPath verbatim, and
// every sensitive subdirectory (such as "~/.ssh", "$ALEX_HOME", "/etc", "/root") stays blocked.
func isBrowseBlocked(target, alexHome, homeDir, resolvedHome string) bool {
	clean := filepath.Clean(target)
	if alexHome != "" {
		cleanAlex := filepath.Clean(alexHome)
		resolvedAlex := resolveBestEffort(alexHome)
		if clean == cleanAlex || (resolvedAlex != "" && clean == resolvedAlex) {
			return true
		}
	}
	if clean == string(filepath.Separator) {
		return false
	}
	if (homeDir != "" && clean == homeDir) || (resolvedHome != "" && clean == resolvedHome) {
		return false
	}
	return driver.IsSensitiveHostPath(clean, alexHome)
}

func hasShallowGitMarker(dirPath string) bool {
	_, err := os.Stat(filepath.Join(dirPath, ".git"))
	return err == nil
}

// ListNodeDir enumerates immediate subdirectories under req.Path (defaulting to the Node user's home dir),
// blocking sensitive host/Alex directories and symlink escapes.
func (m *RepoManager) ListNodeDir(req ListNodeDirRequest) ListNodeDirResult {
	homeDir, hErr := os.UserHomeDir()
	if hErr != nil {
		homeDir = ""
	}
	homeDir = filepath.Clean(strings.TrimSpace(homeDir))
	if homeDir == "." {
		homeDir = ""
	}
	resolvedHome := resolveBestEffort(homeDir)
	maxEntries := req.MaxEntries
	if maxEntries <= 0 {
		maxEntries = defaultBrowseMaxEntries
	}
	if maxEntries > hardBrowseMaxEntries {
		maxEntries = hardBrowseMaxEntries
	}

	raw := strings.TrimSpace(req.Path)
	switch {
	case raw == "":
		if homeDir == "" {
			return ListNodeDirResult{
				ErrorCode: "path_not_found",
				Message:   "unable to resolve node home directory",
				Entries:   []DirEntry{},
			}
		}
		raw = homeDir
	case raw == "~" && homeDir != "":
		raw = homeDir
	case strings.HasPrefix(raw, "~/") && homeDir != "":
		raw = filepath.Join(homeDir, raw[2:])
	}

	if !filepath.IsAbs(raw) {
		return ListNodeDirResult{
			Path:      raw,
			HomeDir:   homeDir,
			ErrorCode: "invalid_path",
			Message:   "path must be absolute",
			Entries:   []DirEntry{},
		}
	}
	clean := filepath.Clean(raw)
	if isBrowseBlocked(clean, m.alexHome, homeDir, resolvedHome) {
		return ListNodeDirResult{
			Path:      clean,
			HomeDir:   homeDir,
			ErrorCode: "sensitive_path_denied",
			Message:   "directory is protected by node safety policy",
			Entries:   []DirEntry{},
		}
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return browseErrResult(clean, homeDir, err)
	}
	resolved = filepath.Clean(resolved)
	if isBrowseBlocked(resolved, m.alexHome, homeDir, resolvedHome) {
		return ListNodeDirResult{
			Path:      resolved,
			HomeDir:   homeDir,
			ErrorCode: "sensitive_path_denied",
			Message:   "directory resolves inside a protected host path",
			Entries:   []DirEntry{},
		}
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return browseErrResult(resolved, homeDir, err)
	}
	if !info.IsDir() {
		return ListNodeDirResult{
			Path:      resolved,
			HomeDir:   homeDir,
			Parent:    filepath.Dir(resolved),
			ErrorCode: "not_a_directory",
			Message:   "path is not a directory",
			Entries:   []DirEntry{},
		}
	}

	dirEntries, err := os.ReadDir(resolved)
	if err != nil {
		return browseErrResult(resolved, homeDir, err)
	}

	entries := make([]DirEntry, 0, min(len(dirEntries), maxEntries))
	for _, de := range dirEntries {
		name := de.Name()
		if !req.IncludeHidden && strings.HasPrefix(name, ".") {
			continue
		}
		childPath := filepath.Join(resolved, name)
		isDir := de.IsDir()
		targetPath := childPath
		if !isDir && de.Type()&os.ModeSymlink != 0 {
			linkTarget, lErr := filepath.EvalSymlinks(childPath)
			if lErr != nil {
				continue
			}
			st, sErr := os.Stat(linkTarget)
			if sErr != nil || !st.IsDir() {
				continue
			}
			isDir = true
			targetPath = filepath.Clean(linkTarget)
		}
		if !isDir {
			continue
		}
		if isBrowseBlocked(childPath, m.alexHome, homeDir, resolvedHome) || isBrowseBlocked(targetPath, m.alexHome, homeDir, resolvedHome) {
			continue
		}
		entries = append(entries, DirEntry{
			Name:  name,
			Path:  childPath,
			IsGit: hasShallowGitMarker(targetPath),
		})
	}

	sort.Slice(entries, func(i, j int) bool {
		li := strings.ToLower(entries[i].Name)
		lj := strings.ToLower(entries[j].Name)
		if li != lj {
			return li < lj
		}
		return entries[i].Name < entries[j].Name
	})

	more := false
	if len(entries) > maxEntries {
		entries = entries[:maxEntries]
		more = true
	}

	parent := filepath.Dir(resolved)
	if parent == resolved {
		parent = ""
	}
	return ListNodeDirResult{
		OK:      true,
		Path:    resolved,
		HomeDir: homeDir,
		Parent:  parent,
		IsGit:   hasShallowGitMarker(resolved),
		Entries: entries,
		More:    more,
	}
}

func browseErrResult(p, homeDir string, err error) ListNodeDirResult {
	parent := filepath.Dir(p)
	if parent == p || parent == "." {
		parent = ""
	}
	code := "browse_failed"
	msg := "unable to read directory"
	switch {
	case errors.Is(err, os.ErrNotExist):
		code = "path_not_found"
		msg = "directory does not exist"
	case errors.Is(err, os.ErrPermission):
		code = "permission_denied"
		msg = "permission denied"
	}
	return ListNodeDirResult{
		Path:      p,
		HomeDir:   homeDir,
		Parent:    parent,
		ErrorCode: code,
		Message:   msg,
		Entries:   []DirEntry{},
	}
}
