#!/bin/sh
# Prints the linker flags that tell a program which build it is. The version is the
# X.Y written in internal/version followed by the number of commits so far, so it
# grows by itself and the same commit always has the same version.
set -eu
cd "$(dirname "$0")/.."
commit=$(git rev-parse --verify HEAD 2>/dev/null) || exit 0
[ -z "$(git rev-parse --show-prefix)" ] || exit 0 # the repository around it is another one
if [ "$(git rev-parse --is-shallow-repository)" = true ]; then
  echo "This clone holds only part of the history, so its version cannot be counted. Run: git fetch --unshallow" >&2
  exit 1
fi
base=$(sed -n 's/^.*Version *= "\([0-9]*\.[0-9]*\)\.0"$/\1/p' internal/version/version.go)
[ -n "$base" ] || { echo "No version in internal/version/version.go" >&2; exit 1; }
# Building the web page regenerates the tracked dist, which does not make a build differ from its commit.
changed=$(git status --porcelain --untracked-files=normal -- . ':!internal/webui/dist')
# -s -w leaves out the data of a debugger, a third to nearly half of the program that every device
# downloads. Stack traces keep their files and lines.
package=github.com/open-alex/alex/internal/version
echo "-s -w -X $package.BuildDate=$(git show -s --format=%cI HEAD) -X $package.Version=$base.$(git rev-list --count HEAD) -X $package.Commit=$commit${changed:+-dirty}"
