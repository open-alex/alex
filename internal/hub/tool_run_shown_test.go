package hub

import (
	"cmp"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// The page asks for a brief list and reads a step when it is opened. A page that was
// opened before that asks for nothing and still gets everything, twice where it looked twice.
func TestStepsAreBriefForThosePagesThatAskForIt(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	th, err := h.store.CreateThread(ctx, domain.Thread{ID: "thr_brief", Status: "completed"}, store.Origin{By: theOwner})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := h.store.CreateSession(ctx, domain.Session{ID: "ses_brief", ThreadID: th.ID, NodeID: "nod", Harness: domain.HarnessCodex, Status: domain.SessionCompleted})
	if err != nil {
		t.Fatal(err)
	}
	say := func(id, from string, recalled bool) {
		if _, err := h.store.AppendMessage(ctx, domain.Message{ID: domain.MessageID(id), ThreadID: th.ID, SessionID: sess.ID, SenderType: from, Content: "words", Recalled: recalled}); err != nil {
			t.Fatal(err)
		}
	}
	say("msg_question", "user", false)
	say("msg_answer", "assistant", false)
	say("msg_recalled", "assistant", true)
	long := strings.Repeat("printf long; ", 60)
	runs := map[string]domain.ToolRun{
		"command":  {Kind: "command", Tool: "shell", Target: "go test ./...", InputPreview: "go test ./...", OutputPreview: "all passed"},
		"long":     {Kind: "command", Tool: "shell", Target: long, InputPreview: long, OutputPreview: "printed"},
		"silent":   {Kind: "command", Tool: "shell", Target: "true", InputPreview: "true"},
		"edit":     {Kind: "file", Tool: "Edit", Target: "a.go", InputPreview: "the new text", OutputPreview: "updated,\u3000+12 -3; done"},
		"asked":    {Kind: "mcp", Tool: "alex_plan", InputPreview: `{"plan":1}`},
		"failed":   {Kind: "command", Tool: "shell", Target: "false", OutputPreview: "why it failed", Status: "error"},
		"stopped":  {Kind: "command", Tool: "shell", Target: "sleep", OutputPreview: "how far it came", Status: "interrupted"},
		"thought":  {Kind: "thinking", Tool: "reasoning", OutputPreview: "a thought"},
		"report":   {Kind: "agent", Tool: "helper_report", OutputPreview: "what a helper found"},
		"task":     {Kind: "mcp", Tool: "Task", OutputPreview: "what a task found", Scope: domain.StepScope{Agent: "task", Name: "task"}},
		"recalled": {Kind: "command", Tool: "shell", Target: "ls", OutputPreview: "gone", MessageID: "msg_recalled"},
		"picture":  {Kind: "file", Tool: "view_image", Target: "a.png", OutputPreview: "seen", Pictures: []domain.Picture{{ID: "pic"}}},
	}
	for id, run := range runs {
		run.ID, run.SessionID, run.ThreadID, run.StartedAt = id, sess.ID, th.ID, time.Now().UTC()
		run.MessageID = cmp.Or(run.MessageID, "msg_answer")
		run.Status = cmp.Or(run.Status, "ok")
		if _, err := h.store.UpsertToolRun(ctx, run); err != nil {
			t.Fatal(err)
		}
	}
	mux := routes(h)
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	type shown struct {
		ID, Path, Target, Output string
		InputPreview             string `json:"input_preview"`
		OutputPreview            string `json:"output_preview"`
		More                     bool
		Changed                  *struct{ Added, Removed int }
		Pictures                 []domain.Picture
	}
	list := func(query string) map[string]shown {
		var got struct {
			Runs []shown `json:"tool_runs"`
		}
		if w := get("/api/v1/threads/thr_brief" + query); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatal(w.Code, w.Body)
		}
		out := map[string]shown{}
		for _, r := range got.Runs {
			out[r.ID] = r
		}
		if len(out) != len(runs)-1 {
			t.Fatalf("%d steps, want all but the recalled one", len(out))
		}
		return out
	}
	full, brief := list(""), list("?steps=brief")
	for id, was := range full {
		if was.Path != was.Target || was.Output != was.OutputPreview || was.OutputPreview != runs[id].OutputPreview || was.More || was.Changed != nil {
			t.Errorf("%s for an open page: %+v", id, was)
		}
		now := brief[id]
		if now.Path != "" || now.Output != "" || now.Target != was.Target || len(now.Pictures) != len(was.Pictures) {
			t.Errorf("%s: %+v", id, now)
		}
		leftOut := map[string]bool{"command": true, "long": true, "edit": true, "asked": true, "picture": true}[id]
		if now.More != leftOut {
			t.Errorf("%s says more=%v", id, now.More)
		}
		if leftOut {
			if now.OutputPreview != "" {
				t.Errorf("%s came with %q", id, now.OutputPreview)
			}
			var opened shown
			if w := get("/api/v1/steps/" + url.PathEscape(id)); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &opened) != nil || opened.InputPreview != was.InputPreview || opened.OutputPreview != was.OutputPreview {
				t.Errorf("%s when opened: %d %s", id, w.Code, w.Body)
			}
		} else if now.OutputPreview != was.OutputPreview {
			t.Errorf("%s lost what it says unopened", id)
		}
	}
	if brief["long"].InputPreview != full["long"].InputPreview || brief["command"].InputPreview != "" {
		t.Error("a command is listed whole, and once")
	}
	if c := brief["edit"].Changed; c == nil || c.Added != 12 || c.Removed != 3 {
		t.Errorf("changed lines: %+v", c)
	}
	for _, id := range []string{"recalled", "nothing"} {
		if w := get("/api/v1/steps/" + id); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d %s", id, w.Code, w.Body)
		}
	}
}

