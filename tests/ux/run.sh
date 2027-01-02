#!/usr/bin/env bash
# Parse the entire run before starting jobs. If this file is edited during
# a long regression, Bash must not resume partway through the next version.
{
set -euo pipefail
cd "$(dirname "$0")/../.."
source_root=$PWD
mode=${1:-all}
# A long run next to a release check, or on a machine that is busy already,
# fails tests for being slow and holds up the release.
if [[ $mode =~ ^(all|ui|mbp)$ && -z ${CI:-} && ${ALEX_REGRESSION_BUSY_OK:-0} != 1 ]]; then
  busy=
  if pgrep -f 'scripts/(ship|release)\.py' >/dev/null 2>&1; then
    busy="发布检查正在跑"
  else
    load=$(LC_ALL=C uptime 2>/dev/null | sed -nE 's/.*load averages?: *([0-9.]+).*/\1/p') || load=
    cpus=$(getconf _NPROCESSORS_ONLN 2>/dev/null) || cpus=
    if [[ -n $load && -n $cpus ]] && awk -v l="$load" -v c="$cpus" 'BEGIN { exit !(l > c / 2) }'; then
      busy="本机 1 分钟负载 $load，超过 $cpus 核的一半"
    fi
  fi
  if [[ -n $busy ]]; then
    echo "没有开始：$busy。等它空下来再跑，或加 ALEX_REGRESSION_BUSY_OK=1 照跑。" >&2
    exit 75
  fi
fi
unset ALEX_REGRESSION_BUSY_OK
defer_linux=${ALEX_REGRESSION_DEFER_LINUX:-0}
unset ALEX_REGRESSION_DEFER_LINUX  # Do not change nested runs exercised by Go tests.
# Only the explicit live phase below opts in. A manual Playwright shard
# must never turn into a successful full regression.
while IFS= read -r key; do unset "$key"; done < tests/ux/offline-vars.txt
mkdir -p .alex-test
out=$(mktemp -d "$PWD/.alex-test/regression-$(date +%Y%m%d-%H%M%S).XXXXXX")
echo "回归证据 $out"
python3 tests/ux/evidence.py "$out"
mkdir "$out/feishu"
export ALEX_MOTION_EVIDENCE="$out/feishu"
if [[ $mode == feishu ]]; then
  go test -count=1 -race -v ./internal/hub ./internal/feishu -run Feishu 2>&1 | tee "$out/feishu.log"
  exit
fi
scratch=$(mktemp -d "${TMPDIR:-/tmp}/alex-run.XXXXXXXX")
linux=
trap '[[ -z $linux ]] || kill "$linux" 2>/dev/null || true; rm -rf -- "$scratch"' EXIT
# Keep the byte stream for diagnosis. Only print locations, never assertion
# payloads, subtest parameters, host names or the same errors again at the end.
cat >"$scratch/progress.py" <<'PYTHON'
import json, re, sys
from pathlib import Path

lane, out = sys.argv[1], Path(sys.argv[2])
seen, roots = set(), set()

def report(kind, where):
    if (kind, where) not in seen:
        seen.add((kind, where))
        sys.stdout.write(f"[{lane}] {kind} {where}\n")

spec = r"(?:(?:域名|有量) )?[A-Za-z0-9_-]+\.spec\.js:\d+"
done = 0
sys.stdin.reconfigure(errors="replace")
for raw in sys.stdin:
    line = re.sub(r"\x1b\[[0-9;]*m", "", raw).strip()
    if lane in ("go", "linux"):
        if line.startswith("GO_FAILED "):
            root = re.match(r"GO_FAILED \S+ (Test[A-Za-z0-9_]+)", line)
            where = re.search(r"\s([A-Za-z0-9_]+_test\.go:\d+)\b", line)
            if where or (root and root[1] not in roots):
                report("GO_FAILED", where[1] if where else root[1])
            if root:
                roots.add(root[1])
            elif not seen:
                report("GO_FAILED", lane + ".log")
        elif counts := re.fullmatch(r"(\d+) of (\d+) Go tests came to an end", line):
            if counts[1] != counts[2] or counts[2] == "0":
                report("GO_MISSING", line)
            else:
                print(f"[{lane}] {line}")
        elif line.startswith("Gate receipt ") and not seen:
            # A gate is also absent when the test proving it failed.
            if " failed [] " not in line:
                report("GO_FAILED", lane + ".log")
            elif " missing [] " not in line or not line.endswith(" unexpected []"):
                report("GO_MISSING", lane + ".log")
        continue
    if match := re.match(r"Running \d+ tests? using \d+ workers?", line):
        print(f"[{lane}] {match[0]}")
    if match := re.match(r"([✓✘])\s+\d+ \[(本机|域名|有量)\] › (" + spec + "):", line):
        done += 1
        if done % 100 == 0:
            print(f"[{lane}] 已完成 {done} 条")
        if match[1] == "✘":
            report("UX_FAILED", ("" if match[2] == "本机" else match[2] + " ") + match[3])
    if match := re.match(r"UX_FAILED (" + spec + r") .*\((?:failed|timedOut)\)", line):
        report("UX_FAILED", match[1])
    if re.match(r"(?:Error:\s+)?INFRA ", line):
        what = "browser preflight failed " if "browser preflight failed" in line else ""
        report("INFRA", what + lane + ".log")
    if line.startswith("UX_MISSING "):
        report("UX_MISSING", lane + "/flows.json")

if lane in ("go", "linux"):
    sys.exit(0)

# A failed attempt is a result. A missing, skipped or duplicate test cannot
# pass either, but belongs to the inventory check. Inspect both on each Mac.
try:
    data = json.loads((out / lane / "flows.json").read_text())
    tests, failed, missing = data["tests"], data["failed"], data["missing"]
    if data["scope"] != "full" or not tests or not all(isinstance(v, list) for v in (tests, failed, missing)):
        raise ValueError
    ids, bad, absent = set(), 0, 0
    for row in tests:
        key, attempts = row["id"], row["attempts"]
        if not isinstance(key, str) or not key.strip() or key in ids or not isinstance(attempts, list):
            raise ValueError
        ids.add(key)
        if attempts != ["passed"]:
            where = f"{row.get('file')}:{row.get('line')}"
            ran = any(a in ("failed", "timedOut") for a in attempts)
            bad += int(ran)
            absent += int(not ran)
            report("UX_FAILED" if ran else "UX_MISSING", where if re.fullmatch(spec, where) else lane + "/flows.json")
    if len(failed) > bad + absent:
        bad = len(failed) - absent
        report("UX_FAILED", lane + "/flows.json")
    if missing:
        report("UX_MISSING", lane + "/flows.json")
    print(f"[{lane}] 共 {len(ids)} 条，失败 {bad} 条，未完成 {absent} 条，清单缺项 {len(missing)} 条")
    Path(__file__).with_name(lane + ".ids").write_text(json.dumps(sorted(ids)))
except (OSError, ValueError, TypeError, KeyError):
    report("UX_MISSING", lane + "/flows.json")
    sys.exit(1)
sys.exit(int(bool(failed or missing or bad or absent)))
PYTHON
progress() {
  tee -a "$out/$1.log" | python3 -u "$scratch/progress.py" "$1" "$out"
}
# GitHub also tests Linux. On a busy Mac, the same suite can run after the
# macOS lanes instead of competing with them; the receipt is still required.
start_linux() {
  mkfifo "$scratch/linux.pipe"
  progress linux <"$scratch/linux.pipe" &
  linux_log=$!
  (cd "$source_root" && exec bash tests/linux.sh "$out/linux") >"$scratch/linux.pipe" 2>&1 &
  linux=$!
}
if [[ $mode != ui && $defer_linux != 1 ]]; then
  start_linux
fi
cp tests/ux/{mbp.sh,go-tests.sh,go-names.py,hub-costs.json,gates.py,offline-vars.txt} "$scratch/"
mkdir "$scratch/ux"
cp tests/ux/{*.js,package*.json,offline-vars.txt} "$scratch/ux/"
cp docs/design/prototypes/managed.html internal/decide/cases.json "$scratch/ux/"
if [[ -f "$scratch/ux/feishu-access.spec.js" ]]; then
  mkdir "$scratch/ux/larkagentx" "$scratch/ux/messages-example"
  cp plugins/larkagentx/{source,test_source}.py "$scratch/ux/larkagentx/"
  cp plugins/messages-example/source.py "$scratch/ux/messages-example/"
fi
bash tests/ux/build.sh "$scratch" 2>&1 | tee "$out/build.log"
cd "$scratch"
# Preserve the exact candidate for a separately authorized deployment.
if [[ ${ALEX_KEEP_TEST_BUILD:-0} == 1 ]]; then
  cp bin/alex "$out/alex"
  [[ ! -d platform-releases ]] || cp -R platform-releases "$out/releases"
fi
# The Go checks and the browser share nothing but the program, so they run side by side.
checks() {
  local failed=0
  golangci-lint run ./... >"$out/lint.log" 2>&1 || { echo "检查失败 lint.log"; failed=1; }
  { bash go-tests.sh | python3 gates.py "$out"; } 2>&1 | progress go || { echo "检查失败 go.log"; failed=1; }
  {
    bin/alex eval run --suite evals/suite_v1.yaml --out "$out/candidate.json" &&
    bin/alex eval compare evals/results/baseline_v0.1.json "$out/candidate.json"
  } >"$out/eval.log" 2>&1 || { echo "检查失败 eval.log"; failed=1; }
  if [[ $mode == live ]]; then
    ALEX_LIVE_CLI=1 go test -count=1 -v ./tests/e2e -run '^TestScenariosLive$' >"$out/live.log" 2>&1 || { echo "检查失败 live.log"; failed=1; }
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
budget="常规本机配额"
# Both Macs need the installed package and the same binary, never each
# other's test results. They write reports to independent directories.
if [[ $mode == mbp ]]; then
  # Keep the VM's headroom on smaller machines. Five is no more than
  # Playwright's usual 33% on 18+ cores. ALEX_UX_LOW_LOAD=1 caps it at four.
  workers=25%
  budget="双机常规配额，未确认 Linux 同跑"
  if [[ -z $linux ]]; then
    workers=4
    budget="Linux 在本机和双机检查之后运行"
  elif [[ -s "$out/linux/result.json" ]] && grep -Eq '"result"[[:space:]]*:[[:space:]]*"not_run"' "$out/linux/result.json"; then
    workers=33%
    budget="Linux 未运行，使用常规本机配额"
  elif [[ ! -e "$out/linux/result.json" ]] && kill -0 "$linux" 2>/dev/null; then
    cpus=$(getconf _NPROCESSORS_ONLN 2>/dev/null) || cpus=
    if [[ ! $cpus =~ ^[1-9][0-9]{0,5}$ ]]; then
      budget="Linux 同跑，未能核实在线核数"
    elif (( cpus < 18 )); then
      budget="Linux 同跑，在线核数少于 18"
    elif [[ ${ALEX_UX_LOW_LOAD:-0} == 1 ]]; then
      workers=4
      budget="Linux 同跑，ALEX_UX_LOW_LOAD=1 手动减载"
    else
      memory=$(sysctl -n hw.memsize 2>/dev/null) || memory=
      if [[ $memory =~ ^[1-9][0-9]{0,17}$ ]] && (( memory >= 32 * 1024 * 1024 * 1024 )); then
        workers=5
        budget="Linux 同跑，至少 18 核和 32 GiB 内存"
      else
        workers=4
        budget="Linux 同跑，内存不足 32 GiB 或无法核实"
      fi
    fi
  fi
  (bash mbp.sh "$out/mbp" </dev/null 2>&1 | progress mbp) &
  second_mac=$!
fi
printf '[local] Playwright --workers=%s，%s\n' "$workers" "$budget" | tee "$out/local.log"
(
  cd ux
  PLAYWRIGHT_SKIP_BROWSER_GC=1 ./node_modules/.bin/playwright install --only-shell chromium &&
  ALEX_UX_STRICT=1 UX_BIN=../bin/alex UX_RESULTS="$out/local" ./node_modules/.bin/playwright test --shuffle=alex-v1 --workers="$workers"
) 2>&1 | progress local || { echo "检查失败 local.log"; status=1; }
if [[ $mode == mbp ]]; then
  wait "$second_mac" || { echo "检查失败 mbp.log"; status=1; }
  # Compare as soon as both inventories arrive. A missing receipt was
  # already reported by its lane and is not a difference between two lists.
  if [[ ! -s local.ids || ! -s mbp.ids ]]; then
    status=1
  elif ! cmp -s local.ids mbp.ids; then
    echo "UX_MISSING 两台设备的浏览器用例清单不一致"
    status=1
  fi
fi
if [[ $mode != ui ]]; then
  wait "$go" || status=1
  if [[ -z $linux ]]; then start_linux; fi
  linux_ended=0
  wait "$linux" || linux_ended=$?
  linux=
  # 3 says that this computer cannot. Then make ci-result has to show it after the push.
  wait "$linux_log" || status=1
  case $linux_ended in
    0) echo "Linux 通过" ;;
    3) echo "Linux 未运行，请核对 linux.log 和 GitHub 结果" ;;
    *) echo "检查失败 linux.log"; status=1 ;;
  esac
fi
echo "回归证据 $out"
exit "$status"
}
