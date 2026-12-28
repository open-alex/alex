#!/usr/bin/env bash
# What GitHub checks on Linux, before the push: the same scripts on the files as they
# are here. A single local container runs the jobs GitHub spreads across machines.
#   tests/linux.sh OUT_DIR
# Ends with 3 when this computer cannot run it. It never starts or fetches anything
# by itself. Whatever happens, OUT_DIR/result.json says passed, failed or not_run and
# why; scripts/release.py goes by it.
set -euo pipefail
cd "$(dirname "$0")/.."
out=${1:?pass a directory for the results}
# Match go.mod. Trixie's Git supports the attribute override needed to
# preserve original bytes in an undo snapshot. Bookworm's Git 2.39 does not.
image=golang:1.27.4-trixie
mkdir -p "$out"
out=$(cd "$out" && pwd)
rm -f -- "$out"/{result,parts,gates}.json
commit=$(git rev-parse HEAD)
[[ -z $(git status --porcelain --untracked-files=normal) ]] || commit=$commit-dirty
work=
name=alex-linux-$$
result=failed
reason=没有跑到底
finish() {
  [[ -z $work ]] || container kill "$name" >/dev/null 2>&1 || true
  python3 - "$out" "$result" "$reason" "$commit" <<'PY' || true
import json, pathlib, sys
out, result, reason, commit = pathlib.Path(sys.argv[1]), *sys.argv[2:]
try:
    parts = json.loads((out / "parts.json").read_text())
except (OSError, ValueError):
    parts = {"tests": "not_run", "binary": "not_run"}
draft = out / "result.tmp"
draft.write_text(json.dumps({"result": result, "reason": reason, "commit": commit, **parts}, ensure_ascii=False, indent=2) + "\n")
draft.replace(out / "result.json")
PY
  [[ -z $work ]] || rm -rf -- "$work"
}
trap finish EXIT
trap 'exit 143' TERM INT
cannot() {
  result=not_run reason=$1
  echo "没有在 Linux 上跑：$1。推送后用 make ci-result 看 GitHub 上的结果。" >&2
  exit 3
}
command -v container >/dev/null || cannot "这台电脑没有 container"
container system status >/dev/null 2>&1 || cannot "容器服务没有开，要跑先运行 container system start"
container image inspect "$image" >/dev/null 2>&1 || cannot "没有 $image 镜像，要跑先运行 container image pull $image"
# The guest may report more online CPUs than its quota. Budget from the
# host instead, leaving room for the concurrent macOS browser and Go jobs.
host=$(getconf _NPROCESSORS_ONLN 2>/dev/null) || host=1
[[ $host =~ ^[1-9][0-9]*$ ]] || host=1
cpus=$(((host + 2) / 3))
((cpus >= 2)) || cpus=2
((cpus <= 6)) || cpus=6
work=$(mktemp -d "${TMPDIR:-/tmp}/alex-linux.XXXXXXXX")
mkdir "$work/src"
git ls-files -z --cached --others --exclude-standard |
  while IFS= read -r -d '' file; do [[ ! -e $file ]] || printf '%s\0' "$file"; done |
  COPYFILE_DISABLE=1 tar --null -T - -cf - | tar -xf - -C "$work/src"
# The last step of the workflow, word for word.
python3 - .github/workflows/ci.yml >"$work/src/ci-binary.sh" <<'PY'
import sys
step = open(sys.argv[1]).read().split("- name: Check release binary and offline evaluation\n        run: |\n")[1]
for line in step.split("\n"):
    if line and not line.startswith(" " * 10):
        break
    print(line[10:])
PY
cat >"$work/src/ci-linux.sh" <<'SH'
tests=passed binary=passed
git --version
# Retain parallelism for tests that spend most of their time waiting on I/O.
# Scope these limits to the test command. The release build runs afterwards.
shards=$((ALEX_LINUX_CPUS - 1))
((shards >= 3)) || shards=3
jobs=$ALEX_LINUX_CPUS
((jobs <= 5)) || jobs=5
echo "== Linux CPUs=$ALEX_LINUX_CPUS ALEX_HUB_PROCESSES=$shards GOMAXPROCS=$jobs"
ALEX_HUB_PROCESSES=$shards GOMAXPROCS=$jobs bash tests/ux/go-tests.sh | python3 tests/ux/gates.py /out --without TestPiNativeLoopback || tests=failed
echo "== 发布程序和离线评测"
bash -e ci-binary.sh || binary=failed
printf '{"tests": "%s", "binary": "%s"}\n' "$tests" "$binary" >/out/parts.json
[[ $tests == passed && $binary == passed ]]
SH
cache=${ALEX_LINUX_CACHE:-$HOME/Library/Caches/alex-linux-go}
mkdir -p "$cache"
downloads=$(go env GOMODCACHE)/cache/download
go mod download
# GitHub does not run as root either. Root may read and stop what others may not.
# A new container's clock is some tenths of a second ahead and set right half a minute later.
# It must not go back while tests compare times, so it begins a little behind.
container run --rm --name "$name" -c "$cpus" -m 8G -e "ALEX_LINUX_CPUS=$cpus" --cap-add CAP_SYS_TIME -e "NOW=$(date +%s)" \
  -v "$work/src:/src:ro" -v "$downloads:/downloads:ro" -v "$cache:/cache" -v "$out:/out" \
  -e "GITHUB_SHA=$(git rev-parse HEAD)" "$image" bash -c '
    set -e
    date -s "@$NOW" >/dev/null
    useradd -m runner
    cp -r /src /work
    chown -R runner /work
    cd /work
    exec setpriv --reuid=runner --regid=runner --clear-groups env HOME=/home/runner USER=runner \
      CI=true GOCACHE=/cache GOPATH=/home/runner/go GOPROXY=file:///downloads GOSUMDB=off GOTOOLCHAIN=local bash -o pipefail ci-linux.sh' &
ended=0
wait $! || ended=$? # so that the traps are heard
if [[ $ended == 0 && -e $out/parts.json ]]; then
  result=passed reason=
elif grep -qs '"tests": "failed"' "$out/parts.json"; then
  reason="Go 用例没有全部通过"
elif grep -qs '"binary": "failed"' "$out/parts.json"; then
  reason="发布程序或离线评测没有通过"
else
  reason="容器中途断了，退出码 $ended"
fi
# run.sh treats 3 as not_run. Keep the container's actual code in the reason.
[[ $result == passed ]] || exit "$((ended == 0 || ended == 3 ? 1 : ended))"
