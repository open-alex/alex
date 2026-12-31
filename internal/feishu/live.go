package feishu

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

const (
	LiveDebounceDelay = 350 * time.Millisecond
	LiveTickInterval  = 5 * time.Second
)

type ApprovalCardRef struct {
	Mu              sync.Mutex
	Approval        domain.Approval
	OriginMessageID string
	MessageID       string
	Busy            bool                // being sent or updated; whoever does that also shows next
	Settled         bool                // shows an answer
	Next            *ApprovalResolution // what the card has to show from now on
	Client          RichClient
	Target          ReplyTarget
}

func InstantCards(client RichClient, target ReplyTarget, state TurnState, markdown string, buttons ...map[string]any) []map[string]any {
	webURL := ""
	if !target.Restricted && target.WebBaseURL != "" && target.ThreadID != "" {
		webURL = strings.TrimRight(target.WebBaseURL, "/") + "/c/" + target.ThreadID
	}
	return BuildReplyCards(ReplyCardInput{
		Markdown:   markdown,
		State:      state,
		WebURL:     webURL,
		ChatType:   target.ChatType,
		Visibility: target.Visibility,
		Buttons:    buttons,
	}, CardLinkOptions{
		WebBaseURL:   target.WebBaseURL,
		Brand:        client.Brand(),
		LinkOpenMode: target.LinkOpenMode,
	})
}

func CloneTurnSnapshot(s TurnCardSnapshot) TurnCardSnapshot {
	cp := s
	if len(s.Tools) > 0 {
		cp.Tools = append([]ToolStep(nil), s.Tools...)
	}
	if len(s.Thinking) > 0 {
		cp.Thinking = append([]string(nil), s.Thinking...)
	}
	return cp
}

// ShowNext updates a card until it shows the newest state. The caller has set busy.
func (ref *ApprovalCardRef) ShowNext(ctx context.Context) {
	for {
		ref.Mu.Lock()
		res := ref.Next
		ref.Next = nil
		if res == nil || ref.MessageID == "" {
			ref.Busy = false
			ref.Mu.Unlock()
			return
		}
		ref.Mu.Unlock()
		_ = ref.Client.PatchCard(ctx, ref.Target, ref.MessageID, BuildResolvedApprovalCard(*res, CardLinkOptions{
			WebBaseURL:   ref.Target.WebBaseURL,
			Brand:        ref.Client.Brand(),
			LinkOpenMode: ref.Target.LinkOpenMode,
		}))
	}
}
