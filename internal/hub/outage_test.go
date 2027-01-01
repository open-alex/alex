package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

// outageLine is the way to Feishu. It can be down, or break once something was sent,
// before or after it got there.
type outageLine struct {
	down, before, after atomic.Bool
	tries               atomic.Int32
}

func (l *outageLine) RoundTrip(r *http.Request) (*http.Response, error) {
	l.tries.Add(1)
	if l.down.Load() {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: r.URL.Host}}
	}
	broken := &net.OpError{Op: "read", Net: "tcp", Err: net.ErrClosed}
	says := r.Method == http.MethodPost && (strings.HasSuffix(r.URL.Path, "/reply") || strings.HasSuffix(r.URL.Path, "/messages"))
	if says && l.before.Load() {
		return nil, broken
	}
	res, err := http.DefaultTransport.RoundTrip(r)
	if err == nil && says && l.after.Load() {
		_ = res.Body.Close()
		return nil, broken
	}
	return res, err
}

// outageRig is the owner's private chat on a clock that the test moves on.
type outageRig struct {
	*awayRig
	line *outageLine
}

func newOutageRig(t *testing.T) *outageRig {
	r := &outageRig{newAwayRig(t), &outageLine{}}
	r.h.feishuClient.(*feishu.OpenLarkClient).HTTPClient.Transport = r.line
	return r
}

// owes has Alex owe him an answer, in a conversation, to one of his messages.
func (r *outageRig) owes(thread, message, text string) domain.OutboxID {
	r.Helper()
	row, err := r.h.store.CreateOutbox(r.Context(), domain.OutboxEntry{Channel: "feishu", ThreadID: domain.ThreadID(thread), IdempotencyKey: "feishu-reply-" + message,
		PayloadJSON: fmt.Sprintf(`{"chat_id":"oc_dm","chat_type":"p2p","reply_to":%q,"text":%q}`, message, text)})
	if err != nil {
		r.Fatal(err)
	}
	return row.ID
}

// passes lets time go by, with the worker looking every ten seconds.
func (r *outageRig) passes(d time.Duration) {
	r.Helper()
	for ; d > 0; d -= 10 * time.Second {
		r.forward(10 * time.Second)
		if _, err := r.h.DrainOutboxOnce(r.Context()); err != nil {
			r.Fatal(err)
		}
	}
}

func (r *outageRig) status(id domain.OutboxID) (status string, tries int) {
	r.Helper()
	if err := r.h.store.Reader().QueryRowContext(r.Context(), `SELECT status, retry_count FROM outbox WHERE id=?`, id).Scan(&status, &tries); err != nil {
		r.Fatal(err)
	}
	return status, tries
}

// got lists the messages of his that got an answer, in order, as often as they got one.
// An answer below none of them is "".
func (r *outageRig) got() (under []string) {
	for _, c := range r.mock.snapshotCalls() {
		if c.Method != http.MethodPost || c.Known {
			continue
		}
		if strings.HasSuffix(c.Path, "/reply") {
			under = append(under, strings.Split(c.Path, "/")[5])
		} else if strings.HasSuffix(c.Path, "/messages") {
			under = append(under, "")
		}
	}
	return under
}

// outlasts ends an outage after some time, when Feishu may have forgotten what came before.
func (r *outageRig) outlasts(d time.Duration, noLook bool) {
	r.Helper()
	r.line.before.Store(false)
	r.line.after.Store(false)
	r.line.down.Store(true)
	r.passes(d)
	r.mock.mu.Lock()
	if r.mock.noList = noLook; d > feishu.KnownFor {
		clear(r.mock.sentByUUID)
	}
	r.mock.mu.Unlock()
	r.line.down.Store(false)
	r.passes(10 * time.Minute)
}

func TestAnAnswerOutlastsAnOutage(t *testing.T) {
	r := newOutageRig(t)
	r.line.down.Store(true)
	first, other := r.owes("thr_a", "om_first", "改好了"), r.owes("thr_b", "om_other", "查到了")
	r.passes(10 * time.Minute)
	if tries := r.line.tries.Load(); tries > 60 {
		t.Errorf("asked Feishu %d times in ten minutes", tries)
	}
	r.owes("thr_a", "om_second", "又改了一处")
	r.restart()
	r.passes(38 * time.Minute)
	if got, tries := r.status(first); got != "pending" || tries != 0 {
		t.Fatalf("the answer is %s after %d tries", got, tries)
	}
	r.line.down.Store(false)
	r.passes(5 * time.Minute)
	got := r.got()
	if len(got) != 3 || slices.Index(got, "om_first") > slices.Index(got, "om_second") {
		t.Fatalf("answered %q", got)
	}
	if got, _ := r.status(other); got != "sent" {
		t.Fatalf("the other conversation is %s", got)
	}
}

