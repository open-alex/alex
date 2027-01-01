package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// failureReason tells the owner in plain words why something was not done and
// what to do next. An error of ours was written for the owner and has to say
// both itself.
func failureReason(_ context.Context, _ *Hub, err error) string {
	reason, known := knownReason(err)
	if !known {
		reason = say.T("Alex 内部出错了（%s）。请再发一次，还不行就到网页看看", protocol.ScrubReport(reason))
	}
	return say.T("%s。", strings.TrimRight(reason, "。."))
}

// knownReason tells whether the words it returns are for the owner.
func knownReason(err error) (string, bool) {
	reason := err.Error()
	var refused feishu.RefusalError
	var none unfit
	var remote *protocol.WireError
	switch {
	case errors.Is(err, context.Canceled):
		return say.T("处理到一半被打断了。请再发一次"), true
	case errors.As(err, &none):
		return none.why, true
	case errors.Is(err, ErrNoCapable):
		return say.T("现在没有在线的设备能做这件事。换个条件再发一次"), true
	case errors.Is(err, errNodeOffline):
		return say.T("设备刚刚断开了。等它重新连上后再发一次"), true
	case errors.Is(err, errNoReply):
		return say.T("设备没有回应。过一会儿再发一次"), true
	case say.Ours(err) || errors.As(err, &refused) || errors.As(err, &remote) && remote.Ours:
		return reason, true
	}
	// A device from before 2026-12-23 cannot say whose words it sends, only that they are Chinese.
	return reason, strings.ContainsFunc(reason, func(r rune) bool { return unicode.Is(unicode.Han, r) })
}

// inWords leaves the code for programs out of what the owner reads.
func inWords(err error) string {
	var none unfit
	if errors.As(err, &none) {
		return none.why
	}
	return err.Error()
}

// notSent answers a message no device could take. Our page shows the answer to
// the owner as it is, other callers check the code in it.
func notSent(h *Hub, r *http.Request, err error) string {
	if r.Header.Get("X-Alex-Web") == "1" && (errors.Is(err, ErrNoCapable) || errors.Is(err, errNodeOffline)) {
		return failureReason(r.Context(), h, err)
	}
	return err.Error()
}

// trouble is what a broken turn leaves in its conversation: what kind it was,
// when a used up quota is back, and the executor's own words.
type trouble struct {
	class       domain.ErrorClass
	resets      int64
	report      string
	copyPending bool
}

func (t trouble) String() string {
	tag := "[error"
	if t.class != "" {
		tag += ": " + string(t.class)
		if t.resets != 0 {
			tag += fmt.Sprintf(" resets=%d", t.resets)
		}
	}
	if t.copyPending {
		tag += " pending-copy"
	}
	return tag + "] " + t.report
}

// fitToShow takes out what the owner's screen must not show. Where the device
// itself says which directory it could not use, that stays as it is.
func fitToShow(class domain.ErrorClass, report string) string {
	switch class {
	case domain.ErrNotReady, domain.ErrPolicyBlocked, domain.ErrNoWorkdir:
		return protocol.Scrub(report)
	}
	return protocol.ScrubReport(report)
}

func readTrouble(message string) (t trouble, ok bool) {
	tag, report, ok := strings.Cut(message, "]")
	if !ok || !strings.HasPrefix(tag, "[error") {
		return trouble{report: message}, false
	}
	_, _ = fmt.Sscanf(tag, "[error: %s resets=%d", &t.class, &t.resets)
	t.copyPending = strings.HasSuffix(tag, " pending-copy")
	t.report = strings.TrimSpace(report)
	return t, true
}

// stopping tells the owner why work ended early and what to do next, in which
// there is a blank for how to open the conversation. Open says that only the
// detail tells what happened, so it must not be folded away.
type stopping struct {
	Why          string `json:"why"`
	Next         string `json:"next"`
	Detail       string `json:"detail"`
	Open         bool   `json:"open,omitempty"`
	ChangeInput  bool   `json:"change_input,omitempty"`  // repeating the same input cannot help
	FreshSession bool   `json:"fresh_session,omitempty"` // only the summary, without the rejected pictures
	SignIn       bool   `json:"sign_in,omitempty"`       // going on fails again until someone has signed in on the device
	SignInAt     string `json:"sign_in_at,omitempty"`    // the device and the executor, which the page leaves out of its other warnings
	Wait         string `json:"wait,omitempty"`          // the turn that goes on by itself when its quota is back, unless he calls that off
}

