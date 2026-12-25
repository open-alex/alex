package protocol

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
)

// The sandbox of an executor does not look into what is handed to a server, so a
// path in there is for the policy to refuse.
func TestOutsiderToolsTakeNoPath(t *testing.T) {
	args := json.RawMessage(`{"path":"/w/a.txt","cwd":"/w","command":"cat /w/a.txt"}`)
	var open []string
	for _, tool := range RegisteredMCPTools() {
		for _, domain := range []string{"ext:chat", " ext:chat"} {
			ceiling := ToolPolicyContext{TrustDomain: domain, ChatPersonaAllow: []string{"*"}}
			if EvaluateToolPolicyWithContext(tool.Name, args, []string{"*"}, []string{"/"}, ceiling).Action == ActionAllow && !slices.Contains(open, tool.Name) {
				open = append(open, tool.Name)
				if tool.RequiresScopeCheck {
					t.Errorf("%s takes a path", tool.Name)
				}
			}
		}
	}
	if want := "[alex_im_history alex_im_search alex_kb_links alex_kb_read alex_kb_search alex_ping]"; fmt.Sprint(open) != want {
		t.Errorf("an outsider can call %v", open)
	}
	if got := EvaluateToolPolicyWithContext("alex_read_file_scoped", args, []string{"*"}, []string{"/w"}, ToolPolicyContext{TrustDomain: "owner"}); got.Action != ActionAllow {
		t.Errorf("not even the owner can: %+v", got)
	}
}

func TestMayCall(t *testing.T) {
	if (Boundary{}).MayCall("alex_ping") || (Boundary{Alex: []string{"alex_kb_read"}}).MayCall("alex_kb_write") || !(Boundary{Alex: []string{"*"}}).MayCall("alex_ping") {
		t.Error("a tool that is not named, or none where all are")
	}
}
