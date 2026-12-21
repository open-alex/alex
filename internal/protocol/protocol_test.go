package protocol

import (
	"encoding/json"
	"testing"
)

func TestEvaluateToolPolicyDefaultDenyAndScope(t *testing.T) {
	dec := EvaluateToolPolicy("unregistered_evil_tool", json.RawMessage(`{}`), []string{"*"}, []string{"/tmp/proj"})
	if dec.Action != ActionDeny {
		t.Fatalf("expected unknown tool deny, got %+v", dec)
	}

	dec = EvaluateToolPolicy("alex_read_file_scoped", json.RawMessage(`{"path":"/etc/passwd"}`), []string{"*"}, []string{"/tmp/proj"})
	if dec.Action != ActionDeny {
		t.Fatalf("expected out-of-scope path deny, got %+v", dec)
	}

	dec = EvaluateToolPolicy("alex_read_file_scoped", json.RawMessage(`{"path":"/tmp/proj/../../etc/passwd"}`), []string{"*"}, []string{"/tmp/proj"})
	if dec.Action != ActionDeny {
		t.Fatalf("expected path traversal deny, got %+v", dec)
	}

	dec = EvaluateToolPolicy("alex_read_file_scoped", json.RawMessage(`{"path":"/tmp/proj/main.go"}`), []string{"read"}, []string{"/tmp/proj"})
	if dec.Action != ActionAllow {
		t.Fatalf("expected in-scope read allow, got %+v", dec)
	}

	dec = EvaluateToolPolicy("alex_secret_use", json.RawMessage(`{"name":"gh"}`), []string{"read"}, nil)
	if dec.Action != ActionDeny {
		t.Fatalf("expected read-only persona denied admin tool, got %+v", dec)
	}

	dec = EvaluateToolPolicy("alex_secret_use", json.RawMessage(`{"name":"gh"}`), []string{"*"}, nil)
	if dec.Action != ActionAsk {
		t.Fatalf("expected secret_use with admin permission to ask, got %+v", dec)
	}
}

func TestToolsManifestHashStable(t *testing.T) {
	h1 := ToolsManifestHash()
	h2 := ToolsManifestHash()
	if h1 == "" || h1 != h2 {
		t.Fatalf("tools manifest hash not stable: %q vs %q", h1, h2)
	}
}
