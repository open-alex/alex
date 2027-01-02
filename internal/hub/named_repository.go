package hub

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// repoCalled is a repository from the owner's list and what it is called where
// somebody named it.
type repoCalled struct {
	repoGroup
	Called string // in lower case
}

// reposCalled looks repositories up by a name: that of a folder, of the remote,
// or the one the owner gave it in a project.
func reposCalled(ctx context.Context, h *Hub, s repositoryState, is func(name string) bool) (found []repoCalled) {
	aliases := map[string][]string{}
	projects, _ := h.store.ListProjects(ctx)
	for _, p := range projects {
		for _, r := range p.Repositories {
			aliases[r.ID] = append(aliases[r.ID], r.Alias, r.Name)
		}
	}
	for _, g := range s.groups() {
		var names []string
		var main []repoLocation
		linked := map[string][]repoLocation{} // a linked worktree goes by its own folder only
		for _, c := range g.Locations {
			switch own := filepath.Base(c.Path); {
			case strings.ContainsAny(c.Path, "<>\r\n"):
			case c.Path != c.Main:
				linked[own] = append(linked[own], c)
			default:
				names, main = append(names, own), append(main, c)
				if c.Remote != "" {
					names = append(names, strings.TrimSuffix(filepath.Base(c.Remote), ".git"))
				}
			}
		}
		names = append(append(names, aliases[g.ID]...), g.Remote, g.ID)
		if i := slices.IndexFunc(names, is); i >= 0 && len(main) > 0 {
			g.Locations = main
			found = append(found, repoCalled{g, strings.ToLower(names[i])})
		}
		for _, own := range slices.Sorted(maps.Keys(linked)) {
			if is(own) {
				g.Locations = linked[own]
				found = append(found, repoCalled{g, strings.ToLower(own)})
			}
		}
	}
	return found
}

// onPresentDevices is the owner's list without the devices he has removed since,
// and with the names the others go by now.
func onPresentDevices(ctx context.Context, h *Hub) (repositoryState, error) {
	s, err := h.repoState(ctx)
	if err != nil || len(s.Nodes) == 0 {
		return s, err
	}
	nodes, err := h.store.ListNodes(ctx)
	var rows []repositoryNode
	for _, row := range s.Nodes {
		if k := slices.IndexFunc(nodes, func(n domain.Node) bool { return n.ID == row.Node }); k >= 0 {
			row.Name = nodes[k].Name
			rows = append(rows, row)
		}
	}
	s.Nodes = rows
	return s, err
}

// reposIn are the repositories whose names are in a sentence, letter for letter.
// Whether the owner means them is for a model to tell.
func reposIn(ctx context.Context, h *Hub, words string) []repoCalled {
	s, err := onPresentDevices(ctx, h)
	if err != nil || len(s.Nodes) == 0 {
		return nil
	}
	words = strings.ToLower(words)
	return reposCalled(ctx, h, s, func(name string) bool { return namesIt(words, strings.ToLower(name)) })
}

// inUse leaves out the copies outside the folders the owner opened to Alex,
// unless there is nothing else: there it has to ask first.
func inUse(all []repoLocation) []repoLocation {
	if open := slices.DeleteFunc(slices.Clone(all), func(c repoLocation) bool { return c.DiscoveryOnly }); len(open) > 0 {
		return open
	}
	return all
}

// whoHasIt parts the copies into those on devices that are online and the rest.
func whoHasIt(h *Hub, repos []repoCalled) (online, away []repoLocation) {
	for _, r := range repos {
		for _, c := range r.Locations {
			if h.nodes.IsOnline(c.Node) {
				online = append(online, c)
			} else {
				away = append(away, c)
			}
		}
	}
	return inUse(online), inUse(away)
}

func deviceNames(at []repoLocation) string {
	var names []string
	for _, c := range at {
		names = uniqueAppend(names, c.Name)
	}
	return strings.Join(names, say.T("、"))
}

