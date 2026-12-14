package node

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/driver"
)

type scriptedDriver struct {
	id       string
	mu       sync.Mutex
	canceled atomic.Int32
	onStart  func(ctx context.Context, spec driver.RunSpec, evCh chan driver.Event, cancelCh <-chan struct{})
	cancelCh map[string]chan struct{}
}

func (d *scriptedDriver) Probe(context.Context) (driver.ProbeResult, error) {
	return driver.ProbeResult{HarnessInstanceID: d.id, Available: true}, nil
}
func (d *scriptedDriver) Start(ctx context.Context, spec driver.RunSpec) (driver.Handle, error) {
	evCh := make(chan driver.Event, 8)
	cCh := make(chan struct{})
	d.mu.Lock()
	if d.cancelCh == nil {
		d.cancelCh = make(map[string]chan struct{})
	}
	d.cancelCh[spec.RunID] = cCh
	d.mu.Unlock()
	go func() {
		defer close(evCh)
		d.onStart(ctx, spec, evCh, cCh)
	}()
	return &scriptedHandle{id: spec.RunID, events: evCh}, nil
}
func (d *scriptedDriver) Send(context.Context, string, string) error { return nil }
func (d *scriptedDriver) ResolvePermission(context.Context, string, string, string, string) error {
	return nil
}
func (d *scriptedDriver) Cancel(_ context.Context, runID, _ string) error {
	d.canceled.Add(1)
	d.mu.Lock()
	ch := d.cancelCh[runID]
	delete(d.cancelCh, runID)
	d.mu.Unlock()
	if ch != nil {
		close(ch)
	}
	return nil
}

type scriptedHandle struct {
	id     string
	events chan driver.Event
}

func (h *scriptedHandle) RunID() string               { return h.id }
func (h *scriptedHandle) Events() <-chan driver.Event { return h.events }

func TestNodeWatchdogMaxToolStepsHardCap(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	j, err := OpenJournal(ctx, filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatalf("OpenJournal: %v", err)
	}
	t.Cleanup(func() { _ = j.Close() })

	drv := &scriptedDriver{
		id: "mock-loop",
		onStart: func(_ context.Context, _ driver.RunSpec, evCh chan driver.Event, cancelCh <-chan struct{}) {
			// Emit 1 start marker + 5 real tool calls; limit is 3 so step #4 must trip hard cap.
			evCh <- driver.Event{Kind: "tool_call", Summary: "run_command [active]", OccurredAt: time.Now().UTC()}
			for range 5 {
				select {
				case <-cancelCh:
					return
				case evCh <- driver.Event{Kind: "tool_call", Summary: "tool_use: Bash — echo hi", OccurredAt: time.Now().UTC()}:
				}
			}
			<-cancelCh
		},
	}

	ag := NewAgent(Config{
		NodeID:          "n-test",
		NodeName:        "n-test",
		CapacitySlots:   2,
		MaxRunToolSteps: 3,
		MaxRunDuration:  5 * time.Minute,
	}, j, map[string]driver.HarnessDriver{"mock-loop": drv})

	ag.dispatchStartRun(ctx, ctx, "", &nodepb.StartRunCommand{
		CommandId:         "cmd-1",
		RunId:             "run-steps-1",
		MatterId:          "m-1",
		HarnessInstanceId: "mock-loop",
		Prompt:            "loop",
	})
	ag.runWG.Wait()

	if drv.canceled.Load() != 1 {
		t.Fatalf("expected driver Cancel called once, got %d", drv.canceled.Load())
	}
	replayed, err := j.ReplayAfter(ctx, "run-steps-1", 0)
	if err != nil {
		t.Fatalf("ReplayAfter: %v", err)
	}
	if len(replayed) == 0 {
		t.Fatal("expected journal events recorded")
	}
	last := replayed[len(replayed)-1]
	if !last.Terminal || last.TerminalState != string(domain.RunStateFailedFatal) || last.ErrorCode != "watchdog_max_tool_steps" {
		t.Fatalf("expected terminal failed_fatal/watchdog_max_tool_steps, got %+v", last)
	}
}

