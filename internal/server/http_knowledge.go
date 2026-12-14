package server

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/mcp"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/vault"
)

func parseRequestedVisibility(raw string) (domain.Visibility, bool) {
	switch strings.TrimSpace(raw) {
	case "":
		return "", true
	case string(domain.VisibilityPrivate):
		return domain.VisibilityPrivate, true
	case string(domain.VisibilitySpace):
		return domain.VisibilitySpace, true
	case string(domain.VisibilityExternalSafe):
		return domain.VisibilityExternalSafe, true
	default:
		return "", false
	}
}

func clampVisibility(maxVis, requested domain.Visibility) domain.Visibility {
	if requested == "" {
		return maxVis
	}
	switch maxVis {
	case domain.VisibilityExternalSafe:
		return domain.VisibilityExternalSafe
	case domain.VisibilitySpace:
		if requested == domain.VisibilityExternalSafe {
			return domain.VisibilityExternalSafe
		}
		return domain.VisibilitySpace
	case domain.VisibilityPrivate:
		return requested
	default:
		return domain.VisibilityExternalSafe
	}
}

func (s *Server) handleMCPAuthed(w http.ResponseWriter, r *http.Request) {
	reqVis, validVis := parseRequestedVisibility(r.Header.Get("X-Alex-Visibility"))
	if !validVis {
		s.metrics.SecurityDenials.WithLabelValues("mcp_invalid_visibility").Inc()
		writeJSONError(w, http.StatusBadRequest, "invalid X-Alex-Visibility header")
		return
	}
	if raw := extractBearer(r.Header.Get("Authorization")); raw != "" {
		rec, err := s.auth.AuthenticateBearerRecord(r.Context(), raw)
		if err != nil {
			s.metrics.SecurityDenials.WithLabelValues("mcp_bearer_auth").Inc()
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		scope := domain.AuthScope{TenantID: rec.TenantID, UserID: rec.UserID}
		cp, cpErr := s.lookupChannelPrincipal(r.Context(), scope, rec.ID)
		if cpErr != nil {
			obs.Logger(r.Context()).Warn("lookup channel principal during mcp auth failed", "token_id", rec.ID, "err", cpErr)
			writeJSONError(w, http.StatusInternalServerError, "failed to verify channel principal")
			return
		}
		if cp != nil {
			s.metrics.SecurityDenials.WithLabelValues("channel_bridge_mcp").Inc()
			writeJSONError(w, http.StatusForbidden, "channel bridge tokens cannot access MCP endpoints")
			return
		}
		var maxVis domain.Visibility
		switch {
		case vault.HasScope(rec.Scopes, vault.ScopeMCPPrivate):
			maxVis = domain.VisibilityPrivate
		case vault.HasScope(rec.Scopes, vault.ScopeMCPSpace):
			maxVis = domain.VisibilitySpace
		case vault.HasScope(rec.Scopes, vault.ScopeMCPExternalSafe):
			maxVis = domain.VisibilityExternalSafe
		default:
			s.metrics.SecurityDenials.WithLabelValues("mcp_scope_denied").Inc()
			writeJSONError(w, http.StatusForbidden, "token lacks MCP scope")
			return
		}
		req := r
		if rec.RunCapability != nil {
			maxVis = clampVisibility(maxVis, rec.RunCapability.Visibility)
			if s.store == nil || rec.RunCapability.RunID == "" || rec.RunCapability.SpaceID == "" {
				writeJSONError(w, http.StatusForbidden, "missing execution scope")
				return
			}
			space, spaceErr := s.store.Spaces().GetSpace(r.Context(), scope, rec.RunCapability.SpaceID)
			if spaceErr != nil || space.OwnerUserID != scope.UserID || space.ID != rec.RunCapability.SpaceID {
				writeJSONError(w, http.StatusForbidden, "execution scope unavailable")
				return
			}
			// Fail closed: per-run MCP tokens default to read-only and standard (no admin tools)
			// unless the persisted Run explicitly exists and carries writable / ToolProfileAdmin.
			runReadOnly := true
			runNodeID := ""
			runToolProfile := domain.ToolProfileStandard
			if rec.RunCapability.RunID != "" && s.store != nil {
				if runRec, rErr := s.store.Runs().GetRun(r.Context(), scope, rec.RunCapability.RunID); rErr == nil {
					runReadOnly = runRec.ReadOnly
					runNodeID = strings.TrimSpace(runRec.NodeID)
					if strings.TrimSpace(runRec.ToolProfile) == domain.ToolProfileAdmin {
						runToolProfile = domain.ToolProfileAdmin
					}
				}
			}
			var brainWritePrefix string
			var brainWriteDenyFiles []string
			var runSenderTrust domain.SenderTrust
			var runAudience domain.Audience
			var runSourceChannel string
			if rec.RunCapability.TurnID != "" && s.store != nil {
				if tRec, tErr := s.store.Threads().GetTurn(r.Context(), scope, rec.RunCapability.TurnID); tErr == nil {
					runSenderTrust = tRec.SenderTrust
					runAudience = tRec.Audience
					runSourceChannel = strings.TrimSpace(tRec.SourceChannel)
				}
			}
			if rec.RunCapability.MatterID != "" && s.store != nil {
				if mRec, mErr := s.store.Matters().GetMatter(r.Context(), scope, rec.RunCapability.MatterID); mErr == nil {
					if runAudience == "" {
						runAudience = mRec.Audience
					}
					if runSourceChannel == "" {
						runSourceChannel = strings.TrimSpace(mRec.SourceChannel)
					}
					if mRec.SourceChannel == domain.RepoProfilerSourceChannel {
						if _, repoSlug, ok := domain.ParseRepoProfilerSourceRef(mRec.SourceRef); ok {
							brainWritePrefix = "spaces/" + mRec.SpaceID + "/repos/" + repoSlug + "/"
							brainWriteDenyFiles = []string{"notes.md"}
						}
					}
				}
			}
			req = r.WithContext(mcp.WithRunContext(r.Context(), mcp.RunContext{
				ThreadID:               rec.RunCapability.ThreadID,
				TurnID:                 rec.RunCapability.TurnID,
				MatterID:               rec.RunCapability.MatterID,
				RunID:                  rec.RunCapability.RunID,
				NodeID:                 runNodeID,
				SpaceID:                rec.RunCapability.SpaceID,
				MaskID:                 rec.RunCapability.MaskID,
				ToolProfile:            runToolProfile,
				SenderTrust:            runSenderTrust,
				Audience:               runAudience,
				SourceChannel:          runSourceChannel,
				ReadOnly:               runReadOnly,
				AllowedToolsRestricted: rec.RunCapability.AllowedToolsRestricted,
				AllowedTools:           rec.RunCapability.AllowedTools,
				BrainWritePrefix:       brainWritePrefix,
				BrainWriteDenyFiles:    brainWriteDenyFiles,
			}))
		} else if vault.IsEphemeralRunToken(rec.Name) {
			// Fail closed on legacy ephemeral run tokens missing persisted capability metadata.
			s.metrics.SecurityDenials.WithLabelValues("mcp_run_context_missing").Inc()
			writeJSONError(w, http.StatusUnauthorized, "run token capability metadata missing")
			return
		}
		s.mcpGW.ServeMCP(w, req, scope, clampVisibility(maxVis, reqVis))
		return
	}
	if ck, err := r.Cookie(sessionCookieName); err == nil {
		scope, err := s.auth.AuthenticateSession(r.Context(), ck.Value, r.Header.Get(csrfHeaderName), r.Method != http.MethodGet)
		if err != nil {
			code := http.StatusUnauthorized
			if errors.Is(err, domain.ErrForbidden) {
				code = http.StatusForbidden
			}
			s.metrics.SecurityDenials.WithLabelValues("mcp_session_auth").Inc()
			writeJSONError(w, code, err.Error())
			return
		}
		s.mcpGW.ServeMCP(w, r, scope, clampVisibility(domain.VisibilityPrivate, reqVis))
		return
	}
	s.metrics.SecurityDenials.WithLabelValues("mcp_missing_auth").Inc()
	writeJSONError(w, http.StatusUnauthorized, "authentication required")
}

func (s *Server) handleListBrainDocs(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	if s.brain == nil {
		writeJSON(w, http.StatusOK, []openapi.BrainDocDTO{})
		return
	}
	spaceID := strings.TrimSpace(r.URL.Query().Get("space_id"))
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q != "" {
		hits, err := s.brain.SearchDocs(r.Context(), scope, spaceID, q, domain.VisibilityPrivate, 50)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		out := make([]openapi.BrainDocDTO, 0, len(hits))
		for _, h := range hits {
			sn := h.Snippet
			ut := h.UpdatedAt
			out = append(out, openapi.BrainDocDTO{
				Path:       h.Path,
				SpaceId:    h.SpaceID,
				Category:   h.Category,
				Title:      h.Title,
				Visibility: string(h.Visibility),
				Snippet:    &sn,
				UpdatedAt:  &ut,
			})
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	docs, err := s.brain.ListDocs(r.Context(), scope, spaceID, domain.VisibilityPrivate)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Expose a relationship only when both endpoints resolve unambiguously
	// inside the same visible space. A global listing is not a graph request.
	visible := make(map[string]int, len(docs))
	for _, d := range docs {
		if d.SpaceID == spaceID && spaceID != "" && d.EntityID != "" {
			visible[d.EntityID]++
		}
	}
	out := make([]openapi.BrainDocDTO, 0, len(docs))
	for _, d := range docs {
		dto := toBrainDocDTO(d)
		if d.SpaceID == spaceID && visible[d.EntityID] == 1 {
			relations := make([]openapi.BrainRelationDTO, 0, len(d.Relations))
			for _, r := range d.Relations {
				if visible[r.Target] != 1 || r.Target == d.EntityID {
					continue
				}
				if r.Source == "inferred" && strings.TrimSpace(r.Evidence) == "" {
					continue
				}
				relations = append(relations, openapi.BrainRelationDTO{Type: r.Type, Target: r.Target, Source: r.Source, Confidence: r.Confidence, Evidence: r.Evidence})
			}
			dto.Relations = &relations
		}
		out = append(out, dto)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleReadBrainDoc(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	if s.brain == nil {
		writeJSONError(w, http.StatusNotFound, "brain store unavailable")
		return
	}
	doc, err := s.brain.ReadDoc(r.Context(), scope, r.URL.Query().Get("path"), domain.VisibilityPrivate)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		} else if errors.Is(err, domain.ErrInvalidInput) {
			code = http.StatusBadRequest
		}
		writeJSONError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toBrainDocDTO(doc))
}

func (s *Server) handleWriteBrainDoc(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	if s.brain == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "brain store unavailable")
		return
	}
	var req openapi.WriteBrainDocRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	doc := domain.BrainDoc{
		Title: req.Title,
		Body:  req.Body,
	}
	if req.Path != nil {
		doc.Path = strings.TrimSpace(*req.Path)
	}
	if req.SpaceId != nil {
		doc.SpaceID = *req.SpaceId
	}
	if req.Category != nil {
		doc.Category = *req.Category
	}
	if req.Slug != nil {
		doc.Slug = *req.Slug
	}
	if req.Visibility != nil {
		doc.Visibility = domain.Visibility(*req.Visibility)
	}
	saved, err := s.brain.WriteDoc(r.Context(), scope, doc)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, toBrainDocDTO(saved))
}

