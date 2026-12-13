package server

import (
	"context"
	"encoding/json/v2"
	"github.com/open-alex/alex/api/gen/openapi"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestCloseBeforeReceipt(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"rejected", "reconnect", "canceled", "succeeded", "failed_quota"} {
		t.Run(name, func(t *testing.T) {
			ctx, scope := t.Context(), domain.DefaultAuthScope()
			metrics := obs.NewMetrics()
			st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "test.db"), metrics)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := st.Close(); err != nil {
					t.Error(err)
				}
			}()
			svc := engine.NewService(st, metrics)
			defer svc.Close()
			hub := NewNodeHub("test", st, nil, svc, metrics, nil, nil)
			m, err := svc.CreateMatter(ctx, scope, engine.CreateMatterInput{Title: "close", SpaceID: domain.SeedDefaultSpaceID})
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			step := domain.Step{ID: domain.NewID(), MatterID: m.ID, Name: "read", State: domain.StepStateRunning, CreatedAt: now, UpdatedAt: now}
			if err := st.Runs().CreateStep(ctx, scope, step); err != nil {
				t.Fatal(err)
			}
			r := domain.Run{ID: domain.NewID(), MatterID: m.ID, StepID: step.ID, NodeID: "node", State: domain.RunStateDispatching, CreatedAt: now, UpdatedAt: now}
			if name == "rejected" {
				r.State = domain.RunStateQueued
			}
			if err := st.Runs().CreateRun(ctx, scope, r); err != nil {
				t.Fatal(err)
			}
			want := domain.RunState(name)
			if name == "rejected" {
				want = domain.RunStateCanceled
				sess := &nodeSession{sendCh: make(chan *nodepb.Envelope), pending: make(map[string]chan *nodepb.CommandAck)}
				hub.sessions[r.NodeID] = sess
				payload, err := json.Marshal(engine.DispatchStartRunPayload{TenantID: scope.TenantID, UserID: scope.UserID, RunID: r.ID, NodeID: r.NodeID, MatterID: m.ID, StepID: step.ID})
				if err != nil {
					t.Fatal(err)
				}
				dispatch, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				done := make(chan error, 1)
				go func() { done <- hub.HandleStartRunOutbox(dispatch, domain.OutboxTask{PayloadJSON: payload}) }()
				select {
				case frame := <-sess.sendCh:
					_, moveErr := svc.MoveMatter(ctx, scope, m.ID, domain.MatterStateCanceled, "stop")
					sess.deliverAck(&nodepb.CommandAck{CommandId: frame.RequestId, Accepted: false})
					if err := <-done; err != nil || moveErr != nil {
						t.Fatal(err, moveErr)
					}
				case err := <-done:
					t.Fatalf("dispatch ended before send %v", err)
				case <-dispatch.Done():
					t.Fatal(<-done)
				}
			} else {
				if _, err := svc.MoveMatter(ctx, scope, m.ID, domain.MatterStateCanceled, "stop"); err != nil {
					t.Fatal(err)
				}
				if name == "reconnect" {
					want = domain.RunStateCanceled
					if err := st.Runs().TransitionRunState(ctx, scope, r.ID, domain.RunStateCancelling, domain.RunStateOutcomeUnknown, domain.RunPatch{UpdatedAt: time.Now()}); err != nil {
						t.Fatal(err)
					}
					if err := hub.ingestRunJournalEvent(ctx, scope, r.NodeID, &nodepb.RunJournalEvent{RunId: r.ID, Seq: 1, Kind: "message"}, func(context.Context, *nodepb.Envelope) error { return nil }); err != nil {
						t.Fatal(err)
					}
					for range 2 {
						if err := hub.reconcileStaleOutcomeUnknownRuns(ctx, scope, r.NodeID, []*nodepb.RunSnapshot{{RunId: r.ID, State: "running"}}); err != nil {
							t.Fatal(err)
						}
					}
					cur, err := st.Runs().GetRun(ctx, scope, r.ID)
					if err != nil || cur.State != domain.RunStateCancelling {
						t.Fatalf("lost stop %s %v", cur.State, err)
					}
					jobs, err := st.Outbox().LeaseDueOutbox(ctx, time.Now().Add(time.Hour), time.Minute, 50)
					if err != nil {
						t.Fatal(err)
					}
					n := 0
					for _, job := range jobs {
						if job.Topic == engine.OutboxTopicNodeCancelRun {
							n++
						}
					}
					if n != 2 {
						t.Fatalf("want original and one confirmed re-delivery, got %d", n)
					}
				}
				for range 2 {
					ev := &nodepb.RunJournalEvent{RunId: r.ID, Seq: 2, Kind: "terminal", Terminal: true, TerminalState: string(want)}
					if err := hub.ingestRunJournalEvent(ctx, scope, r.NodeID, ev, func(context.Context, *nodepb.Envelope) error { return nil }); err != nil {
						t.Fatal(err)
					}
				}
			}
			got, err := st.Runs().GetRun(ctx, scope, r.ID)
			if err != nil || got.State != want {
				t.Fatalf("receipt %s %v", got.State, err)
			}
			if _, err := svc.MoveMatter(ctx, scope, m.ID, domain.MatterStateActive, "reopen"); err != nil {
				t.Fatal(err)
			}
			svc.OnRunTerminal(ctx, scope, got, nil)
			runs, err := st.Runs().ListRunsByMatter(ctx, scope, m.ID)
			if err != nil || len(runs) != 1 {
				t.Fatalf("unexpected re-dispatch %d %v", len(runs), err)
			}
			closed, err := st.Runs().GetStep(ctx, scope, step.ID)
			if err != nil || closed.State != domain.StepStateCanceled {
				t.Fatalf("step %s %v", closed.State, err)
			}
		})
	}
}

