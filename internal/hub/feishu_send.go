package hub

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	gast "github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/util"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	feishuMaxPicture = 10 << 20 // https://open.feishu.cn/document/server-docs/im-v1/image/create
	feishuMaxFile    = 30 << 20 // https://open.feishu.cn/document/server-docs/im-v1/file/create

	mostPictures = 9
	mostFiles    = 5

	picturesWait = 12 * time.Second // an answer waits no longer for them
	sendWait     = 3 * time.Minute
)

// hisAnswer is an answer in the owner's private chat with Alex, by the row of what it
// answers. Nobody else gets anything from a device.
type hisAnswer struct {
	row       domain.OutboxID
	route     OutboxPayload
	turn      domain.Message // the one that began it
	session   domain.SessionID
	node      domain.NodeID
	tries     int
	scheduled string // the exact result eligible for this notice
}

func answerOf(ctx context.Context, h *Hub, row domain.OutboxID) (a hisAnswer, err error) {
	var raw, key string
	a.row = row
	if err = h.store.Reader().QueryRowContext(ctx, `SELECT thread_id,payload_json,retry_count,idempotency_key FROM outbox WHERE id=?`, row).Scan(&a.turn.ThreadID, &raw, &a.tries, &key); err == nil {
		if strings.HasPrefix(key, noticePrefix) {
			var notice noticeState
			if json.Unmarshal([]byte(raw), &notice) != nil || notice.Finding == nil || !notice.Finding.allowed(ctx, h) {
				return a, errCardLost
			}
			it, text, ok := notice.Finding.run(ctx, h)
			if !ok {
				return a, errCardLost
			}
			a.route, a.turn.ID, a.turn.ThreadID = notice.Finding.Route, notice.Finding.Turn, it.ThreadID
			a.session, a.node, a.scheduled = it.SessionID, it.NodeID, text
			return a, nil
		}
		err = json.Unmarshal([]byte(raw), &a.route)
	}
	a.turn.ID = cmp.Or(a.route.Shown.Turn, a.route.Woke)
	if err != nil || a.route.ChatType != "p2p" || a.turn.ID == "" || !h.verifiedOwner(ctx, a.route.OwnerScope) {
		return a, cmp.Or(err, error(errCardLost))
	}
	last, _, err := h.store.TurnFor(ctx, takenOverAs(ctx, h, a.turn.ID))
	if err != nil {
		return a, err
	}
	sess, err := h.store.GetSession(ctx, last.Item.SessionID)
	a.session, a.node = sess.ID, sess.NodeID
	return a, err
}

// brought is what goes to Feishu with an answer: of what it marks as ![name](path) the
// pictures. The rest comes as files once it is there.
type brought struct {
	of       hisAnswer
	pictures map[string]string // by what is marked, what Feishu calls it, or "" for a file
	files    []string
	whole    map[string]any // the way to the answer itself, if a card has not room for it
	note     string
}

func bring(ctx context.Context, h *Hub, client FeishuRichClient, row domain.OutboxID, thread domain.ThreadID, md string) (out brought) {
	var note []string
	if a, err := answerOf(ctx, h, row); err == nil {
		if a.scheduled != "" { // never parse a task name or generated notice as the executor's request
			md, thread = a.scheduled, a.turn.ThreadID
		}
		out.of, out.whole = a, a.button(say.T("发全文"), "")
		marked, shows := markedIn(md)
		if a.tries > 0 {
			shows = nil // it may have been a picture that Feishu turned the card down for
		}
		out.pictures = a.show(ctx, h, client, shows)
		for _, link := range marked {
			if out.pictures[link] == "" {
				out.pictures[link] = ""
				out.files = append(out.files, devicePath(link))
			}
		}
		if more := len(out.files) - mostFiles; more > 0 {
			out.files = out.files[:mostFiles]
			note = append(note, say.T("还有 %d 个文件没有发，到网页上拿。", more))
		}
	}
	if where := whereFiles(ctx, h, thread, md); where != "" {
		note = append(note, where)
	}
	if len(note) > 0 {
		out.note = "\n\n> " + strings.Join(note, "\n> ")
	}
	return out
}

