package hub

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/testprog"
)

// sendsToFeishu names what may write to Feishu, and who may use it. Whoever is
// not on the list either goes to one of these, which refuse a group, or posts by
// PostToGroup, which takes nothing but what was cleared.
var sendsToFeishu = map[string][]string{
	"Im.Message.Reply":                {"replyMessageWithRetry"},
	"Im.Message.Create":               {"createMessageWithRetry"},
	"Im.Message.Patch":                {"patchCardJSON"},
	"Im.Image.Create":                 {"UploadPicture"}, // is nowhere until a card shows it
	"Im.File.Create":                  {"SendFile"},
	"Im.MessageReaction.Create":       {"AddStatusReaction"}, // a sign under a message says nothing
	"Im.MessageReaction.Delete":       {"RemoveReaction"},
	"Cardkit.V1.Card.Create":          {"OpenTurnCard"},
	"Cardkit.V1.Card.Update":          {"updateCardFull"},
	"Cardkit.V1.CardElement.Content":  {"updateCardElementContent"},
	"replyMessageWithRetry":           {"PostGroup", "sendMessageWithChain"},
	"createMessageWithRetry":          {"PostGroup", "sendMessageWithChain"},
	"patchCardJSON":                   {"PatchCard", "Update"},
	"updateCardFull":                  {"Update"},
	"updateCardElementContent":        {"Update"},
	"sendText":                        {"PostGroup", "ReplyMessage"},
	"PostGroup":                       {"PostToGroup"},
	"groupPoster":                     {"PostToGroup"},
	"address of messages":             {"GetMessage", "ListRecentMessages", "SearchMessages", "sendText", "Download"},
	"command of lark-cli that writes": {"sendText"},
	"Draft.ByOwner":                   {"answerAsk"}, // goes out unchecked, so he has to have written it
}

// refusesGroups are the ones on the list that private senders go to.
var refusesGroups = []string{"sendMessageWithChain", "OpenTurnCard", "PatchCard", "Update", "ReplyMessage", "SendFile"}

