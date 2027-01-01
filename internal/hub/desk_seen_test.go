package hub

import (
	"net/http"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// stands tells how a result is on the page of the matters.
func stands(t *testing.T, h *Hub, title string) string {
	t.Helper()
	for _, r := range everyResult(t, h) {
		if r.Title == title {
			return r.State
		}
	}
	t.Fatalf("no result %q", title)
	return ""
}

func makes(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams, title, summary string, product map[string]any) {
	t.Helper()
	if _, why := calls(t, h, cmd, protocol.ProductTool, map[string]any{"result": map[string]any{"title": title, "summary": summary}, "products": []map[string]any{product}}); why != "" {
		t.Fatal(why)
	}
}

// He gets a plan with a question, and picks. What is done from there is the same matter: it is
// being done, and nothing of it waits for him, on the desk as well as among the matters.
func TestDeskGoesOnWithWhatHePicked(t *testing.T) {
	h, mac := ownerDesk(t)
	tid := chat(t, h, "想一下目标模式怎么做，确认后上线", map[string]string{"harness": "cc"}).ThreadID
	cmd := mac.dispatched(1)
	mac.works(cmd, "plan")
	makes(t, h, cmd, "目标模式方案", "方案写好了，等本人定权限", map[string]any{"kind": "page", "title": "方案", "note": "第 1 版", "url": "https://wiki.example.com/plan", "state": "ready"})
	asks(t, h, cmd, map[string]any{"action": "wrap", "pending": []string{"定下权限后分三批施工"}})
	putsQuestion(t, h, cmd, mac.id, ways("不在场时用什么权限？", "沿用对话的档位", "不会卡在审批上", "最高到自动", "途中会停下来"))
	mac.answers(cmd, "方案写好了，等你定一件事。")
	if rows := homeRows(t, h); rows[string(tid)].State != resultOwner {
		t.Fatalf("the question: %+v", rows)
	}

	open := must(h.store.OpenChoices(t.Context(), ""))
	if len(open) != 1 {
		t.Fatalf("%+v", open)
	}
	if w := webCall(t, h, http.MethodPost, "/api/v1/choices/"+open[0].ID+"/pick", map[string]any{"option": 0}, viaLocal); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	next := mac.dispatched(2)
	mac.works(next, "build")
	if rows := homeRows(t, h); len(rows) != 1 || rows[string(tid)].State != resultDoing || rows[string(tid)].Title != "目标模式方案" || rows[string(tid)].Result == "" {
		t.Fatalf("picked, and being done: %+v", rows)
	}
	if got := stands(t, h, "目标模式方案"); got != resultDoing {
		t.Fatalf("among the matters: %s", got)
	}

	// It comes to an end with something else. The plan is not what he is shown then, and what
	// was still to be done and nobody has ticked off is there again.
	makes(t, h, next, "目标模式可以用了", "第一批做好了", map[string]any{"kind": "finding", "title": "试用记录", "note": "三轮"})
	mac.answers(next, "第一批做好了。")
	rows := homeRows(t, h)
	if len(rows) != 2 || rows[string(tid)].Title != "目标模式可以用了" || rows[string(tid)].State == resultDoing {
		t.Fatalf("done: %+v", rows)
	}
	if left := wrapRows(t, h)["定下权限后分三批施工"]; left.State != resultFailed {
		t.Fatalf("what is left: %+v", left)
	}
	if got := stands(t, h, "目标模式方案"); got != resultDone {
		t.Fatalf("the plan: %s", got)
	}
}

// A conversation goes on with something else. What it made before is not being made again, and
// he has seen it. What has not gone live stays, whatever he talks about.
func TestDeskLetsGoOfWhatHeHasSeen(t *testing.T) {
	const commit = "32f450b17006bc467928f0f24762baffcd38b4b2"
	for name, c := range map[string]struct {
		product map[string]any
		board   string
		stays   string
	}{
		"an answer":          {map[string]any{"kind": "finding", "title": "记录", "note": "x"}, "", ""},
		"a draft":            {map[string]any{"kind": "page", "title": "稿子", "note": "x", "url": "https://wiki.example.com/a", "state": "draft"}, "", ""},
		"code that is live":  {map[string]any{"kind": "code", "title": "改动", "note": "x", "commit": commit}, releaseLive, ""},
		"code in the queue":  {map[string]any{"kind": "code", "title": "改动", "note": "x", "commit": commit}, "queued", undelivered},
		"code that fell out": {map[string]any{"kind": "code", "title": "改动", "note": "x", "commit": commit}, releaseFailed, resultFailed},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			h.cfg.HomeDir = t.TempDir()
			mac.answer = func(msg protocol.WireMessage) any {
				if msg.Method == protocol.MethodCommitFacts {
					return protocol.CommitFacts{Repository: "/work/site", Commit: commit, Count: 1}
				}
				return nil
			}
			tid := chat(t, h, "先做第一件", map[string]string{"harness": "cc", "cwd": "/work/site"}).ThreadID
			cmd := mac.dispatched(1)
			mac.works(cmd, "first")
			makes(t, h, cmd, "第一件", "做好了", c.product)
			if c.board != "" {
				writeBoard(t, h, "site", "", map[string]any{"commit": commit, "title": "x", "state": c.board})
				followReleases(t.Context(), h)
			}
			mac.answers(cmd, "第一件做好了。")
			id := homeRows(t, h)[string(tid)].Result
			if id == "" {
				t.Fatalf("not listed: %+v", homeRows(t, h))
			}
			tell(t, h, tid, "另外，今天星期几？", nil)
			next := mac.dispatched(2)
			mac.works(next, "first")
			check := func(when string) {
				t.Helper()
				if got := homeRows(t, h)[id].State; got != c.stays {
					t.Errorf("%s: %q, want %q", when, got, c.stays)
				}
			}
			check("while it is at the next")
			if got := homeRows(t, h)[string(tid)]; got.State != resultDoing || got.Title == "第一件" {
				t.Errorf("the next: %+v", got)
			}
			if got := stands(t, h, "第一件"); c.stays == "" && got != resultDone {
				t.Errorf("made and done, and called %s", got)
			}
			mac.answers(next, "周四。")
			check("after that")
		})
	}
}

