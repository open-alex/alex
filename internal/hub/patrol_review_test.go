package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	patrolPage = "/api/v1/rsi/proposals?review=1"
	patrolEdit = "/api/v1/rsi/review"
)

type patrolView struct {
	Tracked []trackedFailure `json:"tracked"`
	Shown   []RSIProposal    `json:"proposals"`
	Quiet   []RSIProposal    `json:"acknowledged"`
	Groups  []patrolGroup    `json:"failures"`
}

func readPatrol(t *testing.T, h *Hub) patrolView {
	t.Helper()
	w := webCall(t, h, "GET", patrolPage, nil, viaDomain)
	var view patrolView
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &view) != nil {
		t.Fatalf("reading private patrol results: HTTP %d", w.Code)
	}
	return view
}

func editPatrol(t *testing.T, h *Hub, body any, status int) domain.MissionID {
	t.Helper()
	w := webCall(t, h, "POST", patrolEdit, body, viaDomain)
	var reply struct {
		ID domain.MissionID `json:"mission_id"`
	}
	if w.Code != status || status == 200 && json.Unmarshal(w.Body.Bytes(), &reply) != nil {
		t.Fatalf("editing patrol results: HTTP %d, want %d", w.Code, status)
	}
	return reply.ID
}

func refreshPatrol(t *testing.T, h *Hub) patrolView {
	t.Helper()
	w := webCall(t, h, "POST", "/api/v1/rsi/patrol", nil, viaDomain)
	var reply struct {
		Shown []RSIProposal `json:"created"`
	}
	v := readPatrol(t, h)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || !slices.Equal(reply.Shown, v.Shown) {
		t.Fatalf("patrol and reload disagree: HTTP %d", w.Code)
	}
	return v
}

