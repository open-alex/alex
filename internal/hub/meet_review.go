package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/history"
	"github.com/open-alex/alex/internal/say"
)

// Reviews are private notes for the owner, never chat messages, profile
// versions, or input for a later writing/reading step.
const reviewPrefix = "meet-review:"

type meetHistory struct {
	Thread  domain.ThreadID `json:"thread_id"`
	At      time.Time       `json:"at"`
	State   string          `json:"state"`
	Again   bool            `json:"again"`
	Days    int             `json:"days,omitempty"`
	Devices []meetDevice    `json:"devices"`
}

type meetReview struct {
	Summary meetHistory `json:"summary"`
	Draft   []draftLine `json:"draft,omitempty"`
	Story   string      `json:"story,omitempty"`  // what Alex proposed
	Edited  string      `json:"edited,omitempty"` // the text the owner saw
	Lines   []draftLine `json:"lines,omitempty"`  // reviewed edits, no client-supplied evidence
}

// meetingHistoryFor reads only the closing step and device progress. The
// caller verifies owner access before showing it alongside a conversation.
func meetingHistoryFor(ctx context.Context, h *Hub, tid domain.ThreadID) (meetHistory, bool) {
	var summary meetHistory
	var raw string
	if tid == "" || h.store.Reader().QueryRowContext(ctx, `SELECT json_extract(value,'$.summary') FROM system_state WHERE key=?`, reviewPrefix+string(tid)).Scan(&raw) != nil || json.Unmarshal([]byte(raw), &summary) != nil || summary.Thread != tid {
		return meetHistory{}, false
	}
	return summary, true
}

func (h *Hub) reviewHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if id := r.URL.Query().Get("review"); id != "" {
		raw, err := h.store.GetSystemState(ctx, reviewPrefix+id)
		var item meetReview
		if err != nil || json.Unmarshal([]byte(raw), &item) != nil || string(item.Summary.Thread) != id {
			http.Error(w, say.T("没有可回看的草稿"), http.StatusNotFound)
			return
		}
		writeJSON(w, http.StatusOK, item)
		return
	}
	rows, err := h.store.Reader().QueryContext(ctx, `SELECT json_extract(value,'$.summary') FROM system_state WHERE key>=? AND key<?`, reviewPrefix, reviewPrefix+"~")
	if err == nil {
		defer func() { _ = rows.Close() }()
		summaries := []meetHistory{}
		for rows.Next() {
			var raw string
			var m meetHistory
			if err = rows.Scan(&raw); err != nil {
				break
			}
			if err = json.Unmarshal([]byte(raw), &m); err != nil {
				break
			}
			summaries = append(summaries, m)
		}
		if err == nil && rows.Err() == nil {
			slices.SortFunc(summaries, func(a, b meetHistory) int { return b.At.Compare(a.At) })
			writeJSON(w, http.StatusOK, summaries)
			return
		}
	}
	http.Error(w, say.T("读取认识记录失败"), http.StatusInternalServerError)
}

func clearReview(ctx context.Context, h *Hub, tid domain.ThreadID) (meeting, error) {
	defer meetTurn(h, "record")()
	m, err := meetingNow(ctx, h)
	if err != nil {
		return m, err
	}
	if tid == "" {
		return m, errMeetMoved
	}
	raw, err := h.store.GetSystemState(ctx, reviewPrefix+string(tid))
	if errors.Is(err, sql.ErrNoRows) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	// Older clients also sent the excluded lines when declining. Discard
	// those review-only exclusions with their source, without reviving it.
	m.Out = slices.DeleteFunc(m.Out, func(text string) bool {
		return m.LocalOut[domain.ComputeHash(text)] == tid
	})
	for digest, owner := range m.LocalOut {
		if owner == tid {
			delete(m.LocalOut, digest)
		}
	}
	updated, err := json.Marshal(m)
	if err != nil {
		return m, err
	}
	tx, err := h.store.Writer().BeginTx(ctx, nil)
	if err != nil {
		return m, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, "DELETE FROM system_state WHERE key=? AND value=?", reviewPrefix+string(tid), raw); err != nil {
		return m, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE system_state SET value=? WHERE key=?", string(updated), meetKey); err != nil {
		return m, err
	}
	if err = tx.Commit(); err == nil {
		h.bus.Publish("meet.updated", map[string]any{"thread_id": tid})
	}
	return m, err
}