// namedRepositories tells the executor where the repositories are that the owner
// names, so that it neither goes through his home folder nor asks him to allow
// something on a device that does not have them.
func namedRepositories(ctx context.Context, h *Hub, node domain.NodeID, cwd, words string) string {
	var names []string
	called := map[string][]repoCalled{}
	for _, r := range reposIn(ctx, h, words) {
		names = uniqueAppend(names, r.Called)
		called[r.Called] = append(called[r.Called], r)
	}
	own, inOwn := spareWorkAt(ctx, h, node, cwd)
	spare := readyOn(ctx, h, node)
	var here, closed, ready, there, asleep []string
	for _, name := range names {
		var mine []repoLocation
		standing, other, fetch := false, called[name], ""
		for _, r := range called[name] {
			standing = standing || inOwn && r.ID == own.Repository
			if slices.ContainsFunc(spare, func(s spareRepo) bool { return s.ID == r.ID }) {
				fetch = r.ID
			}
			for _, c := range r.Locations {
				if c.Node != node {
					continue
				}
				rel, err := filepath.Rel(c.Path, cwd)
				standing = standing || err == nil && filepath.IsLocal(rel)
				mine = append(mine, c)
				other = slices.DeleteFunc(slices.Clone(other), func(o repoCalled) bool { return o.ID == r.ID })
			}
		}
		online, away := whoHasIt(h, called[name])
		mine = inUse(mine)
		switch {
		case standing || len(here)+len(closed)+len(ready)+len(there)+len(asleep) == 5:
		case len(mine) > 0 && (!mine[0].DiscoveryOnly || len(online) == 0 || online[0].DiscoveryOnly):
			var paths []string
			for _, c := range mine[:min(len(mine), 5)] {
				paths = append(paths, c.Path)
			}
			line := "「" + name + "」在 " + strings.Join(paths, "、")
			if online, _ := whoHasIt(h, other); len(online) > 0 {
				line += "（" + deviceNames(online) + " 上还有一个同名的，不一定是同一个，说的是那个就用 " + goToRepositoryTool + " 换过去）"
			}
			if mine[0].DiscoveryOnly {
				closed = append(closed, line)
			} else {
				here = append(here, line)
			}
		case fetch != "" && len(called[name]) == 1:
			ready = append(ready, "「"+name+"」（id "+fetch+"）")
		case len(online) > 0:
			there = append(there, "「"+name+"」不在这台设备能用的目录里，在线的 "+deviceNames(online)+" 上有")
		default:
			asleep = append(asleep, "「"+name+"」只在 "+deviceNames(away)+" 上，现在不在线")
		}
	}
	if len(here)+len(closed)+len(ready)+len(there)+len(asleep) == 0 {
		return own.note(ctx, h)
	}
	text := "[仓库目录] 话里有和本人仓库清单里一样的名字，说的不是它就不用管。"
	if len(here) > 0 {
		text += "这台设备上" + strings.Join(here, "；") + "。说的是它就直接去那里看。"
	}
	if len(closed) > 0 {
		text += "这台设备上" + strings.Join(closed, "；") + "，不过只是发现了它，本人没有授权在那里执行。说的是它就先问他同不同意，同意了再进去。"
	}
	if len(ready) > 0 {
		text += strings.Join(ready, "、") + "的代码在这台设备上也备好了。说的是它就用 " + goToRepositoryTool + " 取一份，name 写它的 id，不写 device，就在这里做，不用换设备。"
	}
	if len(there) > 0 {
		text += strings.Join(there, "；") + "。说的是它就用 " + goToRepositoryTool + " 换过去接着做，不要让本人去授权，也不要让他自己换设备。"
	}
	if len(asleep) > 0 {
		text += strings.Join(asleep, "；") + "。说的是它就告诉本人要等哪台设备连上，不要让他去授权。"
	}
	return strings.TrimSpace(own.note(ctx, h) + "\n" + text)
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