// What the turn at work has done so far is there without another read.
func TestTheTurnAtWorkKeepsItsText(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	at := time.Now().UTC().Add(-time.Hour)
	th, err := h.store.CreateThread(ctx, domain.Thread{ID: "thr_going", Status: "running"}, store.Origin{By: theOwner})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.store.CreateSession(ctx, domain.Session{ID: "ses_going", ThreadID: th.ID, NodeID: "nod", Harness: domain.HarnessCodex, Status: domain.SessionRunning}); err != nil {
		t.Fatal(err)
	}
	for id, after := range map[string]time.Duration{"msg_first": 0, "msg_second": 10 * time.Minute} {
		if _, err = h.store.AppendMessage(ctx, domain.Message{ID: domain.MessageID(id), ThreadID: th.ID, SessionID: "ses_going", SenderType: "user", Content: "go", CreatedAt: at.Add(after)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = h.store.Writer().ExecContext(ctx, `INSERT INTO instructions(id,source,item,delivery,updated_at) VALUES('cmd','chat',json_object('session_id','ses_going','input_message_id','msg_second'),'sent','')`); err != nil {
		t.Fatal(err)
	}
	for id, after := range map[string]time.Duration{"before": time.Minute, "now": 11 * time.Minute} {
		if _, err = h.store.UpsertToolRun(ctx, domain.ToolRun{ID: id, SessionID: "ses_going", ThreadID: th.ID, Kind: "command", Tool: "shell", Target: "ls", OutputPreview: "files", Status: "ok", StartedAt: at.Add(after)}); err != nil {
			t.Fatal(err)
		}
	}
	w := httptest.NewRecorder()
	routes(h).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/threads/thr_going?steps=brief", nil))
	var got struct {
		Runs []ToolRunSummary `json:"tool_runs"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Runs) != 2 {
		t.Fatal(err, w.Body)
	}
	if got.Runs[0].OutputPreview != "" || got.Runs[1].OutputPreview != "files" {
		t.Errorf("%+v", got.Runs)
	}
}

// The step is behind the same door as the conversation it is in.
func TestAStepIsNotReadWithoutSigningIn(t *testing.T) {
	h := privateTestHub(t)
	for _, path := range []string{"/api/v1/threads/thr_any?steps=brief", "/api/v1/steps/any"} {
		r := httptest.NewRequest(http.MethodGet, "https://"+h.cfg.PrivateWeb.host+path, nil)
		r.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		h.Handler().ServeHTTP(w, r)
		if w.Code == http.StatusOK || w.Code == http.StatusNotFound {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
}
