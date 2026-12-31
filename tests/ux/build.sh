#!/usr/bin/env bash
# Work in a private snapshot. Vite normally empties the tracked Go embed directory.
set -euo pipefail
dest=${1:?pass an empty scratch directory}
[[ ! -e "$dest/web" && ! -e "$dest/internal" && ! -e "$dest/bin" ]] || { echo "Expected a fresh scratch directory" >&2; exit 2; }
mkdir -p "$dest/web" "$dest/bin"
flags=$(sh scripts/ldflags.sh)
cp -R cmd internal scripts go.mod go.sum Makefile .golangci.yml "$dest/"
mkdir -p "$dest/tests/ux"
cp -R tests/{e2e,scenarios,fixtures,checks,linux.sh} "$dest/tests/"
cp tests/ux/*.{sh,py} tests/ux/{hub-costs.json,browser-costs.json,browser-inventory.js,offline-vars.txt} "$dest/tests/ux/"
cp -R evals .github "$dest/"
cp -R web/{src,index.html,package.json,package-lock.json,tsconfig.json,vite.config.ts,lingui.config.ts,words.mjs,squeeze.mjs} "$dest/web/"
helper="$PWD/tests/ux/web_cache.py"
cd "$dest"
if [[ ${2:-} == --quick-web ]]; then
  python3 -B "$helper"
else
  npm --prefix web ci --prefer-offline --no-fund --no-audit
  npm --prefix web run build
fi
# What is kept can be released. The files of the first load then travel as small as they get.
if [[ ${ALEX_KEEP_TEST_BUILD:-0} == 1 ]]; then node web/squeeze.mjs; fi
go build -ldflags "$flags" -o bin/alex ./cmd/alex
bin/alex version
shasum -a 256 bin/alex
# The devices page can only hand a device a program that was built from this very commit with these flags.
# A kept candidate gets the other platforms' programs too, so a release can put them where the Hub looks.
# Keep them outside bin/releases: the Hub automatically searches next to its own executable.
if [[ ${ALEX_KEEP_TEST_BUILD:-0} == 1 ]]; then
  here=$(go env GOOS)/$(go env GOARCH)
  mkdir -p platform-releases
  for target in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64; do
    [[ $target == "$here" ]] && continue
    # As in build-releases: preserve DWARF, but let the device delta encoder
    # see the unchanged bytes instead of a new zlib stream for each section.
    device_flags="$flags"
    if [[ $target == linux/* ]]; then device_flags+=" -compressdwarf=false"; fi
    CGO_ENABLED=0 GOOS=${target%/*} GOARCH=${target#*/} go build -ldflags "$device_flags" -o "platform-releases/alex-${target%/*}-${target#*/}" ./cmd/alex
  done
fi
