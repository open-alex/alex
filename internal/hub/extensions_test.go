package hub

import (
	"github.com/open-alex/alex/internal/extension"
	"testing"
)

func TestExtensionDraftAndDeny(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	spec := extension.Spec{Name: "guard", Event: "PreToolUse", Script: `"deny"`}
	if _, err := manifest(expressionChange{Config: `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"other"}]}]}}`}); err == nil {
		t.Fatal("unsafe hook accepted")
	}
	v, _, e := h.editExpression(ctx, expressionChange{Action: "import", Spec: spec})
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = h.editExpression(ctx, expressionChange{Action: "enable", Revision: v.Revision, Name: spec.Name}); e == nil {
		t.Fatal("enabled before verification")
	}
	if e = h.hooks(ctx, "PreToolUse", "alex_ping"); e != nil {
		t.Fatal("draft blocked tool")
	}
}
