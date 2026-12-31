package hub

import (
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
)

func bareStep(run domain.ToolRun) domain.ToolRun {
	if run.Kind == "command" {
		run.Target, run.InputPreview = feishu.BareCommand(run.Target), feishu.BareCommand(run.InputPreview)
	}
	return run
}
