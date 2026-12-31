package larkarchive

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

type checkpoint struct {
	DocAt                   int64
	DocIndex                int
	Seq                     uint64
	DocsAt, CalendarAt, Cut int64
	Chats                   []string
	NextChat, Before        string
	Started, Done           bool
}

// Start at a fixed change-stream boundary. Keep one bounded history page in
// the same commit as its cursor. Newer arrivals belong to the live stream.
func (g *gateway) history(ctx context.Context, s Config, c *checkpoint, p *Page) error {
	if c.Done || s.HistoryDays == 0 || c.Cut == 0 {
		return nil
	}
	if !c.Started && len(s.Chats) > 0 {
		c.Chats = append([]string{}, s.Chats...)
		c.Started = true
	}
	if len(c.Chats) == 0 {
		if c.Started && c.NextChat == "" {
			c.Done = true
			return nil
		}
		var chats struct {
			Items []struct{ ID string }
			Next  string `json:"next_cursor"`
		}
		params := map[string]any{"limit": 50}
		if c.NextChat != "" {
			params["cursor"] = c.NextChat
		}
		if g.call(ctx, "chats.list", params, &chats) != nil || chats.Next != "" && chats.Next == c.NextChat {
			return ErrSource
		}
		c.Started, c.NextChat = true, chats.Next
		for _, chat := range chats.Items {
			if chat.ID != "" {
				c.Chats = append(c.Chats, chat.ID)
			}
		}
	}
	for len(c.Chats) > 0 {
		id := c.Chats[0]
		if !s.Allows(Record{Kind: "message", Chat: id}) {
			c.Chats = c.Chats[1:]
			continue
		}
		params := map[string]any{"chat": id, "limit": 50}
		if c.Before != "" {
			params["before"] = c.Before
		}
		var result struct {
			Items []json.RawMessage
			Prev  string
		}
		if g.call(ctx, "messages.history", params, &result) != nil || result.Prev != "" && result.Prev == c.Before {
			return ErrSource
		}
		since := time.UnixMilli(c.Cut).AddDate(0, 0, -s.HistoryDays).UnixMilli()
		allOld := len(result.Items) > 0
		for _, raw := range result.Items {
			item := change{Kind: "message", Op: "history"}
			if json.Unmarshal(raw, &item.Message) != nil {
				return ErrSource
			}
			r, ok := item.record(s.Account)
			if !ok || r.Chat != id || r.At <= 0 {
				return ErrSource
			}
			if r.At >= since {
				allOld = false
				if r.At < c.Cut {
					p.Records = append(p.Records, r)
				}
			}
		}
		c.Before = result.Prev
		if allOld || c.Before == "" {
			c.Chats = c.Chats[1:]
			c.Before = ""
		}
		break
	}
	c.Done = len(c.Chats) == 0 && c.NextChat == ""
	p.More = !c.Done
	return nil
}

func (g *gateway) calendar(ctx context.Context, c *checkpoint, p *Page) error {
	now := time.Now()
	if c.Cut == 0 || now.Sub(time.UnixMilli(c.CalendarAt)) < time.Hour {
		return nil
	}
	var list struct {
		Events []json.RawMessage
		Failed []string `json:"failed_calendars"`
	}
	if g.call(ctx, "calendar.events.list", map[string]any{"start_ms": now.AddDate(0, 0, -7).UnixMilli(), "end_ms": now.AddDate(0, 0, 30).UnixMilli()}, &list) != nil {
		return ErrSource
	}
	if len(list.Failed) > 0 {
		p.Gap = true
	}
	for _, v := range list.Events {
		item := change{Kind: "calendar", At: now.UnixMilli()}
		if json.Unmarshal(v, &item.Event) != nil || item.Event == nil || item.Event.ID == "" {
			return ErrSource
		}
		item.Object = "event/" + item.Event.ID
		if item.Event.Occurrence != 0 {
			item.Object += fmt.Sprint("/", item.Event.Occurrence)
		}
		r, ok := item.record("")
		if !ok {
			return ErrSource
		}
		p.Records = append(p.Records, r)
	}
	c.CalendarAt = now.UnixMilli()
	return nil
}

// Recheck permission on each fetch. Missing proof of copy/export never
// makes a previously archived body available to a new reader.
func (g *gateway) document(ctx context.Context, s Config, c *checkpoint, p *Page) error {
	if len(s.DocIDs) == 0 || time.Since(time.UnixMilli(c.DocAt)) < 15*time.Minute {
		return nil
	}
	if c.DocIndex < 0 || c.DocIndex >= len(s.DocIDs) {
		return ErrSource
	}
	id := s.DocIDs[c.DocIndex]
	var meta struct{ Authority struct{ Copy, Export bool } }
	params := map[string]string{"kind": "docx", "token": id}
	r := Record{ID: id, Kind: "document", At: time.Now().UnixMilli()}
	if e := g.call(ctx, "docs.meta", params, &meta); e != nil {
		return e
	}
	if !meta.Authority.Copy || !meta.Authority.Export {
		r.Deleted = true
	} else {
		var doc struct {
			Title, Content, Token, Revision string
			Truncated                       bool
			Edited                          int64 `json:"edited_ms"`
		}
		if e := g.call(ctx, "docs.read", params, &doc); e != nil || doc.Token != id {
			return ErrSource
		}
		if doc.Edited > 0 {
			r.At = doc.Edited
		}
		r.Text = doc.Title + "\n" + doc.Content
		r.Revision = doc.Revision
		if doc.Truncated || len(r.Text) > 500<<10 {
			r.Text = doc.Title
			r.Metadata = true
			p.Gap = true
		}
	}
	p.Records = append(p.Records, r)
	c.DocIndex++
	if c.DocIndex == len(s.DocIDs) {
		c.DocAt = time.Now().UnixMilli()
		c.DocIndex = 0
	} else {
		p.More = true
	}
	return nil
}
