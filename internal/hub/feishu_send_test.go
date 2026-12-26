package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

var pngStart = "\x89PNG\r\n\x1a\n"

// phoneDesk is the owner's private chat with Alex and a device that is the real
// program, working in a directory of its own.
type phoneDesk struct {
	*testing.T
	h    *Hub
	mock *mockFeishuOpenAPI
	hand *handAdapter
	work string
}

func newPhoneDesk(t *testing.T, showProcess bool) *phoneDesk {
	t.Helper()
	mock := newMockFeishuOpenAPI(t)
	h, _ := setupFeishuLiveHub(t, mock, showProcess)
	t.Cleanup(func() { h.StopFeishu(context.Background()) })
	h.nodes.DisconnectNode("nod_test")
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	work := t.TempDir()
	t.Chdir(work) // what is asked in Feishu names no directory
	return &phoneDesk{T: t, h: h, mock: mock, hand: realDevice(t, h), work: work}
}

func (d *phoneDesk) makes(name, content string) {
	d.Helper()
	path := filepath.Join(d.work, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		d.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		d.Fatal(err)
	}
}

// starts waits for the next turn to reach the executor.
func (d *phoneDesk) starts() protocol.AdapterStartRequest {
	d.Helper()
	select {
	case <-d.hand.started:
	case <-time.After(10 * time.Second):
		d.Fatal("nobody was asked")
	}
	return <-d.hand.asked
}

// asks says something in Feishu and has it answered once meanwhile was done.
func (d *phoneDesk) asks(id, text, answer string, meanwhile func()) SendResult {
	d.Helper()
	res := tellFeishu(d.T, d.h, id, text)
	sid := d.starts().SessionID
	if meanwhile != nil {
		meanwhile()
	}
	d.answers(sid, answer)
	waitForCondition(d.T, 20*time.Second, func() bool { return d.mock.mark(id) == "DONE" }, "the answer in Feishu")
	return res
}

func (d *phoneDesk) answers(sid domain.SessionID, text string) {
	for _, evt := range []protocol.AdapterEvent{{Kind: "started", CLISessionID: "native"}, {Kind: "message", Text: text}, {Kind: "completed"}} {
		evt.SessionID = sid
		d.hand.events <- evt
	}
}

// offers lists the buttons under an answer that would get him something, by what is
// on them. The last card that was sent or changed counts.
func (d *phoneDesk) offers() (labels []string, values map[string]map[string]any) {
	values = map[string]map[string]any{}
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			var inner any
			if strings.HasPrefix(v, "{") && json.Unmarshal([]byte(v), &inner) == nil {
				walk(inner)
			}
		case []any:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			if v["tag"] == "button" {
				raw, _ := json.Marshal(v["behaviors"])
				var does []struct{ Value map[string]any }
				if _ = json.Unmarshal(raw, &does); len(does) == 1 && does[0].Value["action"] == "send" {
					label := v["text"].(map[string]any)["content"].(string)
					if values[label] == nil {
						labels = append(labels, label)
					}
					values[label] = does[0].Value
				}
			}
			for _, item := range v {
				walk(item)
			}
		}
	}
	for _, c := range d.mock.snapshotCalls() {
		walk(c.Body)
	}
	return labels, values
}

func (d *phoneDesk) tapped(label string) string {
	d.Helper()
	_, all := d.offers()
	if all[label] == nil {
		d.Fatalf("there is no button %q", label)
	}
	resp := tap(d.T, d.h, "om_srv_1", all[label])
	if resp.Toast == nil {
		d.Fatal("he hears nothing")
	}
	return resp.Toast.Content
}

// files lists the messages that brought him a file, by what each is under.
func (d *phoneDesk) files() (sent []string) {
	for _, c := range d.mock.snapshotCalls() {
		var m struct {
			Kind    string `json:"msg_type"`
			Content string
		}
		if json.Unmarshal([]byte(c.Body), &m) == nil && m.Kind == "file" && !c.Known {
			sent = append(sent, c.Path+" "+m.Content)
		}
	}
	return sent
}

