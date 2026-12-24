package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// The program itself, talking to a Hub of its own, as the owner types it. Only he
// may deal with scheduled tasks, and the commands have to pass for him.
func TestTriggerCommandsWorkForTheOwner(t *testing.T) {
	home := t.TempDir()
	alex := filepath.Join(home, "alex")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", alex, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TMPDIR=" + os.TempDir(), "ALEX_HOME=" + home}
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(t.Context(), alex, args...)
		cmd.Env, cmd.Dir = env, home
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run("hub", "init"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	ctx, stop := context.WithCancel(t.Context())
	log, err := os.Create(filepath.Join(home, "hub.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	hub := exec.CommandContext(ctx, alex, "hub", "serve", "--addr", "127.0.0.1:0", "--local-harnesses", "fake")
	hub.Env, hub.Dir, hub.Stderr = env, home, log
	hub.Cancel = func() error { return hub.Process.Signal(os.Interrupt) }
	hub.WaitDelay = 10 * time.Second
	if err := hub.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop(); _ = hub.Wait() })
	var url string
	until(t, log, func() bool {
		if m := regexp.MustCompile(`hub listening on (http://127\.0\.0\.1:\d+)`).FindStringSubmatch(read(log)); m != nil {
			url = m[1]
		}
		return url != ""
	})
	env = append(env, "ALEX_HUB="+url)
	until(t, log, func() bool {
		var st struct {
			Online int `json:"nodes_online"`
		}
		return httpDoJSON(t.Context(), http.MethodGet, url+"/api/v1/status", nil, &st) == nil && st.Online == 1
	})
	var project struct{ ID string }
	if err := requestJSON(t.Context(), http.MethodPost, url+"/api/v1/projects", map[string]any{"name": "值班", "folders": []any{}}, &project, true); err != nil {
		t.Fatal(err)
	}

	fake := domain.ModelTier{Candidates: []domain.ModelCandidate{{Harness: "fake"}}}
	if err := requestJSON(t.Context(), http.MethodPatch, url+"/api/v1/tiers/fast", fake, nil, true); err != nil {
		t.Fatal(err)
	}

	task := func(args ...string) (tr domain.Trigger) {
		t.Helper()
		out, err := run(append([]string{"trigger"}, args...)...)
		if err != nil || json.Unmarshal([]byte(out), &tr) != nil {
			t.Errorf("alex trigger %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return tr
	}
	stored := func(id domain.TriggerID) (tr domain.Trigger, ok bool) {
		t.Helper()
		err := httpDoJSON(t.Context(), http.MethodGet, url+"/api/v1/triggers/"+string(id), nil, &tr)
		return tr, err == nil
	}

	help, _ := run("trigger", "create", "-h")
	for _, want := range []string{`(default "cron")`, `(default "fast")`, "default feishu for once, else web"} {
		if !strings.Contains(help, want) {
			t.Errorf("the help does not say %q:\n%s", want, help)
		}
	}
	daily := task("create", "--name", "晨报", "--expr", "0 9 * * *", "--prompt", "写晨报")
	if daily.Kind != "cron" || daily.Tier != "fast" || daily.Report != "web" || !daily.Enabled {
		t.Errorf("not what the help says: %+v", daily)
	}
	if once := task("create", "--kind", "once", "--expr", "+1h", "--prompt", "提醒我交周报"); once.Report != "feishu" || once.Kind != "once" {
		t.Errorf("not what the help says: %+v", once)
	}
	if told := task("create", "--expr", "0 9 * * *", "--prompt", "写晨报", "--report", "feishu"); told.Report != "feishu" {
		t.Errorf("%+v", told)
	}
	if there := task("create", "--expr", "0 9 * * *", "--prompt", "写晨报", "--project", project.ID, "--coalesce", "nightly"); there.ProjectID != project.ID || there.CoalesceKey != "nightly" {
		t.Errorf("%+v", there)
	}
	if t.Failed() {
		return
	}

	id := string(daily.ID)
	if task("pause", id); must(stored(daily.ID)).Enabled {
		t.Error("still on")
	}
	if task("resume", id); !must(stored(daily.ID)).Enabled {
		t.Error("still off")
	}
	task("fire", id)
	until(t, log, func() bool {
		var v struct {
			LastRun struct{ Status string } `json:"last_run"`
		}
		return httpDoJSON(t.Context(), http.MethodGet, url+"/api/v1/triggers/"+id, nil, &v) == nil && v.LastRun.Status != ""
	})
	if out, err := run("trigger", "ls"); err != nil || !strings.Contains(out, id) || !strings.Contains(out, "runs=1") {
		t.Errorf("%v\n%s", err, out)
	}
	task("rm", id)
	if _, there := stored(daily.ID); there {
		t.Error("still there")
	}
}

func must(tr domain.Trigger, _ bool) domain.Trigger { return tr }

func read(log *os.File) string {
	raw, _ := os.ReadFile(log.Name())
	return string(raw)
}

func until(t *testing.T, log *os.File, done func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !done(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out. The Hub says:\n%s", read(log))
		}
	}
}
