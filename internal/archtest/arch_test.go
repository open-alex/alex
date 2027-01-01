package archtest

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

func collectImports(t *testing.T, pkgDir string) map[string][]string {
	t.Helper()
	out := make(map[string][]string)
	entries, err := os.ReadDir(pkgDir)
	if os.IsNotExist(err) {
		return out
	}
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		full := filepath.Join(pkgDir, e.Name())
		f, err := parser.ParseFile(fset, full, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", full, err)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			out[e.Name()] = append(out[e.Name()], p)
		}
	}
	return out
}

func TestLayerImportBoundaries(t *testing.T) {
	root := repoRoot(t)
	rules := map[string][]string{
		"internal/feishu":   {"github.com/open-alex/alex/internal/hub", "github.com/open-alex/alex/internal/node"},
		"internal/domain":   {"github.com/open-alex/alex/internal/", "database/sql", "net/http", "os/exec", "modernc.org/"},
		"internal/protocol": {"github.com/open-alex/alex/internal/store", "github.com/open-alex/alex/internal/hub", "github.com/open-alex/alex/internal/node", "github.com/open-alex/alex/internal/adapter", "database/sql", "net/http", "os/exec"},
		"internal/store":    {"github.com/open-alex/alex/internal/hub", "github.com/open-alex/alex/internal/node", "github.com/open-alex/alex/internal/adapter", "net/http", "os/exec"},
		"internal/adapter":  {"github.com/open-alex/alex/internal/store", "github.com/open-alex/alex/internal/hub", "github.com/open-alex/alex/internal/node"},
		"internal/node":     {"github.com/open-alex/alex/internal/store", "github.com/open-alex/alex/internal/hub"},
	}

	for pkg, forbidden := range rules {
		impsByFile := collectImports(t, filepath.Join(root, pkg))
		for file, imps := range impsByFile {
			for _, imp := range imps {
				for _, bad := range forbidden {
					if strings.HasPrefix(imp, bad) || imp == bad {
						t.Errorf("layer violation: %s/%s imports forbidden package %q (rule %q)", pkg, file, imp, bad)
					}
				}
			}
		}
	}
}

// A device runs without the database of the Hub. Through a helper package it was linked in
// all the same, and every change of the store rebuilt the program of the devices.
func TestLayersDoNotReachFurtherThroughOthers(t *testing.T) {
	const module = "github.com/open-alex/alex/"
	root := repoRoot(t)
	for pkg, forbidden := range map[string][]string{
		"internal/node":     {"internal/store", "internal/hub"},
		"internal/adapter":  {"internal/store", "internal/hub", "internal/node"},
		"internal/feishu":   {"internal/hub", "internal/node"},
		"internal/store":    {"internal/hub", "internal/node", "internal/adapter"},
		"internal/protocol": {"internal/store", "internal/hub", "internal/node", "internal/adapter"},
	} {
		from, open := map[string]string{pkg: ""}, []string{pkg}
		for len(open) > 0 {
			at := open[0]
			open = open[1:]
			for _, imps := range collectImports(t, filepath.Join(root, at)) {
				for _, imp := range imps {
					next, ours := strings.CutPrefix(imp, module)
					if _, seen := from[next]; !ours || seen {
						continue
					}
					from[next] = at
					open = append(open, next)
				}
			}
		}
		for _, bad := range forbidden {
			if _, reached := from[bad]; reached {
				way := bad
				for at := from[bad]; at != ""; at = from[at] {
					way = at + " → " + way
				}
				t.Errorf("%s must not depend on %s: %s", pkg, bad, way)
			}
		}
	}
}