// waysToFeishu finds in a file what writes to Feishu besides the list, and what
// is on it without asking whether it goes to a group.
func waysToFeishu(name string, src any) (wrong []string, used map[string]bool, err error) {
	userDM := strings.HasSuffix(filepath.ToSlash(name), "/feishu/user_dm.go")
	botDM := strings.HasSuffix(filepath.ToSlash(name), "/feishu/private_image.go")
	file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, nil, err
	}
	used = map[string]bool{}
	for _, i := range file.Imports {
		if path := i.Path.Value; strings.Contains(path, "oapi-sdk-go") && strings.Contains(path, "/service/") && filepath.Base(name) != "feishu_openlark.go" && !strings.HasSuffix(filepath.ToSlash(name), "/feishu/openlark.go") && (!userDM || path != `"github.com/larksuite/oapi-sdk-go/v3/service/im/v1"`) {
			wrong = append(wrong, "imports "+path)
		}
	}
	var chain func(x ast.Expr) string // a.b.c, as far as it is made of names
	chain = func(x ast.Expr) string {
		switch x := x.(type) {
		case *ast.Ident:
			return x.Name
		case *ast.SelectorExpr:
			return chain(x.X) + "." + x.Sel.Name
		}
		return ""
	}
	for _, d := range file.Decls {
		in, name := ast.Node(d), "a variable"
		private := false
		if fn, ok := d.(*ast.FuncDecl); ok {
			if fn.Body == nil {
				continue
			}
			in, name = fn.Body, fn.Name.Name
		} else if g, ok := d.(*ast.GenDecl); ok && g.Tok != token.VAR && g.Tok != token.CONST {
			continue
		}
		// Private senders are allowed only in their dedicated files with a
		// checked address and an email-only SDK destination. User writes also
		// require the delegated credential on the actual Create call.
		checked, mailbox, userOnly := false, false, true
		does := map[string]bool{}
		ast.Inspect(in, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				sel, ok := n.Fun.(*ast.SelectorExpr)
				if !ok {
					if chain(n.Fun) == "CheckDMAddress" {
						checked = true
					}
					break
				}
				literal := func(i int) bool {
					if len(n.Args) <= i {
						return false
					}
					v, ok := n.Args[i].(*ast.BasicLit)
					return ok && v.Value == `"email"`
				}
				switch sel.Sel.Name {
				case "ReceiveIdType":
					mailbox = literal(0)
				case "createMessageWithRetry":
					mailbox = literal(1)
				case "Create":
					if userDM && name == "Send" {
						userOnly = userOnly && len(n.Args) == 3 && chain(n.Args[2]) == "user"
					}
				}
			case *ast.SelectorExpr:
				whole := chain(n)
				for _, service := range []string{"Im.", "Cardkit."} {
					if _, call, ok := strings.Cut(whole, "."+service); ok && strings.Contains(call, ".") && !strings.HasPrefix(call, "V1.") || ok && strings.Count(call, ".") > 1 {
						if last := call[strings.LastIndex(call, ".")+1:]; last != "Get" && last != "List" {
							does[service+call] = true
						}
						return false
					}
				}
				if n.Sel.Name == "ByOwner" && chain(n) != "store.ByOwner" && chain(n) != "protocol.ByOwner" {
					does["Draft.ByOwner"] = true
				}
				if private = private || n.Sel.Name == "Private"; sendsToFeishu[n.Sel.Name] != nil {
					does[n.Sel.Name] = true
				}
			case *ast.Ident:
				if n.Name == "groupPoster" {
					does[n.Name] = true
				}
			case *ast.BasicLit:
				if text, err := strconv.Unquote(n.Value); err == nil && n.Kind == token.STRING {
					if strings.Contains(text, "im/v1/messages") || strings.Contains(text, "cardkit/v1") || strings.Contains(text, "im/v2/") {
						does["address of messages"] = true
					}
					if text == "+send" || text != "+messages-search" && strings.HasPrefix(text, "+messages-") || strings.HasPrefix(text, "+reply") {
						does["command of lark-cli that writes"] = true
					}
				}
			case *ast.CompositeLit:
				if target := chain(n.Type); (target == "ReplyTarget" || strings.HasSuffix(target, ".ReplyTarget")) && saysPrivate(n) {
					does["calls a chat private without knowing it"] = true
				}
			}
			return true
		})
		for _, what := range slices.Sorted(maps.Keys(does)) {
			used[what] = true
			if checked && mailbox {
				if userDM && name == "Send" && userOnly && (what == "Im.Image.Create" || what == "Im.Message.Create") {
					continue
				}
				if botDM && name == "SendPrivateImage" && what == "createMessageWithRetry" {
					continue
				}
			}
			if !slices.Contains(sendsToFeishu[what], name) {
				wrong = append(wrong, name+": "+what)
			}
		}
		if slices.Contains(refusesGroups, name) && len(does) > 0 && !private {
			wrong = append(wrong, name+" does not ask whether it is a group")
		}
	}
	return wrong, used, nil
}

// saysPrivate is a target that is written down as private though it is a chat.
// The number of a person is never that of a group.
func saysPrivate(n *ast.CompositeLit) bool {
	private, person := false, false
	for _, e := range n.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			return true
		}
		key, _ := kv.Key.(*ast.Ident)
		if value, ok := kv.Value.(*ast.BasicLit); ok && key != nil && key.Name == "ChatType" {
			private = value.Value == `"p2p"`
		}
		if to, ok := kv.Value.(*ast.BinaryExpr); ok && key != nil && key.Name == "ChatID" {
			first, _ := to.X.(*ast.BasicLit)
			person = first != nil && first.Value == `"open_id:"`
		}
	}
	return private && !person
}