// Nothing waits for its next try once the connection to Feishu is back.
func TestAReconnectHurriesWhatWaits(t *testing.T) {
	for _, bot := range []*botConnection{nil, {profile: "prf_a", scope: "bot_a"}} {
		r := newOutageRig(t)
		r.line.down.Store(true)
		r.owes("thr_a", "om_first", "改好了")
		r.passes(20 * time.Minute)
		r.line.down.Store(false)
		var line *httptest.Server
		line = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			switch q.URL.Path {
			case "/callback/ws/endpoint":
				_, _ = fmt.Fprintf(w, `{"code":0,"data":{"URL":"ws%s/line?device_id=1&service_id=1"}}`, strings.TrimPrefix(line.URL, "http"))
			case "/line":
				if c, err := websocket.Accept(w, q, nil); err == nil {
					_, _, _ = c.Read(q.Context())
				}
			default:
				http.NotFound(w, q)
			}
		}))
		t.Cleanup(line.Close)
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		go r.h.runBotWS(ctx, r.h.GetFeishuConfig(ctx), "sec_test", feishu.NewOpenLarkClientWithBaseURL("feishu", "cli_test", "sec_test", line.URL), bot)
		waitForCondition(t, 5*time.Second, func() bool {
			stats, err := r.h.DrainOutboxOnce(t.Context())
			return err == nil && stats.Sent == 1
		}, "the answer, without the clock moving on")
	}
}

func TestAnAnswerIsGivenUp(t *testing.T) {
	t.Run("飞书不收", func(t *testing.T) {
		r := newOutageRig(t)
		r.mock.refuseText = "不许说的话"
		id := r.owes("thr_a", "om_first", "不许说的话")
		r.passes(2 * time.Minute)
		if got, tries := r.status(id); got != "failed" || tries != 5 {
			t.Fatalf("%s after %d", got, tries)
		}
	})
	t.Run("断了一天", func(t *testing.T) {
		r := newOutageRig(t)
		r.line.down.Store(true)
		id := r.owes("thr_a", "om_first", "改好了")
		r.forward(30 * time.Hour) // it has waited for its turn, and Feishu was not asked yet
		r.passes(10 * time.Second)
		r.forward(outageLimit - time.Minute)
		r.passes(10 * time.Second)
		if got, _ := r.status(id); got != "pending" {
			t.Fatalf("given up early: %s", got)
		}
		r.line.down.Store(false)
		r.forward(time.Minute + noticeMaxRetry)
		if r.passes(10 * time.Second); len(r.got()) != 0 {
			t.Fatal("it came after all")
		}
		if got, _ := r.status(id); got != "failed" {
			t.Fatal(got)
		}
	})
}

// Feishu forgets the number of a message after an hour. Whether it has one that it
// never said it took can be seen only in the chat.
func TestWhatMayHaveArrivedIsNotSentBlindly(t *testing.T) {
	said := func(by string, at time.Time) map[string]any {
		return map[string]any{"message_id": "om_srv", "parent_id": "om_first", "create_time": fmt.Sprint(at.UnixMilli()), "sender": map[string]any{"id": by}, "body": map[string]any{"content": "{}"}}
	}
	for _, tc := range []struct {
		name   string
		there  bool // it did arrive
		out    time.Duration
		chat   func(now time.Time) []map[string]any // what is found there, the newest first
		noLook bool
		want   int // how often he has it in the end
		status string
	}{
		{name: "一小时内，编号还认得", there: true, out: 30 * time.Minute, want: 1, status: "sent"},
		{name: "过了一小时，找到了", there: true, out: 2 * time.Hour, want: 1, status: "sent", chat: func(now time.Time) []map[string]any {
			return []map[string]any{said("cli_test", now)}
		}},
		{name: "过了一小时，只有以前的和他自己的", out: 2 * time.Hour, want: 1, status: "sent", chat: func(now time.Time) []map[string]any {
			return []map[string]any{said("ou_owner", now), said("cli_test", now.Add(-time.Hour))}
		}},
		{name: "过了一小时，不让看，到过", there: true, out: 2 * time.Hour, want: 1, status: "failed", noLook: true},
		{name: "过了一小时，不让看，没到过", out: 2 * time.Hour, want: 0, status: "failed", noLook: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newOutageRig(t)
			r.line.after.Store(tc.there)
			r.line.before.Store(!tc.there)
			id := r.owes("thr_a", "om_first", "改好了")
			if _, err := r.h.DrainOutboxOnce(t.Context()); err != nil {
				t.Fatal(err)
			}
			if tc.chat != nil {
				r.mock.listMessagesItems = tc.chat(r.now())
			}
			r.outlasts(tc.out, tc.noLook)
			if got, _ := r.status(id); got != tc.status || len(r.got()) != tc.want {
				t.Fatalf("%s, and he has %q", got, r.got())
			}
		})
	}
}

