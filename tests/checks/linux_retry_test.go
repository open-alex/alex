package checks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The CLI stand-in executes the actual guest runner against a tiny Go
// package, then replays corruptions of that exact stream without a VM.
func TestLinuxFailedRetry(t *testing.T) {
	t.Parallel()
	repo, fake, cache := t.TempDir(), t.TempDir(), t.TempDir()
	for _, file := range []string{"fast.py", "linux-retry.py", "gates.py", "offline-vars.txt"} {
		write(t, filepath.Join(repo, "tests/ux", file), read(t, "../ux", file))
	}
	write(t, filepath.Join(repo, "Makefile"), read(t, "../../Makefile"))
	write(t, filepath.Join(repo, ".gitignore"), ".alex-test/\n.env\n")
	write(t, filepath.Join(repo, ".env"), "must not enter the snapshot")
	write(t, filepath.Join(repo, "go.mod"), "module github.com/open-alex/alex\n\ngo 1.27.4\n")
	write(t, filepath.Join(repo, "internal/example/retry_test.go"), `package example
import "testing"
func TestRetry(t *testing.T) {
	t.Run("literal.*[case]", func(t *testing.T) {})
	t.Run("sibling", func(t *testing.T) {})
}
func TestNotSelected(t *testing.T) { t.Fatal("outside selection") }
`)
	head := commitAll(t, repo)
	from := filepath.Join(repo, ".alex-test", "old run")
	linux := filepath.Join(from, "linux")
	const pkg = "github.com/open-alex/alex/internal/example"
	const events = `{"Action":"fail","Package":"` + pkg + `","Test":"TestRetry/literal.*[case]"}
{"Action":"pass","Package":"` + pkg + `","Test":"TestRetry/sibling"}
{"Action":"fail","Package":"` + pkg + `","Test":"TestRetry"}
{"Action":"fail","Package":"` + pkg + `"}
`
	const gates = `{"scope":"offline","tests":1,"ended":1,"failed":["TestRetry/literal.*[case]","TestRetry","` + pkg + `"],"missing":[],"unexpected":[]}`
	result := `{"commit":"` + head + `","result":"failed","tests":"failed","binary":"passed"}`
	write(t, filepath.Join(linux, "go-events.jsonl"), events)
	write(t, filepath.Join(linux, "gates.json"), gates)
	write(t, filepath.Join(linux, "result.json"), result)
	write(t, filepath.Join(from, "go-events.jsonl"), "not a Linux receipt")
	write(t, filepath.Join(fake, "container"), `#!/usr/bin/env python3
import json,os,subprocess,sys
from pathlib import Path
a, mode = sys.argv[1:], os.environ["MODE"]
seed = Path(os.environ["SEED"])
if a == ["system","status"]:
    sys.exit(int(mode=="offline"))
if a == ["image","inspect","golang:1.27.4-trixie"]:
    sys.exit(int(mode=="absent"))
assert a[:3] == ["run","--rm","--name"], a
assert a[a.index("--network")+1] == "none" and "--no-dns" in a
mounts = [a[i+1] for i,x in enumerate(a) if x == "-v"]
assert len(mounts)==3 and mounts[0].endswith(":/src:ro") and mounts[1].endswith(":/downloads:ro")
assert mounts[2].endswith(":/cache")
src = Path(mounts[0].split(":")[0])
assert not any((src / x).exists() for x in [".git",".alex-test",".env"])
assert src.joinpath("internal/example/retry_test.go").is_file()
assert not os.environ.get("ALEX_LIVE_CLI") and not os.environ.get("ALEX_HOME")
assert "GOPROXY=file:///downloads" in a[-5] and "setpriv --reuid=runner" in a[-5]
assert json.loads(a[-1]) == {"./internal/example":["TestRetry"]}
if mode == "real":
    data = subprocess.check_output([sys.executable,"-u","-c",a[-2],a[-1]],cwd=src)
    seed.write_bytes(data)
    sys.stdout.buffer.write(data)
    sys.exit()
rows = [json.loads(line) for line in seed.read_text().splitlines()]
child = next(r for r in rows if r.get("Test")=="TestRetry/literal.*[case]" and r["Action"]=="pass")
if mode=="empty": rows=[]
if mode=="duplicate": rows.append(child)
if mode=="skip": child["Action"]="skip"
if mode=="fail": child["Action"]="fail"
if mode=="lost child": rows=[r for r in rows if r.get("Test")!=child["Test"]]
if mode=="lost sibling": rows=[r for r in rows if r.get("Test")!="TestRetry/sibling"]
if mode=="lost parent": rows=[r for r in rows if r.get("Test")!="TestRetry"]
if mode=="no package": rows=[r for r in rows if r.get("Test") or r["Action"]=="go-exit"]
if mode=="other package": child["Package"]="example.invalid/extra"
if mode=="extra test": rows.append(dict(child,Test="TestNotSelected"))
if mode=="no exit": rows=rows[:-1]
if mode=="bad exit": rows[-1]["Exit"]=1
for row in rows: print(json.dumps(row))
sys.exit(9 if mode=="container failed" else 0)
`)
	probe := func(dir, mode string, want int) string {
		t.Helper()
		command := `python3 -B tests/ux/linux-retry.py "$FROM"`
		if mode == "real" {
			command = "make regression-failed-linux"
		}
		out, exit := bash(t, repo, command, "FROM="+dir, "PATH="+fake+":"+os.Getenv("PATH"), "MODE="+mode,
			"SEED="+filepath.Join(fake, "seed"), "ALEX_LINUX_CACHE="+cache, "GOPROXY=off", "GOTOOLCHAIN=local",
			"ALEX_LIVE_CLI=1", "ALEX_HOME=not-for-the-guest")
		if exit != want || strings.Contains(out, "Traceback") || strings.Contains(out, "Linux 定向复验通过") != (want == 0) {
			t.Fatalf("%s exit %d, want %d: %s", mode, exit, want, out)
		}
		_, dir, ok := strings.Cut(out, "Linux 定向复验结果 ")
		if ok != (want != 2) {
			t.Fatalf("%s: unexpected result directory: %s", mode, out)
		}
		return strings.TrimSpace(dir)
	}
	out := probe(from, "real", 0)
	var timing struct{ Exit, Passed, ContainerExit int }
	if err := json.Unmarshal([]byte(read(t, out, "timings.json")), &timing); err != nil || timing.Exit != 0 || timing.Passed != 3 {
		t.Fatalf("wrong receipt: %+v %v", timing, err)
	}
	plan := read(t, out, "plan.json")
	for _, word := range []string{head, `"scope": "selected-linux"`, "snapshot_sha256", "TestRetry/literal.*[case]", "TestRetry/sibling"} {
		if !strings.Contains(plan, word) {
			t.Fatalf("missing %s in %s", word, plan)
		}
	}
	for _, file := range []string{"result.json", "gates.json", "linux/result.json"} {
		if _, err := os.Stat(filepath.Join(out, file)); !os.IsNotExist(err) {
			t.Fatalf("looks like a release receipt: %s", file)
		}
	}
	for _, mode := range []string{"empty", "duplicate", "skip", "fail", "lost child", "lost sibling", "lost parent", "no package", "other package", "extra test", "no exit", "bad exit", "container failed"} {
		probe(linux, mode, 1)
	}
	for _, mode := range []string{"offline", "absent"} {
		probe(from, mode, 3)
	}
	if read(t, linux, "result.json") != result || read(t, linux, "go-events.jsonl") != events || read(t, linux, "gates.json") != gates {
		t.Fatal("retry touched release evidence")
	}
	probe(out, "cannot use selected results", 2)
	for _, tc := range []struct{ name, ev, gate, state string }{
		{"bad commit", events, gates, strings.Replace(result, head, "bad", 1)},
		{"different platform", events, strings.Replace(gates, "offline", "part", 1), result},
		{"wrong failure", events, strings.Replace(gates, "TestRetry", "TestOther", 1), result},
		{"bad parent", strings.Replace(events, `"fail","Package":"`+pkg+`","Test":"TestRetry"`, `"pass","Package":"`+pkg+`","Test":"TestRetry"`, 1), gates, result},
		{"repeat child", events + strings.Split(events, "\n")[0], gates, result},
		{"injected selector", strings.ReplaceAll(events, "TestRetry", "TestRetry|TestNotSelected"), strings.ReplaceAll(gates, "TestRetry", "TestRetry|TestNotSelected"), result},
	} {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "go-events.jsonl"), tc.ev)
		write(t, filepath.Join(dir, "gates.json"), tc.gate)
		write(t, filepath.Join(dir, "result.json"), tc.state)
		probe(dir, tc.name, 2)
	}
}