// What needs him is off the list while it is at work with what he answered, and back if that
// was about something else. What is left to do is not called unfinished while it is being done.
func TestDeskNotesWhileItIsAtWork(t *testing.T) {
	h, mac := ownerDesk(t)
	tid := chat(t, h, "订会场", map[string]string{"harness": "cc"}).ThreadID
	cmd := mac.dispatched(1)
	mac.works(cmd, "hall")
	asks(t, h, cmd, map[string]any{"action": "wrap", "pending": []string{"预订音响"}, "need_owner": []string{"请定日期"}})
	mac.answers(cmd, "日期选哪天？")
	if got := wrapRows(t, h); len(got) != 2 || got["请定日期"].State != resultOwner {
		t.Fatal(got)
	}
	tell(t, h, tid, "周日", nil)
	next := mac.dispatched(2)
	mac.works(next, "hall")
	if rows := homeRows(t, h); len(rows) != 1 || rows[string(tid)].State != resultDoing {
		t.Fatalf("at work: %+v", rows)
	}
	mac.answers(next, "好的")
	if got := wrapRows(t, h); len(got) != 2 || got["请定日期"].State != resultOwner || got["预订音响"].State != resultFailed {
		t.Fatalf("nothing may get lost: %+v", got)
	}
}

// Who asked has the answer: the conversation that split its question up, or an agent at a
// terminal. What a schedule asked for him he still sees.
func TestDeskIsNotForAnswersToOthers(t *testing.T) {
	h, mac, first, f := startChecks(t)
	advanceParallel(t.Context(), h)
	mac.answers(first, "我会分别核对时间和费用。")
	advanceParallel(t.Context(), h)
	for i := range 2 {
		part := mac.dispatched(i + 2)
		mac.works(part, "part")
		mac.answers(part, "核对过了。")
		if rows := homeRows(t, h); rows[string(part.ThreadID)].ID != "" {
			t.Fatalf("a part: %+v", rows[string(part.ThreadID)])
		}
	}
	if f.Root != first.ThreadID {
		t.Fatal("not the parts of this conversation")
	}
}

