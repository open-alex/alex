#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
mode=${1:-all}
unset ALEX_LIVE_CLI ALEX_HOME ALEX_HUB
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
trap 'rm -rf -- "$scratch"' EXIT
cp tests/ux/mbp.sh tests/ux/gates.py "$scratch/"
mkdir "$scratch/ux"
cp tests/ux/{*.js,package*.json} "$scratch/ux/"
cp docs/design/prototypes/managed.html "$scratch/ux/"
bash tests/ux/build.sh "$scratch" 2>&1 | tee "$out/build.log"
cd "$scratch"
# Preserve the exact candidate for a separately authorized deployment.
if [[ ${ALEX_KEEP_TEST_BUILD:-0} == 1 ]]; then
  cp bin/alex "$out/alex"
fi
status=0
if [[ $mode != ui ]]; then
  golangci-lint run ./... 2>&1 | tee "$out/lint.log" || status=1
  go test -race -count=1 -json ./... | python3 gates.py "$out" | tee "$out/go.log" || status=1
  (
    bin/alex eval run --suite evals/suite_v1.yaml --out "$out/candidate.json" &&
    bin/alex eval compare evals/results/baseline_v0.1.json "$out/candidate.json"
  ) 2>&1 | tee "$out/eval.log" || status=1
fi
if [[ $mode == live ]]; then
  ALEX_LIVE_CLI=1 go test -count=1 -v ./tests/e2e -run '^TestScenariosLive$' 2>&1 | tee "$out/live.log" || status=1
fi
npm --prefix ux ci --prefer-offline --no-audit --no-fund
(
  cd ux
  PLAYWRIGHT_SKIP_BROWSER_GC=1 ./node_modules/.bin/playwright install --only-shell chromium &&
  ALEX_UX_STRICT=1 UX_BIN=../bin/alex UX_RESULTS="$out/local" ./node_modules/.bin/playwright test
) 2>&1 | tee "$out/local.log" || status=1
if [[ $mode == mbp ]]; then
  bash mbp.sh "$out/mbp" 2>&1 | tee "$out/mbp.log" || status=1
fi
echo "回归证据 $out"
exit "$status"
