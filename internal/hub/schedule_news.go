package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	lateAfter  = 2 * time.Minute // before that nobody notices
	newsWords  = 3000
	nothingNew = domain.NothingNew
)

// remindOwner says what the owner wanted to be reminded of. It takes no executor and
// no quota. Times that passed while Alex was away are made up for once, however many
// they were, and no matter how long ago a single one was.
func remindOwner(ctx context.Context, h *Hub, tr domain.Trigger, now time.Time, asked bool) (err error) {
	if tr.Thread == "" {
		refuseTrigger(ctx, h, tr, say.T("定它的那条对话已经不在了"), now)
		return nil
	}
	f := store.Firing{Trigger: tr.ID, At: now, Trial: true}
	text, id := say.T("提醒你：%s", tr.Prompt), fmt.Sprintf("news-%s:%d", tr.ID, now.UnixNano())
	if !asked {
		due := lastDue(tr, now)
		f.Trial, f.Due, f.Last, id = false, tr.NextRunAt, tr.Kind == "once", fmt.Sprintf("news-%s:%d", tr.ID, due.UnixNano())
		if !f.Last {
			if f.Next, err = computeInitialNextRun(tr.Kind, tr.ScheduleExpr, now); err != nil {
				return err
			}
		}
		if now.Sub(due) > lateAfter {
			text += "\n\n" + say.T("本该 %s 提醒，那时 Alex 没在运行。", pastTime(due, now))
		}
	}
	if err = tellBack(ctx, h, &f, tr, id, text, true); err == nil {
		h.bus.Publish("trigger.fired", map[string]any{"trigger_id": tr.ID, "thread_id": tr.Thread})
	}
	return err
}

// lastDue is the latest time a task has come due for.
func lastDue(tr domain.Trigger, now time.Time) time.Time {
	due := tr.NextRunAt
	if !followsClock(tr.Kind, tr.ScheduleExpr) {
		return due
	}
	from := due
	if day := now.Add(-triggerPatience); day.After(due) {
		from = day
	}
	for {
		next, err := computeInitialNextRun(tr.Kind, tr.ScheduleExpr, from)
		if err != nil || next.After(now) {
			return due
		}
		due, from = next, next
	}
}

// pastTime names a time that has gone by.
func pastTime(at, now time.Time) string {
	if at, now = at.Local(), now.Local(); at.Format(time.DateOnly) == now.Format(time.DateOnly) {
		return at.Format("15:04")
	}
	return at.Format("01-02 15:04")
}

// tellBack says something where the owner asked for it. What he asked for in Feishu
// goes there whether or not other notices do. What he asked for on the page goes to
// his private chat like them. With ring false that is left to those who say it anyway.
func tellBack(ctx context.Context, h *Hub, f *store.Firing, tr domain.Trigger, id, text string, ring bool) error {
	return tellScheduled(ctx, h, f, tr, id, text, ring, nil)
}

func tellScheduled(ctx context.Context, h *Hub, f *store.Firing, tr domain.Trigger, id, text string, ring bool, run *store.TriggerRun) error {
	completed := run != nil && run.Status == "done"
	var finding *scheduledAnswer
	if completed {
		finding = outputOf(ctx, h, tr, *run)
	}
	entry, err := h.store.OwnerWord(ctx, tr.AskedIn)
	if err != nil {
		return err
	}
	cfg, cfgErr := readFeishuConfig(ctx, h)
	if cfgErr != nil && !completed {
		return cfgErr
	}
	notice, on, back := "", noticesOn(cfg), entry == entryFeishu
	if cfgErr == nil && (ring && (on || back) || back && !on) {
		notice = noticeState{Say: domain.MessageID(id), Back: back, Schedule: tr.ID, Finding: finding}.String()
	}
	msg := domain.Message{ID: domain.MessageID(id), ThreadID: tr.Thread, Content: text, CreatedAt: h.now().UTC()}
	if finding != nil {
		if it, _, ok := finding.run(ctx, h); ok {
			msg.SessionID = it.SessionID
		}
	}
	fresh, err := h.store.TellNews(ctx, f, msg, notice, completed)
	if fresh {
		h.bus.Publish("thread.updated", map[string]any{"thread_id": tr.Thread})
		h.bus.Publish("trigger.updated", map[string]any{"trigger_id": tr.ID})
	}
	return err
}

