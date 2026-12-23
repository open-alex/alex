package hub

import (
	"net/http"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// author signs what a request writes about a goal. Whose goal it is decides who
// may close it, so a request cannot say that itself.
func author(h *Hub, r *http.Request) string {
	if h.ownerWorkspace(r) {
		return "owner"
	}
	if p, err := h.ResolveRequestPrincipal(r.Context(), r); err == nil && p.Role != RoleOwner {
		return "principal:" + p.ID // apart from the names Alex itself signs with
	}
	return "cli"
}

var notYourGoal = say.Later("这个事项的目标只有本人能改，请在本人网页或本机终端里改")

// mayRevise lets others change only a goal they set themselves.
func mayRevise(h *Hub, r *http.Request, mid domain.MissionID) bool {
	who := author(h, r)
	_, revs, err := h.store.GetMission(r.Context(), mid)
	return who == "owner" || err == nil && revs[len(revs)-1].AuthorID == who
}
