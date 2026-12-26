package hub

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	gast "github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const (
	feishuMaxPicture = 10 << 20 // https://open.feishu.cn/document/server-docs/im-v1/image/create
	feishuMaxFile    = 30 << 20 // https://open.feishu.cn/document/server-docs/im-v1/file/create

	mostPictures = 9
	mostOffered  = 5

	// An answer waits for its pictures, but hardly for a device that says nothing.
	picturesWait = 12 * time.Second
	deviceWait   = 3 * time.Second
	sendWait     = 3 * time.Minute
)

// hisAnswer is an answer in the owner's private chat with Alex, by the row of what it
// answers. Nobody else gets anything from a device.
type hisAnswer struct {
	row     domain.OutboxID
	route   OutboxPayload
	turn    domain.Message // the one that began it
	session domain.SessionID
	node    domain.NodeID
	began   time.Time
	tries   int
}

func answerOf(ctx context.Context, h *Hub, row domain.OutboxID) (a hisAnswer, err error) {
	var raw string
	a.row = row
	if err = h.store.Reader().QueryRowContext(ctx, `SELECT thread_id,payload_json,retry_count FROM outbox WHERE id=?`, row).Scan(&a.turn.ThreadID, &raw, &a.tries); err == nil {
		err = json.Unmarshal([]byte(raw), &a.route)
	}
	a.turn.ID = cmp.Or(a.route.Shown.Turn, a.route.Woke)
	if err != nil || a.route.ChatType != "p2p" || a.turn.ID == "" || !h.verifiedOwner(ctx, a.route.OwnerScope) {
		return a, cmp.Or(err, error(errCardLost))
	}
	first, _, err := h.store.TurnFor(ctx, a.turn.ID)
	if err != nil {
		return a, err
	}
	if first.Item.StartedAt != nil {
		a.began = *first.Item.StartedAt
	}
	last, _, err := h.store.TurnFor(ctx, takenOverAs(ctx, h, a.turn.ID))
	if err != nil {
		return a, err
	}
	sess, err := h.store.GetSession(ctx, last.Item.SessionID)
	a.session, a.node = sess.ID, sess.NodeID
	return a, err
}

// brought is what goes to Feishu with an answer.
type brought struct {
	pictures map[string]string // what Feishu calls the ones the answer shows
	buttons  []map[string]any  // for the files of this turn
	whole    map[string]any    // for the answer itself, if a card has not room for it
	note     string            // where the rest is
}

// bring takes what an answer shows to Feishu and offers what else came of its turn.
func bring(ctx context.Context, h *Hub, client FeishuRichClient, row domain.OutboxID, thread domain.ThreadID, md string) (out brought) {
	why, rest := "", []string(nil)
	if a, err := answerOf(ctx, h, row); err == nil {
		out.whole = a.button(say.T("发全文"), "")
		links, names := filesIn(md)
		if a.tries > 0 {
			links = nil // it may have been a picture that Feishu turned the card down for
		}
		if files, err := a.wrote(ctx, h, names); err == nil {
			out.pictures, why = a.show(ctx, h, client, links)
			out.buttons = a.offer(files, out.pictures)
		} else if len(links) > 0 {
			why = whyNotSent(ctx, h, a.node, err)
		}
	}
	if where := whereFiles(ctx, h, thread, md, out.pictures); where != "" {
		rest = append(rest, where)
	}
	if why != "" {
		rest = append(rest, say.T("图没能直接显示：%s", why))
	}
	if len(rest) > 0 {
		out.note = "\n\n> " + strings.Join(rest, "\n> ")
	}
	return out
}

// filesIn lists what may be files in an answer: the pictures it shows, as it links to
// them, and all that it links to, shows or puts in code. Only the device can tell.
func filesIn(md string) (pictures, names []string) {
	src, tables := []byte(md), 0
	name := func(s string) {
		if s != "" && utf8.RuneCountInString(s) <= 500 && !slices.Contains(names, s) {
			names = append(names, s)
		}
	}
	_ = gast.Walk(parseFeishuGFM(src), func(n gast.Node, entering bool) (gast.WalkStatus, error) {
		if _, ok := n.(*extast.Table); ok {
			tables += map[bool]int{true: 1, false: -1}[entering]
		}
		if !entering {
			return gast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *gast.Link:
			name(devicePath(string(n.Destination)))
		case *gast.Image:
			link := string(n.Destination)
			path := devicePath(link)
			name(path)
			if path != "" && tables == 0 && len(pictures) < mostPictures && !slices.Contains(pictures, link) { // no document says that a table takes them
				pictures = append(pictures, link)
			}
		case *gast.CodeSpan:
			name(plainText(n, src))
		case *gast.FencedCodeBlock:
			if n.Lines().Len() == 1 {
				name(strings.TrimSpace(string(n.Lines().Value(src))))
			}
		}
		return gast.WalkContinue, nil
	})
	return pictures, names[:min(len(names), 200)]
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
	if plain, err := url.PathUnescape(link); err == nil {
		return plain
	}
	return link
}

// wrote asks the device which of the names are files that this turn made or changed.
func (a hisAnswer) wrote(ctx context.Context, h *Hub, names []string) ([]protocol.Found, error) {
	if len(names) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, deviceWait)
	defer cancel()
	got, err := turnFile(ctx, h, a.node, protocol.TurnFileParams{SessionID: a.session, Among: names})
	turn := h.now().Sub(a.began)
	return slices.DeleteFunc(got.Found, func(f protocol.Found) bool { return a.began.IsZero() || f.Age > turn }), err
}

