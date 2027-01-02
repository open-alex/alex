package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

const (
	passedOnTo = "你好，上个月提过的存储扩容想再确认一下，最近看到别的组在东区和北区都陆续建成了，想问下之前说没有资源是不是主要卡在西区，麻烦帮忙看一眼，这是之前的申请 https://tickets.example.com/record/5521"
	whatToDo   = "审批下这个工单"
)

// arrives takes a message in like the connection does, which does not wait for what comes of it.
func arrives(t *testing.T, h *Hub, text string, sent time.Time) *feishuTaken {
	t.Helper()
	taken, _, err := hearFeishu(t.Context(), h, FeishuInboundEvent{
		MessageID: domain.NewID("om"), ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: text, sentAt: sent,
		ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context())),
	})
	if err != nil || taken == nil {
		t.Fatal(text, err)
	}
	return taken
}

// An old conversation has a word in common with the second sentence, which is why it went there.
func TestWhatIsSentInOneBreathStaysTogether(t *testing.T) {
	for name, tc := range map[string]struct {
		apart time.Duration
		joins bool
		asked bool
		same  bool
	}{
		"half a second":         {400 * time.Millisecond, true, true, true},
		"still the same matter": {20 * time.Second, true, true, true},
		"another matter":        {400 * time.Millisecond, false, true, false},
		"piled up in an outage": {10 * time.Minute, true, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			old := newOnWeb(viaLocal)(t, h, "", "这个工单要充值多少机器")
			mac.rest(1)
			d := sorted(t, h)
			d.knows(map[string][2]string{passedOnTo: {decide.New}, whatToDo: {decide.Say, "这个工单要充值多少机器"}})
			if tc.joins {
				d.mu.Lock()
				d.joins = []string{whatToDo}
				d.mu.Unlock()
			}
			at := h.now()
			one := arrives(t, h, passedOnTo, at)
			two := arrives(t, h, whatToDo, at.Add(tc.apart))
			<-two.done
			if one.res.ThreadID == "" || one.res.ThreadID == old.ThreadID {
				t.Fatalf("the first: %+v", one.res)
			}
			want := old.ThreadID
			if tc.same {
				want = one.res.ThreadID
			}
			if two.res.ThreadID != want {
				t.Fatalf("went to %s, not %s: %+v", two.res.ThreadID, want, two.res)
			}
			d.mu.Lock()
			defer d.mu.Unlock()
			if (len(d.along) == 1) != tc.asked || tc.asked && !strings.Contains(d.along[0], "record/5521") {
				t.Fatalf("asked with %q", d.along)
			}
		})
	}
}

// Said alone, a sentence is not asked about a second time.
func TestASentenceAloneIsNotAskedAbout(t *testing.T) {
	h, _ := ownerDesk(t)
	d := sorted(t, h)
	d.says(decide.New, "", .99)
	first := sayInFeishu(t, h, "", passedOnTo)
	at := h.now()
	setTestNow(h, at.Add(breathWindow+time.Second))
	d.mu.Lock()
	d.joins = []string{whatToDo}
	d.mu.Unlock()
	if next := sayInFeishu(t, h, "", whatToDo); next.ThreadID == first.ThreadID {
		t.Fatalf("%+v", next)
	}
	if web := sayOnWeb(viaDomain)(t, h, "", whatToDo); web.ThreadID == first.ThreadID { // another entry
		t.Fatalf("%+v", web)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.along) != 0 {
		t.Fatalf("asked with %q", d.along)
	}
}

// From the home page the second one goes along to where the first went: to another
// conversation, or to the desk, which then hears both.
func TestInOneBreathAtTheDesk(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCC)
	const title = "整理值班手册"
	job := r.says(title, map[string]any{"force_new_session": true})
	r.ends(r.work(job.ThreadID, 1), "整理好了")
	d := sorted(t, r.h)
	const more = "再补交接人"
	d.mu.Lock()
	d.joins = []string{"不对，是上周的", whatToDo}
	d.mu.Unlock()
	d.says(decide.Say, title, .99)
	if got := r.says(more, nil); got.ThreadID != job.ThreadID {
		t.Fatalf("the first: %+v", got)
	}
	r.ends(r.work(job.ThreadID, 2), "补了")
	d.says(decide.New, "", .99)
	got := r.says("不对，是上周的", map[string]any{"external_msg_id": "web_more"})
	if got.ThreadID != job.ThreadID || got.Asking != nil {
		t.Fatalf("the second: %+v", got)
	}
	r.ends(r.work(job.ThreadID, 3), "改了")
	if log, err := r.h.store.RouteFor(t.Context(), "web_more"); err != nil || log.Classification == nil || log.Classification.Reason != "direct" || log.Classification.Choice != decide.Say {
		t.Fatalf("%+v %v", log, err)
	}

	got = r.says(passedOnTo, nil)
	desk := readDesk(t.Context(), r.h).Thread
	if got.ThreadID == job.ThreadID || got.ThreadID != desk {
		t.Fatalf("not at the desk: %+v", got)
	}
	d.says(decide.Say, title, .99) // what the sentence alone looks like
	if got = r.says(whatToDo, nil); got.ThreadID != desk {
		t.Fatalf("taken from the desk: %+v", got)
	}
}

// The first is still being sorted when the second comes, and the page waits for neither.
func TestTwoFromThePageAtOnce(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCC)
	const title = "整理值班手册"
	job := r.says(title, map[string]any{"force_new_session": true})
	r.ends(r.work(job.ThreadID, 1), "整理好了")
	setTestNow(r.h, r.h.now().Add(2*breathWindow))
	d := sorted(t, r.h)
	release := make(chan struct{})
	d.mu.Lock()
	d.joins, d.hang = []string{whatToDo}, release
	d.pick = func(means map[string]string, said string) (string, float64) {
		if said == whatToDo {
			return decide.New, .99
		}
		return option(means, decide.Say, title), .99
	}
	d.mu.Unlock()
	first, second := make(chan SendResult, 1), make(chan SendResult, 1)
	go func() { first <- r.says("再补交接人", nil) }()
	for len(d.questions()) == 0 {
		time.Sleep(time.Millisecond)
	}
	go func() { second <- r.says(whatToDo, nil) }()
	time.Sleep(50 * time.Millisecond)
	d.mu.Lock()
	d.hang = nil
	d.mu.Unlock()
	close(release)
	one, two := <-first, <-second
	if one.ThreadID != job.ThreadID || two.ThreadID != job.ThreadID {
		t.Fatalf("%+v\n%+v", one, two)
	}
}

func TestWhatASentenceWentTo(t *testing.T) {
	for name, tc := range map[string]struct {
		r    store.Route
		want domain.ThreadID
	}{
		"begun":    {store.Route{Choice: decide.New, ThreadID: "a"}, "a"},
		"more":     {store.Route{Choice: decide.Say + "_a", ThreadID: "a"}, "a"},
		"moved":    {store.Route{Choice: decide.New, ThreadID: "a", MovedTo: "b"}, "b"},
		"picked":   {store.Route{Choice: decide.Which, Picked: decide.New, ThreadID: "a"}, "a"},
		"waits":    {store.Route{Choice: decide.Which, Waiting: "{}"}, ""},
		"stopped":  {store.Route{Choice: decide.Stop + "_a", ThreadID: "a"}, ""},
		"progress": {store.Route{Choice: decide.Overall, ThreadID: "a"}, ""},
		"talk":     {store.Route{Choice: decide.Chat, ThreadID: "a"}, ""},
	} {
		if got := wentTo(tc.r); got != tc.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}