// reportBack takes what came of tasks to the conversations in which the owner asked
// for them. The ID of what it says comes from the run, so nothing is said twice.
func reportBack(ctx context.Context, h *Hub, list []domain.Trigger) {
	tellAwaited(ctx, h)
	for _, tr := range list {
		if tr.Report != domain.ReportBack || tr.Action == domain.Remind || tr.Thread == "" {
			continue
		}
		if tr.State.Fault != nil {
			_, next, err := whatNow(ctx, h, tr)
			if err != nil {
				continue
			}
			next = strings.ReplaceAll(next, "%s", say.T("在[自动化页](/automations)"))
			_ = tellBack(ctx, h, nil, tr, "news-"+missID(tr), say.T("「%s」：%s。%s。", tr.Name, tr.LastError, next), false)
		}
		runs, err := h.store.TriggerRuns(ctx, tr.ID)
		if err != nil {
			continue
		}
		known, err := heardOf(ctx, h, runs)
		if err != nil {
			continue
		}
		troubled := slices.ContainsFunc(sinceItWorked(tr, runs), func(r store.TriggerRun) bool { return known[r.Message] })
		for i, r := range runs {
			if i == 5 || r.Row <= tr.State.Told { // it comes by every few seconds
				break
			}
			if r.Status == "interrupted" || r.Status == "left" { // he stopped it himself, or it is done again
				continue
			}
			if r.Status == "in_flight" {
				if held, err := h.store.HeldUp(ctx, r.Thread, h.now().Add(-noticeDelay)); err == nil && held != "" {
					run := say.T("[%s 那次](/c/%s)", pastTime(r.Begun, h.now()), string(r.Thread))
					_ = tellBack(ctx, h, nil, tr, fmt.Sprintf("news-held-%s-%s", r.Message, held), say.T("「%s」%s停下来等你批准，批了才接着做。", tr.Name, run), false)
				}
				continue
			}
			if r.Status != "done" && (troubled || known[r.Message]) {
				if !known[r.Message] && h.store.KeepQuiet(ctx, r.Message) != nil {
					break
				}
				continue
			}
			text, ring, err := outcome(ctx, h, tr, r)
			if err != nil {
				break
			}
			if text != "" {
				_ = tellScheduled(ctx, h, nil, tr, "news-"+string(r.Message), text, ring, &r)
			}
			troubled = troubled || r.Status == "done" || text != "" // that was before it worked
		}
	}
}

// sinceItWorked lists the runs of a task that came to nothing since it last worked or
// he last changed it. They are one case, and he hears of it once, see oldNews.
func sinceItWorked(tr domain.Trigger, runs []store.TriggerRun) []store.TriggerRun {
	if i := slices.IndexFunc(runs, func(r store.TriggerRun) bool { return r.Status == "done" || r.Row <= tr.State.Counted }); i >= 0 {
		return runs[:i]
	}
	return runs
}

func heardOf(ctx context.Context, h *Hub, runs []store.TriggerRun) (map[domain.MessageID]bool, error) {
	ids := make([]domain.MessageID, len(runs))
	for i, r := range runs {
		ids[i] = r.Message
	}
	return h.store.HeardOf(ctx, ids)
}

