package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
	"github.com/open-alex/alex/internal/store"
)

type missionProgress struct {
	MissionID        domain.MissionID     `json:"mission_id"`
	Revision         int                  `json:"revision"`
	Status           domain.MissionStatus `json:"status"`
	State            string               `json:"state"`
	Summary          string               `json:"summary"`
	NextAction       string               `json:"next_action"`
	DeliveryVerified bool                 `json:"delivery_verified"`
	phase            string               // Keep the first screen independent of the length of the report.
}

// The completed status alone is a claim. Only the Hub's probe-derived
// delivery verdict turns it into a verified delivery; an older Hub that
// sends no verdict is treated as unverified.
func currentMissionProgress(m domain.Mission, items []store.MissionMailboxItem, revisions []domain.MissionRevision, delivery *hub.MissionDelivery) missionProgress {
	verified := delivery != nil && delivery.Verified
	progress := func(state, phase, next, detail string) missionProgress {
		summary := phase
		if detail != "" {
			summary += "。" + detail
		}
		return missionProgress{
			MissionID: m.ID, Revision: m.CurrentRevisionNo, Status: m.Status,
			State: state, phase: phase, Summary: summary, NextAction: next,
			DeliveryVerified: verified,
		}
	}

	var revisionStart time.Time
	for _, rev := range revisions {
		if rev.RevisionNo == m.CurrentRevisionNo {
			revisionStart = rev.CreatedAt
			break
		}
	}

	box := store.SummarizeMailbox(items, m.CurrentRevisionNo, revisionStart)
	if box.Review != nil {
		phase := "执行结果不明，待核对"
		if box.PreviousReview {
			phase = "旧版本执行结果待核对，当前版本无法派发"
		}
		return progress("needs_review", phase, "请本人核对原执行结果，再决定是否继续。系统不会自动重发。", box.Review.Error)
	}

	switch m.Status {
	case domain.MissionArchived:
		return progress("archived", "已归档", "无需操作，系统不会继续派发。", "")
	case domain.MissionCompleted:
		if verified {
			return progress("completed", "已做完，每一步检查都通过", "无需操作。改动没有推送到远端。", "")
		}
		return progress("completed", "已标记完成，未核实独立交付", "如需确认交付，请本人核对交付证据；需要补做时重新打开事项。", deliveryGap(delivery))
	case hub.MissionPausedStatus:
		return progress("paused", "事项已暂停", "请本人核对执行记录，决定是否恢复。", "")
	case domain.MissionBlocked:
		return progress("blocked", "事项受阻，待决策", "请本人核对阻塞原因并作出决定。", "")
	}
	if running := box.Running; running != nil {
		if a := running.Advance; a != nil && a.Phase == "review" {
			return progress("running", "协调回合执行中", "系统正在核对目标和已有结果，请等待下一步安排。", running.Instruction)
		}
		return progress("running", "执行中", "系统正在处理指令，请等待执行结果。", running.Instruction)
	}
	if queued := box.Queued; queued != nil {
		if box.PreviousRunning != nil {
			return progress("queued", "已排队，待派发", "系统需等待旧版本指令执行结束后才能派发。", queued.Instruction)
		}
		return progress("queued", "已排队，待派发", "系统将在条件满足后派发指令，请等待。", queued.Instruction)
	}
	if box.PreviousRunning != nil {
		return progress("idle", "当前版本尚未启动，旧版本指令仍在执行", "请本人等待旧版本指令执行结束，再核对结果并决定是否推进。", "")
	}
	if latest := box.Latest; latest != nil {
		a := latest.Advance
		if a == nil {
			phase := "手动指令已执行"
			switch latest.Status {
			case "failed":
				phase = "手动指令执行失败"
			case "reviewed":
				phase = "手动指令的执行结果已核对"
			}
			return progress("idle", phase, "请本人查看最新结果，再决定是否继续推进。", latest.Instruction)
		}
		switch a.State {
		case "blocked":
			return progress("blocked", "推进受阻，待决策", "请本人查看问题，用 mission advance --note 补充决定后继续。", a.Summary)
		case "paused":
			return progress("paused", "自动推进已暂停", "请本人核对已派发的工作和结果，决定是否继续。", a.Summary)
		case "ready":
			return progress("ready", "交付待验收", "请本人核对交付摘要和证据，按当前目标验收。", a.Summary)
		}
	}
	return progress("idle", "尚未启动，当前没有待执行的工作", "请本人确认目标和工作目录后，用 mission advance 启动推进。", "")
}

// Say what is missing instead of only that something is.
func deliveryGap(d *hub.MissionDelivery) string {
	if d == nil {
		return "Hub 未返回交付记录"
	}
	parts := []string{"没有独立检查记录"}
	if d.Steps > 0 {
		parts[0] = fmt.Sprintf("完成清单 %d/%d 项已满足", d.Passed, d.Steps)
	}
	if d.OpenTasks > 0 {
		parts = append(parts, fmt.Sprintf("%d 个子任务未完成", d.OpenTasks))
	}
	if d.Unchecked > 0 {
		parts = append(parts, fmt.Sprintf("%d 条验收条件未勾选", d.Unchecked))
	}
	return strings.Join(parts, "，")
}

// Same three values as the Hub's audit answer.
func checkLabel(ev store.CheckResult) string {
	switch {
	case ev.Missing:
		return "无法判断"
	case ev.Passed:
		return "已满足"
	default:
		return "未满足"
	}
}
