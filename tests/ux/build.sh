#!/usr/bin/env bash
# Work in a private snapshot. Vite normally empties the tracked Go embed directory.
set -euo pipefail
dest=${1:?pass an empty scratch directory}
[[ ! -e "$dest/web" && ! -e "$dest/internal" && ! -e "$dest/bin" ]] || { echo "Expected a fresh scratch directory" >&2; exit 2; }
mkdir -p "$dest/web" "$dest/bin"
flags=$(sh scripts/ldflags.sh)
cp -R cmd internal scripts go.mod go.sum .golangci.yml "$dest/"
mkdir -p "$dest/tests"
cp -R tests/e2e tests/scenarios tests/fixtures "$dest/tests/"
cp -R evals "$dest/"
cp -R web/{src,index.html,package.json,package-lock.json,tsconfig.json,vite.config.ts,lingui.config.ts,words.mjs} "$dest/web/"
cd "$dest"
npm --prefix web ci --prefer-offline --no-fund --no-audit
npm --prefix web run build
go build -ldflags "$flags" -o bin/alex ./cmd/alex
bin/alex version
shasum -a 256 bin/alex
