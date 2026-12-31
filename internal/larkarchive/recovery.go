package larkarchive

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/coder/websocket/wsjson"
)

// Each part commits one bounded unit of work with its own position. Empty
// Part is kept for a Hub which predates split reads.
const (
	Changes   = "changes"
	History   = "history"
	Resources = "resources"
	Audit     = "audit"
)

// Coverage is safe to display. The actual cursor may include chat IDs and
// pagination tokens and only travels between the archive and the source.
type Coverage struct {
	Sequence, Head           uint64 `json:",string"`
	HistoryPages             int
	HistoryPending           bool
	LastCheck                int64
	CheckedRecords           int
	Checking, NeedsDirectory bool
	GapFrom, GapTo           uint64 `json:",string,omitempty"`
	GapCount                 int
}

type lostRange struct {
	From, To uint64
	Count    int
}
type auditScan struct {
	Since, Until int64
	Records      int
	Position     checkpoint
}

func (c *checkpoint) coverage(s Config) Coverage {
	out := Coverage{Sequence: c.Seq, Head: c.Head, HistoryPages: c.HistPages, HistoryPending: s.HistoryDays > 0 && !c.Done, LastCheck: c.Checked, CheckedRecords: c.LastAudit, Checking: c.Scan != nil, NeedsDirectory: c.NeedsDirectory}
	if c.Lost != nil {
		out.GapFrom = c.Lost.From
		out.GapTo = c.Lost.To
		out.GapCount = c.Lost.Count
	}
	return out
}

// Some journal entries (for instance reactions) are filtered upstream.
// Never infer a gap from a jump, or advance on a timer. With no matching
// events the next call asks for the same committed sequence.
func (g *gateway) subscribe(ctx context.Context, s Config, q Request, kinds []string, c *checkpoint, p *Page) error {
	args := map[string]any{"kinds": kinds}
	if q.Cursor == "" {
		args["from_head"] = true
	} else {
		args["after"] = c.Seq
	}
	var sub struct{ After, Head *uint64 }
	if g.call(ctx, "changes.subscribe", args, &sub) != nil || sub.After == nil || sub.Head == nil || *sub.After > *sub.Head {
		return ErrSource
	}
	if q.Cursor == "" {
		if *sub.After != *sub.Head {
			return ErrSource
		}
		c.Seq, c.Head, c.Cut = *sub.After, *sub.Head, time.Now().UnixMilli()
		p.More = p.More || s.Calendar || s.HistoryDays > 0
		return nil
	}
	if *sub.After != c.Seq || *sub.Head < c.Head {
		return ErrSource
	}
	c.Head = *sub.Head
	if q.Recover {
		c.ReplayTo = c.Head
	}
	if c.Seq == c.Head && (!q.Watch || q.Recover) {
		return nil
	}
	// Wait for a push even at the head. Bound the lease so a paused source
	// cannot keep collecting on a detached node. No RPC response means no commit.
	duration := 2 * time.Second
	if q.Watch {
		duration = 7 * time.Second
	}
	wait, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	var v reply
	if e := wsjson.Read(wait, g.c, &v); e != nil {
		if errors.Is(wait.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return nil
		}
		return ErrSource
	}
	var batch struct{ Items []change }
	if v.Method != "changes.batch" || json.Unmarshal(v.Params, &batch) != nil || len(batch.Items) == 0 {
		return ErrSource
	}
	return c.apply(s, p, batch.Items)
}

func (c *checkpoint) apply(s Config, p *Page, items []change) error {
	committed := c.Seq
	for _, item := range items {
		if item.Seq == 0 {
			return ErrSource
		}
		if item.Seq <= committed {
			continue
		}
		if item.Seq <= c.Seq {
			return ErrSource
		}
		if item.Kind == "chat" {
			if item.Op == "delete" {
				if item.Chat == "" {
					return ErrSource
				}
				chat := string(item.Chat)
				if s.Allows(Record{Kind: "message", Chat: chat}) {
					p.WithdrawnChats = append(p.WithdrawnChats, chat)
				}
			}
			c.Seq = item.Seq
			continue
		}
		r, ok := item.record(s.Account)
		if item.Kind == "message" && r.Chat != "" && !s.Allows(r) { // no private hints from excluded chats
			c.Seq = item.Seq
			continue
		}
		if !ok {
			from, to := item.Seq, item.Seq
			if item.Kind == "gap" {
				if item.From == 0 || item.To < item.From || item.To > item.Seq {
					return ErrSource
				}
				from, to = item.From, item.To
			}
			if c.Lost == nil {
				c.Lost = &lostRange{}
			}
			c.Lost.From, c.Lost.To = from, to
			c.Lost.Count++
			// A second loss may cover a chat already visited in the first scan.
			c.Scan = nil
			c.Checked = 0
			c.LastAudit = 0
			p.Gap = true
		} else if s.Allows(r) {
			if item.Seq <= c.ReplayTo || c.Lost != nil {
				r.Live = false
			}
			p.Records = append(p.Records, r)
		}
		c.Seq = item.Seq
	}
	if c.Seq == committed {
		return ErrSource
	}
	c.Head = max(c.Head, c.Seq)
	p.More = p.More || c.Seq < c.Head
	return nil
}

// Cross-check the authorized message window against history, independently
// of reported gaps. Directory scans need an explicit chats.read grant.
// An audit cannot prove that a missing deletion was observed, so it never
// clears a gap or re-enables a rule.
func (g *gateway) reconcile(ctx context.Context, s Config, c *checkpoint, p *Page, directory bool) error {
	if len(s.Chats) == 0 && !directory {
		c.NeedsDirectory = true
		return nil
	}
	c.NeedsDirectory = false
	if c.Scan == nil {
		end := time.Now().UnixMilli()
		since := max(c.Cut, c.Checked-(2*time.Minute).Milliseconds())
		if end <= since {
			return nil
		}
		c.Scan = &auditScan{Since: since, Until: end}
	}
	scan := c.Scan
	if err := g.historyWindow(ctx, s, &scan.Position, p, scan.Since, scan.Until); err != nil {
		return err
	}
	scan.Records += len(p.Records)
	if scan.Position.Done {
		c.Checked = scan.Until
		c.LastAudit = scan.Records
		c.Scan = nil
	}
	return nil
}
