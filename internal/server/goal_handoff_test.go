package server

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/nodepb"
	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/reactor"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/testdb"
	"golang.org/x/sync/errgroup"
)

func TestGoalHandoffColdContinuation(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"next-granted", "next-hold", "next-none", "next-open", "next-denied", "next-failed", "next-expired", "next-paused", "next-cancel", "next-unknown", "next-late", "office", "thread-only", "legacy", "late-pause", "budget", "lost", "unknown", "offline", "timeout", "paused", "dispatch", "approval", "failure", "ambiguous", "readonly", "no-plan", "expired", "stale", "denied", "multi", "fallback"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			pair := strings.HasPrefix(name, "next-")
			scope := domain.DefaultAuthScope()
			space := domain.SeedDefaultSpaceID
			metrics := obs.NewMetrics()
			path := testdb.Path(t)
			open := func() *sqlite.Store {
				st, err := sqlite.Open(ctx, path, metrics)
				if err != nil {
					t.Fatal(err)
				}
				return st
			}
			st := open()
			srv := Server{store: st, engine: engine.NewService(st, metrics)}
			closeDB := func() {
				srv.engine.Close()
				if err := st.Close(); err != nil {
					t.Fatal(err)
				}
			}
			defer closeDB()
			now := time.Now()
			th, err := srv.engine.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: space, Topic: "发布验证", Title: "阶段记录"})
			if err != nil {
				t.Fatal(err)
			}
			add := func(kind, body string) {
				if err := srv.engine.ShareTopicEntry(ctx, scope, domain.TopicEntry{Kind: kind, Body: body, Topic: th.Topic, ThreadID: th.ID}); err != nil {
					t.Fatal(err)
				}
			}
			add("conclusion", "单项查看")
			for _, title := range []string{"报销核对", "恢复检查", "冷启动演练"} {
				m, err := srv.engine.CreateMatter(ctx, scope, engine.CreateMatterInput{SpaceID: space, Title: title})
				if err != nil {
					t.Fatal(err)
				}
				add("matter", m.ID)
			}
			add("conclusion", "并列管理")
			add("question", "缺少离线样本")
			add("question", "待复查原始清单")
			for _, body := range []string{"预演完成", "样本收集", "复核中", "等待对齐"} {
				add("conclusion", body)
			}
			list := func(id string) []domain.GoalRevision {
				rows, err := srv.engine.Goals(ctx, scope, space, id, 0)
				if err != nil {
					t.Fatal(err)
				}
				return rows
			}
			submit := func(key string, c openapi.GoalChange) {
				data, err := json.Marshal(openapi.GoalBatch{Key: key, Changes: []openapi.GoalChange{c}})
				if err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequestWithContext(ctx, "POST", "/api/v1/spaces/"+space+"/goals", strings.NewReader(string(data)))
				req.SetPathValue("space", space)
				rec := httptest.NewRecorder()
				srv.handleGoals(rec, req, scope)
				if rec.Code != 204 {
					t.Fatalf("%s %d %s", key, rec.Code, rec.Body)
				}
			}
			submit("vision", openapi.GoalChange{Action: "vision", Name: "可靠交接"})
			vision := list("")[0].Id
			submit("goal", openapi.GoalChange{Action: "create", Vision: vision, Name: "发布准备", Standard: "三项原文均可回读", Due: "2035-01-01", Next: "仅复查归档清单"})
			goal := list("")[0]
			entries, err := st.Threads().ListTopicEntries(ctx, scope, space, th.Topic, "")
			if err != nil || len(entries) != 11 {
				t.Fatal(err, len(entries))
			}
			change := openapi.GoalChange{Action: "share", Id: goal.Id, Version: 1, Thread: th.ID, Entry: entries[0].ID}
			for _, e := range entries {
				r := openapi.GoalEntryReview{Entry: e.ID, Role: e.Kind}
				switch {
				case e.Kind == "matter":
					r.Role = "work"
				case e.Body == "并列管理":
					r.Reason = "并行工作容易遗漏"
				case e.Kind == "conclusion" && e.Body != "单项查看":
					r.Role = "log"
				}
				change.Reviews = append(change.Reviews, r)
			}
			submit("migrate", change)
			submit("migrate", change)
			history := list(goal.Id)
			if len(history) != 12 || len(list("")) != 5 || history[0].Decision != "并列管理" || history[0].Previous != "单项查看" || history[0].Note != "等待对齐" {
				t.Fatal("bad migration", len(history), len(list("")))
			}
			for _, row := range list("") {
				if row.Parent != "" && (row.Parent != goal.Id || row.Matter == "" || row.Entry == "" || row.Vision != vision || row.Status != "active") {
					t.Fatalf("missing lineage %+v", row)
				}
			}
			closeDB()
			st = open()
			srv = Server{store: st, engine: engine.NewService(st, metrics)}
			ask := func(prompt string) engine.FrontDeskResult {
				res, err := srv.engine.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{SpaceID: space, SourceChannel: "web", Origin: "web", Prompt: prompt, HarnessInstanceID: "codex"})
				if err != nil {
					t.Fatal(err)
				}
				return res
			}
			answer := ask("隔了几周，为什么改了方案？还有哪些没完成？")
			for _, part := range []string{"可靠交接", "单项查看", "并列管理", "并行工作容易遗漏", "缺少离线样本", "待复查原始清单", "报销核对", "恢复检查", "冷启动演练", "仅复查归档清单", th.ID} {
				if !strings.Contains(answer.ReplyText, part) {
					t.Fatalf("missing %s: %s", part, answer.ReplyText)
				}
			}
			var child domain.GoalRevision
			for _, row := range list("") {
				if row.Name == "报销核对" {
					child = row
				}
			}
			if child.Id == "" {
				t.Fatal("no work item")
			}
			target, err := st.Matters().GetMatter(ctx, scope, child.Matter)
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Matters().TransitionMatterState(ctx, scope, target.ID, target.State, domain.MatterStateActive, now); err != nil {
				t.Fatal(err)
			}
			step := domain.Step{ID: domain.NewID(), MatterID: target.ID, Name: "写入测试清单", Prompt: "生成一份临时清单", State: domain.StepStateReady, CapabilityProfile: "codex"}
			if name == "office" {
				step.Name = "核对报销表"
				step.Prompt = "仅核对两张表的金额差异，列出差异行，不修改源表"
			}
			if name != "no-plan" {
				specs := []engine.PlannedStepSpec{{Name: step.Name, Prompt: step.Prompt, ReadOnly: name == "office", HarnessInstanceID: "codex"}}
				if pair {
					specs = append(specs, engine.PlannedStepSpec{Name: "复核清单", Prompt: "只读比对归档结果", HarnessInstanceID: "codex", ReadOnly: true, DependsOn: []string{step.Name}})
				}
				if name == "multi" {
					specs = append(specs, engine.PlannedStepSpec{Name: "第二项", Prompt: "其他操作", HarnessInstanceID: "codex"})
				}
				plan, err := srv.engine.PlanSteps(ctx, scope, target.ID, specs)
				if err != nil || len(plan.Steps) != len(specs) || len(plan.DispatchedRuns) != 0 {
					t.Fatal("deferred plan", err, plan)
				}
				for _, planned := range plan.Steps {
					if planned.Name == step.Name {
						step = planned
					}
				}
			}
			if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{ID: "local", Name: "Local", State: domain.NodeStateOnline, CapacitySlots: 2, HarnessInstances: []string{"codex"}, LastHeartbeatAt: &now}); err != nil {
				t.Fatal(err)
			}

			if name == "legacy" {
				legacy := domain.Gate{ID: domain.NewID(), Kind: domain.GateKindHumanQuestion, SpaceID: space, MatterID: target.ID, ThreadID: target.ThreadID, StepID: step.ID, IdempotencyKey: "goal-step:legacy", Summary: "批准后须从总台接续", Options: []domain.GateOption{{ID: "execute_once", Label: "授权本步一次"}}}
				if err := st.Gates().CreateGate(ctx, scope, legacy); err != nil {
					t.Fatal(err)
				}
				if _, err := srv.engine.ResolveGate(ctx, scope, legacy.ID, "execute_once", ""); err != nil {
					t.Fatal(err)
				}
				tasks, err := st.Outbox().LeaseDueOutbox(ctx, time.Now().Add(time.Hour), time.Minute, 100)
				if err != nil {
					t.Fatal(err)
				}
				for _, task := range tasks {
					if task.Topic == engine.OutboxGoalResume || task.Topic == engine.OutboxTopicNodeStartRun {
						t.Fatal("legacy gate started")
					}
				}
				return
			}
			route := &goalClassifier{ambiguous: name == "ambiguous"}
			srv.engine.SetTriageTestHooks(&engine.OpenAICompatClient{Endpoint: "https://fixture.invalid", Model: "fixture", Client: &http.Client{Transport: route}}, nil)
			if name == "thread-only" {
				submit("linked", openapi.GoalChange{Action: "create", Thread: th.ID, Name: "季度清账", Next: "确认差额", Standard: "逐行核对", Due: "2035-01-01"})
				if got := ask("季度清账下一步呢？"); !strings.Contains(got.ReplyText, "确认差额") {
					t.Fatal(got.ReplyText)
				}
				got := ask("按刚才说的继续吧")
				if got.Run != nil || !strings.Contains(got.ReplyText, "关联一件事项") {
					t.Fatal(got.ReplyText)
				}
				gates, err := st.Gates().ListOpenGates(ctx, scope, space, 100)
				if err != nil || len(gates) != 0 {
					t.Fatal("thread became grant", err)
				}
				return
			}
			if got := ask("报销核对下一步呢？"); !strings.Contains(got.ReplyText, child.Id) {
				t.Fatal(got.ReplyText)
			}
			if name == "fallback" {
				srv.engine.SetTriageTestHooks(nil, nil)
				res := ask("继续推进")
				if res.Run != nil || !strings.Contains(res.ReplyText, "未执行") {
					t.Fatal("unsafe fallback", res.ReplyText)
				}
				return
			}
			if name == "readonly" {
				res, err := srv.engine.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{SpaceID: space, SourceChannel: "web", Origin: "web", Prompt: "继续推进", ReadOnly: true})
				if err != nil || res.Run != nil || !strings.Contains(res.ReplyText, "只读") {
					t.Fatal(err, res.ReplyText)
				}
				return
			}
			var live *Server
			var gateFrames <-chan string
			if name == "office" || name == "denied" {
				live = New(Config{}, nil, st, srv.engine, nil, metrics, nil)
				if name == "office" {
					live.presence.RecordHeartbeat(scope.UserID, target.ID, time.Now())
				}
				var unsubscribe func()
				gateFrames, _, unsubscribe = live.broker.Subscribe(scope.TenantID, "test", "")
				defer unsubscribe()
			}
			stop := ask("那就按刚才定的办吧")
			if live != nil {
				if len(gateFrames) != 1 {
					t.Fatal("missing gate frame", len(gateFrames))
				}
				frame := <-gateFrames
				if !strings.Contains(frame, "gate.opened") || !strings.Contains(frame, fmt.Sprintf("\"escalate_external\":%t", name == "denied")) {
					t.Fatal(frame)
				}
			}
			if stop.Run != nil || route.calls != 1 {
				t.Fatalf("unexpected execution %+v", stop)
			}
			if name == "no-plan" || name == "ambiguous" || name == "multi" {
				if !strings.Contains(stop.ReplyText, "确认") {
					t.Fatal(stop.ReplyText)
				}
				return
			}
			gates, err := st.Gates().ListGatesByMatter(ctx, scope, target.ID)
			if err != nil || len(gates) != 1 || gates[0].State != domain.GateStateOpen || gates[0].StepID != step.ID {
				t.Fatal(err, gates, stop.ReplyText)
			}
			if name == "approval" {
				res := ask("继续推进")
				if res.Run != nil || !strings.Contains(res.ReplyText, "等待审批") {
					t.Fatal(res.ReplyText)
				}
				runs, err := st.Runs().ListRunsByMatter(ctx, scope, target.ID)
				if err != nil || len(runs) != 0 {
					t.Fatal("dispatched before approval")
				}
				return
			}
			if !strings.Contains(gates[0].Summary, "批准后立即执行这一步") || !strings.Contains(stop.ReplyText, gates[0].ID) {
				t.Fatal("unclear grant")
			}
			before, err := st.Runs().ListRunsByMatter(ctx, scope, target.ID)
			if err != nil || len(before) != 0 {
				t.Fatal("premature execution", err)
			}
			if name != "timeout" {
				option := "execute_now_once"
				if name == "denied" {
					option = "decline"
				}
				if live != nil {
					req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/gates/"+gates[0].ID+"/resolve", strings.NewReader(fmt.Sprintf("{\"chosen_option\":%q}", option)))
					req.SetPathValue("id", gates[0].ID)
					rec := httptest.NewRecorder()
					live.handleResolveGate(rec, req, scope)
					if rec.Code != http.StatusOK {
						t.Fatal(rec.Code, rec.Body)
					}
					live.Close()
				} else if _, err := srv.engine.ResolveGate(ctx, scope, gates[0].ID, option, "仅测试一步"); err != nil {
					t.Fatal(err)
				}
				if _, err := srv.engine.ResolveGate(ctx, scope, gates[0].ID, option, ""); !errors.Is(err, domain.ErrAlreadyResolved) {
					t.Fatal("double approval", err)
				}
			}
			closeDB()
			st = open()
			srv = Server{store: st, engine: engine.NewService(st, metrics)}
			due := time.Now().Add(time.Minute)
			if name == "expired" || name == "timeout" {
				future := now.Add(25 * time.Hour)
				srv.engine.SetClock(func() time.Time { return future })
				if name == "timeout" {
					due = future
				}
			}
			if name == "budget" {
				if err := st.Matters().UpdateMatterBudget(ctx, scope, target.ID, 1, now); err != nil {
					t.Fatal(err)
				}
				if err := st.Matters().AddMatterSpent(ctx, scope, target.ID, 2, now); err != nil {
					t.Fatal(err)
				}
			}
			if name == "offline" {
				if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{ID: "local", Name: "Local", State: domain.NodeStateOffline}); err != nil {
					t.Fatal(err)
				}
			}
			if name == "stale" || name == "paused" {
				action := "decision"
				if name == "paused" {
					action = "pause"
				}
				if err := srv.engine.ChangeGoals(ctx, scope, space, "change-plan", []domain.GoalChange{{Action: action, Id: child.Id, Version: child.Version, Note: "新范围", Reason: "范围更新"}}); err != nil {
					t.Fatal(err)
				}
			}
			queued, err := st.Outbox().LeaseDueOutbox(ctx, due, time.Minute, 100)
			if err != nil {
				t.Fatal(err)
			}
			decisions := 0
			var queuedDecision domain.OutboxTask
			for _, task := range queued {
				if task.Topic == engine.OutboxTopicNodeStartRun {
					t.Fatal("started before worker")
				}
				if task.Topic != engine.OutboxGoalResume {
					continue
				}
				decisions++
				queuedDecision = task
				var group errgroup.Group
				for range 2 {
					group.Go(func() error { return srv.engine.HandleGoalResume(ctx, task) })
				}
				if err := group.Wait(); err != nil {
					t.Fatal(err)
				}
				if err := srv.engine.HandleGoalResume(ctx, task); err != nil {
					t.Fatal(err)
				}
			}
			if decisions != 1 {
				t.Fatal("missing decision", decisions)
			}
			started, err := st.Runs().ListRunsByMatter(ctx, scope, target.ID)
			if err != nil {
				t.Fatal(err)
			}
			if want := map[string]string{"budget": "预算", "expired": "过期", "timeout": "过期", "stale": "变化", "denied": "未获批准", "offline": "节点", "paused": "暂停"}[name]; want != "" {
				updated, err := st.Threads().GetTurn(ctx, scope, stop.Turn.ID)
				if err != nil || len(started) != 0 || !strings.Contains(updated.AssistantText, want) || !strings.Contains(updated.AssistantText, gates[0].ID) {
					t.Fatal(err, updated.AssistantText, len(started))
				}
				checkGoalNotice(t, &srv, scope, metrics, now.Add(26*time.Hour), false)
				return
			}
			if len(started) != 1 {
				t.Fatal("expected one run", len(started))
			}
			res := engine.FrontDeskResult{Run: &started[0], Turn: stop.Turn}
			if res.Run == nil || res.Run.StepID != step.ID || res.Run.MatterID != target.ID || res.Run.TurnID != "" || res.Run.ReadOnly != (name == "office") || res.Run.Prompt != step.Prompt {
				t.Fatalf("dispatch: %+v %s", res.Run, res.ReplyText)
			}
			closeDB()
			st = open()
			srv = Server{store: st, engine: engine.NewService(st, metrics)}
			srv.engine.SetTriageTestHooks(&engine.OpenAICompatClient{Endpoint: "https://fixture.invalid", Model: "fixture", Client: &http.Client{Transport: route}}, nil)
			if name != "office" && !pair {
				if dup := ask("就照原计划做下去"); dup.Run != nil || dup.Turn.ID != res.Turn.ID {
					t.Fatal("duplicate")
				}
			}
			tasks, err := st.Outbox().LeaseDueOutbox(ctx, time.Now().Add(time.Minute), time.Minute, 100)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			summary := ""
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := root.Close(); err != nil {
					t.Error(err)
				}
			}()
			for _, task := range tasks {
				if task.Topic != engine.OutboxTopicNodeStartRun {
					continue
				}
				count++
				var payload engine.DispatchStartRunPayload
				if err := json.Unmarshal(task.PayloadJSON, &payload); err != nil {
					t.Fatal(err)
				}
				if payload.RunID != res.Run.ID || payload.StepID != step.ID || payload.MatterID != target.ID || !strings.Contains(payload.Prompt, step.Prompt) || payload.ReadOnly != (name == "office") {
					t.Fatal("wrong dispatch")
				}
				if name == "lost" {
					disconnected := NodeHub{store: st, metrics: metrics}
					if err := disconnected.HandleStartRunOutbox(ctx, task); err != nil {
						t.Fatal(err)
					}
				}
				if name != "lost" {
					hub := NodeHub{store: st, metrics: metrics}
					if name == "late-pause" {
						current := list(child.Id)[0]
						if err := srv.engine.ChangeGoals(ctx, scope, space, "hold", []domain.GoalChange{{Action: "pause", Id: child.Id, Version: current.Version, Reason: "待确认"}}); err != nil {
							t.Fatal(err)
						}
						ok, err := hub.claimGoalStart(ctx, scope, payload, true, time.Now())
						r, lookup := st.Runs().GetRun(ctx, scope, payload.RunID)
						if ok || err != nil || lookup != nil || r.State != domain.RunStateCanceled {
							t.Fatal("pause before send", ok, err, lookup, r.State)
						}
						return
					}
					ok, err := hub.claimGoalStart(ctx, scope, payload, true, time.Now())
					if err != nil || !ok {
						t.Fatal("claim", err)
					}
					if name == "unknown" {
						if err := hub.HandleStartRunOutbox(ctx, task); err != nil {
							t.Fatal(err)
						}
						checkGoalNotice(t, &srv, scope, metrics, time.Now().Add(time.Minute), false)
						if err := srv.engine.HandleGoalResume(ctx, queuedDecision); err != nil {
							t.Fatal(err)
						}
						all, err := st.Runs().ListRunsByMatter(ctx, scope, target.ID)
						if err != nil || len(all) != 1 || all[0].State != domain.RunStateOutcomeUnknown {
							t.Fatal("unknown replay", err)
						}
						return
					}
				}
				if name == "office" {
					summary = compareOfficeRows(t)
				}
				if name == "dispatch" {
					// Fixed operation only. Never evaluate arbitrary prompt content.
					if err := root.WriteFile("manifest.txt", []byte("sample-ok"), 0600); err != nil {
						t.Fatal(err)
					}
					data, err := root.ReadFile("manifest.txt")
					if err != nil || string(data) != "sample-ok" {
						t.Fatal("file verification", err)
					}
					if err := st.Artifacts().CreateArtifact(ctx, scope, domain.Artifact{ID: domain.NewID(), SpaceID: space, MatterID: target.ID, RunID: payload.RunID, Name: "manifest.txt", SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), SizeBytes: int64(len(data)), BlobRelPath: "manifest.txt"}); err != nil {
						t.Fatal(err)
					}
				}
			}
			if count != 1 {
				t.Fatal("wrong dispatch count", count)
			}
			hub := NodeHub{store: st, metrics: metrics}
			if pair {
				completionPair(t, name, &srv, scope, child, target, *res.Run, &hub, submit, func() {
					closeDB()
					st = open()
					srv = Server{store: st, engine: engine.NewService(st, metrics)}
					hub.store = st
				})
				return
			}
			ev := &nodepb.RunJournalEvent{RunId: res.Run.ID, Summary: summary, Seq: 1, Terminal: true, Kind: "terminal", PayloadJson: []byte(`{"result":"目标已完成"}`)}
			if name == "failure" {
				ev.TerminalState = string(domain.RunStateFailedFatal)
				ev.ErrorCode = "fixture_failed"
			}
			if name != "lost" {
				for range 2 {
					if err := hub.ingestRunJournalEvent(ctx, scope, "local", ev, func(context.Context, *nodepb.Envelope) error { return nil }); err != nil {
						t.Fatal(err)
					}
				}
			}
			tasks, err = st.Outbox().LeaseDueOutbox(ctx, time.Now().Add(time.Minute), time.Minute, 100)
			if err != nil {
				t.Fatal(err)
			}
			for _, task := range tasks {
				if task.Topic == engine.OutboxTopicRunTerminal {
					for range 2 {
						if err := srv.engine.HandleRunTerminalOutbox(ctx, task); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			closeDB()
			st = open()
			srv = Server{store: st, engine: engine.NewService(st, metrics)}
			checkGoalNotice(t, &srv, scope, metrics, time.Now().Add(time.Minute), name == "office")
			latest := list(child.Id)[0]
			if latest.Action != "result" || latest.Status != "active" || latest.Evidence != "" || latest.Version != child.Version+2 || latest.Blocker == "" {
				t.Fatalf("bad result %+v", latest)
			}
			if name == "office" {
				matter, err := st.Matters().GetMatter(ctx, scope, target.ID)
				if err != nil || matter.State != domain.MatterStateVerifying || latest.Phase != child.Phase || route.calls != 1 {
					t.Fatal("stage boundary", err, matter.State, latest.Phase, route.calls)
				}
			}
			want := "SHA256"
			if name == "lost" {
				want = "node_unavailable"
			}
			if name == "office" {
				want = "B 申报 125，实付 100，差额 25"
			}
			if name == "failure" {
				want = "fixture_failed"
			}
			receipt, err := st.Threads().GetTurn(ctx, scope, res.Turn.ID)
			if err != nil || !strings.Contains(receipt.AssistantText, want) {
				t.Fatal(err, receipt.AssistantText)
			}
			got := ask("报销核对还缺什么证据？")
			for _, part := range []string{want, res.Run.ID, latest.Next, latest.Blocker} {
				if !strings.Contains(got.ReplyText, part) {
					t.Fatalf("missing %s: %s", part, got.ReplyText)
				}
			}
			runs, err := st.Runs().ListRunsByMatter(ctx, scope, target.ID)
			if err != nil || len(runs) != 1 {
				t.Fatal("duplicate", err)
			}
		})
	}
}

