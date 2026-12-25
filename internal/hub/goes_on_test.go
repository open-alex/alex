package hub

import (
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
)

// Without a classifier a sentence that points nowhere goes on where the owner
// spoke last, whichever entry that was and whichever he uses now. What he asks
// to be a new matter is one, and a day later nothing goes on by itself.
func TestOneConversationFromEveryEntry(t *testing.T) {
	for _, order := range [][]string{{"本机", "域名", "飞书"}, {"飞书", "本机", "域名"}, {"域名", "飞书", "本机"}} {
		t.Run(order[0], func(t *testing.T) {
			h, mac := ownerDesk(t)
			first := ownerEntries[order[0]](t, h, "", "整理手册")
			mac.rest(1)
			for i, words := range []string{"再加一节", "写短一点"} {
				res := ownerEntries[order[i+1]](t, h, "", words)
				if res.ThreadID != first.ThreadID || res.RouteAction != "append_warm" || res.RouteReason != "接着最近一条对话" {
					t.Fatalf("%s from %s: %+v", words, order[i+1], res)
				}
				mac.rest(i + 2)
			}
			if n := threadCount(t, h); n != 1 {
				t.Fatalf("%d conversations", n)
			}
			other := newOnWeb(viaDomain)(t, h, "", "另外查一下账单")
			if other.ThreadID == first.ThreadID || threadCount(t, h) != 2 {
				t.Fatalf("a new matter: %+v", other)
			}
			mac.rest(4)
			// He opens the first one again, and is there from then on.
			sayOnWeb(viaLocal)(t, h, first.ThreadID, "加上目录")
			mac.rest(5)
			for i, name := range order {
				if next := ownerEntries[name](t, h, "", "再检查一遍"); next.ThreadID != first.ThreadID {
					t.Fatalf("%s goes on in %q", name, next.RouteReason)
				}
				mac.rest(6 + i)
			}
			setTestNow(h, h.now().Add(25*time.Hour))
			if later := ownerEntries[order[2]](t, h, "", "写短一点"); later.RouteAction != "new_session" {
				t.Fatalf("a day later: %+v", later)
			}
		})
	}
}

// An answer that comes in, or work Alex does by itself, is no word of the owner's.
func TestGoesOnWhereHeSpokeNotWhereSomethingHappened(t *testing.T) {
	h, mac := ownerDesk(t)
	slow := chat(t, h, "核对账单", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	quick := chat(t, h, "整理手册", map[string]string{"harness": "cc"})
	mac.rest(2)
	mac.answers(cmd, "账单核对好了")
	if res := sayInFeishu(t, h, "", "再加一节"); res.ThreadID != quick.ThreadID {
		t.Fatalf("goes on with %s, he spoke in %s last (and before in %s)", res.ThreadID, quick.ThreadID, slow.ThreadID)
	}
}

// What he says while Alex gets to know him is about that alone.
func TestAfterTheMeetingANewMatterBegins(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			h.cfg.HomeDir = t.TempDir()
			before := tell(t, h, "", "整理手册")
			mac.rest(1)
			m, err := beginMeeting(t.Context(), h)
			if err != nil {
				t.Fatal(err)
			}
			sayOnWeb(viaLocal)(t, h, m.Thread, "叫我小李")
			mac.rest(2)
			if res := tell(t, h, "", "查一下账单"); res.RouteAction != "new_session" || res.ThreadID == m.Thread || res.ThreadID == before.ThreadID {
				t.Fatalf("%+v", res)
			}
		})
	}
}

// Small talk has one conversation, however long ago the last of it was.
func TestSmallTalkGoesOnWeeksLater(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			d.says(decide.Chat, "", 0.9)
			first := tell(t, h, "", "珠峰有多高")
			mac.rest(1)
			for i := range 25 {
				chat(t, h, "整理第"+string(rune('A'+i))+"份资料", map[string]string{"harness": "cc"})
				mac.rest(i + 2)
			}
			setTestNow(h, h.now().Add(20*24*time.Hour))
			d.says(decide.Chat, "", 0.9)
			if later := tell(t, h, "", "晚饭吃什么好"); later.ThreadID != first.ThreadID {
				t.Fatalf("%+v", later)
			}
		})
	}
}
