package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// These are the owner's exclusions, across all devices. Unlike refusedModels
// they survive a new catalog, a successful turn and the last circuit-breaker pass.
// Keep the original tiers, defaults and catalogs intact so removal is reversible.
const availabilityKey = "model_availability"

type availability struct {
	Harnesses []string          `json:"disabled_harnesses"`
	Models    []domain.ModelRef `json:"disabled_models"`
}

func harnessID(name string) string {
	switch id := strings.ToLower(strings.TrimSpace(name)); id {
	case "claude":
		return "cc"
	case "antigravity":
		return "agy"
	default:
		return id
	}
}

func (a availability) empty() bool { return len(a.Harnesses) == 0 && len(a.Models) == 0 }

func (a availability) normalized() (availability, error) {
	bad := say.Errorf("请提供完整的执行器和模型移除清单")
	if a.Harnesses == nil || a.Models == nil {
		return availability{}, bad // an incomplete edit must not silently restore anything
	}
	valid := func(id string) bool {
		return id != "" && !strings.EqualFold(id, "auto") && !strings.EqualFold(id, "default") && !strings.ContainsFunc(id, unicode.IsControl)
	}
	out := availability{Harnesses: []string{}, Models: []domain.ModelRef{}}
	for _, name := range a.Harnesses {
		id := harnessID(name)
		if !valid(id) || strings.ContainsFunc(id, unicode.IsSpace) {
			return availability{}, bad
		}
		if !slices.Contains(out.Harnesses, id) {
			out.Harnesses = append(out.Harnesses, id)
		}
	}
	seen := map[domain.ModelRef]bool{}
	for _, m := range a.Models {
		m.Harness, m.Model = harnessID(m.Harness), strings.TrimSpace(m.Model)
		if !valid(m.Harness) || strings.ContainsFunc(m.Harness, unicode.IsSpace) || !valid(m.Model) {
			return availability{}, bad
		}
		key := domain.ModelRef{Harness: m.Harness, Model: strings.ToLower(m.Model)}
		if !seen[key] {
			out.Models = append(out.Models, m)
			seen[key] = true
		}
	}
	return out, nil
}

func (nh *NodeHub) availability(ctx context.Context) (availability, error) {
	raw, err := nh.store.GetSystemState(ctx, availabilityKey)
	if errors.Is(err, sql.ErrNoRows) {
		return availability{Harnesses: []string{}, Models: []domain.ModelRef{}}, nil
	}
	var a availability
	if err != nil || json.Unmarshal([]byte(raw), &a) != nil || a.Harnesses == nil || a.Models == nil {
		return availability{}, say.Errorf("读不到移除清单，暂时不能选择执行器。请在模型页重新保存")
	}
	return a.normalized()
}

// A PATCH names one item. Missing model means the whole executor. An
// explicit null or empty model must never restore an entire executor.
func readAvailabilityChange(r *http.Request) (availability, *bool, error) {
	var list availability
	var edit struct {
		Harness string          `json:"harness"`
		Model   json.RawMessage `json:"model"`
		Restore *bool           `json:"restore"`
	}
	var body any = &list
	if r.Method == http.MethodPatch {
		body = &edit
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(body) != nil || dec.Decode(new(any)) != io.EOF {
		return availability{}, nil, errors.New("invalid json")
	}
	if r.Method == http.MethodPatch {
		if edit.Restore == nil {
			return availability{}, nil, errors.New("restore must be a boolean")
		}
		list = availability{Harnesses: []string{}, Models: []domain.ModelRef{}}
		if edit.Model == nil {
			list.Harnesses = append(list.Harnesses, edit.Harness)
		} else {
			var model string
			if err := json.Unmarshal(edit.Model, &model); err != nil {
				return availability{}, nil, errors.New("invalid model")
			}
			list.Models = append(list.Models, domain.ModelRef{Harness: edit.Harness, Model: model})
		}
	}
	list, err := list.normalized()
	return list, edit.Restore, err
}

// PUT replaces the list. PATCH starts with the last committed list, under
// the same lock used to check requests on their way to a device.
func (h *Hub) saveAvailability(ctx context.Context, list availability, restore *bool) (availability, error) {
	h.nodes.availabilityMu.Lock()
	defer h.nodes.availabilityMu.Unlock()
	if restore != nil {
		current, err := h.nodes.availability(ctx)
		if err != nil {
			return availability{}, err
		}
		if !*restore {
			current.Harnesses = append(current.Harnesses, list.Harnesses...)
			current.Models = append(current.Models, list.Models...)
			if current, err = current.normalized(); err != nil {
				return availability{}, err
			}
		} else if len(list.Harnesses) > 0 {
			current.Harnesses = slices.DeleteFunc(current.Harnesses, func(id string) bool { return id == list.Harnesses[0] })
		} else {
			target := list.Models[0]
			current.Models = slices.DeleteFunc(current.Models, func(m domain.ModelRef) bool {
				return m.Harness == target.Harness && strings.EqualFold(m.Model, target.Model)
			})
		}
		list = current
	}
	raw, _ := json.Marshal(list)
	if err := h.store.SetSystemState(ctx, availabilityKey, string(raw)); err != nil {
		return availability{}, err
	}
	saved, err := h.nodes.availability(context.WithoutCancel(ctx))
	if err == nil {
		h.bus.Publish("availability.updated", saved)
	}
	return saved, err
}

func availabilityHandler(h *Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var a availability
		var err error
		switch r.Method {
		case http.MethodGet:
			a, err = h.nodes.availability(r.Context())
		case http.MethodPut, http.MethodPatch:
			list, restore, invalid := readAvailabilityChange(r)
			if invalid != nil {
				http.Error(w, invalid.Error(), http.StatusBadRequest)
				return
			}
			a, err = h.saveAvailability(r.Context(), list, restore)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, a)
	}
}

