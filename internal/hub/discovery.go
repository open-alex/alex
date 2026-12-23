package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/open-alex/alex/internal/capability"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

func (h *Hub) discoverCapability(ctx context.Context, node domain.NodeID, kind, pick string) (capability.Result, error) {
	var result capability.Result
	invalid := say.Errorf("设备不可用或配置已变化，请重新扫描")
	if node == "" || !h.nodes.IsOnline(node) || (kind != "mcp" && kind != "hooks") {
		return result, invalid
	}
	b, e := h.nodes.callRPC(ctx, node, capability.Method, capability.Query{Kind: kind, Pick: pick}, 10*time.Second)
	if errors.Is(e, errOldDevice) {
		return result, e
	}
	if e != nil || json.Unmarshal(b, &result) != nil || len(result.Items) > 128 {
		return result, invalid
	}
	if pick != "" && (len(result.Items) != 1 || result.Items[0].ID != pick || result.Items[0].Reason != "") {
		return result, invalid
	}
	return result, nil
}

func (h *Hub) discoverySettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, say.T("只支持主动扫描"), http.StatusMethodNotAllowed)
		return
	}
	var q struct {
		Node domain.NodeID
		Kind string
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	dec.DisallowUnknownFields()
	if dec.Decode(&q) != nil {
		http.Error(w, say.T("请选择设备和类别"), 400)
		return
	}
	result, e := h.discoverCapability(r.Context(), q.Node, q.Kind, "")
	if e != nil {
		http.Error(w, e.Error(), http.StatusConflict)
		return
	}
	result.Ref = nil
	result.Spec = nil
	writeJSON(w, 200, result)
}
