package hub

import (
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestAStepSaysWhatWasRun(t *testing.T) {
	for raw, want := range map[string]string{
		`/bin/zsh -lc 'go test ./cmd/ledger -run Month -count=1'`: `go test ./cmd/ledger -run Month -count=1`,
		`/bin/bash -c ls`: `ls`,
		`/bin/zsh -lc "ls AGENTS.md; grep -n 'top\\|Top' cmd/{main,month_test}.go"`: `ls AGENTS.md; grep -n 'top\|Top' cmd/{main,month_test}.go`,
		`zsh -lc 'printf '"'"'\n'"'"' >> README.md'`:                                `printf '\n' >> README.md`,
		"/bin/zsh -lc \"perl -e 'my \"'$f=\"a\"; print $f'\"'\"":                    `perl -e 'my $f="a"; print $f'`,
		"/bin/zsh -lc 'a=$(wc -l < x)\necho $a'":                                    "a=$(wc -l < x)\necho $a",
		`go test ./...`:                                                             `go test ./...`,
		`/bin/zsh -lc 'ls' && rm x`:                                                 `/bin/zsh -lc 'ls' && rm x`,
		`/bin/zsh -lc 'ls' > out`:                                                   `/bin/zsh -lc 'ls' > out`,
		`/bin/zsh -lc "echo $HOME"`:                                                 `/bin/zsh -lc "echo $HOME"`,
		`/bin/zsh -lc 'cut off in the mid`:                                          `/bin/zsh -lc 'cut off in the mid`,
		`/bin/zsh script.sh -lc`:                                                    `/bin/zsh script.sh -lc`,
		`git commit -m 'run /bin/zsh -lc "x" here'`:                                 `git commit -m 'run /bin/zsh -lc "x" here'`,
	} {
		if got := bareCommand(raw); got != want {
			t.Errorf("%s\n is %s\nnot %s", raw, got, want)
		}
	}
}

func TestThePageGetsTheBareCommand(t *testing.T) {
	const wrapped = `/bin/zsh -lc 'go test ./...'`
	shown := toolRunsShown([]domain.ToolRun{{Kind: "command", Tool: "shell", Target: wrapped, InputPreview: wrapped}, {Kind: "mcp", Tool: "note", Target: "x", InputPreview: wrapped}})
	if shown[0].InputPreview != "go test ./..." || shown[0].Target != "go test ./..." || shown[1].InputPreview != wrapped {
		t.Fatalf("%+v", shown)
	}
}
