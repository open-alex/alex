package archtest

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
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