func (s *Server) handleDeleteBrainDoc(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	if s.brain == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "brain store unavailable")
		return
	}
	docPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if docPath == "" {
		writeJSONError(w, http.StatusBadRequest, "path required")
		return
	}
	if err := s.brain.DeleteDoc(r.Context(), scope, docPath); err != nil {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, domain.ErrNotFound):
			code = http.StatusNotFound
		case errors.Is(err, domain.ErrForbidden):
			code = http.StatusForbidden
		case errors.Is(err, domain.ErrInvalidInput):
			code = http.StatusBadRequest
		}
		writeJSONError(w, code, err.Error())
		return
	}
	spaceID := brainSpaceFromPath(docPath)
	now := time.Now().UTC()
	payload, mErr := json.Marshal(map[string]any{
		"path":                 docPath,
		"fs_deleted":           true,
		"sag2_removed":         true,
		"git_history_retained": true,
	})
	if mErr != nil {
		obs.Logger(r.Context()).Warn("brain.forgotten marshal payload failed", "path", docPath, "err", mErr)
	} else if txErr := s.store.WithTx(r.Context(), func(txCtx context.Context, tx domain.Repos) error {
		if err := tx.Events().AppendEvent(txCtx, scope, domain.Event{
			ID:          domain.NewID(),
			Source:      "brain",
			Identity:    domain.IdentityOwner,
			Visibility:  domain.VisibilityPrivate,
			Kind:        "brain.forgotten",
			SpaceID:     spaceID,
			Summary:     "已忘记知识文档：" + docPath,
			PayloadJSON: payload,
			OccurredAt:  now,
		}); err != nil {
			return err
		}
		wsPayload, wsErr := json.Marshal(map[string]any{"event": "brain.forgotten", "space_id": spaceID, "path": docPath})
		if wsErr != nil {
			return wsErr
		}
		return tx.Outbox().EnqueueOutbox(txCtx, scope, domain.OutboxTask{
			ID:             domain.NewID(),
			Topic:          engine.OutboxWorkspaceChanged,
			IdempotencyKey: "brain:forget:" + domain.NewID(),
			PayloadJSON:    wsPayload,
			State:          domain.OutboxStateScheduled,
			RunAt:          now,
			MaxAttempts:    3,
		})
	}); txErr != nil {
		obs.Logger(r.Context()).Warn("brain.forgotten audit event failed", "path", docPath, "err", txErr)
	}
	w.WriteHeader(http.StatusNoContent)
}