func TestNodeWatchdogWallClockTimeoutWithSynctest(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		j, err := OpenJournal(ctx, filepath.Join(dir, "journal.db"))
		if err != nil {
			t.Fatalf("OpenJournal: %v", err)
		}
		defer func() { _ = j.Close() }()

		drv := &scriptedDriver{
			id: "mock-hang",
			onStart: func(_ context.Context, _ driver.RunSpec, _ chan driver.Event, cancelCh <-chan struct{}) {
				<-cancelCh
			},
		}
		ag := NewAgent(Config{
			NodeID:          "n-test",
			NodeName:        "n-test",
			CapacitySlots:   2,
			MaxRunToolSteps: 50,
			MaxRunDuration:  10 * time.Minute,
		}, j, map[string]driver.HarnessDriver{"mock-hang": drv})

		ag.dispatchStartRun(ctx, ctx, "", &nodepb.StartRunCommand{
			CommandId:         "cmd-2",
			RunId:             "run-timeout-1",
			MatterId:          "m-1",
			HarnessInstanceId: "mock-hang",
			Prompt:            "hang",
		})
		synctest.Wait()
		if drv.canceled.Load() != 0 {
			t.Fatal("expected run still active before wall-clock limit")
		}

		time.Sleep(10*time.Minute + time.Second)
		synctest.Wait()
		ag.runWG.Wait()

		if drv.canceled.Load() != 1 {
			t.Fatalf("expected driver Cancel called on wall-clock timeout, got %d", drv.canceled.Load())
		}
		replayed, err := j.ReplayAfter(ctx, "run-timeout-1", 0)
		if err != nil {
			t.Fatalf("ReplayAfter: %v", err)
		}
		if len(replayed) == 0 {
			t.Fatal("expected journal terminal event on timeout")
		}
		last := replayed[len(replayed)-1]
		if !last.Terminal || last.TerminalState != string(domain.RunStateFailedFatal) || last.ErrorCode != "watchdog_wall_clock_timeout" {
			t.Fatalf("expected terminal failed_fatal/watchdog_wall_clock_timeout, got %+v", last)
		}
	})
}

func TestNodeWatchdogWallClockPausesDuringPermissionApproval(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		j, err := OpenJournal(ctx, filepath.Join(dir, "journal.db"))
		if err != nil {
			t.Fatalf("OpenJournal: %v", err)
		}
		defer func() { _ = j.Close() }()

		drv := &scriptedDriver{
			id: "mock-perm",
			onStart: func(_ context.Context, _ driver.RunSpec, evCh chan driver.Event, cancelCh <-chan struct{}) {
				time.Sleep(2 * time.Minute)
				evCh <- driver.Event{
					Kind: "permission_request",
					PermissionRequest: &driver.PermissionPrompt{
						RequestID: "perm-1",
						ToolName:  "Bash",
						Summary:   "run migration",
					},
					OccurredAt: time.Now().UTC(),
				}
				<-cancelCh
			},
		}
		ag := NewAgent(Config{
			NodeID:          "n-test",
			NodeName:        "n-test",
			CapacitySlots:   2,
			MaxRunToolSteps: 50,
			MaxRunDuration:  10 * time.Minute,
		}, j, map[string]driver.HarnessDriver{"mock-perm": drv})

		ag.dispatchStartRun(ctx, ctx, "", &nodepb.StartRunCommand{
			CommandId:         "cmd-3",
			RunId:             "run-perm-pause",
			MatterId:          "m-1",
			HarnessInstanceId: "mock-perm",
			Prompt:            "wait approval",
		})
		synctest.Wait()

		// Advance 2m -> driver emits permission_request -> timer pauses with 8m remaining.
		time.Sleep(2*time.Minute + time.Second)
		synctest.Wait()

		// Wait 30 minutes (3x MaxRunDuration!) while awaiting human approval: must NOT time out!
		time.Sleep(30 * time.Minute)
		synctest.Wait()
		if drv.canceled.Load() != 0 {
			t.Fatalf("expected wall-clock timer paused while awaiting approval, got canceled=%d", drv.canceled.Load())
		}

		// Stale/unrelated GateId must NOT resume the paused timer.
		ag.handleResolvePermission(ctx, &nodepb.ResolvePermissionCommand{
			RunId:        "run-perm-pause",
			GateId:       "unrelated-gate",
			ChosenOption: "allow",
		})
		synctest.Wait()
		time.Sleep(15 * time.Minute)
		synctest.Wait()
		if drv.canceled.Load() != 0 {
			t.Fatalf("expected unrelated permission resolution to keep timer paused, got canceled=%d", drv.canceled.Load())
		}

		// Human approves matching perm-1 -> active wall-clock timer resumes with ~8m remaining.
		ag.handleResolvePermission(ctx, &nodepb.ResolvePermissionCommand{
			RunId:        "run-perm-pause",
			GateId:       "perm-1",
			ChosenOption: "allow",
		})
		synctest.Wait()

		// After 7m active time (total 9m < 10m), still active.
		time.Sleep(7 * time.Minute)
		synctest.Wait()
		if drv.canceled.Load() != 0 {
			t.Fatalf("expected run still active before remaining active budget expires, got canceled=%d", drv.canceled.Load())
		}

		// Exceed remaining ~1m active time -> trips watchdog_wall_clock_timeout!
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		ag.runWG.Wait()
		if drv.canceled.Load() != 1 {
			t.Fatalf("expected run canceled after active budget elapsed, got canceled=%d", drv.canceled.Load())
		}
	})
}
