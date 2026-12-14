package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/vault"
)

var channelKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)

func validateChannelKey(label, val string) (string, error) {
	clean := strings.ToLower(strings.TrimSpace(val))
	if !channelKeyPattern.MatchString(clean) {
		return "", fmt.Errorf("%s must match ^[a-z0-9][a-z0-9_-]{0,47}$: %w", label, domain.ErrInvalidInput)
	}
	return clean, nil
}

func (s *Server) handleListChannelPlugins(w http.ResponseWriter, _ *http.Request, _ domain.AuthScope) {
	if s.channels == nil {
		writeJSON(w, http.StatusOK, []openapi.ChannelPluginDTO{})
		return
	}
	plugins := s.channels.ListPlugins()
	out := make([]openapi.ChannelPluginDTO, 0, len(plugins))
	for _, p := range plugins {
		caps := p.Capabilities
		if caps == nil {
			caps = []string{}
		}
		fields := make([]openapi.ChannelFieldSpecDTO, 0, len(p.Fields))
		for _, f := range p.Fields {
			fd := openapi.ChannelFieldSpecDTO{
				Key:      f.Key,
				Label:    f.Label,
				Kind:     openapi.ChannelFieldSpecDTOKind(f.Kind),
				Required: f.Required,
			}
			if f.Placeholder != "" {
				v := f.Placeholder
				fd.Placeholder = &v
			}
			if f.Description != "" {
				v := f.Description
				fd.Description = &v
			}
			if f.Default != "" {
				v := f.Default
				fd.Default = &v
			}
			if len(f.Options) > 0 {
				opts := make([]openapi.ChannelFieldOptionDTO, 0, len(f.Options))
				for _, o := range f.Options {
					opts = append(opts, openapi.ChannelFieldOptionDTO{Value: o.Value, Label: o.Label})
				}
				fd.Options = &opts
			}
			fields = append(fields, fd)
		}
		dto := openapi.ChannelPluginDTO{
			Id:             p.ID,
			Name:           p.Name,
			Version:        p.Version,
			Description:    p.Description,
			Builtin:        p.Builtin,
			SupportsWizard: p.SupportsWizard,
			Capabilities:   caps,
			Fields:         fields,
		}
		if iconURL := s.channelPluginIconURL(p.ID, ""); iconURL != "" {
			dto.IconUrl = &iconURL
		}
		out = append(out, dto)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetChannelPluginIcon(w http.ResponseWriter, r *http.Request, _ domain.AuthScope) {
	if s.channels == nil {
		writeJSONError(w, http.StatusNotFound, "channel plugin host unavailable")
		return
	}
	pluginID, err := validateChannelKey("plugin_id", r.PathValue("plugin_id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	variant := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("variant")))
	if variant != "" {
		variant, err = validateChannelKey("variant", variant)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	contentType, data, ok := s.channels.PluginIcon(pluginID, variant)
	if !ok || len(data) == 0 {
		writeJSONError(w, http.StatusNotFound, "channel plugin icon not found")
		return
	}
	switch contentType {
	case "image/svg+xml", "image/png", "image/webp":
	default:
		writeJSONError(w, http.StatusInternalServerError, "unsupported channel plugin icon media type")
		return
	}
	w.Header().Set("Content-Type", contentType)
	// Isolate plugin-supplied SVG in a script-free sandbox even if opened directly as a document.
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'none'; style-src 'unsafe-inline'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(data); err != nil {
		obs.Logger(r.Context()).Debug("write channel plugin icon failed", "plugin_id", pluginID, "err", err)
	}
}

func (s *Server) channelPluginIconURL(pluginID, variant string) string {
	if s.channels == nil {
		return ""
	}
	_, data, ok := s.channels.PluginIcon(pluginID, variant)
	if !ok || len(data) == 0 {
		return ""
	}
	sum := sha256.Sum256(data)
	q := url.Values{}
	if variant != "" {
		q.Set("variant", variant)
	}
	q.Set("v", hex.EncodeToString(sum[:4]))
	return "/api/v1/channels/plugins/" + url.PathEscape(pluginID) + "/icon?" + q.Encode()
}

func (s *Server) handleListChannelInstances(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	items, err := s.store.Channels().ListChannelInstances(r.Context(), scope)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	secretIndex := s.configuredChannelSecretsIndex(r.Context(), scope)
	out := make([]openapi.ChannelInstanceDTO, 0, len(items))
	for _, inst := range items {
		out = append(out, s.channelInstanceToDTO(inst, secretIndex))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateChannelInstance(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.CreateChannelInstanceRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	mode := domain.ChannelModeManaged
	if req.Mode != nil && *req.Mode != "" {
		switch *req.Mode {
		case openapi.CreateChannelInstanceRequestModeManaged:
			mode = domain.ChannelModeManaged
		case openapi.CreateChannelInstanceRequestModeExternal:
			mode = domain.ChannelModeExternal
		default:
			writeJSONError(w, http.StatusBadRequest, "mode must be 'managed' or 'external'")
			return
		}
	}
	enabled := req.Enabled == nil || *req.Enabled
	var cfgMap map[string]any
	if req.Config != nil {
		cfgMap = *req.Config
	}
	var secretMap map[string]string
	if req.Secrets != nil {
		secretMap = *req.Secrets
	}
	var rawKey string
	if req.InstanceKey != nil {
		rawKey = *req.InstanceKey
	}
	var rawDisplayName string
	if req.DisplayName != nil {
		rawDisplayName = *req.DisplayName
	}
	var rawMaskID string
	if req.MaskId != nil {
		rawMaskID = strings.TrimSpace(*req.MaskId)
	}
	var rawOwnerExt string
	if req.OwnerExternalId != nil {
		rawOwnerExt = strings.TrimSpace(*req.OwnerExternalId)
	}
	var accessPolicy domain.ChannelAccessPolicy
	if req.AccessPolicy != nil && *req.AccessPolicy != "" {
		switch *req.AccessPolicy {
		case openapi.CreateChannelInstanceRequestAccessPolicyOwnerOnly:
			accessPolicy = domain.ChannelAccessOwnerOnly
		case openapi.CreateChannelInstanceRequestAccessPolicyWhitelistAssistant:
			accessPolicy = domain.ChannelAccessWhitelistAssistant
		default:
			writeJSONError(w, http.StatusBadRequest, "access_policy must be 'owner_only' or 'whitelist_assistant'")
			return
		}
	}
	var nonOwnerReply string
	if req.NonOwnerReplyText != nil {
		nonOwnerReply = strings.TrimSpace(*req.NonOwnerReplyText)
	}
	isSystemDefault := req.IsSystemDefault != nil && *req.IsSystemDefault
	var assistantMaskID string
	if req.AssistantMaskId != nil {
		assistantMaskID = strings.TrimSpace(*req.AssistantMaskId)
	}
	assistantExecMode := domain.AssistantExecModeMCPOnly
	if req.AssistantExecMode != nil && *req.AssistantExecMode != "" {
		switch *req.AssistantExecMode {
		case openapi.CreateChannelInstanceRequestAssistantExecModeMcpOnly:
			assistantExecMode = domain.AssistantExecModeMCPOnly
		case openapi.CreateChannelInstanceRequestAssistantExecModeLocalReadonly:
			assistantExecMode = domain.AssistantExecModeLocalReadOnly
		default:
			writeJSONError(w, http.StatusBadRequest, "assistant_exec_mode must be 'mcp_only' or 'local_readonly'")
			return
		}
	}
	assistantRiskAccepted := req.AssistantRiskAccepted != nil && *req.AssistantRiskAccepted
	inst, extTok, extCmd, code, err := s.createChannelInstanceCore(r.Context(), scope, channelInstanceCreateOpts{
		PluginID:              req.PluginId,
		InstanceKey:           rawKey,
		DisplayName:           rawDisplayName,
		MaskID:                rawMaskID,
		Mode:                  mode,
		Enabled:               enabled,
		IsSystemDefault:       isSystemDefault,
		OwnerExternalID:       rawOwnerExt,
		AccessPolicy:          accessPolicy,
		NonOwnerReplyText:     nonOwnerReply,
		AssistantMaskID:       assistantMaskID,
		AssistantExecMode:     assistantExecMode,
		AssistantRiskAccepted: assistantRiskAccepted,
		AssistantWhitelist:    req.AssistantWhitelist,
		Config:                cfgMap,
		Secrets:               secretMap,
	})
	if err != nil {
		writeJSONError(w, code, err.Error())
		return
	}
	secretIndex := s.configuredChannelSecretsIndex(r.Context(), scope)
	resp := openapi.CreateChannelInstanceResponse{
		Instance: s.channelInstanceToDTO(inst, secretIndex),
	}
	if extTok != "" {
		resp.ExternalHubToken = &extTok
		resp.ExternalCommand = &extCmd
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, resp)
}

type channelInstanceCreateOpts struct {
	PluginID              string
	InstanceKey           string
	DisplayName           string
	MaskID                string
	Mode                  domain.ChannelMode
	Enabled               bool
	IsSystemDefault       bool
	OwnerExternalID       string
	AccessPolicy          domain.ChannelAccessPolicy
	NonOwnerReplyText     string
	AssistantMaskID       string
	AssistantExecMode     domain.AssistantExecMode
	AssistantRiskAccepted bool
	AssistantWhitelist    *openapi.AssistantWhitelistDTO
	Config                map[string]any
	Secrets               map[string]string
}

func (s *Server) createChannelInstanceCore(
	ctx context.Context,
	scope domain.AuthScope,
	opts channelInstanceCreateOpts,
) (domain.ChannelInstance, string, string, int, error) {
	pluginID, err := validateChannelKey("plugin_id", opts.PluginID)
	if err != nil {
		return domain.ChannelInstance{}, "", "", http.StatusBadRequest, err
	}
	var instanceKey string
	if strings.TrimSpace(opts.InstanceKey) == "" {
		instanceKey, err = generateChannelInstanceKey()
		if err != nil {
			return domain.ChannelInstance{}, "", "", http.StatusInternalServerError, err
		}
	} else {
		instanceKey, err = validateChannelKey("instance_key", opts.InstanceKey)
		if err != nil {
			return domain.ChannelInstance{}, "", "", http.StatusBadRequest, err
		}
	}
	displayName := strings.TrimSpace(opts.DisplayName)
	mode := opts.Mode
	enabled := opts.Enabled
	if mode == domain.ChannelModeManaged && s.channels != nil && !s.channels.HasPlugin(pluginID) {
		return domain.ChannelInstance{}, "", "", http.StatusBadRequest, fmt.Errorf("unknown built-in channel plugin %q", pluginID)
	}
	cleanCfg, extractedSecrets := s.splitConfigAndSecrets(pluginID, opts.Config, opts.Secrets)
	ownerExternalID := strings.TrimSpace(opts.OwnerExternalID)
	if ownerExternalID == "" {
		if rawOpenID, ok := cleanCfg["owner_open_id"].(string); ok {
			ownerExternalID = strings.TrimSpace(rawOpenID)
		}
	} else if pluginID == "feishu" {
		cleanCfg["owner_open_id"] = ownerExternalID
	}
	if opts.IsSystemDefault && ownerExternalID == "" {
		return domain.ChannelInstance{}, "", "", http.StatusBadRequest, errors.New("unpaired channel instance cannot be set as system default")
	}
	accessPolicy := domain.NormalizeChannelAccessPolicy(opts.AccessPolicy)
	execMode := domain.NormalizeAssistantExecMode(opts.AssistantExecMode)
	if accessPolicy == domain.ChannelAccessWhitelistAssistant && execMode == domain.AssistantExecModeLocalReadOnly && !opts.AssistantRiskAccepted {
		return domain.ChannelInstance{}, "", "", http.StatusBadRequest, errors.New("assistant_exec_mode=local_readonly requires assistant_risk_accepted=true")
	}
	assistantMaskID := strings.TrimSpace(opts.AssistantMaskID)
	if assistantMaskID != "" {
		if mErr := s.validateExternalSafeAssistantMask(ctx, scope, assistantMaskID); mErr != nil {
			return domain.ChannelInstance{}, "", "", statusForDomainErr(mErr), mErr
		}
	}
	spaceID := s.resolveChannelSpaceFromMap(ctx, scope, cleanCfg)
	wlBytes, wlErr := s.encodeAndValidateAssistantWhitelist(ctx, scope, spaceID, opts.AssistantWhitelist)
	if wlErr != nil {
		return domain.ChannelInstance{}, "", "", statusForDomainErr(wlErr), wlErr
	}
	cfgBytes, err := json.Marshal(cleanCfg)
	if err != nil {
		return domain.ChannelInstance{}, "", "", http.StatusBadRequest, fmt.Errorf("encode config: %w", err)
	}

	// Capture any previous system default so its managed runtime can be synced if ownership shifts.
	var prevDefault domain.ChannelInstance
	hasPrevDefault := false
	if opts.IsSystemDefault {
		if pd, ok, pdErr := s.store.Channels().GetSystemDefaultChannelInstance(ctx, scope); pdErr == nil && ok {
			prevDefault = pd
			hasPrevDefault = true
		}
	}

	// Mint a dedicated revocable Hub bridge token scoped strictly to channel:bridge (A11.4).
	tokName := fmt.Sprintf("bridge:%s:%s", pluginID, instanceKey)
	issued, err := s.auth.CreateAccessToken(ctx, scope, tokName, []string{vault.ScopeChannelBridge}, 0)
	if err != nil {
		return domain.ChannelInstance{}, "", "", http.StatusInternalServerError, fmt.Errorf("mint bridge token: %w", err)
	}

	if len(extractedSecrets) > 0 && s.secrets == nil {
		s.rollbackChannelToken(ctx, scope, issued.Record.ID)
		return domain.ChannelInstance{}, "", "", http.StatusServiceUnavailable, errors.New("vault secret store unavailable")
	}
	storedSecretNames := make([]string, 0, len(extractedSecrets)+1)
	if s.secrets != nil {
		if mode == domain.ChannelModeManaged {
			secName := domain.ChannelSecretName(pluginID, instanceKey, domain.ChannelHubTokenSecretKey)
			if err := s.secrets.PutSecret(ctx, scope, domain.ReservedChannelSecretSpace, secName, "managed bridge hub token", []byte(issued.Token)); err != nil {
				s.rollbackChannelToken(ctx, scope, issued.Record.ID)
				return domain.ChannelInstance{}, "", "", http.StatusInternalServerError, fmt.Errorf("seal bridge hub token: %w", err)
			}
			storedSecretNames = append(storedSecretNames, secName)
		}
		for k, v := range extractedSecrets {
			secName := domain.ChannelSecretName(pluginID, instanceKey, k)
			if err := s.secrets.PutSecret(ctx, scope, domain.ReservedChannelSecretSpace, secName, "channel plugin secret", []byte(v)); err != nil {
				s.cleanupChannelSecrets(ctx, scope, storedSecretNames)
				s.rollbackChannelToken(ctx, scope, issued.Record.ID)
				return domain.ChannelInstance{}, "", "", http.StatusInternalServerError, fmt.Errorf("seal channel secret %q: %w", k, err)
			}
			storedSecretNames = append(storedSecretNames, secName)
		}
	}

	now := time.Now().UTC()
	inst := domain.ChannelInstance{
		ID:                     domain.NewID(),
		TenantID:               scope.TenantID,
		OwnerUserID:            scope.UserID,
		PluginID:               pluginID,
		InstanceKey:            instanceKey,
		DisplayName:            displayName,
		MaskID:                 strings.TrimSpace(opts.MaskID),
		Mode:                   mode,
		Enabled:                enabled,
		IsSystemDefault:        opts.IsSystemDefault,
		OwnerExternalID:        ownerExternalID,
		AccessPolicy:           accessPolicy,
		NonOwnerReplyText:      strings.TrimSpace(opts.NonOwnerReplyText),
		AssistantMaskID:        assistantMaskID,
		AssistantExecMode:      execMode,
		AssistantRiskAccepted:  opts.AssistantRiskAccepted,
		AssistantWhitelistJSON: wlBytes,
		ConfigJSON:             cfgBytes,
		HubTokenID:             issued.Record.ID,
		Status:                 domain.ChannelStatusStopped,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	if inst.DisplayName == "" {
		inst.DisplayName = s.resolveDefaultChannelDisplayName(ctx, inst)
	}
	if err := s.store.Channels().CreateChannelInstance(ctx, inst); err != nil {
		s.cleanupChannelSecrets(ctx, scope, storedSecretNames)
		s.rollbackChannelToken(ctx, scope, issued.Record.ID)
		code := http.StatusInternalServerError
		if errors.Is(err, domain.ErrConflict) {
			code = http.StatusConflict
		} else if errors.Is(err, domain.ErrInvalidInput) {
			code = http.StatusBadRequest
		}
		return domain.ChannelInstance{}, "", "", code, err
	}

	if hasPrevDefault && prevDefault.ID != inst.ID {
		s.resyncManagedInstanceBestEffort(ctx, scope, prevDefault.ID)
	}
	if mode == domain.ChannelModeManaged && enabled && s.channels != nil {
		if syncErr := s.channels.SyncInstance(ctx, inst); syncErr != nil {
			obs.Logger(ctx).Warn("sync new channel instance failed", "instance_id", inst.ID, "err", syncErr)
			s.recordChannelStateBestEffort(ctx, scope, inst.ID, domain.ChannelStatusError, syncErr.Error())
			inst.Status = domain.ChannelStatusError
			inst.LastError = syncErr.Error()
		}
	}

	var extTok, extCmd string
	if mode == domain.ChannelModeExternal {
		extTok = issued.Token
		hubURL := s.effectivePublicWebURL()
		if hubURL == "" {
			hubURL = "http://127.0.0.1:9740"
		}
		extCmd = fmt.Sprintf("alex bridge %s --instance %s --hub-url %s --hub-token %s",
			pluginID, instanceKey, hubURL, issued.Token)
	}
	return inst, extTok, extCmd, http.StatusCreated, nil
}

func (s *Server) handleUpdateChannelInstance(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	id := strings.TrimSpace(r.PathValue("id"))
	existing, err := s.store.Channels().GetChannelInstance(r.Context(), scope, id)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		}
		writeJSONError(w, code, err.Error())
		return
	}
	var req openapi.UpdateChannelInstanceRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	prevMaskID := strings.TrimSpace(existing.MaskID)
	clearDisplayName := false
	if req.DisplayName != nil {
		dn := strings.TrimSpace(*req.DisplayName)
		if dn == "" {
			clearDisplayName = true
		} else {
			existing.DisplayName = dn
		}
	}
	if req.MaskId != nil {
		cleanMask := strings.TrimSpace(*req.MaskId)
		if cleanMask != "" {
			if _, mErr := s.store.Masks().GetChannelMask(r.Context(), scope, cleanMask); mErr != nil {
				writeJSONError(w, statusForDomainErr(mErr), "channel mask not found: "+cleanMask)
				return
			}
		}
		existing.MaskID = cleanMask
	}
	if req.Mode != nil {
		switch *req.Mode {
		case openapi.UpdateChannelInstanceRequestModeManaged:
			existing.Mode = domain.ChannelModeManaged
		case openapi.UpdateChannelInstanceRequestModeExternal:
			existing.Mode = domain.ChannelModeExternal
		default:
			writeJSONError(w, http.StatusBadRequest, "mode must be 'managed' or 'external'")
			return
		}
	}
	if req.Enabled != nil {
		existing.Enabled = *req.Enabled
	}
	if req.AccessPolicy != nil {
		switch *req.AccessPolicy {
		case openapi.UpdateChannelInstanceRequestAccessPolicyOwnerOnly:
			existing.AccessPolicy = domain.ChannelAccessOwnerOnly
		case openapi.UpdateChannelInstanceRequestAccessPolicyWhitelistAssistant:
			existing.AccessPolicy = domain.ChannelAccessWhitelistAssistant
		default:
			writeJSONError(w, http.StatusBadRequest, "access_policy must be 'owner_only' or 'whitelist_assistant'")
			return
		}
	}
	if req.NonOwnerReplyText != nil {
		existing.NonOwnerReplyText = strings.TrimSpace(*req.NonOwnerReplyText)
	}
	if req.AssistantMaskId != nil {
		cleanAssistMask := strings.TrimSpace(*req.AssistantMaskId)
		if cleanAssistMask != "" {
			if mErr := s.validateExternalSafeAssistantMask(r.Context(), scope, cleanAssistMask); mErr != nil {
				writeJSONError(w, statusForDomainErr(mErr), mErr.Error())
				return
			}
		}
		existing.AssistantMaskID = cleanAssistMask
	}
	if req.AssistantExecMode != nil {
		switch *req.AssistantExecMode {
		case openapi.UpdateChannelInstanceRequestAssistantExecModeMcpOnly:
			existing.AssistantExecMode = domain.AssistantExecModeMCPOnly
		case openapi.UpdateChannelInstanceRequestAssistantExecModeLocalReadonly:
			existing.AssistantExecMode = domain.AssistantExecModeLocalReadOnly
		default:
			writeJSONError(w, http.StatusBadRequest, "assistant_exec_mode must be 'mcp_only' or 'local_readonly'")
			return
		}
	}
	if req.AssistantRiskAccepted != nil {
		existing.AssistantRiskAccepted = *req.AssistantRiskAccepted
	}
	prevDefaultID := ""
	if req.IsSystemDefault != nil {
		if *req.IsSystemDefault && !existing.IsSystemDefault {
			if pd, ok, pdErr := s.store.Channels().GetSystemDefaultChannelInstance(r.Context(), scope); pdErr == nil && ok && pd.ID != existing.ID {
				prevDefaultID = pd.ID
			}
		}
		existing.IsSystemDefault = *req.IsSystemDefault
	}

	mergedCfg := make(map[string]any)
	if len(existing.ConfigJSON) > 0 {
		if uErr := json.Unmarshal(existing.ConfigJSON, &mergedCfg); uErr != nil {
			mergedCfg = make(map[string]any)
		}
	}
	prevP2PMode := normalizedChannelP2PMode(mergedCfg)
	prevSpace := s.resolveChannelSpaceFromMap(r.Context(), scope, mergedCfg)
	var incomingCfg map[string]any
	if req.Config != nil {
		incomingCfg = *req.Config
	}
	var incomingSecrets map[string]string
	if req.Secrets != nil {
		incomingSecrets = *req.Secrets
	}
	cleanIncoming, extractedSecrets := s.splitConfigAndSecrets(existing.PluginID, incomingCfg, incomingSecrets)
	maps.Copy(mergedCfg, cleanIncoming)
	if req.OwnerExternalId != nil {
		existing.OwnerExternalID = strings.TrimSpace(*req.OwnerExternalId)
		if existing.PluginID == "feishu" {
			mergedCfg["owner_open_id"] = existing.OwnerExternalID
		}
	} else if rawOpenID, hasOpenID := cleanIncoming["owner_open_id"]; hasOpenID {
		if sVal, ok := rawOpenID.(string); ok {
			existing.OwnerExternalID = strings.TrimSpace(sVal)
		}
	} else if existing.OwnerExternalID == "" {
		if sVal, ok := mergedCfg["owner_open_id"].(string); ok {
			existing.OwnerExternalID = strings.TrimSpace(sVal)
		}
	}
	if existing.OwnerExternalID == "" {
		if req.IsSystemDefault != nil && *req.IsSystemDefault {
			writeJSONError(w, http.StatusBadRequest, "unpaired channel instance cannot be set as system default")
			return
		}
		existing.IsSystemDefault = false
	}
	if domain.NormalizeChannelAccessPolicy(existing.AccessPolicy) == domain.ChannelAccessWhitelistAssistant &&
		domain.NormalizeAssistantExecMode(existing.AssistantExecMode) == domain.AssistantExecModeLocalReadOnly &&
		!existing.AssistantRiskAccepted {
		writeJSONError(w, http.StatusBadRequest, "assistant_exec_mode=local_readonly requires assistant_risk_accepted=true")
		return
	}
	if rawSp, ok := mergedCfg["default_space_id"].(string); ok {
		cleanSp := strings.TrimSpace(rawSp)
		mergedCfg["default_space_id"] = cleanSp
		if cleanSp != "" {
			if _, spErr := s.store.Spaces().GetSpace(r.Context(), scope, cleanSp); spErr != nil {
				writeJSONError(w, statusForDomainErr(spErr), "space not found: "+cleanSp)
				return
			}
		}
	}
	if req.AssistantWhitelist != nil {
		nextSpace := s.resolveChannelSpaceFromMap(r.Context(), scope, mergedCfg)
		wlBytes, wlErr := s.encodeAndValidateAssistantWhitelist(r.Context(), scope, nextSpace, req.AssistantWhitelist)
		if wlErr != nil {
			writeJSONError(w, statusForDomainErr(wlErr), wlErr.Error())
			return
		}
		existing.AssistantWhitelistJSON = wlBytes
	}

	cfgBytes, err := json.Marshal(mergedCfg)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("encode config: %v", err))
		return
	}
	if len(extractedSecrets) > 0 {
		if s.secrets == nil {
			writeJSONError(w, http.StatusServiceUnavailable, "vault secret store unavailable")
			return
		}
		for k, v := range extractedSecrets {
			secName := domain.ChannelSecretName(existing.PluginID, existing.InstanceKey, k)
			if err := s.secrets.PutSecret(r.Context(), scope, domain.ReservedChannelSecretSpace, secName, "channel plugin secret", []byte(v)); err != nil {
				writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("seal secret %q: %v", k, err))
				return
			}
		}
	}

	existing.ConfigJSON = cfgBytes
	if clearDisplayName {
		existing.DisplayName = s.resolveDefaultChannelDisplayName(r.Context(), existing)
	}
	existing.UpdatedAt = time.Now().UTC()
	if err := s.store.Channels().UpdateChannelInstance(r.Context(), scope, existing); err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	if prevDefaultID != "" {
		s.resyncManagedInstanceBestEffort(r.Context(), scope, prevDefaultID)
	}
	nextP2PMode := normalizedChannelP2PMode(mergedCfg)
	s.reconcileChannelP2PRoutingOnUpdate(r.Context(), scope, existing, prevSpace, prevMaskID, prevP2PMode, nextP2PMode)
	if s.channels != nil {
		if existing.Mode == domain.ChannelModeManaged && existing.Enabled {
			if syncErr := s.channels.SyncInstance(r.Context(), existing); syncErr != nil {
				s.recordChannelStateBestEffort(r.Context(), scope, existing.ID, domain.ChannelStatusError, syncErr.Error())
				existing.Status = domain.ChannelStatusError
				existing.LastError = syncErr.Error()
			}
		} else {
			if stopErr := s.channels.StopInstance(r.Context(), existing.ID); stopErr != nil {
				obs.Logger(r.Context()).Warn("stop channel instance on update failed", "instance_id", existing.ID, "err", stopErr)
			}
			s.recordChannelStateBestEffort(r.Context(), scope, existing.ID, domain.ChannelStatusStopped, "")
			existing.Status = domain.ChannelStatusStopped
			existing.LastError = ""
		}
	}
	secretIndex := s.configuredChannelSecretsIndex(r.Context(), scope)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.channelInstanceToDTO(existing, secretIndex))
}

func normalizedChannelP2PMode(cfg map[string]any) string {
	if raw, ok := cfg["p2p_mode"].(string); ok && strings.EqualFold(strings.TrimSpace(raw), "main") {
		return "main"
	}
	return "dedicated"
}

func channelInstanceSourceTag(pluginID, instanceKey string) string {
	p := strings.ToLower(strings.TrimSpace(pluginID))
	k := strings.ToLower(strings.TrimSpace(instanceKey))
	if k == "" {
		return p
	}
	return p + ":" + k
}

func (s *Server) resolveChannelSpaceFromMap(ctx context.Context, scope domain.AuthScope, cfg map[string]any) string {
	if cfg != nil {
		if raw, ok := cfg["default_space_id"].(string); ok && strings.TrimSpace(raw) != "" {
			return strings.TrimSpace(raw)
		}
	}
	if s.engine != nil {
		return s.engine.ResolveDefaultSpaceID(ctx, scope)
	}
	return ""
}

// resolveChannelInstanceSpace returns the single source of truth for a channel instance's owning
// Space: the channel's own config.default_space_id, falling back strictly to the active default Space.
func (s *Server) resolveChannelInstanceSpace(ctx context.Context, scope domain.AuthScope, inst domain.ChannelInstance) string {
	var cfg map[string]any
	if len(inst.ConfigJSON) > 0 {
		if err := json.Unmarshal(inst.ConfigJSON, &cfg); err != nil {
			cfg = nil
		}
	}
	return s.resolveChannelSpaceFromMap(ctx, scope, cfg)
}

// reconcileChannelP2PRoutingOnUpdate resets non-threaded P2P channel bindings when an instance's
// p2p_mode or bound space changes, and syncs dedicated thread origin_mask_id when mask_id switches
// (thread_sessions stays keyed by mask_id so native CLI sessions never flip persona mid-session).
func (s *Server) reconcileChannelP2PRoutingOnUpdate(
	ctx context.Context,
	scope domain.AuthScope,
	inst domain.ChannelInstance,
	prevSpace, prevMaskID, prevP2PMode, nextP2PMode string,
) {
	nextMaskID := strings.TrimSpace(inst.MaskID)
	nextSpace := s.resolveChannelInstanceSpace(ctx, scope, inst)
	tag := channelInstanceSourceTag(inst.PluginID, inst.InstanceKey)
	if prevP2PMode != nextP2PMode || (prevSpace != nextSpace && nextSpace != "") {
		bindings, err := s.store.Routing().ListChannelBindingsByChannel(ctx, scope, tag)
		if err != nil {
			obs.Logger(ctx).Warn("list channel bindings during p2p_mode update failed", "channel", tag, "err", err)
		} else {
			for _, b := range bindings {
				if !strings.EqualFold(strings.TrimSpace(b.ChatType), "p2p") || strings.TrimSpace(b.ThreadKey) != "" {
					continue
				}
				if dErr := s.store.Routing().DeleteChannelBinding(ctx, scope, b.Channel, b.SessionKey); dErr != nil {
					obs.Logger(ctx).Warn("reset p2p channel binding on mode update failed", "channel", b.Channel, "session_key", b.SessionKey, "err", dErr)
				}
			}
		}
	} else if prevMaskID != nextMaskID {
		if bindings, err := s.store.Routing().ListChannelBindingsByChannel(ctx, scope, tag); err == nil {
			for _, b := range bindings {
				if strings.TrimSpace(b.MaskIDOverride) != "" {
					continue
				}
				th, tErr := s.store.Threads().GetThread(ctx, scope, b.ActiveThreadID)
				if tErr != nil || th.Kind == domain.ThreadKindMain || th.OriginMaskID == nextMaskID {
					continue
				}
				th.OriginMaskID = nextMaskID
				th.UpdatedAt = time.Now().UTC()
				if uErr := s.store.Threads().UpdateThread(ctx, scope, th); uErr != nil {
					obs.Logger(ctx).Warn("sync thread origin_mask_id on mask update failed", "thread_id", th.ID, "mask_id", nextMaskID, "err", uErr)
				}
			}
		}
	}
	if nextP2PMode == "main" && nextMaskID != "" && s.engine != nil && nextSpace != "" {
		mainTh, err := s.engine.EnsureMainThread(ctx, scope, nextSpace)
		if err != nil {
			obs.Logger(ctx).Warn("ensure main thread on p2p_mode update failed", "space_id", nextSpace, "err", err)
			return
		}
		if strings.TrimSpace(mainTh.OriginMaskID) == "" {
			mainTh.OriginMaskID = nextMaskID
			mainTh.UpdatedAt = time.Now().UTC()
			if uErr := s.store.Threads().UpdateThread(ctx, scope, mainTh); uErr != nil {
				obs.Logger(ctx).Warn("backfill main thread origin_mask_id on p2p_mode update failed", "thread_id", mainTh.ID, "mask_id", nextMaskID, "err", uErr)
			}
		}
	}
}

func (s *Server) handleDeleteChannelInstance(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	id := strings.TrimSpace(r.PathValue("id"))
	existing, err := s.store.Channels().GetChannelInstance(r.Context(), scope, id)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		}
		writeJSONError(w, code, err.Error())
		return
	}
	if s.channels != nil {
		if stopErr := s.channels.StopInstance(r.Context(), existing.ID); stopErr != nil {
			obs.Logger(r.Context()).Warn("stop channel instance before delete failed", "instance_id", existing.ID, "err", stopErr)
		}
	}
	if existing.HubTokenID != "" {
		if _, revErr := s.auth.RevokeAccessToken(r.Context(), scope, existing.HubTokenID); revErr != nil && !errors.Is(revErr, domain.ErrNotFound) {
			obs.Logger(r.Context()).Warn("revoke channel hub token failed", "token_id", existing.HubTokenID, "err", revErr)
		}
		s.broker.DisconnectByAccessToken(scope.TenantID, existing.HubTokenID)
	}
	if s.secrets != nil {
		prefix := existing.PluginID + "." + existing.InstanceKey + "."
		if metas, lErr := s.secrets.ListSecrets(r.Context(), scope, domain.ReservedChannelSecretSpace); lErr == nil {
			for _, m := range metas {
				if strings.HasPrefix(m.Name, prefix) {
					if dErr := s.secrets.DeleteSecret(r.Context(), scope, domain.ReservedChannelSecretSpace, m.Name); dErr != nil && !errors.Is(dErr, domain.ErrNotFound) {
						obs.Logger(r.Context()).Warn("delete channel secret failed", "secret", m.Name, "err", dErr)
					}
				}
			}
		}
	}
	if err := s.store.Channels().DeleteChannelInstance(r.Context(), scope, existing.ID); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleStartChannelInstance(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	s.setChannelInstanceEnabled(w, r, scope, true)
}

func (s *Server) handleStopChannelInstance(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	s.setChannelInstanceEnabled(w, r, scope, false)
}

func (s *Server) setChannelInstanceEnabled(w http.ResponseWriter, r *http.Request, scope domain.AuthScope, enable bool) {
	id := strings.TrimSpace(r.PathValue("id"))
	inst, err := s.store.Channels().GetChannelInstance(r.Context(), scope, id)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		}
		writeJSONError(w, code, err.Error())
		return
	}
	inst.Enabled = enable
	inst.UpdatedAt = time.Now().UTC()
	if err := s.store.Channels().UpdateChannelInstance(r.Context(), scope, inst); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.channels != nil && inst.Mode == domain.ChannelModeManaged {
		if enable {
			if syncErr := s.channels.SyncInstance(r.Context(), inst); syncErr != nil {
				s.recordChannelStateBestEffort(r.Context(), scope, inst.ID, domain.ChannelStatusError, syncErr.Error())
				inst.Status = domain.ChannelStatusError
				inst.LastError = syncErr.Error()
			}
		} else {
			if stopErr := s.channels.StopInstance(r.Context(), inst.ID); stopErr != nil {
				obs.Logger(r.Context()).Warn("stop channel instance failed", "instance_id", inst.ID, "err", stopErr)
			}
			s.recordChannelStateBestEffort(r.Context(), scope, inst.ID, domain.ChannelStatusStopped, "")
			inst.Status = domain.ChannelStatusStopped
			inst.LastError = ""
		}
	}
	secretIndex := s.configuredChannelSecretsIndex(r.Context(), scope)
	writeJSON(w, http.StatusOK, s.channelInstanceToDTO(inst, secretIndex))
}