// "Take a screenshot and let me see it", from the phone.
func TestAPictureInAnAnswerIsThereInFeishu(t *testing.T) {
	for name, shows := range map[string]bool{"显示过程": true, "只回结果": false} {
		t.Run(name, func(t *testing.T) {
			d := newPhoneDesk(t, shows)
			shot := pngStart + strings.Repeat("像素", 900_000) // comes over from the device in several pieces
			d.asks("om_a", "截个图发我看看", "截好了，登录页是这样：\n\n![登录页](./图/shot.png)\n\n`![照写](./图/shot.png)` 是写法。", func() { d.makes("图/shot.png", shot) })
			up := d.mock.took()
			if len(up) != 1 || up[0].Kind != "message" || up[0].Data != shot {
				t.Fatalf("Feishu got %d pictures", len(up))
			}
			got := d.mock.under("om_a")
			if !strings.Contains(got, "截好了，登录页是这样：\n\n![登录页]("+up[0].Key+")") || !strings.Contains(got, "`![照写](./图/shot.png)` 是写法。") {
				t.Errorf("%s", got)
			}
			if labels, _ := d.offers(); len(labels) != 0 || strings.Contains(lastUnder(d.mock, "om_a"), "文件在设备") {
				t.Errorf("he sees it already: %q\n%s", labels, got)
			}
		})
	}
}

// However an executor writes the way to a picture. A table shows its name.
func TestAPictureIsFoundWhereverItIs(t *testing.T) {
	d := newPhoneDesk(t, false)
	answer := "![一](<图 二/a.png>) ![二](file://" + d.work + "/b.png)\n\n> 1. ![三](%E4%B8%89.png)\n\n| 图 |\n|---|\n| ![四](d.png) |\n\n```\n![五](a.png)\n```"
	d.asks("om_a", "都截下来", answer, func() {
		for _, name := range []string{"图 二/a.png", "b.png", "三.png", "d.png"} {
			d.makes(name, pngStart+name)
		}
	})
	got := d.mock.under("om_a")
	for _, up := range d.mock.took() {
		name := map[string]string{"图 二/a.png": "一", "b.png": "二", "三.png": "三"}[strings.TrimPrefix(up.Data, pngStart)]
		if name == "" || !strings.Contains(got, "!["+name+"]("+up.Key+")") {
			t.Errorf("%q", up.Key)
		}
	}
	if len(d.mock.took()) != 3 || !strings.Contains(got, "图片：四 `d.png`") || !strings.Contains(got, "![五](a.png)") {
		t.Errorf("%s", got)
	}
	if labels, _ := d.offers(); !slices.Equal(labels, []string{"发给我：d.png"}) {
		t.Errorf("%q", labels)
	}
}

// The buttons cost the answer none of its words.
func TestTheButtonsHaveRoom(t *testing.T) {
	button := hisAnswer{row: "obx_0123456789abcdef"}.button(strings.Repeat("长", 40), "/"+strings.Repeat("a/", 150))
	in := FeishuReplyCardInput{ChatType: "p2p", WebURL: "https://alex.example.com/c/1", Buttons: slices.Repeat([]map[string]any{button}, mostOffered), Whole: map[string]any{"tag": "button", "whole": "1"}}
	for _, n := range []int{100, 270, 285, 300, 465, 485, 500, 800, 1500} { // most are just short of filling a card or two
		in.Markdown = strings.Repeat("苏州城建于公元前 514 年，伍子胥主持，城门有八座。\n\n", n)
		var all []string
		for _, c := range BuildFeishuReplyCards(in, FeishuCardLinkOptions{}) {
			raw, _ := FeishuCardJSON(c)
			all = append(all, raw)
		}
		cards := strings.Join(all, "")
		whole, notice := strings.Count(cards, `"whole":"1"`), strings.Count(cards, "容量上限")
		if words := strings.Count(cards, "伍子胥"); (words < n) != (whole == 1) || whole != notice || whole > 0 && len(all) < feishuReplyCardMaxSplits {
			t.Fatalf("%d of %d paragraphs on %d cards, %d ways to get all of it, %d times said so", words, n, len(all), whole, notice)
		}
		if strings.Count(all[len(all)-1], `"action":"send"`) != mostOffered || strings.Count(cards, `"action":"send"`) != mostOffered {
			t.Fatalf("%d paragraphs: the buttons are not on the last card", n)
		}
	}
}

