package checks

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestQuickWebCache(t *testing.T) {
	repo := t.TempDir()
	for _, file := range []string{"build.sh", "web_cache.py"} {
		write(t, filepath.Join(repo, "tests/ux", file), read(t, "../ux", file))
	}
	// Exercise the actual builder with a package-manager stand-in. A hit
	// must still rebuild Go, even when the only changes are to the tests.
	write(t, filepath.Join(repo, "helpers/npm"), `#!/bin/bash
set -eu
if [[ $1 == --version ]];then echo "npm-1"; exit; fi
[[ $1 == --prefix ]] || exit 1 # a focused run stops before its pages
if [[ $3 == ci ]];then echo "INSTALL";exit;fi
[[ $3 == run && $4 == build ]]
echo "VITE"
[[ ! -e web/src/broken ]] || exit 13
rm -rf internal/webui/dist
mkdir -p internal/webui/dist/assets
cp web/index.html internal/webui/dist/index.html
cat web/src/demo.ts web/package-lock.json >internal/webui/dist/assets/app.js
`)
	write(t, filepath.Join(repo, "helpers/node"), "#!/bin/bash\nif [[ $1 == --version ]];then echo node-1;else echo \"SQUEEZE $1\";touch internal/webui/dist/assets/app.js.br;fi\n")
	write(t, filepath.Join(repo, "helpers/go"), `#!/bin/bash
set -eu
case "$*" in
  'env GOOS') echo darwin; exit ;;
  'env GOARCH') echo arm64; exit ;;
esac
[[ $1 == build && $4 == -o ]]
echo "GO-BUILD"
test ! -f internal/webui/dist/stale
cmp web/index.html internal/webui/dist/index.html
cat web/src/demo.ts web/package-lock.json | cmp - internal/webui/dist/assets/app.js
printf '#!/bin/bash\necho test-version %s\n' "$(ls internal/webui/dist/assets | xargs)" >"$5"
chmod +x "$5"
`)
	init := `set -eu
mkdir -p .alex-test cmd internal/webui/dist web/{src,scripts} scripts tests/{checks,e2e,fixtures,scenarios} evals .github
touch internal/webui/dist/stale scripts/ldflags.sh go.mod go.sum Makefile .golangci.yml tests/linux.sh tests/ux/{hub-costs.json,browser-costs.json,browser-inventory.js,offline-vars.txt}
touch web/{index.html,package.json,package-lock.json,tsconfig.json,vite.config.ts,lingui.config.ts,words.mjs,squeeze.mjs}
echo demo > web/index.html
echo first > web/src/demo.ts
echo check > web/scripts/look.test.mjs
`
	if out, code := bash(t, repo, init); code != 0 {
		t.Fatal(out)
	}
	check := func(before, flag string, wantBuild bool, code int) {
		t.Helper()
		out, got := bash(t, repo, `set -eu
export PATH="$PWD/helpers:$PATH"
unset CI GITHUB_ACTIONS ALEX_REBUILD_WEB ALEX_KEEP_TEST_BUILD
`+before+"\n"+`bash tests/ux/build.sh "$(mktemp -d "$PWD/run.XXXXXXXX")" `+flag)
		if got != code || strings.Contains(out, "VITE") != wantBuild || strings.Contains(out, "INSTALL") != wantBuild ||
			strings.Contains(out, "GO-BUILD") != (code == 0) || strings.Contains(out, "SQUEEZE") {
			t.Fatalf("%s want build=%v exit=%d got %d %s", before, wantBuild, code, got, out)
		}
	}
	const quick = "--quick-web"
	check(":", quick, true, 0)
	check("touch tests/ux/new.spec.js; echo backend > internal/file.go", quick, false, 0)
	check("echo edited > web/src/demo.ts", quick, true, 0)
	check("echo stricter > web/scripts/look.test.mjs", quick, true, 0)
	check("echo lock > web/package-lock.json", quick, true, 0)
	check("echo title > web/index.html", quick, true, 0)
	check("echo setting > web/vite.config.ts", quick, true, 0)
	check(":", quick, false, 0)
	check("export VITE_ENV=other", quick, true, 0)
	check("export VITE_ENV=other", quick, false, 0)
	check("echo invalid > .alex-test/quick-web.zip", quick, true, 0)
	check(`python3 - <<'PYTHON'
from zipfile import ZipFile
path='.alex-test/quick-web.zip'
with ZipFile(path) as f: comment=f.comment
with ZipFile(path,"w") as f:
    f.comment=comment
    f.writestr("index.html","incorrect")
    f.writestr("assets/app.js","changed")
PYTHON`, quick, true, 0)
	check(":", quick, false, 0)
	check("export ALEX_REBUILD_WEB=1", quick, true, 0)
	check("export CI=true", quick, true, 0)
	check(":", "", true, 0)
	check("touch web/src/broken", quick, true, 13)
	check("rm web/src/broken", quick, false, 0)
	if out, code := bash(t, repo, `set -eu
export PATH="$PWD/helpers:$PATH" ALEX_KEEP_TEST_BUILD=1
scratch=$(mktemp -d "$PWD/run.XXXXXXXX")
bash tests/ux/build.sh "$scratch" --quick-web
test ! -e "$scratch/bin/releases"
test -x "$scratch/bin/alex"
for variant in darwin-amd64 linux-arm64 linux-amd64; do
  test -x "$scratch/platform-releases/alex-$variant"
done
# The same programs, but once the pages have started on the one for this computer.
later=$(mktemp -d "$PWD/run.XXXXXXXX")
ALEX_KEEP_TEST_BUILD=0 bash tests/ux/build.sh "$later" --quick-web
test ! -e "$later/platform-releases"
bash tests/ux/build.sh "$later" --platforms
diff <(ls "$scratch/platform-releases") <(ls "$later/platform-releases")
`); code != 0 || strings.Count(out, "SQUEEZE web/squeeze.mjs\nGO-BUILD") != 1 {
		t.Fatal(out)
	}
	// The focused run a release goes by builds the program in its own way. What it keeps is what goes live.
	for _, file := range []string{"fast.py", "evidence.py"} {
		write(t, filepath.Join(repo, "tests/ux", file), read(t, "../ux", file))
	}
	write(t, filepath.Join(repo, "tests/ux/a.spec.js"), "")
	write(t, filepath.Join(repo, "docs/design/prototypes/managed.html"), "")
	write(t, filepath.Join(repo, "internal/decide/cases.json"), "")
	if out, code := bash(t, repo, `export PATH="$PWD/helpers:$PATH" ALEX_KEEP_TEST_BUILD=1 UX_SPECS=a GITHUB_ACTIONS=
python3 -B tests/ux/fast.py
.alex-test/fast-*/alex`); code != 0 || !strings.HasSuffix(out, "test-version app.js app.js.br\n") {
		t.Errorf("the program a focused run keeps lacks the compressed first load: %d\n%s", code, out)
	}
	// The build runs the checks of web/scripts, and an unchanged page has passed them. Nothing else runs them.
	if !strings.Contains(read(t, "../../web/package.json"), `"build": "npm test && `) {
		t.Error("the page is built without npm test")
	}
}
