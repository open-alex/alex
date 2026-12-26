package hub

import (
	"encoding/json"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// forOwner lists the questions from groups that the page shows him.
func (g *groupTown) forOwner() []ProgressItem {
	g.t.Helper()
	w := webCall(g.t, g.h, "GET", "/api/v1/progress", nil, nil)
	var p Progress
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil {
		g.t.Fatalf("%d %s", w.Code, w.Body)
	}
	return slices.DeleteFunc(p.Owner, func(it ProgressItem) bool { return it.GroupAsk == nil })
}

// decides is a button of the page. It returns what the page is told if it does
// not work.
func (g *groupTown) decides(a domain.GroupAsk, what string, body any) string {
	g.t.Helper()
	w := webCall(g.t, g.h, "POST", "/api/v1/groups/asks/"+a.ID+"/"+what, body, nil)
	if w.Code == 200 {
		return ""
	}
	return strings.TrimSpace(w.Body.String())
}

type textOf struct {
	Text string `json:"text"`
}

func TestTheOwnerSettlesWhatTheBotWasNotSureOf(t *testing.T) {
	g := newGroupTown(t, func(q protocol.OutsiderParams) protocol.OutsiderResult {
		if len(q.Asked.Tools)+len(q.Turn.PrefixBlock) > 0 && strings.Contains(wordsOf(q), "什么时候回来") {
			return protocol.OutsiderResult{Text: "下周二", Ref: "ref_" + string(q.Turn.SessionID)}
		}
		return protocol.OutsiderResult{Text: "秦悠住院了", Ref: "ref_" + string(q.Turn.SessionID)}
	})
	g.mock.groups = []map[string]any{{"chat_id": "oc_release", "name": "发布值班"}}
	first := g.ask(saying{text: "这个找谁"})
	g.under(first)
	a := g.comesTo(first, domain.AskUnsure)

	list := g.forOwner()
	if len(list) != 1 {
		t.Fatalf("he sees %+v", list)
	}
	it, his := list[0], list[0].GroupAsk
	if his.ID != a.ID || his.Question != "这个找谁" || his.Draft != "秦悠住院了" || his.By != "发布答疑" || his.State != domain.AskUnsure || len(his.Found) == 0 || it.Since.IsZero() {
		t.Fatalf("he sees %+v", his)
	}
	waitForCondition(t, 5*time.Second, func() bool { return g.forOwner()[0].GroupAsk.Group == "发布值班" }, "the name of the group")
	// The title and the detail also reach the models of his own conversations and
	// a summary that he can answer. What colleagues say is not for those.
	if it.Thread != "" || it.Mission != "" || !strings.Contains(it.Title, "发布答疑") {
		t.Fatalf("listed as %+v", it)
	}
	p, err := g.h.progress(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	told, _ := json.Marshal([]any{p.rows(40), summaryFor(t.Context(), g.h, p, true), it.Title, it.Detail})
	for _, theirs := range []string{"这个找谁", "住院", "发布值班"} {
		if strings.Contains(string(told), theirs) {
			t.Errorf("his own conversations are told %s: %s", theirs, told)
		}
	}
	if !strings.Contains(string(told), "/progress?show=owner") {
		t.Errorf("the summary does not lead there: %s", told)
	}

	// His word goes over that of the check, but not over a credential.
	if said := g.decides(a, "answer", textOf{"用 sk-proj-Zx81kQm29Lw0Tn4Rb7Yd3Hc6Vf5Ge1Us9 登录"}); !strings.Contains(said, "密钥") {
		t.Fatalf("told %q", said)
	}
	if said := g.decides(a, "answer", textOf{" "}); said == "" {
		t.Fatal("nothing was posted as his answer")
	}
	if said := g.decides(a, "answer", textOf{"秦悠住院了，找林岚"}); said != "" {
		t.Fatal(said)
	}
	g.hears(first, "秦悠住院了，找林岚")
	if a = g.comesTo(first, domain.AskAnswered); a.Draft != "" || len(a.Found) != 0 || a.Posted == "" {
		t.Fatalf("kept %+v", a)
	}
	if left := g.forOwner(); len(left) != 0 {
		t.Fatalf("he still sees %+v", left[0].GroupAsk)
	}
	before := len(g.mock.posted())
	for what, body := range map[string]any{"answer": textOf{"再说一遍"}, "dismiss": nil, "retry": nil} {
		if said := g.decides(a, what, body); said == "" {
			t.Errorf("%s: it was settled already", what)
		}
	}
	if n := len(g.mock.posted()); n != before {
		t.Fatalf("%d more messages", n-before)
	}

	// Whoever answers next knows what the group read, not what it did not.
	next := g.ask(saying{text: "她什么时候回来", root: first})
	g.hears(next, "下周二")
	q := g.lastQuestion()
	if q.Turn.ResumeRef != "" || !strings.Contains(q.Before, "找林岚") || strings.Contains(q.Before, "住院了\n") {
		t.Fatalf("it goes on from what was held back: %+v", q)
	}
	g.quiet()
}

// Others may see that there is something, and that is all.
func TestOnlyTheOwnerReadsWhatWasHeldBack(t *testing.T) {
	g := newGroupTown(t, func(protocol.OutsiderParams) protocol.OutsiderResult {
		return protocol.OutsiderResult{Text: "秦悠住院了"}
	})
	addTestCollaborator(t, g.h)
	g.comesTo(g.ask(saying{text: "这个找谁"}), domain.AskUnsure)
	for _, who := range []func(*http.Request){asPrincipal("ops", "ops-token"), asPrincipal("watcher", "watch-token")} {
		w := webCall(t, g.h, "GET", "/api/v1/progress", nil, who)
		if w.Code != 200 || strings.Contains(w.Body.String(), "住院") || strings.Contains(w.Body.String(), "这个找谁") || !strings.Contains(w.Body.String(), "在群里有一问等你看") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	if len(g.forOwner()) != 1 {
		t.Fatal("he does not see it himself")
	}
}

func (g *groupTown) lastQuestion() protocol.OutsiderParams {
	g.t.Helper()
	return g.question(g.mac.count(protocol.MethodAnswerOutsider))
}

func TestTheOwnerTurnsAQuestionDown(t *testing.T) {
	g := newGroupTown(t, func(protocol.OutsiderParams) protocol.OutsiderResult {
		return protocol.OutsiderResult{Text: "秦悠住院了"}
	})
	id := g.ask(saying{text: "这个找谁"})
	g.under(id)
	a := g.comesTo(id, domain.AskUnsure)
	before := len(g.mock.posted())
	if said := g.decides(a, "retry", nil); said == "" {
		t.Fatal("it would only be unsure once more")
	}
	if said := g.decides(a, "dismiss", nil); said != "" {
		t.Fatal(said)
	}
	if a = g.states(id); a.State != domain.AskSettled || a.Draft != "" || len(a.Found) != 0 {
		t.Fatalf("kept %+v", a)
	}
	if left := g.forOwner(); len(left) != 0 || len(g.mock.posted()) != before {
		t.Fatalf("he still sees %+v", left)
	}
}

func TestTheOwnerHasAFailedQuestionTriedAgain(t *testing.T) {
	var mu sync.Mutex
	broken := true
	g := newGroupTown(t, func(q protocol.OutsiderParams) protocol.OutsiderResult {
		mu.Lock()
		defer mu.Unlock()
		if broken {
			return protocol.OutsiderResult{Failed: "MARK-WHY 本机没有登录", Class: domain.ErrAuthInvalid}
		}
		return repeats(q)
	})
	id := g.ask(saying{text: "怎么继续发布"})
	g.hears(id, "现在答不了，请稍后再问。")
	a := g.comesTo(id, domain.AskFailed)
	list := g.forOwner()
	if len(list) != 1 || !strings.Contains(list[0].GroupAsk.Why, "MARK-WHY") || list[0].GroupAsk.State != domain.AskFailed || list[0].GroupAsk.Draft != "" {
		t.Fatalf("he sees %+v", list)
	}
	if strings.Contains(list[0].Title+list[0].Detail, "MARK-WHY") || list[0].Phase == "failed" {
		t.Fatalf("listed as %+v", list[0])
	}
	mu.Lock()
	broken = false
	mu.Unlock()
	// It counts from now how long he may wait for it.
	g.h.SetClock(func() time.Time { return time.Now().Add(askTooOld + time.Hour) })
	n := g.mac.count(protocol.MethodAnswerOutsider)
	if said := g.decides(a, "retry", nil); said != "" {
		t.Fatal(said)
	}
	if a = g.comesTo(id, domain.AskAnswered); a.Why != "" {
		t.Fatalf("still says %q", a.Why)
	}
	g.hears(id, "答：怎么继续发布")
	old := map[string]bool{}
	for i := 1; i <= n; i++ {
		old[g.question(i).Turn.CommandID] = true
	}
	if q := g.lastQuestion(); old[q.Turn.CommandID] { // a device answers to the same number with what it had
		t.Fatalf("the old try was asked for once more: %+v", q.Turn)
	}
	if left := g.forOwner(); len(left) != 0 {
		t.Fatalf("he still sees %+v", left[0].GroupAsk)
	}
	g.quiet()
}

func TestAQuestionWaitsAWeekForTheOwner(t *testing.T) {
	g := newGroupTown(t, func(protocol.OutsiderParams) protocol.OutsiderResult {
		return protocol.OutsiderResult{Text: "秦悠住院了"}
	})
	id := g.ask(saying{text: "这个找谁"})
	g.comesTo(id, domain.AskUnsure)
	g.h.SetClock(func() time.Time { return time.Now().Add(6 * 24 * time.Hour) })
	if len(g.forOwner()) != 1 {
		t.Fatal("it is gone after six days")
	}
	g.h.SetClock(func() time.Time { return time.Now().Add(8 * 24 * time.Hour) })
	if len(g.forOwner()) != 0 {
		t.Fatal("it is never gone")
	}
}

// A credential is of no use to anybody on the page either.
func TestADraftIsKeptWithoutItsCredential(t *testing.T) {
	g := newGroupTown(t, func(protocol.OutsiderParams) protocol.OutsiderResult {
		return protocol.OutsiderResult{Text: "用 sk-proj-Zx81kQm29Lw0Tn4Rb7Yd3Hc6Vf5Ge1Us9 登录"}
	})
	id := g.ask(saying{text: "怎么登录"})
	g.comesTo(id, domain.AskUnsure)
	if raw, _ := json.Marshal(g.forOwner()); strings.Contains(string(raw), "Zx81kQm29") || !strings.Contains(string(raw), "登录") {
		t.Fatalf("he sees %s", raw)
	}
	if n := rows(t, g.h, "SELECT count(*) FROM group_asks WHERE draft||found_json LIKE '%Zx81kQm29%'"); n != 0 {
		t.Fatal("it is in the database")
	}
}

func TestTheOwnerRegistersHisNetworks(t *testing.T) {
	g := newGroupTown(t, func(protocol.OutsiderParams) protocol.OutsiderResult {
		return protocol.OutsiderResult{Text: "它在 10.77.3.9 上"}
	})
	put := func(list ...string) (int, string) {
		w := webCall(t, g.h, "PUT", "/api/v1/groups/networks", list, nil)
		return w.Code, w.Body.String()
	}
	if code, said := put("10.77.0.0/16", "书房"); code != 400 || !strings.Contains(said, "书房") {
		t.Fatalf("%d %s", code, said)
	}
	id := g.ask(saying{text: "网关在哪"})
	g.hears(id, "它在 10.77.3.9 上") // for all Alex knows it belongs to the business
	if code, said := put(" 10.77.3.4/16 ", "fd12:3456::/32", "", "10.77.0.0/16", "192.168.7.20"); code != 200 {
		t.Fatalf("%d %s", code, said)
	}
	nets, err := ownNetworks(t.Context(), g.h)
	want := []netip.Prefix{netip.MustParsePrefix("10.77.0.0/16"), netip.MustParsePrefix("fd12:3456::/32"), netip.MustParsePrefix("192.168.7.20/32")}
	if err != nil || !slices.Equal(nets, want) {
		t.Fatalf("%v %v", nets, err)
	}
	id = g.ask(saying{text: "网关在哪"})
	g.under(id)
	if a := g.comesTo(id, domain.AskUnsure); a.Found[0].Kind != "runtime" {
		t.Fatalf("%+v", a)
	}
	if code, said := put("0.0.0.0/0"); code != 400 {
		t.Fatalf("every address would be his: %d %s", code, said)
	}
}

func TestADraftThatNobodyRewritesIsLeftToTheOwner(t *testing.T) {
	g := newGroupTown(t, func(q protocol.OutsiderParams) protocol.OutsiderResult {
		if q.Turn.PrefixBlock == "" { // it is told nothing but the draft
			return protocol.OutsiderResult{Failed: "MARK-WHY 额度用完了", Class: domain.ErrRateLimit, Input: 3}
		}
		return protocol.OutsiderResult{Text: "秦悠住院了", Input: 4}
	})
	id := g.ask(saying{text: "这个找谁"})
	g.under(id)
	a := g.comesTo(id, domain.AskUnsure)
	if !strings.Contains(a.Why, "MARK-WHY") || a.Draft != "秦悠住院了" || a.Tokens != 7 {
		t.Fatalf("he sees %+v", a)
	}
}

// He is told in words what was wrong, and where he can do something about it.
func TestTheOwnerReadsWhyInWords(t *testing.T) {
	back := time.Now().Add(2 * time.Hour).Truncate(time.Second)
	g := newGroupTown(t, func(q protocol.OutsiderParams) protocol.OutsiderResult {
		if q.Turn.Harness == domain.HarnessCC {
			return protocol.OutsiderResult{Failed: "You've hit your limit", Class: domain.ErrQuotaExhaust, Resets: back.Unix()}
		}
		return protocol.OutsiderResult{Failed: "exit status 7: MARK-RAW"}
	})
	id := g.ask(saying{text: "怎么继续发布"})
	g.under(id)
	a := g.comesTo(id, domain.AskFailed)
	said, raw, _ := strings.Cut(a.Why, "\n\n")
	if want := []string{"mac 上的 Claude Code：额度用完了", "mac 上的 Codex：执行器报了错"}; !slices.Equal(slices.Sorted(strings.SplitSeq(said, "\n")), want) || raw != "exit status 7: MARK-RAW" {
		t.Fatalf("the page says %q", a.Why)
	}
	if rests := g.h.circuit.State(g.mac.id, domain.HarnessCC); rests.CooldownAt == nil || !rests.CooldownAt.Equal(back) {
		t.Fatalf("Claude rests until %v, and its quota is back at %v", rests.CooldownAt, back)
	}
	var word posted
	waitForCondition(t, 5*time.Second, func() bool {
		for _, p := range g.mock.posted() {
			if p.to == "ou_me_dev1" {
				word = p
			}
		}
		return word.to != ""
	}, "the owner to be told in private")
	if !strings.Contains(word.text, "额度用完了") || !strings.Contains(word.text, "再试一次") || strings.Contains(word.body, "MARK-RAW") || !strings.Contains(word.body, "%2Fprogress%3Fshow%3Downer") {
		t.Fatalf("he is told %s", word.body)
	}
}

// Where his bots are, what was asked there and what they would have said is
// for nobody but him, whatever else others may see and do here.
func TestNobodyElseSeesToTheGroups(t *testing.T) {
	g := newGroupTown(t, func(protocol.OutsiderParams) protocol.OutsiderResult {
		return protocol.OutsiderResult{Text: "秦悠住院了"}
	})
	addTestCollaborator(t, g.h)
	g.isPut(putIn, "oc_release", "ou_colleague")
	id := g.ask(saying{text: "这个找谁"})
	a := g.comesTo(id, domain.AskUnsure)
	for name, as := range map[string]func(*http.Request){
		"one who may work here":  asPrincipal("ops", "ops-token"),
		"one who may only watch": asPrincipal("watcher", "watch-token"),
		"a stranger":             func(r *http.Request) { r.RemoteAddr = "10.0.0.9:1"; r.Header.Del("X-Alex-Web") },
	} {
		if w := webCall(t, g.h, "GET", "/api/v1/groups", nil, as); w.Code < 400 || strings.Contains(w.Body.String(), "oc_release") || strings.Contains(w.Body.String(), "发布值班") {
			t.Errorf("%s reads the groups: %d %s", name, w.Code, w.Body)
		}
		thread := "/api/v1/threads/" + string(a.ThreadID)
		for _, at := range []string{"/api/v1/progress", "/api/v1/progress/summary", "/api/v1/threads?groups=only", thread, thread + "/messages", "/api/v1/sessions/" + string(a.SessionID), "/api/v1/search?q=住院", "/api/v1/outbox"} {
			if w := webCall(t, g.h, "GET", at, nil, as); strings.Contains(w.Body.String(), "住院了") {
				t.Errorf("%s reads the draft at %s: %s", name, at, w.Body)
			}
		}
		for at, body := range map[string]any{"asks/" + a.ID + "/answer": map[string]string{"text": "照发"}, "asks/" + a.ID + "/dismiss": nil, "asks/" + a.ID + "/retry": nil, "close-all": nil,
			"switch": map[string]any{"profile_id": g.id, "chat_id": "oc_release", "open": false}} {
			if w := webCall(t, g.h, "POST", "/api/v1/groups/"+at, body, as); w.Code < 400 {
				t.Errorf("%s may %s", name, at)
			}
		}
		if w := webCall(t, g.h, "PUT", "/api/v1/groups/networks", []string{}, as); w.Code < 400 {
			t.Errorf("%s changes his networks", name)
		}
	}
	if got := g.states(id); got.State != domain.AskUnsure || got.Draft != "秦悠住院了" {
		t.Errorf("it came to %+v", got)
	}
}
