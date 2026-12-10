package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hostinfo"
)

func (s *Server) handleRevokeNode(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	nodeID := strings.TrimSpace(r.PathValue("id"))
	if err := s.auth.RevokeNode(r.Context(), scope, nodeID); err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		} else if errors.Is(err, domain.ErrInvalidInput) {
			code = http.StatusBadRequest
		}
		writeJSONError(w, code, err.Error())
		return
	}
	s.nodeHub.DisconnectNode(scope.TenantID, nodeID)
	if _, mErr := s.store.Repositories().MarkRepoBindingsFailedForNode(r.Context(), scope, nodeID, "node_revoked", time.Now().UTC()); mErr != nil {
		writeJSONError(w, http.StatusInternalServerError, mErr.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked", "node_id": nodeID})
}

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	nodes, err := s.store.Nodes().ListNodes(r.Context(), scope)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	healthAll, err := s.store.Nodes().ListHarnessHealth(r.Context(), scope)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	healthByNode := make(map[string][]openapi.HarnessHealthDTO, len(nodes))
	for _, h := range healthAll {
		qp := h.QuotaPool
		lr := h.LastReason
		ua := h.UpdatedAt
		healthByNode[h.NodeID] = append(healthByNode[h.NodeID], openapi.HarnessHealthDTO{
			HarnessInstanceId: h.HarnessInstanceID,
			QuotaPool:         &qp,
			State:             string(h.State),
			CooldownUntil:     h.CooldownUntil,
			LastReason:        &lr,
			UpdatedAt:         &ua,
		})
	}
	out := make([]openapi.NodeDTO, 0, len(nodes))
	for _, n := range nodes {
		lbls := n.Labels
		harnesses := n.HarnessInstances
		descs := make([]openapi.HarnessDescriptorDTO, 0, len(n.HarnessDescriptors))
		for _, hd := range n.HarnessDescriptors {
			dm := hd.DefaultModel
			de := hd.DefaultEffort
			am := hd.AvailableModels
			se := hd.SupportedEfforts
			descs = append(descs, openapi.HarnessDescriptorDTO{
				Id:               hd.ID,
				Kind:             hd.Kind,
				DefaultModel:     &dm,
				AvailableModels:  &am,
				SupportedEfforts: &se,
				DefaultEffort:    &de,
			})
		}
		hh := healthByNode[n.ID]
		if hh == nil {
			hh = make([]openapi.HarnessHealthDTO, 0)
		}
		cpu := float32(n.CPUUsage)
		mem := n.MemFreeBytes
		memTotal := n.MemTotalBytes
		disk := n.DiskFreeBytes
		diskTotal := n.DiskTotalBytes
		hostname := n.Hostname
		osVer := n.OSVersion
		arch := n.Arch
		cores := n.CPUCores
		nodeVer := n.NodeVersion
		nodeCommit := n.NodeCommit
		caps := n.Capabilities
		if caps == nil {
			caps = []string{}
		}
		cached := n.CachedRepoKeys
		if cached == nil {
			cached = []string{}
		}
		dto := openapi.NodeDTO{
			Id:                 n.ID,
			Name:               n.Name,
			State:              string(n.State),
			Labels:             &lbls,
			HarnessInstances:   &harnesses,
			HarnessDescriptors: &descs,
			HarnessHealth:      &hh,
			CachedRepoKeys:     &cached,
			Capabilities:       &caps,
			CapacitySlots:      n.CapacitySlots,
			ActiveSlots:        n.ActiveSlots,
			CpuUsage:           &cpu,
			MemFreeBytes:       &mem,
			DiskFreeBytes:      &disk,
			LastHeartbeatAt:    n.LastHeartbeatAt,
		}
		if memTotal > 0 {
			dto.MemTotalBytes = &memTotal
		}
		if diskTotal > 0 {
			dto.DiskTotalBytes = &diskTotal
		}
		if cores > 0 {
			dto.CpuCores = &cores
		}
		if hostname != "" {
			dto.Hostname = &hostname
		}
		if osVer != "" {
			dto.OsVersion = &osVer
		}
		if arch != "" {
			dto.Arch = &arch
		}
		if nodeVer != "" {
			dto.NodeVersion = &nodeVer
		}
		if nodeCommit != "" {
			dto.NodeCommit = &nodeCommit
		}
		out = append(out, dto)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetSystemInfo(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	nodes, err := s.store.Nodes().ListNodes(r.Context(), scope)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	spaces, err := s.store.Spaces().ListSpaces(r.Context(), scope)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	online := 0
	activeSlots := 0
	capacitySlots := 0
	cachedMirrors := 0
	for _, n := range nodes {
		cachedMirrors += len(n.CachedRepoKeys)
		if n.State == domain.NodeStateOnline {
			online++
			activeSlots += n.ActiveSlots
			capacitySlots += n.CapacitySlots
		}
	}
	spec := hostinfo.Read()
	dataDir := ""
	if s.hubRoot != nil && s.hubRoot.Root != nil {
		dataDir = s.hubRoot.Root.Name()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"hub_id":               s.cfg.HubID,
		"version":              spec.Version,
		"commit":               spec.Commit,
		"listen_addr":          s.cfg.ListenAddr,
		"public_url":           s.effectivePublicWebURL(),
		"data_dir":             dataDir,
		"hostname":             spec.Hostname,
		"os":                   spec.OS,
		"os_version":           spec.OSVersion,
		"arch":                 spec.Arch,
		"cpu_cores":            spec.CPUCores,
		"mem_total_bytes":      spec.MemTotalBytes,
		"started_at":           s.startedAt,
		"nodes_total":          len(nodes),
		"nodes_online":         online,
		"active_slots":         activeSlots,
		"capacity_slots":       capacitySlots,
		"spaces_count":         len(spaces),
		"cached_mirrors_count": cachedMirrors,
	})
}

func (s *Server) handleListNodeDir(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	nodeID := strings.TrimSpace(r.PathValue("id"))
	if _, err := s.store.Nodes().GetNode(r.Context(), scope, nodeID); err != nil {
		writeTopologyErr(w, err)
		return
	}
	rawPath := r.URL.Query().Get("path")
	includeHidden := r.URL.Query().Get("include_hidden") == "true" || r.URL.Query().Get("include_hidden") == "1"
	maxEntries := 200
	if rawMax := strings.TrimSpace(r.URL.Query().Get("max_entries")); rawMax != "" {
		if parsed, err := strconv.Atoi(rawMax); err == nil {
			maxEntries = parsed
		}
	}
	res, err := s.nodeHub.ListNodeDir(r.Context(), nodeID, rawPath, includeHidden, maxEntries)
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleInspectNodePath(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	nodeID := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		LocalPath  string `json:"local_path"`
		AccessMode string `json:"access_mode"`
	}
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	connected, supported := s.nodeHub.HasCapability(nodeID, domain.NodeCapFSBrowse)
	if connected && !supported {
		writeTopologyErr(w, domain.ErrNodeCapabilityUnsupported)
		return
	}
	outcome, err := s.engine.InspectNodePath(r.Context(), scope, nodeID, req.LocalPath, domain.RepoAccessMode(strings.TrimSpace(req.AccessMode)))
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, outcome)
}

