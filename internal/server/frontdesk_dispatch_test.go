package server_test

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/vault"
)

type splitRequest struct{}

func (splitRequest) Classify(context.Context, string, []engine.TriageCandidate, int) (engine.ClassifierOutput, error) {
	return engine.ClassifierOutput{TargetChoice: "__new_stream__", IsMultiIntent: .9, NeedsHeavyTools: .9}, nil
}

func TestFrontDeskBlockedDispatch(t *testing.T) {
	t.Parallel()
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := startTestHub(t, home, "127.0.0.1:0")
	defer h.stop()
	h.eng.SetTriageTestHooks(splitRequest{}, nil)
	h.eng.SetBudgetLimits(engine.BudgetLimits{MaxDailyCostUSD: 100})
	token, err := vault.NewAuthService(h.store.Auth()).IssueAccessToken(ctx, scope, "test", []string{"*"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + h.addr + "/api/v1"
	main, err := h.eng.EnsureMainThread(ctx, scope, domain.SeedDefaultSpaceID)
	if err != nil {
		t.Fatal(err)
	}
	spent, err := h.store.Threads().CreateTurn(ctx, scope, domain.Turn{ThreadID: main.ID, UserText: "前序任务", Status: domain.TurnStatusSucceeded})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.Runs().CreateRun(ctx, scope, domain.Run{ThreadID: main.ID, TurnID: spent.ID, State: domain.RunStateSucceeded, CostUSD: 148.1721}); err != nil {
		t.Fatal(err)
	}
	target, err := h.eng.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: main.SpaceID, SourceChannel: "frontdesk", Title: "历史审查"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.Threads().UpdateThreadStatusLine(ctx, scope, target.ID, "正在后台执行…", time.Now()); err != nil {
		t.Fatal(err)
	}
	meta, err := json.Marshal(domain.TurnTriageMeta{Lane: domain.TriageLaneSpawnStreams, SpawnedThreadIDs: []string{target.ID}})
	if err != nil {
		t.Fatal(err)
	}
	original := "请审查页面，除此之外检查服务设计"
	receipt, err := h.store.Threads().CreateTurn(ctx, scope, domain.Turn{ThreadID: main.ID, UserText: original, AssistantText: "已拆成 1 个并行话题交由后台推进", Status: domain.TurnStatusSucceeded, TriageMetaJSON: string(meta)})
	if err != nil {
		t.Fatal(err)
	}
	rejected := doJSON[map[string]string](t, http.MethodPost, url+"/frontdesk/send", token, map[string]string{"space_id": main.SpaceID, "prompt": original}, http.StatusConflict)
	if rejected["code"] != "budget_exceeded" || !strings.Contains(rejected["error"], "148.1721") || !strings.Contains(rejected["error"], "100.0000") {
		t.Fatalf("wrong admission failure: %v", rejected)
	}
	streams := doJSON[openapi.FrontDeskStreamsResponseDTO](t, http.MethodGet, url+"/frontdesk/streams?space_id="+main.SpaceID, token, nil, http.StatusOK)
	if len(streams.Streams) != 1 {
		t.Fatalf("got %d streams after rejection", len(streams.Streams))
	}
	item := streams.Streams[0]
	if item.DispatchMissing == nil || !*item.DispatchMissing || item.Group == "working" || !strings.Contains(item.StatusLine, "未启动") {
		t.Fatalf("misleading status: %+v", item)
	}
	turns, err := h.store.Threads().ListTurnsByThread(ctx, scope, main.ID, 10)
	if err != nil || len(turns) != 2 || turns[1].ID != receipt.ID || turns[1].UserText != original {
		t.Fatalf("unexpected history change: %v", err)
	}
}
