package adapter

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

// What the owner is promised after pressing stop, plus room for a busy machine.
const stopLimit = 15 * time.Second

var stoppable = []string{"cc", "agy", "pi", "codex"}

func script(t *testing.T, body string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "cli.sh")
	if err := testprog.WriteFile(file, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return file
}

// onAndOn begins the loop of a program that does not end by itself. Left behind by a
// test that was killed, it does after some minutes.
const onAndOn = "n=0; while [ $((n+=1)) -lt 6000 ]; do "

// writing is a tool that keeps touching a file for as long as it is alive.
func writing(file string) string {
	return onAndOn + `echo x >>"` + file + `"; sleep 0.05; done`
}

// standIn replaces one real executor. A fresh turn runs work and ends when work
// does; a resumed one answers at once. interrupted is what Codex does when asked
// to end the turn, the others only ever see signals.
func standIn(t *testing.T, name, work, interrupted string) protocol.HarnessAdapter {
	t.Helper()
	oneShot := func(resume, hello, answer string) string {
		return script(t, `case "$*" in *"`+resume+` native"*) echo '`+answer+`'; exit ;; esac
echo '`+hello+`'
`+work)
	}
	var a protocol.HarnessAdapter
	switch name {
	case "cc":
		a = NewClaudeAdapter(oneShot("--resume", `{"type":"system","subtype":"init","session_id":"native"}`, `{"type":"result","result":"接着做"}`), "")
	case "agy":
		a = NewAgyAdapter(oneShot("--resume", `{"event":"init","conversation_id":"native"}`, `{"event":"result","result":{"status":"SUCCESS","response":"接着做"}}`), "")
	case "pi":
		a = NewPiAdapter(oneShot("--session", `{"type":"session","id":"native"}`, `{"type":"result","text":"接着做"}`), "", PiProviderConfig{}, nil)
	case "codex":
		a = NewCodexAdapter(script(t, `while read -r line; do case "$line" in
*thread/start*) echo '{"id":2,"result":{"thread":{"id":"native"}}}' ;;
*thread/resume*) resumed=1; echo '{"id":2,"result":{"thread":{"id":"native"}}}' ;;
*turn/start*) echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
	if [ "$resumed" ]; then
		echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"接着做"}}}'
		echo '{"method":"turn/completed","params":{"turn":{"id":"tu","status":"completed"}}}'
	else
		resumed=1
		(`+work+`) </dev/null &
	fi ;;
*turn/interrupt*) `+interrupted+` ;;
esac; done`), "")
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	return a
}

const codexInterrupted = `echo '{"method":"turn/completed","params":{"turn":{"id":"tu","status":"interrupted"}}}'`

func startTurn(t *testing.T, ctx context.Context, a protocol.HarnessAdapter, resume string) {
	t.Helper()
	if err := a.StartOrResume(ctx, protocol.AdapterStartRequest{SessionID: "ses", CWD: t.TempDir(), UserPrompt: "干活", ResumeRef: resume, CleanEnv: os.Environ()}); err != nil {
		t.Fatal(err)
	}
}

// closeAfter ends whatever a still runs once the test is over. The context of the test
// is gone by then, and closing with that would wait for nothing.
func closeAfter(t *testing.T, a protocol.HarnessAdapter) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), stopLimit)
		defer cancel()
		if err := a.Close(ctx); err != nil {
			t.Errorf("something is still running: %v", err)
		}
	})
}

func stop(t *testing.T, a protocol.HarnessAdapter) {
	t.Helper()
	if err := a.Interrupt(t.Context(), "ses"); err != nil {
		t.Errorf("stop was refused: %v", err)
	}
}

func size(file string) int64 {
	info, err := os.Stat(file)
	if err != nil {
		return 0
	}
	return info.Size()
}

func grows(file string) bool {
	before := size(file)
	time.Sleep(400 * time.Millisecond)
	return size(file) > before
}

// waitWriting is for a file something keeps writing to. What was written before
// the call does not count, so a file written only once needs waitWritten.
func waitWriting(t *testing.T, file string) {
	t.Helper()
	waitBeyond(t, file, size(file))
}

func waitWritten(t *testing.T, file string) {
	t.Helper()
	waitBeyond(t, file, 0)
}

func waitBeyond(t *testing.T, file string, before int64) {
	t.Helper()
	for deadline := time.Now().Add(stopLimit); size(file) <= before; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("nothing writes to %s, it stays at %d bytes", filepath.Base(file), before)
		}
	}
}

