#!/usr/bin/env bash
# Every Go test with the race detector, as go test -json events on stdout. The
# regression and GitHub run this same script.
#   go-tests.sh        all of them
#   go-tests.sh hub    internal/hub. It takes longer than the others together, so its
#                      tests are dealt out over a few processes.
#   go-tests.sh hub 1/2    one cost-balanced share for the first of two machines
#   go-tests.sh hub 1/4 DIR    use the sealed race binary for this revision
#   go-tests.sh rest   all other packages
# Both have more than go test's ten minutes a package, which are there to end a test
# that hangs, not to say how many there may be: a busy machine needs longer for
# internal/hub, and for internal/node.
# It first names every test there is, whichever part runs, so that gates.py finds
# out about one that nobody ran.
set -uo pipefail
part=${1:-all} share=${2:-1/1}
case $part:$share in all:1/1 | rest:1/1 | hub:[1-9]/[1-9]) ;; *) echo "usage: go-tests.sh [hub [1/2]|rest]" >&2; exit 2 ;; esac
if (( $# > 3 )) || { (( $# == 3 )) && [[ $part != hub || -z $3 ]]; }; then exit 2; fi
here=$(cd "$(dirname "$0")" && pwd)
while IFS= read -r key; do unset "$key"; done < "$here/offline-vars.txt" || exit 1
hub=internal/hub
work=$(mktemp -d "${TMPDIR:-/tmp}/alex-go.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
broken() { echo "{\"Action\":\"fail\",\"Package\":\"$1\"}"; exit 1; }

python3 "$here/go-names.py" list "$work/packages" >"$work/listed" || broken "$hub"
cat "$work/listed"
hub=$(grep '/internal/hub$' "$work/packages") || broken internal/hub

running=()
if (( $# == 3 )); then
  python3 "$here/go-names.py" unseal "$3" "$work/hub.test" || broken "$hub"
elif [[ $part != rest ]]; then
  go test -race -c -o "$work/hub.test" ./internal/hub >&2 || broken "$hub"
fi
if [[ $part != hub ]]; then
  grep -Fvx "$hub" "$work/packages" | xargs go test -race -count=1 -timeout=30m -json | python3 "$here/go-names.py" watch "$work/out.rest" &
  running+=($!)
fi
if [[ $part != rest ]]; then
  # Its tests wait more than they compute, so a few more of them than there are processors.
  parts=${ALEX_HUB_PROCESSES:-$(($(getconf _NPROCESSORS_ONLN) + 1))}
  [[ $parts =~ ^[1-9][0-9]*$ ]] || broken "$hub"
  ((parts <= 5)) || parts=5
  cd internal/hub || exit 1
  "$work/hub.test" -test.list . |
    python3 "$here/go-names.py" split "$work" "$share" "$parts" >"$work/groups" || broken "$hub"
  python3 "$here/go-names.py" run "$work" "$hub" "$parts" &
  running+=($!)
fi
status=0
for pid in "${running[@]}"; do wait "$pid" || status=1; done
# A test of this part without a result counts as failed: its process died, or
# nobody started it.
cat "$work"/out.* | python3 "$here/go-names.py" missing "$work/listed" "$part" "$hub" ${2:+"$work/names"} || status=1
exit "$status"
