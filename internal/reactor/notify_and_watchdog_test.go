package reactor_test

import (
	"context"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/reactor"
)

func TestNotificationPolicyQuietHoursCoalescingAndRateLimit(t *testing.T) {
	t.Parallel()
	presence := reactor.NewPresenceTracker(2 * time.Minute)
	policy := reactor.NewNotificationPolicy(presence, reactor.NotificationPolicyConfig{
		QuietHours: reactor.QuietHoursConfig{
			Enabled:   true,
			StartHour: 23,
			EndHour:   8,
			Location:  time.UTC,
		},
		Window:        10 * time.Minute,
		MaxPerWindow:  2,
		DedupCooldown: 60 * time.Second,
	})

	// 1. Overnight quiet hours (02:00 UTC) suppresses normal milestone, allows urgent Gate.
	quietTime := time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC)
	d1 := policy.Evaluate(reactor.NotificationRequest{
		UserID:   "owner",
		MatterID: "m-1",
		DedupKey: "milestone:m-1:done",
		Priority: domain.GatePriorityNormal,
		Kind:     "matter.milestone",
	}, quietTime)
	if d1.Deliver || !d1.SuppressedByQuietHours {
		t.Fatalf("expected normal notification suppressed during quiet hours, got %+v", d1)
	}
	dUrgent := policy.Evaluate(reactor.NotificationRequest{
		UserID:   "owner",
		MatterID: "m-1",
		DedupKey: "gate:g-urgent",
		Priority: domain.GatePriorityUrgent,
		Kind:     "gate.opened",
	}, quietTime)
	if !dUrgent.Deliver {
		t.Fatalf("expected urgent gate to bypass quiet hours, got %+v", dUrgent)
	}

	// 2. Daytime (14:00 UTC): first delivery succeeds, duplicate within 60s coalesces, 3rd distinct hits rate limit.
	day := time.Date(2026, 12, 9, 14, 0, 0, 0, time.UTC)
	p2 := reactor.NewNotificationPolicy(presence, reactor.NotificationPolicyConfig{
		Window:        10 * time.Minute,
		MaxPerWindow:  2,
		DedupCooldown: 60 * time.Second,
	})
	ok1 := p2.Evaluate(reactor.NotificationRequest{UserID: "owner", DedupKey: "k1", Priority: domain.GatePriorityNormal}, day)
	if !ok1.Deliver {
		t.Fatalf("expected 1st daytime delivery allowed, got %+v", ok1)
	}
	coal := p2.Evaluate(reactor.NotificationRequest{UserID: "owner", DedupKey: "k1", Priority: domain.GatePriorityNormal}, day.Add(20*time.Second))
	if coal.Deliver || !coal.Coalesced {
		t.Fatalf("expected duplicate within cooldown coalesced, got %+v", coal)
	}
	ok2 := p2.Evaluate(reactor.NotificationRequest{UserID: "owner", DedupKey: "k2", Priority: domain.GatePriorityNormal}, day.Add(30*time.Second))
	if !ok2.Deliver {
		t.Fatalf("expected 2nd distinct delivery allowed, got %+v", ok2)
	}
	limited := p2.Evaluate(reactor.NotificationRequest{UserID: "owner", DedupKey: "k3", Priority: domain.GatePriorityNormal}, day.Add(40*time.Second))
	if limited.Deliver || !limited.RateLimited {
		t.Fatalf("expected 3rd delivery rate limited, got %+v", limited)
	}
}

type richWatchdogSpy struct {
	trips []string
}

func (r *richWatchdogSpy) OpenStallGate(_ context.Context, _ domain.AuthScope, _ domain.Run, _, _ time.Duration) (domain.Gate, error) {
	r.trips = append(r.trips, "stall")
	return domain.Gate{}, nil
}

func (r *richWatchdogSpy) OpenWatchdogGate(_ context.Context, _ domain.AuthScope, _ domain.Run, tripCode, _ string) (domain.Gate, error) {
	r.trips = append(r.trips, tripCode)
	return domain.Gate{}, nil
}