// outcome is what the owner is told about a run, or nothing if he need not know yet.
func outcome(ctx context.Context, h *Hub, tr domain.Trigger, r store.TriggerRun) (text string, ring bool, err error) {
	run := say.T("[%s 那次](/c/%s)", pastTime(r.Begun, h.now()), string(r.Thread))
	if r.Status == "done" {
		found, err := whatItSaid(ctx, h, r.Reply)
		if err != nil || tr.QuietResult(found) {
			return "", false, err
		}
		if len([]rune(found)) > newsWords {
			found = shorten(found, newsWords) + "\n\n" + say.T("后面还有，全文在%s。", run)
		}
		text = say.T("「%s」%s的结果：", tr.Name, run) + "\n\n" + found
		if r.Late != "" {
			text += "\n\n" + r.Late
		}
		return text, true, nil
	}
	if h.now().Sub(r.At) < noticeDelay || !h.AtRest(ctx, r.Thread) {
		return "", false, nil // another executor may take it over
	}
	if r.Status == "failed" && tr.Kind == "once" && !r.Trial && atLimit(r) {
		if more, err := h.store.SaidSince(ctx, r); err != nil || !more {
			return "", false, err // it is tried again, see triedAgain
		}
	}
	status := r.Status
	if status != "failed" {
		status = string(domain.SessionOutcomeUnknown)
	}
	why, next, words := stopWords(status, r.Failure)
	if tr.Kind != "once" {
		next += say.T("。这个任务跑成功之前，再失败不再重复提醒")
	}
	text = say.T("「%s」%s没做成：%s。%s。", tr.Name, run, why, strings.ReplaceAll(next, "%s", say.T("在[那条对话](/c/%s)里", string(r.Thread))))
	if words != "" && atLimit(r) { // nothing else tells when it ends, if anything does
		text += "\n\n" + say.T("执行程序的原话：%s", plainLabel(words, 160))
	}
	return text, false, nil
}

// lateWords says why a run begins later than it should have.
func lateWords(tr domain.Trigger, now time.Time) string {
	due := lastDue(tr, now)
	if now.Sub(due) <= lateAfter {
		return ""
	}
	why := tr.State.Waits
	if why == "" {
		why = say.T("那时 Alex 没在运行")
	}
	return say.T("本该 %s 做，%s，这是补做的。", pastTime(due, now), why)
}

// aloneNotes tells the model of a run what it cannot know: that nobody is there to
// ask, what the owner said when he wanted this, and how it went last time.
func aloneNotes(ctx context.Context, h *Hub, tr domain.Trigger, runs []store.TriggerRun) string {
	if tr.AskedIn == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n[Alex 的记录] 这是本人定好的事，现在到点了，由你来做。他不在场，答不了问题，也批不了命令：停下来等他批准，这件事就耽误了。查看的时候一次只跑一条最简单的只读命令，不要用分号、&&、管道或 $ 拼接。不用再定时。做完后你的最后一条答复会原样发给他：先说结论，写短。")
	if tr.Said != "" {
		b.WriteString("\n他定的时候说的原话：「" + shorten(tr.Said, 400) + "」")
	}
	for _, r := range runs {
		if r.Status == "done" {
			if said, err := whatItSaid(ctx, h, r.Reply); err == nil {
				b.WriteString("\n上一次做是 " + r.Begun.Local().Format("2006-01-02 15:04") + "，答复是：「" + shorten(said, 600) + "」")
			}
			break
		}
	}
	if tr.NewsOnly {
		b.WriteString("\n有他要的内容才需要告诉他。没有的话，只回一句「" + nothingNew + "」，不加别的字。")
	}
	return b.String()
}

// heardMeanwhile tells the model what Alex said to the owner in this conversation
// since he spoke there last. His words may well be about that.
func heardMeanwhile(ctx context.Context, h *Hub, tid domain.ThreadID, words domain.MessageID) string {
	setSeen(ctx, h, tid)
	list, err := h.store.NewsBefore(ctx, tid, words)
	if err != nil || len(list) == 0 {
		return ""
	}
	for i := range list {
		list[i] = shorten(list[i], 1500)
	}
	return "\n\n[Alex 的记录] 本人说这句话之前，Alex 在这条对话里告诉过他：\n" + strings.Join(list, "\n---\n")
}

