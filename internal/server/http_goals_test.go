package server

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestGoalHTTPHistoryAndSharedSources(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	metrics := obs.NewMetrics()
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "test.db"), metrics)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	srv := Server{store: store, engine: engine.NewService(store, metrics)}
	scope := domain.DefaultAuthScope()
	space := domain.SeedDefaultSpaceID
	request := func(method, query, body string, want int) []openapi.GoalRevision {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, "/api/v1/spaces/"+space+"/goals"+query, strings.NewReader(body))
		req.SetPathValue("space", space)
		rec := httptest.NewRecorder()
		srv.handleGoals(rec, req, scope)
		if rec.Code != want {
			t.Fatalf("got %d %s want %d", rec.Code, rec.Body, want)
		}
		var result []openapi.GoalRevision
		if want == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	request("POST", "", "{\"key\":\"goal\",\"changes\":[{\"action\":\"create\",\"name\":\"查证\",\"standard\":\"可回查\",\"next\":\"重放\",\"due\":\"2030-01-01\"}]}", 204)
	goal := request("GET", "", "", 200)[0]
	thread, err := srv.engine.CreateThread(ctx, scope, engine.CreateThreadInput{Title: "核对", Topic: "可追溯", SpaceID: space})
	if err != nil {
		t.Fatal(err)
	}
	add := func(kind, body string) {
		t.Helper()
		if err := srv.engine.ShareTopicEntry(ctx, scope, domain.TopicEntry{Topic: thread.Topic, ThreadID: thread.ID, Kind: kind, Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	migrate := func(version int, key string) {
		t.Helper()
		entries, err := store.Threads().ListTopicEntries(ctx, scope, space, thread.Topic, "")
		if err != nil {
			t.Fatal(err)
		}
		batch := openapi.GoalBatch{Key: key, Changes: []openapi.GoalChange{{Id: goal.Id, Action: "share", Thread: thread.ID, Entry: entries[0].ID, Version: version, Note: "untrusted replacement"}}}
		data, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}
		request("POST", "", string(data), 204)
	}
	add("conclusion", "初版")
	add("question", "还缺样本")
	add("conclusion", "二版")
	migrate(1, "first")
	migrate(1, "first")
	migrate(4, "retry")
	add("conclusion", "三版")
	migrate(4, "second")
	history := request("GET", "?goal="+goal.Id, "", 200)
	if len(history) != 5 || history[0].Decision != "三版" || history[0].Previous != "二版" || history[0].Pending != "还缺样本" || history[0].DecisionSource != thread.ID || history[0].Entry == "" {
		t.Fatalf("wrong history %+v", history)
	}
	if older := request("GET", "?goal="+goal.Id+"&before=3", "", 200); len(older) != 2 || older[0].Decision != "初版" {
		t.Fatal(older)
	}
	request("GET", "?before=abc", "", 400)
	request("POST", "", "{\"key\":\"late\",\"changes\":[{\"action\":\"pause\",\"id\":\""+goal.Id+"\",\"version\":1,\"reason\":\"冲突\"}]}", 409)
}
