package node

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"

	"github.com/open-alex/alex/internal/connector"
	"github.com/open-alex/alex/internal/larkarchive"
)

// A device operator pins a dedicated executable per source. The gateway
// address and token file come exclusively from the existing archive grant.
// This endpoint is not registered as a general-purpose MCP server.
type personalReader struct {
	Command, SHA256 string
}

func (d *Daemon) onlineLookup(ctx context.Context, q larkarchive.Lookup) (any, error) {
	return larkarchive.Search(ctx, d.cfg.NodeDir, q, func(ctx context.Context, s larkarchive.Config, q larkarchive.Lookup) (larkarchive.Matches, error) {
		var none larkarchive.Matches
		var readers map[string]personalReader
		raw, e := os.ReadFile(filepath.Join(d.cfg.NodeDir, "openlark-readers.json"))
		if e != nil || json.Unmarshal(raw, &readers) != nil {
			return none, larkarchive.ErrSource
		}
		spec := readers[s.Name]
		if !filepath.IsAbs(spec.Command) || len(spec.SHA256) != 64 {
			return none, larkarchive.ErrSource
		}
		f, e := os.Open(spec.Command)
		if e != nil {
			return none, larkarchive.ErrSource
		}
		defer func() { _ = f.Close() }()
		info, e := f.Stat()
		if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Size() > 128<<20 {
			return none, larkarchive.ErrSource
		}
		hash := sha256.New()
		if _, e = io.Copy(hash, f); e != nil || hex.EncodeToString(hash.Sum(nil)) != spec.SHA256 {
			return none, larkarchive.ErrSource
		}
		ep := connector.Endpoint{Command: spec.Command, Args: []string{"--gateway-url", s.URL, "--token-file", filepath.Join(d.cfg.NodeDir, s.TokenFile)}}
		setup, _ := json.Marshal(map[string]map[string]connector.Endpoint{"mcpServers": {"openlark": ep}})
		ref, e := connector.Parse(string(setup))
		if e != nil {
			return none, larkarchive.ErrSource
		}
		tools := connector.RunEndpoint(ctx, ep, connector.Request{Ref: ref}, nil)
		for _, t := range tools.Tools {
			if t.Name != "lark_search_messages" || !t.ReadOnly {
				continue
			}
			args := map[string]any{"chat": q.Chat, "query": q.Query, "limit": q.Limit, "start_ms": q.Since, "end_ms": q.Until}
			result := connector.RunEndpoint(ctx, ep, connector.Request{Ref: ref, Tool: t.Name, Digest: t.Digest, Args: args}, nil)
			if result.Error != "" || json.Unmarshal([]byte(result.Text), &none) != nil {
				return larkarchive.Matches{}, larkarchive.ErrSource
			}
			return none, nil
		}
		return none, larkarchive.ErrSource
	})
}