// What keeps a picture away takes nothing from the words. They say where it is, and why.
func TestTheWordsComeWithoutAPictureThatCannot(t *testing.T) {
	big := pngStart + strings.Repeat("0", 10<<20)
	for name, tc := range map[string]struct {
		picture string
		code    int
		want    string
		offered bool
	}{
		"没有权限":  {pngStart, 99991672, "补权限", true},
		"太大":    {big, 0, "10 MB", true},
		"不是图":   {"plain words", 0, "图片格式", true},
		"设备上没有": {"", 0, "设备上没有这个文件", false},
	} {
		t.Run(name, func(t *testing.T) {
			d := newPhoneDesk(t, false)
			d.mock.uploadCode = tc.code
			d.asks("om_a", "截个图发我看看", "截好了：![登录页](shot.png)", func() {
				if tc.picture != "" {
					d.makes("shot.png", tc.picture)
				}
			})
			got := d.mock.under("om_a")
			for _, want := range []string{"截好了：图片：登录页 `shot.png`", "文件在设备「mac」", tc.want} {
				if !strings.Contains(got, want) {
					t.Errorf("no %q in %s", want, got)
				}
			}
			if labels, _ := d.offers(); slices.Contains(labels, "发给我：shot.png") != tc.offered {
				t.Errorf("%q", labels)
			}
		})
	}
	t.Run("飞书不收这张卡", func(t *testing.T) {
		d := newPhoneDesk(t, false)
		d.mock.refuseText = "img_v3_"
		feishuOnline(t, d.h)
		d.asks("om_a", "截个图发我看看", "截好了：![登录页](shot.png)", func() { d.makes("shot.png", pngStart) })
		if got := lastUnder(d.mock, "om_a"); !strings.Contains(got, "截好了：图片：登录页 `shot.png`") {
			t.Errorf("%s", got)
		}
	})
}

// "Send me the report", from the phone.
func TestHeGetsAFileFromTheCard(t *testing.T) {
	d := newPhoneDesk(t, true)
	d.makes("旧的.txt", "没动过")
	long := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(d.work, "旧的.txt"), long, long); err != nil {
		t.Fatal(err)
	}
	report := strings.Repeat("%PDF 从零装修\n", 200_000)
	answer := "报告好了：[装修报告](./%E8%A3%85%E4%BF%AE%E6%8A%A5%E5%91%8A.pdf)，底稿是 `底稿.md`（第 3 行起，见 `底稿.md:3`），参考了 `旧的.txt`，密钥在 `.env`，跑的是 `make test`。"
	d.asks("om_a", "把报告发我", answer, func() {
		d.makes("装修报告.pdf", report)
		d.makes("底稿.md", "# 底稿")
		d.makes(".env", "TOKEN=1")
	})
	labels, _ := d.offers()
	if !slices.Equal(labels, []string{"发给我：装修报告.pdf", "发给我：底稿.md"}) {
		t.Fatalf("%q", labels)
	}
	if len(d.mock.took()) != 0 || len(d.files()) != 0 {
		t.Fatal("it came before he asked for it")
	}
	if said := d.tapped("发给我：装修报告.pdf"); !strings.Contains(said, "装修报告.pdf") {
		t.Errorf("%s", said)
	}
	up := d.mock.took()
	if len(up) != 1 || up[0].Name != "装修报告.pdf" || up[0].Kind != "pdf" || up[0].Data != report {
		t.Fatalf("Feishu got %d files", len(up))
	}
	sent := d.files()
	if len(sent) != 1 || sent[0] != fmt.Sprintf(`/open-apis/im/v1/messages/om_a/reply {"file_key":%q}`, up[0].Key) {
		t.Fatalf("%q", sent)
	}
	if said := d.tapped("发给我：装修报告.pdf"); !strings.Contains(said, "发过") {
		t.Errorf("%s", said)
	}
	var taps sync.WaitGroup
	for range 4 {
		taps.Go(func() { d.tapped("发给我：底稿.md") })
	}
	taps.Wait()
	if up, sent = d.mock.took(), d.files(); len(up) != 2 || len(sent) != 2 || up[1].Name != "底稿.md" || up[1].Kind != "stream" {
		t.Fatalf("%d taken in, %d sent", len(up), len(sent))
	}
	// Written anew since, it is another one.
	d.makes("底稿.md", "# 底稿，改过")
	d.tapped("发给我：底稿.md")
	if up = d.mock.took(); len(up) != 3 || up[2].Data != "# 底稿，改过" {
		t.Fatalf("%d taken in", len(up))
	}
}