// turnEnd reads up to the end of the turn: the reply, if any, and the terminal event.
func turnEnd(t *testing.T, a protocol.HarnessAdapter) (string, protocol.AdapterEvent) {
	t.Helper()
	var reply string
	limit := time.After(stopLimit)
	for {
		select {
		case ev := <-a.Events():
			switch ev.Kind {
			case "message":
				reply = ev.Text
			case "error", "completed":
				return reply, ev
			}
		case <-limit:
			t.Fatal("the turn never ended")
		}
	}
}

func expectNoMore(t *testing.T, a protocol.HarnessAdapter) {
	t.Helper()
	select {
	case ev := <-a.Events():
		t.Fatalf("a turn that had ended said more: %+v", ev)
	case <-time.After(300 * time.Millisecond):
	}
}

func expectAnswer(t *testing.T, a protocol.HarnessAdapter) {
	t.Helper()
	startTurn(t, t.Context(), a, "native")
	if reply, ev := turnEnd(t, a); ev.Kind != "completed" || reply != "接着做" {
		t.Fatalf("the session did not go on after the stop: %q %+v", reply, ev)
	}
}

// The owner presses stop, twice, while a tool is writing. By the time the turn
// is reported as over nothing writes any more, it is reported once, and the
// next message goes to the same native session.
func TestStopEndsWhatTheTurnStarted(t *testing.T) {
	t.Parallel()
	for _, name := range stoppable {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file := filepath.Join(t.TempDir(), "out")
			a := standIn(t, name, `sh -c '`+writing(file)+`'`, codexInterrupted)
			startTurn(t, t.Context(), a, "")
			waitWriting(t, file)
			var clicks sync.WaitGroup
			for range 2 {
				clicks.Go(func() { stop(t, a) })
			}
			clicks.Wait()
			if _, ev := turnEnd(t, a); ev.Kind != "error" {
				t.Fatalf("a stopped turn claims to be done: %+v", ev)
			}
			if grows(file) {
				t.Fatal("the tool is still writing after the turn was reported as stopped")
			}
			stop(t, a)
			expectNoMore(t, a)
			expectAnswer(t, a)
		})
	}
}

// Tools that refuse to leave are ended by force, still within the promise.
func TestStopInsists(t *testing.T) {
	t.Parallel()
	for _, name := range stoppable {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file := filepath.Join(t.TempDir(), "out")
			a := standIn(t, name, `trap '' INT TERM; sh -c '`+writing(file)+`'`, ":")
			startTurn(t, t.Context(), a, "")
			waitWriting(t, file)
			stop(t, a)
			if _, ev := turnEnd(t, a); ev.Kind != "error" {
				t.Fatalf("a stopped turn claims to be done: %+v", ev)
			}
			if grows(file) {
				t.Fatal("a stubborn tool is still writing after the turn was reported as stopped")
			}
		})
	}
}

// TestToolInItsOwnGroup is not a test. The stand-ins run it to get a tool that
// has its own process group, the way the real CLIs start theirs.
func TestToolInItsOwnGroup(*testing.T) {
	if tool := os.Getenv("STAND_IN_TOOL"); tool != "" {
		_ = syscall.Setpgid(0, 0)
		_ = syscall.Exec("/bin/sh", []string{"sh", tool}, os.Environ())
	}
}

func inOwnGroup(t *testing.T, body string) string {
	t.Helper()
	return `STAND_IN_TOOL="` + script(t, body) + `" "` + os.Args[0] + `" -test.run='^TestToolInItsOwnGroup$'`
}

// The tool detaches a service and goes on working. When it is told to leave it
// starts one more process, which has no parent left to be found by. That last
// one belongs to the stopped turn, the service does not.
func TestStopTellsLateProcessesFromDetachedOnes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	service, pid, late := filepath.Join(dir, "service"), filepath.Join(dir, "pid"), filepath.Join(dir, "late")
	a := standIn(t, "cc", inOwnGroup(t, `trap '(`+writing(late)+`) & exit' INT
(nohup sh -c 'echo $$ >"`+pid+`"; `+writing(service)+`' >/dev/null 2>&1 &)
`+onAndOn+`sleep 0.05; done`), "")
	killLater(t, pid)
	startTurn(t, t.Context(), a, "")
	waitWriting(t, service)
	stop(t, a)
	turnEnd(t, a)
	if size(late) == 0 {
		t.Fatal("the late process never ran, so this proves nothing")
	}
	if grows(late) {
		t.Fatal("a process started during the stop outlived it")
	}
	waitWriting(t, service)
}

