package hub

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// namedRepositories tells the executor where the repositories the owner names
// are on the device it runs on, so that it does not go through his home folder.
// Only a name from his own list counts, letter for letter. Whether he means the
// repository is for the model to tell.
func namedRepositories(ctx context.Context, h *Hub, node domain.NodeID, cwd, words string) string {
	s, err := h.repoState(ctx)
	if err != nil {
		return ""
	}
	k := slices.IndexFunc(s.Nodes, func(n repositoryNode) bool { return n.Node == node })
	if k < 0 {
		return ""
	}
	aliases := map[string][]string{}
	projects, _ := h.store.ListProjects(ctx)
	for _, p := range projects {
		for _, r := range p.Repositories {
			aliases[r.ID] = append(aliases[r.ID], r.Alias, r.Name)
		}
	}
	words = strings.ToLower(words)
	var found, here []string
	at := map[string][]protocol.RepositoryIdentity{}
	for _, c := range s.Nodes[k].Data.Copies {
		names := []string{filepath.Base(c.Path)}
		if c.Path == c.Main { // a linked worktree goes by its own folder only
			names = append(names, strings.TrimSuffix(filepath.Base(c.Remote), ".git"))
			names = append(names, aliases[repoIdentity(node, c)]...)
		}
		i := slices.IndexFunc(names, func(name string) bool { return namesIt(words, strings.ToLower(name)) })
		if i < 0 || strings.ContainsAny(c.Path, "<>\r\n") {
			continue
		}
		name := strings.ToLower(names[i])
		if rel, err := filepath.Rel(c.Path, cwd); err == nil && filepath.IsLocal(rel) {
			here = append(here, name) // it is standing in it
		}
		if at[name] == nil {
			found = append(found, name)
		}
		at[name] = append(at[name], c)
	}
	found = slices.DeleteFunc(found, func(name string) bool { return slices.Contains(here, name) })
	var lines []string
	for _, name := range found[:min(len(found), 5)] {
		copies := at[name]
		// Outside the folders he opened to Alex it would have to ask first.
		if open := slices.DeleteFunc(slices.Clone(copies), func(c protocol.RepositoryIdentity) bool { return c.DiscoveryOnly }); len(open) > 0 {
			copies = open
		}
		var paths []string
		for _, c := range copies[:min(len(copies), 5)] {
			paths = append(paths, c.Path)
		}
		lines = append(lines, "「"+name+"」在 "+strings.Join(paths, "、"))
	}
	if len(lines) == 0 {
		return ""
	}
	return "[仓库目录] 话里有和本人仓库清单里一样的名字，这台设备上" + strings.Join(lines, "；") + "。说的是它就直接去那里看，不是就不用管。"
}

// namesIt finds a name as a word of its own: "alex" is in "看看 alex 仓库" and in
// "看看alex仓库", but not in "alex-web" or "alex.db".
func namesIt(words, name string) bool {
	if utf8.RuneCountInString(name) < 2 {
		return false
	}
	part := func(c byte) bool {
		return c == '-' || c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z'
	}
	for from := 0; ; {
		i := strings.Index(words[from:], name)
		if i < 0 {
			return false
		}
		i += from
		before, after := words[:i], words[i+len(name):]
		joined := part(name[0]) && before != "" && (part(before[len(before)-1]) || before[len(before)-1] == '.') ||
			part(name[len(name)-1]) && after != "" && (part(after[0]) || after[0] == '.' && len(after) > 1 && part(after[1]))
		if !joined {
			return true
		}
		from = i + 1
	}
}