// markedIn lists what an answer marks for him, and what of it a card may show: no
// document says that a table takes pictures.
func markedIn(md string) (marked, shows []string) {
	tables := 0
	_ = gast.Walk(parseFeishuGFM([]byte(md)), func(n gast.Node, entering bool) (gast.WalkStatus, error) {
		if _, ok := n.(*extast.Table); ok {
			tables += map[bool]int{true: 1, false: -1}[entering]
		}
		image, ok := n.(*gast.Image)
		if !ok || !entering {
			return gast.WalkContinue, nil
		}
		if link := string(image.Destination); devicePath(link) != "" && !slices.Contains(marked, link) {
			marked = append(marked, link)
			if tables == 0 && len(shows) < mostPictures {
				shows = append(shows, link)
			}
		}
		return gast.WalkContinue, nil
	})
	return marked, shows
}

// devicePath is the file a link leads to next to whoever wrote it, or "".
func devicePath(link string) string {
	for _, scheme := range []string{"file://", "file:", "sandbox:"} {
		if rest, ok := strings.CutPrefix(link, scheme); ok {
			link = rest
			break
		}
	}
	if !onDevice(link) {
		return ""
	}
	link = string(util.UnescapePunctuations([]byte(link)))
	if plain, err := url.PathUnescape(link); err == nil {
		return plain
	}
	return link
}

// show takes to Feishu what a card can show. Whatever keeps it away, it comes as a file.
func (a hisAnswer) show(ctx context.Context, h *Hub, client FeishuRichClient, links []string) map[string]string {
	ctx, cancel := context.WithTimeout(ctx, picturesWait)
	defer cancel()
	got := make([]string, len(links))
	var all sync.WaitGroup
	for i, link := range links {
		all.Go(func() {
			if picture, _, err := a.fetch(ctx, h, devicePath(link), fitsACard); err == nil {
				got[i], _ = client.UploadPicture(ctx, picture)
			}
		})
	}
	all.Wait()
	keys := map[string]string{}
	for i, link := range links {
		keys[link] = got[i]
	}
	return keys
}

var errNotForACard = errors.New("not for a card")

func fitsACard(f protocol.TurnFileResult) error {
	kind, most := pictureKind(f.Data), 12000
	if kind == "image/gif" {
		most = 2000
	}
	size, _, _ := image.DecodeConfig(bytes.NewReader(f.Data)) // nothing for a kind it does not know
	if kind == "" || node.Private(f.Name) || f.Size > feishuMaxPicture || max(size.Width, size.Height) > most {
		return errNotForACard
	}
	return nil
}

// pictureKind tells a picture by how it begins, whatever it is called.
func pictureKind(head []byte) string {
	switch kind := http.DetectContentType(head); {
	case strings.HasPrefix(kind, "image/"):
		return kind
	case bytes.HasPrefix(head, []byte("II*\x00")) || bytes.HasPrefix(head, []byte("MM\x00*")):
		return "image/tiff"
	case len(head) > 12 && slices.Contains([]string{"ftypheic", "ftypheix", "ftypmif1"}, string(head[4:12])):
		return "image/heic"
	}
	return ""
}

func (a hisAnswer) fetch(ctx context.Context, h *Hub, path string, take func(protocol.TurnFileResult) error) (data *bytes.Buffer, name string, err error) {
	for range 2 { // a copy may be put back meanwhile, and the file is elsewhere then
		data = &bytes.Buffer{}
		err = passFile(ctx, h, a.node, protocol.TurnFileParams{SessionID: a.session, Path: path}, data, func(f protocol.TurnFileResult) error {
			name = f.Name
			return take(f)
		})
		if !errors.Is(err, errChanging) {
			break
		}
	}
	return data, cmp.Or(name, filepath.Base(path)), err
}

func (a hisAnswer) button(label, path string) map[string]any {
	return map[string]any{
		"tag": "button", "text": map[string]any{"tag": "plain_text", "content": label}, "type": "default", "width": "fill", "size": "medium", "margin": "4px 0px 0px 0px",
		"behaviors": []map[string]any{{"type": "callback", "value": map[string]any{"action": "send", "reply": string(a.row), "path": path, "thread_id": string(a.turn.ThreadID)}}},
	}
}

// whyNotSent is why something did not get to Feishu, in words for the owner.
func whyNotSent(ctx context.Context, h *Hub, node domain.NodeID, err error) string {
	var api *feishuAPIError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return say.T("传得太慢，没等到。")
	case !errors.As(err, &api):
		return whyNoFile(ctx, h, node, err)
	case api.Code == 99991672:
		return say.T("机器人还没有收发图片和文件的权限。到网页「渠道」页点「补权限」，扫码后再试。")
	}
	return say.T("飞书没有收下（错误码 %d）。", api.Code)
}