// Older devices report provider errors as protocol_error, sometimes with a
// JSON body and the HTTP status appended by the adapter.
var (
	machineReport   = regexp.MustCompile(`(?i)\{\s*"|https?://|\brequest[ _-]?id[ :=]`)
	imageLimit      = regexp.MustCompile(`(?i)\bimage(s)?\b[^\n]{0,180}(?:exceed|too (?:large|big|wide|tall)|maximum (?:size|dimension)|must be (?:less|under)|larger than)|(?:exceed|too large)[^\n]{0,80}image dimension|图片(?:尺寸|大小)?(?:超限|过大|超过限制)`)
	missingEndpoint = regexp.MustCompile(`(?i)(?:^(?:api error: *|http *)?|status(?: code)?[ :=]+)404\b|\b404 not found\b|\([^()]*\b404\)$`)
)

// Older adapters can prefix the provider body with an HTTP status and append
// their own code. Read the provider fields first, then its message alone.
func rejectedImage(class domain.ErrorClass, report string) bool {
	switch class {
	case domain.ErrImageTooLarge, "image_dimensions_exceeded":
		return true
	case domain.ErrProtocol, domain.ErrTooLarge, "":
	default:
		return false
	}
	if start := strings.IndexByte(report, '{'); start >= 0 {
		type problem struct{ Type, Code, Message string }
		var body struct {
			problem
			Error *problem
		}
		if json.NewDecoder(strings.NewReader(report[start:])).Decode(&body) == nil {
			detail := body.problem
			if body.Error != nil {
				detail = *body.Error
			}
			for _, code := range []string{detail.Type, detail.Code} {
				switch code {
				case "image_too_large", "image_dimensions_exceeded":
					return true
				}
			}
			report = detail.Message
		}
	}
	return imageLimit.MatchString(report)
}

func whyStopped(status, message string, now time.Time) stopping {
	if status == string(domain.SessionOutcomeUnknown) {
		return stopping{Why: say.T("设备中途断开，原来的执行已经不在了"), Next: say.T("%s核对做到了哪一步，再说「继续」")}
	}
	if message == "" {
		return stopping{Why: say.T("没能交给设备执行"), Next: say.T("确认设备在线，再%s重新说一遍")}
	}
	t, _ := readTrouble(message)
	detail := fitToShow(t.class, t.report)
	s := stopping{Next: say.T("%s说「继续」"), Detail: feishu.TruncatePlain(detail, 160)}
	switch t.class {
	case domain.ErrRateLimit:
		s.Why, s.Next = say.T("模型限流，或额度用完了"), say.T("等额度恢复后%s说「继续」，或者换个模型")
	case domain.ErrQuotaExhaust:
		s.Why, s.Next = say.T("额度用完了"), say.T("等额度恢复后%s说「继续」，或者换个模型")
		if back := time.Unix(t.resets, 0); back.After(now) {
			s.Why = say.T("额度用完了，约 %s 恢复", clock(now, back))
		} else if t.resets != 0 {
			s.Why, s.Next = say.T("额度用完了，现在应该已经恢复"), say.T("%s说「继续」")
		}
	case domain.ErrNoCredit:
		s.Why, s.Next = say.T("账户余额不足"), say.T("先充值，再%s说「继续」，或者换个模型")
	case domain.ErrAuthInvalid:
		s.Why, s.Next, s.SignIn = say.T("模型账号的登录失效了"), say.T("到执行它的设备上重新登录，再%s说「继续」"), true
	case domain.ErrModel:
		s.Why, s.Next = say.T("这个模型现在用不了"), say.T("%s换个模型，再说「继续」")
	case domain.ErrTooLarge:
		s.FreshSession = !t.copyPending
		s.Why, s.Next = say.T("这段会话太大，模型收不下了，多半是截图攒多了"), say.T("%s说「继续」，会换新会话，带上最近的进展接着做")
	case domain.ErrAPI5xx:
		s.Why, s.Next = say.T("模型服务出错"), say.T("过一会儿%s说「继续」")
	case domain.ErrUnreachable:
		s.Why, s.Next = say.T("一直连不上模型"), say.T("检查那台设备的网络，再%s说「继续」，或者换个模型")
	case domain.ErrNotRun:
		s.Why, s.Next = say.T("设备上没能启动执行器"), say.T("看看设备上装了没有，再%s说「继续」")
	case domain.ErrNoWorkdir:
		s.Why, s.Next = say.T("设备上没有要用的目录"), say.T("%s核对一下目录，再重新说一遍")
	case domain.ErrNotReady:
		s.Why, s.Next, s.Open = say.T("设备上没准备好，还没开始做"), say.T("%s看看原因，再说「继续」"), true
	case domain.ErrTimeout:
		s.Why = say.T("太久没有回应，已经停下")
	case domain.ErrPolicyBlocked:
		s.Why, s.Next, s.Open = say.T("这一步没有得到允许"), say.T("%s看看要不要换个做法"), true
	default:
		s.Why, s.Open = say.T("执行器报了错"), true
		switch {
		case missingEndpoint.MatchString(t.report):
			s.Why, s.Next = say.T("找不到模型服务地址"), say.T("%s换个模型，或检查服务地址后重发")
			s.ChangeInput = true
		case machineReport.MatchString(t.report):
			s.Why, s.Next = say.T("模型服务没有接受这次请求"), say.T("%s查看原因，调整输入或换个模型后重发")
			s.ChangeInput = true
		}
	}
	if rejectedImage(t.class, t.report) {
		s.Why, s.Next = say.T("图片太大，模型收不下"), say.T("%s换新会话，带上摘要接着做，不带之前的图片。还需要图片时，请缩小后重发")
		s.ChangeInput, s.FreshSession = true, !t.copyPending
	}
	if s.ChangeInput || machineReport.MatchString(t.report) {
		s.Open = false
		s.Detail = detail
	}
	if t.copyPending {
		s.Next = copyRecovery()
	}
	return s
}