func TestOnlyAFewFilesAreOffered(t *testing.T) {
	d := newPhoneDesk(t, false)
	var names []string
	d.asks("om_a", "把七章都写了", "写好了：`1.md` `2.md` `3.md` `4.md` `5.md` `6.md` `7.md`", func() {
		for i := range 7 {
			names = append(names, fmt.Sprintf("发给我：%d.md", i+1))
			d.makes(fmt.Sprintf("%d.md", i+1), "一章")
		}
	})
	if labels, _ := d.offers(); !slices.Equal(labels, names[:5]) {
		t.Errorf("%q", labels)
	}
}

func TestATapSaysWhyAFileDoesNotCome(t *testing.T) {
	for name, tc := range map[string]struct {
		spoil func(d *phoneDesk)
		want  string
	}{
		"文件没了": {func(d *phoneDesk) { _ = os.Remove(filepath.Join(d.work, "a.txt")) }, "设备上没有这个文件"},
		"太大": {func(d *phoneDesk) {
			if err := os.Truncate(filepath.Join(d.work, "a.txt"), 30<<20+1); err != nil {
				d.Fatal(err)
			}
		}, "31 MB"},
		"空的":    {func(d *phoneDesk) { d.makes("a.txt", "") }, "空的"},
		"设备不在线": {func(d *phoneDesk) { d.h.nodes.DisconnectNode("nod_mac") }, "不在线"},
		"没有权限":  {func(d *phoneDesk) { d.mock.uploadCode = 99991672 }, "补权限"},
	} {
		t.Run(name, func(t *testing.T) {
			d := newPhoneDesk(t, false)
			d.asks("om_a", "写个说明", "写好了：`a.txt`", func() { d.makes("a.txt", "说明") })
			tc.spoil(d)
			if said := d.tapped("发给我：a.txt"); !strings.Contains(said, tc.want) {
				t.Errorf("%s", said)
			}
			if len(d.files()) != 0 {
				t.Error("something came all the same")
			}
		})
	}
	// Feishu waits three seconds for an answer to a tap. What happens after that is told below.
	t.Run("慢", func(t *testing.T) {
		d := newPhoneDesk(t, false)
		d.asks("om_a", "写个说明", "写好了：`a.txt`", func() { d.makes("a.txt", "说明") })
		_, all := d.offers()
		d.mock.mu.Lock()
		d.mock.slow, d.mock.until, d.mock.uploadCode = "/im/v1/files", make(chan struct{}), 99991672
		d.mock.mu.Unlock()
		resp, err := d.h.handleFeishuCardActionWithBudget(t.Context(), nil, &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_owner"},
			Context:  &callback.Context{OpenMessageID: "om_srv_1", OpenChatID: "oc_dm"},
			Action:   &callback.CallBackAction{Value: all["发给我：a.txt"]},
		}}, 50*time.Millisecond)
		if err != nil || resp.Toast == nil || !strings.Contains(resp.Toast.Content, "正在发") {
			t.Fatalf("%+v %v", resp, err)
		}
		close(d.mock.until)
		waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(d.mock.under("om_a"), "补权限") }, "why it did not come")
	})
}

