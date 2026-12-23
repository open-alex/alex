package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// A handover is a list of references. It grants no additional permissions,
// holds no transcript and never replays the original instructions. Read the
// current records on every visit, including after an upgrade or restart.
type ownerCoverage struct {
	At       time.Time          `json:"at"`
	Missions []domain.MissionID `json:"missions"`
	Threads  []domain.ThreadID  `json:"threads"`
}

// cover answers a handover that was asked for without a model.
func (h *Hub) cover(ctx context.Context, req SendRequest, mid domain.MissionID) (SendResult, error) {
	msg, raw, err := handover(ctx, h, "")
	if err != nil {
		return SendResult{}, err
	}
	res, err := h.receiptWithCoverage(ctx, req, mid, msg, raw)
	if err != nil {
		return res, err
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": res.ThreadID})
	h.drainPendingMissions(ctx)
	return res, nil
}

// handover lists everything that is still open, except the conversation the
// owner hands it over in.
func handover(ctx context.Context, h *Hub, self domain.ThreadID) (string, json.RawMessage, error) {
	p, err := h.progress(ctx)
	if err != nil {
		return "", nil, err
	}
	scope := ownerCoverage{At: h.now()}
	seen := map[domain.MissionID]bool{}
	threads := map[domain.ThreadID]bool{self: true}
	for _, lane := range [][]ProgressItem{p.Doing, p.Waiting, p.Owner, p.Replied, p.Idle, p.Interrupted} {
		for _, item := range lane {
			if item.Mission != "" {
				if !seen[item.Mission] {
					seen[item.Mission] = true
					scope.Missions = append(scope.Missions, item.Mission)
				}
			} else if item.Thread != "" && !threads[item.Thread] {
				threads[item.Thread] = true
				scope.Threads = append(scope.Threads, item.Thread)
			}
		}
	}
	msg := fmt.Sprintf("已记录 %s 的交接范围，共 %d 个未完成事项和 %d 个未关联对话。\n\n已授权的工作按原计划继续。等待条件会自动检查，审批和结果不明的操作留给你核对。\n\n重新打开这条对话可看最新清单，也可以去[进度页](/progress)处理。", scope.At.Local().Format("01-02 15:04"), len(scope.Missions), len(scope.Threads))
	if len(scope.Missions)+len(scope.Threads) == 0 {
		msg = "目前没有未完成事项、在途对话或待处理审批。可以从[进度页](/progress)核对最近结果。"
	}
	raw, err := json.Marshal(scope)
	return msg, raw, err
}

func (h *Hub) coverageReport(ctx context.Context, id domain.ThreadID) (string, error) {
	if id == "" {
		return "", nil
	}
	raw, err := h.store.Coverage(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var scope ownerCoverage
	if err = json.Unmarshal([]byte(raw), &scope); err != nil {
		return "", err
	}
	if len(scope.Missions)+len(scope.Threads) == 0 {
		return "", nil
	}
	p, err := h.progress(ctx)
	if err != nil {
		return "", err
	}
	missions := map[domain.MissionID]string{}
	titles := map[domain.MissionID]string{}
	threads := map[domain.ThreadID]string{}
	for _, lane := range []struct {
		name string
		list []ProgressItem
	}{{"正在做", p.Doing}, {"等条件", p.Waiting}, {"等你", p.Owner}, {"已回复", p.Replied}, {"待开始", p.Idle}, {"已中断", p.Interrupted}} {
		for _, i := range lane.list {
			text := fmt.Sprintf("%s · %s", lane.name, plainLabel(i.Detail, 100))
			if i.Mission != "" {
				missions[i.Mission] = text
				titles[i.Mission] = i.Title
				if i.Phase == "replied" && i.WaitID != "" && !i.Since.IsZero() {
					// Independent registrations can have the same title and target.
					// Keep their wake times visible in the original handover.
					titles[i.Mission] = plainLabel(i.Title, 34) + " · " + i.Since.Local().Format("01-02 15:04")
				}
			}
			if i.Thread != "" {
				threads[i.Thread] = text
			}
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "交接于 %s · 核对至 %s\n\n", scope.At.Local().Format("01-02 15:04"), h.now().Local().Format("01-02 15:04"))
	for _, tid := range scope.Threads {
		t, e := h.store.GetThread(ctx, tid)
		if e != nil {
			b.WriteString("- 原对话暂时无法核对\n")
			continue
		}
		if t.MissionID != "" {
			scope.Missions = append(scope.Missions, t.MissionID)
			continue
		}
		status := threads[tid]
		if status == "" {
			switch t.Status {
			case "completed":
				status = "对话已回复，未核验交付"
			case "failed":
				status = "对话执行失败"
			case "interrupted":
				status = "对话已停止"
			default:
				status = "执行结果待核对"
			}
		}
		fmt.Fprintf(&b, "- [%s](/c/%s) · %s\n", plainLabel(t.Title, 52), tid, status)
	}
	seen := map[domain.MissionID]bool{}
	for _, mid := range scope.Missions {
		if seen[mid] {
			continue
		}
		seen[mid] = true
		m, _, e := h.store.GetMission(ctx, mid)
		if e != nil {
			b.WriteString("- 原事项暂时无法核对\n")
			continue
		}
		status := missions[mid]
		if status == "" {
			switch m.Status {
			case domain.MissionCompleted:
				status = "已标记完成，暂时无法核对交付记录"
				if f, err := h.deliveryFacts(ctx, m); err == nil {
					status = plainLabel(f.completionDetail(), 120)
				}
			case domain.MissionArchived:
				status = "已归档"
			default:
				status = "当前结果待核对"
			}
		}
		title := titles[mid]
		if title == "" {
			title = m.Title
		}
		fmt.Fprintf(&b, "- [%s](/missions/%s) · %s\n", plainLabel(title, 52), mid, status)
	}
	return strings.TrimSpace(b.String()), nil
}