func brainSpaceFromPath(docPath string) string {
	parts := strings.Split(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(docPath)), "/"), "/")
	if len(parts) >= 2 && parts[0] == "spaces" && parts[1] != "" {
		return parts[1]
	}
	return "shared"
}

func toExternalMCPServerDTO(item mcp.ExternalServerInfo) openapi.ExternalMCPServerDTO {
	u := item.URL
	c := item.Command
	dto := openapi.ExternalMCPServerDTO{
		PolicyKey:    item.PolicyKey,
		Name:         item.Name,
		Url:          &u,
		Command:      &c,
		ExternalSafe: item.ExternalSafe,
		Tools:        item.Tools,
	}
	if item.Status != "" {
		st := openapi.ExternalMCPServerDTOStatus(item.Status)
		dto.Status = &st
	}
	if item.LastError != "" {
		le := item.LastError
		dto.LastError = &le
	}
	return dto
}

func (s *Server) handleListExternalMCP(w http.ResponseWriter, _ *http.Request, scope domain.AuthScope) {
	list := s.mcpGW.ListExternalServers(scope)
	out := make([]openapi.ExternalMCPServerDTO, 0, len(list))
	for _, item := range list {
		out = append(out, toExternalMCPServerDTO(item))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleRegisterExternalMCP(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.RegisterExternalMCPRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg := mcp.ExternalServerConfig{Name: req.Name}
	if req.Url != nil {
		cfg.URL = *req.Url
	}
	if req.BearerToken != nil {
		cfg.BearerToken = *req.BearerToken
	}
	if req.Command != nil {
		cfg.Command = *req.Command
	}
	if req.Args != nil {
		cfg.Args = *req.Args
	}
	if req.ExternalSafe != nil {
		cfg.ExternalSafe = *req.ExternalSafe
	}
	info, err := s.mcpGW.RegisterExternalServer(r.Context(), scope, cfg)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, domain.ErrForbidden) {
			code = http.StatusForbidden
		}
		writeJSONError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, toExternalMCPServerDTO(info))
}