type goalClassifier struct {
	calls     int
	ambiguous bool
}

// RoundTrip replays a classification response without making a network request.
// The real front desk builds the options, serializes the question and parses scores.
func (c *goalClassifier) RoundTrip(req *http.Request) (*http.Response, error) {

	raw, err := io.ReadAll(req.Body)
	if closeErr := req.Body.Close(); closeErr != nil {
		return nil, closeErr
	}
	if err != nil {
		return nil, err
	}
	if !strings.Contains(string(raw), "__resume_goal_step__") {
		return nil, fmt.Errorf("missing continuation candidate")
	}
	c.calls++
	score := 0.98
	if c.ambiguous {
		score = 0.52
	}
	result := fmt.Sprintf(`{"target_stream":"__resume_goal_step__","target_confidence":%f,"candidate_probs":{"__resume_goal_step__":%f}}`, score, score)
	body, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": result}}}})
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
}

func compareOfficeRows(t *testing.T) string {
	t.Helper()
	read := func(text string) map[string]int {
		rows, err := csv.NewReader(strings.NewReader(text)).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		values := make(map[string]int, len(rows))
		for _, row := range rows {
			v, err := strconv.Atoi(row[1])
			if err != nil {
				t.Fatal(err)
			}
			values[row[0]] = v
		}
		return values
	}
	claimed, paid := read("A,60\nB,125"), read("B,100\nA,60")
	var diff []string
	for id, v := range claimed {
		if v != paid[id] {
			diff = append(diff, fmt.Sprintf("%s 申报 %d，实付 %d，差额 %d", id, v, paid[id], v-paid[id]))
		}
	}
	if len(diff) != 1 {
		t.Fatal(diff)
	}
	return diff[0]
}

