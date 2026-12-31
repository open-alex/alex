package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDeskClosesOnlyWhatIsNamed(t *testing.T) {
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{"desk": []deskRow{
				{ID: "m", Title: "目标", State: "delivered", Mission: "m", Revision: 2, Input: "q"},
				{ID: "r", Title: "成果", State: "delivered", Result: "r"},
				{ID: "t", Title: "对话", State: "replied", Thread: "t", Input: "q"},
				{ID: "n", Title: "登记", State: "failed", Thread: "t", Remainder: "pending", Version: "v"},
				{ID: "o", Title: "等本人选", State: "owner", Thread: "t", Input: "q"},
			}})
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		data, _ := json.Marshal(body)
		if r.Header.Get("X-Alex-Cli") != "1" || r.Header.Get("Origin") == "" {
			t.Errorf("headers %v", r.Header)
		}
		sent = append(sent, r.Method+" "+r.URL.Path+" "+string(data))
	}))
	defer srv.Close()
	cfg := appConfig{HubURL: srv.URL}
	if err := runDeskCmd(t.Context(), cfg, []string{"complete"}); err == nil {
		t.Fatal("closed without a name")
	}
	if err := runDeskCmd(t.Context(), cfg, []string{"complete", "m", "r", "t"}); err != nil {
		t.Fatal(err)
	}
	if err := runDeskCmd(t.Context(), cfg, []string{"shelve", "n", "o", "gone"}); err == nil || !strings.Contains(err.Error(), "gone") || !strings.Contains(err.Error(), "等本人选") {
		t.Fatalf("%v", err)
	}
	want := []string{
		`POST /api/v1/missions/m/workspace {"action":"complete","checked":[],"expected_input":"q","revision":2}`,
		`POST /api/v1/results/r {"closed":"done"}`,
		`PATCH /api/v1/threads/t {"input":"q","settle":"complete"}`,
		`PATCH /api/v1/threads/t {"remainder_id":"n","remainder_version":"v","settle":"shelve"}`,
	}
	if strings.Join(sent, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s", strings.Join(sent, "\n"))
	}
}
