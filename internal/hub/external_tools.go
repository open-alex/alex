package hub

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/open-alex/alex/internal/connector"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func (a connectorArgs) validID() bool {
	if a.Direct {
		return a.RequestID == ""
	}
	return a.RequestID != "" && len(a.RequestID) <= 96
}

func (v connections) authorized(a connectorArgs) bool {
	c := v.Items[a.Service]
	t := c.tool(a.Tool)
	return !c.Paused && t != nil && c.Allowed[a.Tool] && a.Digest == v.pin(c, t)
}

// Native and legacy calls use the same envelope. No annotation or argument
// supplied by the client can substitute for the owner's decision.
func extensionPolicy(ctx context.Context, h *Hub, raw json.RawMessage) protocol.ToolAction {
	var a connectorArgs
	if h == nil || len(raw) > 32768 || scrub(string(raw)) != string(raw) || json.Unmarshal(raw, &a) != nil || !a.validID() {
		return protocol.ActionDeny
	}
	if strings.HasPrefix(a.Service, "plugin:") && !a.Direct {
		return protocol.ActionAsk
	}
	v, err := h.connections(ctx)
	if err != nil || !v.authorized(a) {
		return protocol.ActionDeny
	}
	if v.Items[a.Service].Reads[a.Tool] {
		return protocol.ActionAllow
	}
	return protocol.ActionAsk
}

// An app-server can survive a turn. Change its catalog when the grants change.
func externalRevision(ctx context.Context, h *Hub, harness domain.HarnessKind, owner bool) int {
	if !owner || harness != domain.HarnessCC && harness != domain.HarnessCodex {
		return 0
	}
	if v, err := h.connections(ctx); err == nil {
		for _, c := range v.Items {
			if !c.Paused && len(c.Allowed) > 0 {
				return v.Revision
			}
		}
	}
	return 0
}

// A change detected on the device also retires the stale preview. A newer
// review on the page wins the revision check.
func (v connections) invoke(ctx context.Context, h *Hub, c connection, t *connector.Tool, args map[string]any) connector.Result {
	r := h.runConnector(ctx, c.Node, connector.Request{Ref: c.Ref, Tool: t.Name, Digest: t.Digest, Args: args})
	if r.Changed {
		_, _ = h.changeConnection(ctx, connectionAction{Revision: v.Revision, Action: "revoke", Name: c.Ref.Name, Tool: t.Name, definitionChanged: true})
	}
	return r
}

// Record only what was sent to the tool, never the pin, receipt or result.
// Decode first so escaped strings get the same masking as plain ones. Refused
// calls have untrusted names too, and have not necessarily passed validation.
func externalAudit(raw json.RawMessage) (target, input string) {
	var call struct {
		Service, Tool string
		Arguments     any
	}
	if json.Unmarshal(raw, &call) != nil {
		return "", ""
	}
	target = protocol.MaskText(scrub(call.Service+"/"+call.Tool), 512)
	if call.Arguments == nil {
		return target, "{}"
	}
	args, err := json.Marshal(call.Arguments)
	if err != nil {
		return target, ""
	}
	return target, protocol.MaskText(scrub(string(args)), 4096)
}
