package hub

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/node"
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

func newPhoneDesk(t *testing.T, showProcess bool, tune ...func(*node.DaemonConfig)) *phoneDesk {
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
	return &phoneDesk{T: t, h: h, mock: mock, hand: realDevice(t, h, tune...), work: work}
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

// files lists what came as a file below a message, by name.
func (d *phoneDesk) files(id string) (names []string) {
	named := map[string]string{}
	for _, up := range d.mock.took() {
		named[up.Key] = up.Name
	}
	sent, _ := d.mock.repliesTo(id)
	for _, raw := range sent {
		var m struct {
			Kind    string `json:"msg_type"`
			Content string
		}
		var file struct {
			Key string `json:"file_key"`
		}
		if json.Unmarshal([]byte(raw), &m) == nil && m.Kind == "file" && json.Unmarshal([]byte(m.Content), &file) == nil {
			names = append(names, named[file.Key])
		}
	}
	return names
}

// gets waits for files below a message, and that no more come.
func (d *phoneDesk) gets(id string, names ...string) {
	d.Helper()
	for until := time.Now().Add(10 * time.Second); time.Now().Before(until) && (len(d.files(id)) < len(names) || !d.settled()); {
		time.Sleep(20 * time.Millisecond)
	}
	if got := d.files(id); !slices.Equal(got, names) || !d.settled() {
		d.Fatalf("%q came, not %q; %v\n%s", got, names, d.settled(), d.mock.under(id))
	}
}

// DONE acknowledges the text. The separate file job still has to fetch all
// chunks from the device and upload them before it can post the reply.
func (d *phoneDesk) getsUploaded(id, name string, size int) {
	d.Helper()
	start := time.Now()
	waitForCondition(d.T, 20*time.Second, func() bool {
		return len(d.mock.took()) > 0
	}, fmt.Sprintf("upload of %s (%d bytes) after the text reply", name, size))
	up := d.mock.took()
	if len(up) != 1 || up[0].Name != name || len(up[0].Data) != size {
		d.Fatalf("expected one upload of %s (%d bytes), got %d uploads, first %q (%d bytes)", name, size, len(up), up[0].Name, len(up[0].Data))
	}
	d.Logf("received %s (%d bytes) after %s, checking the file reply", name, size, time.Since(start))
	d.gets(id, name)
}

// settled is whether no answer and no file waits to be sent.
func (d *phoneDesk) settled() bool {
	rows, err := d.h.store.ListOutbox(d.Context(), "pending")
	return err == nil && !slices.ContainsFunc(rows, func(row domain.OutboxEntry) bool { return strings.HasPrefix(row.IdempotencyKey, "feishu-") })
}

// reopens is the Hub starting anew, with what it had not noted as done.
func (d *phoneDesk) reopens(rows string, args ...any) {
	d.Helper()
	d.h.StopOutboxWorker()
	d.h.mu.Lock()
	d.h.outboxWorker = nil
	d.h.mu.Unlock()
	if n, err := d.h.store.Writer().ExecContext(d.Context(), rows, args...); err != nil {
		d.Fatal(err)
	} else if n, _ := n.RowsAffected(); n != 1 {
		d.Fatalf("%d rows", n)
	}
	feishuOnline(d.T, d.h)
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
			feishuOnline(t, d.h)
			if d.gets("om_a"); strings.Contains(lastUnder(d.mock, "om_a"), "文件在设备") {
				t.Errorf("he sees it already\n%s", got)
			}
		})
	}
}

// However an executor writes the way to a picture. One in a table comes by itself.
func TestAPictureIsFoundWhereverItIs(t *testing.T) {
	d := newPhoneDesk(t, false)
	feishuOnline(t, d.h)
	answer := "![一](<图 二/a.png>) ![二](file://" + d.work + "/b\\_2.png)\n\n> 1. ![三](%E4%B8%89.png)\n\n| 图 |\n|---|\n| ![四](d.png) |\n\n```\n![五](a.png)\n```"
	d.asks("om_a", "都截下来", answer, func() {
		for _, name := range []string{"图 二/a.png", "b_2.png", "三.png", "d.png"} {
			d.makes(name, pngStart+name)
		}
	})
	d.gets("om_a", "d.png")
	got, n := d.mock.under("om_a"), 0
	for _, up := range d.mock.took() {
		name := map[string]string{"图 二/a.png": "一", "b_2.png": "二", "三.png": "三"}[strings.TrimPrefix(up.Data, pngStart)]
		if name != "" && up.Kind == "message" && strings.Contains(got, "!["+name+"]("+up.Key+")") {
			n++
		}
	}
	if n != 3 || !strings.Contains(got, "四 `d.png`") || !strings.Contains(got, "![五](a.png)") {
		t.Errorf("%d pictures in %s", n, got)
	}
}

