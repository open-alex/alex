package hub

import (
	"encoding/json"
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

func TestHookOriginAfterRollback(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	spec := extension.Spec{Name: "audit", Event: "Stop", Script: `"pass"`}
	s := installedExpression{Spec: spec, Origin: "Claude Code · settings.json", ScanID: "scan-id", Node: "demo"}
	b, err := json.Marshal(expressions{Items: map[string]installedExpression{"audit": s}})
	if err != nil {
		t.Fatal(err)
	}
	if err = h.store.SetSystemState(ctx, extensionsKey, string(b)); err != nil {
		t.Fatal(err)
	}
	spec.Script = "text.strip()"
	v, _, err := h.editExpression(ctx, expressionChange{Action: "import", Spec: spec})
	if err != nil || v.Items["audit"].ScanID != "" {
		t.Fatal("manual update inherited source", err)
	}
	v, _, err = h.editExpression(ctx, expressionChange{Action: "rollback", Name: "audit", Revision: v.Revision, Version: 1})
	item := v.Items["audit"]
	if err != nil || item.Origin != s.Origin || item.ScanID != s.ScanID || item.Node != s.Node || item.Verified || item.Enabled {
		t.Fatal("rollback lost source or enabled a draft", err)
	}
}