func TestWorkAcrossRecentWindow(t *testing.T) {
	t.Parallel()
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	metrics := obs.NewMetrics()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "work.db"), metrics)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	}()
	svc := engine.NewService(st, metrics)
	defer svc.Close()
	srv := Server{store: st, engine: svc}
	space := domain.SeedDefaultSpaceID
	makeMatter := func(title string, state domain.MatterState) domain.Matter {
		m, err := svc.CreateMatter(ctx, scope, engine.CreateMatterInput{Title: title, SpaceID: space})
		if err != nil {
			t.Fatal(err)
		}
		m, err = svc.MoveMatter(ctx, scope, m.ID, state, "fixture")
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	a := makeMatter("stopped", domain.MatterStateActive)
	b := makeMatter("review", domain.MatterStateVerifying)
	th, err := st.Threads().GetThread(ctx, scope, b.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	th.State = domain.ThreadStateArchived
	if err := st.Threads().UpdateThread(ctx, scope, th); err != nil {
		t.Fatal(err)
	}
	addRun := func(m domain.Matter, state domain.RunState) {
		now := time.Now()
		step := domain.Step{ID: domain.NewID(), MatterID: m.ID, Name: "test", State: domain.StepStateRunning, CreatedAt: now, UpdatedAt: now}
		if err := st.Runs().CreateStep(ctx, scope, step); err != nil {
			t.Fatal(err)
		}
		if err := st.Runs().CreateRun(ctx, scope, domain.Run{ID: domain.NewID(), MatterID: m.ID, StepID: step.ID, State: state, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	addRun(a, domain.RunStateCanceled)
	c := makeMatter("parallel", domain.MatterStateActive)
	addRun(c, domain.RunStateRunning)
	addRun(c, domain.RunStateQueued)
	addRun(c, domain.RunStateSucceeded)
	for range 100 {
		makeMatter("recent", domain.MatterStateCanceled)
	}
	read := func(before string, sc domain.AuthScope) []openapi.MatterDTO {
		rec := httptest.NewRecorder()
		srv.handleListMatters(rec, httptest.NewRequestWithContext(ctx, "GET", "/?before="+before, nil), sc)
		var rows []openapi.MatterDTO
		if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil || rec.Code != 200 {
			t.Fatal(err, rec.Code)
		}
		return rows
	}
	first := read("", scope)
	if len(first) != 100 {
		t.Fatal(len(first))
	}
	rest := read(first[99].Id, scope)
	if len(rest) != 3 || rest[0].Id != c.ID || rest[0].ActiveRunStates == nil || len(*rest[0].ActiveRunStates) != 2 || *rest[0].LatestRunState != "succeeded" {
		t.Fatal("missing work on second page")
	}
	other := scope
	other.UserID = "other"
	if len(read("", other)) > 0 {
		t.Fatal("scope leak")
	}
	rec := httptest.NewRecorder()
	srv.handleListFrontDeskStreams(rec, httptest.NewRequestWithContext(ctx, "GET", "/?space_id="+space, nil), scope)
	var fd frontDeskStreamsResponseDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &fd); err != nil || rec.Code != 200 {
		t.Fatal(err, rec.Code, rec.Body.String())
	}
	byID := map[string]frontDeskStreamItemDTO{}
	for _, item := range fd.Streams {
		byID[item.MatterID] = item
	}
	if byID[b.ID].Group != "needs_you" || byID[a.ID].Group != "active" || len(byID[c.ID].ActiveRunStates) != 2 {
		t.Fatalf("missing work %#v %#v %#v", byID[a.ID], byID[b.ID], byID[c.ID])
	}
}