// Where a device has its files is its own affair. Alex may run as root there, or have its
// data on a disk of its own.
func TestAPictureCanBeAnywhereOnTheDevice(t *testing.T) {
	for link, want := range map[string]string{
		"/root/.alex/nodes/lab/work/thr_a/图.png": "/root/.alex/nodes/lab/work/thr_a/图.png",
		"/Volumes/data/alex/%E5%9B%BE.png":       "/Volumes/data/alex/图.png",
		"file:///opt/alex/a.png":                 "/opt/alex/a.png",
		"//example.com/a.png":                    "",
		"https://example.com/a.png":              "",
	} {
		if got, _ := feishu.MarkedIn("![图](" + link + ")"); feishu.DevicePath(link) != want || (len(got) == 1) != (want != "") {
			t.Errorf("%s: %q %q", link, feishu.DevicePath(link), got)
		}
	}
}

// "Send me the report", from the phone. It was there already.
func TestAFileHeAsksForComesByItself(t *testing.T) {
	for name, shows := range map[string]bool{"显示过程": true, "只回结果": false} {
		t.Run(name, func(t *testing.T) {
			d := newPhoneDesk(t, shows)
			feishuOnline(t, d.h)
			report, long := strings.Repeat("%PDF 从零装修\n", 200_000), time.Now().Add(-48*time.Hour)
			d.makes("昨天/装修 报告.pdf", report)
			if err := os.Chtimes(filepath.Join(d.work, "昨天/装修 报告.pdf"), long, long); err != nil {
				t.Fatal(err)
			}
			d.asks("om_a", "把昨天那份报告发我", "在这里：![装修报告](<昨天/装修 报告.pdf>)\n\n数字改在 [底稿](底稿.md) 里，见 `底稿.md:3`。", func() { d.makes("底稿.md", "# 底稿") })
			d.getsUploaded("om_a", "装修 报告.pdf", len(report))
			if up := d.mock.took(); len(up) != 1 || up[0].Kind != "pdf" || up[0].Data != report {
				t.Fatalf("Feishu got %d files", len(up))
			}
			got := d.mock.under("om_a")
			if !strings.Contains(got, "在这里：装修报告 `装修 报告.pdf`") || !strings.Contains(got, "文件在设备「mac」") {
				t.Errorf("%s", got)
			}
			// What is only mentioned he is told the place of.
			if labels, _ := d.offers(); len(labels) != 0 {
				t.Errorf("%q", labels)
			}
			answered, sent := -1, -1
			for i, c := range d.mock.snapshotCalls() {
				if answered < 0 && strings.Contains(cardWords(c.Body), "在这里：") {
					answered = i
				}
				if sent < 0 && strings.HasSuffix(c.Path, "/im/v1/files") {
					sent = i
				}
			}
			if answered < 0 || sent < answered {
				t.Errorf("the answer waited for the file: %d, %d", answered, sent)
			}
		})
	}
}

