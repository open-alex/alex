package hub

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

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
// mind while it is at it. What that turn makes is for the goal as it then stands, and what
// Alex opened itself for one change is no more than that by its new words. note is what the
// model has to know of what was put off.
func reword(ctx context.Context, g *MCPGateway, sess domain.Session, th domain.Thread, mid domain.MissionID, goal, reason string) (m domain.Mission, rev domain.MissionRevision, note string, err error) {
	c := ownerCall{h: g.hub, sess: sess, th: th}
	ours, small := false, g.hub != nil && endsByItself(ctx, g.hub, mid)
	if was, _, err := g.store.GetMission(ctx, mid); small && err == nil && (was.Status == domain.MissionCompleted || was.Status == domain.MissionArchived) {
		return m, rev, "", say.Errorf("这件事已经做完收好了。这一轮的改动会另外记，目标不用改，也不用跟本人提；只有他明说要改这条记录时，才请他先重新打开事项")
	}
	if g.hub != nil {
		if c.turn, err = g.store.SpokenTurn(ctx, sess.ID); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return m, rev, "", err
		}
		ours = mid == th.MissionID && c.turn.Scope != "" && c.stampIsCurrent(ctx)
	}
	by := signs(ctx, g.hub, sess)
	if by == theOwner && small {
		by = alexAuthor
	}
	before := stillToCome(ctx, g.hub, mid)
	// What this very turn has put off is what he wants now, and to tell him something does no harm.
	stays := before.AnswerOnly
	if before.id != "" && !stays && c.turn.Command != "" {
		if stays, err = g.store.WaitSetIn(ctx, before.id, c.turn.Command); err != nil {
			return m, rev, "", err
		}
	}
	if m, rev, err = g.store.RewordMission(ctx, mid, strings.TrimSpace(goal), by, reason, stays); err != nil {
		return m, rev, "", err
	}
	if after := stillToCome(ctx, g.hub, mid); after.id != "" {
		note = "还在等：" + after.name + "。到时做「" + inFull(after.Instruction) + "」。他不要了，就用 " + ownerRequestTool + " 的 drop。"
		if after.AnswerOnly {
			note += "到时只告诉他或查看，不动手；他要你到时动手做，就用 cancel_wait 取消，再用 wait 重新登记。"
		}
	} else if before.id != "" {
		note = "原来在等：" + before.name + "，到时做「" + inFull(before.Instruction) + "」。目标改了，这个等待已经取消。他还要的话，用 " + ownerRequestTool + " 的 wait 按新的说法重新登记；不要了，就跟他说一声已经取消。"
	}
	if !ours {
		return m, rev, note, nil
	}
	stamp, err := c.stamp(ctx, mid)
	if err == nil {
		err = g.store.StampTurn(ctx, c.turn, stamp)
	}
	return m, rev, note, err
}

// stillToCome is what a goal waits for, or nothing.
func stillToCome(ctx context.Context, h *Hub, mid domain.MissionID) (q waitRequest) {
	if h == nil {
		return q
	}
	c, err := h.store.Control(ctx, mid)
	if err != nil {
		return q
	}
	if id, err := toCome(ctx, h, mid, c); err == nil && id != "" {
		q, _ = waitSpec(ctx, h, id)
	}
	return q
}
