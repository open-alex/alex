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
