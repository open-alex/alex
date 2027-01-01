package feishu

import (
	"errors"
	"time"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
)

// KnownFor is how long Feishu takes a message that comes again under the same number
// for the one it has: https://open.feishu.cn/document/server-docs/im-v1/message/reply
const KnownFor = time.Hour

// unanswered is a request that Feishu has not answered.
type unanswered struct{ error }

func (e unanswered) Unwrap() error { return e.error }

// partly is an answer of several messages that got there only up to one of them.
type partly struct{ error }

func (e partly) Unwrap() error { return e.error }

// harmless is a failure of what may be done again at any time.
type harmless struct{ error }

func (e harmless) Unwrap() error { return e.error }

// Harmless marks how changing a card failed: done twice it is the same card.
func Harmless(err error) error {
	if err == nil {
		return nil
	}
	return harmless{err}
}

// Outage reports whether the same request may do later what it did not do now: Feishu
// was not reached, had too much to do or was at fault itself. It has turned nothing down.
func Outage(err error) bool {
	var api *APIError
	if errors.As(err, &api) {
		return api.StatusCode >= 500 || IsRetryableError(err) || api.Code == 230049
	}
	// A bot that was switched off asks nothing, and a code without a request is about the app.
	return errors.As(err, new(unanswered)) && !errors.Is(err, ErrBotOff) && !errors.As(err, new(larkcore.CodeError))
}

// MayHaveArrived reports whether a failed send can have reached the owner all the same.
func MayHaveArrived(err error) bool {
	var api *APIError
	var token larkcore.CodeError
	var dial *larkcore.DialFailedError
	if errors.As(err, new(partly)) {
		return true
	}
	if errors.As(err, new(harmless)) {
		return false
	}
	if errors.As(err, &api) {
		return api.StatusCode >= 500 || api.Code == 230049 // "the message is being sent"
	}
	return !errors.As(err, &token) && !errors.As(err, &dial)
}