// What these count is to go down. SQL belongs in internal/store, where whoever writes also
// sees to what was read before. On the pages the conversation and the home page lean on each
// other, and what both need is to move out of them. Lower a limit once it is no longer reached.
func TestShortcutsDoNotSpread(t *testing.T) {
	root := repoRoot(t)
	for _, c := range []struct {
		what, dir, files, calls string
		most                    int
	}{
		{"Hub code that writes to the database itself", "internal/hub", `\.go$`, `\.Writer\(\)`, 18},
		{"Hub code that reads the database itself", "internal/hub", `\.go$`, `\.Reader\(\)`, 117},
		{"imports of components/home in components/chat", "web/src/components/chat", `\.tsx?$`, `from "@/components/home`, 40},
		{"imports of components/chat in components/home", "web/src/components/home", `\.tsx?$`, `from "@/components/chat`, 39},
		{"imports of components or pages in lib", "web/src/lib", `\.tsx?$`, `from "@/(components|pages)`, 6},
		{"imports of components or pages in api", "web/src/api", `\.tsx?$`, `from "@/(components|pages)`, 0},
	} {
		files, calls, n := regexp.MustCompile(c.files), regexp.MustCompile(c.calls), 0
		err := filepath.WalkDir(filepath.Join(root, c.dir), func(path string, e os.DirEntry, err error) error {
			if err != nil || e.IsDir() || !files.MatchString(path) || strings.HasSuffix(path, "_test.go") {
				return err
			}
			raw, err := os.ReadFile(path)
			n += len(calls.FindAll(raw, -1))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if n > c.most {
			t.Errorf("%d %s, at most %d", n, c.what, c.most)
		}
	}
}

// Only Linux shows the difference, and only once in a while.
func TestProgramsOfTestsCanBeStartedAtOnce(t *testing.T) {
	root := repoRoot(t)
	written := regexp.MustCompile(`os\.WriteFile\(.*, 0o?7[0-7]{2}\)`)
	for _, dir := range []string{"cmd", "internal", "scripts", "tests"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, _ os.DirEntry, err error) error {
			if err != nil || !strings.HasSuffix(path, "_test.go") {
				return err
			}
			body, err := os.ReadFile(path)
			for _, call := range written.FindAllString(string(body), -1) {
				t.Errorf("%s: write what the test starts with testprog.WriteFile: %s", path, call)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// Both limits are the size on the day they were set. Lower them when code moves
// out. Raising one takes a commit of its own that says why.
const (
	maxServerLines = 2285
	maxHubMethods  = 293
)

func TestHubDoesNotGrow(t *testing.T) {
	dir := filepath.Join(repoRoot(t), "internal", "hub")
	src, err := os.ReadFile(filepath.Join(dir, "server.go"))
	if err != nil {
		t.Fatal(err)
	}
	if n := bytes.Count(src, []byte("\n")); n > maxServerLines {
		t.Errorf("internal/hub/server.go has %d lines, limit %d. New code goes in the internal/hub file for its feature, or a new one. For routes, copy triggerRoutes in triggers_http.go.", n, maxServerLines)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	methods := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil {
				continue
			}
			recv := fn.Recv.List[0].Type
			if star, ok := recv.(*ast.StarExpr); ok {
				recv = star.X
			}
			if name, ok := recv.(*ast.Ident); ok && name.Name == "Hub" {
				methods++
			}
		}
	}
	if methods == 0 || methods > maxHubMethods {
		t.Errorf("Hub has %d methods, limit %d. Write a package function, like triggerRoutes in triggers_http.go, or a method on a smaller type, like SlotManager.", methods, maxHubMethods)
	}
}

func TestAllRegisteredMCPToolsHaveExplicitPolicy(t *testing.T) {
	tools := protocol.RegisteredMCPTools()
	if len(tools) == 0 {
		t.Fatal("RegisteredMCPTools must not be empty")
	}
	policies := protocol.DefaultToolPolicies()
	for _, tool := range tools {
		pol, ok := policies[tool.Name]
		if !ok {
			t.Errorf("MCP tool %q missing explicit ToolPolicy", tool.Name)
			continue
		}
		if pol.Tier == "" || pol.DefaultAction == "" || pol.Description == "" {
			t.Errorf("MCP tool %q has incomplete ToolPolicy: %+v", tool.Name, pol)
		}
		if tool.Name == "alex_mission_delete" {
			t.Errorf("forbidden tool alex_mission_delete exists")
		}
	}
}