// An answer that three cards do not hold comes as a whole on request.
func TestTheWholeOfALongAnswerComesAsAFile(t *testing.T) {
	for name, shows := range map[string]bool{"显示过程": true, "只回结果": false} {
		t.Run(name, func(t *testing.T) {
			d := newPhoneDesk(t, shows)
			var long strings.Builder
			for i := range 1500 {
				fmt.Fprintf(&long, "第 %d 段：苏州城建于公元前 514 年，伍子胥主持，城门有八座。\n\n", i+1)
			}
			whole := strings.TrimSpace(long.String())
			d.asks("om_a", "把苏州的历史写全", whole, nil)
			labels, all := d.offers()
			if !slices.Equal(labels, []string{"发全文"}) {
				t.Fatalf("%q", labels)
			}
			if raw, _ := json.Marshal(all["发全文"]); len(raw) > 500 {
				t.Errorf("the button carries the text itself: %d bytes", len(raw))
			}
			d.tapped("发全文")
			up := d.mock.took()
			if len(up) != 1 || !strings.HasSuffix(up[0].Name, ".md") || up[0].Data != whole || len(d.files()) != 1 {
				t.Fatalf("%d taken in, %d sent", len(up), len(d.files()))
			}
			if said := d.tapped("发全文"); !strings.Contains(said, "发过") || len(d.files()) != 1 {
				t.Errorf("%s", said)
			}
		})
	}
	t.Run("装得下就不给", func(t *testing.T) {
		d := newPhoneDesk(t, false)
		d.asks("om_a", "讲讲苏州", strings.Repeat("苏州城建于公元前 514 年。\n\n", 300), nil)
		if labels, _ := d.offers(); len(labels) != 0 {
			t.Errorf("%q", labels)
		}
	})
}

// The Hub starts anew while the work goes on, as with every release.
func TestThePictureIsThereAfterARestartToo(t *testing.T) {
	h, mac, mock, _ := ownerPhone(t)
	mac.answer = func(msg protocol.WireMessage) any {
		var ask protocol.TurnFileParams
		if msg.Method != protocol.MethodTurnFile || json.Unmarshal(msg.Params, &ask) != nil {
			return nil
		}
		return protocol.TurnFileResult{Name: ask.Path, Size: int64(len(pngStart)), Data: []byte(pngStart)}
	}
	tellFeishu(t, h, "om_a", "截个图发我看看")
	mac.version = "test" // or it is taken for one from before it could
	cmd := mac.dispatched(1)
	mac.works(cmd, "cli-1")
	waitForCondition(t, 3*time.Second, func() bool { return keepsCard(t, h, "om_a") }, "the card")
	h = rebootHub(t, h, mac, cmd.SessionID)
	mac.answers(cmd, "截好了：![登录页](shot.png)")
	feishuOnline(t, h)
	waitForCondition(t, 10*time.Second, func() bool { return mock.mark("om_a") == "DONE" }, "the answer")
	up := mock.took()
	if len(up) != 1 || up[0].Data != pngStart || !strings.Contains(mock.under("om_a"), "![登录页]("+up[0].Key+")") {
		t.Errorf("%d pictures\n%s", len(up), mock.under("om_a"))
	}
}

