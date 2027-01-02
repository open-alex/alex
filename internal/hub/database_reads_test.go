package hub

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// queriesOf counts how often do asks the database. No connection is kept meanwhile, so
// each question closes one. What else the Hub does now and then can only add to it.
func queriesOf(h *Hub, do func()) int64 {
	db := h.store.Reader()
	db.SetMaxIdleConns(-1)
	defer db.SetMaxIdleConns(4)
	least := int64(1 << 40)
	for range 5 {
		before := db.Stats().MaxIdleClosed
		do()
		least = min(least, db.Stats().MaxIdleClosed-before)
	}
	return least
}

// The page with the models shows who each tier would go to. All of that is picked from
// one reading of the devices and the settings, however many tiers and executors there are.
func TestModelsPageReadsDevicesAndSettingsOnce(t *testing.T) {
	h := newTestHub(t)
	for i := range 5 {
		d := newStopDevice(t, h, fmt.Sprint("host", i))
		var list []domain.NodeHarness
		for _, kind := range []domain.HarnessKind{"cc", "codex"} {
			list = append(list, domain.NodeHarness{Harness: kind, Status: "ready", Capabilities: adapter.CatalogToCapabilities(domain.HarnessCatalog{Models: []domain.ModelOption{{ID: "one"}}})})
		}
		if err := h.nodes.setHarnesses(t.Context(), d.id, list); err != nil {
			t.Fatal(err)
		}
		noteModel(t.Context(), h, domain.Session{NodeID: d.id, Harness: "codex", Model: "gone"}, true)
	}
	n := queriesOf(h, func() {
		if w := webCall(t, h, "GET", "/api/v1/tiers", nil, viaLocal); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
	})
	if most := int64(2*5 + 9); n > most { // two for each device, who was given work last, and each setting once
		t.Fatalf("%d queries, want %d at most", n, most)
	}
}

func TestTimelineReadsItsConversationsTogether(t *testing.T) {
	h, mac := ownerDesk(t)
	said := 0
	say := func(n int) int64 {
		for range n {
			said++
			tell(t, h, "", fmt.Sprintf("第 %d 件要查的事", said), nil)
			cmd := mac.dispatched(said)
			mac.works(cmd, "cli-"+string(cmd.SessionID))
			mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "查完了"}))
			mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
		}
		waitForCondition(t, 5*time.Second, func() bool {
			rows := timelineOf(t, h, "").Rows
			done := 0
			for _, r := range rows {
				if strings.Contains(r.Text, "查完了") {
					done++
				}
			}
			return done == said
		}, "all of them to be answered")
		return queriesOf(h, func() { timelineOf(t, h, "") })
	}
	const session = 3 // of each of the last twenty, for where the next sentence would go on
	few := say(2)
	if many := say(6); many-few > 6*session {
		t.Fatalf("%d queries for 2 conversations and %d for 8: where each takes place is read by itself", few, many)
	}
}

// Every piece of an answer comes as a record of the device. To tell whether it is new
// takes one number, and not all that is known of the device.
func TestARecordOfADeviceReadsOnlyItsNumber(t *testing.T) {
	h := newTestHub(t)
	d := newStopDevice(t, h, "mac")
	h.nodes.mu.RLock()
	nc := h.nodes.conns[d.id]
	h.nodes.mu.RUnlock()
	// The Hub still looks after the device that has just come.
	waitForCondition(t, 3*time.Second, func() bool {
		return queriesOf(h, func() { h.nodes.take(t.Context(), nc, protocol.NodeEventParams{NodeID: d.id}) }) == 1
	}, "a record that is there already to take one query")
}

// What the day cost is added up from every report of the day. Nobody needs it after each
// report unless there is a limit. That an answer came with its usage counts in any case.
func TestWithoutALimitAReportDoesNotAddUpTheDay(t *testing.T) {
	h := newTestHub(t)
	report := func() {
		if err := h.noteUsageReported(t.Context(), "ses"); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := h.noteTurnEnded(t.Context(), "ses_silent", true); err != nil {
			t.Fatal(err)
		}
	}
	if n := h.GetBudgetStatus(t.Context()).ConsecutiveUsageUnknown; n != 2 {
		t.Fatal(n)
	}
	report()
	if n := h.GetBudgetStatus(t.Context()).ConsecutiveUsageUnknown; n != 0 {
		t.Fatalf("still %d answers in a row without usage", n)
	}
	paused := func() { h.IsBudgetPaused(t.Context()) }
	free, asked := queriesOf(h, report), queriesOf(h, paused)
	if _, err := h.UpdateBudgetConfig(t.Context(), BudgetConfig{DailyCostLimitUSD: 5}); err != nil {
		t.Fatal(err)
	}
	if held := queriesOf(h, report); free >= held {
		t.Fatalf("a report takes %d queries without a limit and %d with one", free, held)
	}
	if held := queriesOf(h, paused); asked >= held {
		t.Fatalf("whether work has to wait takes %d queries without a limit and %d with one", asked, held)
	}
}

func TestAConversationReadsOnlyItsOwnApprovals(t *testing.T) {
	h, mac := ownerDesk(t)
	one, other := tell(t, h, "", "第一件", nil), tell(t, h, "", "第二件", nil)
	mac.dispatched(2)
	ask := func(id string, of SendResult, payload string) {
		if _, err := h.store.CreateApproval(t.Context(), domain.Approval{ID: domain.ApprovalID(id), ThreadID: of.ThreadID, SessionID: of.SessionID, NodeID: mac.id, Kind: domain.ApprovalToolPerm, Payload: payload, CreatedAt: h.now(), ExpiresAt: h.now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	ask("apr_mine", one, `{"tool":"Bash"}`)
	page := func() {
		var v struct{ Approvals []struct{ ID string } }
		w := webCall(t, h, "GET", "/api/v1/threads/"+string(one.ThreadID), nil, viaDomain)
		if json.Unmarshal(w.Body.Bytes(), &v) != nil || len(v.Approvals) != 1 || v.Approvals[0].ID != "apr_mine" {
			t.Fatalf("%d %+v", w.Code, v)
		}
	}
	took := func() uint64 {
		var a, b runtime.MemStats
		least := uint64(1 << 62)
		for range 5 {
			runtime.ReadMemStats(&a)
			page()
			runtime.ReadMemStats(&b)
			least = min(least, b.TotalAlloc-a.TotalAlloc)
		}
		return least
	}
	before := took()
	for i := range 40 {
		ask(fmt.Sprint("apr_", i), other, `{"tool":"Bash","args":{"command":"`+strings.Repeat("x", 50_000)+`"}}`)
	}
	if after := took(); after > before+1<<20 {
		t.Fatalf("%d KB before another conversation asked, %d KB after", before>>10, after>>10)
	}
}

func TestUsageOfTheDay(t *testing.T) {
	h := newTestHub(t)
	for hours, tokens := range map[int]int64{1: 20, 23: 300, 25: 5000} {
		if err := h.store.RecordUsage(t.Context(), domain.UsageEvent{SessionID: domain.SessionID(fmt.Sprint(hours)), Harness: "codex", InputTokens: tokens, OutputTokens: 1, CreatedAt: h.now().Add(-time.Duration(hours) * time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	var v struct {
		ByHarness []domain.HarnessUsage `json:"by_harness"`
	}
	if w := webCall(t, h, "GET", "/api/v1/telemetry/day", nil, viaLocal); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || len(v.ByHarness) != 1 || v.ByHarness[0].InputTokens != 320 || v.ByHarness[0].Runs != 2 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
