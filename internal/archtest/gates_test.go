package archtest

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The release gates in tests/ux/gates.py go by the names of tests. One that was renamed or
// taken out is only missed once every test has run, hours after the change that did it.
func TestTheReleaseGatesNameTestsThatExist(t *testing.T) {
	root := repoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "tests", "ux", "gates.py"))
	if err != nil {
		t.Fatal(err)
	}
	named := regexp.MustCompile(`(?m)^ +"(Test\w+)[^"]*": ?"`).FindAllSubmatch(raw, -1)
	if len(named) < 100 {
		t.Fatalf("read only %d names", len(named))
	}
	there, begins := map[string]bool{}, regexp.MustCompile(`(?m)^func (Test\w+)\(`)
	if err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != root && (strings.HasPrefix(d.Name(), ".") || slices.Contains([]string{"node_modules", "web", "dist"}, d.Name())) {
			return filepath.SkipDir
		}
		if !strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		for _, m := range begins.FindAllSubmatch(src, -1) {
			there[string(m[1])] = true
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, m := range named {
		if name := string(m[1]); !there[name] {
			t.Errorf("tests/ux/gates.py asks for %s, and there is no such test. Name the one that checks this now, or take the gate out together with the feature", name)
		}
	}
}