// The executor hears once how to let him see something, and only where it is so.
func TestTheExecutorKnowsHowToShowHimAPicture(t *testing.T) {
	h, mac, _, _ := ownerPhone(t)
	const how = "![说明](路径)"
	res := tellFeishu(t, h, "om_a", "讲讲苏州")
	first := mac.dispatched(1)
	mac.works(first, "cli-1")
	mac.answers(first, "好")
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the end")
	tellFeishu(t, h, "om_b", "再短一点")
	again := mac.dispatched(2)
	mac.answers(again, "好")
	if n, m := strings.Count(first.LedgerBlock, how), strings.Count(again.LedgerBlock, how); n != 1 || m != 0 {
		t.Errorf("told %d times and %d more:\n%s", n, m, first.LedgerBlock)
	}
	if first.SessionID != again.SessionID || strings.Contains(first.PrefixBlock, how) {
		t.Error("it is not for every turn to carry")
	}
	mustSend(t, h, map[string]any{"prompt": "讲讲杭州", "harness": "cc"})
	if web := mac.dispatched(3); strings.Contains(web.LedgerBlock+web.PrefixBlock+web.UserPrompt, how) {
		t.Errorf("%s", web.LedgerBlock)
	}
}

// Somebody Feishu does not vouch for gets words, as before.
func TestNobodyElseGetsPicturesOrFiles(t *testing.T) {
	d := newPhoneDesk(t, false)
	if _, err := d.h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_x", ChatID: "oc_x", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "截个图"}); err != nil {
		t.Fatal(err)
	}
	req := d.starts()
	if strings.Contains(req.LedgerBlock, "![说明](路径)") {
		t.Error("it is told how to show pictures")
	}
	d.makes("shot.png", pngStart)
	d.makes("a.txt", "说明")
	d.answers(req.SessionID, "![图](shot.png) `a.txt`")
	waitForCondition(t, 10*time.Second, func() bool { return d.mock.mark("om_x") == "DONE" }, "the answer")
	if labels, _ := d.offers(); len(labels) != 0 || len(d.mock.took()) != 0 {
		t.Errorf("%q, %d uploads", labels, len(d.mock.took()))
	}
	// Nor does a button do anything for a row that is not from his private chat.
	d.asks("om_a", "写个说明", "写好了：`a.txt`", func() { d.makes("a.txt", "说明") })
	if _, err := d.h.store.Writer().Exec(`UPDATE outbox SET payload_json=json_set(payload_json,'$.chat_type','group') WHERE idempotency_key='feishu-reply-om_a'`); err != nil {
		t.Fatal(err)
	}
	if said := d.tapped("发给我：a.txt"); len(d.files()) != 0 || strings.Contains(said, "发了") {
		t.Errorf("%s", said)
	}
}

// What he waits for may come without a sentence of his to answer: a condition was met.
func TestWhatComesLaterBringsItsPicture(t *testing.T) {
	d := newPhoneDesk(t, false)
	ctx := t.Context()
	feishuOnline(t, d.h)
	res := d.asks("om_a", "构建好了截个图给我", "好，等它。", nil)
	ag, _, err := d.h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := d.h.store.CreateMission(ctx, domain.Mission{Title: "构建", AgentID: ag.ID}, "构建好了截个图给我", nil, nil, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.h.store.Writer().ExecContext(ctx, "UPDATE threads SET mission_id=? WHERE id=?", m.ID, res.ThreadID); err != nil {
		t.Fatal(err)
	}
	if _, _, err = d.h.store.EnqueueMissionMailbox(ctx, m.ID, store.MissionMailboxItem{Instruction: "接着做", AuthorID: "condition", ThreadID: res.ThreadID, NodeName: "mac", Harness: string(domain.HarnessFake)}); err != nil {
		t.Fatal(err)
	}
	if _, sent, err := d.h.DispatchNextMissionItem(ctx, m.ID); err != nil || sent == nil {
		t.Fatal(sent, err)
	}
	sid := d.starts().SessionID
	d.makes("shot.png", pngStart)
	d.makes("build.log", "ok")
	d.answers(sid, "构建好了：![构建页](shot.png)，日志在 `build.log`")
	waitForCondition(t, 10*time.Second, func() bool { return strings.Contains(d.mock.under("om_a"), "构建好了：![构建页](img_v3_1)") }, "the picture")
	if d.tapped("发给我：build.log"); len(d.files()) != 1 {
		t.Errorf("%q", d.files())
	}
}
