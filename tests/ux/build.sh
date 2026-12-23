#!/usr/bin/env bash
# Work in a private snapshot. Vite normally empties the tracked Go embed directory.
set -euo pipefail
dest=${1:?pass an empty scratch directory}
[[ ! -e "$dest/web" && ! -e "$dest/internal" && ! -e "$dest/bin" ]] || { echo "Expected a fresh scratch directory" >&2; exit 2; }
mkdir -p "$dest/web" "$dest/bin"
revision=$(git rev-parse --verify HEAD 2>/dev/null || echo dev)
if [[ -n "$(git status --porcelain --untracked-files=normal 2>/dev/null)" ]]; then revision="$revision-dirty"; fi
cp -R cmd internal scripts go.mod go.sum .golangci.yml "$dest/"
mkdir -p "$dest/tests/ux"
cp -R tests/{e2e,scenarios,fixtures,checks,linux.sh} "$dest/tests/"
cp tests/ux/*.{sh,py} "$dest/tests/ux/"
cp -R evals .github "$dest/"
cp -R web/{src,index.html,package.json,package-lock.json,tsconfig.json,vite.config.ts,lingui.config.ts,words.mjs} "$dest/web/"
cd "$dest"
npm --prefix web ci --prefer-offline --no-fund --no-audit
npm --prefix web run build
go build -ldflags "-X github.com/open-alex/alex/internal/version.Commit=$revision" -o bin/alex ./cmd/alex
bin/alex version
shasum -a 256 bin/alex
