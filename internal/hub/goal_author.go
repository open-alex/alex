package hub

import (
	"net/http"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// author signs what a request writes about a goal. Whose goal it is decides who
// may close it, so a request cannot say that itself.
func author(h *Hub, r *http.Request) string { return whoSends(h, r).Name }

var notYourGoal = say.Later("这个事项的目标只有本人能改，请在本人网页或本机终端里改")

var notYoursToResume = say.Later("这件事停着，只有本人能让它重新开始，请在网页的事项页上点「恢复并执行」")

// mayRevise lets others change only a goal they set themselves.
func mayRevise(h *Hub, r *http.Request, mid domain.MissionID) bool {
	return may(r.Context(), h, whoSends(h, r), thing{"goal", string(mid)}) == changes
}