func (s *Server) handleTestChannelInstance(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	if s.channels == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "channel plugin controller unavailable")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	inst, err := s.store.Channels().GetChannelInstance(r.Context(), scope, id)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		}
		writeJSONError(w, code, err.Error())
		return
	}
	var req openapi.TestChannelInstanceRequest
	if r.ContentLength != 0 {
		if err := readJSON(w, r, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	sendPreview := req.SendPreview == nil || *req.SendPreview
	var targetOpenID string
	if req.TargetOpenId != nil {
		targetOpenID = strings.TrimSpace(*req.TargetOpenId)
	}
	res, err := s.channels.TestInstance(r.Context(), inst, sendPreview, targetOpenID)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	dto := openapi.ChannelTestResultDTO{
		Ok:     res.OK,
		Detail: res.Detail,
	}
	if res.BotName != "" {
		v := res.BotName
		dto.BotName = &v
	}
	if res.BotOpenID != "" {
		v := res.BotOpenID
		dto.BotOpenId = &v
	}
	if res.MessageID != "" {
		v := res.MessageID
		dto.MessageId = &v
	}
	writeJSON(w, http.StatusOK, dto)
}

func (s *Server) handleHeartbeatChannelInstance(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	id := strings.TrimSpace(r.PathValue("id"))
	if cp := channelPrincipalFromCtx(r.Context()); cp != nil && cp.InstanceID != id {
		s.metrics.SecurityDenials.WithLabelValues("channel_instance_mismatch").Inc()
		writeJSONError(w, http.StatusForbidden, "channel bridge token does not own this instance")
		return
	}
	var req openapi.ChannelHeartbeatRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var status domain.ChannelStatus
	switch req.Status {
	case openapi.ChannelHeartbeatRequestStatusStopped:
		status = domain.ChannelStatusStopped
	case openapi.ChannelHeartbeatRequestStatusStarting:
		status = domain.ChannelStatusStarting
	case openapi.ChannelHeartbeatRequestStatusConnected:
		status = domain.ChannelStatusConnected
	case openapi.ChannelHeartbeatRequestStatusError:
		status = domain.ChannelStatusError
	default:
		writeJSONError(w, http.StatusBadRequest, "invalid status")
		return
	}
	var lastErr string
	if req.LastError != nil {
		lastErr = *req.LastError
	}
	now := time.Now().UTC()
	if err := s.store.Channels().UpdateChannelRuntimeState(r.Context(), scope, id, status, lastErr, &now); err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		}
		writeJSONError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, openapi.StatusResponse{Status: "ok"})
}

