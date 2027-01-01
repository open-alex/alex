package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// lastTurn is the latest request made in a conversation and how it went.
type lastTurn struct {
	ask     string // the message that made it
	thread  domain.ThreadID
	mission domain.MissionID
	turn    string // instructions.id
	settled bool   // the mission it was for has been closed since
	status  string // of the conversation
	title   string
	node    string
	began   time.Time
	ended   time.Time
	failure string // what the executor said when it broke off
	seen    bool   // the owner has read that it failed

	job     string // the scheduled task behind it
	jobID   domain.TriggerID
	kind    string           // of schedule
	trial   bool             // the owner only tried that task out
	deleted bool             // or he has deleted it since
	run     domain.MessageID // what the task said
	row     int64            // of the message

	limits int // times it waited for its quota, if that was often enough
}

// lastTurns reads the latest turn of every conversation that where picks. Those
// of other people never belong to the owner's own work, and what he has put away
// stays away. What he says after a mission is closed is not for that mission any
// more.
func lastTurns(ctx context.Context, h *Hub, where string, args ...any) (out []lastTurn, err error) {
	rows, err := h.store.Reader().QueryContext(ctx, `
SELECT m.id, t.id, t.mission_id, COALESCE(g.updated_at, ''), t.status, t.title, COALESCE(n.name, i.node_id), i.updated_at,
  COALESCE(j.name, ''), COALESCE(j.id, ''), COALESCE(j.kind, ''), COALESCE(json_extract(i.item, '$.firing.trial'), 0), json_extract(i.item, '$.firing') IS NOT NULL AND j.id IS NULL, COALESCE(json_extract(i.item, '$.firing.message'), ''), m.rowid,
  COALESCE((SELECT MIN(COALESCE(json_extract(b.item, '$.started_at'), json_extract(b.item, '$.enqueued_at'))) FROM instructions b
    WHERE b.session_id=i.session_id AND json_extract(b.item, '$.input_message_id')=m.id), ''),
  CASE WHEN t.status IN ('failed', 'paused_quota') THEN COALESCE((SELECT e.content FROM messages e
    WHERE e.thread_id=t.id AND e.rowid>m.rowid AND e.sender_type='system' AND e.content LIKE '[error%' ORDER BY e.rowid DESC LIMIT 1), '') ELSE '' END,
  EXISTS(SELECT 1 FROM system_state s WHERE s.key IN ('`+seenKey+`'||m.id,'desk-answer:'||m.id)), i.id
FROM threads t
JOIN chats home ON home.id=t.chat_id AND home.trust_domain NOT LIKE 'ext:%'
JOIN instructions i ON i.rowid=(SELECT MAX(x.rowid) FROM sessions s JOIN instructions x ON x.session_id=s.id WHERE s.thread_id=t.id AND x.delivery<>'undelivered')
JOIN messages m ON m.id=json_extract(i.item, '$.input_message_id')
LEFT JOIN triggers j ON j.id=json_extract(i.item, '$.firing.trigger')
LEFT JOIN nodes n ON n.id=i.node_id
LEFT JOIN missions g ON g.id=t.mission_id AND g.status IN ('completed', 'archived')
WHERE t.archived_at='' AND (`+where+`)
ORDER BY rtrim(i.updated_at, 'Z')`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var c lastTurn
		var began, ended, closed string
		if err := rows.Scan(&c.ask, &c.thread, &c.mission, &closed, &c.status, &c.title, &c.node, &ended, &c.job, &c.jobID, &c.kind, &c.trial, &c.deleted, &c.run, &c.row, &began, &c.failure, &c.seen, &c.turn); err != nil {
			return nil, err
		}
		c.title = feishu.CleanThreadTitle(c.title)
		c.began, _ = time.Parse(time.RFC3339Nano, began)
		c.ended, _ = time.Parse(time.RFC3339Nano, ended)
		if at, err := time.Parse(time.RFC3339Nano, closed); err == nil {
			if c.settled = !c.began.After(at); !c.settled {
				c.mission = ""
			}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func sqlTime(at time.Time) string {
	return strings.TrimSuffix(at.UTC().Format(time.RFC3339Nano), "Z")
}

// jobRuns tells how a run of a scheduled task stands among the others: whether a
// later one has ended since, and how many failed in a row up to it.
func jobRuns(ctx context.Context, h *Hub, c lastTurn) (over bool, failed int, err error) {
	runs, err := h.store.TriggerRuns(ctx, c.jobID)
	this := slices.IndexFunc(runs, func(r store.TriggerRun) bool { return r.Message == c.run })
	if err != nil || this < 0 {
		return false, 1, err
	}
	for i, r := range runs {
		switch {
		case i < this: // one that he stopped shows nothing, and neither does one that goes on
			over = over || !slices.Contains([]string{"in_flight", "interrupted", "left"}, r.Status)
		case r.Status == "done":
			return over, failed, nil
		case i == this || r.Status != "interrupted": // stopping one does not make it work
			failed++
		}
	}
	return over, failed, nil
}

const (
	seenKey          = "seen:" // before the message whose failure the owner has read
	failuresSinceKey = "failures_since"
	failureShown     = 7 * 24 * time.Hour
)

// failuresSince is how far back failures are shown. When this came to a Hub that
// had been running for months, they would all have come up at once. What stopped
// at a limit was on the page before, and can go on, so it stays until he saw it.
func failuresSince(ctx context.Context, h *Hub) time.Time {
	now := h.now().UTC()
	saved, _ := h.store.GetSystemState(ctx, failuresSinceKey)
	first, err := time.Parse(time.RFC3339Nano, saved)
	if err != nil {
		first = now.Add(-24 * time.Hour)
		_ = h.store.SetSystemState(ctx, failuresSinceKey, first.Format(time.RFC3339Nano))
	}
	if week := now.Add(-failureShown); week.After(first) {
		return week
	}
	return first
}

// failedItem is what the owner reads about a turn that did not get done.
func failedItem(c lastTurn, inARow int) ProgressItem {
	why, next, _ := c.words()
	return ProgressItem{SignIn: whyStopped(c.status, c.failure, c.ended).SignIn, Mission: c.mission, Thread: c.thread, Message: c.ask, Trigger: c.jobID, Title: c.name(), Detail: didNotGetDone(why, next, inARow), Phase: "failed", Since: c.ended, Unassigned: c.mission == ""}
}

// again tells whether a turn that met a limit goes on by itself, see limitWait, or is a
// reminder that is tried again. That is over as soon as anything else is said there, see
// triedAgain.
func (c *lastTurn) again(ctx context.Context, h *Hub, limits map[domain.ThreadID]limitWait) (bool, error) {
	if w, ok := limits[c.thread]; ok && string(w.last.Item.InputID) == c.ask {
		if !w.Over {
			return true, nil
		}
		c.limits = w.Round - 1
	}
	run := store.TriggerRun{Message: c.run, Row: c.row, Thread: c.thread, Status: "failed", Failure: c.failure}
	if c.kind != "once" || c.trial || !atLimit(run) {
		return false, nil
	}
	more, err := h.store.SaidSince(ctx, run)
	return !more, err
}

func (c lastTurn) words() (why, next, detail string) {
	why, next, detail = stopWords(c.status, c.failure)
	if whyStopped(c.status, c.failure, c.ended).SignIn && c.node != "" {
		why, next = say.T("「%s」上的登录失效了", c.node), say.T("先在那台设备上重新登录，再%s说「继续」")
	}
	if c.limits > 0 {
		why = tooOften(why, c.limits)
	}
	return why, next, detail
}

func (c lastTurn) name() string {
	if c.job != "" {
		return say.T("定时任务「%s」", c.job)
	}
	return c.title
}

func didNotGetDone(why, next string, inARow int) string {
	next = strings.ReplaceAll(next, "%s", say.T("打开对话"))
	if inARow > 1 {
		return say.T("连续 %d 次没做完：%s。%s。", inARow, why, next)
	}
	return say.T("没做完：%s。%s。", why, next)
}

// failedTurn waits for the owner until he has seen it or it is old. An open
// goal keeps it on record after that.
type failedTurn struct {
	ProgressItem
	waits bool
	why   string
	limit bool // it ran out of quota, and that he has to know
}

// failedTurns lists what did not get done, the latest first. He stopped none of
// these, and said nothing there since. A scheduled task has one row, however
// often it failed.
func failedTurns(ctx context.Context, h *Hub) (out []failedTurn, err error) {
	since := failuresSince(ctx, h)
	turns, err := lastTurns(ctx, h, `t.status='paused_quota' OR t.status='failed' AND (t.mission_id<>'' OR rtrim(i.updated_at, 'Z')>=?)`, sqlTime(since))
	if err != nil {
		return nil, err
	}
	limits, err := limitWaits(ctx, h)
	if err != nil {
		return nil, err
	}
	slices.Reverse(turns)
	for _, c := range turns {
		if again, err := c.again(ctx, h, limits); err != nil {
			return nil, err
		} else if again || c.settled {
			continue
		}
		times := 1
		if c.job != "" {
			over, n, err := jobRuns(ctx, h, c)
			if err != nil {
				return nil, err
			}
			if over {
				continue
			}
			times = n
		}
		why, _, _ := c.words()
		paused := c.status == string(domain.SessionPausedQuota)
		out = append(out, failedTurn{failedItem(c, times), !c.seen && !c.deleted && (paused || !c.ended.Before(since)), why, paused || atLimit(store.TriggerRun{Status: c.status, Failure: c.failure})})
	}
	return out, nil
}

// openEnds is the turn in each conversation of which nobody knows how it ended.
func openEnds(ctx context.Context, h *Hub) (map[domain.ThreadID]lastTurn, error) {
	turns, err := lastTurns(ctx, h, `t.status='outcome_unknown'`)
	out := make(map[domain.ThreadID]lastTurn, len(turns))
	for _, c := range turns {
		out[c.thread] = c
	}
	return out, err
}

// showWhereAt adds to what is being done since when, and what was said of it last.
func showWhereAt(ctx context.Context, h *Hub, items []ProgressItem, threads map[domain.ThreadID]domain.Thread) error {
	turns, err := lastTurns(ctx, h, `t.status IN ('running', 'starting', 'queued')`)
	if err != nil {
		return err
	}
	began := map[domain.ThreadID]time.Time{}
	for _, c := range turns {
		began[c.thread] = c.began
	}
	for i := range items {
		it := &items[i]
		t := threads[it.Thread]
		if t.Status != "queued" && t.Status != "running" && t.Status != "starting" {
			continue // its change is being checked
		}
		if at := began[t.ID]; !at.IsZero() {
			it.Since = at
		}
		state, text := whereAt(ctx, h, t)
		if state != "running" || it.Mission == "" {
			it.Phase, it.Detail = state, text
		}
		if state == "running" {
			it.Step = lastSaid(ctx, h, t.ID)
		}
	}
	return nil
}

// lastSaid is the last sentence an executor wrote in the turn that goes on. Which
// command it runs tells the owner nothing, so without a sentence there is none.
func lastSaid(ctx context.Context, h *Hub, tid domain.ThreadID) string {
	sess, err := h.store.GetLatestSessionByThread(ctx, tid)
	if err != nil {
		return ""
	}
	d, err := h.store.OpenDraft(ctx, tid, sess.ID)
	if err != nil {
		return ""
	}
	for _, p := range slices.Backward(d.Said) {
		if line := lastSentence(p.Text); line != "" {
			return shorten(strings.Join(strings.Fields(store.RedactAndBoundPreview(line, 1200)), " "), 80)
		}
	}
	return ""
}

var (
	aRule     = regexp.MustCompile(`^(\||[-*_=]{3,}$)`)
	aMark     = regexp.MustCompile(`^(#{1,6}|[-*+>]|\d+[.)])\s+`)
	aLink     = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	aLongPath = regexp.MustCompile(`(^|[^\w/.:~-])(?:~|/(?:Users|home|root|private|tmp|var|opt|Volumes))/(?:[\w.@+-]+/)*([\w.@+-]+)`)
)

// lastSentence is the last line of a text that reads as a sentence, without its marks and
// with files by their names. Tables and code are none.
func lastSentence(md string) string {
	last, code := "", false
	for line := range strings.Lines(md) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			code = !code
		} else if !code && line != "" && !aRule.MatchString(line) {
			last = line
		}
	}
	last = aLink.ReplaceAllString(aMark.ReplaceAllString(last, ""), "$1")
	last = strings.NewReplacer("**", "", "__", "", "`", "").Replace(last)
	return strings.TrimRight(aLongPath.ReplaceAllString(last, "$1$2"), "：: ")
}

// notAskedFor picks the conversations that Alex began himself: those that read the
// history of a device, those he opened with a greeting to get to know the owner, and
// work he found. What came of them has a place of its own.
const notAskedFor = `(t.begun_by='alex' OR EXISTS (SELECT 1 FROM system_state WHERE key='history-thread:'||t.id)
 OR (SELECT sender_type FROM messages WHERE thread_id=t.id ORDER BY rowid LIMIT 1)='assistant')`

// answeredTurns lists the conversations outside any mission that were answered,
// the latest first. A scheduled task has one row here too.
func answeredTurns(ctx context.Context, h *Hub, since time.Time) (out []ProgressItem, err error) {
	turns, err := lastTurns(ctx, h, `t.status='completed' AND rtrim(i.updated_at, 'Z')>=?
 AND NOT EXISTS(SELECT 1 FROM system_state WHERE key='`+store.ScheduledReplyKey+`'||json_extract(i.item,'$.reply_message_id') AND value='quiet')
 AND NOT `+notAskedFor, sqlTime(since))
	if err != nil {
		return nil, err
	}
	slices.Reverse(turns)
	jobs := map[domain.TriggerID]bool{}
	for _, c := range turns {
		if c.mission != "" || jobs[c.jobID] {
			continue
		}
		if c.jobID != "" {
			jobs[c.jobID] = true
		}
		out = append(out, ProgressItem{Thread: c.thread, Title: c.name(), Detail: say.T("已回复"), Phase: "replied", Since: c.ended, Unassigned: true})
	}
	return out, nil
}

// neverSent is a step of a mission that no device took. There is no conversation
// with an error in it, so its own number stands for it.
func neverSent(ctx context.Context, h *Hub, step store.MissionMailboxItem) failedTurn {
	why, next, _ := stopWords(string(domain.SessionFailed), "")
	it := ProgressItem{Mission: step.MissionID, Thread: step.ThreadID, Message: step.ID, Phase: "failed", Since: settledAt(step)}
	why = cmp.Or(strings.TrimRight(plainLabel(step.Error, 160), "。."), why)
	it.Detail = didNotGetDone(why, next, 1)
	return failedTurn{it, !hasSeen(ctx, h, step.ID) && !it.Since.Before(failuresSince(ctx, h)), why, false}
}

// hasSeen is for what no message stands for: a step no device took and a scheduled
// task that did not run.
func hasSeen(ctx context.Context, h *Hub, id string) bool {
	_, err := h.store.GetSystemState(ctx, seenKey+id)
	return err == nil
}

// markSeen puts away one failure. The next one is another message.
func (h *Hub) markSeen(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.ownerWorkspace(r) {
		http.Error(w, say.T("请在本人网页处理"), http.StatusForbidden)
		return
	}
	var body struct {
		Message string `json:"message_id"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil || body.Message == "" {
		http.Error(w, say.T("请指明是哪一条"), http.StatusBadRequest)
		return
	}
	var thread domain.ThreadID
	err := h.store.Reader().QueryRowContext(r.Context(), `SELECT thread_id FROM messages WHERE id=?1
UNION ALL SELECT COALESCE(json_extract(item, '$.thread_id'), '') FROM instructions WHERE id=?1
UNION ALL SELECT '' FROM triggers WHERE ?1 LIKE 'trigger:'||id||':%' LIMIT 1`, body.Message).Scan(&thread)
	if err != nil {
		http.Error(w, say.T("没有找到这一条"), http.StatusNotFound)
		return
	}
	if err := h.store.SetSystemState(r.Context(), seenKey+body.Message, h.now().UTC().Format(time.RFC3339Nano)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.bus.Publish("mission.updated", map[string]any{"thread_id": thread})
	writeJSON(w, 200, map[string]any{"message_id": body.Message})
}
