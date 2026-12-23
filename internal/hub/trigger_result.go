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
		if f == nil || tr.State.Guest || f.At.Before(since) || h.now().Sub(f.At) < noticeDelay {
			continue
		}
		c := notice{id: missID(tr), label: say.T("没跑成"), title: say.T("定时任务「%s」", tr.Name), why: tr.LastError}
		if c.thread, c.next, err = whatNow(ctx, h, tr); err != nil {
			return nil, err
		}
		if f.Kind == "stopped" {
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
		runs, err := h.store.TriggerRuns(ctx, tr.ID)
		if err != nil {
			return "", "", err
		}
		if len(runs) > 0 && runs[0].Live {
			return runs[0].Thread, say.T("%s看看它停在哪，不要了就停掉"), nil
		}
	}
	switch {
	case kind == "stopped":
		return "", say.T("%s看看原因，改好后再启用"), nil
	case tr.Kind == "once":
		return "", say.T("还要做的话，%s重新定个时间"), nil
	case kind == "refused":
		return "", say.T("%s改好它，不然下次还是跑不成"), nil
	}
	return "", say.T("下一次照常。想现在就做，%s点「立即运行」"), nil
}

// missedItems are the same tasks for the page that lists what waits for the
// owner. One that was turned off after its runs failed is there with its last run.
func missedItems(ctx context.Context, h *Hub) (out []ProgressItem, err error) {
	list, err := h.store.ListTriggers(ctx)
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
		out = append(out, ProgressItem{Trigger: tr.ID, Name: tr.Name, Path: notice{thread: thread}.path(), Thread: thread, news: missID(tr),
			Title: say.T("定时任务「%s」", tr.Name), Phase: "failed", Since: f.At, Unassigned: true, Detail: say.T("%s。%s。", tr.LastError, strings.ReplaceAll(next, "%s", where))})
	}
	return out, err
}

// foreignRuns are the conversations of tasks that somebody else wrote, down to
// their names. The owner sees them on the page, and none of it in his private
// chat. Of a task that is gone nobody knows any more.
func foreignRuns(ctx context.Context, h *Hub) (map[domain.ThreadID]bool, error) {
	rows, err := h.store.Reader().QueryContext(ctx, `SELECT t.id FROM chats c JOIN threads t ON t.chat_id=c.id LEFT JOIN triggers j ON c.external_chat_id='trigger:'||j.id
 WHERE c.channel='trigger' AND (j.id IS NULL OR json_extract(NULLIF(j.state_json,''),'$.guest'))`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.ThreadID]bool{}
	for rows.Next() {
		var id domain.ThreadID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}
