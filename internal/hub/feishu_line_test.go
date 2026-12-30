package hub

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

// send hands a message of the owner to the long connection and comes back as
// soon as Feishu has its receipt. It returns how long that took.
func (w *feishuWire) send(t *testing.T, id, parent, kind string, content any) time.Duration {
	t.Helper()
	text, _ := json.Marshal(content)
	raw, _ := json.Marshal(map[string]any{"schema": "2.0", "header": map[string]any{"event_id": "evt_" + id, "event_type": "im.message.receive_v1"},
		"event": map[string]any{"sender": map[string]any{"sender_id": map[string]any{"open_id": "ou_owner"}, "sender_type": "user"},
			"message": map[string]any{"message_id": id, "parent_id": parent, "root_id": parent, "chat_id": "oc_dm", "chat_type": "p2p", "message_type": kind, "content": string(text), "create_time": fmt.Sprint(time.Now().UnixMilli())}}})
	began := time.Now()
	if _, err := w.Do(t.Context(), raw); err != nil {
		t.Fatal(err)
	}
	return time.Since(began)
}

func (w *feishuWire) says(t *testing.T, id, text string) time.Duration {
	t.Helper()
	return w.send(t, id, "", "text", map[string]string{"text": text})
}

func (w *feishuWire) shows(t *testing.T, id string) {
	t.Helper()
	w.send(t, id, "", "image", map[string]string{"image_key": "img_" + id})
}

// album is the desk with the phone connected and pictures that can be fetched.
func album(t *testing.T, patience time.Duration) (*Hub, *stopDevice, *mockFeishuOpenAPI, *feishuWire) {
	t.Helper()
	h, mac, mock, _ := ownerPhone(t)
	h.assets = feishu.NewAssetStore(h.store, t.TempDir(), 1<<20)
	h.feishuLive.patience = patience
	mock.mu.Lock()
	mock.resourceStatus = 200
	mock.mu.Unlock()
	return h, mac, mock, connectFeishu(t, h)
}

// Feishu sends a message again after three seconds without a receipt, and the
// owner wonders whether anybody heard. So both the receipt and the mark come
// before Alex thinks about what the sentence belongs to.
func TestFeishuHearsBackBeforeAlexThinks(t *testing.T) {
	h, mac, mock, conn := album(t, 0)
	d := sorted(t, h)
	d.says(decide.New, "", 1)
	think := make(chan struct{})
	d.mu.Lock()
	d.hang = think
	d.mu.Unlock()
	// It is only asked when there is something to choose from.
	chat(t, h, "核对发布清单", map[string]string{"harness": "cc"})
	mac.dispatched(1)
	if took := conn.says(t, "om_a", "整理值班手册"); took > time.Second {
		t.Fatalf("the receipt took %v", took)
	}
	waitForCondition(t, 2*time.Second, func() bool { return mock.mark("om_a") == "OnIt" }, "the mark")
	conn.says(t, "om_a", "整理值班手册") // the same message once more
	conn.says(t, "om_b", "顺便查一下机票")
	waitForCondition(t, 2*time.Second, func() bool { return mock.mark("om_b") == "OnIt" }, "the mark on the second")
	if n := mac.count(protocol.MethodDispatchCommand); n > 1 {
		t.Fatal("wrong fixture: it did not think")
	}
	close(think)
	waitForCondition(t, 5*time.Second, func() bool {
		_, err := h.store.GetMessageByExternalID(t.Context(), "om_b")
		return err == nil
	}, "both to begin")
	first, err := h.store.GetMessageByExternalID(t.Context(), "om_a")
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.store.GetMessageByExternalID(t.Context(), "om_b")
	if err != nil || second.CreatedAt.Before(first.CreatedAt) {
		t.Fatalf("out of order: %v %v %v", first.CreatedAt, second.CreatedAt, err)
	}
	if n := threadCount(t, h); n != 3 {
		t.Fatalf("%d conversations", n)
	}
}

// The first sentence takes longer to look at than the second.
func TestFeishuTakesSentencesInTheOrderTheyWereSaid(t *testing.T) {
	h, _, mock, conn := album(t, 0)
	mock.mu.Lock()
	mock.slow = "/messages/om_old"
	mock.mu.Unlock()
	conn.send(t, "om_a", "om_old", "text", map[string]string{"text": "整理值班手册"})
	conn.says(t, "om_b", "/new 顺便查一下机票")
	var said []string
	waitForCondition(t, 5*time.Second, func() bool {
		rows, err := h.store.Reader().QueryContext(t.Context(), `SELECT external_msg_id FROM messages WHERE external_msg_id<>'' ORDER BY rowid`)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		for said = nil; rows.Next(); {
			var id string
			if err = rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			said = append(said, id)
		}
		return len(said) == 2 && rows.Err() == nil
	}, "both to begin")
	if said[0] != "om_a" {
		t.Fatalf("taken in the order %q", said)
	}
}

