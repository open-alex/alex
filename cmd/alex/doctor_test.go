package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
)

const (
	testCapacitySlots   = 4
	testLeaseTTL        = time.Minute
	testLeaseBatchLimit = 10
	testPrivateFilePerm = 0o600
	testDiskBytesOneGiB = int64(bytesPerGiB)
)

func TestDoctorCommand(t *testing.T) {
	t.Parallel()

	type expectedCounts struct {
		nodes              int
		matters            int
		openGates          int
		outcomeUnknownRuns int
		deadLetterOutbox   int64
		brainDocs          int
		scheduledTimers    int64
		overdueTimers      int64
	}

	cases := []struct {
		name   string
		hubID  string
		seed   bool
		asJSON bool
		want   expectedCounts
	}{
		{
			name:   "empty hub text output",
			hubID:  fsroot.DefaultHubID,
			seed:   false,
			asJSON: false,
			want:   expectedCounts{},
		},
		{
			name:   "empty hub json output",
			hubID:  fsroot.DefaultHubID,
			seed:   false,
			asJSON: true,
			want:   expectedCounts{},
		},
		{
			name:   "seeded hub text output",
			hubID:  "staging",
			seed:   true,
			asJSON: false,
			want: expectedCounts{
				nodes:              1,
				matters:            1,
				openGates:          1,
				outcomeUnknownRuns: 1,
				deadLetterOutbox:   1,
				brainDocs:          1,
				scheduledTimers:    2,
				overdueTimers:      1,
			},
		},
		{
			name:   "seeded hub json output",
			hubID:  "staging",
			seed:   true,
			asJSON: true,
			want: expectedCounts{
				nodes:              1,
				matters:            1,
				openGates:          1,
				outcomeUnknownRuns: 1,
				deadLetterOutbox:   1,
				brainDocs:          1,
				scheduledTimers:    2,
				overdueTimers:      1,
			},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			homeDir := t.TempDir()
			home, err := fsroot.ResolveHome(homeDir)
			if err != nil {
				t.Fatalf("resolve home: %v", err)
			}
			wantBasePath := filepath.Join(home.Path, "hubs", tt.hubID)
			if tt.seed {
				seedDoctorTestHub(t, home, tt.hubID)
			}

			args := []string{"--home", home.Path, "doctor", "--hub-id", tt.hubID}
			if tt.asJSON {
				args = append(args, "--json")
			}

			root := newRootCmd()
			var out bytes.Buffer
			root.SetOut(&out)
			root.SetErr(&out)
			root.SetArgs(args)
			if err := root.Execute(); err != nil {
				t.Fatalf("execute %v: %v", args, err)
			}

			raw := out.String()
			if tt.asJSON {
				if !strings.HasSuffix(raw, "\n") || strings.Count(raw, "\n") != 1 {
					t.Fatalf("expected single-line JSON terminated by newline, got %q", raw)
				}
				var got doctorReport
				if err := json.Unmarshal(out.Bytes(), &got); err != nil {
					t.Fatalf("unmarshal doctor JSON: %v (raw=%q)", err, raw)
				}
				if got.HubID != tt.hubID {
					t.Errorf("hub_id = %q, want %q", got.HubID, tt.hubID)
				}
				if got.BasePath != wantBasePath {
					t.Errorf("base_path = %q, want %q", got.BasePath, wantBasePath)
				}
				if got.SQLiteQuickCheck != sqliteStatusOK {
					t.Errorf("sqlite_quick_check = %q, want %q", got.SQLiteQuickCheck, sqliteStatusOK)
				}
				if got.DiskFree == "" || got.DiskFree == diskFreeUnknown {
					t.Errorf("disk_free = %q, want formatted GiB value", got.DiskFree)
				}
				if got.DiskFreeBytes == nil || *got.DiskFreeBytes <= 0 {
					t.Errorf("disk_free_bytes = %v, want positive byte count", got.DiskFreeBytes)
				}
				if got.Nodes != tt.want.nodes {
					t.Errorf("nodes = %d, want %d", got.Nodes, tt.want.nodes)
				}
				if got.Matters != tt.want.matters {
					t.Errorf("matters = %d, want %d", got.Matters, tt.want.matters)
				}
				if got.OpenGates != tt.want.openGates {
					t.Errorf("open_gates = %d, want %d", got.OpenGates, tt.want.openGates)
				}
				if got.OutcomeUnknownRuns != tt.want.outcomeUnknownRuns {
					t.Errorf("outcome_unknown_runs = %d, want %d", got.OutcomeUnknownRuns, tt.want.outcomeUnknownRuns)
				}
				if got.DeadLetterOutbox != tt.want.deadLetterOutbox {
					t.Errorf("dead_letter_outbox = %d, want %d", got.DeadLetterOutbox, tt.want.deadLetterOutbox)
				}
				if got.BrainDocs != tt.want.brainDocs {
					t.Errorf("brain_docs = %d, want %d", got.BrainDocs, tt.want.brainDocs)
				}
				if got.ScheduledTimers != tt.want.scheduledTimers {
					t.Errorf("scheduled_timers = %d, want %d", got.ScheduledTimers, tt.want.scheduledTimers)
				}
				if got.OverdueTimers != tt.want.overdueTimers {
					t.Errorf("overdue_timers = %d, want %d", got.OverdueTimers, tt.want.overdueTimers)
				}
				if got.LocalHarnesses == nil {
					t.Fatal("local_harnesses decoded as nil, want non-nil slice")
				}
				if !slices.IsSorted(got.LocalHarnesses) {
					t.Errorf("local_harnesses %v is not sorted", got.LocalHarnesses)
				}
				if !slices.Contains(got.LocalHarnesses, "mock") {
					t.Errorf("local_harnesses %v missing built-in mock driver", got.LocalHarnesses)
				}
				return
			}

			lines := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
			const expectedLineCount = 14
			if len(lines) != expectedLineCount {
				t.Fatalf("text line count = %d, want %d (raw=%q)", len(lines), expectedLineCount, raw)
			}
			wantPrefix := []string{
				"hub_id=" + tt.hubID,
				"base_path=" + wantBasePath,
				"sqlite_quick_check=ok",
			}
			for i, wantLine := range wantPrefix {
				if lines[i] != wantLine {
					t.Errorf("line[%d] = %q, want %q", i, lines[i], wantLine)
				}
			}
			if !strings.HasPrefix(lines[3], "disk_free=") || !strings.HasSuffix(lines[3], "GiB") {
				t.Errorf("line[3] = %q, want disk_free=<N>GiB", lines[3])
			}
			wantCountLines := []string{
				fmt.Sprintf("nodes=%d", tt.want.nodes),
				fmt.Sprintf("matters=%d", tt.want.matters),
				fmt.Sprintf("open_gates=%d", tt.want.openGates),
				fmt.Sprintf("outcome_unknown_runs=%d", tt.want.outcomeUnknownRuns),
				fmt.Sprintf("dead_letter_outbox=%d", tt.want.deadLetterOutbox),
				fmt.Sprintf("brain_docs=%d", tt.want.brainDocs),
			}
			for i, wantLine := range wantCountLines {
				if lines[4+i] != wantLine {
					t.Errorf("line[%d] = %q, want %q", 4+i, lines[4+i], wantLine)
				}
			}
			harnessesRaw, ok := strings.CutPrefix(lines[10], "local_harnesses=")
			if !ok {
				t.Fatalf("line[10] = %q, want local_harnesses= prefix", lines[10])
			}
			harnesses := strings.Split(harnessesRaw, ",")
			if !slices.IsSorted(harnesses) {
				t.Errorf("text local_harnesses %v is not sorted", harnesses)
			}
			if !slices.Contains(harnesses, "mock") {
				t.Errorf("text local_harnesses %v missing mock", harnesses)
			}
			if want := fmt.Sprintf("scheduled_timers=%d", tt.want.scheduledTimers); lines[11] != want {
				t.Errorf("line[11] = %q, want %q", lines[11], want)
			}
			if want := fmt.Sprintf("overdue_timers=%d", tt.want.overdueTimers); lines[12] != want {
				t.Errorf("line[12] = %q, want %q", lines[12], want)
			}
			if want := "dead_letter_timers=0"; lines[13] != want {
				t.Errorf("line[13] = %q, want %q", lines[13], want)
			}
		})
	}
}

