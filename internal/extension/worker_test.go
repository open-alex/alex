package extension

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestWorkerProcess(t *testing.T) {
	if os.Args[len(os.Args)-1] != "worker-test" {
		return
	}
	if Worker(os.Stdin, os.Stdout) != nil {
		os.Exit(1)
	}
	os.Exit(0)
}
func TestBoundedProcess(t *testing.T) {
	exe, _ := os.Executable()
	job := Job{Spec: Spec{Name: "guard", Event: "PreToolUse", Script: `"deny" if text == "alex_secret_use" else "pass"`}, Input: "alex_secret_use"}
	run := func(ctx context.Context) (Reply, error) {
		return invoke(ctx, job, exe, "-test.run=^TestWorkerProcess$", "worker-test")
	}
	if r, e := run(t.Context()); e != nil || r.Output != "deny" {
		t.Fatal(r, e)
	}
	job.Spec.Script = `"approve"`
	if _, e := run(t.Context()); e == nil {
		t.Fatal("approved")
	}
	job.Spec.Script = `text.strip().upper()`
	job.Spec.Event = "Plugin"
	if r, e := run(t.Context()); e != nil || r.Output != "ALEX_SECRET_USE" {
		t.Fatal(r, e)
	}
	for _, bad := range []string{`open("/tmp")`, `text * 200`, `"x".join(text)`, `load("other", "func")`, strings.Repeat("x", 4100)} {
		job.Spec.Script = bad
		if job.Spec.Valid() {
			t.Fatal("unbounded program accepted")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := run(ctx); e == nil {
		t.Fatal("cancelled")
	}
}
