package engine_test

import (
	"encoding/json/v2"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestGoalWorkspaceRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	scope := domain.DefaultAuthScope()
	space := domain.SeedDefaultSpaceID
	path := filepath.Join(t.TempDir(), "goals.db")
	open := func() (*sqlite.Store, *engine.Service) {
		st, err := sqlite.Open(ctx, path, obs.NewMetrics())
		if err != nil {
			t.Fatal(err)
		}
		return st, engine.NewService(st, obs.NewMetrics())
	}
	st, svc := open()
	main, err := svc.EnsureMainThread(ctx, scope, space)
	if err != nil {
		t.Fatal(err)
	}
	create := domain.GoalChange{Thread: main.ID, Action: "create", Name: "无档案接续", Standard: "两轮回放", Next: "核对原文", Due: "2030-01-01"}
	write := func(key string, c ...domain.GoalChange) {
		t.Helper()
		if err := svc.ChangeGoals(ctx, scope, space, key, c); err != nil {
			t.Fatal(err)
		}
	}
	read := func(id string) []domain.GoalRevision {
		t.Helper()
		rows, err := svc.Goals(ctx, scope, space, id, 0)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if len(read("")) != 0 {
		t.Fatal("seeded user data")
	}
	if err := svc.ChangeGoals(ctx, scope, space, "interrupted", []domain.GoalChange{create, {Action: "create"}}); err == nil || len(read("")) != 0 {
		t.Fatal("partial batch")
	}
	write("create", create)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, svc = open()
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	write("create", create)
	rows := read("")
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	id := rows[0].Id
	if _, err := svc.CreateSpace(ctx, scope, engine.CreateSpaceInput{ID: "other", Name: "Other"}); err != nil {
		t.Fatal(err)
	}
	if other, err := svc.Goals(ctx, scope, "other", id, 0); err != nil || len(other) != 0 {
		t.Fatal("cross space", err)
	}
	stranger := scope
	stranger.UserID = "other"
	if _, err := svc.Goals(ctx, stranger, space, id, 0); !errors.Is(err, domain.ErrForbidden) {
		t.Fatal("owner check", err)
	}
	if err := svc.ChangeGoals(ctx, scope, "other", "wrong", []domain.GoalChange{{Action: "pause", Id: id, Version: 1, Reason: "x"}}); err == nil {
		t.Fatal("cross-space write")
	}
	write("decision", domain.GoalChange{Action: "decision", Version: 1, Id: id, Note: "先核实", Reason: "存在遗漏"})
	write("proof", domain.GoalChange{Action: "progress", Id: id, Version: 2, Note: "首轮", Evidence: "旧记录", Expires: "2001-01-01", Next: "复验"})
	finish := domain.GoalChange{Action: "finish", Id: id, Version: 3, Note: "验收"}
	if err := svc.ChangeGoals(ctx, scope, space, "finish", []domain.GoalChange{finish}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatal("expired", err)
	}
	edit := create
	edit.Action = "edit"
	edit.Id = id
	edit.Version = 3
	edit.Reason = "样本不足"
	edit.Standard = "三轮"
	write("edit", edit)
	history := read(id)
	if len(history) != 4 || history[0].Evidence != "" || history[1].Evidence != "旧记录" {
		t.Fatal(history)
	}
	finish.Version = 4
	if err := svc.ChangeGoals(ctx, scope, space, "finish", []domain.GoalChange{finish}); err == nil {
		t.Fatal("no evidence")
	}
	ask := func(prompt string) string {
		t.Helper()
		result, err := svc.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{SpaceID: space, Prompt: prompt, SourceChannel: "web", Origin: "web"})
		if err != nil {
			t.Fatal(err)
		}
		return result.ReplyText
	}
	if got := ask("上次为什么改、现在卡哪、下一步呢"); !strings.Contains(got, "存在遗漏") || !strings.Contains(got, id) {
		t.Fatal(got)
	}
	create.Name = "第二项"
	write("another", create)
	if got := ask("上次为什么改、现在卡哪、下一步呢"); !strings.Contains(got, "哪个目标") {
		t.Fatal(got)
	}
	if got := ask("无档案接续下一步"); !strings.Contains(got, "核对原文") {
		t.Fatal(got)
	}
	write("verified", domain.GoalChange{Action: "progress", Id: id, Version: 4, Note: "复验", Next: "复盘", Evidence: "三轮均通过"})
	finish.Version = 5
	write("finish", finish)
	if read(id)[0].Status != "done" {
		t.Fatal("not done")
	}
}

