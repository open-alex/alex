package hub

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
)

// A hostChoice is a refusal before recording a turn. The draft and its original
// message ID remain with the caller. Choosing a host submits a normal request,
// so permissions, inventory and availability are checked again under the lock.
type hostChoice struct {
	Reason  string             `json:"reason"`
	Current string             `json:"current"`
	Harness domain.HarnessKind `json:"harness"`
	Model   string             `json:"model,omitempty"`
	Effort  string             `json:"effort,omitempty"`
	Hosts   []hostOption       `json:"hosts"`
}
type hostOption struct {
	Node string `json:"node"`
	// Empty means there is no matching checkout. "." means no project.
	Dir string `json:"dir"`
}

func (c *hostChoice) Error() string {
	var names []string
	for _, o := range c.Hosts {
		dir := o.Dir
		switch dir {
		case "":
			dir = say.T("另选目录或不带项目")
		case ".":
			dir = say.T("不带项目")
		}
		names = append(names, o.Node+" · "+dir)
	}
	if len(names) == 0 {
		return c.Reason + say.T(" 目前没有可选设备，请稍后再试。")
	}
	return c.Reason + say.T(" 请选设备：%s。换机会新开会话，带上摘要，不会复制本地文件。", strings.Join(names, say.T("、")))
}

func sendFailure(w http.ResponseWriter, r *http.Request, h *Hub, err error) {
	var c *hostChoice
	if errors.As(err, &c) && r.Header.Get("X-Alex-Web") == "1" && h.ownerWorkspace(r) {
		writeJSON(w, http.StatusConflict, c)
		return
	}
	http.Error(w, notSent(h, r, err), notTaken(err))
}

func hostFits(ctx context.Context, h *Hub, req SendRequest, id domain.NodeID) error {
	n, err := h.nodes.SelectNode(ctx, id, req.Harness, req.Labels, nil)
	if err != nil {
		return err
	}
	if err = notThere(n, req.Harness, req.PermissionMode); err != nil {
		return err
	}
	if req.Tier != "" {
		_, _, _, err = h.resolveTierModel(ctx, req.Tier, string(id), req.Harness, modelPick{req.Model, req.Effort}, req.Labels, domain.Session{PermissionMode: req.PermissionMode}, nil)
		return err
	}
	a, err := h.nodes.availability(ctx)
	if err != nil {
		return err
	}
	_, err = a.model(n, req.Harness, req.Model)
	return err
}

func chooseHost(ctx context.Context, h *Hub, req SendRequest, last domain.Session, reason string, only ...domain.NodeID) error {
	current := nameOfDevice(ctx, h, last.NodeID)
	req.Harness = cmp.Or(req.Harness, last.Harness)
	choice := &hostChoice{Reason: reason + say.T(" 当前仍在 %s。", current), Current: current, Harness: req.Harness, Model: req.Model, Effort: req.Effort, Hosts: []hostOption{}}
	nodes, err := h.store.ListNodes(ctx)
	if err != nil {
		return err
	}
	for _, n := range nodes {
		if (len(only) > 0 && !slices.Contains(only, n.ID)) || hostFits(ctx, h, req, n.ID) != nil {
			continue
		}
		dir := cmp.Or(req.CWD, last.CWD, ".")
		if n.ID != last.NodeID && given(dir) != "" {
			at, _, err := checkoutOn(ctx, h, last, dir, n.ID)
			if err != nil {
				return err
			}
			dir = at.dir
		}
		choice.Hosts = append(choice.Hosts, hostOption{n.Name, dir})
	}
	return choice
}

// Changing an executor never authorizes a change of device. A repeated device
// from an old page counts as the original one, not a constraint on alternatives.
func whereItRuns(ctx context.Context, h *Hub, req *SendRequest, last domain.Session) error {
	to := nodeNamed(ctx, h, req.NodeName)
	if req.PickedNode && to != "" && !anyOf(req.Nodes).has(to) {
		return chooseHost(ctx, h, *req, last, say.T("所选设备与消息里指定的执行设备不同。"), append(slices.Clone(req.Nodes), to)...)
	}
	if req.PickedNode && to != "" {
		req.Nodes = []domain.NodeID{to}
	}
	switching := req.Harness != "" && req.Harness != last.Harness
	checking := req.PickedNode && to != "" && (to != last.NodeID || req.ConfirmedHost) && req.Tier == ""
	if (!switching && !checking) || req.switchedFrom != "" || req.firing != nil {
		return nil
	}
	if to == "" {
		to = last.NodeID
	}
	want := *req
	want.Harness = cmp.Or(want.Harness, last.Harness)
	if _, err := selectNow(ctx, h, to, want.Harness, want.Labels, nil); err != nil || hostFits(ctx, h, want, to) != nil {
		return chooseHost(ctx, h, want, last, say.T("%s 现在不能用 %s 执行这一轮。", nameOfDevice(ctx, h, to), feishu.FriendlyHarnessName(string(want.Harness))))
	}
	req.NodeName = string(to)
	return nil
}