// Codex ends the tool itself once it is asked to end the turn, but not what the
// tool had started in a process group of its own. That has no parent left to be
// found by, and still belongs to the stopped turn.
func TestStopEndsWhatCodexLeavesOfATool(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file, tool, pid := filepath.Join(dir, "out"), filepath.Join(dir, "tool"), filepath.Join(dir, "pid")
	a := standIn(t, "codex", inOwnGroup(t, `echo $$ >"`+tool+`"
`+inOwnGroup(t, `echo $$ >"`+pid+`"; `+writing(file))+`
sleep 1`), `kill -9 -"$(cat "`+tool+`")"; `+codexInterrupted)
	killLater(t, pid)
	startTurn(t, t.Context(), a, "")
	waitWriting(t, file)
	stop(t, a)
	if _, ev := turnEnd(t, a); ev.Kind != "error" {
		t.Fatalf("a stopped turn claims to be done: %+v", ev)
	}
	if grows(file) {
		t.Fatal("something the tool had started is still writing after the turn was reported as stopped")
	}
	expectNoMore(t, a)
	expectAnswer(t, a)
}

// killLater ends a service a test left running on purpose.
func killLater(t *testing.T, pidFile string) {
	t.Cleanup(func() {
		raw, _ := os.ReadFile(pidFile)
		if pid, _ := strconv.Atoi(strings.TrimSpace(string(raw))); pid > 1 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
}

// A service the task left running on purpose does not hold its turn open, and
// neither a later stop nor the device program leaving goes after it.
func TestStopLeavesDetachedServicesAlone(t *testing.T) {
	t.Parallel()
	answers := map[string]string{
		"cc":  `{"type":"result","result":"服务起好了"}`,
		"agy": `{"event":"result","result":{"status":"SUCCESS","response":"服务起好了"}}`,
		"pi":  `{"type":"result","text":"服务起好了"}`,
	}
	for name, answer := range answers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			service, pid, file := filepath.Join(dir, "service"), filepath.Join(dir, "pid"), filepath.Join(dir, "out")
			// The first turn starts the service and is done, later ones work until stopped.
			a := standIn(t, name, `if [ ! -e "`+pid+`" ]; then
	(nohup sh -c 'echo $$ >"`+pid+`"; `+writing(service)+`' >/dev/null &)
	n=0; while [ ! -s "`+pid+`" ] && [ $((n+=1)) -lt 6000 ]; do sleep 0.01; done
	echo '`+answer+`'; exit
fi
sh -c '`+writing(file)+`'`, "")
			killLater(t, pid)
			startTurn(t, t.Context(), a, "")
			if reply, ev := turnEnd(t, a); ev.Kind != "completed" || reply != "服务起好了" {
				t.Fatalf("a service left behind changed how the turn ended: %q %+v", reply, ev)
			}
			startTurn(t, t.Context(), a, "")
			waitWriting(t, file)
			stop(t, a)
			turnEnd(t, a)
			if grows(file) {
				t.Fatal("the stopped turn is still writing")
			}
			waitWriting(t, service)
			if err := a.Close(t.Context()); err != nil {
				t.Fatal(err)
			}
			waitWriting(t, service)
		})
	}
}

// Stop lands right around the moment the turn finishes by itself. Whichever
// comes first, the turn ends exactly once, a reply is never thrown away, and
// the next message works.
func TestStopRacingTheNaturalEnd(t *testing.T) {
	t.Parallel()
	for _, name := range stoppable {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for i := range 12 {
				t.Run(strconv.Itoa(i), func(t *testing.T) {
					t.Parallel()
					ready := filepath.Join(t.TempDir(), "ready")
					answer := map[string]string{
						"cc":  `echo '{"type":"result","result":"完成"}'`,
						"agy": `echo '{"event":"result","result":{"status":"SUCCESS","response":"完成"}}'`,
						"pi":  `echo '{"type":"result","text":"完成"}'`,
						"codex": `echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"完成"}}}'
echo '{"method":"turn/completed","params":{"turn":{"id":"tu","status":"completed"}}}'`,
					}[name]
					// Like the real app-server, a request that comes too late is refused.
					a := standIn(t, name, `echo x >>"`+ready+`"; sleep 0.06; `+answer, `echo '{"id":4,"error":{"message":"no active turn to interrupt"}}'`)
					startTurn(t, t.Context(), a, "")
					waitWritten(t, ready)
					time.Sleep(time.Duration(i) * 10 * time.Millisecond)
					stop(t, a)
					if reply, ev := turnEnd(t, a); (ev.Kind == "completed") != (reply == "完成") {
						t.Fatalf("reply %q does not match the end %+v", reply, ev)
					}
					expectNoMore(t, a)
					expectAnswer(t, a)
				})
			}
		})
	}
}