func TestSupervisorZeroTokenProgressWatchdog(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()

	// Case 1: 5 consecutive tool failures trip consecutive_tool_failures.
	stFail := &fakeSupervisorStore{
		activeRuns: []domain.Run{{
			ID:        "run-fail-streak",
			MatterID:  "m-1",
			State:     domain.RunStateRunning,
			UpdatedAt: now.Add(-1 * time.Minute),
		}},
		events: []domain.Event{
			{RunID: "run-fail-streak", Kind: "run.tool_call", Summary: "run_command [failed] exit status 1"},
			{RunID: "run-fail-streak", Kind: "run.tool_call", Summary: "run_command [failed] exit status 1"},
			{RunID: "run-fail-streak", Kind: "run.tool_call", Summary: "run_command [failed] exit status 2"},
			{RunID: "run-fail-streak", Kind: "run.tool_call", Summary: "edit_file [error] permission denied"},
			{RunID: "run-fail-streak", Kind: "run.tool_call", Summary: "run_command [failed] command failed"},
		},
	}
	spyFail := &richWatchdogSpy{}
	supFail := reactor.NewSupervisor(stFail, spyFail, nil, reactor.SupervisorConfig{
		StallTimeout:               15 * time.Minute,
		MaxConsecutiveToolFailures: 5,
		MaxRepeatedToolSignatures:  4,
	})
	if err := supFail.CheckOnce(ctx, scope); err != nil {
		t.Fatalf("CheckOnce fail streak: %v", err)
	}
	if len(spyFail.trips) != 1 || spyFail.trips[0] != "consecutive_tool_failures" {
		t.Fatalf("expected consecutive_tool_failures trip, got %v", spyFail.trips)
	}

	// Case 2: 4 repeated identical tool signatures trip repeated_tool_loop.
	stLoop := &fakeSupervisorStore{
		activeRuns: []domain.Run{{
			ID:        "run-loop",
			MatterID:  "m-2",
			State:     domain.RunStateRunning,
			UpdatedAt: now.Add(-1 * time.Minute),
		}},
		events: []domain.Event{
			{RunID: "run-loop", Kind: "run.tool_call", Summary: "read_file foo.go [done]"},
			{RunID: "run-loop", Kind: "run.tool_call", Summary: "read_file foo.go [done]"},
			{RunID: "run-loop", Kind: "run.tool_call", Summary: "read_file foo.go [done]"},
			{RunID: "run-loop", Kind: "run.tool_call", Summary: "read_file foo.go [done]"},
		},
	}
	spyLoop := &richWatchdogSpy{}
	supLoop := reactor.NewSupervisor(stLoop, spyLoop, nil, reactor.SupervisorConfig{
		StallTimeout:               15 * time.Minute,
		MaxConsecutiveToolFailures: 5,
		MaxRepeatedToolSignatures:  4,
	})
	if err := supLoop.CheckOnce(ctx, scope); err != nil {
		t.Fatalf("CheckOnce loop: %v", err)
	}
	if len(spyLoop.trips) != 1 || spyLoop.trips[0] != "repeated_tool_loop" {
		t.Fatalf("expected repeated_tool_loop trip, got %v", spyLoop.trips)
	}
}

