package larkarchive

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// MessagesProtocol is how a source of messages speaks, whatever app it reads.
// docs/message-sources.md tells how to write one. It is confined to a private
// socket beside the device allowlist, and the source never takes a path, credential,
// chat filter or tool from the Hub.
const MessagesProtocol = "alex.messages.v1"

// App is what a source says of the app it reads. It is no part of what the owner
// agreed to: another name or address of the same app asks him for nothing.
type App struct {
	ID, Name string
	// Open is the address of a conversation in the app, with {chat} where its number goes.
	Open string `json:",omitempty"`
	// Marks are what the source can tell of a message. What it cannot is not offered.
	Marks []string `json:",omitempty"`
}

const (
	MarkToMe    = "to_me"   // it calls the owner by name
	MarkPrivate = "private" // it was written to him alone
)

var (
	appID      = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	chatNumber = regexp.MustCompile(`^[A-Za-z0-9_.:@-]{1,128}$`)
)

const chatPlace = "{chat}"

// Link is where a conversation opens, and empty when that is not known.
func (a App) Link(chat string) string {
	if a.Open == "" || !chatNumber.MatchString(chat) {
		return ""
	}
	return strings.Replace(a.Open, chatPlace, url.QueryEscape(chat), 1)
}

func (a App) Tells(mark string) bool { return slices.Contains(a.Marks, mark) }

// sound keeps a source from leading the owner anywhere but to one site.
func (a App) sound() bool {
	if !appID.MatchString(a.ID) || strings.TrimSpace(a.Name) != a.Name || a.Name == "" || len([]rune(a.Name)) > 40 || strings.ContainsFunc(a.Name, unicode.IsControl) ||
		slices.ContainsFunc(a.Marks, func(m string) bool { return m != MarkToMe && m != MarkPrivate }) {
		return false
	}
	if a.Open == "" {
		return true
	}
	before, _, ok := strings.Cut(a.Open, chatPlace)
	u, err := url.Parse(strings.Replace(a.Open, chatPlace, "x", 1))
	site, wrong := url.Parse(before)
	return ok && strings.Count(a.Open, chatPlace) == 1 && len(a.Open) <= 512 && err == nil && wrong == nil &&
		u.Scheme == "https" && u.Host != "" && u.User == nil && u.Host == site.Host && site.Path != ""
}

type feedManifest struct {
	Protocol, Name, Tenant, Account string
	App                             App
	Chats, Exclude                  []string
}

type feedBatch struct {
	Epoch       string
	Start, Head uint64
	Gap         bool
	Items       []struct {
		ID, Chat, Sender, SenderType, Thread, Parent, Text, App string
		At                                                      int64
		ToMe, Private                                           bool
	}
}