// Named twice, sent again after a restart, or below an answer that is delivered once
// more, a file comes once.
func TestAFileComesOnce(t *testing.T) {
	d := newPhoneDesk(t, false)
	feishuOnline(t, d.h)
	answer := "写好了：![说明](说明.md)，也就是 ![它](" + d.work + "/说明.md)。"
	d.asks("om_a", "写份说明发我", answer, func() { d.makes("说明.md", "# 说明") })
	d.gets("om_a", "说明.md")
	const again = `UPDATE outbox SET status='pending' WHERE json_extract(payload_json,'$.files') IS NOT NULL`
	d.reopens(again)
	d.gets("om_a", "说明.md")
	if _, err := d.h.store.Writer().Exec(`DELETE FROM system_state WHERE key GLOB 'sent-file:*'`); err != nil { // it went off before the file was noted
		t.Fatal(err)
	}
	d.reopens(again)
	d.gets("om_a", "说明.md")
	d.reopens(`UPDATE outbox SET status='pending', retry_count=1, payload_json=json_set(payload_json,'$.text',?) WHERE idempotency_key='feishu-reply-om_a'`, answer)
	d.gets("om_a", "说明.md")
	// Another answer to the same words has its own.
	d.makes("改过.md", "# 改过")
	d.reopens(`UPDATE outbox SET status='pending', payload_json=json_set(payload_json,'$.text','改好了：![说明](改过.md)','$.shown.again',1) WHERE idempotency_key='feishu-reply-om_a'`)
	d.gets("om_a", "说明.md", "改过.md")
	// Asked for once more, it does.
	d.asks("om_b", "再发我一次", "![说明](说明.md)", nil)
	d.gets("om_b", "说明.md")
}

func TestOnlyAFewFilesCome(t *testing.T) {
	d := newPhoneDesk(t, false)
	feishuOnline(t, d.h)
	d.asks("om_a", "把七章都写了发我", "写好了：![](1.md) ![](2.md) ![](3.md) ![](4.md) ![](5.md) ![](6.md) ![](7.md)", func() {
		for i := range 7 {
			d.makes(fmt.Sprintf("%d.md", i+1), fmt.Sprintf("第 %d 章", i+1))
		}
	})
	d.gets("om_a", "1.md", "2.md", "3.md", "4.md", "5.md")
	if got := d.mock.under("om_a"); !strings.Contains(got, "还有 2 个文件") {
		t.Errorf("%s", got)
	}
}

// What a card cannot show comes as a file. How a file begins tells what it is, and
// Feishu is not given all of it to say no.
func TestWhatNoCardShowsComesAsAFile(t *testing.T) {
	wide := pngStart + "\x00\x00\x00\rIHDR\x00\x00\x05\x00\x00\x00\x40\x00\x08\x02\x00\x00\x00"
	wide += string(binary.BigEndian.AppendUint32(nil, crc32.ChecksumIEEE([]byte(wide[12:]))))
	for name, picture := range map[string]string{
		"太大":  pngStart + strings.Repeat("0", 10<<20),
		"不是图": "plain words",
		"太长":  wide,
	} {
		t.Run(name, func(t *testing.T) {
			d := newPhoneDesk(t, false)
			feishuOnline(t, d.h)
			d.asks("om_a", "截个图发我看看", "截好了：![登录页](shot.png)", func() { d.makes("shot.png", picture) })
			d.getsUploaded("om_a", "shot.png", len(picture))
			if up := d.mock.took(); len(up) != 1 || up[0].Data != picture || d.mock.countPathContains("/im/v1/images", "") > d.spinners() {
				t.Errorf("Feishu got %d", len(up))
			}
			if got := d.mock.under("om_a"); !strings.Contains(got, "截好了：登录页 `shot.png`") {
				t.Errorf("%s", got)
			}
		})
	}
	t.Run("飞书不收这张卡", func(t *testing.T) {
		d := newPhoneDesk(t, false)
		d.mock.refuseText = "img_v3_"
		feishuOnline(t, d.h)
		d.asks("om_a", "截个图发我看看", "截好了：![登录页](shot.png)", func() { d.makes("shot.png", pngStart) })
		if d.gets("om_a", "shot.png"); !strings.Contains(d.mock.under("om_a"), "截好了：登录页 `shot.png`") {
			t.Errorf("%s", d.mock.under("om_a"))
		}
	})
	// The words wait for a picture only so long.
	t.Run("一直传不完", func(t *testing.T) {
		d := newPhoneDesk(t, false)
		feishuOnline(t, d.h)
		until := make(chan struct{})
		defer close(until)
		began := time.Now()
		tellFeishu(t, d.h, "om_a", "截个图发我看看")
		sid := d.starts().SessionID
		d.makes("shot.png", pngStart)
		d.mock.mu.Lock()
		d.mock.slow, d.mock.until = "/im/v1/images", until
		d.mock.mu.Unlock()
		d.answers(sid, "截好了：![登录页](shot.png)")
		waitForCondition(t, 20*time.Second, func() bool { return strings.Contains(d.mock.under("om_a"), "截好了：登录页 `shot.png`") }, "the words")
		if took := time.Since(began); took > 16*time.Second {
			t.Errorf("after %s", took)
		}
		d.gets("om_a", "shot.png")
	})
}

