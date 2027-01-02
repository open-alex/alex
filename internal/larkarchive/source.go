// Package larkarchive is the read-only personal side of the Feishu channel.
// A bot client cannot satisfy this contract. In particular a change is never
// a command from the owner, even if it is one of their own messages.
package larkarchive

import (
	"bytes"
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

	"github.com/open-alex/alex/internal/protocol"
)

const Method = protocol.MethodLarkArchive

var ErrSource = errors.New("personal source unavailable or binding changed")

type Binding struct {
	LiveOnly bool     `json:",omitempty"` // derived by the verified socket reader
	DocIDs   []string // only explicitly approved docx bodies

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
	URL       string
	TokenEnv  string
	TokenFile string `json:",omitempty"`
	Socket    string `json:",omitempty"`
	// A local, separately granted read-only SDK connector for LarkAgentX.
	Service    string
	Definition string
	ToolDigest string
}
type Request struct {
	// only to ask for their names
	Chats, People, Apps []string `json:",omitempty"`
	Watch               bool     `json:",omitempty"`
	Part                string   `json:",omitempty"`
	Recover             bool     `json:",omitempty"`
	List                bool     `json:",omitempty"`
	Name, Pin, Cursor   string
}
type Record struct {
	Revision                                     string
	Kind, ID, Chat, Sender, Thread, Parent, Text string
	// The app that sent it in the name of the sender, whom Feishu shows as sent from it.
	App                               string `json:",omitempty"`
	At                                int64
	Deleted, Incoming, Live, Metadata bool
	// ToMe is called out to the owner by name, not with everybody. Private was said to him alone.
	ToMe, Private bool `json:",omitempty"`
}

// Name is what Feishu shows for a conversation, a person or an app. Open is the
// number of a conversation that the owner can copy in Feishu. Is tells a user
// from a bot and a digital employee, and is empty when the plugin is too old to
// say. Mail is what stands before the @.
type Name struct {
	Kind, ID, Name string
	Open           string `json:",omitempty"`
	Direct         bool   `json:",omitempty"`
	Is, Mail       string `json:",omitempty"`
}

const (
	Names      = "names"
	NameChat   = "chat"
	NamePerson = "person"
	NameApp    = "app"
	NamesMost  = 40 // in one question
)

type Page struct {
	App            App      `json:",omitzero"`
	Names          []Name   `json:",omitempty"`
	WithdrawnChats []string `json:",omitempty"`
	Part           string   `json:",omitempty"`
	Coverage       Coverage `json:",omitempty"`
	Binding        Binding
	Next           string
	Records        []Record
	Gap            bool
	More           bool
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

// Bind the verified identity, the approved filter and the local endpoint.
// Empty optional fields keep a previously approved configuration's pin stable.
func (src *Config) verifyPin(q Request) error {
	src.Pin = ""
	data, _ := json.Marshal(src)
	sum := sha256.Sum256(data)
	src.Pin = hex.EncodeToString(sum[:])
	if q.Pin != "" && q.Pin != src.Pin {
		return ErrSource
	}
	return nil
}

// SourceNames only reads the local allowlist. It never opens a credential
// or contacts a gateway, even when an owner is selecting a device.
func SourceNames(dir string) ([]string, error) {
	sources, e := configured(dir)
	if os.IsNotExist(e) {
		return []string{}, nil
	}
	if e != nil {
		return nil, ErrSource
	}
	names := make([]string, 0, len(sources))
	for _, s := range sources {
		if slices.Contains([]string{"openlark", "larkagentx", "messages"}, s.Provider) {
			names = append(names, s.Name)
		}
	}
	slices.Sort(names)
	return names, nil
}

func configured(dir string) ([]Config, error) {
	var sources []Config
	raw, e := os.ReadFile(filepath.Join(dir, "feishu-sources.json"))
	if e != nil {
		return nil, e
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	// A misspelled Chats or Exclude field must not silently widen a grant.
	dec.DisallowUnknownFields()
	if !json.Valid(raw) || dec.Decode(&sources) != nil || len(sources) > 64 {
		return nil, ErrSource
	}
	seen := make(map[string]bool)
	for _, s := range sources {
		if s.Name == "" || strings.TrimSpace(s.Name) != s.Name || len(s.Name) > 128 || seen[s.Name] {
			return nil, ErrSource
		}
		seen[s.Name] = true
	}
	return sources, nil
}

func localSource(dir, name string) (Config, error) {
	sources, e := configured(dir)
	if e != nil || name == "" {
		return Config{}, ErrSource
	}
	var src Config
	for _, s := range sources {
		if s.Name == name {
			src = s
			break
		}
	}
	if src.LiveOnly || (src.Socket != "") && src.Provider != "larkagentx" && src.Provider != "messages" || len(src.DocIDs) > 30 || src.HistoryDays < 0 || src.HistoryDays > 3650 || src.Name == "" || (src.Tenant == "") != (src.Account == "") {
		return Config{}, ErrSource
	}
	return src, nil
}

func Read(ctx context.Context, dir string, q Request, sdk SDKReader) (Page, error) {
	src, e := localSource(dir, q.Name)
	if e != nil {
		return Page{}, e
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var p Page
	switch src.Provider {
	case "openlark":
		p, e = readGateway(ctx, dir, &src, q)
	case "messages":
		p, e = readMessages(ctx, dir, &src, q)
	case "larkagentx":
		if src.Socket != "" {
			p, e = readMessages(ctx, dir, &src, q)
			break
		}
		if src.Tenant == "" || src.verifyPin(q) != nil || sdk == nil || src.Service == "" || src.Definition == "" || src.ToolDigest == "" {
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
