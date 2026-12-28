#!/usr/bin/env bash
# Parse the entire run before starting jobs. If this file is edited during
# a long regression, Bash must not resume partway through the next version.
{
set -euo pipefail
cd "$(dirname "$0")/../.."
mode=${1:-all}
# Only the explicit live phase below opts in. A manual Playwright shard
# must never turn into a successful full regression.
while IFS= read -r key; do unset "$key"; done < tests/ux/offline-vars.txt
mkdir -p .alex-test
out=$(mktemp -d "$PWD/.alex-test/regression-$(date +%Y%m%d-%H%M%S).XXXXXX")
echo "回归证据 $out"
mkdir "$out/feishu"
export ALEX_MOTION_EVIDENCE="$out/feishu"
if [[ $mode == feishu ]]; then
  go test -count=1 -race -v ./internal/hub -run Feishu 2>&1 | tee "$out/feishu.log"
  exit
fi
scratch=$(mktemp -d "${TMPDIR:-/tmp}/alex-run.XXXXXXXX")
linux=
trap '[[ -z $linux ]] || kill "$linux" 2>/dev/null || true; rm -rf -- "$scratch"' EXIT
# GitHub runs the Go checks on Linux. What only fails there has to come out before the push.
if [[ $mode != ui ]]; then
  bash tests/linux.sh "$out/linux" >"$out/linux.log" 2>&1 &
  linux=$!
fi
cp tests/ux/{mbp.sh,go-tests.sh,go-names.py,hub-costs.json,gates.py,offline-vars.txt} "$scratch/"
mkdir "$scratch/ux"
cp tests/ux/{*.js,package*.json,offline-vars.txt} "$scratch/ux/"
cp docs/design/prototypes/managed.html internal/decide/cases.json "$scratch/ux/"
bash tests/ux/build.sh "$scratch" 2>&1 | tee "$out/build.log"
cd "$scratch"
# Preserve the exact candidate for a separately authorized deployment.
if [[ ${ALEX_KEEP_TEST_BUILD:-0} == 1 ]]; then
  cp bin/alex "$out/alex"
fi
# The Go checks and the browser share nothing but the program, so they run side by side.
checks() {
  local failed=0
  golangci-lint run ./... >"$out/lint.log" 2>&1 || failed=1
  bash go-tests.sh | python3 gates.py "$out" >"$out/go.log" 2>&1 || failed=1
  {
    bin/alex eval run --suite evals/suite_v1.yaml --out "$out/candidate.json" &&
    bin/alex eval compare evals/results/baseline_v0.1.json "$out/candidate.json"
  } >"$out/eval.log" 2>&1 || failed=1
  if [[ $mode == live ]]; then
    ALEX_LIVE_CLI=1 go test -count=1 -v ./tests/e2e -run '^TestScenariosLive$' >"$out/live.log" 2>&1 || failed=1
  fi
  return "$failed"
}
status=0
if [[ $mode != ui ]]; then
  checks &
  go=$!
fi
npm --prefix ux ci --prefer-offline --no-audit --no-fund
workers=33%
# Both Macs need the installed package and the same binary, never each
# other's test results. They write reports to independent directories.
if [[ $mode == mbp ]]; then
  # Leave headroom while the Linux VM shares the host. If its reported
  # status is already not_run, the browser can use its normal share.
  workers=25%
  if [[ -s "$out/linux/result.json" ]] && grep -Eq '"result"[[:space:]]*:[[:space:]]*"not_run"' "$out/linux/result.json"; then
    workers=33%
  fi
  (bash mbp.sh "$out/mbp" </dev/null 2>&1 | tee "$out/mbp.log") &
  second_mac=$!
fi
(
  cd ux
  PLAYWRIGHT_SKIP_BROWSER_GC=1 ./node_modules/.bin/playwright install --only-shell chromium &&
  ALEX_UX_STRICT=1 UX_BIN=../bin/alex UX_RESULTS="$out/local" ./node_modules/.bin/playwright test --shuffle=alex-v1 --workers="$workers"
) 2>&1 | tee "$out/local.log" || status=1
if [[ $mode != ui ]]; then
  wait "$go" || status=1
  linux_ended=0
  wait "$linux" || linux_ended=$?
  linux=
  # 3 says that this computer cannot. Then make ci-result has to show it after the push.
  [[ $linux_ended == 0 || $linux_ended == 3 ]] || status=1
  for log in lint go eval live linux; do
    if [[ -f "$out/$log.log" ]]; then echo "== $log"; cat "$out/$log.log"; fi
  done
fi
if [[ $mode == mbp ]]; then
  wait "$second_mac" || status=1
fi
# The reporter checks the manifest for each machine. Cross-check the actual
# IDs too: an unrelated case can keep the counts equal. Order is immaterial.
receipts=("$out/local/flows.json")
if [[ $mode == mbp ]]; then
  receipts+=("$out/mbp/flows.json")
fi
python3 - "${receipts[@]}" <<'PYTHON' || status=1
import json, sys
from pathlib import Path

def completed(path):
    try:
        data = json.loads(path.read_text())
        if (data["scope"] != "full" or not isinstance(data["tests"], list) or not data["tests"]
                or data["missing"] != [] or data["failed"] != []):
            raise ValueError("expected a full browser run")
        ids = set()
        for row in data["tests"]:
            key = row["id"]
            if not isinstance(key, str) or not key.strip() or key in ids or row["attempts"] != ["passed"]:
                raise ValueError("expected one successful attempt per distinct ID")
            ids.add(key)
        return ids
    except (OSError, ValueError, TypeError, KeyError) as err:
        sys.exit(f"UX_MISSING {path}: {err}")

first, *others = map(completed, map(Path, sys.argv[1:]))
for ids in others:
    if first != ids:
        sys.exit(f"UX_MISSING two different browser inventories: only local {sorted(first - ids)[:8]}, only MBP {sorted(ids - first)[:8]}")
PYTHON
echo "回归证据 $out"
exit "$status"
}
