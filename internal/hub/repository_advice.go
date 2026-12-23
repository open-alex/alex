package hub

import (
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

type repoCard struct {
	MetadataOnly                     bool
	ID, Name, Remote, Summary        string
	Packages, Tools, Nodes, Projects []string
	Related                          []repoEdge
}
type repoEdge struct {
	ID, File, Package string
	UsedBy            bool
}
type repoSuggestion struct {
	ID, Alias string
	Reasons   []string
	Primary   bool
}

var words = regexp.MustCompile(`[\p{L}\p{N}]+`)

func uniqueAppend(values []string, v string) []string {
	if v != "" && !slices.Contains(values, v) {
		return append(values, v)
	}
	return values
}

// An inventory-only repository has no checkout, file evidence or execution grant. Omit absolute
// paths, free-form source text, private session bodies or command strings.
func repositoryCards(state repositoryState, projects []store.Project) []repoCard {
	cards := []repoCard{}
	groups := state.groups()
	owners := map[string][]string{}
	byID := map[string]int{}
	for _, g := range groups {
		c := repoCard{ID: g.ID, Name: g.Name, Remote: g.Remote}
		for _, l := range g.Locations {
			if l.DiscoveryOnly {
				continue
			}
			c.Nodes = uniqueAppend(c.Nodes, string(l.Node))
			for _, v := range l.Tools {
				c.Tools = uniqueAppend(c.Tools, v)
			}
			for _, m := range l.Manifests {
				c.Packages = uniqueAppend(c.Packages, m.Package)
				owners[m.Package] = uniqueAppend(owners[m.Package], g.ID)
			}
			for _, p := range projects {
				if slices.ContainsFunc(p.Folders, func(f store.ProjectFolder) bool {
					return f.RepositoryID == g.ID || f.RepositoryID == "" && f.NodeID == l.Node && f.Path == l.Path
				}) {
					c.Projects = uniqueAppend(c.Projects, p.ID)
				}
			}
		}
		if len(c.Nodes) == 0 {
			c.MetadataOnly = true
		}
		for _, p := range projects {
			if slices.ContainsFunc(p.Repositories, func(r store.RepositoryLink) bool { return r.ID == g.ID }) {
				c.Projects = uniqueAppend(c.Projects, p.ID)
			}
		}
		c.Summary = strings.Join(c.Tools, " / ")
		if len(c.Packages) > 0 {
			c.Summary = strings.TrimSpace(c.Summary + " · " + strings.Join(c.Packages, say.T("、")))
		}
		if c.Summary == "" {
			c.Summary = say.T("未识别技术栈")
			if c.MetadataOnly {
				c.Summary = say.T("仅发现元数据，不可执行")
			}
		}
		byID[g.ID] = len(cards)
		cards = append(cards, c)
	}
	for _, g := range groups {
		i, ok := byID[g.ID]
		if !ok {
			continue
		}
		for _, l := range g.Locations {
			if l.DiscoveryOnly {
				continue
			}
			for _, m := range l.Manifests {
				for _, dep := range m.Requires {
					ids := owners[dep]
					if len(ids) != 1 || ids[0] == g.ID {
						continue
					}
					j := byID[ids[0]]
					edge := repoEdge{ids[0], m.File, dep, false}
					if slices.Contains(cards[i].Related, edge) {
						continue
					}
					cards[i].Related = append(cards[i].Related, edge)
					cards[j].Related = append(cards[j].Related, repoEdge{g.ID, m.File, dep, true})
				}
			}
		}
	}
	return cards
}
func suggestRepositories(cards []repoCard, project, name, description string, chosen []string) []repoSuggestion {
	seed := map[string]string{}
	why := map[string][]string{}
	tokens := words.FindAllString(strings.ToLower(name+" "+description), -1)
	for _, c := range cards {
		match := ""
		if slices.Contains(chosen, c.ID) {
			match = say.T("已选择")
		} else if project != "" && slices.Contains(c.Projects, project) {
			match = say.T("已关联到当前项目")
		} else {
			for _, word := range words.FindAllString(strings.ToLower(c.Name), -1) {
				if len([]rune(word)) < 3 || slices.Contains([]string{"app", "api", "www", "web", "git", "test", "server", "client", "service", "frontend", "backend", "common", "docs", "core", "main", "sdk"}, word) {
					continue
				}
				if slices.Contains(tokens, word) {
					match = say.T("名称与项目线索匹配 · %s", word)
					break
				}
			}
			for _, v := range []string{c.Remote, c.Name} {
				if len(v) > 2 && strings.EqualFold(strings.TrimSpace(name), v) {
					match = say.T("项目名称完全匹配")
				}
			}
		}
		if match != "" {
			seed[c.ID] = c.Name
			why[c.ID] = []string{match}
		}
	}
	for _, c := range cards {
		for _, r := range c.Related {
			if other := seed[r.ID]; other != "" {
				reason := say.T("%s 声明依赖 %s（%s）", r.File, r.Package, other)
				if r.UsedBy {
					reason = say.T("%s 的 %s 引用了 %s", other, r.File, r.Package)
				}
				why[c.ID] = uniqueAppend(why[c.ID], reason)
			}
		}
	}
	var out []repoSuggestion
	for _, c := range cards {
		if len(why[c.ID]) == 0 {
			continue
		}
		out = append(out, repoSuggestion{ID: c.ID, Alias: c.Name, Reasons: why[c.ID]})
	}
	sort.SliceStable(out, func(i, j int) bool { return len(out[i].Reasons) > len(out[j].Reasons) })
	if len(out) == 1 {
		out[0].Primary = true
	}
	return out
}

// Older projects contain checkout references only. Match their exact,
// authorized Git root to the current catalog without rewriting a project on read.
func resolveRegisteredRepositories(inv repositoryState, projects []store.Project) {
	byPath := map[[2]string]repoLocation{}
	for _, g := range inv.groups() {
		for _, l := range g.Locations {
			if !l.DiscoveryOnly {
				byPath[[2]string{string(l.Node), l.Path}] = l
			}
		}
	}
	for i, p := range projects {
		p.Folders = slices.Clone(p.Folders)
		changed := false
		for j, f := range p.Folders {
			if f.RepositoryID != "" || f.VCS != "git" || f.GitRoot != f.Path {
				continue
			}
			if l, ok := byPath[[2]string{string(f.NodeID), f.Path}]; ok {
				p.Folders[j].RepositoryID = repoIdentity(l.Node, l.RepositoryIdentity)
				p.Folders[j].Remote = l.Remote
				changed = true
			}
		}
		if changed && p.GroupRepositories() == nil {
			projects[i] = p
		}
	}
}
