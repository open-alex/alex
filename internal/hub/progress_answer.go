package hub

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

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
			var about []domain.ThreadID
			answer, about = h.progressSummary(ctx, req.feishuRoute == nil)
			if req.feishuRoute != nil {
				req.feishuRoute.About = about // for who replies to the card, see findQuote
			}
		} else {
			answer = conversationsSummary(seen)
		}
		// The page shows no message times, and an old answer reads like news.
		kept = say.T("截至 %s\n\n%s", now.Format("01-02 15:04"), answer)
		if req.feishuRoute == nil {
			answer = kept
		}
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
	chat, from := domain.Chat{Channel: cmp.Or(req.Channel, "cli"), ExternalChatID: progressChat, AgentID: ag.ID, PersonaID: per.ID}, store.ByOwner
	if !owner {
		from = store.ByOther
		chat.ExternalChatID += ":unverified"
	}
	if chat, err = h.store.UpsertChat(ctx, chat); err != nil {
		return "", err
	}
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	return h.store.DailyThread(ctx, domain.Thread{
		ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, Title: say.T("问进度 · %s", now.Format("01-02")),
		Status: "completed", SlotState: domain.SlotReleased, CreatedAt: now, UpdatedAt: now,
	}, from, day)
}

func conversationsSummary(threads []domain.Thread) string {
	lanes := []struct {
		label    string
		statuses map[string]string
	}{
		{say.T("正在做"), map[string]string{"running": say.T("正在执行"), "starting": say.T("正在执行"), "queued": say.T("排队中"), "waiting_approval": say.T("等审批")}},
		{say.T("最近的对话"), map[string]string{"completed": say.T("已结束"), "failed": say.T("没做完"), "interrupted": say.T("已停止")}},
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
			parts = append(parts, say.T("现在没有在跑的对话。"))
		}
	}
	return strings.Join(append(parts, say.T("这里只看得到对话，事项的进度请到网页的进度页查看。")), "\n\n")
}