// askedNews lists what Feishu has not got yet of it. Without other notices, only what
// he asked for there goes on. Of a schedule that came round again while nothing got
// through, only the last word does, as with taskAnswers.
func askedNews(ctx context.Context, h *Hub, others bool) (out []notice, err error) {
	list, err := h.store.UnsentNews(ctx)
	last := map[domain.TriggerID]string{}
	for _, n := range list {
		c := notice{id: n.ID, thread: n.Thread, title: feishu.CleanThreadTitle(n.Title), answer: withAddress(h, n.Text), recorded: true}
		_ = json.Unmarshal([]byte(n.Notice), &c.state)
		if c.state.Words != "" {
			c.title, c.answer = "", withAddress(h, c.state.Words)
		}
		if !c.state.Back && !others {
			c.known = say.Later("飞书私聊通知关着")
		}
		if h.now().Sub(n.At) > 10*time.Minute {
			c.answer += "\n\n" + say.T("（这条是 %s 的，那时飞书没连上。）", pastTime(n.At, h.now()))
		}
		if n.Missed > 0 {
			c.answer += "\n\n" + say.T("中间错过 %d 条，在网页的对话里都看得到。", n.Missed)
		}
		if from := c.state.Schedule; from != "" {
			last[from] = c.id
		}
		out = append(out, c)
	}
	for i := range out {
		if c := &out[i]; c.state.Schedule != "" && last[c.state.Schedule] != c.id && c.known == "" {
			c.known, c.missed = say.Later("后来又有新的，只发了最近一条"), c.state.Schedule
		}
	}
	return out, err
}

// tellAwaited is for work the owner wanted to hear of once it is over. How a turn
// broke off is said anyway, see stoppedTurns, but in Feishu that may be a change to an
// old card, which nobody hears.
func tellAwaited(ctx context.Context, h *Hub) {
	list, err := h.store.AwaitedTurns(ctx, tellWhenDone)
	if err != nil {
		return
	}
	cfg, err := readFeishuConfig(ctx, h)
	if err != nil {
		return
	}
	told := map[domain.MessageID]bool{}
	for _, a := range list {
		stopped := a.Status == "interrupted" // unless he is having it put off again just now
		if (stopped || !a.Closed) && !h.AtRest(ctx, a.Thread) {
			continue
		}
		more, since, err := moreToCome(ctx, h, a)
		if err != nil || more {
			continue
		}
		if _, err = openChoice(ctx, h, a.Thread); !errors.Is(err, sql.ErrNoRows) || waitsIn(ctx, h, []domain.ThreadID{a.Thread}) { // it goes on once he has answered, or the quota is back
			continue
		}
		entry, err := h.store.OwnerWord(ctx, a.Message)
		if err != nil {
			return
		}
		answer := cmp.Or(a.Reply, a.Input)
		known := a.Told || told[answer] || stopped // that was himself
		row, status := noticeState{Say: answer}, "canceled"
		if since || a.Step && a.Status != "done" { // the last answer does not say how it ended, nor does stoppedTurns
			row.Words = overWords(a)
		}
		switch {
		case known:
		case entry == entryFeishu:
			rang, silent, open, err := howItCame(ctx, h, a)
			if err != nil || open {
				continue
			}
			if since || !rang && (a.Status == "done" || silent || !noticesOn(cfg)) {
				row.Back, row.Words, status = true, overWords(a), "pending"
			}
		case (a.Status == "done" && a.Reply != "" || row.Words != "") && noticesOn(cfg):
			status = "pending"
		}
		if _, err = h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", IdempotencyKey: noticePrefix + taskPrefix + string(a.Message), Status: status, PayloadJSON: row.String(), CreatedAt: h.now()}); err != nil {
			continue
		}
		told[answer] = true
		if entry != entryFeishu && !known {
			_, _ = h.store.SetUnread(ctx, a.Thread, true)
			h.bus.Publish("thread.updated", map[string]any{"thread_id": a.Thread})
		}
	}
}