func checkGoalNotice(t *testing.T, s *Server, scope domain.AuthScope, metrics *obs.Metrics, due time.Time, present bool) {
	t.Helper()
	tracker := reactor.NewPresenceTracker(time.Minute)
	if present {
		tracker.RecordHeartbeat(scope.UserID, "", time.Now())
	}
	s.goalPolicy = reactor.NewNotificationPolicy(tracker, reactor.NotificationPolicyConfig{})
	s.broker = newSSEBroker(metrics)
	frames, _, unsubscribe := s.broker.Subscribe(scope.TenantID, "fixture", "")
	defer unsubscribe()
	tasks, err := s.store.Outbox().LeaseDueOutbox(t.Context(), due, time.Minute, 100)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, task := range tasks {
		if task.Topic != engine.OutboxGoalChanged || !strings.HasPrefix(task.IdempotencyKey, "goal-notice:") {
			continue
		}
		count++
		for range 2 {
			if err := s.HandleGoalChanged(t.Context(), task); err != nil {
				t.Fatal(err)
			}
			s.goalPolicy = reactor.NewNotificationPolicy(tracker, reactor.NotificationPolicyConfig{})
		}
	}
	if count != 1 || len(frames) != 1 {
		t.Fatal("notice count", count, len(frames))
	}
	frame := <-frames
	if !strings.Contains(frame, fmt.Sprintf("\"escalate_external\":%t", !present)) || strings.Contains(frame, "报销") {
		t.Fatal(frame)
	}
}

