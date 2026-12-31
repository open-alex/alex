// Package larkarchive is the read-only personal side of the Feishu channel.
// A bot client cannot satisfy this contract. In particular a change is never
// a command from the owner, even if it is one of their own messages.
package larkarchive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const Method = "node.feishuArchive"

var ErrSource = errors.New("personal source unavailable or binding changed")

type Binding struct {
	DocIDs []string // only explicitly approved docx bodies

	Name        string
	Provider    string
	Tenant      string
	Account     string
	Chats       []string
	Exclude     []string
	Calendar    bool
	Documents   bool
	HistoryDays int
	Pin         string
}
type Config struct {
	Binding
	URL      string
	TokenEnv string
	// A local, separately granted read-only SDK connector for LarkAgentX.
	Service    string
	Definition string
	ToolDigest string
}
type Request struct {
	Name, Pin, Cursor string
}
type Record struct {
	Revision                                     string
	Kind, ID, Chat, Sender, Thread, Parent, Text string
	At                                           int64
	Deleted, Incoming, Live, Metadata            bool
}
type Page struct {
	Binding Binding
	Next    string
	Records []Record
	Gap     bool
	More    bool
}
type SDKReader func(context.Context, Config, string) (Page, error)

func (b Binding) Allows(r Record) bool {
	switch r.Kind {
	case "message":
		return r.Chat != "" && !slices.Contains(b.Exclude, r.Chat) && (len(b.Chats) == 0 || slices.Contains(b.Chats, r.Chat))
	case "calendar":
		return b.Calendar
	case "document":
		return (b.Documents && r.Metadata) || slices.Contains(b.DocIDs, r.ID)
	}
	return false
}

func Read(ctx context.Context, dir string, q Request, sdk SDKReader) (Page, error) {
	var sources []Config
	raw, e := os.ReadFile(filepath.Join(dir, "feishu-sources.json"))
	if e != nil || json.Unmarshal(raw, &sources) != nil || q.Name == "" {
		return Page{}, ErrSource
	}
	var src Config
	for _, s := range sources {
		if s.Name == q.Name {
			if src.Name != "" {
				return Page{}, ErrSource
			}
			src = s
		}
	}
	if len(src.DocIDs) > 30 || src.HistoryDays < 0 || src.HistoryDays > 3650 || src.Tenant == "" || src.Account == "" || src.Name == "" || strings.TrimSpace(src.Name) != src.Name {
		return Page{}, ErrSource
	}
	src.Pin = ""
	data, _ := json.Marshal(src)
	sum := sha256.Sum256(data)
	src.Pin = hex.EncodeToString(sum[:])
	if q.Pin != "" && q.Pin != src.Pin {
		return Page{}, ErrSource
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var p Page
	switch src.Provider {
	case "openlark":
		p, e = readGateway(ctx, src, q)
	case "larkagentx":
		if sdk == nil || src.Service == "" || src.Definition == "" || src.ToolDigest == "" {
			return Page{}, ErrSource
		}
		if q.Pin != "" {
			p, e = sdk(ctx, src, q.Cursor)
		}
	default:
		return Page{}, ErrSource
	}
	if e != nil {
		return Page{}, ErrSource
	}
	p.Binding = src.Binding
	p.Records = slices.DeleteFunc(p.Records, func(r Record) bool { return !src.Allows(r) })
	return p, nil
}