func TestWriteDoctorReport(t *testing.T) {
	t.Parallel()
	oneGiB := testDiskBytesOneGiB

	cases := []struct {
		name             string
		report           doctorReport
		asJSON           bool
		wantText         string
		wantJSONContains []string
		wantHarnesses    []string
	}{
		{
			name: "text format preserves legacy line layout and sorts harnesses",
			report: doctorReport{
				HubID:              "default",
				BasePath:           "/var/lib/alex/hubs/default",
				SQLiteQuickCheck:   sqliteStatusOK,
				DiskFree:           "1.00GiB",
				DiskFreeBytes:      &oneGiB,
				Nodes:              2,
				Matters:            3,
				OpenGates:          1,
				OutcomeUnknownRuns: 0,
				DeadLetterOutbox:   4,
				BrainDocs:          5,
				LocalHarnesses:     []string{"mock", "agy", "codex"},
				ScheduledTimers:    2,
				OverdueTimers:      1,
			},
			asJSON: false,
			wantText: "hub_id=default\n" +
				"base_path=/var/lib/alex/hubs/default\n" +
				"sqlite_quick_check=ok\n" +
				"disk_free=1.00GiB\n" +
				"nodes=2\n" +
				"matters=3\n" +
				"open_gates=1\n" +
				"outcome_unknown_runs=0\n" +
				"dead_letter_outbox=4\n" +
				"brain_docs=5\n" +
				"local_harnesses=agy,codex,mock\n" +
				"scheduled_timers=2\n" +
				"overdue_timers=1\n" +
				"dead_letter_timers=0\n",
		},
		{
			name: "json format normalizes nil harnesses to empty array and keeps null disk bytes",
			report: doctorReport{
				HubID:            "offline",
				BasePath:         "/var/lib/alex/hubs/offline",
				SQLiteQuickCheck: sqliteStatusOK,
				DiskFree:         diskFreeUnknown,
				DiskFreeBytes:    nil,
				LocalHarnesses:   nil,
			},
			asJSON: true,
			wantJSONContains: []string{
				`"disk_free":"unknown"`,
				`"disk_free_bytes":null`,
				`"local_harnesses":[]`,
				`"scheduled_timers":0`,
				`"overdue_timers":0`,
			},
			wantHarnesses: []string{},
		},
		{
			name: "json format sorts local harnesses lexicographically",
			report: doctorReport{
				HubID:            "default",
				BasePath:         "/var/lib/alex/hubs/default",
				SQLiteQuickCheck: sqliteStatusOK,
				DiskFree:         "1.00GiB",
				DiskFreeBytes:    &oneGiB,
				LocalHarnesses:   []string{"mock", "claude-code", "agy"},
			},
			asJSON: true,
			wantJSONContains: []string{
				`"disk_free_bytes":1073741824`,
				`"local_harnesses":["agy","claude-code","mock"]`,
			},
			wantHarnesses: []string{"agy", "claude-code", "mock"},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			if err := writeDoctorReport(&buf, tt.report, tt.asJSON); err != nil {
				t.Fatalf("writeDoctorReport: %v", err)
			}
			raw := buf.String()
			if !tt.asJSON {
				if raw != tt.wantText {
					t.Errorf("text output =\n%s\nwant:\n%s", raw, tt.wantText)
				}
				return
			}
			if !strings.HasSuffix(raw, "\n") || strings.Count(raw, "\n") != 1 {
				t.Fatalf("expected single-line JSON output, got %q", raw)
			}
			for _, substr := range tt.wantJSONContains {
				if !strings.Contains(raw, substr) {
					t.Errorf("JSON output %s missing substring %s", raw, substr)
				}
			}
			var decoded doctorReport
			if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
				t.Fatalf("unmarshal JSON: %v", err)
			}
			if decoded.LocalHarnesses == nil || !slices.Equal(decoded.LocalHarnesses, tt.wantHarnesses) {
				t.Errorf("decoded LocalHarnesses = %#v, want %#v", decoded.LocalHarnesses, tt.wantHarnesses)
			}
		})
	}
}