func (d *phoneDesk) spinners() (n int) {
	spinner, _ := feishu.GenerateSpinnerGIF()
	for _, c := range d.mock.snapshotCalls() {
		if strings.HasSuffix(c.Path, "/im/v1/images") && strings.Contains(c.Body, string(spinner)) {
			n++
		}
	}
	return n
}

// He hears why a file did not come, and has it with a tap once that is over.
func TestHeHearsWhyAFileDoesNotCome(t *testing.T) {
	const once = "再发一次"
	for name, tc := range map[string]struct {
		spoil, mend func(d *phoneDesk)
		want        string
	}{
		"文件没了":  {func(d *phoneDesk) { _ = os.Remove(filepath.Join(d.work, "a.txt")) }, func(d *phoneDesk) { d.makes("a.txt", "说明") }, "设备上没有这个文件"},
		"空的":    {func(d *phoneDesk) { d.makes("a.txt", "") }, func(d *phoneDesk) { d.makes("a.txt", "说明") }, "空的"},
		"设备不在线": {func(d *phoneDesk) { d.h.nodes.DisconnectNode("nod_mac") }, nil, "不在线"},
		"没有权限":  {func(d *phoneDesk) { d.mock.uploads(99991672) }, func(d *phoneDesk) { d.mock.uploads(0) }, "补权限"},
	} {
		t.Run(name, func(t *testing.T) {
			d := newPhoneDesk(t, false)
			d.asks("om_a", "写个说明发我", "写好了：![说明](a.txt)", func() { d.makes("a.txt", "说明") })
			tc.spoil(d)
			feishuOnline(t, d.h)
			d.gets("om_a")
			got := d.mock.under("om_a")
			if labels, _ := d.offers(); !slices.Equal(labels, []string{once}) || !strings.Contains(got, "「a.txt」没发成") || !strings.Contains(got, tc.want) {
				t.Fatalf("%q\n%s", labels, got)
			}
			if said := d.tapped(once); !strings.Contains(said, tc.want) {
				t.Errorf("%s", said)
			}
			if tc.mend == nil {
				return
			}
			tc.mend(d)
			var taps sync.WaitGroup
			for range 4 {
				taps.Go(func() { d.tapped(once) })
			}
			taps.Wait()
			if d.gets("om_a", "a.txt"); !strings.Contains(d.tapped(once), "发过") {
				t.Error("he is not told that he has it")
			}
		})
	}
	t.Run("几个里有两个", func(t *testing.T) {
		d := newPhoneDesk(t, false)
		feishuOnline(t, d.h)
		d.asks("om_a", "写三份说明发我", "写好了：![一](a.txt) ![二](b.txt) ![三](c.txt)", func() { d.makes("b.txt", "说明") })
		d.gets("om_a", "b.txt")
		if labels, _ := d.offers(); !slices.Equal(labels, []string{once + "：a.txt", once + "：c.txt"}) {
			t.Errorf("%q", labels)
		}
	})
	// Feishu waits three seconds for an answer to a tap. What happens after that is told below.
	t.Run("慢", func(t *testing.T) {
		d := newPhoneDesk(t, false)
		feishuOnline(t, d.h)
		d.mock.uploads(99991672)
		d.asks("om_a", "写个说明发我", "写好了：![说明](a.txt)", func() { d.makes("a.txt", "说明") })
		d.gets("om_a")
		_, all := d.offers()
		d.mock.mu.Lock()
		d.mock.slow, d.mock.until = "/im/v1/files", make(chan struct{})
		d.mock.mu.Unlock()
		resp, err := d.h.handleFeishuCardActionWithBudget(t.Context(), nil, &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_owner"},
			Context:  &callback.Context{OpenMessageID: "om_srv_1", OpenChatID: "oc_dm"},
			Action:   &callback.CallBackAction{Value: all[once]},
		}}, 50*time.Millisecond)
		if err != nil || resp.Toast == nil || !strings.Contains(resp.Toast.Content, "正在发") {
			t.Fatalf("%+v %v", resp, err)
		}
		close(d.mock.until)
		waitForCondition(t, 5*time.Second, func() bool { return strings.Count(d.mock.under("om_a"), "补权限") == 2 }, "why it did not come")
	})
}

