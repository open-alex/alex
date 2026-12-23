package hub

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// asksOverallProgress is always false: what a question means is up to the model,
// which has alex_mission_status to answer it. 待删，router.go 不再调用它时一起删掉。
func asksOverallProgress(context.Context, *Hub, SendRequest) bool { return false }

// progressChat holds the questions Alex answers by itself. Only a verified
// owner is filed here; see localProfileAllowed.
const progressChat = "progress"

// answerProgress replies without a model and keeps the question and the answer.
// Asked outside a conversation, they join the day's list for that channel.
// Anyone but the verified owner hears only about seen, not about missions.
func answerProgress(ctx context.Context, h *Hub, req SendRequest, mid domain.MissionID, seen []domain.Thread) (SendResult, error) {
	owner := h.verifiedOwner(ctx, req.ownerBinding)
	now := h.now().Local()
	var answer string
	if owner {
		var err error
		if answer, err = h.coverageReport(ctx, req.ThreadID); err != nil {
			return SendResult{}, err
		}
	}
	kept := answer
	if answer == "" {
		if owner {
			answer = h.progressSummary(ctx, req.feishuRoute == nil)
		} else {
			answer = conversationsSummary(seen)
		}
		// The page shows no message times, and an old answer reads like news.
		kept = "截至 " + now.Format("01-02 15:04") + "\n\n" + answer
	}
	if req.ThreadID == "" {
		var err error
		if req.ThreadID, err = dailyThread(ctx, h, req, owner); err != nil {
			return SendResult{}, err
		}
	}
	res, err := h.receipt(ctx, req, mid, kept)
	res.RouteAction, res.StatusText = "status_reply", answer
	return res, err
}

// dailyThread keeps a day's questions that belong to no conversation.
func dailyThread(ctx context.Context, h *Hub, req SendRequest, owner bool) (domain.ThreadID, error) {
	now := h.now().Local()
	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		return "", err
	}
	chat := domain.Chat{Channel: cmp.Or(req.Channel, "cli"), ExternalChatID: progressChat, AgentID: ag.ID, PersonaID: per.ID}
	if !owner {
		chat.ExternalChatID += ":unverified"
	}
	if chat, err = h.store.UpsertChat(ctx, chat); err != nil {
		return "", err
	}
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	return h.store.DailyThread(ctx, domain.Thread{
		ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, Title: "问进度 · " + now.Format("01-02"),
		Status: "completed", SlotState: domain.SlotReleased, CreatedAt: now, UpdatedAt: now,
	}, day)
}

func conversationsSummary(threads []domain.Thread) string {
	lanes := []struct {
		label    string
		statuses map[string]string
	}{
		{"正在做", map[string]string{"running": "正在执行", "starting": "正在执行", "queued": "排队中", "waiting_approval": "等审批"}},
		{"最近的对话", map[string]string{"completed": "已结束", "failed": "失败", "interrupted": "已停止"}},
	}
	var parts []string
	for i, lane := range lanes {
		rows := []string{lane.label}
		for _, th := range threads {
			if state := lane.statuses[th.Status]; state != "" && len(rows) < 5 {
				rows = append(rows, fmt.Sprintf("- %s · %s", plainLabel(cleanThreadTitle(th.Title), 32), state))
			}
		}
		if len(rows) > 1 {
			parts = append(parts, strings.Join(rows, "\n"))
		} else if i == 0 {
			parts = append(parts, "现在没有在跑的对话。")
		}
	}
	return strings.Join(append(parts, "这里只看得到对话，事项的进度请到网页的进度页查看。"), "\n\n")
}
