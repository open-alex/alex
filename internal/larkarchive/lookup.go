package larkarchive

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

const LookupMethod = protocol.MethodLarkArchiveLookup

// Deliberately distinct from the archive paging RPC. Old devices cannot
// interpret a lookup as a subscription. No endpoint or executable in the RPC.
type Lookup struct {
	Name, Pin, Chat, Query string
	Since, Until           int64
	Limit                  int
}
type Match struct{ Message, Chat string }
type Matches struct {
	Items     []Match `json:"items"`
	Truncated bool    `json:"truncated"`
	Partial   bool    `json:"partial"`
}
type LookupResult struct {
	Binding    Binding
	Records    []Record
	Incomplete bool
}
type SearchFunc func(context.Context, Config, Lookup) (Matches, error)

// MCP finds IDs only. Never show a cached snippet without re-reading its
// current, non-recalled message on the account-verified Gateway connection.
func Search(ctx context.Context, dir string, q Lookup, search SearchFunc) (LookupResult, error) {
	var none LookupResult
	s, e := localSource(dir, q.Name)
	if e != nil || s.Provider != "openlark" || s.TokenFile == "" || q.Pin == "" || s.HistoryDays <= 0 || q.Limit < 1 || q.Limit > 10 ||
		strings.TrimSpace(q.Query) == "" || len(q.Query) > 512 || !s.Allows(Record{Kind: "message", Chat: q.Chat}) {
		return none, ErrSource
	}
	if _, e := strconv.ParseUint(q.Chat, 10, 64); e != nil {
		return none, ErrSource
	}
	now := time.Now()
	q.Since = max(q.Since, now.AddDate(0, 0, -s.HistoryDays).UnixMilli())
	q.Until = min(q.Until, now.UnixMilli())
	if q.Since >= q.Until {
		return none, ErrSource
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	g, h, e := openGateway(ctx, dir, &s, Request{Pin: q.Pin})
	if e != nil {
		return none, ErrSource
	}
	defer func() { _ = g.c.CloseNow() }()
	if !slices.Contains(h.Scopes, "search.read") || !slices.Contains(h.Features, "search.v1") {
		return none, ErrSource
	}
	rows, e := search(ctx, s, q)
	if e != nil || rows.Items == nil || len(rows.Items) > q.Limit {
		return none, ErrSource
	}
	out := LookupResult{Binding: s.Binding, Incomplete: rows.Partial || rows.Truncated, Records: []Record{}}
	seen := map[string]bool{}
	for _, m := range rows.Items {
		if m.Chat != q.Chat || m.Message == "" {
			return none, ErrSource
		}
		if seen[m.Message] {
			continue
		}
		seen[m.Message] = true
		item := change{Kind: "message"}
		if g.call(ctx, "messages.get", map[string]string{"message": m.Message}, &item.Message) != nil || item.Message == nil {
			return none, ErrSource
		}
		r, ok := item.record(s.Account)
		if !ok || r.ID != m.Message || r.Chat != q.Chat {
			return none, ErrSource
		}
		if r.Deleted || r.Metadata || item.Message.Created < q.Since || item.Message.Created > q.Until {
			out.Incomplete = true
			continue
		}
		if len(r.Text) > 8192 {
			out.Incomplete = true
			chars := []rune(r.Text)
			r.Text = string(chars[:min(2000, len(chars))])
		}
		out.Records = append(out.Records, r)
	}
	return out, nil
}