func (s *Server) handleCreatePairToken(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.CreatePairingTokenRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var ttl time.Duration
	if req.TtlSeconds != nil && *req.TtlSeconds > 0 {
		ttl = time.Duration(*req.TtlSeconds) * time.Second
	}
	tok, exp, err := s.auth.CreatePairingToken(r.Context(), scope, req.NodeName, ttl)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, openapi.CreatePairingTokenResponse{
		PairingToken: tok,
		ExpiresAt:    exp,
	})
}

func (s *Server) handlePairExchange(w http.ResponseWriter, r *http.Request) {
	if !s.allowLogin("pair:" + clientIP(r)) {
		s.metrics.SecurityDenials.WithLabelValues("pair_rate_limit").Inc()
		writeJSONError(w, http.StatusTooManyRequests, "too many pairing attempts")
		return
	}
	var req openapi.ExchangePairingTokenRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	nodeTok, _, err := s.auth.ExchangePairingToken(r.Context(), req.PairingToken, req.NodeId)
	if err != nil {
		code := http.StatusUnauthorized
		if errors.Is(err, domain.ErrInvalidInput) {
			code = http.StatusBadRequest
		}
		writeJSONError(w, code, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, openapi.ExchangePairingTokenResponse{
		NodeId:    req.NodeId,
		NodeToken: nodeTok,
		HubId:     s.cfg.HubID,
	})
}