// One SQL statement closes the live meeting and stores its read-only review.
// History contains neither device reports nor any authority to resume reading.
func closeMeeting(ctx context.Context, h *Hub, now meeting, review meetReview) error {
	state, err := json.Marshal(now)
	if err != nil {
		return err
	}
	if now.Thread == "" {
		err = h.store.SetSystemState(ctx, meetKey, string(state))
	} else {
		raw, e := json.Marshal(review)
		if e != nil {
			return e
		}
		_, err = h.store.Writer().ExecContext(ctx, `INSERT INTO system_state(key,value) VALUES(?,?),(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, meetKey, string(state), reviewPrefix+string(now.Thread), string(raw))
	}
	if err == nil {
		h.bus.Publish("meet.updated", map[string]any{"thread_id": now.Thread})
	}
	return err
}

func finishMeeting(ctx context.Context, h *Hub, q meetRequest) (meeting, error) {
	var stop []domain.ThreadID
	defer func() {
		for _, tid := range stop {
			_, _ = h.InterruptThread(context.WithoutCancel(ctx), tid, "meeting skipped")
		}
	}()
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	defer meetTurn(h, "record")()
	m, err := meetingNow(ctx, h)
	if err != nil {
		return m, err
	}
	save := q.Action == "save"
	if m.State == meetDone || m.State == meetSkipped || save && m.State != meetDraft ||
		q.Thread != "" && q.Thread != m.Thread || q.DraftID != "" && (m.State != meetDraft || q.DraftID != m.DraftID) {
		return m, errMeetMoved
	}
	if len(q.Lines) > 40 {
		return m, say.Errorf("草稿最多 40 条依据")
	}
	ctx = context.WithoutCancel(ctx)
	end := meeting{Reviewed: true, State: meetSkipped, Thread: m.Thread, Again: m.Again, Out: m.Out, LocalOut: m.LocalOut}
	summary := meetHistory{Thread: m.Thread, At: h.now(), Again: m.Again, Days: m.Days, Devices: []meetDevice{}}
	var stopping []domain.ThreadID
	for _, d := range m.Devices {
		if d.State == "reading" {
			stopping = append(stopping, d.Thread)
		}
		if d.open() {
			d.State, d.Why = "stopped", say.T("已停止")
		}
		d.Report, d.Tried = "", nil
		d.Why = cutRunes(history.Mask(d.Why), 200)
		summary.Devices = append(summary.Devices, d)
	}
	review := meetReview{}
	var told string
	if m.State == meetDraft {
		review.Draft, review.Story = m.Draft, m.Story
		// Preview is a display-only rendering for older writers. It must
		// never replace the owner's profile.
		review.Edited = cutRunes(history.Mask(strings.TrimSpace(q.Preview)), 8000)
		if q.Story != nil {
			story := strings.TrimSpace(*q.Story)
			if save && (story == "" || len([]rune(story)) > 2000 || history.Mask(story) != story || strings.Contains(story, "[REDACTED]")) {
				return m, say.Errorf("请将画像控制在 2000 字内，并移除密码、密钥和联系方式")
			}
			review.Edited = cutRunes(history.Mask(story), 2000)
		}
		for _, l := range q.Lines {
			l.Text, l.Project, l.Basis = strings.TrimSpace(l.Text), strings.TrimSpace(l.Project), nil
			if err = l.check(); err != nil {
				return m, err
			}
			if history.Mask(l.line()) != l.line() || strings.Contains(l.line(), "[REDACTED]") {
				if !save {
					continue
				}
				return m, say.Errorf("请移除草稿中的密码、密钥和联系方式")
			}
			if l.Replaces != "" && !slices.ContainsFunc(m.Draft, func(line draftLine) bool { return line.Replaces == l.Replaces }) {
				return m, errMeetMoved
			}
			review.Lines = append(review.Lines, l)
		}
		m.refuse(q.Out)
		end.Out = m.Out
		end.LocalOut = map[string]domain.ThreadID{}
		for _, text := range m.Out {
			key := domain.ComputeHash(text)
			if from := m.LocalOut[key]; from != "" {
				end.LocalOut[key] = from
			} else if !save && slices.Contains(q.Out, text) {
				end.LocalOut[key] = m.Thread
			}
		}
	}
	if save {
		before, e := h.readSettings()
		if e != nil {
			return m, e
		}
		if m.Revision != "" && before.Revision != m.Revision {
			return m, say.Errorf("个人档案已有变动，请重新整理草稿再保存")
		}
		p := before
		for _, l := range review.Lines {
			p.put(l)
		}
		if q.Story != nil {
			p.Preferences = review.Edited
		}
		if err = h.saveProfile(ctx, before, &p); err != nil {
			return m, err
		}
		end.State, end.Saved = meetDone, summary.At
		told = say.T("已存进个人档案，共 %d 条。随时可以在[个人档案](/settings)里改，也能退回上一版。", len(review.Lines))
		if q.Story != nil {
			told = say.T("已保存这篇个人画像。可以在[个人档案](/settings)里继续编辑或退回上一版。")
		}
		if !p.On {
			told += notShared()
		}
	}
	summary.State = end.State
	review.Summary = summary
	if err = closeMeeting(ctx, h, end, review); err != nil {
		return m, err
	}
	stop = stopping
	if save {
		return end, noteIn(ctx, h, m.Thread, told)
	}
	return end, nil
}
