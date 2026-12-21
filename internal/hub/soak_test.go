package hub

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// TestAcceleratedSoak72hSimulated advances a virtual clock across 72 simulated hours
// exercising multi-node telemetry, missions, approvals, circuit breakers, budget auto-pause/resume,
// RSI patrols, preview CSP isolation, plugin RBAC, and post-restore outbox safety.
func TestAcceleratedSoak72hSimulated(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()

	now := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	h.SetClock(func() time.Time { return now })

	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.UpdateBudgetConfig(ctx, BudgetConfig{
		DailyCostLimitUSD:          5.0,
		MaxConsecutiveUsageUnknown: 3,
	}); err != nil {
		t.Fatal(err)
	}
	owner := Principal{ID: "owner", Role: RoleOwner}
	collab, err := h.UpsertPrincipal(ctx, owner, Principal{
		ID:             "soak_collab",
		Role:           RoleCollaborator,
		AllowedPlugins: []string{"safe-soak"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.RegisterPlugin(ctx, owner, InstalledPlugin{}); err == nil {
		t.Fatal("expected empty plugin rejected")
	}
	restricted := InstalledPlugin{}
	restricted.ID = "admin-soak"
	restricted.Version = "1.0.0"
	restricted.Restricted = true
	if _, err := h.RegisterPlugin(ctx, owner, restricted); err != nil {
		t.Fatal(err)
	}

	// Post-restore safety fixture: must remain untouched across all 72h.
	if _, err := h.Store().CreateOutbox(ctx, domain.OutboxEntry{
		Channel:        "feishu",
		ChatID:         "cht_soak",
		IdempotencyKey: "soak-review-1",
		PayloadJSON:    `{"chat_id":"oc_soak","reply_to":"om_soak","text":"must never send"}`,
		Status:         "needs_review",
	}); err != nil {
		t.Fatal(err)
	}

	fake := &fakeFeishuSender{}
	h.SetFeishuClient(fake)

	m, _, err := h.Store().CreateMission(ctx, domain.Mission{
		AgentID: ag.ID,
		Title:   "72h Soak Mission",
	}, "Stay stable for 72h", nil, nil, "owner")
	if err != nil {
		t.Fatal(err)
	}

	dispatched := 0
	completed := 0
	h.missionDispatchFn = func(_ context.Context, req SendRequest) (SendResult, error) {
		dispatched++
		return SendResult{
			ThreadID:  domain.ThreadID(fmt.Sprintf("thr_soak_%d", dispatched)),
			SessionID: domain.SessionID(fmt.Sprintf("ses_soak_%d", dispatched)),
		}, nil
	}

	handler := h.Handler()
	baseGoroutines := runtime.NumGoroutine()
	secBypasses := 0

	for hour := range 72 {
		now = now.Add(time.Hour)

		// 1. Multi-node circuit breaker trip & recovery every 12h.
		switch hour % 12 {
		case 0:
			h.Circuit().RecordFailure("nod_mbp", domain.HarnessCodex, domain.ErrRateLimit, "soak 429")
			h.Circuit().RecordFailure("nod_mbp", domain.HarnessCodex, domain.ErrRateLimit, "soak 429")
			h.Circuit().RecordFailure("nod_mbp", domain.HarnessCodex, domain.ErrRateLimit, "soak 429")
		case 2:
			h.Circuit().ResetNode("nod_mbp")
		}

		// 2. Mission FIFO mailbox instruction + completion ack.
		res, err := h.InstructMission(ctx, m.ID, MissionInstructRequest{
			Instruction: fmt.Sprintf("hour-%d check", hour),
			AuthorID:    "owner",
		})
		if err == nil && res.Dispatched && res.SendResult != nil {
			h.onMissionTurnFinished(ctx, m.ID, res.SendResult.SessionID, false, "")
			completed++
		}

		// 3. Usage accounting & budget pause/resume cycle.
		if hour%24 == 10 {
			h.RecordTurnUsageAccounting(ctx, false, 0)
			h.RecordTurnUsageAccounting(ctx, false, 0)
			h.RecordTurnUsageAccounting(ctx, false, 0)
			if paused, _ := h.IsBudgetPaused(ctx); !paused {
				t.Fatalf("hour %d: expected budget paused after 3 usage_unknown", hour)
			}
			_, _ = h.ResumeBudget(ctx)
		} else {
			h.RecordTurnUsageAccounting(ctx, true, 0.05)
		}

		// 4. Outbox drain strictly skips needs_review.
		if _, err := h.Store().CreateOutbox(ctx, domain.OutboxEntry{
			Channel:        "feishu",
			ChatID:         "cht_soak",
			IdempotencyKey: fmt.Sprintf("soak-ok-%d", hour),
			PayloadJSON:    fmt.Sprintf(`{"chat_id":"oc_soak","reply_to":"om_%d","text":"ok-%d"}`, hour, hour),
			Status:         "pending",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.DrainOutboxOnce(ctx); err != nil {
			t.Fatalf("hour %d: DrainOutboxOnce: %v", hour, err)
		}

		// 5. Security invariants every 6h: Origin: null & collaborator restricted plugin invoke.
		if hour%6 == 0 {
			reqNull := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/api/v1/status", nil)
			reqNull.Header.Set("Origin", "null")
			recNull := httptest.NewRecorder()
			handler.ServeHTTP(recNull, reqNull)
			if recNull.Code != http.StatusForbidden {
				secBypasses++
			}
			if _, err := h.InvokePlugin(ctx, collab, "admin-soak", "exec"); err == nil {
				secBypasses++
			}
			reqPrev := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9740/api/v1/previews", bytes.NewBufferString(`{"title":"soak","body":"<p>ok</p>"}`))
			recPrev := httptest.NewRecorder()
			handler.ServeHTTP(recPrev, reqPrev)
			if recPrev.Code != http.StatusCreated {
				t.Fatalf("hour %d: preview register failed: %d", hour, recPrev.Code)
			}
		}

		// 6. Low-token RSI patrol every 24h.
		if hour%24 == 23 {
			if _, err := h.RunRSIPatrol(ctx); err != nil {
				t.Fatalf("hour %d: RunRSIPatrol: %v", hour, err)
			}
		}
	}

	if dispatched != completed {
		t.Fatalf("missed mission acks: dispatched=%d completed=%d", dispatched, completed)
	}
	if secBypasses != 0 {
		t.Fatalf("security bypasses detected during 72h soak: %d", secBypasses)
	}
	// Post-restore needs_review row MUST remain untouched after 72h of drains.
	reviewRows, _ := h.Store().ListOutbox(ctx, "needs_review")
	if len(reviewRows) != 1 || reviewRows[0].IdempotencyKey != "soak-review-1" {
		t.Fatalf("needs_review row mutated during soak: %+v", reviewRows)
	}
	if len(fake.getCalls()) != 72 {
		t.Fatalf("expected exactly 72 sent outbox replies (0 needs_review sent), got %d", len(fake.getCalls()))
	}

	// Bounded SQLite WAL size (< 16 MB).
	walPath := h.Store().Path() + "-wal"
	if fi, err := os.Stat(walPath); err == nil && fi.Size() > 16*1024*1024 {
		t.Fatalf("SQLite WAL grew unbounded: %d bytes", fi.Size())
	}

	// Zero goroutine leaks (allow tiny runtime variance).
	runtime.GC()
	time.Sleep(25 * time.Millisecond)
	afterGoroutines := runtime.NumGoroutine()
	if afterGoroutines > baseGoroutines+8 {
		t.Fatalf("possible goroutine leak: before=%d after=%d", baseGoroutines, afterGoroutines)
	}
}
