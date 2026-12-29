#!/usr/bin/env bash
# Run the exact same app, specs and locked Playwright package on the second Mac.
set -euo pipefail
host=${ALEX_MBP_HOST:-macbook}
[[ "$host" =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]*$ ]] || exit 2
remote() { ssh -o BatchMode=yes -o ConnectTimeout=5 "$host" "$@"; }
[[ $(uname -sm) == "$(remote 'uname -sm')" ]] || { echo "Host platform mismatch"; exit 1; }
mode='ALEX_UX_STRICT=1'
extra=''
if [[ ${2:-} == --retry ]]; then
  # A local SSH alias or a replacement machine must not stand in for the
  # failed runner. Check before sending the executable and test snapshot.
  peer=$(remote hostname)
  digest=$(printf %s "$peer" | shasum -a 256)
  [[ -n $peer && "$peer" != "$(hostname)" && "${digest%% *}" == "$(<ux/retry-host)" ]] || { echo "MBP host mismatch"; exit 1; }
  mode='ALEX_UX_STRICT=selected ALEX_UX_FILES="$(cat retry-files)" ALEX_UX_RETRY_IDS="$(cat retry-ids)"'
  extra='--last-failed --last-failed-file retry.json "$(cat retry-match)" && cp retry-tag ../results/retry-tag'
elif [[ $# != 1 ]]; then
  exit 2
fi
dir=$(remote 'mktemp -d /tmp/alex-ux.XXXXXXXX')
[[ "$dir" =~ ^/tmp/alex-ux\.[a-zA-Z0-9]+$ ]] || exit 1
trap 'remote "rm -rf -- $dir" </dev/null' EXIT
export COPYFILE_DISABLE=1
tar -czf - bin/alex ux | remote "cd $dir && tar -xzf -"
if [[ ${2:-} == --retry ]]; then
  remote "cd $dir && shasum -a 256 -c ux/retry-binary" </dev/null
fi
# The hosted and restart cases actually run go test in new checkouts.
# Send only the native toolchain, never a module cache or a user profile.
goroot=$(go env GOROOT)
go_version=$(go version)
tar -czf - -C "$goroot" bin/go pkg/tool pkg/include src lib VERSION go.env |
  remote "mkdir $dir/go && tar -xzf - -C $dir/go"
[[ "$(remote "GOTOOLCHAIN=local $dir/go/bin/go version")" == "$go_version" ]] || { echo "Go toolchain mismatch"; exit 1; }
# Only the browser runs on the second Mac. Leave at least half of its
# processors free and cap parallel Hubs even on a larger host.
cpus=$(remote 'getconf _NPROCESSORS_ONLN') || cpus=2
[[ $cpus =~ ^[1-9][0-9]*$ ]] || cpus=2
workers=$((cpus / 2))
((workers >= 1)) || workers=1
((workers <= 5)) || workers=5
status=0
remote "set -e; export PATH=$dir/go/bin:/opt/homebrew/bin:\$PATH; cd $dir/ux
  while IFS= read -r key; do unset \"\$key\"; done < offline-vars.txt
  hostname; node -v; go version; ../bin/alex version; shasum -a 256 ../bin/alex; mkdir ../results
  PLAYWRIGHT_SKIP_BROWSER_GC=1 ./node_modules/.bin/playwright install --only-shell chromium
  $mode UX_BIN=../bin/alex UX_RESULTS=../results ./node_modules/.bin/playwright test --shuffle=alex-v1 --workers=$workers $extra" </dev/null || status=$?
mkdir -p "$1"
remote "cd $dir/results && COPYFILE_DISABLE=1 tar -czf - ." </dev/null | tar -xzf - -C "$1"
exit "$status"
