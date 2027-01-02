package hub

import (
	"context"
	"net/url"

	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// messenger is the app that what came for the owner was said in. The page and the
// notices call it by its name, and know nothing else of where a message is from.
type messenger struct {
	ID, Name string
}

func messengerOf(s store.PersonalSource) messenger {
	switch s.Binding.Provider {
	case "openlark", "larkagentx":
		return messenger{"feishu", say.T("飞书")}
	}
	return messenger{s.Binding.Provider, s.Binding.Name}
}

// chatLink opens a conversation in its app, and is empty when it has no address.
func chatLink(s store.PersonalSource, r store.PersonalRecord) string {
	if r.ChatOpen != "" && messengerOf(s).ID == "feishu" {
		return "https://applink.feishu.cn/client/chat/open?openChatId=" + url.QueryEscape(r.ChatOpen)
	}
	return ""
}

// hasMessages tells whether anything is attached that messages for the owner come
// from. Without it there is no page for them in the menu.
func hasMessages(ctx context.Context, h *Hub) bool {
	if h.vault == nil {
		return false
	}
	list, err := h.vault.PersonalSources(ctx)
	if err != nil {
		return false
	}
	for _, s := range list {
		if s.Binding.LiveOnly {
			return true
		}
	}
	return false
}

// matterView is a matter with the way to where it was said.
type matterView struct {
	store.PersonalMatter
	App  messenger
	Link string `json:",omitempty"`
}

type sourceView struct {
	store.PersonalSource
	App messenger
}

func viewMatters(s store.PersonalSource, list []store.PersonalMatter) []matterView {
	out := make([]matterView, 0, len(list))
	for _, m := range list {
		out = append(out, matterView{m, messengerOf(s), chatLink(s, m.Messages[len(m.Messages)-1])})
	}
	return out
}

// answerLayout is how he arranged the pages, and whether there is one for messages.
type answerLayout struct {
	pageLayout
	Messages bool `json:"messages,omitempty"`
}
