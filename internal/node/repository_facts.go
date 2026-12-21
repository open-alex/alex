package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/pelletier/go-toml/v2"
)

// Only dependency identities are compared. Never forward scripts, URLs,
// dependency values, README instructions, or a copy of the source file.
var packageID = regexp.MustCompile(`^@?[a-zA-Z0-9][a-zA-Z0-9_./-]{0,149}$`)

func collectManifestFacts(root *os.Root, rel string, repo *protocol.RepositoryIdentity) {
	get := func(file string) string { return readRepoFile(root, filepath.Join(rel, file), 256<<10) }
	add := func(file, ecosystem, name string, deps []string) {
		if !packageID.MatchString(name) {
			return
		}
		fact := protocol.ManifestFact{File: file, Package: ecosystem + ":" + name}
		sort.Strings(deps)
		for _, d := range deps {
			if len(fact.Requires) >= 128 {
				break
			}
			if packageID.MatchString(d) && d != name {
				fact.Requires = append(fact.Requires, ecosystem+":"+d)
			}
		}
		repo.Manifests = append(repo.Manifests, fact)
	}
	if body := get("package.json"); body != "" {
		var pkg struct {
			Name                                            string
			Dependencies, DevDependencies, PeerDependencies map[string]json.RawMessage
		}
		if json.Unmarshal([]byte(body), &pkg) == nil {
			var deps []string
			for _, group := range []map[string]json.RawMessage{pkg.Dependencies, pkg.DevDependencies, pkg.PeerDependencies} {
				for k := range group {
					deps = append(deps, k)
				}
			}
			add("package.json", "npm", pkg.Name, deps)
		}
	}
	if body := get("go.mod"); body != "" {
		var name string
		var deps []string
		inBlock := false
		for _, line := range strings.Split(body, "\n") {
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			if fields[0] == ")" {
				inBlock = false
				continue
			}
			if len(fields) < 2 {
				continue
			}
			switch fields[0] {
			case "module":
				name = fields[1]
			case "require":
				if fields[1] == "(" {
					inBlock = true
				} else {
					deps = append(deps, fields[1])
				}
			default:
				if inBlock && strings.HasPrefix(fields[1], "v") {
					deps = append(deps, fields[0])
				}
			}
		}
		add("go.mod", "go", name, deps)
	}
	if body := get("Cargo.toml"); body != "" {
		var pkg struct {
			Package      struct{ Name string }
			Dependencies map[string]any
		}
		if toml.Unmarshal([]byte(body), &pkg) == nil {
			var deps []string
			for name := range pkg.Dependencies {
				deps = append(deps, name)
			}
			add("Cargo.toml", "cargo", pkg.Package.Name, deps)
		}
	}
	if body := get("pyproject.toml"); body != "" {
		var pkg struct {
			Project struct {
				Name         string
				Dependencies []string
			}
		}
		if toml.Unmarshal([]byte(body), &pkg) == nil {
			var deps []string
			for _, d := range pkg.Project.Dependencies {
				if i := strings.IndexAny(d, "[<>=!~ ;@"); i >= 0 {
					d = d[:i]
				}
				deps = append(deps, strings.ToLower(d))
			}
			add("pyproject.toml", "python", strings.ToLower(pkg.Project.Name), deps)
		}
	}
}