// The next message is sent the moment the last turn ends, while the old process
// is still on its way out. The new turn must keep its own stop handle.
func TestStopReachesTheTurnStartedRightAfterAnother(t *testing.T) {
	t.Parallel()
	for name, failure := range map[string]string{
		"cc":  `{"type":"result","is_error":true,"api_error_status":503,"result":"HTTP 503"}`,
		"agy": `{"event":"result","result":{"status":"ERROR","error":"HTTP 503"}}`,
		"pi":  `{"type":"error","status":503,"message":"HTTP 503"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			first, file := filepath.Join(dir, "first"), filepath.Join(dir, "out")
			a := standIn(t, name, `if [ ! -e "`+first+`" ]; then
	echo x >"`+first+`"; echo '`+failure+`'; sleep 0.5; exit
fi
sh -c '`+writing(file)+`'`, "")
			startTurn(t, t.Context(), a, "")
			if _, ev := turnEnd(t, a); ev.ErrorClass != domain.ErrAPI5xx {
				t.Fatalf("unexpected end: %+v", ev)
			}
			startTurn(t, t.Context(), a, "")
			waitWriting(t, file)
			time.Sleep(700 * time.Millisecond)
			stop(t, a)
			turnEnd(t, a)
			if grows(file) {
				t.Fatal("the second turn could not be stopped")
			}
		})
	}
}

// Not every Linux has a ps, and stop must find the tools there as well.
func TestProcessesAreFoundWithoutPs(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Setenv("PATH", t.TempDir())
	}
	out, err := listProcesses(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(out)) {
		if f := strings.Fields(line); len(f) == 4 && f[0] == strconv.Itoa(os.Getpid()) {
			if f[1] != strconv.Itoa(os.Getppid()) || f[2] != strconv.Itoa(syscall.Getpgrp()) || f[3][0] == 'Z' {
				t.Fatalf("this process reads as %q", line)
			}
			return
		}
	}
	t.Fatalf("this process is missing in\n%s", out)
}

// Each turn owns its stop handle and its temporary files. A turn that lingers
// after its end must not take away those of the next one.
func TestTurnsDoNotShareTheirHandles(t *testing.T) {
	t.Parallel()
	list := newTurns()
	t.Cleanup(func() { _ = list.Close(context.Background()) })
	linger, lingered := make(chan struct{}), make(chan struct{})
	first := func(ctx context.Context, _ *process) {
		<-linger
		context.AfterFunc(ctx, func() { close(lingered) }) // canceled once all of its cleanup is done
	}
	if err := list.start(t.Context(), "ses", first); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	if err := list.start(t.Context(), "ses", func(ctx context.Context, _ *process) { <-ctx.Done(); close(stopped) }); err != nil {
		t.Fatal(err)
	}
	close(linger)
	<-lingered
	if err := list.Interrupt(t.Context(), "ses"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(stopLimit):
		t.Fatal("the first turn took the second one's stop handle with it")
	}

	configs := filepath.Join(t.TempDir(), "configs")
	a := NewClaudeAdapter(script(t, `for arg; do [ "$last" = --mcp-config ] && echo "$arg" >>"`+configs+`"; last=$arg; done
echo '{"type":"result","result":"完成"}'`), "/unused/alex")
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	for range 2 {
		if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "ses", CWD: t.TempDir(), MCPSocketPath: "/unused/socket"}); err != nil {
			t.Fatal(err)
		}
		turnEnd(t, a)
	}
	raw, _ := os.ReadFile(configs)
	if names := strings.Fields(string(raw)); len(names) != 2 || names[0] == names[1] {
		t.Fatalf("both turns use one temporary file: %v", names)
	}
}

// Codex keeps one process between turns and names a turn only after a while.
// Stop has to work before that name is known, in the first turn and later ones.
func TestStopCodexBeforeTheTurnHasAName(t *testing.T) {
	t.Parallel()
	silent := `while read -r line; do case "$line" in
*thread/start*) %s ;;
*turn/start*) %s ;;
esac; done`
	named := `echo '{"id":2,"result":{"thread":{"id":"native"}}}'`
	once := `if [ ! "$answered" ]; then answered=1
	echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
	echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"完成"}}}'
	echo '{"method":"turn/completed","params":{"turn":{"id":"tu","status":"completed"}}}'
