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

func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	nodeID := strings.TrimSpace(r.PathValue("id"))
	if err := s.store.Nodes().DeleteNode(r.Context(), scope, nodeID); err != nil {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, domain.ErrNotFound):
			code = http.StatusNotFound
		case errors.Is(err, domain.ErrInvalidInput):
			code = http.StatusBadRequest
		case errors.Is(err, domain.ErrConflict):
			code = http.StatusConflict
		}
		writeJSONError(w, code, err.Error())
		return
	}
	s.nodeHub.ClearNodeVitals(nodeID)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUpdateNode(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	nodeID := strings.TrimSpace(r.PathValue("id"))
	var req openapi.UpdateNodeRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.CapacitySlots == nil {
		writeJSONError(w, http.StatusBadRequest, "capacity_slots is required")
		return
	}
	node, err := s.store.Nodes().GetNode(r.Context(), scope, nodeID)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		}
		writeJSONError(w, code, err.Error())
		return
	}
	targetSlots := *req.CapacitySlots
	if targetSlots == 0 {
		targetSlots = domain.RecommendCapacitySlots(node.CPUCores, node.MemTotalBytes)
	}
	if targetSlots < domain.DefaultMinCapacitySlots || targetSlots > domain.MaxAllowedCapacitySlots {
		writeJSONError(w, http.StatusBadRequest, "capacity_slots must be between 1 and 64 (or 0 for auto)")
		return
	}
	now := time.Now().UTC()
	if err := s.store.Nodes().UpdateNodeCapacitySlots(r.Context(), scope, nodeID, targetSlots, now); err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		} else if errors.Is(err, domain.ErrInvalidInput) {
			code = http.StatusBadRequest
		}
		writeJSONError(w, code, err.Error())
		return
	}
	s.metrics.NodeSlotsCapacity.WithLabelValues(nodeID).Set(float64(targetSlots))
	s.nodeHub.PushNodeConfig(scope.TenantID, nodeID, targetSlots)
	if s.broker != nil {
		s.broker.Publish(scope.TenantID, "node.updated", map[string]any{
			"node_id":        nodeID,
			"capacity_slots": targetSlots,
		})
	}
	updated, err := s.store.Nodes().GetNode(r.Context(), scope, nodeID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	healthAll, err := s.store.Nodes().ListHarnessHealth(r.Context(), scope)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	revokedIDs, err := s.store.Auth().ListRevokedNodeIDs(r.Context(), scope)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	hh := make([]openapi.HarnessHealthDTO, 0)
	for _, h := range healthAll {
		if h.NodeID != nodeID {
			continue
		}
		hh = append(hh, buildHarnessHealthDTO(h, now))
	}
	writeJSON(w, http.StatusOK, s.buildNodeDTO(updated, hh, revokedIDs[nodeID]))
}

