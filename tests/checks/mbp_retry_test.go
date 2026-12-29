package checks

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Run both launchers against an isolated second directory. SSH, the
// toolchain, npm and Playwright are stand-ins; no second machine is used.
func TestFailedMBPRetry(t *testing.T) {
	t.Parallel()
	repo, tools := t.TempDir(), t.TempDir()
	for _, name := range []string{"fast.py", "mbp_retry.py", "offline-vars.txt", "mbp.sh"} {
		write(t, filepath.Join(repo, "tests/ux", name), read(t, "../ux", name))
	}
	for _, name := range []string{"tests/ux/a.spec.js", "docs/design/prototypes/managed.html", "internal/decide/cases.json"} {
		write(t, filepath.Join(repo, name), "")
	}
	write(t, filepath.Join(repo, "Makefile"), read(t, "../../Makefile"))
	write(t, filepath.Join(repo, ".gitignore"), ".alex-test/\n")
	head := commitAll(t, repo)
	const id = "abcdef0123456789abcd-0123456789abcdef0123"
	const row = `{"id":"` + id + `","file":"域名 a.spec.js","attempts":["failed"],"known":[]}`
	const failed = `{"scope":"full","tests":[` + row + `],"failed":[` + row + `],"missing":[],"known":[]}`
	src := filepath.Join(repo, ".alex-test", "regression-20260101-010101.MBP")
	version := "alex 3.0.1 (protocol=1, commit=" + head + ")\n"
	program := "#!/bin/sh\nprintf '%s' '" + version + "'\n"
	stamp := version + fmt.Sprintf("%x  bin/alex\n", sha256.Sum256([]byte(program)))
	peer := "fixture-peer\nv24.0.0\ngo version fixture\n" + strings.Replace(stamp, "bin/alex", "../bin/alex", 1)
	write(t, filepath.Join(src, "alex"), program)
	write(t, filepath.Join(src, "build.log"), stamp)
	write(t, filepath.Join(src, "mbp.log"), peer)
	write(t, filepath.Join(src, "mbp/flows.json"), failed)
	write(t, filepath.Join(src, "local/flows.json"), strings.ReplaceAll(failed, id, strings.Repeat("b", 20)+"-"+strings.Repeat("2", 20)))

	for _, f := range []string{"bin/go", "pkg/tool", "pkg/include", "src", "lib", "VERSION", "go.env"} {
		write(t, filepath.Join(tools, "root", f), "")
	}
	write(t, filepath.Join(tools, "go"), `#!/bin/sh
case "$*" in
  "version -m "*) printf '\tpath\tgithub.com/open-alex/alex/cmd/alex\n\tbuild\t-X github.com/open-alex/alex/internal/version.Commit=%s\n' "$HEAD" ;;
  "env GOROOT") echo "$TOOLS/root" ;;
  "version") echo "go version fixture" ;;
  *) exit 2 ;;
esac
`)
	write(t, filepath.Join(tools, "root/bin/go"), read(t, tools, "go"))
	write(t, filepath.Join(tools, "npm"), `#!/bin/sh
test "$1" = ci && mkdir -p node_modules/.bin && cp "$TOOLS/playwright" node_modules/.bin/playwright
`)
	write(t, filepath.Join(tools, "ssh"), `#!/bin/bash
set -eu
[[ $5 == fixture ]] || exit 1
echo call >>"$GUEST/calls"
case $6 in
  'uname -sm') uname -sm ;;
  hostname) if [[ $MODE == local ]]; then hostname; else echo fixture-peer; fi ;;
  mktemp*) echo /tmp/alex-ux.Fixture ;;
  'rm -rf '*) exit 0 ;;
  'getconf '*) echo 4 ;;
  GOTOOLCHAIN=*) go version ;;
  'set -e;'*|'cd '*|'mkdir '*)
    export ON_MBP=1
    command=${6//\/tmp\/alex-ux.Fixture/$GUEST}
    command=${command//\/opt\/homebrew\/bin/$TOOLS}
    hostname() { echo fixture-peer; }
    node() { echo v24.0.0; }
    export -f hostname node
    if [[ "$MODE" = stale && $command == 'cd '*'/results && '* ]]; then echo wrong > "$GUEST/results/retry-tag"; fi
    if [[ "$MODE" = tamper && $command == *'shasum -a 256 -c'* ]]; then echo wrong >> "$GUEST/bin/alex"; fi
    exec bash -c "$command" ;;
  *) exit 2 ;;
esac
`)
	write(t, filepath.Join(tools, "playwright"), `#!/usr/bin/env python3
import json, os, sys
from pathlib import Path
if sys.argv[1]=="install": sys.exit(0)
env, mode = os.environ, os.environ["MODE"]
assert env["ON_MBP"]=="1" and env["ALEX_UX_STRICT"]=="selected" and env["ALEX_UX_FILES"]=="a.spec.js"
assert "--last-failed" in sys.argv and sys.argv[-1] == r"/(a\.spec\.js)$"
manifest = Path(sys.argv[sys.argv.index("--last-failed-file")+1])
assert json.loads(manifest.read_text())["failedTests"] == json.loads(env["ALEX_UX_RETRY_IDS"]) == [env["ID"]]
assert "ALEX_LIVE_CLI" not in env and "UX_SHARD" not in env
manifest.write_text("{}")
case = {"id":env["ID"], "file":"域名 a.spec.js", "attempts":["passed"], "known":[]}
if mode=="entry": case["file"]="a.spec.js"
if mode=="retry": case["attempts"]=["failed","passed"]
rows = [case] * {"lost":0,"duplicate":2}.get(mode,1)
flow = {"scope":"full" if mode=="scope" else "selected","tests":rows,"failed":[],"missing":[],"known":[]}
(Path(env["UX_RESULTS"])/"flows.json").write_text(json.dumps(flow))
sys.exit(1 if mode=="exit" else 0)
`)
	probe := func(mode string, ok, remote bool) string {
		t.Helper()
		guest := t.TempDir()
		out, code := bash(t, repo, `test "$(command -v ssh)" = "$TOOLS/ssh" && make regression-failed-mbp FROM="$SOURCE" REUSE_FROM="$SOURCE"`,
			"PATH="+tools+":"+os.Getenv("PATH"), "SOURCE="+src, "HEAD="+head, "TOOLS="+tools, "GUEST="+guest,
			"MODE="+mode, "ID="+id, "ALEX_MBP_HOST=fixture", "ALEX_LIVE_CLI=1", "UX_SHARD=1/2")
		_, contacted := os.Stat(filepath.Join(guest, "calls"))
		if (code == 0) != ok || strings.Contains(out, "MBP 定向复验通过") != ok || (contacted == nil) != remote {
			t.Fatalf("%s: exit %d, contacted=%t\n%s", mode, code, contacted == nil, out)
		}
		_, dir, _ := strings.Cut(out, "MBP 定向复验结果 ")
		return strings.TrimSpace(dir)
	}
	dir := probe("success", true, true)
	if read(t, src, "mbp/flows.json") != failed || !strings.Contains(read(t, dir, "plan.json"), id) ||
		!strings.Contains(read(t, dir, "timings.json"), `"remote_exit": 0`) || read(t, dir, "build.log") != stamp {
		t.Fatal("lost source or remote execution evidence")
	}
	for _, mode := range []string{"local", "tamper", "entry", "retry", "lost", "duplicate", "scope", "exit", "stale"} {
		probe(mode, false, true)
	}
	write(t, filepath.Join(src, "mbp.log"), strings.Replace(peer, head, strings.Repeat("0", 40), 1))
	probe("original build mismatch", false, false)
	write(t, filepath.Join(src, "mbp.log"), peer)
	write(t, filepath.Join(src, "mbp/flows.json"), `{"scope":"full","tests":[`+strings.Replace(row, "failed", "passed", 1)+`],"failed":[],"missing":[],"known":[]}`)
	probe("only local failed", false, false)
}
