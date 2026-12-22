package hub

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/open-alex/alex/internal/domain"
)

// One clause that asks how things stand and says nothing else. The group is
// the question itself; the rest is how people lead into it. "那个" may stand for
// the work, but not before a noun: "这个状态是什么" asks about the code.
var progressClause = regexp.MustCompile(`^(?:你好|您好|hi|hello|嗨|alex|在吗|辛苦了?|谢谢|请问?|麻烦|帮我|[给来]个|[给发]我|我?想(?:知道|了解)?|那么?|再|先|(?:看|说|查|问|讲|报|汇报|同步|告诉我)(?:一?下|看|说)?)*` +
	`((?:你|[这那]边|现在|目前|当前|最新|最近|昨天|昨晚|今天|今早|早上|上午|中午|下午|晚上|刚才|刚刚|整体|总体|全部|所有|手头|(?:[这那]个)?(?:任务|事项|工作|项目)|活儿?|的|都)*(?:` + strings.Join([]string{
	`(?:有没有|有)?(?:什么|啥|新的?)*(?:进度|进展|状态|status)(?:是|都)?(?:怎么样|怎样|咋样|如何|顺利|什么|到哪(?:一?步|里|儿)?)?`,
	`(?:进度|进展)(?:更新|汇报|同步|报|说|讲|发)一?下`,
	`(?:[这那][个件](?:事情?|活儿?)?)?(?:(?:(?:进行|做|干|跑|弄)得)?(?:怎么样|咋样)了|(?:进行|做|干|跑|弄)到哪(?:一?步|里|儿)?了|(?:跑完|好)了(?:吗|么|没有?)|跑完没有?|还在跑)`,
	`正?在(?:做|干|忙|跑)(?:些)?(?:什么|啥)(?:任务|事项|事情?)?`,
	`(?:还有|有)?哪些(?:任务|事项|工作|事情?)?(?:已经|还|是|正)*(?:做完?了|完成了|没做完?|没完成|没跑完|在做|在跑)`,
	`还有哪些(?:任务|事项|工作|事情?)`,
	`(?:有没有|有?哪些|有?什么)(?:在|需要|要)*等?我(?:来)?(?:处理|批准|审批|确认|决定|拍板|看|做)?的?(?:任务|事项|事情?)?`,
}, "|") + `))?(?:了|的|吗|么|呢|啊|呀|吧|嘛|没|没有)*$`)

// asksProgress is true only if every clause asks for progress. Anything else in
// the sentence makes it work for the model.
func asksProgress(text string) bool {
	asked := false
	for _, clause := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return unicode.IsPunct(r) || unicode.IsSymbol(r) }) {
		m := progressClause.FindStringSubmatch(strings.Join(strings.Fields(clause), ""))
		if m == nil {
			return false
		}
		asked = asked || m[1] != ""
	}
	return asked
}

// asksOverallProgress leaves "好了吗" to the conversation it is said in, whose
// model knows. Alex answers there only if the question names the whole, if no
// model ever worked in it, or if all work was handed over in it.
func asksOverallProgress(ctx context.Context, h *Hub, req SendRequest) bool {
	text := strings.TrimSpace(req.Prompt)
	if len(req.AssetIDs) != 0 || !asksProgress(text) {
		return false
	}
	if req.ThreadID == "" || slices.ContainsFunc(overallProgress, func(phrase string) bool { return strings.Contains(text, phrase) }) {
		return true
	}
	if _, err := h.store.GetLatestSessionByThread(ctx, req.ThreadID); errors.Is(err, sql.ErrNoRows) {
		return true
	}
	covered, err := h.coverageReport(ctx, req.ThreadID)
	return err == nil && covered != ""
}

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