func TestPatrolReviewOnlyOnTheOwnersPage(t *testing.T) {
	h := privateTestHub(t)
	h.circuit.RecordFailure("nod_mac", domain.HarnessCC, domain.ErrAuthInvalid, "unavailable")
	view := refreshPatrol(t, h)
	if len(view.Shown) != 1 {
		t.Fatal("missing the executor notice")
	}
	n := view.Shown[0]
	if strings.Contains(n.Evidence, "unavailable") {
		t.Fatal("patrol repeats a raw device report")
	}
	rawSaved := must(h.store.GetSystemState(t.Context(), rsiFoundKey))
	if strings.Contains(rawSaved, "unavailable") {
		t.Fatal("raw device report persisted in patrol")
	}
	// Older versions stored reports from any channel. A read must filter
	// those too, even before another check overwrites the snapshot.
	legacy := n
	legacy.Evidence = "private group report"
	if err := h.store.SetSystemState(t.Context(), rsiFoundKey, string(must(json.Marshal([]RSIProposal{legacy})))); err != nil {
		t.Fatal(err)
	}
	if v := readPatrol(t, h); len(v.Shown) != 1 || v.Shown[0].Evidence != n.Evidence {
		t.Fatal("old circuit evidence was exposed")
	}
	body := patrolChange{Action: "acknowledge", ID: n.ID, Version: n.Version}
	for name, via := range map[string]func(*http.Request){
		"local command":         viaCommand,
		"collaborator":          everybody["协作者"],
		"token without browser": everybody["本人令牌"],
		"no browser header":     func(r *http.Request) { r.Header.Del("X-Alex-Web") },
	} {
		if got := webCall(t, h, "GET", patrolPage, nil, via).Code; got != http.StatusForbidden {
			t.Fatalf("%s read a private review: HTTP %d", name, got)
		}
		if got := webCall(t, h, "POST", patrolEdit, body, via).Code; got != http.StatusForbidden {
			t.Fatalf("%s changed a private review: HTTP %d", name, got)
		}
	}
	// A forwarded request missing the private site login fails at the HTTPS gate.
	forwarded := func(r *http.Request) { r.Header.Set("X-Forwarded-For", "192.0.2.30") }
	if webCall(t, h, "GET", patrolPage, nil, forwarded).Code != http.StatusUnauthorized || webCall(t, h, "POST", patrolEdit, body, forwarded).Code != http.StatusUnauthorized {
		t.Fatal("forwarded headers were enough to reach the owner's page")
	}
	// Exercise the local page over HTTP as well as the signed-in domain above.
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(t.Context(), "POST", srv.URL+patrolEdit, strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Alex-Web", "1")
	req.Header.Set("Origin", srv.URL)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if v := readPatrol(t, h); resp.StatusCode != 200 || len(v.Shown) != 0 || len(v.Quiet) != 1 || v.Quiet[0].ID != n.ID {
		t.Fatalf("the owner's local edit was not visible on the domain: HTTP %d", resp.StatusCode)
	}
}

func TestPatrolReviewRecordsTheCurrentFailuresOnce(t *testing.T) {
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	letHimIn(t, h)
	mac := newStopDevice(t, h, "mac")
	ctx := t.Context()
	const input, report, injected = "private source instruction", "private executor report", "client-supplied replacement"
	res := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": input, "harness": "fake", "node": "mac"}, viaDomain)
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrProtocol, "message": report}))
	first := must(h.store.GetSession(ctx, res.SessionID))
	thread := must(h.store.GetThread(ctx, res.ThreadID))
	now := time.Now().UTC().Add(time.Hour)
	setTestNow(h, now)
	newSession := func(chat domain.ChatID, node domain.NodeID, harness domain.HarnessKind) domain.Session {
		t.Helper()
		th := must(h.store.CreateThread(ctx, domain.Thread{ChatID: chat, AgentID: thread.AgentID}, store.ByOwner))
		return must(h.store.CreateSession(ctx, domain.Session{ThreadID: th.ID, NodeID: node, Harness: harness, Status: domain.SessionCompleted}))
	}
	fail := func(sess domain.Session, class domain.ErrorClass, ago time.Duration) domain.MessageID {
		t.Helper()
		th := must(h.store.GetThread(ctx, sess.ThreadID))
		m := must(h.store.AppendDeviceFailure(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: sess.ID,
			SenderType: "system", SenderID: string(sess.Harness), Direction: "outbound", Content: report, CreatedAt: now.Add(-ago)}, class))
		return m.ID
	}
	// Same class on two devices and two executors, with the same session
	// failing twice. The rarer, newer class should not displace any of them.
	second := newSession(thread.ChatID, mac.id, first.Harness)
	other := newSession(thread.ChatID, mac.id, domain.HarnessCC)
	away := newSession(thread.ChatID, "nod_other", first.Harness)
	fail(first, domain.ErrProtocol, 20*time.Minute)
	latest := fail(second, domain.ErrProtocol, 10*time.Minute)
	fail(first, domain.ErrProtocol, 15*24*time.Hour)
	fail(other, domain.ErrProtocol, 6*time.Minute)
	fail(other, domain.ErrProtocol, 4*time.Minute)
	fail(away, domain.ErrProtocol, 7*time.Minute)
	fail(away, domain.ErrProtocol, 5*time.Minute)
	fail(first, domain.ErrTimeout, time.Minute)
	outside := must(h.store.UpsertChat(ctx, domain.Chat{Channel: "feishu", AgentID: thread.AgentID, ExternalChatID: "ext:group"}))
	fail(newSession(outside.ID, mac.id, first.Harness), domain.ErrProtocol, time.Minute)
	private := must(h.store.UpsertChat(ctx, domain.Chat{Channel: "feishu", AgentID: thread.AgentID, ExternalChatID: "private"}))
	dm := newSession(private.ID, mac.id, first.Harness)
	bind := func(who string) string {
		t.Helper()
		cfg := domain.FeishuConfig{Mode: "ws", AppID: "app-test", OwnerOpenID: who}
		raw, _ := json.Marshal(cfg)
		if err := h.store.SetSystemState(ctx, feishu.ConfigKey, string(raw)); err != nil {
			t.Fatal(err)
		}
		return feishuOwnerBinding(cfg)
	}
	payload, _ := json.Marshal(map[string]string{"chat_type": "p2p", "chat_id": "private", "owner_scope": bind("first")})
	_ = must(h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", ChatID: private.ID, ThreadID: dm.ThreadID,
		IdempotencyKey: "private-reply", PayloadJSON: string(payload), Status: "sent"}))
	fail(dm, domain.ErrProtocol, 2*time.Minute)
	before := readPatrol(t, h).Groups
	if len(before) != 3 || before[0].Events != 4 || before[0].Threads != 3 || before[0].ThreadID != dm.ThreadID {
		t.Fatal("the bound private conversation should count, the group should not")
	}
	bind("replacement")
	groups := readPatrol(t, h).Groups
	if len(groups) != 3 || groups[0].Events != 3 || groups[0].Threads != 2 || groups[0].MessageID != latest ||
		groups[0].ThreadID != second.ThreadID || !groups[0].Latest.Equal(now.Add(-10*time.Minute)) ||
		groups[1].Events != 2 || groups[1].Harness != domain.HarnessCC || groups[1].ThreadID != other.ThreadID ||
		groups[2].Events != 2 || groups[2].ThreadID != away.ThreadID {
		t.Fatal("wrong count, ranking or private destination after rebinding")
	}
	if raw, _ := json.Marshal(groups); strings.Contains(string(raw), input) || strings.Contains(string(raw), report) {
		t.Fatal("private words leaked into the review")
	}
	old := groups[0]
	fail(second, domain.ErrProtocol, time.Second)
	editPatrol(t, h, patrolChange{Action: "record", ID: old.ID, Version: old.Version}, 409)
	g := readPatrol(t, h).Groups[0]
	if g.ID != old.ID || g.Version == old.Version || g.Events != 4 || g.Baseline != nil || len(g.Checks) != 3 {
		t.Fatal("a new failure should change the version, not the group")
	}
	body := map[string]any{"action": "record", "id": g.ID, "version": g.Version, "goal": injected, "checks": []string{injected}, "events": 999, "threads": 999}
	messages, queued := count(t, h, "messages"), count(t, h, "instructions")
	mend := broken(t, h, "INSERT ON system_state WHEN NEW.key LIKE 'patrol-mission:%'")
	editPatrol(t, h, body, 500)
	mend()
	if count(t, h, "missions") != 0 || count(t, h, "mission_revisions") != 0 || readPatrol(t, h).Groups[0].Baseline != nil {
		t.Fatal("a failed link left part of the mission behind")
	}
	mid := editPatrol(t, h, body, 200)
	if mid == "" || editPatrol(t, h, body, 200) != mid || count(t, h, "missions") != 1 {
		t.Fatal("replaying a record request created a duplicate")
	}
	m, revs, err := h.store.GetMission(ctx, mid)
	if err != nil || len(revs) != 1 || revs[0].Goal != g.Goal || !slices.Equal(revs[0].Milestones, g.Checks) ||
		len(revs[0].Constraints) == 0 || revs[0].AuthorID != "owner" {
		t.Fatalf("the mission was not created from the server's reviewed goal: %v", err)
	}
	raw, _ := json.Marshal([]any{m, revs})
	for _, text := range []string{input, report, injected} {
		if strings.Contains(string(raw), text) {
			t.Fatal("unreviewed words leaked into the mission")
		}
	}
	fail(second, domain.ErrProtocol, time.Millisecond)
	nowGroup := readPatrol(t, h).Groups[0]
	if b := nowGroup.Baseline; nowGroup.Events != 5 || b == nil || b.Mission != mid || b.Events != 4 || b.Threads != 2 {
		t.Fatal("later events overwrote the baseline")
	}
	if len(must(h.store.ListMissionThreads(ctx, mid))) != 0 || must(h.store.GetThread(ctx, thread.ID)).MissionID != "" ||
		count(t, h, "messages") != messages+1 || count(t, h, "instructions") != queued || count(t, h, "approvals") != 0 ||
		count(t, h, "outbox") != 1 || mac.count(protocol.MethodDispatchCommand) != 1 {
		t.Fatal("recording a finding moved, dispatched, approved or sent something")
	}
	setTestNow(h, now.AddDate(0, 0, 15))
	later := readPatrol(t, h)
	if len(later.Groups) != 0 || len(later.Tracked) != 1 || later.Tracked[0].Baseline.Mission != mid || later.Tracked[0].Baseline.Events != 4 || later.Tracked[0].Events != 0 {
		t.Fatal("expired evidence must not lose the investigation or count old failures as current")
	}

}