// Feishu has its receipt, so nobody will bring this sentence again.
func TestFeishuSentenceOutlivesARestart(t *testing.T) {
	h, mac, mock, conn := album(t, 0)
	d := sorted(t, h)
	d.says(decide.New, "", 1)
	think := make(chan struct{})
	defer close(think)
	d.mu.Lock()
	d.hang = think
	d.mu.Unlock()
	chat(t, h, "核对发布清单", map[string]string{"harness": "cc"})
	mac.done(mac.dispatched(1))
	conn.says(t, "om_a", "整理值班手册")
	waitForCondition(t, 2*time.Second, func() bool { return mock.mark("om_a") == "OnIt" }, "the mark")
	if threadCount(t, h) != 1 {
		t.Fatal("wrong fixture: it did not think")
	}
	h = rebootHub(t, h, mac)
	d.mu.Lock()
	d.hang = nil
	d.mu.Unlock()
	mac.drop()
	h.StartOutboxWorker(t.Context())
	t.Cleanup(h.StopOutboxWorker)
	time.Sleep(300 * time.Millisecond) // the device comes back a little later than the Hub
	mac.connect()
	cmd := mac.dispatched(2)
	if cmd.UserPrompt != "整理值班手册" {
		t.Fatalf("%q", cmd.UserPrompt)
	}
	mac.answers(cmd, "手册分三章")
	waitForCondition(t, 5*time.Second, func() bool {
		return mock.mark("om_a") == "DONE" && strings.Contains(mock.under("om_a"), "手册分三章")
	}, "the answer")
	if n := mac.count(protocol.MethodDispatchCommand); n != 2 || threadCount(t, h) != 2 {
		t.Fatalf("%d turns in %d conversations", n, threadCount(t, h))
	}
}

func TestFeishuPictureGoesWithTheWordsAfterIt(t *testing.T) {
	for name, tc := range map[string]struct {
		pictures []string
		say      func(t *testing.T, conn *feishuWire)
		prompt   string
	}{
		"图再加字":   {[]string{"om_p1"}, func(t *testing.T, conn *feishuWire) { conn.says(t, "om_say", "这张图说的是什么") }, "这张图说的是什么"},
		"两张图再加字": {[]string{"om_p1", "om_p2"}, func(t *testing.T, conn *feishuWire) { conn.says(t, "om_say", "比一下这两张") }, "比一下这两张"},
		"引用这张图来问": {[]string{"om_p1"}, func(t *testing.T, conn *feishuWire) {
			conn.send(t, "om_say", "om_p1", "text", map[string]string{"text": "左上角是什么"})
		}, "左上角是什么"},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac, mock, conn := album(t, 20*time.Second)
			h.StartOutboxWorker(t.Context()) // sends what is done before its card is there
			t.Cleanup(h.StopOutboxWorker)
			for _, id := range tc.pictures {
				conn.shows(t, id)
				waitForCondition(t, 2*time.Second, func() bool { return mock.mark(id) == "OnIt" }, "the mark on the picture")
			}
			tc.say(t, conn)
			cmd := mac.dispatched(1)
			if cmd.UserPrompt != tc.prompt || len(cmd.Attachments) != len(tc.pictures) {
				t.Fatalf("%q with %d pictures", cmd.UserPrompt, len(cmd.Attachments))
			}
			mac.answers(cmd, "是一张日程表")
			waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_say") == "DONE" }, "the answer")
			for _, id := range tc.pictures {
				if cards, _ := mock.repliesTo(id); len(cards) != 0 || mock.mark(id) != "" {
					t.Errorf("%s: %d answers, marked %q", id, len(cards), mock.mark(id))
				}
			}
			if n := mac.count(protocol.MethodDispatchCommand); n != 1 || threadCount(t, h) != 1 {
				t.Fatalf("%d turns in %d conversations", n, threadCount(t, h))
			}
			// Whoever points at the picture later means the same matter.
			conn.send(t, "om_later", tc.pictures[0], "text", map[string]string{"text": "右下角呢"})
			if again := mac.dispatched(2); again.ThreadID != cmd.ThreadID {
				t.Fatal("lost the conversation the picture went to")
			}
		})
	}
}