func (s *Server) handleStartChannelWizard(w http.ResponseWriter, r *http.Request, _ domain.AuthScope) {
	if s.channels == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "channel plugin controller unavailable")
		return
	}
	pluginID, err := validateChannelKey("plugin_id", r.PathValue("plugin_id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req openapi.StartChannelWizardRequest
	if r.ContentLength != 0 {
		if err := readJSON(w, r, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	botName := "Alex"
	if req.BotName != nil && strings.TrimSpace(*req.BotName) != "" {
		botName = strings.TrimSpace(*req.BotName)
	}
	sess, err := s.channels.StartWizard(r.Context(), pluginID, botName)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	dto := openapi.ChannelWizardSessionDTO{
		SessionId:   sess.SessionID,
		PluginId:    sess.PluginID,
		CreateUrl:   sess.CreateURL,
		ExpiresAt:   sess.ExpiresAt,
		IntervalSec: sess.IntervalSec,
	}
	if sess.UserCode != "" {
		v := sess.UserCode
		dto.UserCode = &v
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, dto)
}

func (s *Server) handlePollChannelWizard(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	if s.channels == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "channel plugin controller unavailable")
		return
	}
	pluginID, err := validateChannelKey("plugin_id", r.PathValue("plugin_id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	sessionID := strings.TrimSpace(r.PathValue("session_id"))
	if sessionID == "" {
		writeJSONError(w, http.StatusBadRequest, "session_id required")
		return
	}
	var req openapi.PollChannelWizardRequest
	if r.ContentLength != 0 {
		if err := readJSON(w, r, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	res, err := s.channels.PollWizard(r.Context(), pluginID, sessionID)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, domain.ErrNotFound) {
			code = http.StatusNotFound
		}
		writeJSONError(w, code, err.Error())
		return
	}
	resp := openapi.ChannelWizardPollResponse{
		Status: openapi.ChannelWizardPollResponseStatus(res.Status),
	}
	if res.Message != "" {
		v := res.Message
		resp.Message = &v
	}
	if res.BotName != "" {
		v := res.BotName
		resp.BotName = &v
	}
	if res.BotOpenID != "" {
		v := res.BotOpenID
		resp.BotOpenId = &v
	}
	if res.Status == "completed" {
		var key string
		if req.InstanceKey != nil {
			key = strings.TrimSpace(*req.InstanceKey)
		}
		displayName := res.BotName
		if req.DisplayName != nil && strings.TrimSpace(*req.DisplayName) != "" {
			displayName = strings.TrimSpace(*req.DisplayName)
		}
		enabled := req.Enabled == nil || *req.Enabled
		mergedCfg := make(map[string]any)
		if req.Config != nil {
			maps.Copy(mergedCfg, *req.Config)
		}
		maps.Copy(mergedCfg, res.Config)
		inst, _, _, code, cErr := s.createChannelInstanceCore(r.Context(), scope, channelInstanceCreateOpts{
			PluginID:     pluginID,
			InstanceKey:  key,
			DisplayName:  displayName,
			Mode:         domain.ChannelModeManaged,
			Enabled:      enabled,
			AccessPolicy: domain.ChannelAccessOwnerOnly,
			Config:       mergedCfg,
			Secrets:      res.Secrets,
		})
		if cErr != nil {
			writeJSONError(w, code, cErr.Error())
			return
		}
		dto := s.channelInstanceToDTO(inst, s.configuredChannelSecretsIndex(r.Context(), scope))
		resp.Instance = &dto
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleGetHubSettings(w http.ResponseWriter, _ *http.Request, _ domain.AuthScope) {
	writeJSON(w, http.StatusOK, s.buildHubSettingsDTO())
}

func (s *Server) handleUpdateHubSettings(w http.ResponseWriter, r *http.Request, _ domain.AuthScope) {
	var req openapi.UpdateHubSettingsRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	publicURL := s.effectivePublicWebURL()
	if req.PublicWebUrl != nil {
		clean := strings.TrimRight(strings.TrimSpace(*req.PublicWebUrl), "/")
		if clean != "" {
			u, err := url.Parse(clean)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				writeJSONError(w, http.StatusBadRequest, "public_web_url must be a valid http:// or https:// URL")
				return
			}
		}
		publicURL = clean
	}
	limits := engine.BudgetLimits{}
	if s.engine != nil {
		limits = s.engine.BudgetLimits()
	}
	if req.MaxRunCostUsd != nil {
		if *req.MaxRunCostUsd < 0 {
			writeJSONError(w, http.StatusBadRequest, "max_run_cost_usd must be >= 0")
			return
		}
		limits.MaxRunCostUSD = float64(*req.MaxRunCostUsd)
	}
	if req.MaxMatterCostUsd != nil {
		if *req.MaxMatterCostUsd < 0 {
			writeJSONError(w, http.StatusBadRequest, "max_matter_cost_usd must be >= 0")
			return
		}
		limits.MaxMatterCostUSD = float64(*req.MaxMatterCostUsd)
	}
	if req.MaxDailyCostUsd != nil {
		if *req.MaxDailyCostUsd < 0 {
			writeJSONError(w, http.StatusBadRequest, "max_daily_cost_usd must be >= 0")
			return
		}
		limits.MaxDailyCostUSD = float64(*req.MaxDailyCostUsd)
	}

	if s.settingsPersister != nil {
		if err := s.settingsPersister.SaveRuntimeSettings(publicURL, limits.MaxRunCostUSD, limits.MaxMatterCostUSD, limits.MaxDailyCostUSD); err != nil {
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("persist config.toml: %v", err))
			return
		}
	}
	s.settingsMu.Lock()
	s.publicWebURL = publicURL
	s.settingsMu.Unlock()
	if s.engine != nil {
		s.engine.SetBudgetLimits(limits)
	}
	if s.channels != nil {
		s.channels.SetDefaultWebURL(publicURL)
	}
	writeJSON(w, http.StatusOK, s.buildHubSettingsDTO())
}

func (s *Server) effectivePublicWebURL() string {
	s.settingsMu.RLock()
	defer s.settingsMu.RUnlock()
	return s.publicWebURL
}

func (s *Server) buildHubSettingsDTO() openapi.HubSettingsDTO {
	limits := engine.BudgetLimits{}
	if s.engine != nil {
		limits = s.engine.BudgetLimits()
	}
	listen := s.cfg.ListenAddr
	if listen == "" {
		listen = "127.0.0.1:9740"
	}
	return openapi.HubSettingsDTO{
		HubId:              s.cfg.HubID,
		ListenAddr:         listen,
		PublicWebUrl:       s.effectivePublicWebURL(),
		MaxRunCostUsd:      float32(limits.MaxRunCostUSD),
		MaxMatterCostUsd:   float32(limits.MaxMatterCostUSD),
		MaxDailyCostUsd:    float32(limits.MaxDailyCostUSD),
		SecureCookie:       s.cfg.SecureCookie,
		MetricsAuthEnabled: s.cfg.MetricsAdminTok != "",
		TrustedProxyCount:  len(s.cfg.TrustedProxies),
		AllowStdioMcp:      s.cfg.AllowStdioMCP,
	}
}

func (s *Server) splitConfigAndSecrets(pluginID string, cfgMap map[string]any, secretMap map[string]string) (map[string]any, map[string]string) {
	var knownSecretKeys []string
	if s.channels != nil {
		knownSecretKeys = s.channels.SecretKeys(pluginID)
	}
	cleanCfg := make(map[string]any, len(cfgMap))
	secrets := make(map[string]string, len(secretMap))
	for k, v := range cfgMap {
		if slices.Contains(knownSecretKeys, k) || isLikelySecretKey(k) {
			if str, ok := v.(string); ok && strings.TrimSpace(str) != "" {
				secrets[k] = strings.TrimSpace(str)
			}
			continue
		}
		cleanCfg[k] = v
	}
	for k, v := range secretMap {
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		if key != "" && val != "" && key != domain.ChannelHubTokenSecretKey {
			secrets[key] = val
		}
	}
	return cleanCfg, secrets
}

func isLikelySecretKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	return strings.Contains(lower, "secret") || strings.Contains(lower, "password") || strings.HasSuffix(lower, "_token")
}

func generateChannelInstanceKey() (string, error) {
	var buf [5]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate instance_key: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}

func (s *Server) resolveDefaultChannelDisplayName(ctx context.Context, inst domain.ChannelInstance) string {
	fallback := inst.PluginID + ":" + inst.InstanceKey
	if inst.Mode != domain.ChannelModeManaged || s.channels == nil {
		return fallback
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := s.channels.TestInstance(probeCtx, inst, false, "")
	if err == nil && strings.TrimSpace(res.BotName) != "" {
		return strings.TrimSpace(res.BotName)
	}
	return fallback
}

func (s *Server) rollbackChannelToken(ctx context.Context, scope domain.AuthScope, tokenID string) {
	if _, err := s.auth.RevokeAccessToken(ctx, scope, tokenID); err != nil && !errors.Is(err, domain.ErrNotFound) {
		obs.Logger(ctx).Warn("rollback channel access token failed", "token_id", tokenID, "err", err)
	}
}

func (s *Server) recordChannelStateBestEffort(ctx context.Context, scope domain.AuthScope, id string, status domain.ChannelStatus, lastErr string) {
	if err := s.store.Channels().UpdateChannelRuntimeState(ctx, scope, id, status, lastErr, nil); err != nil {
		obs.Logger(ctx).Warn("update channel runtime state failed", "instance_id", id, "err", err)
	}
}

func (s *Server) cleanupChannelSecrets(ctx context.Context, scope domain.AuthScope, names []string) {
	if s.secrets == nil {
		return
	}
	for _, n := range names {
		if err := s.secrets.DeleteSecret(ctx, scope, domain.ReservedChannelSecretSpace, n); err != nil && !errors.Is(err, domain.ErrNotFound) {
			obs.Logger(ctx).Warn("cleanup channel secret failed", "secret", n, "err", err)
		}
	}
}

func (s *Server) configuredChannelSecretsIndex(ctx context.Context, scope domain.AuthScope) map[string][]string {
	idx := make(map[string][]string)
	if s.secrets == nil {
		return idx
	}
	metas, err := s.secrets.ListSecrets(ctx, scope, domain.ReservedChannelSecretSpace)
	if err != nil {
		return idx
	}
	for _, m := range metas {
		parts := strings.SplitN(m.Name, ".", 3)
		if len(parts) != 3 || parts[2] == domain.ChannelHubTokenSecretKey {
			continue
		}
		key := parts[0] + "." + parts[1]
		idx[key] = append(idx[key], parts[2])
	}
	for k := range idx {
		slices.Sort(idx[k])
	}
	return idx
}

func (s *Server) channelInstanceToDTO(inst domain.ChannelInstance, secretIndex map[string][]string) openapi.ChannelInstanceDTO {
	cfg := make(map[string]any)
	if len(inst.ConfigJSON) > 0 {
		if err := json.Unmarshal(inst.ConfigJSON, &cfg); err != nil {
			cfg = make(map[string]any)
		}
	}
	// Defense in depth: strip any key resembling a secret before serialization.
	for k := range cfg {
		if isLikelySecretKey(k) {
			delete(cfg, k)
		}
	}
	status := inst.Status
	lastErr := inst.LastError
	hb := inst.LastHeartbeatAt
	bindingCount := 0
	if s.channels != nil && inst.Mode == domain.ChannelModeManaged {
		if live, ok := s.channels.LiveStats(inst.ID); ok {
			status = live.Status
			lastErr = live.LastError
			bindingCount = live.BindingCount
			if live.LastHeartbeat != nil {
				hb = live.LastHeartbeat
			}
		}
	}
	confSecrets := secretIndex[inst.PluginID+"."+inst.InstanceKey]
	if confSecrets == nil {
		confSecrets = []string{}
	}
	dto := openapi.ChannelInstanceDTO{
		Id:                inst.ID,
		PluginId:          inst.PluginID,
		InstanceKey:       inst.InstanceKey,
		DisplayName:       inst.DisplayName,
		SourceChannel:     inst.SourceChannelTag(),
		Mode:              openapi.ChannelInstanceDTOMode(inst.Mode),
		Enabled:           inst.Enabled,
		IsSystemDefault:   inst.IsSystemDefault,
		Config:            cfg,
		ConfiguredSecrets: confSecrets,
		Status:            openapi.ChannelInstanceDTOStatus(status),
		BindingCount:      bindingCount,
		LastHeartbeatAt:   hb,
		CreatedAt:         inst.CreatedAt,
		UpdatedAt:         inst.UpdatedAt,
	}
	if inst.MaskID != "" {
		v := inst.MaskID
		dto.MaskId = &v
	}
	if ownerExt := strings.TrimSpace(inst.OwnerExternalID); ownerExt != "" {
		dto.OwnerExternalId = &ownerExt
	}
	policy := openapi.ChannelInstanceDTOAccessPolicy(domain.NormalizeChannelAccessPolicy(inst.AccessPolicy))
	dto.AccessPolicy = &policy
	if replyText := strings.TrimSpace(inst.NonOwnerReplyText); replyText != "" {
		dto.NonOwnerReplyText = &replyText
	}
	if assistMask := strings.TrimSpace(inst.AssistantMaskID); assistMask != "" {
		dto.AssistantMaskId = &assistMask
	}
	execMode := openapi.ChannelInstanceDTOAssistantExecMode(domain.NormalizeAssistantExecMode(inst.AssistantExecMode))
	dto.AssistantExecMode = &execMode
	riskAck := inst.AssistantRiskAccepted
	dto.AssistantRiskAccepted = &riskAck
	wl := engine.ParseAssistantWhitelist(inst.AssistantWhitelistJSON)
	wlDTO := assistantWhitelistToDTO(wl)
	dto.AssistantWhitelist = &wlDTO
	if s.channels != nil {
		variant := s.channels.InstanceIconVariant(inst.PluginID, cfg)
		if iconURL := s.channelPluginIconURL(inst.PluginID, variant); iconURL != "" {
			dto.IconUrl = &iconURL
		}
	}
	if inst.HubTokenID != "" {
		v := inst.HubTokenID
		dto.HubTokenId = &v
	}
	if lastErr != "" {
		v := lastErr
		dto.LastError = &v
	}
	return dto
}

func assistantWhitelistToDTO(wl domain.AssistantWhitelistConfig) openapi.AssistantWhitelistDTO {
	brainPaths := wl.BrainPaths
	if brainPaths == nil {
		brainPaths = []string{}
	}
	mcpTools := wl.MCPTools
	if mcpTools == nil {
		mcpTools = []string{}
	}
	skills := wl.Skills
	if skills == nil {
		skills = []string{}
	}
	turns := domain.ClampJevContextTurns(wl.JevContextTurns)
	fallback := openapi.AssistantWhitelistDTOJevTimeoutFallback(domain.NormalizeJevTimeoutFallback(wl.JevTimeoutFallback))
	dto := openapi.AssistantWhitelistDTO{
		BrainPaths:         &brainPaths,
		McpTools:           &mcpTools,
		Skills:             &skills,
		JevContextTurns:    &turns,
		JevTimeoutFallback: &fallback,
	}
	if md := strings.TrimSpace(wl.ResponseMarkdown); md != "" {
		dto.ResponseMarkdown = &md
	}
	if fb := strings.TrimSpace(wl.FallbackReplyText); fb != "" {
		dto.FallbackReplyText = &fb
	}
	return dto
}

func (s *Server) validateExternalSafeAssistantMask(ctx context.Context, scope domain.AuthScope, maskID string) error {
	mask, err := s.store.Masks().GetChannelMask(ctx, scope, maskID)
	if err != nil {
		return fmt.Errorf("assistant_mask_id not found (%s): %w", maskID, err)
	}
	if mask.Visibility != domain.VisibilityExternalSafe {
		return fmt.Errorf("assistant_mask_id %q must have visibility=external_safe (got %q): %w", maskID, mask.Visibility, domain.ErrInvalidInput)
	}
	return nil
}

func (s *Server) encodeAndValidateAssistantWhitelist(
	ctx context.Context,
	scope domain.AuthScope,
	spaceID string,
	in *openapi.AssistantWhitelistDTO,
) ([]byte, error) {
	if in == nil {
		return []byte("{}"), nil
	}
	wl := domain.AssistantWhitelistConfig{
		JevContextTurns:    domain.DefaultJevContextTurns,
		JevTimeoutFallback: domain.JevFallbackPoliteDefer,
	}
	if in.ResponseMarkdown != nil {
		wl.ResponseMarkdown = strings.TrimSpace(*in.ResponseMarkdown)
	}
	if in.FallbackReplyText != nil {
		wl.FallbackReplyText = strings.TrimSpace(*in.FallbackReplyText)
	}
	if in.JevContextTurns != nil {
		wl.JevContextTurns = domain.ClampJevContextTurns(*in.JevContextTurns)
	}
	if in.JevTimeoutFallback != nil && *in.JevTimeoutFallback != "" {
		switch *in.JevTimeoutFallback {
		case openapi.PoliteDefer:
			wl.JevTimeoutFallback = domain.JevFallbackPoliteDefer
		case openapi.DeterministicOnly:
			wl.JevTimeoutFallback = domain.JevFallbackDeterministicOnly
		default:
			return nil, fmt.Errorf("jev_timeout_fallback must be 'polite_defer' or 'deterministic_only': %w", domain.ErrInvalidInput)
		}
	}
	var cat engine.AssistantWhitelistCatalog
	hasCatalog := false
	if s.engine != nil {
		cat = s.engine.ListAssistantWhitelistCatalog(ctx, scope, spaceID)
		hasCatalog = true
	}
	selectableDocs := make(map[string]bool)
	knownLockedDocs := make(map[string]string)
	for _, d := range cat.BrainDocs {
		if d.Selectable {
			selectableDocs[d.Path] = true
		} else {
			knownLockedDocs[d.Path] = d.Reason
		}
	}
	selectableSkills := make(map[string]bool)
	for _, sk := range cat.Skills {
		if sk.Selectable {
			selectableSkills[sk.Path] = true
		} else {
			knownLockedDocs[sk.Path] = sk.Reason
		}
	}
	selectableTools := make(map[string]bool)
	for _, t := range cat.MCPTools {
		if t.Selectable {
			selectableTools[t.Name] = true
		}
	}
	if in.BrainPaths != nil {
		for _, raw := range *in.BrainPaths {
			p := strings.TrimSpace(raw)
			if p == "" {
				continue
			}
			clean := strings.TrimPrefix(p, "/")
			if strings.HasPrefix(clean, "me/") || strings.HasPrefix(clean, "masks/") || strings.HasPrefix(clean, "agents/") {
				return nil, fmt.Errorf("protected brain path %q cannot be whitelisted: %w", p, domain.ErrInvalidInput)
			}
			if reason, locked := knownLockedDocs[p]; locked {
				return nil, fmt.Errorf("brain path %q is not external_safe (%s): %w", p, reason, domain.ErrInvalidInput)
			}
			if hasCatalog && !selectableDocs[p] {
				return nil, fmt.Errorf("brain path %q is not an external_safe document in space %q: %w", p, spaceID, domain.ErrInvalidInput)
			}
			if !slices.Contains(wl.BrainPaths, p) {
				wl.BrainPaths = append(wl.BrainPaths, p)
			}
		}
	}
	if in.Skills != nil {
		for _, raw := range *in.Skills {
			p := strings.TrimSpace(raw)
			if p == "" {
				continue
			}
			if reason, locked := knownLockedDocs[p]; locked {
				return nil, fmt.Errorf("skill path %q is not external_safe (%s): %w", p, reason, domain.ErrInvalidInput)
			}
			if hasCatalog && !selectableSkills[p] {
				return nil, fmt.Errorf("skill path %q is not an external_safe skill in space %q: %w", p, spaceID, domain.ErrInvalidInput)
			}
			if !slices.Contains(wl.Skills, p) {
				wl.Skills = append(wl.Skills, p)
			}
		}
	}
	if in.McpTools != nil {
		for _, raw := range *in.McpTools {
			name := strings.TrimSpace(raw)
			if name == "" {
				continue
			}
			if hasCatalog && !selectableTools[name] {
				return nil, fmt.Errorf("mcp tool %q is not an external_safe read-only tool: %w", name, domain.ErrInvalidInput)
			}
			if !slices.Contains(wl.MCPTools, name) {
				wl.MCPTools = append(wl.MCPTools, name)
			}
		}
	}
	raw, err := json.Marshal(wl)
	if err != nil {
		return nil, fmt.Errorf("encode assistant whitelist: %w", err)
	}
	return raw, nil
}

func (s *Server) resyncManagedInstanceBestEffort(ctx context.Context, scope domain.AuthScope, instanceID string) {
	if s.channels == nil || strings.TrimSpace(instanceID) == "" {
		return
	}
	inst, err := s.store.Channels().GetChannelInstance(ctx, scope, instanceID)
	if err != nil || inst.Mode != domain.ChannelModeManaged || !inst.Enabled {
		return
	}
	if syncErr := s.channels.SyncInstance(ctx, inst); syncErr != nil {
		obs.Logger(ctx).Warn("resync managed channel instance failed", "instance_id", inst.ID, "err", syncErr)
	}
}

func (s *Server) handleSetSystemDefaultChannel(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	id := strings.TrimSpace(r.PathValue("id"))
	var req openapi.SetSystemDefaultChannelRequest
	if r.Body != nil {
		if err := readJSON(w, r, &req); err != nil && !errors.Is(err, io.EOF) {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	enable := req.Enabled == nil || *req.Enabled

	var prevDefaultID string
	if pd, ok, pdErr := s.store.Channels().GetSystemDefaultChannelInstance(r.Context(), scope); pdErr == nil && ok {
		prevDefaultID = pd.ID
	}

	now := time.Now().UTC()
	if enable {
		if err := s.store.Channels().SetSystemDefaultChannelInstance(r.Context(), scope, id, now); err != nil {
			writeJSONError(w, statusForDomainErr(err), err.Error())
			return
		}
	} else {
		cur, err := s.store.Channels().GetChannelInstance(r.Context(), scope, id)
		if err != nil {
			writeJSONError(w, statusForDomainErr(err), err.Error())
			return
		}
		if cur.IsSystemDefault {
			if err := s.store.Channels().SetSystemDefaultChannelInstance(r.Context(), scope, "", now); err != nil {
				writeJSONError(w, statusForDomainErr(err), err.Error())
				return
			}
		}
	}
	updated, err := s.store.Channels().GetChannelInstance(r.Context(), scope, id)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	if prevDefaultID != "" && prevDefaultID != updated.ID {
		s.resyncManagedInstanceBestEffort(r.Context(), scope, prevDefaultID)
	}
	s.resyncManagedInstanceBestEffort(r.Context(), scope, updated.ID)

	secretIndex := s.configuredChannelSecretsIndex(r.Context(), scope)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.channelInstanceToDTO(updated, secretIndex))
}

func (s *Server) handleGetAssistantCatalog(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	id := strings.TrimSpace(r.PathValue("id"))
	inst, err := s.store.Channels().GetChannelInstance(r.Context(), scope, id)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	if s.engine == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "engine unavailable")
		return
	}
	spaceID := s.resolveChannelInstanceSpace(r.Context(), scope, inst)
	cat := s.engine.ListAssistantWhitelistCatalog(r.Context(), scope, spaceID)

	toDocDTOs := func(in []engine.AssistantCatalogDoc) []openapi.AssistantCatalogDocDTO {
		out := make([]openapi.AssistantCatalogDocDTO, 0, len(in))
		for _, d := range in {
			dto := openapi.AssistantCatalogDocDTO{
				Path:       d.Path,
				Title:      d.Title,
				Category:   d.Category,
				Visibility: d.Visibility,
				Selectable: d.Selectable,
			}
			if d.Reason != "" {
				r := d.Reason
				dto.Reason = &r
			}
			out = append(out, dto)
		}
		return out
	}
	tools := make([]openapi.AssistantCatalogToolDTO, 0, len(cat.MCPTools))
	for _, t := range cat.MCPTools {
		dto := openapi.AssistantCatalogToolDTO{
			Name:         t.Name,
			Source:       t.Source,
			Description:  t.Description,
			ReadOnly:     t.ReadOnly,
			ExternalSafe: t.External,
			Selectable:   t.Selectable,
		}
		if t.Reason != "" {
			r := t.Reason
			dto.Reason = &r
		}
		tools = append(tools, dto)
	}
	writeJSON(w, http.StatusOK, openapi.AssistantWhitelistCatalogDTO{
		BrainDocs: toDocDTOs(cat.BrainDocs),
		McpTools:  tools,
		Skills:    toDocDTOs(cat.Skills),
	})
}

func (s *Server) handleGenerateAssistantConfig(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	id := strings.TrimSpace(r.PathValue("id"))
	var req openapi.GenerateAssistantConfigRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.engine == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "engine unavailable")
		return
	}
	gen, err := s.engine.GenerateAssistantConfigFromNL(r.Context(), scope, id, req.Prompt)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	recBrain := gen.RecommendedBrainPaths
	if recBrain == nil {
		recBrain = []string{}
	}
	recTools := gen.RecommendedMCPTools
	if recTools == nil {
		recTools = []string{}
	}
	resp := openapi.GeneratedAssistantConfigDTO{
		Summary:                gen.Summary,
		AccessPolicy:           openapi.GeneratedAssistantConfigDTOAccessPolicy(gen.AccessPolicy),
		AssistantExecMode:      openapi.GeneratedAssistantConfigDTOAssistantExecMode(gen.AssistantExecMode),
		RequiresRiskAck:        gen.RequiresRiskAck,
		ResponseMarkdown:       gen.ResponseMarkdown,
		Whitelist:              assistantWhitelistToDTO(gen.Whitelist),
		RecommendedBrainPaths:  recBrain,
		RecommendedMcpTools:    recTools,
		UsedModel:              gen.UsedModel,
		DynamicInstanceDisplay: gen.DynamicInstanceDisplay,
	}
	if gen.NonOwnerReplyText != "" {
		v := gen.NonOwnerReplyText
		resp.NonOwnerReplyText = &v
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleListAssistantAudits(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	id := strings.TrimSpace(r.PathValue("id"))
	if _, err := s.store.Channels().GetChannelInstance(r.Context(), scope, id); err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = min(n, 200)
		}
	}
	verdictFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("verdict")))
	senderFilter := strings.TrimSpace(r.URL.Query().Get("sender_id"))
	fetchLimit := limit
	if verdictFilter != "" || senderFilter != "" {
		fetchLimit = 200
	}
	rows, err := s.store.Channels().ListExternalAudits(r.Context(), scope, id, fetchLimit)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	out := make([]openapi.ChannelExternalAuditDTO, 0, len(rows))
	for _, row := range rows {
		if verdictFilter != "" && strings.ToLower(string(row.Verdict)) != verdictFilter {
			continue
		}
		if senderFilter != "" && row.SenderExternalID != senderFilter {
			continue
		}
		dto := openapi.ChannelExternalAuditDTO{
			Id:               row.ID,
			InstanceId:       row.InstanceID,
			SourceChannel:    row.SourceChannel,
			ChatType:         row.ChatType,
			ChatId:           row.ChatID,
			SenderExternalId: row.SenderExternalID,
			SenderDisplay:    row.SenderDisplay,
			ContextTurns:     row.ContextTurns,
			UserText:         row.UserText,
			FinalReply:       row.FinalReply,
			Verdict:          openapi.ChannelExternalAuditDTOVerdict(row.Verdict),
			InputLatencyMs:   row.InputLatencyMS,
			OutputLatencyMs:  row.OutputLatencyMS,
			CreatedAt:        row.CreatedAt,
		}
		if row.DraftReply != "" {
			v := row.DraftReply
			dto.DraftReply = &v
		}
		if row.InputReason != "" {
			v := row.InputReason
			dto.InputReason = &v
		}
		if row.OutputReason != "" {
			v := row.OutputReason
			dto.OutputReason = &v
		}
		out = append(out, dto)
		if len(out) >= limit {
			break
		}
	}
	writeJSON(w, http.StatusOK, openapi.ListExternalAuditsResponse{Audits: out})
}

