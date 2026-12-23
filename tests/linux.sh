#!/usr/bin/env bash
# What GitHub checks on Linux, before the push: the same scripts on the files as they
# are here, in a container with the two processors GitHub's machine has.
#   tests/linux.sh OUT_DIR
# Ends with 3 when this computer cannot run it. It never starts or fetches anything
# by itself.
set -euo pipefail
cd "$(dirname "$0")/.."
out=${1:?pass a directory for the results}
image=golang:bookworm
cannot() { echo "没有在 Linux 上跑：$1。推送后用 make ci-result 看 GitHub 上的结果。" >&2; exit 3; }
command -v container >/dev/null || cannot "这台电脑没有 container"
container system status >/dev/null 2>&1 || cannot "容器服务没有开，要跑先运行 container system start"
container image inspect "$image" >/dev/null 2>&1 || cannot "没有 $image 镜像，要跑先运行 container image pull $image"
mkdir -p "$out"
out=$(cd "$out" && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/alex-linux.XXXXXXXX")
name=alex-linux-$$
trap 'container kill "$name" >/dev/null 2>&1 || true; rm -rf -- "$work"' EXIT
trap 'exit 143' TERM INT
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
status=0
bash tests/ux/go-tests.sh | python3 tests/ux/gates.py /out --without TestPiNativeLoopback || status=1
echo "== 发布程序和离线评测"
bash -e ci-binary.sh || status=1
exit "$status"
SH
cache=${ALEX_LINUX_CACHE:-$HOME/Library/Caches/alex-linux-go}
mkdir -p "$cache"
downloads=$(go env GOMODCACHE)/cache/download
go mod download
# GitHub does not run as root either. Root may read and stop what others may not.
# A new container's clock is some tenths of a second ahead and set right half a minute later.
# It must not go back while tests compare times, so it begins a little behind.
container run --rm --name "$name" -c 2 -m 8G --cap-add CAP_SYS_TIME -e "NOW=$(date +%s)" \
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
wait $! # so that the traps are heard