func completionPair(t *testing.T, name string, srv *Server, scope domain.AuthScope, child domain.GoalRevision, m domain.Matter, first domain.Run, hub *NodeHub, submit func(string, openapi.GoalChange), reopen func()) {
	t.Helper()
	ctx := t.Context()
	latest := func() domain.GoalRevision {
		rows, err := srv.engine.Goals(ctx, scope, m.SpaceID, child.Id, 0)
		if err != nil || len(rows) == 0 {
			t.Fatal("goal", err)
		}
		return rows[0]
	}
	runs := func(n int) []domain.Run {
		all, err := srv.store.Runs().ListRunsByMatter(ctx, scope, m.ID)
		if err != nil || len(all) != n {
			t.Fatalf("runs=%d expected %d err=%v next=%s", len(all), n, err, latest().Next)
		}
		return all
	}
	lease := func() []domain.OutboxTask {
		tasks, err := srv.store.Outbox().LeaseDueOutbox(ctx, time.Now().Add(time.Second), time.Hour, 100)
		if err != nil {
			t.Fatal(err)
		}
		return tasks
	}
	emit := func(id string, seq int64, terminal bool) {
		frame := &nodepb.RunJournalEvent{RunId: id, Seq: seq, Kind: "progress", Terminal: terminal}
		if terminal {
			frame.Kind = "terminal"
			frame.Summary = "声称全部完成"
		}
		if terminal && name == "next-failed" {
			frame.TerminalState = string(domain.RunStateFailedFatal)
			frame.ErrorCode = "offline_failure"
		}
		if err := hub.ingestRunJournalEvent(ctx, scope, "local", frame, func(context.Context, *nodepb.Envelope) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	emit(first.ID, 1, false)
	g := latest()
	if g.FollowStep == "" || g.Action != "dispatch" {
		t.Fatal("missing bounded plan", g.Action)
	}
	request := func() {
		current := latest()
		for range 2 {
			submit("request", openapi.GoalChange{Action: "request_next", Id: g.Id, Version: current.Version})
		}
		gates, err := srv.store.Gates().ListOpenGates(ctx, scope, m.SpaceID, 10)
		if err != nil || len(gates) != 1 || gates[0].StepID != g.FollowStep || !strings.Contains(gates[0].Summary, first.ID) {
			t.Fatal("independent grant", err, len(gates))
		}
		if name == "next-open" {
			return
		}
		choice := "execute_after_success_once"
		if name == "next-denied" {
			choice = "decline"
		}
		if _, err := srv.engine.ResolveGate(ctx, scope, gates[0].ID, choice, "fixture"); err != nil {
			t.Fatal(err)
		}
	}
	if name != "next-none" && name != "next-late" {
		request()
	}
	for _, task := range lease() {
		if task.Topic == engine.OutboxGoalResume {
			if err := srv.engine.HandleGoalResume(ctx, task); err != nil {
				t.Fatal(err)
			}
		}
	}
	runs(1)
	if name == "next-unknown" {
		live, err := srv.store.Runs().GetRun(ctx, scope, first.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := hub.markUnknown(ctx, scope, live, domain.RunPatch{UpdatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		row, err := srv.store.Threads().GetTurn(ctx, scope, g.ReceiptID)
		if err != nil || !strings.Contains(row.AssistantText, "未知") {
			t.Fatal("unknown", err)
		}
		runs(1)
		return
	}
	emit(first.ID, 2, true)
	if name == "next-paused" {
		submit("pause", openapi.GoalChange{Id: g.Id, Version: g.Version, Action: "pause", Reason: "暂缓"})
	}
	if name == "next-cancel" {
		if _, err := srv.engine.MoveMatter(ctx, scope, m.ID, domain.MatterStateCanceled, "停止"); err != nil {
			t.Fatal(err)
		}
	}
	if name == "next-expired" {
		srv.engine.SetClock(func() time.Time { return time.Now().Add(25 * time.Hour) })
	}
	var terminal domain.OutboxTask
	for _, task := range lease() {
		if task.Topic == engine.OutboxTopicRunTerminal {
			terminal = task
		}
	}
	if terminal.ID == "" {
		t.Fatal("missing terminal")
	}
	var group errgroup.Group
	for range 2 {
		group.Go(func() error { return srv.engine.HandleRunTerminalOutbox(ctx, terminal) })
	}
	if err := group.Wait(); err != nil {
		t.Fatal(err)
	}
	reopen()
	if err := srv.engine.HandleRunTerminalOutbox(ctx, terminal); err != nil {
		t.Fatal(err)
	}
	receipt, err := srv.store.Threads().GetTurn(ctx, scope, g.ReceiptID)
	if err != nil || !strings.Contains(receipt.AssistantText, "完成复核") || !strings.Contains(receipt.AssistantText, first.ID) {
		t.Fatal("review receipt", err, receipt.AssistantText)
	}
	if name == "next-hold" {
		cur := latest()
		submit("pause-before-admission", openapi.GoalChange{Id: g.Id, Version: cur.Version, Action: "pause", Reason: "停止接续"})
	}
	if name == "next-late" {
		request()
	}
	raw, err := json.Marshal(engine.ThreadWakeupPayload{ThreadID: m.ThreadID, TenantID: scope.TenantID, UserID: scope.UserID, Prompt: "重叠提醒"})
	if err != nil {
		t.Fatal(err)
	}
	var race errgroup.Group
	var queued, notices int
	race.Go(func() error {
		return srv.engine.HandleThreadWakeupTimer(ctx, domain.Timer{ID: "replay-only", CreatedAt: first.CreatedAt, PayloadJSON: raw})
	})
	for _, task := range lease() {
		if strings.HasPrefix(task.IdempotencyKey, "goal-notice:") {
			notices++
		}
		if task.Topic == engine.OutboxGoalResume {
			queued++
			for range 2 {
				race.Go(func() error { return srv.engine.HandleGoalResume(ctx, task) })
			}
		}
	}
	if err := race.Wait(); err != nil {
		t.Fatal(err)
	}
	if name == "next-granted" && (queued != 1 || notices != 0) {
		t.Fatal("expected one completion, no intermediate ping", queued, notices)
	}
	if name == "next-none" && notices != 1 {
		t.Fatal("missing stop notice", notices)
	}
	if name != "next-granted" && name != "next-late" {
		runs(1)
		if name == "next-none" && !strings.Contains(receipt.AssistantText, "独立授权") {
			t.Fatal("silent stop")
		}
		return
	}
	runs(2)
	starts := 0
	for _, task := range lease() {
		if task.Topic != engine.OutboxTopicNodeStartRun {
			continue
		}
		starts++
		var payload engine.DispatchStartRunPayload
		if err := json.Unmarshal(task.PayloadJSON, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.StepID != g.FollowStep || !payload.ReadOnly || payload.GoalGateID == "" {
			t.Fatal("wrong successor")
		}
		ok, err := hub.claimGoalStart(ctx, scope, payload, true, time.Now())
		if err != nil || !ok {
			t.Fatal("send", err)
		}
		emit(payload.RunID, 1, false)
		main, err := srv.store.Threads().GetMainThread(ctx, scope, m.SpaceID)
		if err != nil {
			t.Fatal(err)
		}
		verifyPairHints(t, srv, scope, main.ID, first.ID, payload.RunID, "running", "active")
		emit(payload.RunID, 2, true)
	}
	if starts != 1 {
		t.Fatal("duplicate starts", starts)
	}
	for _, task := range lease() {
		if task.Topic == engine.OutboxTopicRunTerminal {
			if err := srv.engine.HandleRunTerminalOutbox(ctx, task); err != nil {
				t.Fatal(err)
			}
		}
	}
	end := latest()
	main, err := srv.store.Threads().GetMainThread(ctx, scope, m.SpaceID)
	if err != nil {
		t.Fatal(err)
	}
	verifyPairHints(t, srv, scope, main.ID, first.ID, end.RunID, "succeeded", "verifying")
	if end.Action != "result" || end.Status != "active" || end.FollowStep != "" || end.Blocker == "" || !strings.Contains(end.Next, "阶段边界") {
		t.Fatal("boundary", end.Next, end.Blocker)
	}
	runs(2)
	var finalNotices int
	for _, task := range lease() {
		if task.Topic == engine.OutboxGoalResume || task.Topic == engine.OutboxTopicNodeStartRun {
			t.Fatal("unbounded continuation")
		}
		if strings.HasPrefix(task.IdempotencyKey, "goal-notice:") {
			finalNotices++
		}
	}
	if finalNotices != 1 {
		t.Fatal("final notification count", finalNotices)
	}
}

func verifyPairHints(t *testing.T, s *Server, scope domain.AuthScope, main, first, next, state, phase string) {
	t.Helper()
	detail := readExecutionDetail(t, s, scope, main)
	var prior, successor bool
	for _, turn := range detail.Turns {
		h := turn.Execution
		if h == nil {
			continue
		}
		if h.RunId == first {
			prior = h.State == "succeeded" && !h.Successor
		}
		if h.RunId == next {
			successor = h.Successor && h.State == state && h.MatterState == phase
		}
	}
	if !prior || !successor {
		t.Fatalf("missing pair prior=%t successor=%t", prior, successor)
	}
}