// show takes the pictures of an answer to Feishu. why tells what kept one of them away.
func (a hisAnswer) show(ctx context.Context, h *Hub, client FeishuRichClient, links []string) (keys map[string]string, why string) {
	ctx, cancel := context.WithTimeout(ctx, picturesWait)
	defer cancel()
	got, errs := make([]string, len(links)), make([]error, len(links))
	var all sync.WaitGroup
	for i, link := range links {
		all.Go(func() {
			var picture bytes.Buffer
			if errs[i] = a.fetch(ctx, h, devicePath(link), &picture, feishuMaxPicture, nil); errs[i] == nil {
				got[i], errs[i] = client.UploadPicture(ctx, &picture)
			}
		})
	}
	all.Wait()
	keys = map[string]string{}
	for i, link := range links {
		if errs[i] == nil {
			keys[link] = got[i]
		} else if why == "" {
			why = whyNotSent(ctx, h, a.node, errs[i])
		}
	}
	return keys, why
}

func (a hisAnswer) fetch(ctx context.Context, h *Hub, path string, to io.Writer, most int64, look func(protocol.TurnFileResult) error) error {
	return passFile(ctx, h, a.node, protocol.TurnFileParams{SessionID: a.session, Path: path}, to, func(f protocol.TurnFileResult) error {
		switch {
		case f.Size == 0:
			return say.Errorf("它是空的，飞书不收")
		case f.Size > most:
			return say.Errorf("它有 %d MB，飞书最多收 %d MB。要的话到网页上取", (f.Size+1<<20-1)>>20, most>>20)
		case look != nil:
			return look(f)
		}
		return nil
	})
}

// offer has a button for each of the files that he does not see already.
func (a hisAnswer) offer(files []protocol.Found, shown map[string]string) (buttons []map[string]any) {
	had := map[string]bool{}
	for link := range shown {
		for _, f := range files {
			had[f.Path] = had[f.Path] || f.As == devicePath(link)
		}
	}
	for _, f := range files {
		if !had[f.Path] && len(buttons) < mostOffered {
			had[f.Path] = true
			buttons = append(buttons, a.button(say.T("发给我：%s", feishuTruncatePlain(filepath.Base(f.Path), 40)), f.Path))
		}
	}
	return buttons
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
	case api.Code == 234011:
		return say.T("飞书不认它的图片格式。")
	case api.Code == 234039:
		return say.T("它的长宽超过了飞书的上限。")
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

var errHasIt = refusal(say.Later("已经发过了，就在这条对话里"))

// send brings him a file of this turn, or the answer itself. As it is, he gets it once.
func (a hisAnswer) send(ctx context.Context, h *Hub, path string) *callback.Toast {
	key := "sent-file:" + string(a.row) + ":" + path
	ctx, release := once(ctx, h, key)
	defer release()
	before, _ := h.store.GetSystemState(ctx, key)
	name, as := "", ""
	news := func(version string) error {
		if as = version; as == before {
			return errHasIt
		}
		return nil
	}
	var data bytes.Buffer
	var err error
	if path != "" {
		name = filepath.Base(path)
		err = a.fetch(ctx, h, path, &data, feishuMaxFile, func(f protocol.TurnFileResult) error { return news(f.Modified.String()) })
	} else {
		var th domain.Thread
		if th, err = h.store.GetThread(ctx, a.turn.ThreadID); err == nil {
			name = strings.ReplaceAll(cmp.Or(feishuTruncatePlain(cleanThreadTitle(th.Title), 40), say.T("全文")), "/", " ") + ".md"
			_, text, _, e := answerTo(ctx, h, a.turn)
			data.WriteString(text)
			err = cmp.Or(e, news(domain.ComputeHash(text)))
		}
	}
	if err == nil {
		r := replyTo(ctx, h, a.route)
		if rich, ok := r.client.(FeishuRichClient); ok {
			err = rich.SendFile(ctx, r.target, name, &data, key+as)
		} else {
			err = say.Errorf("机器人没有连上")
		}
	}
	if errors.Is(err, errHasIt) {
		return &callback.Toast{Type: "info", Content: err.Error()}
	}
	if err != nil {
		return &callback.Toast{Type: "error", Content: say.T("「%s」没发成：%s", name, whyNotSent(ctx, h, a.node, err))}
	}
	if err = h.store.SetSystemState(ctx, key, as); err != nil {
		feishuLog("「%s」发了，没能记下来: %v", name, err)
	}
	return &callback.Toast{Type: "success", Content: say.T("「%s」发了，在下面", name)}
}

// sayWithFiles sends an answer that nothing in Feishu waits for.
func sayWithFiles(ctx context.Context, h *Hub, client FeishuRichClient, row domain.OutboxEntry, p OutboxPayload) error {
	got, to := bring(ctx, h, client, row.ID, row.ThreadID, p.Text), replyTo(ctx, h, p).target
	_, err := client.SendReplyCards(ctx, to, BuildFeishuReplyCards(FeishuReplyCardInput{Markdown: p.Text + got.note, ChatType: p.ChatType, Buttons: got.buttons, Whole: got.whole},
		FeishuCardLinkOptions{WebBaseURL: to.WebBaseURL, Brand: client.Brand(), LinkOpenMode: to.LinkOpenMode, Pictures: got.pictures}), row.IdempotencyKey)
	return err
}