func (s *Server) handleExternalAssistantReply(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	cp := channelPrincipalFromCtx(r.Context())
	if cp == nil {
		writeJSONError(w, http.StatusForbidden, "external assistant reply requires a bound channel bridge token")
		return
	}
	if s.engine == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "engine unavailable")
		return
	}
	var req openapi.ExternalAssistantReplyRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	chatType := "p2p"
	if req.ChatType != nil && strings.TrimSpace(*req.ChatType) != "" {
		chatType = strings.TrimSpace(*req.ChatType)
	}
	var senderDisplay, msgID string
	if req.SenderDisplay != nil {
		senderDisplay = strings.TrimSpace(*req.SenderDisplay)
	}
	if req.MessageId != nil {
		msgID = strings.TrimSpace(*req.MessageId)
	}
	res, err := s.engine.HandleExternalAssistantReply(r.Context(), scope, engine.ExternalAssistantInput{
		InstanceID:    cp.InstanceID,
		SourceChannel: cp.SourceTag,
		ChatType:      chatType,
		ChatID:        strings.TrimSpace(req.ChatId),
		SenderID:      strings.TrimSpace(req.SenderId),
		SenderDisplay: senderDisplay,
		MessageID:     msgID,
		Text:          req.Text,
	})
	if err != nil {
		code := statusForDomainErr(err)
		if errors.Is(err, domain.ErrUntrustedSender) {
			code = http.StatusForbidden
		}
		writeJSONError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, openapi.ExternalAssistantReplyResponse{
		AuditId:         res.AuditID,
		ReplyText:       res.ReplyText,
		Verdict:         openapi.ExternalAssistantReplyResponseVerdict(res.Verdict),
		InputLatencyMs:  res.InputMS,
		OutputLatencyMs: res.OutputMS,
		ContextTurns:    res.ContextCnt,
	})
}
