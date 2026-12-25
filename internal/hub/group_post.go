package hub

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

var errForAGroup = errors.New("only what was cleared for a group may go there, see postToGroup")

// private is for everything else that sends or changes a message. What is not
// known to go to one person alone is taken for a group.
func (t FeishuReplyTarget) private() error {
	if t.ChatType != "p2p" {
		return errForAGroup
	}
	return nil
}

// groupPlace is where in a group something goes.
type groupPlace struct {
	Bot     string
	Chat    string
	Topic   string // what a conversation there began with
	Under   string // the message it answers. Without one it is for everybody there
	InTopic bool   // of a group that has topics
}

// room is what a text is cleared for.
func (p groupPlace) room() string { return p.Bot + "|" + p.Chat + "|" + p.Topic }

// A mention that somebody talked the model into would ring at everybody's desk.
var groupMention = regexp.MustCompile(`(?i)<(\s*/?\s*at\b)`)

// words is what of a text may stand there. It mentions nobody.
func (p groupPlace) words(text decide.Cleared) string {
	return groupMention.ReplaceAllString(text.In(p.room()), "＜$1")
}

// groupPost is the number of what stands in a group. It is no string, since
// whatever takes one of those could change the post without a check.
type groupPost string

type groupPoster interface {
	// postGroup posts once however often it is called with the same key. whom is
	// mentioned, if it is not empty.
	postGroup(ctx context.Context, at groupPlace, text decide.Cleared, whom, key string) (groupPost, error)
}

var errNotCleared = errors.New("this was not cleared for the group")

// postToGroup does not give up at the first hitch of the network.
func postToGroup(ctx context.Context, client FeishuClient, at groupPlace, text decide.Cleared, whom, key string) (post groupPost, err error) {
	poster, ok := client.(groupPoster)
	if !ok {
		return "", say.Errorf("机器人没有连上")
	}
	if strings.TrimSpace(text.In(at.room())) == "" {
		return "", errNotCleared
	}
	for wait := time.Second; ; wait *= 2 {
		if post, err = poster.postGroup(ctx, at, text, whom, key); err == nil || isFeishuPermDeniedError(err) || wait > 8*time.Second {
			return post, err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(wait):
		}
	}
}

func (c *OpenLarkFeishuClient) postGroup(ctx context.Context, at groupPlace, text decide.Cleared, whom, key string) (groupPost, error) {
	words := at.words(text)
	if strings.TrimSpace(words) == "" {
		return "", errNotCleared
	}
	kind, parts := "interactive", []string{}
	if whom != "" {
		raw, _ := json.Marshal(map[string]string{"text": fmt.Sprintf(`<at user_id=%q></at> %s`, whom, words)})
		kind, parts = "text", append(parts, string(raw))
	} else {
		for _, card := range BuildFeishuReplyCards(FeishuReplyCardInput{Markdown: words, ChatType: "group"}, FeishuCardLinkOptions{Brand: c.brand}) {
			raw, err := FeishuCardJSON(card)
			if err != nil {
				return "", err
			}
			parts = append(parts, raw)
		}
	}
	var first groupPost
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
			first = groupPost(id)
		}
	}
	return first, nil
}

func (c *HTTPFeishuClient) postGroup(ctx context.Context, at groupPlace, text decide.Cleared, whom, _ string) (groupPost, error) {
	return "", c.sendText(ctx, at.Chat, at.Under, called(whom)+at.words(text))
}

func (c *LarkCLIClient) postGroup(ctx context.Context, at groupPlace, text decide.Cleared, whom, _ string) (groupPost, error) {
	return "", c.sendText(ctx, at.Chat, at.Under, called(whom)+at.words(text))
}

func called(whom string) string {
	if whom == "" {
		return ""
	}
	return fmt.Sprintf(`<at user_id=%q></at> `, whom)
}
