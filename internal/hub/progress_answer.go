package hub

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// progressChat holds the questions Alex answers by itself. Only a verified
// owner is filed here; see localProfileAllowed.
const progressChat = store.ProgressChat

// answerProgress replies without a model and keeps the question and the answer.
// Asked outside a conversation, they join the others he asked, see progressThread.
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
		// The time comes last, for the first sentence stands for the whole.
		kept = say.T("%s\n\n截至 %s", answer, now.Format("01-02 15:04"))
		if req.feishuRoute == nil {
			answer = kept
		}
	}
	if req.ThreadID == "" {
		var err error
		if req.ThreadID, err = progressThread(ctx, h, req, owner); err != nil {
			return SendResult{}, err
		}
	}
	res, err := h.receipt(ctx, req, mid, kept)
	res.RouteAction, res.StatusText = "status_reply", answer
	return res, err
}

// progressThread keeps what the owner asked that belongs to no conversation, in
// one for all entries. Of anybody else it keeps a day, apart for each channel.
func progressThread(ctx context.Context, h *Hub, req SendRequest, owner bool) (domain.ThreadID, error) {
	now := h.now().Local()
	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		return "", err
	}
	chat, from := domain.Chat{Channel: "web", ExternalChatID: progressChat, AgentID: ag.ID, PersonaID: per.ID}, store.ByOwner
	title := say.T("问进度")
	if !owner {
		from = store.ByOther
		chat.Channel, chat.ExternalChatID = cmp.Or(req.Channel, "cli"), progressChat+":unverified"
		title = say.T("问进度 · %s", now.Format("01-02"))
	}
	if chat, err = h.store.UpsertChat(ctx, chat); err != nil {
		return "", err
	}
	id, err := h.store.AnswersThread(ctx, domain.Thread{
		ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, Title: title,
		Status: "completed", SlotState: domain.SlotReleased, CreatedAt: now, UpdatedAt: now,
	}, from)
	if err == nil && owner {
		// Progress and stop receipts can share a thread for days before the
		// first turn. A later receipt must not change its original tier.
		_, err = h.store.Writer().ExecContext(ctx, "INSERT OR IGNORE INTO system_state(key,value) VALUES(?,?)", tierKey(id), h.initialTier(ctx, req))
	}
	return id, err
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
				rows = append(rows, fmt.Sprintf("- %s · %s", plainLabel(feishu.CleanThreadTitle(th.Title), 32), state))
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