func seedDoctorTestHub(t *testing.T, home fsroot.Home, hubID string) {
	t.Helper()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()

	hubRoot, err := home.OpenHub(hubID, false)
	if err != nil {
		t.Fatalf("open hub: %v", err)
	}
	defer func() {
		if closeErr := hubRoot.Close(); closeErr != nil {
			t.Errorf("close hub root: %v", closeErr)
		}
	}()

	st, err := sqlite.Open(ctx, hubRoot.DBPath(), obs.NewMetrics())
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() {
		if closeErr := st.Close(); closeErr != nil {
			t.Errorf("close sqlite: %v", closeErr)
		}
	}()

	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:            "node-doctor-1",
		Name:          "Doctor Test Node",
		State:         domain.NodeStateOffline,
		CapacitySlots: testCapacitySlots,
	}); err != nil {
		t.Fatalf("upsert node: %v", err)
	}

	matterID := domain.NewID()
	if err := st.Matters().CreateMatter(ctx, scope, domain.Matter{
		ID:      matterID,
		SpaceID: domain.DefaultSpaceID,
		Kind:    domain.MatterKindCoding,
		Mode:    domain.MatterModeAuto,
		State:   domain.MatterStateIntake,
		Title:   "doctor structured json",
	}); err != nil {
		t.Fatalf("create matter: %v", err)
	}

	stepID := domain.NewID()
	if err := st.Runs().CreateStep(ctx, scope, domain.Step{
		ID:       stepID,
		MatterID: matterID,
		Name:     "implement",
		State:    domain.StepStateReady,
	}); err != nil {
		t.Fatalf("create step: %v", err)
	}

	runID := domain.NewID()
	if err := st.Runs().CreateRun(ctx, scope, domain.Run{
		ID:       runID,
		MatterID: matterID,
		StepID:   stepID,
		NodeID:   "node-doctor-1",
		State:    domain.RunStateQueued,
	}); err != nil {
		t.Fatalf("create run: %v", err)
	}
	if err := st.Runs().TransitionRunState(ctx, scope, runID, domain.RunStateQueued, domain.RunStateDispatching, domain.RunPatch{UpdatedAt: now}); err != nil {
		t.Fatalf("transition run queued->dispatching: %v", err)
	}
	if err := st.Runs().TransitionRunState(ctx, scope, runID, domain.RunStateDispatching, domain.RunStateOutcomeUnknown, domain.RunPatch{UpdatedAt: now}); err != nil {
		t.Fatalf("transition run dispatching->outcome_unknown: %v", err)
	}

	if err := st.Gates().CreateGate(ctx, scope, domain.Gate{
		ID:             domain.NewID(),
		SpaceID:        domain.DefaultSpaceID,
		MatterID:       matterID,
		StepID:         stepID,
		RunID:          runID,
		Kind:           domain.GateKindDesignConfirm,
		Priority:       domain.GatePriorityNormal,
		State:          domain.GateStateOpen,
		Title:          "Confirm doctor JSON contract",
		Summary:        "Approve doctorReport fields",
		IdempotencyKey: "doctor-test-gate-1",
	}); err != nil {
		t.Fatalf("create gate: %v", err)
	}

	outboxID := domain.NewID()
	if err := st.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
		ID:             outboxID,
		Topic:          "node.dispatch",
		IdempotencyKey: "doctor-test-outbox-1",
		RunAt:          now,
		MaxAttempts:    1,
	}); err != nil {
		t.Fatalf("enqueue outbox: %v", err)
	}
	leased, err := st.Outbox().LeaseDueOutbox(ctx, now.Add(time.Second), testLeaseTTL, testLeaseBatchLimit)
	if err != nil || len(leased) != 1 {
		t.Fatalf("lease outbox: len=%d err=%v", len(leased), err)
	}
	finalState, err := st.Outbox().RetryOrDeadLetterOutbox(ctx, leased[0].ID, now.Add(2*time.Second), "permanent error", now)
	if err != nil || finalState != domain.OutboxStateDeadLetter {
		t.Fatalf("dead-letter outbox: state=%q err=%v", finalState, err)
	}
	seedDoctorTestTimers(t, st.Outbox(), now)

	docRelPath := filepath.Join("brain", "tenants", scope.TenantID, "spaces", domain.DefaultSpaceID, "knowledge", "doctor.md")
	if err := hubRoot.WriteAtomic(docRelPath, []byte("# Doctor Diagnostics\n"), testPrivateFilePerm); err != nil {
		t.Fatalf("write brain doc: %v", err)
	}
}

func seedDoctorTestTimers(t *testing.T, repo domain.OutboxTimerRepo, now time.Time) {
	t.Helper()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	schedule := func(key string, fireAt time.Time) {
		t.Helper()
		if err := repo.ScheduleTimer(ctx, scope, domain.Timer{Kind: "thread.wakeup", Key: key, FireAt: fireAt}); err != nil {
			t.Fatalf("schedule timer %s: %v", key, err)
		}
	}
	schedule("leased", now.Add(-time.Hour))
	leased, err := repo.LeaseDueTimers(ctx, now, testLeaseTTL, testLeaseBatchLimit)
	if err != nil || len(leased) != 1 {
		t.Fatalf("lease timer: len=%d err=%v", len(leased), err)
	}
	schedule("overdue", now.Add(-time.Hour))
	schedule("future", now.Add(time.Hour))
}
