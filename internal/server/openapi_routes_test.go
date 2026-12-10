package server_test

import (
	"bufio"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestOpenAPIRoutesMatchRegisteredHandlers enforces a strict 1:1 contract between /healthz and
// /api/v1/* routes registered on http.ServeMux in internal/server/ and api/openapi.yaml so new
// HTTP endpoints cannot silently drift out of the generated Go and TypeScript contracts.
func TestOpenAPIRoutesMatchRegisteredHandlers(t *testing.T) {
	t.Parallel()
	serverRoutes := collectRegisteredAPIRoutes(t, ".")
	specRoutes := collectOpenAPIRoutes(t, filepath.Join("..", "..", "api", "openapi.yaml"))

	var missingInSpec []string
	for route := range serverRoutes {
		if !specRoutes[route] {
			missingInSpec = append(missingInSpec, route)
		}
	}
	var missingInServer []string
	for route := range specRoutes {
		if !serverRoutes[route] {
			missingInServer = append(missingInServer, route)
		}
	}
	slices.Sort(missingInSpec)
	slices.Sort(missingInServer)

	if len(missingInSpec) > 0 {
		t.Errorf("routes registered in internal/server but missing from api/openapi.yaml (declare them in api/openapi.yaml and run `make gen`):\n  %s", strings.Join(missingInSpec, "\n  "))
	}
	if len(missingInServer) > 0 {
		t.Errorf("routes declared in api/openapi.yaml but not registered in internal/server (wire the handler or remove the stale path and run `make gen`):\n  %s", strings.Join(missingInServer, "\n  "))
	}
}

func collectRegisteredAPIRoutes(t *testing.T, dir string) map[string]bool {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	fset := token.NewFileSet()
	routes := make(map[string]bool)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", name, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) < 2 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "HandleFunc" && sel.Sel.Name != "Handle") {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			pattern, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			method, path, hasMethod := strings.Cut(strings.TrimSpace(pattern), " ")
			if !hasMethod {
				return true
			}
			path = strings.TrimSpace(path)
			if path == "/healthz" || strings.HasPrefix(path, "/api/v1/") {
				routes[strings.ToUpper(method)+" "+path] = true
			}
			return true
		})
	}
	return routes
}

func collectOpenAPIRoutes(t *testing.T, specPath string) map[string]bool {
	t.Helper()
	f, err := os.Open(specPath)
	if err != nil {
		t.Fatalf("Open(%s): %v", specPath, err)
	}
	defer func() { _ = f.Close() }()

	httpMethods := map[string]bool{
		"get": true, "post": true, "put": true, "patch": true, "delete": true, "head": true, "options": true,
	}
	routes := make(map[string]bool)
	inPaths := false
	currentPath := ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent == 0 {
			inPaths = trimmed == "paths:"
			currentPath = ""
			continue
		}
		if !inPaths {
			continue
		}
		if indent == 2 && strings.HasPrefix(trimmed, "/") && strings.HasSuffix(trimmed, ":") {
			currentPath = strings.TrimSuffix(trimmed, ":")
			continue
		}
		if indent == 4 && currentPath != "" && strings.HasSuffix(trimmed, ":") {
			method := strings.ToLower(strings.TrimSuffix(trimmed, ":"))
			if httpMethods[method] {
				routes[strings.ToUpper(method)+" "+currentPath] = true
			}
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan %s: %v", specPath, err)
	}
	return routes
}
