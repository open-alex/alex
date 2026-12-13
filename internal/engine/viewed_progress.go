package engine

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// Only a standalone, referential question can use navigation context. Mixed
// requests, explicit names and instructions keep the normal dispatch path.
var progressReference = regexp.MustCompile(
	`^(?:请问|想问下|想问一下)?(?:刚才|刚刚|现在|这|那|上次|之前)(?:这|那)?(?:个|件|份|项|条)?(?:的)?` +
		`([\p{L}\p{N} ]{0,20}?)` +
		`(?:有进展(?:了)?吗|进度(?:如何|怎么样|呢)|(?:改|做|写|处理|进展|准备|跑|修)?(?:得)?怎么样了|` +
		`(?:做|跑|改|修|处理|进行)到哪(?:里|一步)?了?|(?:做|跑|改|修|处理)?(?:完|好)了?吗|还在(?:做|跑|处理)吗|什么情况了?)[？?。！!]*$`,
)

func (s *Service) viewedProgress(ctx context.Context, scope domain.AuthScope, main domain.Thread, in SendFrontDeskInput, prompt string) (FrontDeskResult, bool, error) {
	if in.ViewedTurnID == "" || in.TargetThreadID != "" || in.ProjectID != "" || len(in.RepoIDs) > 0 || in.Workdir != "" || in.RepoDir != "" {
		return FrontDeskResult{}, false, nil
	}
	m := progressReference.FindStringSubmatch(prompt)
	if m == nil {
		return FrontDeskResult{}, false, nil
	}
	turn, err := s.store.Threads().GetTurn(ctx, scope, in.ViewedTurnID)
	if errors.Is(err, domain.ErrNotFound) {
		return FrontDeskResult{}, false, nil
	}
	if err != nil {
		return FrontDeskResult{}, false, err
	}
	if turn.ActiveRunID == "" || turn.Origin != "web" || turn.SourceChannel != "web" || turn.SourceActor != "" {
		return FrontDeskResult{}, false, nil
	}
	th, err := s.frontDeskTarget(ctx, scope, main, turn.ThreadID)
	if errors.Is(err, domain.ErrNotFound) {
		return FrontDeskResult{}, false, nil
	}
	if err != nil {
		return FrontDeskResult{}, false, err
	}
	if th.State != domain.ThreadStateOpen || th.Kind != domain.ThreadKindTopic || th.OriginMaskID != "" || th.SourceActor != "" || (th.SourceChannel != "web" && th.SourceChannel != "frontdesk") {
		return FrontDeskResult{}, false, nil
	}
	// A pointer alone must not override a different subject, even for a read.
	subject := strings.TrimSpace(m[1])
	if subject != "" && !strings.Contains(th.Title, subject) && !strings.Contains(turn.UserText, subject) {
		return FrontDeskResult{}, false, nil
	}
	run, err := s.store.Runs().GetRun(ctx, scope, turn.ActiveRunID)
	if errors.Is(err, domain.ErrNotFound) {
		return FrontDeskResult{}, false, nil
	}
	if err != nil {
		return FrontDeskResult{}, false, err
	}
	if run.ThreadID != th.ID || run.TurnID != turn.ID {
		return FrontDeskResult{}, false, nil
	}
	hints, err := s.store.Threads().ExecutionHints(ctx, scope, main.SpaceID, []string{run.ID})
	if err != nil {
		return FrontDeskResult{}, false, err
	}
	hint, ok := hints[run.ID]
	if !ok || hint.ThreadID != th.ID {
		return FrontDeskResult{}, false, nil
	}
	reply := progressReply(hint)
	group := "active"
	if domain.IsActiveRunState(domain.RunState(hint.State)) {
		group = "working"
	}
	if hint.State == string(domain.RunStateAwaitingApproval) {
		group = "needs_you"
	}
	ref := FrontDeskStreamRef{ThreadID: th.ID, Title: th.Title, StatusLine: reply, Group: group}
	meta := domain.TurnTriageMeta{Lane: domain.TriageLaneReadStatus, SpawnedThreadIDs: []string{th.ID}}
	saved, err := s.createFrontDeskReceiptTurn(ctx, scope, main.ID, prompt, reply, meta, s.now())
	if err != nil {
		return FrontDeskResult{}, true, err
	}
	return FrontDeskResult{Lane: meta.Lane, MainThreadID: main.ID, Turn: &saved, ReplyText: reply, RoutedStream: &ref, SpawnedStreams: []FrontDeskStreamRef{ref}}, true, nil
}

// Use the run that was on screen, not a previous answer or tool transcript.
func progressReply(h domain.ExecutionHint) string {
	switch domain.RunState(h.State) {
	case domain.RunStateQueued:
		return "你刚看的这项工作还在排队，尚未开始。"
	case domain.RunStateDispatching:
		return "正在等待执行设备确认接收，还没有结果。"
	case domain.RunStateAwaitingApproval:
		return "这项工作在等你确认。打开原对话就能查看要批准的操作。"
	case domain.RunStateOutcomeUnknown:
		return "还不能确认这一步的结果，正在等设备回传记录。先不用重复提交。"
	case domain.RunStateCancelling:
		return "正在停止，等待设备确认。"
	case domain.RunStateCanceled:
		return "这次执行已取消。"
	case domain.RunStateFailedFatal, domain.RunStateFailedTransient, domain.RunStateFailedQuota:
		return "这次执行失败了。原对话里已经收到的内容可能不完整。"
	case domain.RunStateSucceeded:
		return "你刚看的这一步已经执行完了，可以回原对话查看结果。"
	case domain.RunStateRunning:
		switch h.Activity {
		case "file_change":
			return "还在进行中，最近修改了文件。"
		case "run.artifact":
			return "已经有了可查看的文件，这一步还在进行中。"
		case "run.message":
			return "还在进行中，原对话里有新的进展说明。"
		case "command", "tool", "run.tool_call", "run.tool_result":
			return "还在处理，尚未收到最终结果。"
		}
		return "还在进行中，目前没有新的进展记录。"
	default:
		return "暂时无法确认进度，请查看原对话。"
	}
}
