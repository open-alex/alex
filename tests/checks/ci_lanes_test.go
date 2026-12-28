package checks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Manual "re-run failed jobs" runs the dependent gate again. Take one
// stream per lane. Never use an older pass to rescue a broken newer run.
func TestMergeAttempts(t *testing.T) {
	dir := t.TempDir()
	lane := func(name, text string) {
		write(t, filepath.Join(dir, "events-"+name, "events.jsonl"), text)
	}
	env := []string{"NAMES=" + script(t, "ux/go-names.py"), "GATES=" + script(t, "ux/gates.py"), "OUT=" + t.TempDir()}
	const run = `set -o pipefail
python3 "$NAMES" merge . 2 | python3 "$GATES" "$OUT" --part`
	input := func(action, name string) string {
		return `{"Action":"listed","Package":"p","Test":"Test` + name + `"}` + "\n" + `{"Action":"` + action + `","Package":"p","Test":"Test` + name + `"}` + "\n"
	}
	check := func(pass bool, marker string) {
		t.Helper()
		said, code := bash(t, dir, run, env...)
		if (code == 0) != pass || !strings.Contains(said, marker) {
			t.Fatalf("want pass=%v, %s, got code %d: %s", pass, marker, code, said)
		}
	}
	archive := filepath.Join(t.TempDir(), "failed-1-1/events.jsonl")
	write(t, archive, input("fail", "Second"))
	lane("0", input("pass", "First"))
	lane("1", input("fail", "Second"))
	check(false, "missing test lanes")
	lane("rest", input("pass", "Other"))
	check(false, "TestSecond")
	lane("1", input("pass", "Second"))
	check(true, "3 Go tests, 3 came to an end")
	lane("1", input("fail", "Second"))
	check(false, "TestSecond")
	lane("1", "")
	check(false, "empty test artifact")
	lane("1", input("pass", "First"))
	check(false, "ended more than once")
	lane("1", input("skip", "Second"))
	check(false, "TestSecond")
	lane("1", input("pass", "Second"))
	check(true, "3 Go tests, 3 came to an end")
	lane("1-11", input("pass", "Second"))
	check(false, "unexpected:")
	if raw, err := os.ReadFile(archive); err != nil || string(raw) != input("fail", "Second") {
		t.Fatal("lost original failure", err)
	}
}

func TestEarlyGoFailureKeepsTheWholeStream(t *testing.T) {
	out := t.TempDir()
	const records = `{"Action":"output","Package":"one","Test":"TestFirst","Output":"    sample_test.go:83: long example message"}
{"Action":"output","Package":"one","Test":"TestFirst","Output":"    sample_test.go:99: deferred log"}
{"Action":"fail","Package":"one","Test":"TestFirst"}
{"Action":"pass","Package":"one","Test":"TestLater"}
`
	write(t, filepath.Join(out, "events"), records)
	// A long batch must not keep the first assertion in a user-space buffer.
	log, status := bash(t, out, `python3 - "$NAMES" <<'PY'
from pathlib import Path
import sys,runpy
lines = Path("events").read_bytes().splitlines(keepends=True)
def stream():
    yield from lines[:3]
    if Path("out").read_bytes() != b"".join(lines[:3]):
        sys.exit("the failing assertion is still buffered")
    yield from lines[3:]
runpy.run_path(sys.argv[1])["watch"]("out", stream())
PY`, "NAMES="+script(t, "ux/go-names.py"))
	if status != 0 || strings.TrimSpace(log) != "GO_FAILED one TestFirst sample_test.go:83 sample_test.go:99" || read(t, out, "out") != records {
		t.Fatalf("missing failure notice or lost later events: %s", log)
	}
}