// sendFromCard sends the owner what he tapped below an answer.
func sendFromCard(ctx context.Context, h *Hub, value map[string]any, budget time.Duration) *callback.CardActionTriggerResponse {
	row, _ := value["reply"].(string)
	path, _ := value["path"].(string)
	ctx = context.WithoutCancel(ctx)
	a, err := answerOf(ctx, h, domain.OutboxID(row))
	if err != nil {
		return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "error", Content: errCardLost.Error()}}
	}
	done := make(chan *callback.Toast, 1)
	go func() {
		ctx, cancel := context.WithTimeout(ctx, sendWait)
		defer cancel()
		done <- a.send(ctx, h, path)
	}()
	select {
	case toast := <-done:
		return &callback.CardActionTriggerResponse{Toast: toast}
	case <-time.After(budget):
	}
	go func() {
		toast := <-done
		if r := replyTo(ctx, h, a.route); toast.Type == "error" && r.client != nil {
			if err := r.client.ReplyMessage(ctx, r.target, toast.Content); err != nil {
				feishuLog("文件没发成，也没能说明: %v", err)
			}
		}
	}()
	return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "info", Content: say.T("正在发，大的要等一会儿")}}
}

var (
	errHasIt = refusal(say.Later("已经发过了，就在这条对话里"))
	errKey   = errors.New("may hold a key")
)

// tooBigError is a file that Feishu does not take, however often it is sent.
type tooBigError struct{ error }

func (e tooBigError) Unwrap() error { return e.error }

// worthRetrying tells whether one more try may get a file to him.
func worthRetrying(err error) bool {
	var refused *protocol.WireError
	stays := errors.As(err, &refused) && refused.Code == protocol.CodeStays
	return !stays && !errors.As(err, new(tooBigError))
}

// send does what he tapped, and says how it went.
func (a hisAnswer) send(ctx context.Context, h *Hub, path string) *callback.Toast {
	name, err := a.give(ctx, h, path, true)
	switch {
	case errors.Is(err, errHasIt):
		return &callback.Toast{Type: "info", Content: err.Error()}
	case err != nil:
		return &callback.Toast{Type: "error", Content: say.T("「%s」没发成：%s", name, whyNotSent(ctx, h, a.node, err))}
	}
	return &callback.Toast{Type: "success", Content: say.T("「%s」发了，在下面", name)}
}

// give sends him a file, or the answer itself. As it is, he gets it once below an answer,
// by whatever name and from wherever it comes. What may hold a key waits for his tap.
func (a hisAnswer) give(ctx context.Context, h *Hub, path string, tapped bool) (name string, err error) {
	ctx, release := once(ctx, h, "sent-file:"+string(a.row))
	defer release()
	var data *bytes.Buffer
	if path != "" {
		if a.scheduled != "" {
			marked, _ := markedIn(a.scheduled)
			if !slices.ContainsFunc(marked, func(link string) bool { return devicePath(link) == path }) {
				return "", errCardLost
			}
		}
		data, name, err = a.fetch(ctx, h, path, func(f protocol.TurnFileResult) error {
			switch {
			case f.Size == 0:
				return say.Errorf("它是空的，飞书不收")
			case f.Size > feishuMaxFile:
				return tooBigError{say.Errorf("它有 %d MB，飞书最多收 %d MB。要的话到网页上取", (f.Size+1<<20-1)>>20, feishuMaxFile>>20)}
			case !tapped && node.Private(f.Name):
				return errKey
			}
			return nil
		})
	} else {
		var th domain.Thread
		if th, err = h.store.GetThread(ctx, a.turn.ThreadID); err == nil {
			name = strings.ReplaceAll(cmp.Or(feishuTruncatePlain(cleanThreadTitle(th.Title), 40), say.T("全文")), "/", " ") + ".md"
			text := a.scheduled
			if text == "" {
				_, text, _, err = answerTo(ctx, h, a.turn)
			}
			data = bytes.NewBufferString(text)
		}
	}
	if err != nil {
		return name, err
	}
	key := "sent-file:" + string(a.row) + ":" + domain.ComputeHash(name+"\n"+data.String())
	if had, _ := h.store.GetSystemState(ctx, key); had != "" {
		return name, errHasIt
	}
	r := replyTo(ctx, h, a.route)
	rich, ok := r.client.(FeishuRichClient)
	if !ok {
		return name, say.Errorf("机器人没有连上")
	}
	if err = rich.SendFile(ctx, r.target, name, data, key); err != nil {
		return name, err
	}
	if err = h.store.SetSystemState(ctx, key, "1"); err != nil {
		feishuLog("「%s」发了，没能记下来: %v", name, err)
	}
	return name, nil
}