// Where another tap would not help, there is nothing to tap.
func TestWhatCannotBeHadHasNoButton(t *testing.T) {
	d := newPhoneDesk(t, false)
	feishuOnline(t, d.h)
	d.asks("om_a", "把这些都发我", "在这里：![表](大.csv) ![包](巨大.zip) ![图](图) ![别处](/etc/hosts) ![说明](说明.md)", func() {
		d.makes("图/a.png", pngStart)
		for name, size := range map[string]int64{"大.csv": 30<<20 + 1, "巨大.zip": 64<<20 + 1} {
			d.makes(name, "")
			if err := os.Truncate(filepath.Join(d.work, name), size); err != nil {
				t.Fatal(err)
			}
		}
	})
	d.gets("om_a")
	got := d.mock.under("om_a")
	for name, why := range map[string]string{"大.csv": "它有 31 MB", "巨大.zip": "超过 64 MB", "图": "这是一个目录", "hosts": "不在允许取用的目录里", "说明.md": "设备上没有这个文件"} {
		if !strings.Contains(got, "「"+name+"」没发成") || !strings.Contains(got, why) {
			t.Errorf("%s: nothing says why\n%s", name, got)
		}
	}
	if labels, _ := d.offers(); !slices.Equal(labels, []string{"再发一次：说明.md"}) {
		t.Errorf("%q", labels)
	}
}

// What its name says holds a password or a key goes up when he taps, and not before,
// neither as a file nor as a picture.
func TestWhatMayHoldAKeyWaitsForHisTap(t *testing.T) {
	d := newPhoneDesk(t, false)
	feishuOnline(t, d.h)
	d.asks("om_a", "把部署要用的都发我", "在这里：![环境](prod.env) ![证书](证书/server.pem) ![步骤](步骤.md)", func() {
		d.makes("prod.env", "TOKEN=x")
		d.makes("证书/server.pem", pngStart)
		d.makes("步骤.md", "# 步骤")
	})
	d.gets("om_a", "步骤.md")
	if up := d.mock.took(); len(up) != 1 {
		t.Fatalf("Feishu got %d", len(up))
	}
	const why = "看名字像是存密码或密钥的，没有自动发"
	if got := d.mock.under("om_a"); !strings.Contains(got, "「prod.env」"+why) || !strings.Contains(got, "「server.pem」"+why) {
		t.Errorf("%s", got)
	}
	if labels, _ := d.offers(); !slices.Equal(labels, []string{"发给我：prod.env", "发给我：server.pem"}) {
		t.Fatalf("%q", labels)
	}
	if said := d.tapped("发给我：prod.env"); !strings.Contains(said, "发了") {
		t.Errorf("%s", said)
	}
	if d.gets("om_a", "步骤.md", "prod.env"); !strings.Contains(d.tapped("发给我：prod.env"), "发过") {
		t.Error("he is not told that he has it")
	}
}

// Words said while a large file goes up do not wait for it.
func TestAFileOnItsWayHoldsNothingBack(t *testing.T) {
	d := newPhoneDesk(t, false)
	feishuOnline(t, d.h)
	until := make(chan struct{})
	arrives := sync.OnceFunc(func() { close(until) })
	defer arrives()
	d.mock.mu.Lock()
	d.mock.slow, d.mock.until = "/im/v1/files", until
	d.mock.mu.Unlock()
	res := d.asks("om_a", "把录像发我", "![录像](a.mp4)", func() { d.makes("a.mp4", "录像") })
	waitForCondition(t, 10*time.Second, func() bool { return d.mock.countPathContains("/im/v1/files", "") == 1 }, "the file to go up")
	followUpInFeishu(t.Context(), d.h, res.ThreadID, "remind-1", "到点了：该开会了")
	waitForCondition(t, 10*time.Second, func() bool { return strings.Contains(d.mock.under("om_a"), "该开会了") }, "the words")
	if d.settled() {
		t.Error("the file is there already")
	}
	arrives()
	d.gets("om_a", "a.mp4")
}

