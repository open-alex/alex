package hub

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	taskPrefix  = "job-" // before the message that began the run, in the ID of the card with its answer
	missedShown = 7 * 24 * time.Hour
)

// taskAnswers lists what scheduled tasks found, for those whose answer the owner
// reads in Feishu. Of a task that ran again while nothing got through, only the
// last answer is news.
func taskAnswers(ctx context.Context, h *Hub, since time.Time) (out []notice, err error) {
	list, err := h.store.ListSchedules(ctx)
	if err != nil {
		return nil, err
	}
	for _, tr := range list {
		if tr.Report != "feishu" {
			continue
		}
		runs, err := h.store.TriggerRuns(ctx, tr.ID)
		if err != nil {
			return nil, err
		}
		for _, r := range runs {
			if r.Status != "done" {
				continue
			}
			c := notice{id: taskPrefix + string(r.Message), label: say.T("做完了"), title: tr.Name, thread: r.Thread}
			row, err := h.store.OutboxByKey(ctx, noticePrefix+c.id)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			c.recorded = err == nil
			if r.Row <= tr.State.Told || r.At.Before(since) || c.recorded && row.Status != "pending" {
				break
			}
			if c.answer, err = whatItSaid(ctx, h, r.Reply); err != nil {
				return nil, err
			}
			if tr.QuietResult(c.answer) {
				break
			}
			c.state.Finding = outputOf(ctx, h, tr, r)
			out = append(out, c)
			break
		}
	}
	return out, nil
}

func whatItSaid(ctx context.Context, h *Hub, reply domain.MessageID) (text string, err error) {
	err = h.store.Reader().QueryRowContext(ctx, `SELECT content FROM messages WHERE id=? AND recalled=0`, reply).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if text = strings.TrimSpace(text); text == "" {
		text = say.T(store.NoScheduledAnswer)
	}
	return text, err
}

// sendFinding sends it like any other answer.
func sendFinding(ctx context.Context, h *Hub, client *feishu.OpenLarkClient, target feishu.ReplyTarget, c notice) (string, error) {
	in := feishu.ReplyCardInput{Title: c.title, Markdown: c.answer, State: feishu.TurnStateCompleted, ThreadID: string(c.thread), ChatType: target.ChatType}
	if target.WebBaseURL != "" {
		in.WebURL = strings.TrimRight(target.WebBaseURL, "/") + c.path()
	}
	var got brought
	if source := c.state.Finding; source != nil && target.ChatType == "p2p" && !target.Restricted && source.allowed(ctx, h) {
		got = bring(ctx, h, client, c.row.ID, c.thread, c.answer)
		in.Whole, in.Markdown = got.whole, in.Markdown+got.note
	}
	cards := feishu.BuildReplyCards(in, feishu.CardLinkOptions{WebBaseURL: target.WebBaseURL, Brand: client.Brand(), LinkOpenMode: target.LinkOpenMode, Pictures: got.pictures})
	sent, err := client.SendReplyCards(ctx, target, cards, noticePrefix+c.id)
	if err == nil {
		err = got.queueFiles(context.WithoutCancel(ctx), h)
	}
	return sent, err
}

// missedRuns lists tasks that did not run when they should have. No conversation
// says so. Several times in a row are one case, however long it lasts.
func missedRuns(ctx context.Context, h *Hub, since time.Time) (out []notice, err error) {
	list, err := h.store.ListSchedules(ctx)
	if err != nil {
		return nil, err
	}
	for _, tr := range list {
		f := tr.State.Fault
		if f == nil || f.At.Before(since) || h.now().Sub(f.At) < noticeDelay || hasSeen(ctx, h, missID(tr)) {
			continue
		}
		c := notice{id: missID(tr), label: say.T("没跑成"), title: say.T("定时任务「%s」", tr.Name), why: tr.LastError}
		if c.thread, c.next, err = whatNow(ctx, h, tr); err != nil {
			return nil, err
		}
		if f.Kind == "stopped" || f.Kind == "closed" {
			c.label = say.T("已停用")
		}
		out = append(out, c)
	}
	return out, nil
}

func missID(tr domain.Trigger) string {
	return fmt.Sprintf("trigger:%s:%s:%d", tr.ID, tr.State.Fault.Kind, tr.State.Fault.First.Unix())
}

// whatNow leaves a blank in next for how to open the page, or the conversation if
// there is one that holds the task up.
func whatNow(ctx context.Context, h *Hub, tr domain.Trigger) (hung domain.ThreadID, next string, err error) {
	kind := tr.State.Fault.Kind
	if kind == "missed" {
		past, err := h.store.TriggerPast(ctx, tr.ID)
		if err != nil {
			return "", "", err
		}
		if waits, err := waitsToBegin(ctx, h, tr, past); err != nil || waits != nil {
			return "", say.T("能开始了会自动跑。不想等，就%s停用它"), err
		}
		if _, hung, err = inTheWay(ctx, h, tr, past.Runs); err != nil || hung != "" {
			return hung, say.T("%s看看它停在哪，不要了就停掉"), err
		}
	}
	switch {
	case kind == "closed":
		return "", say.T("还要它跑，就先重新打开这件事项，再%s启用它"), nil
	case kind == "stopped":
		return "", say.T("%s看看原因，改好后再启用"), nil
	case tr.Kind == "once" && !goesByClock(tr):
		return "", say.T("还要做的话，%s重新定个时间"), nil
	case kind == "refused":
		return "", say.T("%s改好它，不然下次还是跑不成"), nil
	case !goesByClock(tr): // he had only begun it by hand
		return "", say.T("还要做的话，%s点「现在跑一次」"), nil
	}
	return "", say.T("下一次照常。想现在就做，%s点「现在跑一次」"), nil
}

// missedItems are the same tasks for the page that lists what waits for the
// owner. One that was turned off after its runs failed is there with its last run.
func missedItems(ctx context.Context, h *Hub) (out []ProgressItem, err error) {
	list, err := h.store.ListSchedules(ctx)
	for _, tr := range list {
		f := tr.State.Fault
		if f == nil || f.Ran || h.now().Sub(f.At) >= missedShown {
			continue
		}
		thread, next, err := whatNow(ctx, h, tr)
		if err != nil {
			return nil, err
		}
		where := say.T("在「自动化」页")
		if thread != "" {
			where = say.T("打开对话")
		}
		out = append(out, ProgressItem{Trigger: tr.ID, Name: tr.Name, Path: notice{thread: thread}.path(), Thread: thread, Message: missID(tr),
			Title: say.T("定时任务「%s」", tr.Name), Phase: "failed", Since: f.At, Unassigned: true, Detail: say.T("%s。%s。", tr.LastError, strings.ReplaceAll(next, "%s", where))})
	}
	return out, err
}
