package hub

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// stuckPage is a page whose connection takes nothing until it is let go.
type stuckPage struct {
	*httptest.ResponseRecorder
	open chan struct{}
}

func (p stuckPage) Write(b []byte) (int, error) { <-p.open; return p.ResponseRecorder.Write(b) }

type heardEvent struct {
	name string
	id   uint64
	data string
}

// heardWhile has a page that takes nothing while news is published, then lets it read on.
func heardWhile(t *testing.T, b *EventBus, news func()) []heardEvent {
	t.Helper()
	ctx, leave := context.WithCancel(t.Context())
	page := stuckPage{httptest.NewRecorder(), make(chan struct{})}
	var done sync.WaitGroup
	done.Go(func() { b.ServeSSE(page, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/events", nil)) })
	untilSo(t, "页面接上", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return len(b.subs) == 1 })
	began := time.Now()
	news()
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("一个慢页面让发事件的等了 %s", took)
	}
	close(page.open)
	untilSo(t, "读完", func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		for ch := range b.subs {
			return len(ch) == 0
		}
		return true
	})
	time.Sleep(20 * time.Millisecond) // the one in its hand
	leave()
	done.Wait()
	var out []heardEvent
	in := bufio.NewScanner(strings.NewReader(page.Body.String()))
	var one heardEvent
	for in.Scan() {
		switch key, value, _ := strings.Cut(in.Text(), ": "); key {
		case "id":
			one.id, _ = strconv.ParseUint(value, 10, 64)
		case "event":
			one.name = value
		case "data":
			one.data = value
		case "":
			out, one = append(out, one), heardEvent{}
		}
	}
	return out
}

func untilSo(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("没等到：" + what)
		}
	}
}

func timesIn(all []heardEvent, name string) (n int) {
	for _, one := range all {
		if one.name == name {
			n++
		}
	}
	return n
}

// 读得慢的页面，少的只能是正在写的字。结束、审批这些一件都不少，顺序不变。
func TestASlowPageLosesPiecesAndNoChange(t *testing.T) {
	b := NewEventBus()
	heard := heardWhile(t, b, func() {
		var all sync.WaitGroup
		for w := range 4 { // as many conversations at once
			all.Go(func() {
				for i := range 1250 {
					if i%10 == 9 {
						b.Publish("session.completed", map[string]any{"thread_id": fmt.Sprint("thr_", w), "n": i})
					} else {
						b.Publish(protocol.EventAssistantDelta, map[string]any{"thread_id": fmt.Sprint("thr_", w), "text": "字"})
					}
				}
			})
		}
		all.Wait()
	})
	if got := timesIn(heard, "session.completed"); got != 500 {
		t.Errorf("5000 条里 500 条是结束，只送到 %d 条", got)
	}
	if timesIn(heard, "ready") != 1 {
		t.Errorf("什么都没漏，不用重读：ready %d 次", timesIn(heard, "ready"))
	}
	if n := timesIn(heard, protocol.EventAssistantDelta); n == 0 || n > piecesForPage+1 {
		t.Errorf("正在写的字送到 %d 段", n)
	}
	var last uint64
	for _, one := range heard {
		if one.name != "session.completed" {
			continue
		}
		if one.id <= last {
			t.Fatalf("后面的变化编号要更大：%d 在 %d 之后", one.id, last)
		}
		last = one.id
	}
	if last != b.revision.Load() {
		t.Errorf("听到的最后一条是 %d，实际到了 %d", last, b.revision.Load())
	}
}

// 连结束都装不下了，就明说漏过，只说一次，连接不断，之后的照常送到。
func TestAPageThatMissedAChangeIsToldOnce(t *testing.T) {
	b := NewEventBus()
	began := uint64(time.Now().UnixMilli())
	heard := heardWhile(t, b, func() {
		for range 5000 {
			b.Publish("thread.updated", nil)
		}
	})
	if timesIn(heard, "ready") != 2 || timesIn(heard, "thread.updated") > 1 {
		t.Fatalf("ready %d 次，还送了 %d 条过时的", timesIn(heard, "ready"), timesIn(heard, "thread.updated"))
	}
	last := heard[len(heard)-1]
	if last.name != "ready" || !strings.Contains(last.data, fmt.Sprintf(`"revision":%d}`, b.revision.Load())) {
		t.Fatalf("最后要说清现在到了哪一刻：%+v", last)
	}
	if b.revision.Load() < began+4999 {
		t.Fatal("每次变化都要有自己的编号")
	}
}