func readMessages(ctx context.Context, dir string, src *Config, q Request) (Page, error) {
	if src.HistoryDays != 0 || src.Calendar || src.Documents || len(src.DocIDs) != 0 ||
		src.Service != "" || src.Definition != "" || src.ToolDigest != "" ||
		src.URL != "" || src.TokenEnv != "" || src.TokenFile != "" ||
		(q.Part != "" && q.Part != Changes && q.Part != Names) ||
		(q.Part == Names) != (q.asked() > 0) || q.asked() > NamesMost || (q.Pin == "" && q.Cursor != "") ||
		!filepath.IsLocal(src.Socket) || filepath.Base(src.Socket) != src.Socket || !strings.HasSuffix(src.Socket, ".sock") {
		return Page{}, ErrSource
	}
	path := filepath.Join(dir, src.Socket)
	parent, err := os.Stat(dir)
	if err != nil || parent.Mode().Perm()&0077 != 0 {
		return Page{}, ErrSource
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 {
		return Page{}, ErrSource
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return Page{}, ErrSource
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil {
		return Page{}, ErrSource
	}
	send := json.NewEncoder(conn)
	recv := json.NewDecoder(io.LimitReader(conn, 2<<20))
	recv.DisallowUnknownFields()
	var m feedManifest
	if send.Encode(map[string]string{"Op": "manifest", "Protocol": MessagesProtocol}) != nil || recv.Decode(&m) != nil ||
		m.Protocol != MessagesProtocol || !m.App.sound() || m.Name != src.Name || m.Account == "" || m.Tenant == "" ||
		(src.Account != "" && (src.Account != m.Account || src.Tenant != m.Tenant)) ||
		!slices.Equal(src.Chats, m.Chats) || !slices.Equal(src.Exclude, m.Exclude) {
		return Page{}, ErrSource
	}
	src.Account, src.Tenant, src.LiveOnly = m.Account, m.Tenant, true
	if src.verifyPin(q) != nil {
		return Page{}, ErrSource
	}
	if q.Pin == "" {
		return Page{App: m.App}, nil
	}
	if q.Part == Names {
		return feedNames(send, recv, src, q)
	}
	var b feedBatch
	if send.Encode(map[string]string{"Op": "events_next", "Cursor": q.Cursor}) != nil || recv.Decode(&b) != nil {
		return Page{}, ErrSource
	}
	p, err := b.page(src, q)
	p.App = m.App
	return p, err
}

func (b feedBatch) page(src *Config, q Request) (Page, error) {
	if b.Epoch == "" || len(b.Epoch) > 64 || strings.Contains(b.Epoch, ".") || b.Start > b.Head ||
		len(b.Items) > 32 || uint64(len(b.Items)) > b.Head-b.Start || len(b.Items) == 0 && b.Start < b.Head {
		return Page{}, ErrSource
	}
	cursor := func(seq uint64) string { return b.Epoch + "." + strconv.FormatUint(seq, 10) }
	if q.Cursor == "" && (b.Start != b.Head || len(b.Items) != 0) {
		return Page{}, ErrSource
	}
	next := b.Start + uint64(len(b.Items))
	gap := b.Gap || q.Cursor != "" && q.Cursor != cursor(b.Start)
	p := Page{Part: Changes, Next: cursor(next), Gap: gap, More: next < b.Head, Coverage: Coverage{Sequence: next, Head: b.Head}}
	for _, m := range b.Items {
		if m.ID == "" || m.Chat == "" || m.Sender == "" || m.At <= 0 || len(m.Text) > 32768 {
			return Page{}, ErrSource
		}
		human := m.SenderType == "user" && m.Sender != src.Account
		r := Record{Kind: "message", ID: m.ID, Chat: m.Chat, Sender: m.Sender, Thread: m.Thread, Parent: m.Parent, Text: m.Text, App: m.App, At: m.At,
			Incoming: human, Live: human && !gap && !q.Recover, ToMe: m.ToMe, Private: m.Private}
		if !src.Allows(r) {
			return Page{}, ErrSource
		}
		p.Records = append(p.Records, r)
	}
	return p, nil
}

func (q Request) asked() int { return len(q.Chats) + len(q.People) + len(q.Apps) }

// Only what was asked about is taken, and nothing about a conversation outside
// of the approved ones, whatever the plugin says.
func feedNames(send *json.Encoder, recv *json.Decoder, src *Config, q Request) (Page, error) {
	for _, chat := range q.Chats {
		if !src.Allows(Record{Kind: "message", Chat: chat}) {
			return Page{}, ErrSource
		}
	}
	var got struct {
		Chats map[string]struct {
			Name, Open string
			Direct     bool
		}
		People, Kinds, Mail, Apps map[string]string
	}
	ask := map[string]any{"Op": Names, "Chats": append([]string{}, q.Chats...), "People": append([]string{}, q.People...)}
	if len(q.Apps) > 0 {
		ask["Apps"] = q.Apps
	}
	if send.Encode(ask) != nil || recv.Decode(&got) != nil {
		return Page{}, ErrSource
	}
	p := Page{Part: Names}
	for _, id := range q.Chats {
		if c, ok := got.Chats[id]; ok && len(c.Name) <= 1024 && (c.Open == "" || chatNumber.MatchString(c.Open)) {
			p.Names = append(p.Names, Name{Kind: NameChat, ID: id, Name: c.Name, Open: c.Open, Direct: c.Direct})
		}
	}
	for _, id := range q.People {
		if name := got.People[id]; name != "" && len(name) <= 1024 {
			n := Name{Kind: NamePerson, ID: id, Name: name}
			if is := got.Kinds[id]; slices.Contains([]string{"user", "bot", "agent", "other"}, is) {
				n.Is = is
			}
			if mail := got.Mail[id]; n.Is == "user" && len(mail) <= 256 {
				n.Mail = mail
			}
			p.Names = append(p.Names, n)
		}
	}
	for _, id := range q.Apps {
		if name := got.Apps[id]; name != "" && len(name) <= 1024 {
			p.Names = append(p.Names, Name{Kind: NameApp, ID: id, Name: name})
		}
	}
	return p, nil
}