func TestGoalAgentContextAndBatch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, svc := openThreadTestEngine(t)
	scope := domain.DefaultAuthScope()
	space := domain.SeedDefaultSpaceID
	source, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: space, SourceChannel: domain.GoalImportChannel})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.SendThreadTurn(ctx, scope, source.ID, engine.SendThreadTurnInput{Prompt: "提取", RepoIDs: []string{"unauthorized"}}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatal(err)
	}
	extraction, err := svc.SendThreadTurn(ctx, scope, source.ID, engine.SendThreadTurnInput{Prompt: "仅读取", HarnessInstanceID: "agy"})
	if err != nil || extraction.Run == nil || !extraction.Run.ReadOnly {
		t.Fatal("expected read only extraction", err)
	}
	c := domain.GoalChange{Action: "create", Name: "检索对照", Due: "2030-04-01", Cycle: "2030 Q1", Next: "复查", Standard: "核验样本", Note: "第 2 行", Turn: extraction.Turn.ID, ImportRow: 1, Thread: source.ID, Blocker: "缺口仍在"}
	d := c
	d.Name = "覆盖目标"
	d.ImportRow = 2
	write := func(key string) error { return svc.ChangeGoals(ctx, scope, space, key, []domain.GoalChange{c, d}) }
	if err := write("pending"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatal("unverified turn", err)
	}
	if err := st.Threads().CompleteTurn(ctx, scope, c.Turn, domain.TurnStatusSucceeded, "候选已提取", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"accepted", "accepted", "same-source"} {
		if err := write(key); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := svc.Goals(ctx, scope, space, "", 0)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	main, err := svc.EnsureMainThread(ctx, scope, space)
	if err != nil {
		t.Fatal(err)
	}
	result, err := svc.SendThreadTurn(ctx, scope, main.ID, engine.SendThreadTurnInput{Prompt: "帮我继续检索对照", SourceChannel: "web", HarnessInstanceID: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := st.Outbox().LeaseDueOutbox(ctx, time.Now().Add(time.Minute), time.Minute, 20)
	if err != nil {
		t.Fatal(err)
	}
	var found, changed bool
	for _, task := range tasks {
		if task.Topic == engine.OutboxGoalChanged {
			changed = true
		}
		if task.Topic != engine.OutboxTopicNodeStartRun {
			continue
		}
		var payload engine.DispatchStartRunPayload
		if err := json.Unmarshal(task.PayloadJSON, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.RunID == result.Run.ID {
			found = strings.Contains(payload.Prompt, c.Blocker) && strings.Contains(payload.Prompt, c.Turn) && !strings.Contains(payload.Prompt, d.Name)
		}
	}
	if !found || !changed {
		t.Fatalf("context=%v change=%v", found, changed)
	}
}

func TestGoalParentStageBoundaries(t *testing.T) {
	t.Parallel()
	_, svc := openThreadTestEngine(t)
	ctx := t.Context()
	scope := domain.DefaultAuthScope()
	space := domain.SeedDefaultSpaceID
	change := func(c domain.GoalChange, want error) {
		t.Helper()
		if err := svc.ChangeGoals(ctx, scope, space, domain.NewID(), []domain.GoalChange{c}); !errors.Is(err, want) {
			t.Fatalf("%s error %v want %v", c.Action, err, want)
		}
	}
	get := func(name string) domain.GoalRevision {
		t.Helper()
		rows, err := svc.Goals(ctx, scope, space, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range rows {
			if g.Name == name {
				return g
			}
		}
		t.Fatal("missing", name)
		return domain.GoalRevision{}
	}
	change(domain.GoalChange{Action: "vision", Name: "愿景"}, nil)
	create := domain.GoalChange{Action: "create", Name: "父目标", Vision: get("愿景").Id, Due: "2030-01-01", Next: "记录", Standard: "核对子目标完成"}
	change(create, nil)
	id := get("父目标").Id
	create.Parent = id
	create.Name = "子目标"
	change(create, nil)
	child := get("子目标").Id
	reqChildren := []string{child}
	change(domain.GoalChange{Action: "edit", Id: id, Version: 1, Name: "父目标", Due: "2030-01-01", Next: "记录", Standard: "核对子目标完成", Reason: "声明子目标依赖", RequiredChildren: &reqChildren}, nil)
	progress := domain.GoalChange{Id: id, Action: "progress", Version: 2, Note: "已复核", Next: "验收", Evidence: "核对原文"}
	change(progress, nil)
	finish := domain.GoalChange{Id: id, Action: "finish", Version: 3, Note: "核验通过"}
	change(finish, domain.ErrConflict)
	progress.Id = child
	progress.Version = 1
	change(progress, nil)
	change(domain.GoalChange{Action: "pause", Id: child, Version: 2, Reason: "边界"}, nil)
	finish.Id = child
	finish.Version = 3
	change(finish, domain.ErrInvalidTransition)
	change(domain.GoalChange{Action: "resume", Id: child, Version: 3, Reason: "已对齐"}, nil)
	finish.Version = 4
	change(finish, nil)
	finish.Id = id
	finish.Version = 3
	change(finish, nil)
	change(domain.GoalChange{Action: "stage", Id: id, Version: 4, Next: "验证", Due: "2030-06-01", Standard: "新样本", Reason: "已对齐"}, nil)
	if g := get("父目标"); g.Phase != 2 || g.Status != "active" || g.Evidence != "" {
		t.Fatal(g)
	}
}

func TestReviewGoalImportConflict(t *testing.T) {
	t.Parallel()
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	st, svc := openThreadTestEngine(t)
	defer svc.Close()
	space := svc.ResolveDefaultSpaceID(ctx, scope)
	source, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: space, SourceChannel: domain.GoalImportChannel})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{ThreadID: source.ID, Status: domain.TurnStatusSucceeded, SourceChannel: "web", Origin: "web", UserText: "核对进度", AssistantText: "季度表第 3 行，覆盖率 92%", CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	write := func(key string, c domain.GoalChange, want error) {
		t.Helper()
		if err := svc.ChangeGoals(ctx, scope, space, key, []domain.GoalChange{c}); !errors.Is(err, want) {
			t.Fatalf("%s: got %v want %v", key, err, want)
		}
	}
	current := func() domain.GoalRevision {
		t.Helper()
		rows, err := svc.Goals(ctx, scope, space, "", 0)
		if err != nil || len(rows) != 1 {
			t.Fatalf("goals=%d err=%v", len(rows), err)
		}
		return rows[0]
	}
	metric := domain.GoalMetric{Name: "覆盖率", Unit: "%", Baseline: 70, Current: 90, Target: 96, Direction: "up"}
	create := domain.GoalChange{Action: "create", Name: "安装验收", Owner: "研发组", Kind: "KPI", Cycle: "Q4", Standard: "覆盖关键场景", Next: "抽样复核", Due: "2030-12-31", Metrics: []domain.GoalMetric{metric}}
	write("initial", create, nil)
	g := current()
	write("proof", domain.GoalChange{Id: g.Id, Version: 1, Action: "progress", Note: "首次复核", Evidence: "样本清单", Next: create.Next}, nil)
	metric.Current = 92
	c := domain.GoalChange{Action: "adopt", Name: g.Name, Id: g.Id, Version: 2, Kind: g.Kind, Cycle: g.Cycle, Thread: source.ID, Turn: turn.ID, ImportRow: 1, Note: "季度表第 3 行", Metrics: []domain.GoalMetric{metric}}
	invalid := c
	invalid.Turn = ""
	write("missing", invalid, domain.ErrInvalidInput)
	invalid = c
	invalid.Evidence = "自行验收"
	write("untrusted", invalid, domain.ErrInvalidInput)
	altered := metric
	altered.Target = 92
	invalid = c
	invalid.Metrics = []domain.GoalMetric{altered}
	write("redefine", invalid, domain.ErrInvalidInput)
	write("confirm", c, nil)
	write("confirm", c, nil)
	stale := c
	stale.Owner = "其他人"
	write("stale", stale, domain.ErrConflict)
	result := current()
	if result.Version != 3 || result.ImportTurn != turn.ID || result.ImportThread != source.ID || result.Thread != g.Thread || result.Evidence != "" || result.Metrics[0] != metric || result.Owner != create.Owner || result.Standard != create.Standard || result.Status != "active" {
		t.Fatal("wrong import or unexpected side effect")
	}
	history, err := svc.Goals(ctx, scope, space, g.Id, 0)
	if err != nil || len(history) != 3 || history[1].Metrics[0].Current != 90 || history[1].Evidence != "样本清单" {
		t.Fatal("prior evidence or metric lost", err)
	}
	rename := create
	rename.Id, rename.Action, rename.Name, rename.Reason, rename.Version = g.Id, "edit", "已改名", "范围澄清", 3
	write("rename", rename, nil)
	create.Thread, create.Turn, create.Note, create.ImportRow = source.ID, turn.ID, "季度表第 3 行", 1
	write("replay", create, domain.ErrConflict)
	if current().Name != rename.Name {
		t.Fatal("import replay clobbered the edited goal")
	}
}