// A group gets what was cleared for it and nothing else. If this is red, somebody
// has added another way to write to Feishu: go by PostToGroup if it may be a
// group, or else by a sender that takes a feishu.ReplyTarget and asks Private.
func TestOnlyOneWayIntoAGroup(t *testing.T) {
	seen := map[string]bool{}
	for _, root := range []string{"..", "../../cmd"} {
		if err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			wrong, used, err := waysToFeishu(path, nil)
			for _, w := range wrong {
				t.Errorf("%s: %s", path, w)
			}
			maps.Copy(seen, used)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	for what := range sendsToFeishu {
		if !seen[what] {
			t.Errorf("nothing uses %q any more, so this looks for the wrong thing", what)
		}
	}
	// It has to find the ways that somebody might add.
	for name, src := range map[string]string{
		"a card of its own":         `func tell(c *C) { c.client.Im.Message.Create(ctx, req) }`,
		"another service":           `func tell(c *C) { c.client.Im.V1.Message.Forward(ctx, req) }`,
		"a card changed":            `func tell(c *C) { c.client.Cardkit.V1.Card.BatchUpdate(ctx, req) }`,
		"past the check":            `func tell(c *C) { c.replyMessageWithRetry(ctx, id, "text", raw, "", false) }`,
		"a helper":                  `func (c *C) tell() { f := c.patchCardJSON; f(ctx, id, raw) }`,
		"lark-cli":                  `func tell() { exec.Command("lark-cli", "im", "+send", "--text", text) }`,
		"lark-cli, another command": `func tell() { exec.Command("lark-cli", "im", "+messages-send") }`,
		"by hand":                   `func tell() { http.Post(base+"/open-apis/im/v1/messages", "", body) }`,
		"the poster itself":         `func tell(c feishu.Client) { c.(groupPoster).PostGroup(ctx, at, text, "", "") }`,
		"inside the client package": `func tell(c *C) { c.SendInteractiveCard(ctx, ReplyTarget{ChatID: chat, ChatType: "p2p"}, card, "") }`,
		"a private chat, it says":   `func tell(c *C) { c.SendInteractiveCard(ctx, feishu.ReplyTarget{ChatID: chat, ChatType: "p2p"}, card, "") }`,
		"as if he had written it":   `func tell(d decide.Draft) { words, _ := d.ByOwner(known); PostToGroup(ctx, c, at, words, "", key) }`,
		"without asking":            `func (c *C) PatchCard() { c.patchCardJSON(ctx, id, raw) }`,
	} {
		if wrong, _, err := waysToFeishu("made_up.go", "package hub\n"+src); err != nil || len(wrong) == 0 {
			t.Errorf("%s was not found: %v", name, err)
		}
	}
	for name, src := range map[string]string{
		"to the owner": `func tell(c *C) { c.SendInteractiveCard(ctx, feishu.ReplyTarget{ChatID: "open_id:" + owner, ChatType: "p2p"}, card, "") }`,
		"his idea":     `func tell() { begin(store.ByOwner, protocol.ByOwner) }`,
		"reading":      `func tell(c *C) { c.client.Im.Message.List(ctx, req) }`,
		"a group":      `func tell(c feishu.Client) { PostToGroup(ctx, c, at, decide.CannotNow(), "", key) }`,
	} {
		if wrong, _, err := waysToFeishu("made_up.go", "package hub\n"+src); err != nil || len(wrong) != 0 {
			t.Errorf("%s was taken for a way into a group: %v %v", name, wrong, err)
		}
	}
}

// Whatever is told to send a private message refuses a group, and a chat of
// which it does not know what it is.
func TestPrivateMessagesDoNotGoToAGroup(t *testing.T) {
	mock := newMockFeishuOpenAPI(t)
	h, rich := setupFeishuLiveHub(t, mock, true)
	defer h.StopFeishu(context.Background())
	var heard []string
	plain := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { heard = append(heard, r.Method+" "+r.URL.Path) }))
	defer plain.Close()
	ran := filepath.Join(t.TempDir(), "ran")
	cli := filepath.Join(filepath.Dir(ran), "lark-cli")
	if err := testprog.WriteFile(cli, []byte("#!/bin/sh\necho \"$*\" >> '"+ran+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	card, snap := map[string]any{"schema": "2.0"}, feishu.TurnCardSnapshot{State: feishu.TurnStateRunning}
	private := feishu.ReplyTarget{ChatID: "oc_dm", OriginMessageID: "om_dm", ChatType: "p2p"}
	send := map[string]func(to feishu.ReplyTarget) error{
		"a text": func(to feishu.ReplyTarget) error { return rich.ReplyMessage(t.Context(), to, "说明") },
		"a text by HTTP": func(to feishu.ReplyTarget) error {
			return (&feishu.HTTPClient{BaseURL: plain.URL}).ReplyMessage(t.Context(), to, "说明")
		},
		"a text by lark-cli": func(to feishu.ReplyTarget) error {
			return (&feishu.LarkCLIClient{BinaryPath: cli}).ReplyMessage(t.Context(), to, "说明")
		},
		"a rich text": func(to feishu.ReplyTarget) error {
			return rich.ReplyRichText(t.Context(), to.ChatID, to.OriginMessageID, to.ChatType, "说明", "")
		},
		"cards": func(to feishu.ReplyTarget) error {
			_, err := rich.SendReplyCards(t.Context(), to, []map[string]any{card}, "")
			return err
		},
		"a card": func(to feishu.ReplyTarget) error {
			_, err := rich.SendInteractiveCard(t.Context(), to, card, "")
			return err
		},
		"a card that is changed": func(to feishu.ReplyTarget) error { return rich.PatchCard(t.Context(), to, "om_card", card) },
		"a card with its progress": func(to feishu.ReplyTarget) error {
			_, err := rich.OpenTurnCard(t.Context(), to, snap, feishu.TurnCardOptions{})
			return err
		},
		"progress after a restart": func(to feishu.ReplyTarget) error {
			return rich.ReopenTurnCard(to, "card_1", "om_card", 0).Update(t.Context(), snap, feishu.TurnCardOptions{})
		},
		"progress without its number": func(to feishu.ReplyTarget) error {
			return rich.ReopenTurnCard(to, "", "om_card", 0).Update(t.Context(), snap, feishu.TurnCardOptions{})
		},
	}
	wrote := func() int {
		n := len(heard)
		if raw, _ := os.ReadFile(ran); len(raw) > 0 {
			n++
		}
		for _, c := range mock.snapshotCalls() {
			if c.Method != http.MethodGet && !strings.Contains(c.Path, "/auth/") {
				n++
			}
		}
		return n
	}
	for name, f := range send {
		for _, kind := range []string{"group", "topic_group", "topic", ""} {
			if err := f(feishu.ReplyTarget{ChatID: "oc_ops", OriginMessageID: "om_ops", ChainAnchorID: "om_last", ChatType: kind}); !errors.Is(err, feishu.ErrForAGroup) {
				t.Errorf("%s to a chat of kind %q: %v", name, kind, err)
			}
		}
	}
	if n := wrote(); n != 0 {
		t.Fatalf("%d requests went out", n)
	}
	for name, f := range send {
		before := wrote()
		if err := f(private); err != nil || wrote() == before && name != "a text by lark-cli" {
			t.Errorf("%s does not reach the owner either: %v", name, err)
		}
	}

	// What an earlier version had left to be sent to a group is not sent any more.
	plainSender := &fakeFeishuSender{}
	h.SetFeishuClient(plainSender)
	for _, kind := range []string{"group", ""} {
		payload, _ := json.Marshal(OutboxPayload{ChatID: "oc_ops", ChatType: kind, ReplyTo: "om_ops", Text: "旧版本写好的答案"})
		row, err := h.store.CreateOutbox(t.Context(), domain.OutboxEntry{Channel: "feishu", IdempotencyKey: "old-" + kind, Status: "pending", PayloadJSON: string(payload)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.DrainOutboxOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		gone, err := h.store.ListOutbox(t.Context(), "canceled")
		if err != nil || !slices.ContainsFunc(gone, func(e domain.OutboxEntry) bool { return e.ID == row.ID }) {
			t.Errorf("kind %q is still to be sent: %+v %v", kind, gone, err)
		}
	}
	if sent := plainSender.getCalls(); len(sent) != 0 {
		t.Errorf("sent %+v", sent)
	}
}

// A hitch of the network costs no answer, and the group does not get it twice.
// If Feishu says that the bot may not talk there, it stops at once.
func TestAnAnswerIsPostedOnceOrNotAtAll(t *testing.T) {
	g := newGroupTown(t, repeats)
	g.mock.mu.Lock()
	g.mock.loseAnswers = true
	g.mock.mu.Unlock()
	time.AfterFunc(500*time.Millisecond, func() {
		g.mock.mu.Lock()
		g.mock.loseAnswers = false
		g.mock.mu.Unlock()
	})
	id := g.ask(saying{text: "怎么继续发布"})
	g.comesTo(id, domain.AskAnswered)
	g.hears(id, "答：怎么继续发布")

	g.mock.mu.Lock()
	g.mock.replyErrByMsgID["om_out"] = 230002
	g.mock.mu.Unlock()
	g.ask(saying{id: "om_out", text: "发布到哪一步了"})
	if a := g.comesTo("om_out", domain.AskStopped); !strings.Contains(a.Why, "已经不在这个群里") {
		t.Errorf("%+v", a)
	}
	n := 0
	for _, c := range g.mock.snapshotCalls() {
		if strings.HasSuffix(c.Path, "/om_out/reply") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("asked Feishu %d times", n)
	}
}

// A post that is not cleared for this very place is not made.
func TestWhatIsClearedForOneGroupIsNotPostedInAnother(t *testing.T) {
	h := newTestHub(t)
	judges(t, h, &watcher{})
	f := &fakeFeishuSender{}
	there := feishu.GroupPlace{Chat: "oc_a", Topic: "om_1", Under: "om_1"}
	v := clearForGroup(t.Context(), h, decide.Draft{Room: there.Room(), Text: "找秦悠"}, "这个找谁", ownNames(t, h), never(t))
	for name, c := range map[string]struct {
		at   feishu.GroupPlace
		text decide.Cleared
	}{
		"nobody looked at it": {there, decide.Cleared{}},
		"another group":       {feishu.GroupPlace{Chat: "oc_b", Topic: "om_1", Under: "om_1"}, v.Cleared},
		"another topic":       {feishu.GroupPlace{Chat: "oc_a", Topic: "om_2", Under: "om_2"}, v.Cleared},
		"another bot":         {feishu.GroupPlace{Bot: "b", Chat: "oc_a", Topic: "om_1", Under: "om_1"}, v.Cleared},
	} {
		if _, err := feishu.PostToGroup(t.Context(), f, c.at, c.text, "", "k"); !errors.Is(err, feishu.ErrNotCleared) || len(f.getCalls()) != 0 {
			t.Errorf("%s: %v %+v", name, err, f.getCalls())
		}
	}
	if _, err := feishu.PostToGroup(t.Context(), f, there, v.Cleared, "", "k"); err != nil || len(f.getCalls()) != 1 || f.getCalls()[0].Text != "找秦悠" {
		t.Errorf("%v %+v", err, f.getCalls())
	}
}

// Whichever way the main bot is connected, nobody is mentioned by the words of
// an answer, only by PostToGroup itself.
func TestAnAnswerMentionsNobodyOnAnyConnection(t *testing.T) {
	var heard string
	plain := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var said struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&said)
		heard = said.Text
	}))
	defer plain.Close()
	ran := filepath.Join(t.TempDir(), "ran")
	cli := filepath.Join(filepath.Dir(ran), "lark-cli")
	if err := testprog.WriteFile(cli, []byte("#!/bin/sh\necho \"$*\" > '"+ran+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	at := feishu.GroupPlace{Chat: "oc_a", Topic: "om_1", Under: "om_1"}
	text, err := decide.Draft{Room: at.Room(), Text: `好 <at user_id="all"></at> 都来看`}.ByOwner(decide.Known{Scrub: scrub})
	if err != nil {
		t.Fatal(err)
	}
	for name, client := range map[string]feishu.Client{"HTTP": &feishu.HTTPClient{BaseURL: plain.URL}, "lark-cli": &feishu.LarkCLIClient{BinaryPath: cli}} {
		heard = ""
		if _, err := feishu.PostToGroup(t.Context(), client, at, text, "ou_me", "k"); err != nil {
			t.Fatal(err)
		}
		if name == "lark-cli" {
			raw, err := os.ReadFile(ran)
			if err != nil {
				t.Fatal(err)
			}
			heard = string(raw)
		}
		if !strings.Contains(heard, "都来看") || !strings.Contains(heard, `<at user_id="ou_me">`) || strings.Contains(heard, `<at user_id="all">`) {
			t.Errorf("%s: %s", name, heard)
		}
	}
}

func TestPersonalWriterCannotAddressAGroup(t *testing.T) {
	for file, body := range map[string]string{
		"../feishu/user_dm.go":       `func Send(){CheckDMAddress(mail); req.ReceiveIdType("chat_id"); c.Im.Message.Create(ctx,req,user)}`,
		"../feishu/private_image.go": `func SendPrivateImage(){CheckDMAddress(mail); c.createMessageWithRetry(ctx,"chat_id",id)}`,
	} {
		wrong, _, e := waysToFeishu(file, "package example\n"+body)
		if e != nil || len(wrong) == 0 {
			t.Fatal(file, e, wrong)
		}
	}
}
