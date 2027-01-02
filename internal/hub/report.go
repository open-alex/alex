package hub

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// reportAfter is how long something takes before it is work he handed over, and not a
// question that he waits for.
const reportAfter = 2 * time.Minute

const doneSinceKey = "owner_done_notices_since"

// report says how a piece of work came out, for the card that tells him so: done,
// failed, owner if it waits for him to pick a way to go on, or asked once he has.
// A quick answer that changed no file is not one, and neither is what he stopped.
func (r *timelineRow) report() string {
	if r.Kind != "failed" && (r.Kind != "answer" || r.Half) || !r.DeskWork && len(r.Files) == 0 && r.Took < reportAfter.Milliseconds() {
		return ""
	}
	switch {
	case r.Choice != nil && r.Choice.State == store.ChoiceOpen:
		return "owner"
	case r.Kind == "failed":
		return "failed"
	case r.Choice != nil:
		return "asked"
	}
	return "done"
}

// reports turns the end of such work into its conclusion. All of it is a click away.
// An executor that waited for something in the background has answered before that as
// well, and only its last answer says how it went.
func (b *timeline) reports(ctx context.Context, rows []*timelineRow) error {
	var ids []domain.MessageID
	for _, r := range rows {
		if r.Report = r.report(); r.Report != "" && r.Kind == "answer" && r.step.turn != nil && r.step.turn.Last > 0 {
			ids = append(ids, r.line.ID)
		}
	}
	whole := map[domain.MessageID]domain.Message{}
	if len(ids) > 0 {
		var err error
		if whole, err = b.h.store.Words(ctx, ids, 0); err != nil {
			return err
		}
	}
	for _, r := range rows {
		if r.Report == "" || r.Kind != "answer" {
			continue
		}
		last := r.Text
		if m, ok := whole[r.line.ID]; ok && !m.Truncated {
			if all := strings.TrimSpace(m.Content); lastAnswer(r, all, false) != all {
				last, r.More = lastAnswer(r, all, false), true
			}
		}
		if short := conclusion(last); r.More || lettersOf(short) != lettersOf(last) {
			r.Text, r.More = short, true
		}
	}
	return nil
}

// lastAnswer is the last of the answers that a turn gave one after the other.
func lastAnswer(r *timelineRow, all string, cut bool) string {
	if whole := strings.TrimSpace(all); !cut && r.step != nil && r.step.turn != nil && r.step.turn.Last > 0 && r.step.turn.Last < len(whole) {
		return strings.ToValidUTF8(whole[len(whole)-r.step.turn.Last:], "")
	}
	return all
}

// finishedTurns lists long work that got done and that no page has shown him since. What
// did not get done is told anyway, see stoppedTurns, and so is a question. He asked to
// hear of it himself where it has a request of his, see markReply.
func finishedTurns(ctx context.Context, h *Hub, since time.Time) (out []notice, err error) {
	// A Hub that comes to tell this does not bring up what got done before.
	saved, err := h.store.GetSystemState(ctx, doneSinceKey)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, h.store.SetSystemState(ctx, doneSinceKey, h.now().UTC().Format(time.RFC3339Nano))
	} else if err != nil {
		return nil, err
	}
	if first, err := time.Parse(time.RFC3339Nano, saved); err == nil && first.After(since) {
		since = first
	}
	turns, err := lastTurns(ctx, h, `t.id IN (SELECT substr(key,14) FROM system_state WHERE key>='unread-reply:' AND key<'unread-reply;') AND t.status='completed'
 AND i.source='chat' AND i.delivery='done' AND rtrim(i.updated_at, 'Z')>=?`, sqlTime(since))
	if err != nil || len(turns) == 0 {
		return nil, err
	}
	var ids []domain.ThreadID
	for _, c := range turns {
		ids = append(ids, c.thread)
	}
	unseen, err := h.store.UnreadReplies(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, turn := range turns {
		reply := unseen[turn.thread]
		if reply == "" || turn.ended.Sub(turn.began) < store.LongTurn || h.now().Sub(turn.ended) < noticeDelay {
			continue
		}
		c := notice{id: string(reply), label: say.T("做完了"), thread: turn.thread, title: turn.name(), node: turn.node}
		row, err := h.store.OutboxByKey(ctx, noticePrefix+c.id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if c.recorded = err == nil; c.recorded && row.Status != "pending" {
			continue
		}
		if _, err = openChoice(ctx, h, turn.thread); err == nil {
			continue // which has a card of its own
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if more, _, err := moreToCome(ctx, h, store.Awaited{Thread: turn.thread, Mission: turn.mission, Ended: turn.ended}); err != nil {
			return nil, err
		} else if more {
			continue // its change is still being checked
		}
		said, err := reportOf(ctx, h, turn.thread, reply)
		if err != nil {
			return nil, err
		}
		if said == nil {
			continue
		}
		c.why = said.Text
		c.text = feishu.EscapeInlineMD(said.Text) + "\n" + say.T("用时 %s", spent(turn.ended.Sub(turn.began)))
		if n := len(said.Files); n > 0 {
			c.text += " · " + say.T("改了 %d 个文件", n)
		}
		out = append(out, c)
	}
	return out, nil
}

// reportOf is the row that tells him of an answer on the page.
func reportOf(ctx context.Context, h *Hub, in domain.ThreadID, reply domain.MessageID) (*timelineRow, error) {
	b, err := newTimeline(ctx, h)
	if err == nil {
		err = b.learn(ctx, []store.Spot{{ID: reply, ThreadID: in}})
	}
	if err != nil {
		return nil, err
	}
	row := b.row(in, string(reply))
	if row == nil {
		return nil, nil
	}
	return row, b.fill(ctx, []*timelineRow{row})
}

// lettersOf is a text without what only sets it off.
func lettersOf(s string) string {
	return strings.Join(strings.Fields(strings.NewReplacer("*", "", "`", "", "_", "", "#", "").Replace(s)), "")
}