func TestPatrolQuietKeepsItsDeadlineAndRejectsOldTabs(t *testing.T) {
	h := privateTestHub(t)
	t.Cleanup(func() { say.Use("") })
	start := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	setTestNow(h, start)
	for range 3 {
		if err := h.store.RecordUsage(t.Context(), domain.UsageEvent{Harness: domain.HarnessCC, InputTokens: 200, CreatedAt: start}); err != nil {
			t.Fatal(err)
		}
	}
	one := func(v patrolView, quiet bool) RSIProposal {
		t.Helper()
		if !quiet && len(v.Quiet) == 0 && len(v.Shown) == 1 && v.Shown[0].QuietUntil == nil {
			return v.Shown[0]
		}
		if quiet && len(v.Shown) == 0 && len(v.Quiet) == 1 && v.Quiet[0].QuietUntil != nil && v.Quiet[0].QuietUntil.Equal(start.AddDate(0, 0, 30)) {
			return v.Quiet[0]
		}
		t.Fatalf("quiet=%v: %d shown and %d acknowledged, or wrong deadline", quiet, len(v.Shown), len(v.Quiet))
		return RSIProposal{}
	}
	change := func(n RSIProposal, action string, status int) {
		t.Helper()
		editPatrol(t, h, patrolChange{ID: n.ID, Version: n.Version, Action: action}, status)
	}
	original := one(refreshPatrol(t, h), false)
	change(original, "acknowledge", 200)
	hidden := one(readPatrol(t, h), true)
	change(hidden, "restore", 200)
	restored := one(readPatrol(t, h), false)
	// Same clock, same evidence, but a newer choice in another tab.
	change(original, "acknowledge", 409)
	change(restored, "acknowledge", 200)
	change(hidden, "restore", 409)
	again := one(readPatrol(t, h), true)
	say.Use("en")
	setTestNow(h, start.AddDate(0, 0, 1))
	translated := one(refreshPatrol(t, h), true)
	if original.ID == "" || translated.ID != original.ID || original.Kind != "prefix_reuse" || translated.Title == original.Title {
		t.Fatal("changing the language lost the identity or kept the old text")
	}
	change(again, "restore", 409)
	deadline := start.AddDate(0, 0, 30)
	setTestNow(h, deadline.Add(-time.Nanosecond))
	one(refreshPatrol(t, h), true)
	setTestNow(h, deadline)
	if n := one(readPatrol(t, h), false); n.ID != original.ID {
		t.Fatal("the original notice was not back after 30 days")
	}
	if count(t, h, "approvals") != 0 || count(t, h, "missions") != 0 || count(t, h, "outbox") != 0 {
		t.Fatal("a quiet notice started work or asked the owner")
	}
}