func (a availability) removed(kind domain.HarnessKind) bool {
	return slices.Contains(a.Harnesses, harnessID(string(kind)))
}

func (a availability) restricted(kind domain.HarnessKind) bool {
	id := harnessID(string(kind))
	return slices.ContainsFunc(a.Models, func(m domain.ModelRef) bool { return m.Harness == id })
}

// catalogOf is what an executor on a device told of its models.
func catalogOf(n domain.Node, kind domain.HarnessKind) (catalog domain.HarnessCatalog) {
	for _, on := range n.Harnesses {
		if on.Harness == kind {
			data, _ := json.Marshal(on.Capabilities["catalog"])
			_ = json.Unmarshal(data, &catalog)
			break
		}
	}
	return catalog
}

// catalogDefault is the default of this particular executor on this device.
// Selecting the first listed model could override an explicit choice.
func catalogDefault(n domain.Node, kind domain.HarnessKind) string {
	catalog := catalogOf(n, kind)
	if id := strings.TrimSpace(catalog.DefaultModel); id != "" {
		return id
	}
	for _, m := range catalog.Models {
		if m.IsDefault {
			return strings.TrimSpace(m.ID)
		}
	}
	return ""
}

// effortOn is the effort a turn runs at on that device. Ultra goes only to a
// model of Codex that is listed there with it. Any other would refuse the turn.
func effortOn(n domain.Node, kind domain.HarnessKind, model, raw string) string {
	effort := canonicalEffort(raw)
	if effort != "ultra" {
		return effort
	}
	if implicitModel(kind, model) {
		model = catalogDefault(n, kind)
	}
	model = nameOn(n, kind, model)
	if kind == domain.HarnessCodex && slices.ContainsFunc(catalogOf(n, kind).Models, func(m domain.ModelOption) bool {
		return strings.EqualFold(m.ID, strings.TrimSpace(model)) && slices.Contains(m.SupportedEfforts, effort)
	}) {
		return effort
	}
	return "max"
}

// Pi's fallback catalog names a placeholder. The adapter omits --model
// for pi-default, so it cannot establish which model the CLI will use.
func implicitModel(kind domain.HarnessKind, model string) bool {
	model = strings.TrimSpace(model)
	return model == "" || strings.EqualFold(model, "default") || strings.EqualFold(model, "auto") ||
		kind == domain.HarnessPi && strings.EqualFold(model, "pi-default")
}

// model returns the exact choice to send, by its name on that device. Once a model was
// excluded the CLI cannot choose for itself: pin the reported default or ask for a model.
func (a availability) model(n domain.Node, kind domain.HarnessKind, model string) (string, error) {
	picked := strings.TrimSpace(model)
	model = nameOn(n, kind, model)
	if a.empty() {
		return model, nil
	}
	id := harnessID(string(kind))
	if a.removed(kind) {
		return "", feishu.RefusalError(say.T("已移除执行器 %s。请换一个执行器，或在模型页恢复", feishu.FriendlyHarnessName(id)))
	}
	if !a.restricted(kind) {
		return model, nil
	}
	model = strings.TrimSpace(model)
	useDefault := implicitModel(kind, model)
	if useDefault {
		model = catalogDefault(n, kind)
	}
	for _, m := range a.Models {
		removedDefault := useDefault && kind == domain.HarnessPi && strings.EqualFold(m.Model, "pi-default")
		if m.Harness == id && (removedDefault || strings.EqualFold(m.Model, model) || picked != "" && strings.EqualFold(m.Model, picked)) {
			return "", feishu.RefusalError(say.T("已移除 %s 的模型 %s。请换一个模型，或在模型页恢复", feishu.FriendlyHarnessName(id), m.Model))
		}
	}
	if implicitModel(kind, model) {
		return "", feishu.RefusalError(say.T("无法确认 %s 的默认模型是否可用。请手动选择模型", feishu.FriendlyHarnessName(id)))
	}
	return model, nil
}

