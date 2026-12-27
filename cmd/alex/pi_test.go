package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/protocol"
)

func TestPiRegistration(t *testing.T) {
	for _, path := range []string{"", "/fake/pi"} {
		adapters, nodes := buildAdaptersAndHarnessesWithResolver(t.Context(), detectLocalHarnesses("pi"), "", func(name string) string {
			if name != "pi" {
				t.Fatal(name)
			}
			return path
		}, adapter.ProbeHarnessCatalog)
		if (adapters[adapter.HarnessPi] != nil) != (path != "") || (len(nodes) == 1) != (path != "") {
			t.Fatalf("registration for %q: %v", path, nodes)
		}
	}
}

// Real CLI, disposable HOME, only a loopback provider. No subscription or model required.
func TestPiNativeLoopback(t *testing.T) {
	bin := findBinaryCommon("pi")
	if bin == "" {
		t.Skip("pi not installed")
	}
	// It takes two seconds, and many times that while every package is tested at once.
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".pi", "agent")
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	requests := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		select {
		case requests <- string(body):
		default:
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: "+`{"id":"qa","object":"chat.completion.chunk","model":"qa","choices":[{"index":0,"delta":{"role":"assistant","content":"Hello!"},"finish_reason":null}]}`+"\n\ndata: "+`{"id":"qa","object":"chat.completion.chunk","model":"qa","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":2,"total_tokens":9}}`+"\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	models := fmt.Sprintf(`{"providers":{"localtest":{"baseUrl":"%s/v1","api":"openai-completions","apiKey":"test-only","models":[{"id":"qa","name":"qa","contextWindow":8000,"maxTokens":300}]}}}`, server.URL)
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	adapters, _ := buildAdaptersAndHarnessesWithResolver(ctx, []string{"pi"}, "", func(string) string { return bin }, adapter.ProbeHarnessCatalog)
	a := adapters[adapter.HarnessPi]
	if a == nil {
		t.Fatal("pi unavailable")
	}
	defer func() { _ = a.Close(ctx) }()
	req := protocol.AdapterStartRequest{SessionID: "ses_pi", Harness: adapter.HarnessPi, Model: "localtest/qa", Effort: "medium", CWD: home, CleanEnv: []string{"HOME=" + home, "PI_CODING_AGENT_DIR=" + dir, "PATH=" + os.Getenv("PATH")}}
	for _, prompt := range []string{"@first-message", "--second-message", "use-the-template"} {
		if prompt == "use-the-template" {
			req.SessionID, req.ResumeRef = "ses_pi_resources", ""
			skill := protocol.Skill{Name: "example", Description: "sample", Content: "use the attached template", Files: map[string]string{"templates/item.md": "portable-example-canary"}}
			var valid bool
			if req.PrefixBlock, valid = skill.Instructions(); !valid {
				t.Fatal("invalid test template")
			}
		}
		req.UserPrompt = prompt
		if err := a.StartOrResume(ctx, req); err != nil {
			t.Fatal(err)
		}
		var delta, ref string
		var messages, usage int
		done := false
		for !done {
			select {
			case <-ctx.Done():
				t.Fatalf("%v at %q: ref=%q delta=%q messages=%d", ctx.Err(), prompt, ref, delta, messages)
			case event := <-a.Events():
				switch event.Kind {
				case "started":
					ref = event.CLISessionID
				case "delta":
					delta += event.Text
				case "message":
					if event.Text != "Hello!" {
						t.Fatal("unexpected final text")
					}
					messages++
				case "usage":
					if event.InputTokens == 7 && event.OutputTokens == 2 {
						usage++
					}
				case "error":
					t.Fatal(event.ErrorMessage)
				case "completed":
					done = true
				}
			}
		}
		if ref == "" || (req.ResumeRef != "" && ref != req.ResumeRef) || delta != "Hello!" || messages != 1 || usage != 1 {
			t.Fatalf("ref=%q delta=%q messages=%d usage=%d", ref, delta, messages, usage)
		}
		select {
		case body := <-requests:
			if prompt == "use-the-template" {
				if !strings.Contains(body, prompt) || !strings.Contains(body, "portable-example-canary") || !strings.Contains(body, "templates/item.md") || strings.Contains(body, `"tools":`) || strings.Contains(body, "@first-message") {
					t.Fatal("missing the read-only template, inherited history or unexpected tools")
				}
			} else if !strings.Contains(body, prompt) || !strings.Contains(body, "@first-message") || strings.Contains(body, `"tools":`) {
				t.Fatal("lost prompt, lost session history or unexpected tools")
			}
		default:
			t.Fatal("no provider request")
		}
		req.ResumeRef = ref
	}
}