func TestWatchdogToolLoopDistinguishesArguments(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()

	parallelLine := []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"ls"}},{"type":"tool_use","name":"Bash","input":{"command":"pwd"}}]}}`)
	cases := []struct {
		name     string
		events   []domain.Event
		wantTrip bool
	}{
		{
			name: "legacy bare bash with distinct payload commands does not trip",
			events: []domain.Event{
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Bash", PayloadJSON: []byte(`{"message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"ls"}}]}}`)},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Bash", PayloadJSON: []byte(`{"message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"pwd"}}]}}`)},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Bash", PayloadJSON: []byte(`{"message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"git status"}}]}}`)},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Bash", PayloadJSON: []byte(`{"message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"go version"}}]}}`)},
			},
			wantTrip: false,
		},
		{
			name: "legacy bare bash sharing parallel tool_use payload line does not trip",
			events: []domain.Event{
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Bash", PayloadJSON: parallelLine},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Bash", PayloadJSON: parallelLine},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Bash", PayloadJSON: parallelLine},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Bash", PayloadJSON: parallelLine},
			},
			wantTrip: false,
		},
		{
			name: "enriched distinct bash summaries do not trip",
			events: []domain.Event{
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Bash — ls"},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Bash — pwd"},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Bash — git status"},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Bash — go test ./..."},
			},
			wantTrip: false,
		},
		{
			name: "enriched identical bash summary repeated 4 times trips",
			events: []domain.Event{
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Bash — git status"},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Bash — git status"},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Bash — git status"},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Bash — git status"},
			},
			wantTrip: true,
		},
		{
			name: "right-truncated long path summaries with transcript_ref payload do not false-positive",
			events: []domain.Event{
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Read — /var/workspaces/tenant/owner/default/_spaces/default/repos/app/…", PayloadJSON: []byte(`{"seq":1,"transcript_ref":"blobs/transcripts/2026/12/r1.ndjson"}`)},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Read — /var/workspaces/tenant/owner/default/_spaces/default/repos/app/…", PayloadJSON: []byte(`{"seq":2,"transcript_ref":"blobs/transcripts/2026/12/r1.ndjson"}`)},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Read — /var/workspaces/tenant/owner/default/_spaces/default/repos/app/…", PayloadJSON: []byte(`{"seq":3,"transcript_ref":"blobs/transcripts/2026/12/r1.ndjson"}`)},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Read — /var/workspaces/tenant/owner/default/_spaces/default/repos/app/…", PayloadJSON: []byte(`{"seq":4,"transcript_ref":"blobs/transcripts/2026/12/r1.ndjson"}`)},
			},
			wantTrip: false,
		},
		{
			name: "bare argumentless agy/codex tool summaries do not false-positive",
			events: []domain.Event{
				{RunID: "r1", Kind: "run.tool_call", Summary: "run_command [done]"},
				{RunID: "r1", Kind: "run.tool_call", Summary: "run_command [done]"},
				{RunID: "r1", Kind: "run.tool_call", Summary: "run_command [done]"},
				{RunID: "r1", Kind: "run.tool_call", Summary: "run_command [done]"},
			},
			wantTrip: false,
		},
		{
			name: "left-truncated distinct read paths do not trip",
			events: []domain.Event{
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Read — …/repos/app/internal/a.go"},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Read — …/repos/app/internal/b.go"},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Read — …/repos/app/internal/c.go"},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Read — …/repos/app/internal/d.go"},
			},
			wantTrip: false,
		},
		{
			name: "left-truncated identical read path and line range repeated 4 times trips",
			events: []domain.Event{
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Read — …/repos/app/internal/a.go:L1+200"},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Read — …/repos/app/internal/a.go:L1+200"},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Read — …/repos/app/internal/a.go:L1+200"},
				{RunID: "r1", Kind: "run.tool_call", Summary: "tool_use: Read — …/repos/app/internal/a.go:L1+200"},
			},
			wantTrip: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := &fakeSupervisorStore{
				activeRuns: []domain.Run{{ID: "r1", MatterID: "m1", State: domain.RunStateRunning, UpdatedAt: now.Add(-time.Minute)}},
				events:     tc.events,
			}
			spy := &richWatchdogSpy{}
			sup := reactor.NewSupervisor(st, spy, nil, reactor.SupervisorConfig{
				StallTimeout:               15 * time.Minute,
				MaxConsecutiveToolFailures: 5,
				MaxRepeatedToolSignatures:  4,
			})
			if err := sup.CheckOnce(ctx, scope); err != nil {
				t.Fatalf("CheckOnce: %v", err)
			}
			gotTrip := len(spy.trips) > 0
			if gotTrip != tc.wantTrip {
				t.Fatalf("gotTrip=%v (trips=%v), want %v", gotTrip, spy.trips, tc.wantTrip)
			}
		})
	}
}

