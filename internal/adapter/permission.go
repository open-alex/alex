package adapter

import (
	"cmp"
	"encoding/json"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// What a program was asked to work with is not always what it works with: Claude
// has no auto mode with some models, and Codex may be set up without its own
// reviewer. The functions here read what each of them reports. An empty answer
// means that the tier does not decide there, as with Claude on a device under a grant.

func claudeSays(native any, granted bool) domain.PermissionMode {
	if granted {
		return ""
	}
	switch native {
	case "bypassPermissions":
		return domain.PermBypass
	case "auto":
		return domain.PermAuto
	case "plan":
		return domain.PermPlan
	}
	return domain.PermDefault
}

// codexSays reads the answer to thread/start and thread/resume.
func codexSays(res map[string]any, req protocol.AdapterStartRequest) domain.PermissionMode {
	asked := NormalizePermissionMode(req.PermissionMode)
	if req.Grant != nil {
		if asked == domain.PermAuto && res["approvalsReviewer"] == "auto_review" {
			return asked
		}
		return ""
	}
	sandbox, _ := res["sandbox"].(map[string]any)
	switch {
	case asked == domain.PermAuto && res["approvalsReviewer"] != "auto_review",
		asked == domain.PermBypass && (sandbox["type"] != "dangerFullAccess" || res["approvalPolicy"] != "never"):
		return domain.PermDefault
	}
	return asked
}

// settle holds a turn to what Codex said when it was opened, which may have been for
// another tier, and returns what to report. Under a grant the directories are the
// limit in every tier. Only for what lies outside of them is there a reviewer, and
// where Codex has not said that it reviews itself, it is the owner.
func settle(said domain.PermissionMode, req *protocol.AdapterStartRequest) domain.PermissionMode {
	if said != "" {
		said = domain.Narrower(said, req.PermissionMode)
		req.PermissionMode = said
	}
	if req.Grant != nil && said != domain.PermAuto {
		if said = ""; NormalizePermissionMode(req.PermissionMode) == domain.PermAuto {
			req.PermissionMode = domain.PermDefault
		}
	}
	return said
}

// agySays can only tell full access from the rest: agy reports the same for
// auto as without a mode.
func agySays(native, asked domain.PermissionMode) domain.PermissionMode {
	if asked = NormalizePermissionMode(asked); asked == domain.PermBypass {
		switch native {
		case "":
			return ""
		case "always-proceed":
			return domain.PermBypass
		default:
			return domain.PermDefault
		}
	}
	return asked
}

// claudeDenial is what Claude adds to the result of a step that its auto mode
// did not let through. The words around the reason are meant for the model.
type claudeDenial struct {
	ID    string `json:"id"`
	Kind  string `json:"non_execution_kind"`
	Words struct {
		Lead   string `json:"lead"`
		Advice string `json:"advice"`
	} `json:"denial_words"`
}

// autoUnavailable is a step that nobody has judged.
const autoUnavailable = "automode-unavailable"

func claudeBlocked(meta any) map[string]*claudeDenial {
	raw, _ := json.Marshal(meta)
	var list []claudeDenial
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	blocked := map[string]*claudeDenial{}
	for i, d := range list {
		if strings.HasPrefix(d.Kind, "automode-") {
			blocked[d.ID] = &list[i]
		}
	}
	return blocked
}

func (d claudeDenial) reason(said string) string {
	if d.Kind != "automode-blocked" {
		return say.T("Claude 没能判断这一步安不安全，所以没有执行")
	}
	said = strings.TrimPrefix(said, d.Words.Lead)
	if d.Words.Advice != "" {
		said, _, _ = strings.Cut(said, d.Words.Advice)
	}
	said = strings.TrimSpace(said)
	if strings.HasSuffix(said, "..") {
		said = strings.TrimRight(said, ".") + "."
	}
	return said
}

// codexRefusals keeps by item why the reviewer in Codex said no. The item itself
// is only reported as declined, which would read as if the owner had refused.
type codexRefusals map[string]string

// review takes in the end of a review. What concerns only a part of a running
// command, such as one connection of it, has no item of its own and is returned.
func (r codexRefusals) review(sid domain.SessionID, params map[string]any) *protocol.AdapterEvent {
	raw, _ := json.Marshal(params)
	var p struct {
		ReviewID string `json:"reviewId"`
		Item     string `json:"targetItemId"`
		Review   struct {
			Status    string `json:"status"`
			Rationale string `json:"rationale"`
		} `json:"review"`
		Action struct {
			Type    string   `json:"type"`
			Command string   `json:"command"`
			Program string   `json:"program"`
			Argv    []string `json:"argv"`
			Target  string   `json:"target"`
			Host    string   `json:"host"`
			Reason  string   `json:"reason"`
		} `json:"action"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Review.Status != "denied" && p.Review.Status != "timedOut" {
		return nil
	}
	why := cmp.Or(strings.TrimSpace(p.Review.Rationale), say.T("Codex 没有给出理由"))
	if p.Review.Status == "timedOut" {
		why = say.T("Codex 没能及时判断这一步，所以没有执行")
	}
	switch a := p.Action; {
	case p.Item != "" && (a.Type == "command" || a.Type == "applyPatch" || a.Type == "mcpToolCall"):
		r[p.Item] = why
		return nil
	default:
		target := cmp.Or(a.Command, strings.Join(a.Argv, " "), a.Program, a.Target, a.Host, a.Reason)
		return &protocol.AdapterEvent{SessionID: sid, Kind: "tool_completed", ToolCallID: p.ReviewID, ToolKind: "command", ToolName: "shell",
			ToolTarget: target, ToolInput: target, ToolOutput: why, ToolStatus: "blocked"}
	}
}

// end marks a step as blocked that the reviewer stopped.
func (r codexRefusals) end(ev *protocol.AdapterEvent) {
	if why, ok := r[ev.ToolCallID]; ok && ev.Kind == "tool_completed" && ev.ToolStatus != "ok" {
		ev.ToolStatus, ev.ToolOutput = "blocked", why
	}
}
