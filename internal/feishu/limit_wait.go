package feishu

import "github.com/open-alex/alex/internal/say"

// CallOffLimit is the button for it in Feishu.
const CallOffLimit = "no_need"

func LimitButtons(snap TurnCardSnapshot) []map[string]any {
	if snap.State != TurnStateResting || snap.Limit == "" || snap.Restricted {
		return nil
	}
	return []map[string]any{{
		"tag": "button", "text": map[string]any{"tag": "plain_text", "content": say.T("不用了")}, "type": "default", "size": "small", "margin": "0px",
		"behaviors": []map[string]any{{"type": "callback", "value": map[string]any{"action": CallOffLimit, "thread_id": snap.ThreadID, "turn": snap.Limit}}},
	}}
}