func copyRecovery() string {
	return say.T("%s核对原目录。尚未切换到副本，这一轮已暂停。请选择仓库并勾选「在副本里改」，再重发原要求")
}

// signInAt says which program has to be signed in to, and where.
func (s stopping) signInAt(ctx context.Context, h *Hub, id domain.SessionID) stopping {
	if !s.SignIn || id == "" {
		return s
	}
	sess, err := h.store.GetSession(ctx, id)
	if err != nil {
		return s
	}
	node, err := h.store.GetNode(ctx, sess.NodeID)
	if err != nil {
		return s
	}
	s.SignInAt = string(sess.NodeID) + " " + string(sess.Harness)
	if s.Why = say.T("%s 在「%s」上的登录失效了", feishu.FriendlyHarnessName(string(sess.Harness)), node.Name); s.Next != "" {
		s.Next = say.T("先在「%s」上登录好，再接着做", node.Name)
	}
	return s
}

// stopWords leaves a blank in next for how to open the conversation.
func stopWords(status, message string) (why, next, detail string) {
	s := whyStopped(status, message, time.Now())
	return s.Why, s.Next, s.Detail
}

// stopLine is the same in one paragraph for Feishu.
func stopLine(status, message string) string {
	return whyStopped(status, message, time.Now()).line()
}

func (s stopping) line() string {
	if s.Wait != "" {
		return say.T("%s。", s.Why)
	}
	text := say.T("没做完：%s。%s。", s.Why, fmt.Sprintf(s.Next, say.T("打开对话")))
	if s.Open && s.Detail != "" {
		text += "\n\n" + s.Detail
	}
	return text
}

// here is advice to someone who has the conversation open already. The English
// begins "%s and".
func here(next string) string {
	if next == "" {
		return ""
	}
	text := []rune(strings.TrimPrefix(strings.TrimLeft(fmt.Sprintf(next, ""), ", "), "and "))
	text[0] = unicode.ToUpper(text[0])
	return string(text)
}

// explainStops puts the failures among these messages into words for the page.
// Advice comes only with the one the conversation still stands at. "more" says
// that this is not the end of it: newer messages were left out, or it is still
// at work, for instance looking for an executor that can go on.
func explainStops(msgs []domain.Message, more bool) map[domain.MessageID]stopping {
	stops := map[domain.MessageID]stopping{}
	for i, m := range msgs {
		if _, broke := readTrouble(m.Content); m.SenderType != "system" || !broke {
			continue
		}
		s := whyStopped("", m.Content, time.Now())
		s.Next = here(s.Next)
		goesOn, in := more, m.SessionID
		for _, after := range msgs[i+1:] {
			goesOn = goesOn || after.SenderType != "system"
			in = cmp.Or(after.SessionID, in)
		}
		// Another session has it, unless Alex says further down that it has not.
		if goesOn || in != m.SessionID {
			s.Next = ""
		}
		stops[m.ID] = s
	}
	return stops
}
