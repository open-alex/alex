package hub

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// failureReason tells the owner in plain words why something was not done and
// what to do next. An error of ours was written for the owner and has to say
// both itself.
func failureReason(_ context.Context, _ *Hub, err error) string {
	reason, known := knownReason(err)
	if !known {
		reason = say.T("Alex 内部出错了（%s）。请再发一次，还不行就到网页看看", reason)
	}
	return say.T("%s。", strings.TrimRight(reason, "。."))
}

// knownReason tells whether the words it returns are for the owner.
func knownReason(err error) (string, bool) {
	reason := err.Error()
	var refused refusal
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
	case errors.Is(err, errNoAnswer):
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

// stopWords leaves a blank in next for how to open the conversation.
func stopWords(status, message string) (why, next, detail string) {
	if status == string(domain.SessionOutcomeUnknown) {
		return say.T("设备中途断开，原来的执行已经不在了"), say.T("%s核对做到了哪一步，再说「继续」"), ""
	}
	if message == "" {
		return say.T("没能交给设备执行"), say.T("确认设备在线，再%s重新说一遍"), ""
	}
	class, detail, _ := strings.Cut(message, "] ")
	why, next = say.T("执行程序中途退出"), say.T("%s说「继续」")
	switch domain.ErrorClass(strings.TrimPrefix(class, "[error: ")) {
	case domain.ErrRateLimit, domain.ErrQuotaExhaust:
		why, next = say.T("模型限流，或额度用完了"), say.T("等额度恢复后%s说「继续」，或者换个模型")
	case domain.ErrAuthInvalid:
		why, next = say.T("模型账号的登录失效了"), say.T("在这台设备上重新登录，再%s说「继续」")
	case domain.ErrAPI5xx:
		why, next = say.T("模型服务出错"), say.T("过一会儿%s说「继续」")
	case domain.ErrNoWorkdir:
		why, next = say.T("设备上没有要用的目录"), say.T("%s核对一下目录，再重新说一遍")
	case domain.ErrTimeout:
		why = say.T("太久没有回应，已经停下")
	case domain.ErrPolicyBlocked:
		why, next = say.T("这一步没有得到允许"), say.T("%s看看要不要换个做法")
	}
	return why, next, feishuTruncatePlain(store.RedactAndBoundPreview(detail, 400), 160)
}