// A file may be written to while it comes over. He gets one of the two, not some of each.
func TestAFileThatChangesOnItsWayIsFetchedOnceMore(t *testing.T) {
	const half = "0123456789"
	for name, most := range map[string]int32{"改了一次": 1, "一直在改": 1000} {
		t.Run(name, func(t *testing.T) {
			h, mac, mock, _ := ownerPhone(t)
			feishuOnline(t, h)
			d := &phoneDesk{T: t, h: h, mock: mock}
			var written atomic.Int32
			mac.answer = func(msg protocol.WireMessage) any {
				var ask protocol.TurnFileParams
				if msg.Method != protocol.MethodTurnFile || json.Unmarshal(msg.Params, &ask) != nil {
					return nil
				}
				if ask.Offset > 0 && written.Load() < most {
					written.Add(1)
				}
				version := int64(written.Load())
				return protocol.TurnFileResult{Name: ask.Path, Size: 2 * int64(len(half)), Modified: time.Unix(version, 0), Data: fmt.Appendf(nil, "%d%s", version, half[1:])}
			}
			mac.drop()
			mac.version = "test" // or it is taken for one from before it could
			mac.connect()
			tellFeishu(t, h, "om_a", "把日志发我")
			cmd := mac.dispatched(1)
			mac.works(cmd, "cli-1")
			mac.answers(cmd, "![日志](a.log)")
			if most == 1 {
				d.gets("om_a", "a.log")
				if up := mock.took(); up[0].Data != "1123456789"+"1123456789" {
					t.Errorf("%q", up[0].Data)
				}
				return
			}
			waitForCondition(t, 10*time.Second, func() bool { return strings.Contains(mock.under("om_a"), "正在变") }, "why it does not come")
			if labels, _ := d.offers(); len(d.files("om_a")) != 0 || !slices.Equal(labels, []string{"再发一次"}) {
				t.Errorf("%q %q", d.files("om_a"), labels)
			}
		})
	}
}

