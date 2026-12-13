package engine

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// Recognize a whole question about the user's work queue. A subject, quoted
// text, or any action clause leaves the normal routing decision intact.
var deskQuestion = regexp.MustCompile(`(?i)^(?:请问|请告诉我|帮我看看|看一下|查一下|我想知道)?(?:现在|目前|当前|眼下)?(?:总台|你|你们|alex|我们|我)?(?:现在|目前|当前)?(?:` +
	`(?:还在|正在|是不是在|是否在|在)(?:跑|执行|处理|运行|忙|做)(?:什么|啥|着|得怎么样|到哪了)?(?:吗|呢|么|呀|啊|了没|没有|没)?|` +
	`(?:还)?(?:有没有|有哪些|有几个|有多少|有|哪几件|几个|哪些|什么|多少)(?:什么|哪些|多少个|几个)?(?:任务|事项|事情|工作|会话|事)?(?:还在|正在|在|要我|需要我|等我|待我|等你|需要你)(?:处理|决定|审批|确认|验收|拍板|执行|工作|运行|跑|排队)(?:中|的|着|了)?(?:任务|事项|事情|工作|会话|事)?(?:吗|呢|么|啊)?|` +
	`(?:还有|有|有没有)?(?:多少个?|几个|哪些|什么)?(?:任务|事项|工作|会话)?(?:还)?(?:未结束|未完成|没完成|没做完|待办|待处理|待审批|待验收|在跑|在执行|进行中|执行中|排队中)(?:的)?(?:任务|事情|工作|事项|会话)?(?:有几个|有哪些|有多少|吗|呢|了)?|` +
	`(?:整体|全部|所有)?(?:工作|任务|事项|执行|运行)(?:进度|状态|情况|进展)(?:如何|怎么样|是什么|呢)?|` +
	`are you still working|what(?:'s| is) running|what needs my attention|any pending approvals)$`)

func queueQuestion(prompt string) bool {
	if len([]rune(prompt)) > 100 {
		return false
	}
	parts := strings.FieldsFunc(strings.ToLower(strings.TrimSpace(prompt)), func(r rune) bool { return strings.ContainsRune("，。？！、；,;?!\n", r) })
	if len(parts) == 0 {
		return false
	}
	for _, part := range parts {
		clause := strings.TrimSpace(part)
		if strings.HasPrefix(clause, "我") && !strings.HasSuffix(clause, "吗") && !strings.HasSuffix(clause, "么") && !strings.ContainsAny(prompt, "?？") {
			return false
		}
		if !deskQuestion.MatchString(clause) {
			return false
		}
		if !strings.ContainsAny(clause, "吗呢么啥何哪没几谁样什多") && !strings.Contains(clause, " ") && !strings.Contains(clause, "进度") && !strings.Contains(clause, "状态") && !strings.Contains(clause, "进展") {
			return false
		}
	}
	return true
}

type workload struct {
	running, open, external, needs, system int
	attention, other                       []string
}

