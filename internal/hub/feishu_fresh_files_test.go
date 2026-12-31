package hub

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

// The album fixture serves an image for every key. Serve two distinct
// UTF-8 CSV bodies for file downloads, with Feishu's binary content type.
type albumFiles struct{}

func (albumFiles) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.Path, "/resources/") && r.URL.Query().Get("type") == "file" {
		body := "item,qty\nold,1\n"
		if strings.HasSuffix(r.URL.Path, "/file_latest") {
			body = "item,qty\nnew,8\n"
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/octet-stream"}}, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: r}, nil
	}
	return http.DefaultTransport.RoundTrip(r)
}

// Two uploads of the same shape. The first has an answer and a native
// transcript. The second must not be answered from either.
func previousAlbum(t *testing.T, h *Hub, mac *stopDevice, conn *feishuWire) protocol.DispatchCommandParams {
	t.Helper()
	h.getFeishuClient(t.Context()).(*feishu.OpenLarkClient).HTTPClient.Transport = albumFiles{}
	conn.shows(t, "om_old_image")
	conn.send(t, "om_old_file", "", "file", map[string]string{"file_key": "file_old", "file_name": "old-ledger.csv"})
	conn.says(t, "om_old_words", "这是旧材料，核对上一份清单")
	cmd := mac.dispatched(1)
	if len(cmd.Attachments) != 2 {
		t.Fatalf("old batch: %+v", cmd.Attachments)
	}
	mac.works(cmd, "old-native")
	mac.answers(cmd, "旧批次核对结果 731")
	settled(t, h, cmd.ThreadID)
	return cmd
}

func TestFeishuMissingBatchNeverUsesPreviousMaterials(t *testing.T) {
	h, mac, mock, conn := album(t, 150*time.Millisecond)
	old := previousAlbum(t, h, mac, conn)
	conn.shows(t, "om_current_image")
	conn.send(t, "om_current_file", "", "file", map[string]string{"file_key": "invalid/key", "file_name": "current-ledger.csv"})
	waitForCondition(t, 4*time.Second, func() bool { return strings.Contains(mock.under("om_current_file"), "没读到") }, "the owner to know a file could not be read")
	if text := mock.under("om_current_file"); !strings.Contains(text, "current-ledger.csv") || !strings.Contains(text, "图片") || !strings.Contains(text, "整批都没有交给助手") || strings.Contains(text, "old-ledger.csv") {
		t.Errorf("unclear batch failure: %s", text)
	}
	waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_current_image") == "ERROR" }, "a failure mark on the image as well")
	if cards, _ := mock.repliesTo("om_current_image"); len(cards) != 0 {
		t.Fatal("a duplicate explanation went under the picture")
	}
	mac.noMore(1)
	setTestNow(h, h.now().Add(20*time.Second))
	const question = "请只读刚才发的两份样例，报出图片中的三位数字、CSV 中 qty 的总和。读不到的请明确写明，不要猜"
	conn.says(t, "om_current_words", question)
	next := mac.dispatched(2)
	if next.ThreadID == old.ThreadID || next.ResumeRef != "" || len(next.Attachments) != 0 || !strings.Contains(next.UserPrompt, "这批附件没有送达") || !strings.Contains(next.UserPrompt, question) {
		t.Errorf("fresh question uses old conversation=%t resume=%q files=%d prompt=%q", next.ThreadID == old.ThreadID, next.ResumeRef, len(next.Attachments), next.UserPrompt)
	}
	for _, private := range []string{"old-ledger.csv", "current-ledger.csv", "旧批次核对结果", "这是旧材料", "731"} {
		if strings.Contains(next.UserPrompt+next.LedgerBlock, private) {
			t.Errorf("old words or names repeated: %s", private)
		}
	}
	mac.answers(next, "读不到，请重发")
	settled(t, h, next.ThreadID)
	conn.says(t, "om_current_words", question)
	conn.says(t, "om_after", "另一个问题")
	after := mac.dispatched(3)
	if strings.Contains(after.UserPrompt, "这批附件没有送达") || len(after.Attachments) > 0 {
		t.Fatalf("failure was carried indefinitely: %q", after.UserPrompt)
	}
	mac.noMore(3)
}

func TestFeishuFreshBatchWaitsForTypedQuestion(t *testing.T) {
	h, mac, _, conn := album(t, time.Second)
	old := previousAlbum(t, h, mac, conn)
	conn.shows(t, "om_new_image")
	conn.send(t, "om_new_file", "", "file", map[string]string{"file_key": "file_latest", "file_name": "latest.csv"})
	time.Sleep(1500 * time.Millisecond) // past the single-photo wait, within the time for a batch
	conn.says(t, "om_new_words", "请读这批资料")
	next := mac.dispatched(2)
	if next.ThreadID == old.ThreadID || next.ResumeRef != "" || len(next.Attachments) != 2 || next.UserPrompt != "请读这批资料" || strings.Contains(next.LedgerBlock, "旧批次核对结果") {
		t.Fatalf("fresh batch: reused=%t, resume=%q, files=%+v, prompt=%q", next.ThreadID == old.ThreadID, next.ResumeRef, next.Attachments, next.UserPrompt)
	}
	for i, a := range next.Attachments {
		if a.Earlier || a.ID == old.Attachments[i].ID {
			t.Fatalf("resubmitted earlier attachment: %+v", a)
		}
	}
	_, f, err := h.assets.Open(t.Context(), next.Attachments[1].ID, domain.VisibilityPrivate)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil || string(got) != "item,qty\nnew,8\n" {
		t.Fatalf("wrong CSV: %q %v", got, err)
	}
	mac.answers(next, "本批资料已收到")
	settled(t, h, next.ThreadID)
	mac.noMore(2)
}

