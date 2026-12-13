package engine_test

import (
	"encoding/json/v2"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

func TestFrontDeskMountedSessionCache(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, svc, _, scope := openTopologyTestEnv(t)
	t.Cleanup(svc.Close)
	space := "session-test"
	if _, err := svc.CreateSpace(ctx, scope, engine.CreateSpaceInput{ID: space, Name: "Session", NodePolicyMode: domain.NodePolicyExplicit, ExplicitNodeIDs: []string{"node-a"}}); err != nil {
		t.Fatal(err)
	}
	register := func(slug string) string {
		r, err := svc.CreateRepository(ctx, scope, engine.CreateRepositoryInput{SpaceID: space, Slug: slug, RemoteURL: "https://example.invalid/" + slug + ".git", InitialBindings: []engine.RepoBindingSpec{{NodeID: "node-a", MountMode: domain.RepoMountManaged}}})
		if err != nil {
			t.Fatal(err)
		}
		return r.Repository.Repository.ID
	}
	a, b := register("alpha"), register("beta")
	th, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{Title: "cache", SpaceID: space, RepoIDs: []string{a}, SourceChannel: "web"})
	if err != nil {
		t.Fatal(err)
	}
	foreign := scope
	foreign.UserID = "other-owner"
	if _, err := svc.SendThreadTurn(ctx, foreign, th.ID, engine.SendThreadTurnInput{Prompt: "test"}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatal("foreign owner", err)
	}
	if _, err := svc.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{Prompt: "test", ExplicitNodeID: "node-a", HarnessInstanceID: "mock", ParkedSessionID: "unbound"}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatal("unbound native session", err)
	}
	if domain.ActorWorkspaceKey("", "channel", "a") == domain.ActorWorkspaceKey("", "channel", "b") {
		t.Fatal("actor collision")
	}
	const prompt = "核对差异"
	var oldBytes, newBytes int
	for i := range 4 {
		in := engine.SendFrontDeskInput{TargetThreadID: th.ID, SpaceID: space, Prompt: prompt, HarnessInstanceID: "mock", SourceChannel: "web", Origin: "web", ExplicitNodeID: "node-a"}
		if i == 3 {
			in.RepoIDs = []string{b}
		}
		recent, err := st.Threads().ListRecentCompletedTurns(ctx, scope, th.ID, 12)
		if err != nil {
			t.Fatal(err)
		}
		before := engine.BuildTurnColdStartPrompt(nil, recent, prompt, 16000)
		res, err := svc.SendFrontDeskMessage(ctx, scope, in)
		if err != nil || res.Run == nil {
			t.Fatal("dispatch", i, err, res.ReplyText)
		}
		r := *res.Run
		tasks, err := st.Outbox().LeaseDueOutbox(ctx, time.Now().Add(time.Minute), time.Hour, 100)
		if err != nil {
			t.Fatal(err)
		}
		var payload engine.DispatchStartRunPayload
		for _, task := range tasks {
			if task.Topic == engine.OutboxTopicNodeStartRun {
				if err := json.Unmarshal(task.PayloadJSON, &payload); err != nil {
					t.Fatal(err)
				}
			}
		}
		hot := i == 1 || i == 2
		if payload.RunID != r.ID || len(payload.RepoMounts) != 1 || hot != (payload.ParkedSessionID == "native-A") || hot && payload.Prompt != prompt || !hot && payload.Prompt != before {
			t.Fatalf("turn=%d sid=%q mounts=%d input=%d expected cold=%d", i, payload.ParkedSessionID, len(payload.RepoMounts), len(payload.Prompt), len(before))
		}
		if i == 3 && payload.RepoMounts[0].RepositoryID != b {
			t.Fatal("repo switch ignored")
		}
		if i == 1 {
			if err := st.Threads().UpsertThreadSession(ctx, scope, domain.ThreadSession{ThreadID: th.ID, NodeID: r.NodeID, HarnessInstanceID: r.HarnessInstanceID, WorkdirKey: domain.WorkspaceKey(r.Workdir, r.RepoDir), NativeSessionID: "pre-fix-parked", UpdatedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}

			// The pre-fix empty directory lookup cannot see a session parked by resolved RepoDir.
			if _, found, err := st.Threads().GetThreadSession(ctx, scope, th.ID, "", r.NodeID, r.HarnessInstanceID, domain.WorkspaceKey("", "")); err != nil || found {
				t.Fatal("unexpected unscoped session", err)
			}
		}
		oldBytes += len(before)
		newBytes += len(payload.Prompt)
		t.Logf("turn %d previous=%d sent=%d resume=%t", i+1, len(before), len(payload.Prompt), hot)
		now := time.Now().UTC()
		if err := st.Threads().CompleteTurn(ctx, scope, r.TurnID, domain.TurnStatusSucceeded, strings.Repeat("核对记录", 500), now); err != nil {
			t.Fatal(err)
		}
		for _, pair := range [][2]domain.RunState{{domain.RunStateQueued, domain.RunStateDispatching}, {domain.RunStateDispatching, domain.RunStateRunning}, {domain.RunStateRunning, domain.RunStateSucceeded}} {
			if err := st.Runs().TransitionRunState(ctx, scope, r.ID, pair[0], pair[1], domain.RunPatch{UpdatedAt: now, ParkedSessionID: "native-A"}); err != nil {
				t.Fatal(err)
			}
		}
		done, err := st.Runs().GetRun(ctx, scope, r.ID)
		if err != nil || done.ResumeRequested == nil || *done.ResumeRequested != hot {
			t.Fatal("persistence", err)
		}
		svc.OnRunTerminal(ctx, scope, done, nil)
	}
	// Switching back must not silently lose the intervening turn.
	back, err := svc.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{Prompt: prompt, HarnessInstanceID: "mock", ExplicitNodeID: "node-a"})
	if err != nil || back.Run == nil || back.Run.ParkedSessionID != "" {
		t.Fatal("stale return", err)
	}
	if newBytes >= oldBytes {
		t.Fatal("no savings")
	}
	t.Logf("total previous=%d sent=%d", oldBytes, newBytes)
}

func TestInitialIntentDedup(t *testing.T) {
	t.Parallel()
	prompt := strings.Repeat("核对报销差异。", 80)
	pack := domain.ContextPack{Intent: prompt, Background: "保留来源", AcceptanceCriteria: []string{"保留标准"}, NonGoals: []string{"禁止修改"}}
	before := strings.TrimSpace(strings.TrimSuffix(engine.BuildRunPrompt(pack, ""), "\n[Task]\n")) + "\n\n[User]\n" + prompt
	after := engine.BuildTurnColdStartPrompt(&pack, nil, prompt, 16000)
	if strings.Count(before, prompt) != 2 || strings.Count(after, prompt) != 1 || !strings.Contains(after, "保留标准") || !strings.Contains(after, "禁止修改") || !strings.Contains(after, "保留来源") || !strings.HasSuffix(after, prompt) {
		t.Fatal("contract drift")
	}
	if !strings.Contains(engine.BuildTurnColdStartPrompt(&pack, nil, "新要求", 16000), prompt) {
		t.Fatal("lost differing intent")
	}
	t.Logf("before=%d after=%d", len(before), len(after))
}
