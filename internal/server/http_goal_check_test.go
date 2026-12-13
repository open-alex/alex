package server

import (
	"bytes"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/testdb"
)

func TestStageReviewRequiresEvidenceForEachCriterion(t *testing.T) {
	t.Parallel()
	ctx, scope, space := t.Context(), domain.DefaultAuthScope(), domain.SeedDefaultSpaceID
	metrics := obs.NewMetrics()
	st, err := sqlite.Open(ctx, testdb.Path(t), metrics)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	srv := Server{store: st, engine: engine.NewService(st, metrics)}
	defer srv.engine.Close()
	call := func(method string, body []byte, status int) []openapi.GoalRevision {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, "/api/v1/spaces/"+space+"/goals", bytes.NewReader(body))
		req.SetPathValue("space", space)
		rec := httptest.NewRecorder()
		srv.handleGoals(rec, req, scope)
		if rec.Code != status {
			t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body)
		}
		var rows []openapi.GoalRevision
		if status == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
				t.Fatal(err)
			}
		}
		return rows
	}
	submit := func(key string, c openapi.GoalChange, status int) {
		t.Helper()
		body, err := json.Marshal(openapi.GoalBatch{Key: key, Changes: []openapi.GoalChange{c}})
		if err != nil {
			t.Fatal(err)
		}
		call("POST", body, status)
	}
	create := openapi.GoalChange{Action: "create", Name: "发布检查", Due: "2031-01-01", Next: "核对", Standard: "测试通过\n\n线上版本一致"}
	submit("create", create, 204)
	read := func() openapi.GoalRevision { return call("GET", nil, 200)[0] }
	g := read()
	if len(g.Checks) != 2 {
		t.Fatal(g.Checks)
	}
	proof := openapi.GoalChange{Action: "progress", Id: g.Id, Version: 1, Note: "记录", Next: "核对线上版本", Evidence: "构建报告"}
	submit("ambiguous", proof, 400)
	proof.Criterion = 1
	submit("first", proof, 204)
	submit("first", proof, 204)
	finish := openapi.GoalChange{Action: "finish", Id: g.Id, Version: 2, Note: "复核通过"}
	submit("premature", finish, 409)
	proof.Criterion = 2
	proof.Evidence = "版本一致"
	submit("stale", proof, 409)
	proof.Version = 2
	proof.Expires = "2001-01-01"
	submit("expired", proof, 204)
	finish.Version = 3
	submit("missing", finish, 409)
	proof.Version = 3
	proof.Expires = ""
	submit("current", proof, 204)
	g = read()
	if len(g.Checks) != 2 || g.Checks[0].Version != 2 || g.Checks[1].Version != 4 {
		t.Fatal(g.Checks)
	}
	create.Action, create.Version, create.Id, create.Reason = "edit", 4, g.Id, "新增分支检查"
	create.Standard += "\n分支一致"
	submit("scope", create, 204)
	g = read()
	if len(g.Checks) != 3 || g.Checks[0].Evidence != "" || g.Checks[1].Evidence != "" {
		t.Fatal(g.Checks)
	}
	finish.Version = 5
	submit("old-proofs", finish, 409)
}