func buildHarnessHealthDTO(h domain.HarnessHealth, now time.Time) openapi.HarnessHealthDTO {
	qp := h.QuotaPool
	lr := h.LastReason
	ua := h.UpdatedAt
	state := h.State
	cooldown := h.CooldownUntil
	if (state == domain.CircuitStateRateLimited || state == domain.CircuitStateQuotaExhausted) &&
		cooldown != nil && !now.Before(*cooldown) {
		state = domain.CircuitStateHalfOpen
		cooldown = nil
		lr = "cooldown expired; ready for probe"
	}
	return openapi.HarnessHealthDTO{
		HarnessInstanceId: h.HarnessInstanceID,
		QuotaPool:         &qp,
		State:             string(state),
		CooldownUntil:     cooldown,
		LastReason:        &lr,
		UpdatedAt:         &ua,
	}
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
	revokedIDs, err := s.store.Auth().ListRevokedNodeIDs(r.Context(), scope)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	now := time.Now().UTC()
	healthByNode := make(map[string][]openapi.HarnessHealthDTO, len(nodes))
	for _, h := range healthAll {
		healthByNode[h.NodeID] = append(healthByNode[h.NodeID], buildHarnessHealthDTO(h, now))
	}
	out := make([]openapi.NodeDTO, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, s.buildNodeDTO(n, healthByNode[n.ID], revokedIDs[n.ID]))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) buildNodeDTO(n domain.Node, hh []openapi.HarnessHealthDTO, isRevoked bool) openapi.NodeDTO {
	lbls := n.Labels
	harnesses := n.HarnessInstances
	descs := make([]openapi.HarnessDescriptorDTO, 0, len(n.HarnessDescriptors))
	for _, hd := range n.HarnessDescriptors {
		dm := hd.DefaultModel
		de := hd.DefaultEffort
		am := hd.AvailableModels
		se := hd.SupportedEfforts
		mp := hd.ModelsProbed
		ps := hd.ProbeSource
		descs = append(descs, openapi.HarnessDescriptorDTO{
			Id:               hd.ID,
			Kind:             hd.Kind,
			DefaultModel:     &dm,
			AvailableModels:  &am,
			SupportedEfforts: &se,
			DefaultEffort:    &de,
			ModelsProbed:     &mp,
			ProbeSource:      strPtrNonEmpty(ps),
		})
	}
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
	recommended := domain.RecommendCapacitySlots(n.CPUCores, n.MemTotalBytes)
	caps := n.Capabilities
	if caps == nil {
		caps = []string{}
	}
	cached := n.CachedRepoKeys
	if cached == nil {
		cached = []string{}
	}
	seriesRaw := s.nodeHub.NodeVitalsSeries(n.ID)
	seriesDTO := make([]openapi.NodeVitalPointDTO, 0, len(seriesRaw))
	for _, pt := range seriesRaw {
		seriesDTO = append(seriesDTO, openapi.NodeVitalPointDTO{
			At:       pt.At,
			CpuUsage: float32(pt.CPUUsage),
			MemRatio: float32(pt.MemRatio),
		})
	}
	dto := openapi.NodeDTO{
		Id:                       n.ID,
		Name:                     n.Name,
		State:                    string(n.State),
		Revoked:                  &isRevoked,
		Labels:                   &lbls,
		HarnessInstances:         &harnesses,
		HarnessDescriptors:       &descs,
		HarnessHealth:            &hh,
		CachedRepoKeys:           &cached,
		Capabilities:             &caps,
		VitalsSeries:             &seriesDTO,
		CapacitySlots:            n.CapacitySlots,
		RecommendedCapacitySlots: &recommended,
		ActiveSlots:              n.ActiveSlots,
		CpuUsage:                 &cpu,
		MemFreeBytes:             &mem,
		DiskFreeBytes:            &disk,
		LastHeartbeatAt:          n.LastHeartbeatAt,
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
	s.nodeHub.mu.RLock()
	if sess := s.nodeHub.sessions[n.ID]; sess != nil && sess.tenantID == n.TenantID && !isRevoked && n.State == domain.NodeStateOnline {
		dto.ProcessId = &sess.processID
		dto.BinarySha256 = &sess.binarySHA256
		dto.ImageBound = &sess.imageBound
		dto.FullRevision = &sess.fullRevision
	}
	s.nodeHub.mu.RUnlock()
	return dto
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
	spec := hostinfo.Read()
	revokedIDs, err := s.store.Auth().ListRevokedNodeIDs(r.Context(), scope)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	online := 0
	activeNodes := 0
	revokedNodes := 0
	activeSlots := 0
	capacitySlots := 0
	cachedMirrors := 0
	var hostCPU *float64
	var hostMemFree *int64
	var hostDiskTotal *int64
	var hostDiskFree *int64
	for _, n := range nodes {
		if revokedIDs[n.ID] {
			revokedNodes++
			continue
		}
		activeNodes++
		cachedMirrors += len(n.CachedRepoKeys)
		if n.State == domain.NodeStateOnline {
			online++
			activeSlots += n.ActiveSlots
			capacitySlots += n.CapacitySlots
			isLocalHost := n.ID == "local-workstation" || (spec.Hostname != "" && strings.EqualFold(n.Hostname, spec.Hostname))
			if isLocalHost {
				c := n.CPUUsage
				mf := n.MemFreeBytes
				dt := n.DiskTotalBytes
				df := n.DiskFreeBytes
				hostCPU = &c
				if mf > 0 {
					hostMemFree = &mf
				}
				if dt > 0 {
					hostDiskTotal = &dt
				}
				if df > 0 {
					hostDiskFree = &df
				}
			}
		}
	}
	dataDir := ""
	if s.hubRoot != nil && s.hubRoot.Root != nil {
		dataDir = s.hubRoot.Root.Name()
	}
	payload := map[string]any{
		"hub_id":               s.cfg.HubID,
		"process_id":           hostinfo.Process().ID,
		"image_bound":          hostinfo.Process().Digest != "",
		"binary_sha256":        hostinfo.Process().Digest,
		"full_revision":        hostinfo.Process().Revision,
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
		"nodes_total":          activeNodes,
		"nodes_revoked":        revokedNodes,
		"nodes_online":         online,
		"active_slots":         activeSlots,
		"capacity_slots":       capacitySlots,
		"spaces_count":         len(spaces),
		"cached_mirrors_count": cachedMirrors,
	}
	if hostCPU != nil {
		payload["cpu_usage"] = *hostCPU
	}
	if hostMemFree != nil {
		payload["mem_free_bytes"] = *hostMemFree
	}
	if hostDiskTotal != nil {
		payload["disk_total_bytes"] = *hostDiskTotal
	}
	if hostDiskFree != nil {
		payload["disk_free_bytes"] = *hostDiskFree
	}
	writeJSON(w, http.StatusOK, payload)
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
	if !s.allowLogin("pair:" + s.resolveClientIP(r)) {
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