// follow has the files come below their answer, now that it is there. The row outlasts a
// restart, and there is one for each time the answer was asked for.
func (b brought) follow(ctx context.Context, h *Hub) {
	if err := b.queueFiles(ctx, h); err != nil {
		feishuLog("回答里的文件没能记下来要发: %v", err)
	}
}

func (b brought) queueFiles(ctx context.Context, h *Hub) error {
	if len(b.files) == 0 {
		return nil
	}
	row := b.of.route.address()
	row.Files, row.Below = b.files, b.of.row
	payload, _ := json.Marshal(row)
	thread := b.of.turn.ThreadID
	if b.of.scheduled != "" { // a task's notice is not a Feishu conversation
		thread = ""
	}
	if _, err := h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", ThreadID: thread, PayloadJSON: string(payload),
		IdempotencyKey: fmt.Sprint("feishu-files-", b.of.row, ":", b.of.route.Shown.Again)}); err != nil && !errors.Is(err, store.ErrOutboxTaken) {
		return err
	}
	return nil
}

// sendBelow sends the files of an answer. He hears why one did not come, and has it with
// a tap if that can help.
func sendBelow(ctx context.Context, h *Hub, client FeishuRichClient, row domain.OutboxEntry, p OutboxPayload) error {
	a, err := answerOf(ctx, h, p.Below)
	if err != nil {
		return err
	}
	type tap struct{ path, label, named string }
	var why []string
	var taps []tap
	for _, path := range p.Files {
		one, cancel := context.WithTimeout(ctx, sendWait)
		name, err := a.give(one, h, path, false)
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		switch short := feishuTruncatePlain(name, 40); {
		case err == nil || errors.Is(err, errHasIt):
		case errors.Is(err, errKey):
			why = append(why, say.T("「%s」看名字像是存密码或密钥的，没有自动发。要就点下面。", name))
			taps = append(taps, tap{path, say.T("发给我"), say.T("发给我：%s", short)})
		default:
			why = append(why, say.T("「%s」没发成：%s", name, whyNotSent(ctx, h, a.node, err)))
			if worthRetrying(err) {
				taps = append(taps, tap{path, say.T("再发一次"), say.T("再发一次：%s", short)})
			}
		}
	}
	if len(why) == 0 {
		return nil
	}
	in := FeishuReplyCardInput{Markdown: strings.Join(why, "\n\n"), ChatType: a.route.ChatType}
	for _, t := range taps {
		if len(why) > 1 {
			t.label = t.named
		}
		in.Buttons = append(in.Buttons, a.button(t.label, t.path))
	}
	to := replyTo(ctx, h, a.route).target
	_, err = client.SendReplyCards(ctx, to, BuildFeishuReplyCards(in, FeishuCardLinkOptions{WebBaseURL: to.WebBaseURL, Brand: client.Brand(), LinkOpenMode: to.LinkOpenMode}), row.IdempotencyKey)
	return err
}

// sayWithFiles sends an answer that nothing in Feishu waits for.
func sayWithFiles(ctx context.Context, h *Hub, client FeishuRichClient, row domain.OutboxEntry, p OutboxPayload) error {
	got, to := bring(ctx, h, client, row.ID, row.ThreadID, p.Text), replyTo(ctx, h, p).target
	_, err := client.SendReplyCards(ctx, to, BuildFeishuReplyCards(FeishuReplyCardInput{Markdown: p.Text + got.note, ChatType: p.ChatType, Whole: got.whole},
		FeishuCardLinkOptions{WebBaseURL: to.WebBaseURL, Brand: client.Brand(), LinkOpenMode: to.LinkOpenMode, Pictures: got.pictures}), row.IdempotencyKey)
	if err == nil {
		got.follow(ctx, h)
	}
	return err
}
