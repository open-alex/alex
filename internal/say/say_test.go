package say

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestEnglish(t *testing.T) {
	english()["没找到 %s：%w"] = "Could not find %s: %w"
	defer delete(english(), "没找到 %s：%w")
	defer Use("")
	kept := Errorf("没找到 %s：%w", "a.txt", fs.ErrNotExist)
	if got := kept.Error(); got != "没找到 a.txt：file does not exist" {
		t.Fatal(got)
	}
	Use("en")
	if got := kept.Error(); got != "Could not find a.txt: file does not exist" {
		t.Fatal(got)
	}
	if !errors.Is(kept, fs.ErrNotExist) {
		t.Fatal("the wrapped error is lost")
	}
	if got := T("还没有译文 100%"); got != "还没有译文 100%" {
		t.Fatal(got)
	}
}

// Every sentence has English with the same blanks, and en.json has no leftovers.
func TestNothingIsLeftUntranslated(t *testing.T) {
	blank := regexp.MustCompile(`%(\[\d+\])?[-+# 0]*[\d.]*[a-zA-Z]`)
	blanks := func(s string) []string {
		found := blank.FindAllString(s, -1)
		for i, b := range found {
			found[i] = regexp.MustCompile(`\[\d+\]`).ReplaceAllString(b, "")
		}
		slices.Sort(found)
		return found
	}
	used := map[string]bool{}
	for _, dir := range []string{"../../internal", "../../cmd"} {
		if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			set := token.NewFileSet()
			file, err := parser.ParseFile(set, path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) == 0 {
					return true
				}
				fn, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if pkg, ok := fn.X.(*ast.Ident); !ok || pkg.Name != "say" || !slices.Contains([]string{"T", "Later", "Errorf"}, fn.Sel.Name) {
					return true
				}
				text, ok := call.Args[0].(*ast.BasicLit)
				if !ok {
					return true // the sentence comes from a table, marked there with say.Later
				}
				zh, _ := strconv.Unquote(text.Value)
				used[zh] = true
				en := english()[zh]
				if n := len(call.Args) - 1; n > 0 && !strings.Contains(zh, "%[") && n != len(blanks(zh)) {
					t.Errorf("%s: %d values for %q", set.Position(text.Pos()), n, zh)
				}
				if en == "" {
					t.Errorf("%s: en.json has no English for %q", set.Position(text.Pos()), zh)
				} else if !slices.Equal(blanks(zh), blanks(en)) {
					t.Errorf("%s: the blanks differ: %q and %q", set.Position(text.Pos()), zh, en)
				}
				return true
			})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	for zh := range english() {
		if !used[zh] {
			t.Errorf("en.json still has %q, which nothing says", zh)
		}
	}
}