func TestPatrolQuietMissingCostsDoesNotHideABudgetStop(t *testing.T) {
	h := privateTestHub(t)
	ctx := t.Context()
	setTestNow(h, time.Date(2026, 12, 29, 12, 0, 0, 0, time.Local))
	if _, err := h.UpdateBudgetConfig(ctx, BudgetConfig{DailyCostLimitUSD: 1}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := h.noteTurnEnded(ctx, "ses", true); err != nil {
			t.Fatal(err)
		}
	}
	v := refreshPatrol(t, h)
	if len(v.Shown) != 1 || v.Shown[0].Kind != "budget" || h.GetBudgetStatus(ctx).Paused {
		t.Fatal("expected only the missing usage warning")
	}
	prior := v.Shown[0]
	editPatrol(t, h, patrolChange{Action: "acknowledge", ID: prior.ID, Version: prior.Version}, 200)
	if muted := refreshPatrol(t, h); len(muted.Shown) != 0 || len(muted.Quiet) != 1 {
		t.Fatal("the warning was not acknowledged")
	}
	if !spend(t, h, 1.25).Paused {
		t.Fatal("expected the daily limit to pause work")
	}
	current := refreshPatrol(t, h)
	if len(current.Shown) != 1 || current.Shown[0].Kind != "budget" || current.Shown[0].ID == prior.ID || !strings.Contains(current.Shown[0].Evidence, "自动派发已停下") {
		t.Fatal("the earlier acknowledgement hid a new budget stop")
	}
	editPatrol(t, h, patrolChange{Action: "acknowledge", ID: prior.ID, Version: prior.Version}, 409)
	if !h.GetBudgetStatus(ctx).Paused || len(readPatrol(t, h).Shown) != 1 {
		t.Fatal("an old tab resumed or hid the hard budget stop")
	}
}
