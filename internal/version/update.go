package version

import (
	"debug/buildinfo"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
)

// Release accepts an exact tagged-by-the-build-script identity, never a
// development build or a local build with uncommitted changes.
func Release(label, commit string) bool {
	_, err := hex.DecodeString(commit)
	_, ok := numbers(label)
	return ok && len(commit) == 40 && err == nil
}

func numbers(label string) ([3]int, bool) {
	var n [3]int
	_, err := fmt.Sscanf(label, "%d.%d.%d", &n[0], &n[1], &n[2])
	return n, err == nil && min(n[0], n[1], n[2]) >= 0 && fmt.Sprintf("%d.%d.%d", n[0], n[1], n[2]) == label
}

// Advances refuses a downgrade, including the ambiguous case of two builds
// with equal numbers but different commits.
func Advances(current, target string) bool {
	a, valid := numbers(current)
	b, ok := numbers(target)
	if !valid || !ok {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// MatchesRelease checks the Go main package, embedded release identity and
// actual build target. A file's name is not evidence of its architecture.
func MatchesRelease(f io.ReaderAt, os, arch, label, commit string) bool {
	if !Release(label, commit) {
		return false
	}
	meta, err := buildinfo.Read(f)
	if err != nil || meta.Path != "github.com/open-alex/alex/cmd/alex" {
		return false
	}
	var platform, chip string
	for _, item := range meta.Settings {
		switch item.Key {
		case "GOOS":
			platform = item.Value
		case "GOARCH":
			chip = item.Value
		}
	}
	build := Of(f)
	return platform == os && chip == arch && build.Version == label && strings.EqualFold(build.Commit, commit)
}
