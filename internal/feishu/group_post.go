package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/say"
)

// This is the only way into a group. It takes a decide.Cleared and nothing else:
// no text, no card and nothing that was posted before to be changed. Everything
// else that sends to Feishu refuses a group, and TestOnlyOneWayIntoAGroup is red
// if another way is added.

var ErrForAGroup = errors.New("only what was cleared for a group may go there, see postToGroup")

// Private is for everything else that sends or changes a message. What is not
// known to go to one person alone is taken for a group.
func (t ReplyTarget) Private() error {
	if t.ChatType != "p2p" {
		return ErrForAGroup
	}
	return nil
}

// GroupPlace is where in a group something goes.
type GroupPlace struct {
	Bot     string
	Chat    string
	Topic   string // what a conversation there began with
	Under   string // the message it answers. Without one it is for everybody there
	InTopic bool   // of a group that has topics
}

// Room is what a text is cleared for.
func (p GroupPlace) Room() string { return p.Bot + "|" + p.Chat + "|" + p.Topic }

// A mention that somebody talked the model into would ring at everybody's desk.
var groupMention = regexp.MustCompile(`(?i)<(\s*/?\s*at\b)`)

// words is what of a text may stand there. It mentions nobody.
func (p GroupPlace) words(text decide.Cleared) string {
	return groupMention.ReplaceAllString(text.In(p.Room()), "＜$1")
}

// GroupPost is the number of what stands in a group. It is no string, since
// whatever takes one of those could change the post without a check.
type GroupPost string

type groupPoster interface {
	// PostGroup posts once however often it is called with the same key. whom is
	// mentioned, if it is not empty.
	PostGroup(ctx context.Context, at GroupPlace, text decide.Cleared, whom, key string) (GroupPost, error)
}

var ErrNotCleared = errors.New("this was not cleared for the group")

// PostToGroup does not give up at the first hitch of the network.
func PostToGroup(ctx context.Context, client Client, at GroupPlace, text decide.Cleared, whom, key string) (post GroupPost, err error) {
	poster, ok := client.(groupPoster)
	if !ok {
		return "", say.Errorf("机器人没有连上")
	}
	if strings.TrimSpace(text.In(at.Room())) == "" {
		return "", ErrNotCleared
	}
	for wait := time.Second; ; wait *= 2 {
		if post, err = poster.PostGroup(ctx, at, text, whom, key); err == nil || IsPermDeniedError(err) || wait > 8*time.Second {
			return post, err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(wait):
		}
	}
}

func (c *OpenLarkClient) PostGroup(ctx context.Context, at GroupPlace, text decide.Cleared, whom, key string) (GroupPost, error) {
	words := at.words(text)
	if strings.TrimSpace(words) == "" {
		return "", ErrNotCleared
	}
	kind, parts := "interactive", []string{}
	if whom != "" {
		raw, _ := json.Marshal(map[string]string{"text": fmt.Sprintf(`<at user_id=%q></at> %s`, whom, words)})
		kind, parts = "text", append(parts, string(raw))
	} else {
		for _, card := range BuildReplyCards(ReplyCardInput{Markdown: words, ChatType: "group"}, CardLinkOptions{Brand: c.brand}) {
			raw, err := CardJSON(card)
			if err != nil {
				return "", err
			}
			parts = append(parts, raw)
		}
	}
	var first GroupPost
	for i, part := range parts {
		var id string
		var err error
		if uuid := normalizeFeishuUUID(fmt.Sprint(key, ":", i)); at.Under != "" {
			id, err = c.replyMessageWithRetry(ctx, at.Under, kind, part, uuid, at.InTopic)
		} else {
			id, err = c.createMessageWithRetry(ctx, "chat_id", at.Chat, kind, part, uuid)
		}
		if err != nil {
			return first, err
		}
		if i == 0 {
			first = GroupPost(id)
		}
	}
	return first, nil
}

func (c *HTTPClient) PostGroup(ctx context.Context, at GroupPlace, text decide.Cleared, whom, _ string) (GroupPost, error) {
	return "", c.sendText(ctx, at.Chat, at.Under, Called(whom)+at.words(text))
}

func (c *LarkCLIClient) PostGroup(ctx context.Context, at GroupPlace, text decide.Cleared, whom, _ string) (GroupPost, error) {
	return "", c.sendText(ctx, at.Chat, at.Under, Called(whom)+at.words(text))
}

func Called(whom string) string {
	if whom == "" {
		return ""
	}
	return fmt.Sprintf(`<at user_id=%q></at> `, whom)
}