func (a availability) allows(n domain.Node, c domain.ModelCandidate) bool {
	_, err := a.model(n, c.Harness, c.Model)
	return err == nil
}

// Check the final outgoing request, including retries, queued turns, single
// questions and group replies. Serialize the write (not the reply) with a save.
func (nh *NodeHub) sendChecked(ctx context.Context, nc *nodeConn, id, method string, params any) error {
	switch method {
	case protocol.MethodDispatchCommand, protocol.MethodAskOnce, protocol.MethodAnswerOutsider, protocol.MethodSteerTurn:
		nh.availabilityMu.RLock()
		defer nh.availabilityMu.RUnlock()
		a, err := nh.availability(ctx)
		if err != nil {
			return err
		}
		if !a.empty() {
			resolve := func(kind domain.HarnessKind, model string) (string, error) {
				var n domain.Node
				if a.restricted(kind) && implicitModel(kind, model) {
					n, err = nh.store.GetNode(ctx, nc.nodeID)
					if err != nil {
						return "", err
					}
				}
				return a.model(n, kind, model)
			}
			switch p := params.(type) {
			case protocol.DispatchCommandParams:
				p.Model, err = resolve(p.Harness, p.Model)
				params = p
			case protocol.AskOnceParams:
				p.Model, err = resolve(p.Harness, p.Model)
				params = p
			case protocol.OutsiderParams:
				p.Turn.Model, err = resolve(p.Turn.Harness, p.Turn.Model)
				params = p
			case protocol.SteerTurnParams:
				s, e := nh.store.GetSession(ctx, p.SessionID)
				if e != nil {
					return e
				}
				// A turn already running with an unspecified model may have
				// started before the current catalog was reported. Steering
				// cannot pin a new model on that process.
				_, err = a.model(domain.Node{}, s.Harness, s.Model)
			default:
				return errOldDevice
			}
			if err != nil {
				return err
			}
		}
	}
	var data json.RawMessage
	if params != nil {
		var err error
		if data, err = json.Marshal(params); err != nil {
			return err
		}
	}
	return nc.send(ctx, protocol.WireMessage{ID: id, Method: method, Params: data})
}

// eligibleHere is for an automatic choice only. Keep the full device record
// for checks of its access grants and for the list the owner can restore.
func (a availability) eligibleHere(n domain.Node, model string) []domain.NodeHarness {
	if a.empty() {
		return n.Harnesses
	}
	return slices.DeleteFunc(slices.Clone(n.Harnesses), func(on domain.NodeHarness) bool {
		_, err := a.model(n, on.Harness, model)
		return err != nil
	})
}

// whereAvailable leaves the choice of device to the usual placement rules
// within the set that can run the requested model. An explicit choice stays put.
func (a availability) whereAvailable(ctx context.Context, h *Hub, among spots, kind domain.HarnessKind, model string) (spots, error) {
	if a.empty() {
		return among, nil
	}
	if kind != "" && (!a.restricted(kind) || !implicitModel(kind, model) || a.removed(kind)) {
		_, err := a.model(domain.Node{}, kind, model)
		return among, err
	}
	nodes, err := h.nodes.byLoad(ctx)
	if err != nil {
		return nil, err
	}
	left := spots{}
	var why error
	for _, n := range nodes {
		if !among.has(n.ID) {
			continue
		}
		for _, on := range n.Harnesses {
			if kind != "" && on.Harness != kind || !IsHarnessReady(n, on.Harness) {
				continue
			}
			if _, err := a.model(n, on.Harness, model); err != nil {
				why = err
				continue
			}
			left[n.ID] = among[n.ID]
			break
		}
	}
	if len(left) == 0 {
		return among, why
	}
	return left, nil
}

// A request to continue must not silently become a switch when the former
// executor is no longer allowed. The owner can still name another one.
func checkContinuation(ctx context.Context, h *Hub, req SendRequest, last domain.Session) error {
	a, err := h.nodes.availability(ctx)
	if err != nil || a.empty() {
		return err
	}
	kind, model := domain.HarnessKind(strings.TrimSpace(string(req.Harness))), strings.TrimSpace(req.Model)
	if kind == "" || strings.EqualFold(string(kind), "auto") {
		if req.Tier != "" {
			return nil
		}
		kind = last.Harness
	}
	if a.removed(kind) {
		_, err = a.model(domain.Node{}, kind, model)
		return err
	}
	if !a.restricted(kind) || req.Tier != "" && model == "" {
		return nil
	}
	if model == "" && kind == last.Harness {
		model = last.Model
	}
	if !implicitModel(kind, model) {
		_, err = a.model(domain.Node{}, kind, model)
	} else if kind == last.Harness && req.NodeName == "" {
		var n domain.Node
		if n, err = h.store.GetNode(ctx, last.NodeID); err == nil {
			_, err = a.model(n, kind, model)
		}
	}
	return err
}