// moreToCome tells whether what was changed is still being checked or repaired after the
// last turn that came of his words. since is that something ended after its answer.
func moreToCome(ctx context.Context, h *Hub, a store.Awaited) (more, since bool, err error) {
	since = a.Later.After(a.Ended)
	if a.Mission == "" {
		return false, since, nil
	}
	m, _, err := h.store.GetMission(ctx, a.Mission)
	if err != nil {
		return false, false, err
	}
	if goal := pursuitNow(ctx, h, m); goal.active() && goal.Thread == a.Thread { // it tells him itself how that ends
		return true, since, nil
	}
	c, err := h.store.Control(ctx, a.Mission)
	if err != nil || c.Thread != a.Thread || c.Revision != m.CurrentRevisionNo {
		return false, since, err
	}
	for _, r := range c.Evidence {
		since = since || r.At.After(a.Ended)
	}
	more = m.Status == domain.MissionActive && !controlHeld(h, c) && (c.Phase == "repairing" || c.Uncommitted.Open() && !c.Held())
	return more, since, nil
}

// overWords says that it is over. The answer is where he asked, and on the page.
func overWords(a store.Awaited) string {
	what := plainLabel(a.Text, 40)
	if a.Status == "done" {
		return say.T("「%s」有结果了。", what) // the card has a link
	}
	status := a.Status
	if status != "failed" {
		status = string(domain.SessionOutcomeUnknown)
	}
	why, next, _ := stopWords(status, a.Failure)
	return say.T("「%s」没做完：%s。%s。", what, why, strings.ReplaceAll(next, "%s", say.T("在[那条对话](/c/%s)里", string(a.Thread))))
}

// howItCame tells whether an answer made the phone ring when Feishu got it. It was
// silent if it only took the place of what a card had said before. It is open as long
// as it is on its way.
func howItCame(ctx context.Context, h *Hub, a store.Awaited) (rang, silent, open bool, err error) {
	rows, err := h.store.Reader().QueryContext(ctx, `SELECT status,1 FROM outbox WHERE idempotency_key IN ('feishu-wake-'||?2,'feishu-wake-'||?2||'-end')
 UNION ALL SELECT o.status, COALESCE(json_extract(o.payload_json,'$.shown.message'),'')='' OR COALESCE(json_extract(o.payload_json,'$.shown.anew'),0)
 FROM messages m JOIN outbox o ON o.idempotency_key=`+feishu.ReplyKey+` OR o.thread_id=m.thread_id AND json_extract(o.payload_json,'$.shown.turn')=m.id
 WHERE m.id=?1 AND NOT ?3`, a.Input, a.Turn, a.Step)
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var status string
		var anew bool
		if err = rows.Scan(&status, &anew); err != nil {
			return
		}
		open = open || status == "pending"
		if status == "sent" {
			rang, silent = rang || anew, silent || !anew
		}
	}
	return rang, silent, open, rows.Err()
}

// seenThread is the page telling that the owner has a conversation before his eyes.
func seenThread(h *Hub, w http.ResponseWriter, r *http.Request, tid domain.ThreadID) {
	if !h.ownerWorkspace(r) {
		http.Error(w, say.T("只有本人看过才算看过"), http.StatusForbidden)
		return
	}
	if r.URL.Query().Has("reply") {
		seen, err := h.store.SawReply(r.Context(), tid, r.URL.Query().Get("reply"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if seen {
			h.bus.Publish("reply.seen", map[string]any{"thread_id": tid})
		}
	} else {
		setSeen(r.Context(), h, tid)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func setSeen(ctx context.Context, h *Hub, tid domain.ThreadID) {
	if was, err := h.store.SetUnread(ctx, tid, false); err == nil && was {
		h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
	}
}

// remindNow is the button on the page.
func remindNow(ctx context.Context, h *Hub, tr domain.Trigger) (domain.Trigger, error) {
	if err := remindOwner(ctx, h, tr, h.now(), true); err != nil && !errors.Is(err, store.ErrNotDue) {
		return tr, err
	}
	return h.store.GetTrigger(ctx, tr.ID)
}