fi`
	for name, tc := range map[string]struct {
		thread, turn string
		earlier      bool
	}{
		"starting":    {":", ":", false},
		"first turn":  {named, ":", false},
		"second turn": {named, once, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			body := strings.Replace(strings.Replace(silent, "%s", tc.thread, 1), "%s", tc.turn, 1)
			a := NewCodexAdapter(script(t, body), "")
			t.Cleanup(func() { _ = a.Close(context.Background()) })
			startTurn(t, t.Context(), a, "")
			if tc.earlier {
				if _, ev := turnEnd(t, a); ev.Kind != "completed" {
					t.Fatalf("unexpected end: %+v", ev)
				}
				startTurn(t, t.Context(), a, "native")
			}
			time.Sleep(200 * time.Millisecond)
			stop(t, a)
			if _, ev := turnEnd(t, a); ev.Kind != "error" {
				t.Fatalf("a stopped turn claims to be done: %+v", ev)
			}
			expectNoMore(t, a)
		})
	}
}

// A hung app-server no longer reads what it is sent. Stop has to return at once
// all the same, the device program handles everything else on that goroutine.
func TestStopCodexThatNoLongerListens(t *testing.T) {
	t.Parallel()
	a := NewCodexAdapter(script(t, `read -r init; read -r thread; echo '{"id":2,"result":{"thread":{"id":"native"}}}'
read -r turn; echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
`+onAndOn+`sleep 0.05; done`), "")
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	startTurn(t, t.Context(), a, "")
	time.Sleep(300 * time.Millisecond)
	go func() { _ = a.Steer(t.Context(), "ses", strings.Repeat("长", 100_000)) }()
	time.Sleep(300 * time.Millisecond)
	returned := make(chan struct{})
	go func() { stop(t, a); close(returned) }()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("stop holds up the whole device program")
	}
	if _, ev := turnEnd(t, a); ev.Kind != "error" {
		t.Fatalf("a stopped turn claims to be done: %+v", ev)
	}
	expectNoMore(t, a)
}

// An app-server that could not open the conversation serves no later turn.
func TestCodexThatCannotResumeDoesNotLinger(t *testing.T) {
	t.Parallel()
	alive := filepath.Join(t.TempDir(), "alive")
	a := NewCodexAdapter(script(t, `(`+writing(alive)+`) </dev/null >/dev/null 2>&1 &
while read -r line; do case "$line" in
*thread/resume*) echo '{"id":2,"error":{"message":"no rollout found"}}' ;;
esac; done`), "")
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	startTurn(t, t.Context(), a, "gone")
	if _, end := turnEnd(t, a); end.ErrorMessage != "no rollout found" {
		t.Fatalf("ended with %+v", end)
	}
	for deadline := time.Now().Add(stopLimit); grows(alive); {
		if time.Now().After(deadline) {
			t.Fatal("it is still running")
		}
	}
	expectNoMore(t, a)
}

// The device program exits in the middle of a turn. It has only a few seconds
// before the system kills it, and nobody can stop what it leaves behind.
func TestLeavingDeviceProgramTakesItsProcessesAlong(t *testing.T) {
	t.Parallel()
	for _, name := range stoppable {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file := filepath.Join(t.TempDir(), "out")
			a := standIn(t, name, `trap '' INT TERM; sh -c '`+writing(file)+`'`, ":")
			ctx, cancel := context.WithCancel(t.Context())
			startTurn(t, ctx, a, "")
			waitWriting(t, file)
			cancel()
			limit, done := context.WithTimeout(context.Background(), 5*time.Second)
			defer done()
			if err := a.Close(limit); err != nil {
				t.Fatalf("could not leave in time: %v", err)
			}
			if grows(file) {
				t.Fatal("the device program is gone and its tool is still writing")
			}
			if err := a.StartOrResume(t.Context(), protocol.AdapterStartRequest{SessionID: "late", CWD: t.TempDir()}); err == nil {
				t.Fatal("a leaving device program accepted more work")
			}
		})
	}
}
