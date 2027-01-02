package hub

import (
	"context"

	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// feishuApp is what is known of it where a source does not say so itself: the gateway,
// and one that has not been read since it can.
var feishuApp = larkarchive.App{ID: "feishu", Open: "https://applink.feishu.cn/client/chat/open?openChatId={chat}", Marks: []string{larkarchive.MarkToMe, larkarchive.MarkPrivate}}

// messengerOf is the app that what came for the owner was said in. The page and the
// notices call it by its name, and know nothing else of where a message is from.
func messengerOf(s store.PersonalSource) larkarchive.App {
	app := s.App
	if app.ID == "" {
		if s.Binding.Provider == "messages" {
			return larkarchive.App{ID: s.Binding.Provider, Name: s.Binding.Name}
		}
		app = feishuApp
	}
	if app.ID == feishuApp.ID {
		app.Name = say.T("飞书")
	}
	return app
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
	App  larkarchive.App
	Link string `json:",omitempty"`
}

type sourceView struct {
	store.PersonalSource
	App larkarchive.App
}

func viewMatters(s store.PersonalSource, list []store.PersonalMatter) []matterView {
	app, out := messengerOf(s), make([]matterView, 0, len(list))
	for _, m := range list {
		out = append(out, matterView{m, app, app.Link(m.Messages[len(m.Messages)-1].ChatOpen)})
	}
	return out
}

// answerLayout is how he arranged the pages, and whether there is one for messages.
type answerLayout struct {
	pageLayout
	Messages bool `json:"messages,omitempty"`
}
