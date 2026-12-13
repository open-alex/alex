package server_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/vault"
)

func TestDecisionScopeAndReceipt(t *testing.T) {
	t.Parallel()
	ctx, scope := t.Context(), domain.DefaultAuthScope()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := startTestHub(t, home, "127.0.0.1:0")
	defer h.stop()
	token, err := vault.NewAuthService(h.store.Auth()).IssueAccessToken(ctx, scope, "decision-test", []string{"*"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + h.addr + "/api/v1"
	parent, err := h.eng.CreateThread(ctx, scope, engine.CreateThreadInput{SpaceID: domain.SeedDefaultSpaceID, Title: "架构与交互评审"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := h.eng.CreateMatter(ctx, scope, engine.CreateMatterInput{SpaceID: parent.SpaceID, OriginThreadID: parent.ID, Title: "工作台交互评审", Kind: domain.MatterKindGeneral, Intent: "核对审批"})
	if err != nil {
		t.Fatal(err)
	}
	gate, err := h.eng.RequestDesignConfirm(ctx, scope, m.ID, "评审方案", "检查主工作台与事项的审批流程")
	if err != nil {
		t.Fatal(err)
	}
	list := func(space string) []openapi.GateDTO {
		return doJSON[[]openapi.GateDTO](t, http.MethodGet, url+"/gates?space_id="+space, token, nil, 200)
	}
	if len(list(parent.SpaceID)) != 1 || len(list("other")) != 0 {
		t.Fatal("open gate escaped space filter")
	}
	endpoint := url + "/gates/" + gate.ID + "/resolve"
	doJSON[map[string]string](t, "POST", endpoint, token, map[string]string{"chosen_option": "abort"}, 400)
	if len(list(parent.SpaceID)) != 1 {
		t.Fatal("invalid option changed the gate")
	}
	// Keep the decision note in the original conversation.
	picked := doJSON[openapi.GateDTO](t, "POST", endpoint, token, map[string]string{"chosen_option": "revise", "note": "补充等待与超时两种状态"}, 200)
	if picked.State != "resolved" || picked.DecisionNote == nil || *picked.DecisionNote == "" {
		t.Fatal("missing receipt")
	}
	doJSON[map[string]string](t, "POST", endpoint, token, map[string]string{"chosen_option": "publish_html"}, 409)
	if len(list(parent.SpaceID)) != 0 {
		t.Fatal("resolved gate still pending")
	}
	detail := doJSON[openapi.ThreadDetailResponse](t, "GET", url+"/threads/"+parent.ID, token, nil, 200)
	if detail.SpawnedMatters == nil || len(*detail.SpawnedMatters) != 1 {
		t.Fatal("missing linked matter")
	}
	decision := (*detail.SpawnedMatters)[0].LatestDecision
	if decision == nil || decision.Id != gate.ID || decision.ChosenOption == nil || *decision.ChosenOption != "revise" || decision.DecisionNote != nil || decision.EvidenceRefs != nil {
		t.Fatalf("incorrect parent receipt: %+v", decision)
	}
}