// 编号就是发出的时间，页面拿它算送到用了多久。写一段字不算变化。
func TestAnEventSaysWhenItWasSentAndAPieceIsNoChange(t *testing.T) {
	b := NewEventBus()
	news, leave := b.Subscribe()
	defer leave()
	time.Sleep(5 * time.Millisecond)
	before, was := uint64(time.Now().UnixMilli()), b.revision.Load()
	b.Publish(protocol.EventAssistantDelta, nil)
	b.Publish(protocol.EventActivityNote, nil)
	if b.revision.Load() != was {
		t.Fatal("写一段字就算变化的话，有一条在跑，页面每次连上都要整份重读")
	}
	b.Publish("session.completed", nil)
	after := uint64(time.Now().UnixMilli())
	for range 3 {
		if ev := <-news; ev.id < before || ev.id > after+1 {
			t.Fatalf("%s 的编号 %d 不在 %d 和 %d 之间", ev.Type, ev.id, before, after)
		}
	}
	if b.revision.Load() == was {
		t.Fatal("结束算变化")
	}
}

// 一边在发，一边有页面来了又走，Hub 又在停：不卡住，也不重复关。
func TestPagesComeAndGoWhileNewsIsSent(t *testing.T) {
	b := NewEventBus()
	var all sync.WaitGroup
	for range 4 {
		all.Go(func() {
			for range 2000 {
				b.Publish("thread.updated", nil)
			}
		})
		all.Go(func() {
			for range 200 {
				_, leave := b.Subscribe()
				leave()
				leave()
			}
		})
	}
	all.Go(func() { time.Sleep(time.Millisecond); b.Close(); b.Close() })
	all.Wait()
	ch, leave := b.Subscribe()
	leave()
	if _, open := <-ch; open {
		t.Fatal("已经停了")
	}
}

// A page compares what its answers bear with where the Hub is once it is connected. An answer
// that was begun before a change must not look as if it held it.
func TestAnAnswerSaysHowRecentItIs(t *testing.T) {
	b := NewEventBus()
	read := func(during func()) uint64 {
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1:9740/api/v1/threads", nil)
		r.RemoteAddr = "127.0.0.1:12345"
		b.stamped(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			during()
			w.WriteHeader(http.StatusOK)
		})).ServeHTTP(w, r)
		rev, err := strconv.ParseUint(w.Result().Header.Get("X-Alex-Revision"), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return rev
	}
	if got := read(func() { b.Publish(protocol.EventAssistantDelta, nil) }); got != b.revision.Load() {
		t.Errorf("nothing changed, yet the answer bears %d and the Hub is at %d", got, b.revision.Load())
	}
	if got := read(func() { b.Publish("thread.updated", nil) }); got >= b.revision.Load() {
		t.Errorf("a change during the read: the answer bears %d, the Hub is at %d", got, b.revision.Load())
	}
}

// How recent an answer is also tells when Alex was last at work, which is nobody else's business.
func TestOnlyTheOwnerLearnsHowRecentAnAnswerIs(t *testing.T) {
	h, _ := ownerDesk(t)
	stranger := func(r *http.Request) { viaDomain(r); r.Header.Del("Cookie") }
	for _, path := range []string{"/", "/healthz", "/api/v1/threads", "/api/v1/nodes/pair/install.sh"} {
		if got := webCall(t, h, "GET", path, nil, stranger).Header().Get("X-Alex-Revision"); got != "" {
			t.Errorf("%s tells a stranger %s", path, got)
		}
	}
	for name, via := range map[string]func(*http.Request){"local": nil, "domain": viaDomain} {
		if webCall(t, h, "GET", "/api/v1/threads", nil, via).Header().Get("X-Alex-Revision") == "" {
			t.Errorf("%s: the owner's page is told nothing", name)
		}
	}
}