// The first try is not made by the worker, which has to know of it all the same.
func TestTheFirstTryCounts(t *testing.T) {
	for name, asks := range map[string]func(r *outageRig){
		"一轮的回答": func(r *outageRig) {
			res := r.dm("om_first", "改一下导出")
			r.line.after.Store(true)
			r.device(res, protocol.EventAssistantMessage, map[string]any{"text": "导出改好了"})
			r.device(res, protocol.EventSessionCompleted, map[string]any{})
		},
		"当场的回答": func(r *outageRig) {
			r.line.after.Store(true)
			r.dm("om_first", "/stop")
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newOutageRig(t)
			showProcess(t, r.h, false)
			asks(r)
			waitForCondition(t, 5*time.Second, func() bool {
				row, _ := r.h.store.OutboxByKey(t.Context(), "feishu-reply-om_first")
				var p OutboxPayload
				return json.Unmarshal([]byte(row.PayloadJSON), &p) == nil && p.Text != ""
			}, "the answer in its row")
			r.outlasts(2*time.Hour, true)
			if got := r.got(); len(got) != 1 {
				t.Fatalf("he has %q", got)
			}
		})
	}
}

// A card that could not be changed while Feishu was out of reach takes the answer
// later. One that is broken does not, and the answer comes by itself.
func TestALiveCardOutlastsAnOutage(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int // what changing the card gets
		want int // messages under his, and places that were to say it
	}{{"断网", 0, 1}, {"卡片坏了", 300313, 2}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newOutageRig(t)
			res := r.dm("om_first", "改一下导出")
			waitForCondition(t, 3*time.Second, func() bool { return len(r.got()) == 1 }, "the card")
			r.mock.mu.Lock()
			r.mock.cardUpdateCode = tc.code
			r.mock.mu.Unlock()
			r.line.down.Store(tc.code == 0)
			r.device(res, protocol.EventAssistantMessage, map[string]any{"text": "导出改好了"})
			r.device(res, protocol.EventSessionCompleted, map[string]any{})
			row := domain.OutboxEntry{}
			waitForCondition(t, 5*time.Second, func() bool {
				row, _ = r.h.store.OutboxByKey(t.Context(), "feishu-reply-om_first")
				var p OutboxPayload
				return json.Unmarshal([]byte(row.PayloadJSON), &p) == nil && p.Text != ""
			}, "the answer in its row")
			r.passes(20 * time.Minute)
			r.line.down.Store(false)
			r.passes(5 * time.Minute)
			if got, _ := r.status(row.ID); got != "sent" || len(r.got()) != tc.want || timesTold(r.mock, "导出改好了") != tc.want {
				t.Fatalf("%s: under his message came %q", got, r.got())
			}
		})
	}
}

// lark-cli is signed in as somebody, and nobody asked Alex to speak as him.
func TestWithoutFeishuNobodyElseIsUsed(t *testing.T) {
	dir := t.TempDir()
	used := filepath.Join(dir, "used")
	if err := testprog.WriteFile(filepath.Join(dir, "lark-cli"), []byte("#!/bin/sh\necho \"$@\" >> '"+used+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	for name, leave := range map[string]func(t *testing.T, h *Hub) error{
		"没设过": func(*testing.T, *Hub) error { return nil },
		"存了设置，没启用": func(t *testing.T, h *Hub) error {
			_, err := h.UpdateFeishuConfig(t.Context(), domain.FeishuConfig{Mode: "lark_cli", OwnerOpenID: "ou_owner"})
			return err
		},
		"解绑了": func(t *testing.T, h *Hub) error { return h.UnbindFeishu(t.Context()) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			if err := leave(t, h); err != nil {
				t.Fatal(err)
			}
			if c := h.getFeishuClient(t.Context()); c != nil {
				t.Errorf("there is a %T", c)
			}
			if c := h.gateway.feishu(); c != nil {
				t.Errorf("the tools have a %T", c)
			}
			r := &outageRig{awayRig: &awayRig{T: t, h: h}}
			r.owes("thr_a", "om_first", "改好了")
			r.passes(time.Minute)
			if err := tellPrivately(t.Context(), h, h.getFeishuClient(t.Context()), domain.FeishuConfig{OwnerOpenID: "ou_owner"}, "说一声", "/", "k"); err == nil {
				t.Error("somebody was told")
			}
			if raw, err := os.ReadFile(used); err == nil {
				t.Fatalf("lark-cli was run: %s", raw)
			}
		})
	}
	h := newTestHub(t)
	if _, err := h.UpdateFeishuConfig(t.Context(), domain.FeishuConfig{Mode: "lark_cli", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.getFeishuClient(t.Context()).(*feishu.LarkCLIClient); !ok {
		t.Error("and it is not used when he chose it")
	}
}
