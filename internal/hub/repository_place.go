package hub

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// namedRepository is the repository some work is in, and the devices that have
// it. Any of those that are online will do.
type namedRepository struct {
	Name  string          `json:"name"`
	Nodes []domain.NodeID `json:"nodes"`
}

func (r *namedRepository) among(ctx context.Context, h *Hub) (spots, error) {
	online := slices.DeleteFunc(slices.Clone(r.Nodes), func(id domain.NodeID) bool { return !h.nodes.IsOnline(id) })
	if len(online) > 0 {
		return anyOf(online), nil
	}
	var names []string
	for _, id := range r.Nodes {
		names = append(names, nameOfDevice(ctx, h, id))
	}
	return nil, unfit{why: say.T("「%s」这个仓库在 %s 上，它现在不在线。等它连上后再发一次", r.Name, strings.Join(names, say.T("、")))}
}

// mayBeOn tells whether work can go to a device as far as the repository goes.
func (r *namedRepository) mayBeOn(h *Hub, id domain.NodeID) bool {
	return r == nil || slices.Contains(r.Nodes, id) && h.nodes.IsOnline(id)
}

// repositoryChoice are the repositories a sentence may be about.
type repositoryChoice struct {
	asked []decide.Question
	by    map[string]namedRepository
}

// repositoriesToName are those whose names are in a sentence, except the ones a
// project stands for that is asked about anyway. For a conversation it is of no
// interest what the device has that it is on.
func repositoriesToName(ctx context.Context, h *Hub, words string, here domain.NodeID, projects []string) repositoryChoice {
	c := repositoryChoice{by: map[string]namedRepository{}}
	covered := map[string]bool{}
	all, _ := h.store.ListProjects(ctx)
	for _, p := range all {
		for _, r := range p.Repositories {
			covered[r.ID] = covered[r.ID] || slices.Contains(projects, p.ID)
		}
	}
	var among []decide.Spot
	for i, r := range reposIn(ctx, h, words) {
		online, away := whoHasIt(h, []repoCalled{r})
		at := online
		if len(at) == 0 && here == "" {
			at = away
		}
		if covered[r.ID] || len(at) == 0 || slices.ContainsFunc(at, func(c repoLocation) bool { return c.Node == here }) || len(among) == 8 {
			continue
		}
		s := decide.Spot{ID: fmt.Sprintf("R%d", i+1), Name: r.Called, Has: []string{"device=" + deviceNames(at)}}
		if r.Remote != "" {
			s.Has = append(s.Has, "remote="+r.Remote)
		}
		if name := strings.ToLower(r.Name); name != r.Called {
			s.Known = []string{r.Name}
		}
		named := namedRepository{Name: r.Called}
		for _, c := range append(slices.Clone(online), away...) {
			if !slices.Contains(named.Nodes, c.Node) && c.DiscoveryOnly == at[0].DiscoveryOnly {
				named.Nodes = append(named.Nodes, c.Node)
			}
		}
		among, c.by[s.ID] = append(among, s), named
	}
	c.asked = decide.Within(among, words)
	return c
}

// meant is what an answer comes to. If several of one name fit, a device with
// any of them is better than one with none.
func (c repositoryChoice) meant(ids []string) *namedRepository {
	if len(ids) == 0 {
		return nil
	}
	var out namedRepository
	for _, id := range ids {
		r := c.by[id]
		out.Name = r.Name
		for _, n := range r.Nodes {
			if !slices.Contains(out.Nodes, n) {
				out.Nodes = append(out.Nodes, n)
			}
		}
	}
	return &out
}
