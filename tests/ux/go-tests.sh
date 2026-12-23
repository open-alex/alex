#!/usr/bin/env bash
# Every Go test with the race detector, as go test -json events on stdout.
# internal/hub mostly waits, and in one run it no longer fits go test's ten
# minutes, so its tests are dealt out over a few processes. None is left out.
set -uo pipefail
parts=5
hub=$(go list ./internal/hub)
work=$(mktemp -d "${TMPDIR:-/tmp}/alex-go.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
go test -race -c -o "$work/hub.test" ./internal/hub >&2 || {
  echo "{\"Action\":\"fail\",\"Package\":\"$hub\"}"
  exit 1
}
go list ./... | grep -vx "$hub" | xargs go test -race -count=1 -json >"$work/rest" &
running=($!)
cd internal/hub
"$work/hub.test" -test.list . | grep -E '^(Test|Example|Fuzz)' >"$work/names"
[[ -s "$work/names" ]] || { echo "{\"Action\":\"fail\",\"Package\":\"$hub\"}"; exit 1; }
for ((i = 0; i < parts; i++)); do
  names=$(awk -v n=$parts -v i=$i 'NR % n == i' "$work/names" | paste -sd'|' -)
  go tool test2json -t -p "$hub" "$work/hub.test" -test.count=1 -test.timeout=10m -test.paniconexit0 -test.v=test2json -test.run "^($names)\$" >"$work/hub.$i" &
  running+=($!)
done
status=0
for pid in "${running[@]}"; do wait "$pid" || status=1; done
cat "$work/rest" "$work"/hub.[0-9]
# A name that was listed and has no result would otherwise go unnoticed.
cat "$work"/hub.[0-9] | python3 -c '
import json, sys
ended = {r.get("Test") for r in map(json.loads, sys.stdin) if r["Action"] in ("pass", "fail", "skip")}
for name in open(sys.argv[1]).read().split():
    if name not in ended:
        print(json.dumps({"Action": "fail", "Package": sys.argv[2], "Test": name}))
' "$work/names" "$hub"
exit "$status"
