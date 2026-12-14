package engine_test

import (
	"encoding/json/v2"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

func TestGoalRoutingBoundaries(t *testing.T) {
	t.Parallel()
	const question = "隔了几周，为什么改了方案？还缺什么证据？"
	for _, tc := range []struct {
		name, prompt, route   string
		linked, expectContext bool
	}{
		{"linked paraphrase", question, "answer", true, false},
		{"named paraphrase", "回放核验，隔了几周，为什么改了方案？还缺什么证据？", "answer", false, false},
		{"goal detail draft", "draft", "answer", false, false},
		{"unrelated lone goal", "明天会下雨吗？", "normal", false, false},
		{"unrelated linked goal", "下一步地铁怎么转车？", "normal", true, false},
		{"unlinked followup", "上次为什么改、现在卡哪、下一步呢", "normal", false, false},
		{"unlinked paraphrase", question, "normal", false, false},
		{"action", "下一步帮我把这个目标的回归测试跑起来", "normal", true, true},
		{"mixed", "上次为什么改？下一步把回归测试跑起来", "normal", true, false},
		{"named action", "回放核验下一步帮我跑测试", "normal", true, true},
		{"quoted unrelated", "请翻译“上次为什么改、现在卡哪、下一步呢”", "normal", true, false},
		{"off", "上次为什么改、现在卡哪、下一步呢", "off", true, false},
		{"explicit target", "上次为什么改、现在卡哪、下一步呢", "target", true, false},
		{"user rule", "上次为什么改、现在卡哪、下一步呢", "rule", true, false},
		{"readonly redirected", "上次为什么改、现在卡哪、下一步呢", "redirect", true, false},
		{"incidental title", "请翻译“回放核验下一步帮我跑测试”", "normal", true, false},
		{"unrelated pronoun", "英语里这个目标怎么表达？", "normal", true, false},
		{"masked", "回放核验下一步", "mask", true, false},
		{"redirect while triage enabled", "上次为什么改、现在卡哪、下一步呢", "redirect-auto", true, false},
		{"external channel", "回放核验下一步", "channel", true, false},
		{"foreign origin", "回放核验下一步", "foreign", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st, svc := openThreadTestEngine(t)
			ctx := t.Context()
			scope := domain.DefaultAuthScope()
			space := domain.SeedDefaultSpaceID
			main, err := svc.EnsureMainThread(ctx, scope, space)
			if err != nil {
				t.Fatal(err)
			}
			goal := domain.GoalChange{Action: "create", Name: "回放核验", Standard: "核对每个样本", Next: "检查缺失引用", Due: "2030-01-01"}
			if tc.linked {
				goal.Thread = main.ID
			}
			if err := svc.ChangeGoals(ctx, scope, space, "seed", []domain.GoalChange{goal}); err != nil {
				t.Fatal(err)
			}
			if tc.prompt == "draft" {
				rows, err := svc.Goals(ctx, scope, space, "", 0)
				if err != nil {
					t.Fatal(err)
				}
				tc.prompt = goal.Name + "（" + rows[0].Id + "） 上次为什么改、现在卡哪、下一步呢？"
			}
			in := engine.SendFrontDeskInput{SpaceID: space, SourceChannel: "web", Origin: "web", Prompt: tc.prompt, HarnessInstanceID: "agy", ReadOnly: true}
			cfg := domain.TriageConfig{}
			targetID := main.ID
			switch tc.route {
			case "channel":
				in.SourceChannel = "external"
			case "foreign":
				in.Origin = "channel"
				in.SenderTrust = domain.SenderTrustOwner
				in.SourceActor = "external"
			case "off":
				cfg.Mode = domain.TriageModeOff
			case "target", "rule":
				topic, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: space, Title: "规则目标"})
				if err != nil {
					t.Fatal(err)
				}
				targetID = topic.ID
				if tc.route == "target" {
					in.TargetThreadID = topic.ID
				} else {
					cfg.Rules = []domain.TriageRule{{Enabled: true, MatchKind: domain.TriageRuleMatchPrefix, MatchValue: "上次", Action: domain.TriageRuleActionRouteThread, TargetThread: topic.ID}}
				}
			case "mask":
				enabled := true
				mask := "goal-boundary"
				if _, err := svc.CreateChannelMask(ctx, scope, engine.CreateChannelMaskInput{ID: mask, DisplayName: "隔离", DefaultSpaceID: space, ReadOnlyDefault: true, Enabled: &enabled}); err != nil {
					t.Fatal(err)
				}
				if _, err := svc.UpdateThread(ctx, scope, main.ID, engine.UpdateThreadInput{OriginMaskID: &mask}); err != nil {
					t.Fatal(err)
				}
			case "redirect", "redirect-auto":
				if _, err := svc.CreateSpace(ctx, scope, engine.CreateSpaceInput{ID: "other", Name: "Other"}); err != nil {
					t.Fatal(err)
				}
				other, err := svc.EnsureMainThread(ctx, scope, "other")
				if err != nil {
					t.Fatal(err)
				}
				targetID = other.ID
				in.ReadOnly = false
				cfg.Rules = []domain.TriageRule{{Enabled: true, MatchKind: domain.TriageRuleMatchPrefix, MatchValue: "上次", Action: domain.TriageRuleActionForceSpaceReadOnly, TargetSpace: "other"}}
				if tc.route == "redirect" {
					cfg.SpaceModes = map[string]domain.TriageMode{"other": domain.TriageModeOff}
				}
			}
			svc.SetTriageConfig(cfg)
			classifier := &stubClassifier{fn: func(string, []engine.TriageCandidate, int) engine.ClassifierOutput {
				return engine.ClassifierOutput{IsOneShotLookup: 1}
			}}
			svc.SetTriageTestHooks(classifier, &stubGenerator{})
			result, err := svc.SendFrontDeskMessage(ctx, scope, in)
			if err != nil {
				t.Fatal(err)
			}
			if tc.route == "answer" {
				if !strings.Contains(result.ReplyText, goal.Next) || !strings.Contains(result.ReplyText, goal.Standard) || result.Run != nil {
					t.Fatalf("no scoped answer: %+v", result)
				}
				return
			}
			if tc.route == "normal" && classifier.calls == 0 {
				t.Fatalf("normal routing skipped: %v", result.Lane)
			}
			if result.Lane == domain.TriageLaneDirectAnswer {
				t.Fatal("intercepted by goal answer")
			}
			tasks, err := st.Outbox().LeaseDueOutbox(ctx, time.Now().Add(time.Minute), time.Minute, 10)
			if err != nil {
				t.Fatal(err)
			}
			for _, task := range tasks {
				if task.Topic != engine.OutboxTopicNodeStartRun {
					continue
				}
				var p engine.DispatchStartRunPayload
				if err := json.Unmarshal(task.PayloadJSON, &p); err != nil {
					t.Fatal(err)
				}
				if p.ThreadID != targetID || !p.ReadOnly || !strings.Contains(p.Prompt, tc.prompt) || strings.Contains(p.Prompt, goal.Next) != tc.expectContext {
					t.Fatalf("wrong dispatch, target=%s readonly=%v prompt=%s", p.ThreadID, p.ReadOnly, p.Prompt)
				}
				return
			}
			t.Fatal("no run dispatched")
		})
	}
}