func (w *workload) add(a domain.WorkspaceActivity, now time.Time) {
	phases := strings.Split(a.Phases, ",")
	has := func(state domain.RunState) bool { return slices.Contains(phases, string(state)) }
	busy := has(domain.RunStateRunning)
	needs := a.Approval || has(domain.RunStateAwaitingApproval) || has(domain.RunStateOutcomeUnknown) || a.State == "waiting_human" || a.State == "verifying" && a.Phases == ""
	if a.Background {
		if busy {
			w.system++
		}
		if !needs {
			return
		}
	} else {
		if a.State != "" && a.State != "done" && a.State != "canceled" {
			w.open++
		}
		if busy {
			w.running++
		}
		if a.State == "waiting_external" {
			w.external++
		}
	}
	title := strings.Join(strings.Fields(a.Title), " ")
	if a.Kind == "main" {
		title = "总台主对话"
	}
	var labels []string
	switch {
	case a.Approval || has(domain.RunStateAwaitingApproval) || a.State == "waiting_human":
		labels = append(labels, "等你确认")
	case a.State == "verifying" && a.Phases == "":
		labels = append(labels, "待验收")
	case a.State == "waiting_external":
		labels = append(labels, "等外部结果")
	case a.State == "active" && a.Phases == "" && a.Latest == "canceled":
		labels = append(labels, "上次执行已取消，事项仍未关闭")
	case a.State == "active" && a.Phases == "":
		labels = append(labels, "未结束，当前没有执行")
	case a.State == "intake" && a.Phases == "":
		labels = append(labels, "尚未启动")
	}
	if has(domain.RunStateOutcomeUnknown) {
		labels = append(labels, "结果待核对，等待设备回传")
	}
	if has(domain.RunStateCancelling) {
		labels = append(labels, "正在停止，等待回执")
	}
	if busy {
		labels = append(labels, "正在执行")
	}
	if has(domain.RunStateDispatching) {
		labels = append(labels, "正在派发")
	}
	if has(domain.RunStateQueued) || a.Queued {
		labels = append(labels, "已排队")
	}
	if a.LastUpdate > 0 {
		elapsed := now.Sub(time.Unix(0, a.LastUpdate))
		if elapsed >= domain.DefaultRunStallTimeout && (busy || has(domain.RunStateDispatching)) {
			needs = true
			labels = append(labels, "长时间无新进展，需核对")
		}
		labels = append(labels, fmt.Sprintf("最近更新 %d 分钟前", max(0, int(elapsed.Minutes()))))
	}
	if len(labels) == 0 {
		return
	}
	title = strings.NewReplacer("[", "［", "]", "］", "<", "＜", ">", "＞", "*", "＊", "`", "｀", "_", "＿").Replace(title)
	line := "- 《" + truncateRunes(title, 56) + "》" + strings.Join(labels, "，")
	if needs {
		w.needs++
		w.attention = append(w.attention, line)
	} else {
		w.other = append(w.other, line)
	}
}

func (s *Service) answerWorkload(ctx context.Context, scope domain.AuthScope, main domain.Thread, prompt string) (FrontDeskResult, error) {
	now := s.now()
	rows, err := s.store.Threads().WorkspaceActivity(ctx, scope, main.SpaceID, now)
	if err != nil {
		return FrontDeskResult{}, err
	}
	var w workload
	for _, a := range rows {
		w.add(a, now)
	}
	text := "当前没有正在执行的个人会话。"
	if w.running > 0 {
		text = fmt.Sprintf("当前有 %d 段会话正在执行。", w.running)
	}
	text += fmt.Sprintf("有 %d 件事项未结束，%d 段会话等你处理，%d 件在等外部结果。", w.open, w.needs, w.external)
	if w.system > 0 {
		text += fmt.Sprintf("另有 %d 段系统作业在运行。", w.system)
	}
	lines := slices.Concat(w.attention, w.other)
	if len(lines) > 0 {
		text += "\n\n" + strings.Join(lines[:min(8, len(lines))], "\n")
	}
	if len(lines) > 8 {
		text += "\n\n其余记录可在总台的工作动态里展开。"
	}
	timers, err := s.ListThreadTimers(ctx, scope, "")
	if err != nil {
		return FrontDeskResult{}, err
	}
	for _, timer := range timers {
		if timer.Timer.State == domain.TimerStatePaused || timer.Payload.SpaceID != main.SpaceID {
			continue
		}
		when := timer.Timer.FireAt.UTC()
		if loc, err := time.LoadLocation(timer.Payload.Timezone); err == nil && timer.Payload.Timezone != "" {
			when = when.In(loc)
		}
		text += "\n\n下一次跟进安排在 " + when.Format("01-02 15:04 MST") + "。"
		break
	}
	meta := domain.TurnTriageMeta{Lane: domain.TriageLaneReadStatus}
	turn, err := s.createFrontDeskReceiptTurn(ctx, scope, main.ID, prompt, text, meta, now)
	return FrontDeskResult{MainThreadID: main.ID, Lane: meta.Lane, Turn: &turn, ReplyText: text}, err
}
