package hub

import (
	"context"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// reportAfter is how long something takes before it is work he handed over, and not a
// question that he waits for.
const reportAfter = 2 * time.Minute

// report says how a piece of work came out, for the card that tells him so: done,
// failed, owner if it waits for him to pick a way to go on, or asked once he has.
// A quick answer that changed no file is not one, and neither is what he stopped.
func (r *timelineRow) report() string {
	if r.Kind != "failed" && (r.Kind != "answer" || r.Half) || len(r.Files) == 0 && r.Took < reportAfter.Milliseconds() {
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
			if all, n := strings.TrimSpace(m.Content), r.step.turn.Last; n < len(all) {
				last, r.More = strings.ToValidUTF8(all[len(all)-n:], ""), true
			}
		}
		if short := conclusion(last); r.More || lettersOf(short) != lettersOf(last) {
			r.Text, r.More = short, true
		}
	}
	return nil
}

// lettersOf is a text without what only sets it off.
func lettersOf(s string) string {
	return strings.Join(strings.Fields(strings.NewReplacer("*", "", "`", "", "_", "", "#", "").Replace(s)), "")
}