// What comes after a picture need not have to do with it.
func TestFeishuPictureStaysAloneWhenItShould(t *testing.T) {
	picture := func(t *testing.T, h *Hub, mac *stopDevice) {
		t.Helper()
		cmd := mac.dispatched(1)
		th, err := h.store.GetThread(t.Context(), cmd.ThreadID)
		if err != nil || !strings.HasPrefix(th.Title, "图片 · ") || len(cmd.Attachments) != 1 {
			t.Fatalf("%q with %d pictures: %v", th.Title, len(cmd.Attachments), err)
		}
	}
	t.Run("没等到字", func(t *testing.T) {
		h, mac, mock, conn := album(t, 2*time.Second)
		conn.shows(t, "om_p1")
		waitForCondition(t, 1500*time.Millisecond, func() bool { return mock.mark("om_p1") == "OnIt" }, "the mark while it waits")
		picture(t, h, mac)
	})
	t.Run("后面是命令", func(t *testing.T) {
		h, mac, mock, conn := album(t, 20*time.Second)
		conn.shows(t, "om_p1")
		conn.says(t, "om_help", "/help")
		picture(t, h, mac)
		waitForCondition(t, 3*time.Second, func() bool { return mock.mark("om_help") == "DONE" }, "the help")
	})
	t.Run("后面引用的是别的", func(t *testing.T) {
		_, mac, _, conn := album(t, 20*time.Second)
		conn.says(t, "om_a", "整理值班手册")
		mac.rest(1)
		conn.shows(t, "om_p1")
		conn.send(t, "om_b", "om_a", "text", map[string]string{"text": "加一节交接"})
		if alone := mac.rest(2); len(alone.Attachments) != 1 || strings.Contains(alone.UserPrompt, "交接") {
			t.Fatalf("%+v", alone)
		}
		// A new session gets the picture as one of the files from before.
		if next := mac.dispatched(3); slices.ContainsFunc(next.Attachments, func(a protocol.AttachmentRef) bool { return !a.Earlier }) {
			t.Fatalf("%+v", next)
		}
	})
	t.Run("等的时候撤回了", func(t *testing.T) {
		h, mac, mock, conn := album(t, 20*time.Second)
		conn.shows(t, "om_p1")
		waitForCondition(t, 2*time.Second, func() bool { return mock.mark("om_p1") == "OnIt" }, "the mark while it waits")
		if err := conn.deliver(t, `{"schema":"2.0","header":{"event_id":"evt_back","event_type":"im.message.recalled_v1"},"event":{"message_id":"om_p1","chat_id":"oc_dm"}}`); err != nil {
			t.Fatal(err)
		}
		waitForCondition(t, 2*time.Second, func() bool { return len(pendingRows(t, h)) == 0 }, "it to be let go")
		if cards, _ := mock.repliesTo("om_p1"); len(cards) != 0 || mac.count(protocol.MethodDispatchCommand) != 0 || threadCount(t, h) != 0 {
			t.Fatalf("worked on it anyway: %q", cards)
		}
		mac.drop()
	})
}

// A voice message is not a sentence, and what Feishu sends instead of one means
// nothing to a model.
func TestFeishuSaysWhatItCannotRead(t *testing.T) {
	h, mac, mock, conn := album(t, 0)
	for kind, want := range map[string]string{"audio": "听不了语音", "media": "看不了视频", "sticker": "看不了"} {
		if err := feishuDelivers(t, conn, "om_"+kind, "oc_dm", "p2p", "ou_owner", kind, `{"file_key":"file_x","duration":2000}`); err != nil {
			t.Fatal(err)
		}
		if got := mock.under("om_" + kind); !strings.Contains(got, want) || strings.Contains(got, "file_x") {
			t.Errorf("%s: %q", kind, got)
		}
	}
	if threadCount(t, h) != 0 || mac.count(protocol.MethodDispatchCommand) != 0 {
		t.Fatal("handed it to a model")
	}
}

// A question under the message means that nothing has been done with it yet.
func TestFeishuQuestionWaitsForTheOwner(t *testing.T) {
	h, mac, mock, _ := album(t, 0)
	h.StartOutboxWorker(t.Context()) // sends what is done before its card is there
	t.Cleanup(h.StopOutboxWorker)
	d := sorted(t, h)
	tellFeishu(t, h, "om_work", "整理值班手册")
	mac.rest(1)
	waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 }, "the first one to be answered")
	d.says(decide.Say, "整理值班手册", 0.5)

	dropped := tellFeishu(t, h, "om_dropped", "再加一节交接").Asking
	if got := mock.mark("om_dropped"); got != "Alarm" {
		t.Fatalf("marked %q while it asks", got)
	}
	if code, body := pick(t, h, dropped.ID, "", viaLocal); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if got := mock.mark("om_dropped"); got != "" || len(pendingRows(t, h)) != 0 {
		t.Fatalf("let go, but marked %q and waiting for an answer", got)
	}

	res := tellFeishu(t, h, "om_vague", "再加一节交接")
	tapRoute(t, h, "ou_owner", res.Asking.ID, labelled(t, res.Asking, "接着说「整理值班手册」"))
	mac.answers(mac.dispatched(2), "交接一节写好了")
	waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_vague") == "DONE" }, "the answer")
}
