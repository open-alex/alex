package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestActionableExecutorFailures(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`[error: protocol_error] API Error: 400 {"error":{"message":"At least one of the image dimensions exceed max allowed size for many-image requests: 2000 pixels"}}`, "图片"},
		{`[error: protocol_error] API Error: 400 {"error":{"code":"image_too_large","message":"bad input"}} (400)`, "图片"},
		{`[error: image_too_large] rejected`, "图片"},
		{`[error: protocol_error] 图片尺寸超限`, "图片"},
		{`[error: request_too_large] image exceeds 5 MB maximum`, "图片"},
		{`[error: protocol_error] unexpected status 404 Not Found: https://example.invalid/v1/responses request id: test`, "地址"},
		{`[error: protocol_error] {"error":{"message":"bad input"}}`, "请求"},
	} {
		s := whyStopped("", tc.raw, time.Now())
		if s.FreshSession != (tc.want == "图片") || !strings.Contains(s.Why, tc.want) || s.Open || !s.ChangeInput || s.Detail == "" || s.Next == "" || strings.Contains(s.Next, "继续") {
			t.Errorf("%+v", s)
		}
	}
}

func TestRejectedImageIsNotResumed(t *testing.T) {
	h, device := ownerDesk(t)
	first := chat(t, h, "核对截图", nil)
	cmd := device.dispatched(1)
	device.fails(cmd, domain.ErrProtocol, `API Error: 400 {"error":{"message":"image exceeds 2000 pixel maximum for multi-image requests"}}`)
	waitForCondition(t, 5*time.Second, func() bool {
		why, err := givenUp(t.Context(), h, first.SessionID)
		return err == nil && why != ""
	}, "the rejected native session to be retired")
}

func TestImageRecoveryRespectsFailureContext(t *testing.T) {
	for _, raw := range []string{
		`[error: auth_invalid] image exceeds 2000 pixels`,
		`[error: protocol_error] {"error":{"message":"bad input"},"request":{"text":"image exceeds 2000 pixels"}}`,
		`[error: image_too_large pending-copy] rejected`,
	} {
		if s := whyStopped("", raw, time.Now()); s.FreshSession {
			t.Errorf("unsafe recovery: %+v", s)
		}
	}
}
