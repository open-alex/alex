package engine_test

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

func TestViewedProgress(t *testing.T) {
	t.Parallel()
	st, svc := openThreadTestEngine(t)
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	space := domain.SeedDefaultSpaceID
	viewed, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: space, Title: "项目周报"})
	if err != nil {
		t.Fatal(err)
	}
	sent, err := svc.SendThreadTurn(ctx, scope, viewed.ID, engine.SendThreadTurnInput{SourceChannel: "web", Origin: "web", Prompt: "请做一版更好懂的界面，保留报销表", HarnessInstanceID: "codex"})
	if err != nil || sent.Run == nil || sent.Turn == nil {
		t.Fatal(err)
	}
	old, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: space, Title: "旧界面"})
	if err != nil {
		t.Fatal(err)
	}
	// Model previously selected the older, more similar title. The active
	// conversation has a generic title, but the request itself names the subject.
	cls := &stubClassifier{fn: func(string, []engine.TriageCandidate, int) engine.ClassifierOutput {
		return engine.ClassifierOutput{IsStatusInquiry: 1, TargetChoice: old.ID, CandidateProbs: map[string]float64{old.ID: 0.95}}
	}}
	svc.SetTriageTestHooks(cls, &stubGenerator{quickReply: "旧任务已取消"})
	in := engine.SendFrontDeskInput{SpaceID: space, Origin: "web", SourceChannel: "web", ViewedTurnID: sent.Turn.ID}
	for _, question := range []string{"刚才那个界面改得怎么样了？", "刚才的报销表有进展吗？", "现在做到哪了？"} {
		in.Prompt = question
		got, err := svc.SendFrontDeskMessage(ctx, scope, in)
		if err != nil || got.Lane != domain.TriageLaneReadStatus || got.RoutedStream == nil || got.RoutedStream.ThreadID != viewed.ID || got.Run != nil || got.Queued || strings.Contains(got.ReplyText, "旧任务") {
			t.Fatalf("%q: %+v %v", question, got, err)
		}
	}
	if cls.calls != 0 {
		t.Fatal("a grounded progress check should not require another model call")
	}
	queue, err := st.Threads().ListQueuedThreadInbox(ctx, scope, viewed.ID, 10)
	if err != nil || len(queue) != 0 {
		t.Fatal("status disturbed the worker", err)
	}
	runs, err := st.Runs().ListRunsByThread(ctx, scope, viewed.ID)
	if err != nil || len(runs) != 1 {
		t.Fatal("extra execution", err)
	}
	for _, question := range []string{"旧界面做完了吗？", "这个界面怎么样？", "刚才那个界面改得怎么样了？顺便帮我部署", "翻译“刚才那个界面改得怎么样了？”"} {
		in.Prompt = question
		got, err := svc.SendFrontDeskMessage(ctx, scope, in)
		if err != nil || got.RoutedStream == nil || got.RoutedStream.ThreadID != old.ID {
			t.Fatalf("unexpected override %q %+v %v", question, got, err)
		}
	}
}

func TestViewedTurnIsNotAuthorization(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"unknown", "other space", "external caller", "foreign actor", "foreign turn", "other subject", "no context", "explicit route", "disabled"} {
		t.Run(tc, func(t *testing.T) {
			t.Parallel()
			_, s := openThreadTestEngine(t)
			ctx, scope := t.Context(), domain.DefaultAuthScope()
			space := domain.SeedDefaultSpaceID
			original := space
			if tc == "other space" {
				original = "office"
				if _, err := s.CreateSpace(ctx, scope, engine.CreateSpaceInput{ID: original, Name: "办公室"}); err != nil {
					t.Fatal(err)
				}
			}
			th, err := s.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: original, Title: "设计"})
			if err != nil {
				t.Fatal(err)
			}
			src := engine.SendThreadTurnInput{SourceChannel: "web", Origin: "web", Prompt: "修改界面", HarnessInstanceID: "codex"}
			if tc == "foreign turn" {
				src.SourceActor = "visitor"
			}
			sent, err := s.SendThreadTurn(ctx, scope, th.ID, src)
			if err != nil || sent.Turn == nil {
				t.Fatal(err)
			}
			c := &stubClassifier{fn: func(string, []engine.TriageCandidate, int) engine.ClassifierOutput {
				return engine.ClassifierOutput{IsStatusInquiry: 1}
			}}
			s.SetTriageTestHooks(c, &stubGenerator{quickReply: "普通分诊"})
			in := engine.SendFrontDeskInput{SpaceID: space, Origin: "web", SourceChannel: "web", ViewedTurnID: sent.Turn.ID, Prompt: "刚才那个界面改得怎么样了？", HarnessInstanceID: "codex"}
			want := domain.TriageLaneDirectAnswer
			switch tc {
			case "external caller":
				in.SourceChannel = "other"
			case "foreign actor":
				in.SourceActor = "external"
			case "unknown":
				in.ViewedTurnID = domain.NewID()
			case "no context":
				in.ViewedTurnID = ""
			case "other subject":
				in.Prompt = "刚才的旅行计划怎么样了？"
			case "explicit route":
				in.TargetThreadID = th.ID
				want = domain.TriageLaneDirectRoute
			case "disabled":
				s.SetTriageConfig(domain.TriageConfig{Mode: domain.TriageModeOff})
				want = domain.TriageLaneOneShotLookup
			}
			got, err := s.SendFrontDeskMessage(ctx, scope, in)
			if err != nil || got.Lane != want {
				t.Fatalf("context changed dispatch: %s, %v", got.Lane, err)
			}
		})
	}
}
