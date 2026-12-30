package hub

import (
	"cmp"
	"context"
	"slices"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// onePerDevice are the copies of a repository in which work is done if nobody names
// another: on each device its own checkout before a worktree of it, then the one the
// owner talks in most.
func onePerDevice(all []repoLocation) []repoLocation {
	var out []repoLocation
	for _, c := range all {
		if c.DiscoveryOnly {
			continue
		}
		i := slices.IndexFunc(out, func(o repoLocation) bool { return o.Node == c.Node })
		if i < 0 {
			out = append(out, c)
		} else if betterCopy(c, out[i]) < 0 {
			out[i] = c
		}
	}
	return out
}

func betterCopy(a, b repoLocation) int {
	worktree := func(c repoLocation) int {
		if c.Path != c.Main {
			return 1
		}
		return 0
	}
	return cmp.Or(worktree(a)-worktree(b), b.Sessions-a.Sessions, len(a.Path)-len(b.Path), cmp.Compare(a.Path, b.Path))
}

// dirsOf are the directories that belong to projects: those they list, and the other
// copies of the repositories in them, such as a worktree a conversation made for itself.
func dirsOf(ctx context.Context, h *Hub, projects []store.Project) []store.HostedProject {
	type place struct {
		node domain.NodeID
		path string
	}
	var out []store.HostedProject
	add := func(p store.Project, at place) {
		out = append(out, store.HostedProject{ID: p.ID, Name: p.Name, ProjectPolicy: store.ProjectPolicy{NodeID: at.node, Repository: at.path}})
	}
	listed := map[place]bool{}
	in := map[string][]store.Project{} // by repository
	for _, p := range projects {
		for _, f := range p.Folders {
			at := place{f.NodeID, f.Path}
			listed[at] = true
			add(p, at)
			if own := in[f.RepositoryID]; f.RepositoryID != "" && (len(own) == 0 || own[len(own)-1].ID != p.ID) {
				in[f.RepositoryID] = append(own, p)
			}
		}
	}
	if len(in) == 0 {
		return out
	}
	known, err := h.repoState(ctx)
	if err != nil {
		return out
	}
	for _, g := range known.groups() {
		for _, p := range in[g.ID] {
			for _, c := range g.Locations {
				if at := (place{c.Node, c.Path}); !c.DiscoveryOnly && !listed[at] {
					add(p, at)
				}
			}
		}
	}
	return out
}