func TestWatchdogTailWindowColdFingerprintAndClaudeToolErrors(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()

	t.Run("detects_loop_beyond_40_prior_events", func(t *testing.T) {
		t.Parallel()
		events := make([]domain.Event, 0, 60)
		for i := range 50 {
			events = append(events, domain.Event{
				RunID:   "r-long",
				Kind:    "run.tool_call",
				Summary: "tool_use: Read — file_" + string(rune('a'+(i%26))) + "_" + string(rune('0'+(i/26))),
			})
		}
		for range 4 {
			events = append(events, domain.Event{
				RunID:       "r-long",
				Kind:        "run.tool_call",
				Summary:     "tool_use: Read — /very/long/path/truncated/…",
				PayloadJSON: []byte(`{"seq":99,"transcript_ref":"blobs/transcripts/2026/12/r-long.ndjson","tool_name":"Read","tool_fingerprint":"Read#deadbeef01234567"}`),
			})
		}
		st := &fakeSupervisorStore{
			activeRuns: []domain.Run{{ID: "r-long", MatterID: "m1", State: domain.RunStateRunning, UpdatedAt: now.Add(-time.Minute)}},
			events:     events,
		}
		spy := &richWatchdogSpy{}
		sup := reactor.NewSupervisor(st, spy, nil, reactor.SupervisorConfig{
			StallTimeout:               15 * time.Minute,
			MaxConsecutiveToolFailures: 5,
			MaxRepeatedToolSignatures:  4,
		})
		if err := sup.CheckOnce(ctx, scope); err != nil {
			t.Fatalf("CheckOnce: %v", err)
		}
		if len(spy.trips) != 1 || spy.trips[0] != "repeated_tool_loop" {
			t.Fatalf("expected repeated_tool_loop past event #40 with cold-spilled fingerprint, got %v", spy.trips)
		}
	})

	t.Run("claude_paired_tool_errors_trigger_and_success_resets", func(t *testing.T) {
		t.Parallel()
		// 1 successful tool_call followed by 3 sequential failed (tool_call + tool_error) pairs.
		events := []domain.Event{
			{RunID: "r-err", Kind: "run.tool_call", Summary: "tool_use: Read — a.go", PayloadJSON: []byte(`{"tool_use_id":"u0"}`)},
			{RunID: "r-err", Kind: "run.tool_call", Summary: "tool_use: Bash — cmd1", PayloadJSON: []byte(`{"tool_use_id":"u1"}`)},
			{RunID: "r-err", Kind: "run.tool_error", Summary: "tool_error: Bash [error] — EPERM", PayloadJSON: []byte(`{"tool_use_id":"u1","tool_failed":true}`)},
			{RunID: "r-err", Kind: "run.tool_call", Summary: "tool_use: Bash — cmd2", PayloadJSON: []byte(`{"tool_use_id":"u2"}`)},
			{RunID: "r-err", Kind: "run.tool_error", Summary: "tool_error: Bash [error] — EPERM", PayloadJSON: []byte(`{"tool_use_id":"u2","tool_failed":true}`)},
			{RunID: "r-err", Kind: "run.tool_call", Summary: "tool_use: Bash — cmd3", PayloadJSON: []byte(`{"tool_use_id":"u3"}`)},
			{RunID: "r-err", Kind: "run.tool_error", Summary: "tool_error: Bash [error] — EPERM", PayloadJSON: []byte(`{"tool_use_id":"u3","tool_failed":true}`)},
		}
		st := &fakeSupervisorStore{
			activeRuns: []domain.Run{{ID: "r-err", MatterID: "m1", State: domain.RunStateRunning, UpdatedAt: now.Add(-time.Minute)}},
			events:     events,
		}
		spy := &richWatchdogSpy{}
		sup := reactor.NewSupervisor(st, spy, nil, reactor.SupervisorConfig{
			StallTimeout:               15 * time.Minute,
			MaxConsecutiveToolFailures: 3,
			MaxRepeatedToolSignatures:  8,
		})
		if err := sup.CheckOnce(ctx, scope); err != nil {
			t.Fatalf("CheckOnce: %v", err)
		}
		if len(spy.trips) != 1 || spy.trips[0] != "consecutive_tool_failures" {
			t.Fatalf("expected consecutive_tool_failures on paired Claude tool errors, got %v", spy.trips)
		}

		// Trailing successful tool_call breaks the streak.
		stOK := &fakeSupervisorStore{
			activeRuns: []domain.Run{{ID: "r-err", MatterID: "m1", State: domain.RunStateRunning, UpdatedAt: now.Add(-time.Minute)}},
			events: append(append([]domain.Event(nil), events...), domain.Event{
				RunID: "r-err", Kind: "run.tool_call", Summary: "tool_use: Read — ok.go", PayloadJSON: []byte(`{"tool_use_id":"u4"}`),
			}),
		}
		spyOK := &richWatchdogSpy{}
		supOK := reactor.NewSupervisor(stOK, spyOK, nil, reactor.SupervisorConfig{
			StallTimeout:               15 * time.Minute,
			MaxConsecutiveToolFailures: 3,
			MaxRepeatedToolSignatures:  8,
		})
		if err := supOK.CheckOnce(ctx, scope); err != nil {
			t.Fatalf("CheckOnce ok: %v", err)
		}
		if len(spyOK.trips) != 0 {
			t.Fatalf("expected streak broken by succeeding tool_call, got %v", spyOK.trips)
		}
	})
}
