package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// ownerEvents reads only facts already available to the owner. It doesn't
// advance a goal, run a trigger or call a model. Leave the result, files,
// checks and conversation history on the authenticated page.
func ownerEvents(ctx context.Context, h *Hub, since time.Time, cfg domain.FeishuConfig) ([]notice, error) {
	out, err := longWaits(ctx, h, since)
	if err != nil {
		return nil, err
	}
	again := cfg.NoticePreferences != nil && cfg.NoticePreferences.RemindAgain
	if again {
		list, err := h.store.ListSchedules(ctx)
		if err != nil {
			return nil, err
		}
		for _, tr := range list {
			if tr.State.Fault == nil && goesByClock(tr) && tr.State.Waits != "" && !isTriedAgain(tr) &&
				!tr.NextRunAt.Before(since) && h.now().Sub(tr.NextRunAt) >= time.Hour {
				out = append(out, notice{
					kind: noticeSchedule, id: fmt.Sprintf("due-%s-%d", tr.ID, tr.NextRunAt.UnixNano()),
					title: say.T("定时任务「%s」", tr.Name), label: say.T("还没开始"),
					why: say.T("已经过了约定时间一小时，仍在等待执行"), next: say.T("条件满足后会自动补跑，%s查看原因"),
				})
			}
		}
	}
	var work bool
	if err := h.store.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM missions WHERE status NOT IN ('archived','completed'))
 OR ? AND (EXISTS(SELECT 1 FROM approvals WHERE status='pending') OR EXISTS(SELECT 1 FROM owner_choices WHERE state='open'))`, again).Scan(&work); err != nil {
		return nil, err
	}
	if !work {
		return out, nil
	}
	p, err := progressSince(ctx, h, h.now())
	if err != nil {
		return nil, err
	}
	for _, it := range p.Owner {
		c := notice{thread: it.Thread, title: store.RedactAndBoundPreview(feishu.CleanThreadTitle(it.Title), 120), next: say.T("%s处理")}
		switch {
		case it.Approval != "", it.Choice != nil:
			if it.Approval != "" {
				c.kind, c.id = noticeApproval, string(it.Approval)
			} else {
				c.kind, c.id = noticeChoice, it.choiceID()
			}
		case it.Mission == "" || it.Since.Before(since) || h.now().Sub(it.Since) < noticeDelay:
			continue
		default:
			c.id, c.kind = missionNotice(it)
			if c.kind == "" {
				continue
			}
			c.destination = "/progress"
			switch c.kind {
			case noticeConfirmation:
				c.label, c.why = say.T("等你确认"), say.T("请核对这件事是否已经完成")
			case noticeWait:
				control, err := h.store.Control(ctx, it.Mission)
				if err != nil {
					return nil, err
				}
				if !control.Asked || control.WaitID != it.WaitID || control.Generation != it.Generation {
					continue
				}
				if _, err = h.store.OutboxByKey(ctx, "feishu-ask-"+it.Generation); err == nil {
					continue // already asked in the original conversation
				} else if !errors.Is(err, sql.ErrNoRows) {
					return nil, err
				}
				c.label, c.why = say.T("等待超时"), say.T("约定的条件还没满足，等你决定是否继续等")
			case noticeFailure:
				c.label, c.why = say.T("已暂停"), say.T("这件事多次没有做完，已停止自动尝试")
				if it.Goal != nil {
					c.label, c.why = say.T("目标停下等你"), it.Detail
				}
			}
			if it.Thread != "" {
				th, err := h.store.GetThread(ctx, it.Thread)
				if err != nil || !h.localProfileAllowed(ctx, th) {
					continue
				}
			}
			out = append(out, c)
		}
		if !again || c.kind != noticeConfirmation && c.kind != noticeApproval && c.kind != noticeChoice {
			continue
		}
		// The follow-up is a separate idempotent event, based on when the
		// first private card actually reached this account, not time waiting.
		row, err := h.store.OutboxByKey(ctx, noticePrefix+c.id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var state noticeState
		if row.Status != "sent" || json.Unmarshal([]byte(row.PayloadJSON), &state) != nil || state.SentAt.IsZero() ||
			state.Owner != feishuOwnerBinding(cfg) || state.SentAt.Before(since) {
			continue
		}
		if c.kind == noticeApproval {
			var raw string
			err = h.store.Reader().QueryRowContext(ctx, `SELECT a.expires_at FROM approvals a JOIN sessions s ON s.id=a.session_id
 WHERE a.id=? AND a.status='pending' AND s.status IN ('waiting_approval','running')`, c.id).Scan(&raw)
			expires, _ := time.Parse(time.RFC3339Nano, raw)
			if err != nil || !h.now().Before(expires) || h.now().Before(expires.Add(-2*time.Hour)) || !state.SentAt.Before(expires.Add(-2*time.Hour)) {
				continue
			}
			c.label, c.why = say.T("审批即将到期"), say.T("这一步仍未批准，%s 到期后不会执行", expires.Local().Format("01-02 15:04 MST"))
		} else if h.now().Sub(state.SentAt) >= 24*time.Hour {
			c.label, c.why = say.T("最后提醒"), say.T("已经等了一天，仍需你确认或选择")
		} else {
			continue
		}
		c.id = "last-" + c.id
		out = append(out, c)
	}
	return out, nil
}

func missionNotice(it ProgressItem) (id, kind string) {
	if it.Mission == "" {
		return "", ""
	}
	switch {
	case it.Phase == "confirm":
		kind = noticeConfirmation
	case it.Phase == "paused", it.Goal != nil && it.Goal.State == goalAsks && it.Phase == "review":
		kind = noticeFailure
	case it.WaitID != "" && it.Generation != "" && it.Message == "":
		kind = noticeWait
	default:
		return "", ""
	}
	return fmt.Sprintf("goal-%s-%s-%s-%d-%d", it.Mission, kind, it.Generation, it.Revision, it.Since.UnixNano()), kind
}
