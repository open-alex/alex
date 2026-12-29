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
cp -R web/{src,index.html,package.json,package-lock.json,tsconfig.json,vite.config.ts,lingui.config.ts,words.mjs} "$dest/web/"
helper="$PWD/tests/ux/web_cache.py"
cd "$dest"
if [[ ${2:-} == --quick-web ]]; then
  python3 -B "$helper"
else
  npm --prefix web ci --prefer-offline --no-fund --no-audit
  npm --prefix web run build
fi
go build -ldflags "$flags" -o bin/alex ./cmd/alex
bin/alex version
shasum -a 256 bin/alex
