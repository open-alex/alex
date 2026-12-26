package hub

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

const aboutDocs = "文档要一起发布吗？"

// He picked, and Alex went down before it could say so. The conversation has gone on and
// asks something else by then, which that click is no answer to.
func TestAPickAnswersOnlyItsOwnQuestion(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("把导出功能发出去")
	c := must(r.h.store.GetChoice(t.Context(), r.asks(res)))
	req, err := pickedSentence(t.Context(), r.h, c, 1, speaker{Name: theOwner, Proved: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := r.h.store.PickChoice(t.Context(), c.ID, 1, "web", pack(req), r.now()); err != nil || !ok {
		t.Fatal(ok, err)
	}
	r.restart()
	other := r.say(res.ThreadID, "再看看文档")
	r.opened(other)
	if got := r.calls(other.SessionID, protocol.ChoiceTool, map[string]any{"question": aboutDocs,
		"options": []map[string]string{{"name": "一起发布", "result": "晚半天"}, {"name": "下次再发", "result": "说明要等一等"}}}); !got.Allowed {
		t.Fatal(got.Reason)
	}
	r.finish(other)
	r.forward(2 * time.Minute)
	sendPicked(t.Context(), r.h)
	prompt := nextDispatch(t, r.to).UserPrompt
	if !strings.Contains(prompt, "他点的是「先发一版」") || strings.Contains(prompt, aboutDocs) {
		t.Errorf("the executor hears %q", prompt)
	}
	if now := r.open(res.ThreadID); now.Question != aboutDocs {
		t.Errorf("waits for him: %+v", now)
	}
}

// He puts a question off at the moment that another one takes its place.
func TestPuttingAQuestionOffLeavesTheNext(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("把导出功能发出去")
	c := must(r.h.store.GetChoice(t.Context(), r.asksOn(res)))
	next := store.Choice{ID: "cho_next", Thread: c.Thread, Session: c.Session, Turn: c.Turn, Message: c.Message, Question: aboutDocs, Options: c.Options, Recommended: -1}
	h := New(r.h.store, r.h.vault, r.h.cfg)
	t.Cleanup(h.feishuLive.Stop)
	h.SetClock(sync.OnceValue(func() time.Time { // read for the write
		next.At = r.now()
		must(h.store.AskChoice(t.Context(), next))
		return next.At
	}))
	mux := http.NewServeMux()
	choiceRoutes(h, mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/choices/"+c.ID+"/dismiss", nil))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "换了一个问题") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if now := r.open(res.ThreadID); now.ID != next.ID {
		t.Errorf("waits for him: %+v", now)
	}
}
