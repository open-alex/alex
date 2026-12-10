package driver

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// StandardSearchPaths returns deduplicated candidate binary directories combining user-declared
// extra paths with common macOS/Linux user toolchain locations (critical under non-login SSH).
func StandardSearchPaths(extra []string) []string {
	home, homeErr := os.UserHomeDir()
	if homeErr != nil {
		home = ""
	}
	raw := make([]string, 0, len(extra)+12)
	raw = append(raw, extra...)
	raw = append(raw,
		"/opt/homebrew/bin",
		"/opt/homebrew/sbin",
		"/usr/local/bin",
	)
	if home != "" {
		raw = append(raw,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, "go", "bin"),
			filepath.Join(home, ".cargo", "bin"),
			filepath.Join(home, ".bun", "bin"),
			filepath.Join(home, ".volta", "bin"),
			filepath.Join(home, ".npm-global", "bin"),
		)
	}
	raw = append(raw, "/usr/bin", "/bin")

	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		p := expandTilde(strings.TrimSpace(entry), home)
		if p == "" || slices.Contains(out, p) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// AugmentedPath appends any missing standard/extra binary directories to basePATH
// so child processes (e.g. `#!/usr/bin/env node` shims) resolve cleanly under non-login shells.
func AugmentedPath(basePATH string, extra []string) string {
	parts := make([]string, 0, 16)
	for seg := range strings.SplitSeq(basePATH, string(os.PathListSeparator)) {
		s := strings.TrimSpace(seg)
		if s != "" && !slices.Contains(parts, s) {
			parts = append(parts, s)
		}
	}
	for _, dir := range StandardSearchPaths(extra) {
		if !slices.Contains(parts, dir) {
			parts = append(parts, dir)
		}
	}
	return strings.Join(parts, string(os.PathListSeparator))
}

// ResolveBinary finds binary on the current PATH or in StandardSearchPaths(extra).
func ResolveBinary(binary string, extra []string) (string, error) {
	home, homeErr := os.UserHomeDir()
	if homeErr != nil {
		home = ""
	}
	binary = expandTilde(strings.TrimSpace(binary), home)
	if binary == "" {
		return "", fmt.Errorf("empty binary name")
	}
	if strings.ContainsRune(binary, filepath.Separator) {
		if isExecutableFile(binary) {
			return binary, nil
		}
		return "", fmt.Errorf("binary %q not executable", binary)
	}
	if found, err := exec.LookPath(binary); err == nil {
		return found, nil
	}
	for _, dir := range StandardSearchPaths(extra) {
		cand := filepath.Join(dir, binary)
		if isExecutableFile(cand) {
			return cand, nil
		}
	}
	return "", fmt.Errorf("binary %q not found in PATH or standard locations", binary)
}

func expandTilde(p, home string) string {
	if home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:])
	}
	return p
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	return info.Mode().Perm()&0o111 != 0
}