func TestFeishuFileBatchStopsAtThePrivateBoundary(t *testing.T) {
	now := time.Now()
	event := func(at time.Time) *feishuTaken {
		ev := FeishuInboundEvent{ChatType: "p2p", ChatID: "oc_same", ThreadID: "topic", SenderID: "ou_owner", ownerBinding: "current", sentAt: at, MsgType: "text", Text: "核对本批"}
		return &feishuTaken{ev: ev, reply: &feishuReply{route: OutboxPayload{OwnerScope: "current"}}}
	}
	first := event(now)
	first.ev.MsgType = "image"
	first.ev.resources = feishu.MessageResources("om_a", "image", `{"image_key":"photo"}`)
	if !event(now.Add(20 * time.Second)).goesWith(first) {
		t.Fatal("lost a prompt sent after 20 seconds")
	}
	for name, change := range map[string]func(*feishuTaken){
		"another sender":            func(t *feishuTaken) { t.ev.SenderID = "ou_other" },
		"another binding":           func(t *feishuTaken) { t.ev.ownerBinding = "changed" },
		"unverified":                func(t *feishuTaken) { t.reply.route.OwnerScope = "" },
		"another DM":                func(t *feishuTaken) { t.ev.ChatID = "oc_other" },
		"another topic":             func(t *feishuTaken) { t.ev.ThreadID = "topic-2" },
		"another bot":               func(t *feishuTaken) { t.ev.bot = &botConnection{scope: "other"} },
		"another quote":             func(t *feishuTaken) { t.ev.ParentID = "om_other" },
		"group":                     func(t *feishuTaken) { t.ev.ChatType = "group" },
		"older":                     func(t *feishuTaken) { t.ev.sentAt = now.Add(-time.Second) },
		"expired":                   func(t *feishuTaken) { t.ev.sentAt = now.Add(feishu.FileWindow) },
		"explicit new conversation": func(t *feishuTaken) { t.ev.Text = "/new" },
	} {
		next := event(now.Add(time.Second))
		change(next)
		if next.goesWith(first) {
			t.Errorf("joined %s", name)
		}
	}
	first.ev.firstPart = now.Add(-55 * time.Second)
	if event(now.Add(10 * time.Second)).goesWith(first) {
		t.Fatal("another file extended the batch indefinitely")
	}
	saved := keepEvent(first.ev).event(nil)
	if !saved.firstPart.Equal(first.ev.firstPart) || !saved.sentAt.Equal(first.ev.sentAt) {
		t.Fatal("restart reset the time limit")
	}
}

func TestFeishuFailureIsForOneNearbyMessageOnly(t *testing.T) {
	for _, tc := range []struct {
		name  string
		delay time.Duration
		text  string
		want  bool
	}{
		{"restart", 20 * time.Second, "请核对最新内容", true},
		{"too late", time.Minute + time.Second, "平常的话", false},
		{"new topic", 20 * time.Second, "/new 在这里听我说", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, mac, mock, conn := album(t, 0)
			conn.send(t, "om_bad", "", "file", map[string]string{"file_key": "invalid/key", "file_name": "private.csv"})
			waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_bad"), "没读到") }, "a real rejection")
			h = rebootHub(t, h, mac)
			setTestNow(h, h.now().Add(tc.delay))
			conn = connectFeishu(t, h)
			conn.says(t, "om_later", tc.text)
			turn := mac.dispatched(1)
			if strings.Contains(turn.UserPrompt, "这批附件没有送达") != tc.want || strings.Contains(turn.UserPrompt+turn.LedgerBlock, "private.csv") || len(turn.Attachments) != 0 {
				t.Fatalf("wrong context: %q + %v", turn.UserPrompt, turn.Attachments)
			}
		})
	}
}

func TestFeishuMissingPartNeverLooksLikeACompleteBatch(t *testing.T) {
	h, mac, mock, conn := album(t, time.Second)
	conn.shows(t, "om_only_one")
	conn.send(t, "om_broken", "", "file", map[string]string{"file_name": "missing.csv"})
	conn.says(t, "om_question", "把两份资料对照一下")
	waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_question"), "整批都没有交给助手") }, "one explanation on the question")
	mac.noMore(0)
	if threadCount(t, h) != 0 {
		t.Fatal("started a conversation with half a batch")
	}
}

func TestFeishuRetractingEarlierPartWhileBatchWaits(t *testing.T) {
	h, mac, mock, conn := album(t, time.Second)
	conn.shows(t, "om_earlier")
	conn.shows(t, "om_kept")
	waitForCondition(t, 3*time.Second, func() bool {
		return sentenceWith(t.Context(), h, "om_earlier") == "om_kept" && !h.feishuLive.knows("om_earlier")
	}, "the first picture to be held with the second")
	takeBackInFeishu(t, conn, "om_earlier")
	conn.says(t, "om_question", "对照这两张图")
	next := mac.dispatched(1)
	if len(next.Attachments) != 0 || !strings.Contains(next.UserPrompt, "这批附件没有送达") {
		t.Fatalf("retracted material was still submitted: %q with %+v", next.UserPrompt, next.Attachments)
	}
	if !strings.Contains(mock.under("om_kept"), "已撤回") {
		t.Fatalf("withdrawal not explained: %s", mock.under("om_kept"))
	}
}