func TestDeskIsNotForAnswersToAgents(t *testing.T) {
	for by, sender := range map[string]string{"other": "cli", "schedule": "trigger"} {
		h, mac := ownerDesk(t)
		tid := chat(t, h, "补开机自启", map[string]string{"harness": "cc"}).ThreadID
		cmd := mac.dispatched(1)
		mac.works(cmd, "work")
		mac.answers(cmd, "补好了。")
		if homeRows(t, h)[string(tid)].State != "replied" {
			t.Fatal("his own is not listed")
		}
		for q, arg := range map[string]any{
			`UPDATE threads SET begun_by=?2 WHERE id=?1`:                                                                               by,
			`UPDATE messages SET sender_id=?2 WHERE sender_type='user' AND thread_id=?1`:                                               sender,
			`DELETE FROM system_state WHERE key IN (SELECT 'owner-word:'||id FROM messages WHERE thread_id=?1) AND coalesce(?2,'')=''`: nil,
		} {
			if _, err := h.store.Writer().ExecContext(t.Context(), q, tid, arg); err != nil {
				t.Fatal(err)
			}
		}
		if got := homeRows(t, h)[string(tid)]; (got.ID != "") != (by == "schedule") {
			t.Errorf("%s: %+v", by, got)
		}
	}
}

func TestDeskSeen(t *testing.T) {
	made := time.Now().Add(-time.Hour)
	commit := store.Product{Thread: "t", Kind: "code", Commit: "abcdef0", State: store.ProductCommitted, Known: true, At: made, Changed: made}
	elsewhere := commit
	elsewhere.Untracked = true
	page := store.Product{Thread: "t", Kind: "page", State: "ready", At: made, Changed: made}
	again := page
	again.Changed = made.Add(2 * time.Hour) // brought up to date after he spoke
	other := page
	other.Thread = "u"
	for name, c := range map[string]struct {
		products []store.Product
		state    string
		seat     bool
		want     bool
	}{
		"looked at":                          {[]store.Product{page}, "replied", false, true},
		"at the front desk":                  {[]store.Product{page}, "replied", true, false},
		"changed since":                      {[]store.Product{again}, "replied", false, false},
		"partly made where he was not":       {[]store.Product{page, other}, "replied", false, false},
		"a commit that may still go live":    {[]store.Product{commit}, unverified, false, false},
		"a commit where nothing is released": {[]store.Product{elsewhere, page}, unverified, false, true},
		"one of each":                        {[]store.Product{elsewhere, commit}, unverified, false, false},
		"not delivered":                      {[]store.Product{page}, undelivered, false, false},
		"failed":                             {[]store.Product{page}, resultFailed, false, false},
	} {
		d := deskRecords{threads: map[domain.ThreadID]store.DeskThread{"t": {ID: "t", Said: made.Add(time.Minute)}}, shared: map[domain.ThreadID]bool{"t": c.seat}}
		if got := d.seen(store.Result{Thread: "t", Products: c.products}, c.state); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// A goal is one matter, also once another turn has begun there: it stood under 没做完 for what
// it had made, and under 在做 for the turn, at the same time.
func TestDeskKeepsAGoalInOneRow(t *testing.T) {
	const commit = "32f450b17006bc467928f0f24762baffcd38b4b2"
	h, mac := ownerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	mac.answer = func(msg protocol.WireMessage) any {
		if msg.Method == protocol.MethodCommitFacts {
			return protocol.CommitFacts{Repository: "/work/site", Commit: commit, Count: 1}
		}
		return nil
	}
	tid := chat(t, h, "分三批做目标模式，负责到底", map[string]string{"harness": "cc", "cwd": "/work/site"}).ThreadID
	cmd := mac.dispatched(1)
	mac.works(cmd, "first")
	asks(t, h, cmd, map[string]any{"action": "goal", "goal": "三批都上线", "hold": true})
	makes(t, h, cmd, "第一批", "提交了", map[string]any{"kind": "code", "title": "第一批", "note": "x", "commit": commit})
	writeBoard(t, h, "site", "", map[string]any{"commit": commit, "title": "第一批", "state": "queued"})
	followReleases(t.Context(), h)
	mac.answers(cmd, "第一批在排队。")
	goal := string(mustThread(t, h, tid).MissionID)
	one := func(when, state string) {
		t.Helper()
		rows := homeRows(t, h)
		if len(rows) != 1 || rows[goal].State != state || rows[goal].Result == "" {
			t.Fatalf("%s, want one row that is %s: %+v", when, state, rows)
		}
	}
	one("made", undelivered)
	tell(t, h, tid, "接着做第二批", nil)
	next := mac.dispatched(2)
	mac.works(next, "second")
	one("at the next", resultDoing)
	mac.answers(next, "第二批做到一半。")
	one("after that", undelivered)
}
