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
		{`[error: request_too_large] image exceeds 5 MB maximum`, "图片"},
		{`[error: protocol_error] unexpected status 404 Not Found: https://example.invalid/v1/responses request id: test`, "地址"},
		{`[error: protocol_error] {"error":{"message":"bad input"}}`, "请求"},
	} {
		s := whyStopped("", tc.raw, time.Now())
		if !strings.Contains(s.Why, tc.want) || s.Open || !s.ChangeInput || s.Detail == "" || s.Next == "" || strings.Contains(s.Next, "继续") {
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