// In a copy he says: make it, let me see it, and put it back when you are done. The
// copy may be gone before the files are sent, and is once he opens the page.
func TestFilesOfACopyAreFoundOnceItIsPutBack(t *testing.T) {
	d := newPhoneDesk(t, false)
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.name", "t"}, {"config", "user.email", "t@t"}, {"commit", "-q", "--allow-empty", "-m", "start"}} {
		if out, err := exec.CommandContext(t.Context(), "git", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	res := d.asks("om_a", "你好", "好", nil)
	mustSend(t, d.h, map[string]any{"prompt": "别的事", "harness": "fake", "cwd": d.work}) // has the directory, so what follows gets a copy
	other := d.starts()
	if _, err := d.h.store.Writer().Exec(`UPDATE sessions SET cwd=?, harness='cc' WHERE id=?`, d.work, res.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_b", ParentID: "om_a", RootID: "om_a", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "画张图，写份说明，做完放回去", ownerBinding: feishuOwnerBinding(d.h.GetFeishuConfig(t.Context()))}); err != nil {
		t.Fatal(err)
	}
	req := d.starts()
	if req.CWD == d.work {
		t.Fatal("it works in his directory")
	}
	d.answers(other.SessionID, "好")
	waitForCondition(t, 20*time.Second, func() bool {
		s, _ := d.h.store.GetSession(t.Context(), other.SessionID)
		return d.h.AtRest(t.Context(), s.ThreadID)
	}, "the other one to end")
	for name, words := range map[string]string{"图.png": pngStart, "说明.md": "说明", "底稿.md": "底稿"} {
		if err := os.WriteFile(filepath.Join(req.CWD, name), []byte(words), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := (backWord{Session: req.SessionID, Entry: "feishu"}).keep(t.Context(), d.h, res.ThreadID); err != nil {
		t.Fatal(err)
	}
	d.answers(req.SessionID, "画好了：![图](图.png)\n\n![说明](说明.md) ![底稿]("+req.CWD+"/底稿.md)")
	waitForCondition(t, 20*time.Second, func() bool { return d.mock.mark("om_b") == "DONE" }, "the answer")
	waitForCondition(t, 20*time.Second, func() bool {
		left, err := d.h.store.CopiesOfThread(t.Context(), res.ThreadID)
		return err == nil && len(left) == 0
	}, "the copy to be put back")
	if _, err := os.Stat(req.CWD); err == nil {
		t.Fatal("it is still there")
	}
	feishuOnline(t, d.h)
	d.gets("om_b", "说明.md", "底稿.md")
	for name, want := range map[string]string{"图.png": pngStart, "说明.md": "说明", req.CWD + "/图.png": pngStart, req.CWD + "/底稿.md:3": "底稿"} {
		w := getFile(t, d.h, req.SessionID, name, nil)
		if w.Code != 200 || w.Body.String() != want {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
		if at := w.Header().Get("Last-Modified"); at != "" { // the page would call it changed since the answer
			t.Errorf("%s: written %s", name, at)
		}
	}
	d.makes("图.png", pngStart+"改过")
	if at := getFile(t, d.h, req.SessionID, "图.png", nil).Header().Get("Last-Modified"); at == "" {
		t.Error("nothing says that it was changed since")
	}
}

// An answer that three cards do not hold says so, and has the way to all of it.
func TestTheWholeHasRoom(t *testing.T) {
	in := feishu.ReplyCardInput{ChatType: "p2p", WebURL: "https://alex.example.com/c/1", Whole: map[string]any{"tag": "button", "whole": "1"}}
	for _, n := range []int{100, 485, 800, 1500} {
		in.Markdown = strings.Repeat("苏州城建于公元前 514 年，伍子胥主持，城门有八座。\n\n", n)
		var all strings.Builder
		for _, c := range feishu.BuildReplyCards(in, feishu.CardLinkOptions{}) {
			raw, _ := feishu.CardJSON(c)
			all.WriteString(raw)
		}
		whole, notice := strings.Count(all.String(), `"whole":"1"`), strings.Count(all.String(), "容量上限")
		if words := strings.Count(all.String(), "伍子胥"); (words < n) != (whole == 1) || whole != notice {
			t.Fatalf("%d of %d paragraphs, %d ways to get all of it, %d times said so", words, n, whole, notice)
		}
	}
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
			if len(up) != 1 || !strings.HasSuffix(up[0].Name, ".md") || up[0].Data != whole || len(d.files("om_a")) != 1 {
				t.Fatalf("%d taken in, %q sent", len(up), d.files("om_a"))
			}
			if said := d.tapped("发全文"); !strings.Contains(said, "发过") || len(d.files("om_a")) != 1 {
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

// Whoever took a turn over made what its answer shows.
func TestWhatIsTakenOverBringsItsFilesToo(t *testing.T) {
	h, mac, mock, _ := ownerPhone(t)
	feishuOnline(t, h)
	d := &phoneDesk{T: t, h: h, mock: mock}
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var made atomic.Value
	made.Store(domain.SessionID("nobody"))
	mac.answer = func(msg protocol.WireMessage) any {
		var ask protocol.TurnFileParams
		if msg.Method != protocol.MethodTurnFile || json.Unmarshal(msg.Params, &ask) != nil || ask.SessionID != made.Load() {
			return nil
		}
		data := map[string]string{"图.png": pngStart, "说明.md": "说明"}[ask.Path]
		return protocol.TurnFileResult{Name: ask.Path, Size: int64(len(data)), Data: []byte(data)}
	}
	mac.drop()
	mac.version = "test" // or it is taken for one from before it could
	mac.connect()
	tellFeishu(t, h, "om_a", "画张图，写份说明发我")
	first := mac.dispatched(1)
	mac.works(first, "cli-1")
	mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
	took := mac.dispatched(2)
	made.Store(took.SessionID)
	mac.works(took, "cli-2")
	mac.answers(took, "画好了：![图](图.png)\n\n![说明](说明.md)")
	waitForCondition(t, 10*time.Second, func() bool { return strings.Contains(mock.under("om_a"), "画好了：![图](img_v3_") }, "the picture")
	d.gets("om_a", "说明.md")
}

// The executor hears once how to let him see something, and only where it is so.
func TestTheExecutorKnowsHowToShowHimAPicture(t *testing.T) {
	h, mac, _, _ := ownerPhone(t)
	const how, where = "![名字](路径)", "Alex 另外给你放文件的那个目录"
	res := tellFeishu(t, h, "om_a", "讲讲苏州")
	first := mac.dispatched(1)
	mac.works(first, "cli-1")
	mac.answers(first, "好")
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the end")
	tellFeishu(t, h, "om_b", "再短一点")
	again := mac.dispatched(2)
	mac.answers(again, "好")
	if n, m := strings.Count(first.LedgerBlock, how), strings.Count(again.LedgerBlock, how); n != 1 || m != 0 || !strings.Contains(first.LedgerBlock, where) {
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

// So does a turn that was asked for on the page, once he says something in between in Feishu.
func TestTheExecutorKnowsItFromWordsInBetweenToo(t *testing.T) {
	h, mac, _, _ := ownerPhone(t)
	first := chat(t, h, "整理手册", nil)
	cmd := mac.dispatched(1)
	mac.works(cmd, "cli-1")
	waitForCondition(t, 3*time.Second, func() bool {
		s, _ := h.store.GetSession(t.Context(), cmd.SessionID)
		return s.Status == domain.SessionRunning
	}, "the turn to run")
	held := tellFeishu(t, h, "om_a", "整理好发我")
	mustSteer(t, h, held)
	if held.ThreadID != first.ThreadID {
		t.Fatalf("%+v", held)
	}
	var told protocol.SteerTurnParams
	if mac.wait(protocol.MethodSteerTurn, 1, &told); !strings.Contains(told.Prompt, "![名字](路径)") {
		t.Errorf("%s", told.Prompt)
	}
}

// Somebody Feishu does not vouch for gets words, as before.
func TestNobodyElseGetsPicturesOrFiles(t *testing.T) {
	d := newPhoneDesk(t, false)
	if _, err := d.h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_x", ChatID: "oc_x", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "截个图"}); err != nil {
		t.Fatal(err)
	}
	req := d.starts()
	if strings.Contains(req.LedgerBlock, "![名字](路径)") {
		t.Error("it is told how to show pictures")
	}
	d.makes("shot.png", pngStart)
	d.makes("a.txt", "说明")
	d.answers(req.SessionID, "![图](shot.png) ![说明](a.txt)")
	waitForCondition(t, 10*time.Second, func() bool { return d.mock.mark("om_x") == "DONE" }, "the answer")
	feishuOnline(t, d.h)
	if d.gets("om_x"); len(d.mock.took()) != 0 {
		t.Errorf("%d uploads", len(d.mock.took()))
	}
	// Nor does anything come, or a button do something, for a row that is not from his private chat.
	d.asks("om_a", "写个说明发我", "写好了：![说明](b.txt)", nil)
	d.gets("om_a")
	d.makes("b.txt", "说明")
	if _, err := d.h.store.Writer().Exec(`UPDATE outbox SET payload_json=json_set(payload_json,'$.chat_type','group') WHERE idempotency_key='feishu-reply-om_a'`); err != nil {
		t.Fatal(err)
	}
	said := d.tapped("再发一次")
	d.reopens(`UPDATE outbox SET status='pending' WHERE json_extract(payload_json,'$.files') IS NOT NULL`)
	time.Sleep(time.Second)
	if len(d.files("om_a")) != 0 || strings.Contains(said, "发了") {
		t.Errorf("%s", said)
	}
}

// What he waits for may come without a sentence of his to answer: a condition was met, or
// it is time for something. There were files before that.
func TestWhatComesLaterBringsItsPicture(t *testing.T) {
	d := newPhoneDesk(t, false)
	ctx := t.Context()
	feishuOnline(t, d.h)
	res := d.asks("om_a", "先给我草稿，构建好了截个图给我", "好，等它。![草稿](draft.md)", func() { d.makes("draft.md", "草稿") })
	d.gets("om_a", "draft.md")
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
	d.answers(sid, "构建好了：![构建页](shot.png)\n\n![日志](build.log)")
	waitForCondition(t, 10*time.Second, func() bool { return strings.Contains(d.mock.under("om_a"), "构建好了：![构建页](img_v3_") }, "the picture")
	d.gets("om_a", "draft.md", "build.log")
	followUpInFeishu(ctx, d.h, res.ThreadID, "remind-1", "到点了：该开会了")
	waitForCondition(t, 10*time.Second, func() bool { return strings.Contains(d.mock.under("om_a"), "该开会了") }, "the reminder")
}
