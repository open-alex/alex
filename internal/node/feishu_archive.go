package node

import (
	"context"
	"encoding/json"
	"time"

	"github.com/open-alex/alex/internal/connector"
	"github.com/open-alex/alex/internal/larkarchive"
)

// Socket sources are handled by larkarchive. Existing stdio bridges use alex-sdk 0.1.
// Its connection pin and tool definition come from the device, not an RPC.
func (d *Daemon) personalPage(ctx context.Context, q larkarchive.Request) (any, error) {
	if q.List {
		if q.Pin != "" || q.Name != "" || q.Cursor != "" {
			return nil, larkarchive.ErrSource
		}
		return larkarchive.SourceNames(d.cfg.NodeDir)
	}
	return larkarchive.Read(ctx, d.cfg.NodeDir, q, func(ctx context.Context, c larkarchive.Config, cursor string) (larkarchive.Page, error) {
		res := connector.Run(ctx, d.cfg.NodeDir, connector.Request{Ref: connector.Ref{Name: c.Service, Kind: "stdio", Pin: c.Definition}, Tool: "events_next", Digest: c.ToolDigest, Args: map[string]any{"protocol": "0.1", "cursor": cursor}})
		var page struct {
			Protocol, Next string
			Event          *struct {
				Source, ID, Conversation, Origin, Kind string
				Time                                   time.Time
				Data                                   map[string]string
			}
		}
		if res.Error != "" || json.Unmarshal([]byte(res.Text), &page) != nil || page.Protocol != "0.1" {
			return larkarchive.Page{}, larkarchive.ErrSource
		}
		out := larkarchive.Page{Next: page.Next, More: page.Event != nil}
		e := page.Event
		if e == nil {
			if page.Next != cursor {
				return out, larkarchive.ErrSource
			}
			return out, nil
		}
		v := e.Data
		if e.Source != c.Service || v["account"] != c.Account || v["tenant"] != c.Tenant || e.ID == "" || page.Next == cursor || page.Next == "" {
			return out, larkarchive.ErrSource
		}
		if e.Kind == "gap" {
			out.Gap = true
			return out, nil
		}
		if v["object_id"] == "" || e.Time.IsZero() || e.Kind != "message" && e.Kind != "calendar" && e.Kind != "document" {
			return out, larkarchive.ErrSource
		}
		out.Records = []larkarchive.Record{{Kind: e.Kind, ID: v["object_id"], Chat: e.Conversation, Sender: v["sender"], Thread: v["thread"], Parent: v["parent"], At: e.Time.UnixMilli(), Text: v["text"], Metadata: v["metadata"] == "true", Live: e.Origin == "live" && v["op"] == "create", Incoming: v["direction"] == "incoming" && v["sender_type"] == "user" && v["sender"] != "" && v["sender"] != c.Account, Deleted: v["op"] == "delete" || v["op"] == "recall"}}
		return out, nil
	})
}