func (s *Server) handleUnregisterExternalMCP(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	name := strings.TrimSpace(r.PathValue("name"))
	if err := s.mcpGW.UnregisterExternalServer(r.Context(), scope, name); err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleReconnectExternalMCP(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	name := strings.TrimSpace(r.PathValue("name"))
	info, err := s.mcpGW.ReconnectExternalServer(r.Context(), scope, name)
	if err != nil {
		code := statusForDomainErr(err)
		if code == http.StatusInternalServerError {
			code = http.StatusBadGateway
		}
		writeJSONError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toExternalMCPServerDTO(info))
}

func (s *Server) handleListVaultSecrets(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	if s.secrets == nil {
		writeJSON(w, http.StatusOK, []openapi.SecretMetadataDTO{})
		return
	}
	reqSpace := strings.TrimSpace(r.URL.Query().Get("space_id"))
	if domain.IsReservedSecretSpace(reqSpace) {
		writeJSON(w, http.StatusOK, []openapi.SecretMetadataDTO{})
		return
	}
	list, err := s.secrets.ListSecrets(r.Context(), scope, reqSpace)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]openapi.SecretMetadataDTO, 0, len(list))
	for _, item := range list {
		if domain.IsReservedSecretSpace(item.SpaceID) {
			continue
		}
		desc := item.Description
		ut := item.UpdatedAt
		out = append(out, openapi.SecretMetadataDTO{
			SpaceId:     item.SpaceID,
			Name:        item.Name,
			Description: &desc,
			UpdatedAt:   &ut,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePutVaultSecret(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	if s.secrets == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "vault secret store unavailable")
		return
	}
	var req openapi.PutSecretRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if domain.IsReservedSecretSpace(req.SpaceId) {
		writeJSONError(w, http.StatusForbidden, "space_id starting with '_' is reserved for internal Hub credentials")
		return
	}
	var desc string
	if req.Description != nil {
		desc = *req.Description
	}
	if err := s.secrets.PutSecret(r.Context(), scope, req.SpaceId, req.Name, desc, []byte(req.Value)); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	now := time.Now().UTC()
	writeJSON(w, http.StatusCreated, openapi.SecretMetadataDTO{
		SpaceId:     req.SpaceId,
		Name:        req.Name,
		Description: &desc,
		UpdatedAt:   &now,
	})
}

func (s *Server) handleDeleteVaultSecret(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	if s.secrets == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "vault secret store unavailable")
		return
	}
	space := r.PathValue("space")
	if domain.IsReservedSecretSpace(space) {
		writeJSONError(w, http.StatusForbidden, "space_id starting with '_' is reserved for internal Hub credentials")
		return
	}
	if err := s.secrets.DeleteSecret(r.Context(), scope, space, r.PathValue("name")); err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		}
		writeJSONError(w, code, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func toBrainDocDTO(d domain.BrainDoc) openapi.BrainDocDTO {
	slug := d.Slug
	body := d.Body
	ut := d.UpdatedAt
	return openapi.BrainDocDTO{
		EntityId: &d.EntityID,

		Path:       d.Path,
		SpaceId:    d.SpaceID,
		Category:   d.Category,
		Slug:       &slug,
		Title:      d.Title,
		Visibility: string(d.Visibility),
		Body:       &body,
		UpdatedAt:  &ut,
	}
}
