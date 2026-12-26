package hub

import (
	"context"
	"database/sql"
	"errors"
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

// reword has the model of a running turn write down a goal anew, as when he changes his
// mind while it is at it. What that turn makes is for the goal as it then stands, what he
// has put off still comes, and what Alex opened itself for one change is no more than that
// by its new words.
func reword(ctx context.Context, g *MCPGateway, sess domain.Session, th domain.Thread, mid domain.MissionID, goal, reason string) (m domain.Mission, rev domain.MissionRevision, err error) {
	c := ownerCall{h: g.hub, sess: sess, th: th}
	ours, small := false, g.hub != nil && endsByItself(ctx, g.hub, mid)
	if was, _, err := g.store.GetMission(ctx, mid); small && err == nil && (was.Status == domain.MissionCompleted || was.Status == domain.MissionArchived) {
		return m, rev, say.Errorf("这件事已经做完收好了。这一轮的改动会另外记，目标不用改，也不用跟本人提；只有他明说要改这条记录时，才请他先重新打开事项")
	}
	if g.hub != nil {
		if c.turn, err = g.store.SpokenTurn(ctx, sess.ID); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return m, rev, err
		}
		ours = mid == th.MissionID && c.turn.Scope != "" && c.stampIsCurrent(ctx)
	}
	by := signs(ctx, g.hub, sess)
	if by == theOwner && small {
		by = alexAuthor
	}
	if m, rev, err = g.store.RewordMission(ctx, mid, goal, by, reason); err != nil || !ours {
		return m, rev, err
	}
	stamp, err := c.stamp(ctx, mid)
	if err == nil {
		err = g.store.StampTurn(ctx, c.turn, stamp)
	}
	return m, rev, err
}
