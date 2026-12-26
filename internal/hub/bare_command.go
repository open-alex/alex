package hub

import (
	"path"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"

	"github.com/open-alex/alex/internal/domain"
)

// bareCommand is what was run without the shell that an executor starts for every
// step, as in `/bin/zsh -lc 'go test ./...'`. Of a phone's line the shell took up
// half. Anything else is returned as it is.
func bareCommand(raw string) string {
	file, err := syntax.NewParser().Parse(strings.NewReader(raw), "")
	if err != nil || len(file.Stmts) != 1 || len(file.Stmts[0].Redirs) > 0 {
		return raw
	}
	st := file.Stmts[0]
	call, ok := st.Cmd.(*syntax.CallExpr)
	if !ok || st.Negated || st.Background || st.Coprocess || st.Disown || len(call.Assigns) > 0 || len(call.Args) != 3 || !slices.Contains([]string{"sh", "bash", "zsh"}, path.Base(call.Args[0].Lit())) || !slices.Contains([]string{"-c", "-lc"}, call.Args[1].Lit()) {
		return raw
	}
	plain := true
	syntax.Walk(call.Args[2], func(n syntax.Node) bool {
		switch n.(type) {
		case nil, *syntax.Word, *syntax.Lit, *syntax.SglQuoted, *syntax.DblQuoted:
		default: // the outer shell would have put something in here
			plain = false
		}
		return plain
	})
	if !plain {
		return raw
	}
	if text, err := expand.Literal(nil, call.Args[2]); err == nil && strings.TrimSpace(text) != "" {
		return strings.TrimSpace(text)
	}
	return raw
}

func bareStep(run domain.ToolRun) domain.ToolRun {
	if run.Kind == "command" {
		run.Target, run.InputPreview = bareCommand(run.Target), bareCommand(run.InputPreview)
	}
	return run
}
