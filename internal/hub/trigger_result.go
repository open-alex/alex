package hub

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

const (
	taskPrefix  = "job-" // before the message that began the run, in the ID of the card with its answer
	missedShown = 7 * 24 * time.Hour
)

// taskAnswers lists what scheduled tasks found, for those whose answer the owner
// reads in Feishu. Of a task that ran again while nothing got through, only the
// last answer is news.
func taskAnswers(ctx context.Context, h *Hub, since time.Time) (out []notice, err error) {
	list, err := h.store.ListTriggers(ctx)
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
		text = say.T("跑完了，没有文字答复。")
	}
	return text, err
}

// sendFinding sends it like any other answer.
func sendFinding(ctx context.Context, client *OpenLarkFeishuClient, target FeishuReplyTarget, c notice) (string, error) {
	in := FeishuReplyCardInput{Title: c.title, Markdown: c.answer, State: FeishuTurnStateCompleted, ThreadID: string(c.thread), ChatType: target.ChatType}
	if target.WebBaseURL != "" {
		in.WebURL = strings.TrimRight(target.WebBaseURL, "/") + c.path()
	}
	cards := BuildFeishuReplyCards(in, FeishuCardLinkOptions{WebBaseURL: target.WebBaseURL, Brand: client.Brand(), LinkOpenMode: target.LinkOpenMode})
	return client.SendReplyCards(ctx, target, cards, noticePrefix+c.id)
}

// missedRuns lists tasks that did not run when they should have. No conversation
// says so. Several times in a row are one case, however long it lasts.
func missedRuns(ctx context.Context, h *Hub, since time.Time) (out []notice, err error) {
	list, err := h.store.ListTriggers(ctx)
	if err != nil {
		return nil, err
	}
	for _, tr := range list {
		f := tr.State.Fault
		if f == nil || f.At.Before(since) || h.now().Sub(f.At) < noticeDelay {
			continue
		}
		c := notice{id: fmt.Sprintf("trigger:%s:%s:%d", tr.ID, f.Kind, f.First.Unix()), label: say.T("没跑成"), title: say.T("定时任务「%s」", tr.Name), why: tr.LastError, next: whatNow(tr)}
		if f.Kind == "stopped" {
			c.label = say.T("已停用")
		}
		out = append(out, c)
	}
	return out, nil
}

// whatNow leaves a blank for how to open the page.
func whatNow(tr domain.Trigger) string {
	switch {
	case tr.State.Fault.Kind == "stopped":
		return say.T("%s看看原因，改好后再启用")
	case tr.Kind == "once":
		return say.T("还要做的话，%s重新定个时间")
	case tr.State.Fault.Kind == "refused":
		return say.T("%s改好它，不然下次还是跑不成")
	}
	return say.T("下一次照常。想现在就做，%s点「立即运行」")
}

// missedItems are the same tasks for the page that lists what waits for the
// owner. One that was turned off after its runs failed is there with its last run.
func missedItems(ctx context.Context, h *Hub) (out []ProgressItem, err error) {
	list, err := h.store.ListTriggers(ctx)
	for _, tr := range list {
		if f := tr.State.Fault; f != nil && f.Kind != "stopped" && h.now().Sub(f.At) < missedShown {
			out = append(out, ProgressItem{Trigger: tr.ID, Title: say.T("定时任务「%s」", tr.Name), Phase: "failed", Since: f.At, Unassigned: true,
				Detail: say.T("%s。%s。", tr.LastError, strings.ReplaceAll(whatNow(tr), "%s", say.T("在「自动化」页")))})
		}
	}
	return out, err
}
