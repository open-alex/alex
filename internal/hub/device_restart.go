package hub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

type restartRequest struct {
	Action string `json:"action"`
	// Interrupt is his consent, as in upgradeRequest.
	Interrupt map[string]bool `json:"interrupt"`
}

// restartPlan is what the owner sees before he restarts the program of a device.
type restartPlan struct {
	// State is "ready", or "busy" with what a restart would cut off. Otherwise it cannot be
	// had from here: "offline", "local" (it runs inside the Hub), "old" (it does not know
	// the order) or "running" (an upgrade or a restart is under way).
	State     string        `json:"state"`
	Interrupt *interruption `json:"interrupt,omitempty"`
	deviceWorks
}

func planRestart(ctx context.Context, h *Hub, id domain.NodeID) (restartPlan, *nodeConn) {
	h.nodes.mu.RLock()
	c := h.nodes.conns[id]
	if c == nil || !c.registered {
		h.nodes.mu.RUnlock()
		return restartPlan{State: "offline"}, nil
	}
	inHub, restarts, transferring, reported := c.inHub, c.restarts, c.transferring, c.turnsAt()
	h.nodes.mu.RUnlock()
	switch {
	case inHub:
		return restartPlan{State: "local"}, c
	case transferring:
		return restartPlan{State: "running"}, c
	case !restarts:
		return restartPlan{State: "old"}, c
	}
	plan := restartPlan{State: "busy", deviceWorks: worksAt(ctx, h, c, id)}
	plan.Waits = true
	if len(reported) == 0 && !plan.holds() && !h.upgradeBusy(ctx, id) {
		plan.State = "ready"
		return plan, c
	}
	if cut, err := interrupts(ctx, h, id, reported); err == nil {
		cut.Offer = !cut.blocked()
		plan.Interrupt = &cut
	}
	return plan, c
}

func deviceRestart(h *Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		setBootstrapSecurityHeaders(w)
		n, err := h.store.GetNode(r.Context(), domain.NodeID(r.PathValue("device")))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		var req restartRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if dec.Decode(&req) != nil || dec.Decode(&struct{}{}) != io.EOF || req.Action != "plan" && req.Action != "restart" && req.Action != "wait" {
			http.Error(w, "invalid restart request", http.StatusBadRequest)
			return
		}
		plan, c := planRestart(r.Context(), h, n.ID)
		if req.Action == "plan" {
			writeJSON(w, http.StatusOK, plan)
			return
		}
		if req.Action == "wait" {
			if !plan.Waits {
				writeJSON(w, http.StatusConflict, plan)
				return
			}
			if err = waitFor(r.Context(), h, n.ID, c, true); err != nil {
				http.Error(w, "not saved", http.StatusInternalServerError)
				return
			}
			writeJSON(w, http.StatusAccepted, plan)
			return
		}
		if plan.State == "ready" {
			req.Interrupt = nil // it has become idle, and is to be so until the end
		}
		agreed := plan.Interrupt != nil && plan.Interrupt.agreedTo(req.Interrupt)
		if plan.State != "ready" && !agreed || !startRestart(r.Context(), h, n.ID, c, req.Interrupt, false) {
			writeJSON(w, http.StatusConflict, plan)
			return
		}
		if keepOf(r.Context(), h, n.ID).Wait != nil { // he has it now
			_ = changeKeep(r.Context(), h, n.ID, func(k *upkeep) { k.Wait = nil })
		}
		plan.State = "running"
		writeJSON(w, http.StatusAccepted, plan)
	}
}

// startRestart returns at once, and the page follows it on the device like an upgrade.
func startRestart(ctx context.Context, h *Hub, id domain.NodeID, c *nodeConn, agreed map[string]bool, kept bool) bool {
	h.nodes.mu.RLock()
	since := c.started
	h.nodes.mu.RUnlock()
	run := &upgradeRun{old: c, kept: kept, since: since, view: domain.NodeUpgrade{Restart: true, Interrupts: agreed != nil}}
	return run.begin(ctx, h, id, func(ctx context.Context) error {
		return endProgram(ctx, h, id, c, run, agreed, lastOrder{
			method: protocol.MethodRestart,
			fits:   func() bool { return c.restarts },
			last:   func() any { return protocol.DeviceRestart{Interrupt: agreed != nil} },
		})
	})
}
