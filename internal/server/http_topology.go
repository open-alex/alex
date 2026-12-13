package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/mcp"
	"github.com/open-alex/alex/internal/store/fsroot"
)

type projectRepoSummaryDTO struct {
	ProjectID    string               `json:"project_id"`
	RepositoryID string               `json:"repository_id"`
	Alias        string               `json:"alias"`
	IsPrimary    bool                 `json:"is_primary"`
	CreatedAt    time.Time            `json:"created_at"`
	Repository   repositoryCoreDTO    `json:"repository"`
	Bindings     []repoNodeBindingDTO `json:"bindings"`
}

type projectDTO struct {
	ID              string                         `json:"id"`
	SpaceID         string                         `json:"space_id"`
	Slug            string                         `json:"slug"`
	Title           string                         `json:"title"`
	Description     string                         `json:"description"`
	BrainPath       string                         `json:"brain_path"`
	Status          string                         `json:"status"`
	NodePolicyMode  string                         `json:"node_policy_mode"`
	DefaultRequires map[string]string              `json:"default_requires"`
	NodeBinding     openapi.ResolvedNodeBindingDTO `json:"node_binding"`
	Repositories    []projectRepoSummaryDTO        `json:"repositories"`
	CreatedAt       time.Time                      `json:"created_at"`
	UpdatedAt       time.Time                      `json:"updated_at"`
}

type projectMutationResponseDTO struct {
	Project      projectDTO                         `json:"project"`
	AutoExpanded []openapi.TopologyAutoExpansionDTO `json:"auto_expanded"`
}

type repositoryCoreDTO struct {
	ID                  string     `json:"id"`
	SpaceID             string     `json:"space_id"`
	Slug                string     `json:"slug"`
	Name                string     `json:"name"`
	VCSType             string     `json:"vcs_type"`
	RemoteURL           string     `json:"remote_url"`
	NormalizedRemote    string     `json:"normalized_remote"`
	DefaultBranch       string     `json:"default_branch"`
	ProfilePath         string     `json:"profile_path,omitempty"`
	ProfileTags         []string   `json:"profile_tags,omitempty"`
	ProfileSummary      string     `json:"profile_summary,omitempty"`
	ProfileRevision     string     `json:"profile_revision,omitempty"`
	ProfileNodeID       string     `json:"profile_node_id,omitempty"`
	AutoFetchEnabled    bool       `json:"auto_fetch_enabled"`
	LastFetchedAt       *time.Time `json:"last_fetched_at,omitempty"`
	LastProfiledAt      *time.Time `json:"last_profiled_at,omitempty"`
	LastProfileError    string     `json:"last_profile_error,omitempty"`
	DeepProfileRevision string     `json:"deep_profile_revision,omitempty"`
	DeepProfileStatus   string     `json:"deep_profile_status,omitempty"`
	DeepProfileMatterID string     `json:"deep_profile_matter_id,omitempty"`
	DeepProfiledAt      *time.Time `json:"deep_profiled_at,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

type repoNodeBindingDTO struct {
	ID                    string     `json:"id"`
	RepositoryID          string     `json:"repository_id"`
	NodeID                string     `json:"node_id"`
	MountMode             string     `json:"mount_mode"`
	LocalPath             string     `json:"local_path"`
	EffectivePathHint     string     `json:"effective_path_hint"`
	AccessMode            string     `json:"access_mode"`
	VerifyStatus          string     `json:"verify_status"`
	ResolvedDefaultBranch string     `json:"resolved_default_branch"`
	LastError             string     `json:"last_error"`
	VerifiedAt            *time.Time `json:"verified_at,omitempty"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

type linkedProjectSummaryDTO struct {
	ProjectID string `json:"project_id"`
	Title     string `json:"title"`
	Slug      string `json:"slug"`
	Alias     string `json:"alias"`
	IsPrimary bool   `json:"is_primary"`
}

type repositoryDTO struct {
	repositoryCoreDTO
	Bindings           []repoNodeBindingDTO      `json:"bindings"`
	LinkedProjectCount int64                     `json:"linked_project_count"`
	LinkedProjects     []linkedProjectSummaryDTO `json:"linked_projects"`
}

type repositoryMutationResponseDTO struct {
	Repository   repositoryDTO                      `json:"repository"`
	Reused       bool                               `json:"reused,omitempty"`
	AutoExpanded []openapi.TopologyAutoExpansionDTO `json:"auto_expanded"`
}

type unbindRepositoryNodeResponseDTO struct {
	Repository     repositoryDTO                   `json:"repository"`
	CleanupOutcome *engine.CleanupWorkspaceOutcome `json:"cleanup_outcome,omitempty"`
	CleanupWarning string                          `json:"cleanup_warning,omitempty"`
}

type artifactDTO struct {
	ID         string     `json:"id"`
	SpaceID    string     `json:"space_id"`
	ProjectID  string     `json:"project_id"`
	MatterID   string     `json:"matter_id"`
	RunID      string     `json:"run_id"`
	Visibility string     `json:"visibility"`
	Name       string     `json:"name"`
	MediaType  string     `json:"media_type"`
	SHA256     string     `json:"sha256"`
	SizeBytes  int64      `json:"size_bytes"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	includeArchived := r.URL.Query().Get("include_archived") == "true" || r.URL.Query().Get("include_archived") == "1"
	items, err := s.engine.ListProjects(r.Context(), scope, r.PathValue("id"), includeArchived)
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	out := make([]projectDTO, 0, len(items))
	hubID := s.effectiveHubID()
	for _, it := range items {
		out = append(out, toProjectDTO(hubID, it))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req struct {
		Slug                string            `json:"slug"`
		Title               string            `json:"title"`
		Description         string            `json:"description"`
		BrainPath           string            `json:"brain_path"`
		NodePolicyMode      string            `json:"node_policy_mode"`
		ExplicitNodeIDs     []string          `json:"explicit_node_ids"`
		DefaultRequires     map[string]string `json:"default_requires"`
		InitialRepositories []struct {
			RepositoryID string `json:"repository_id"`
			Alias        string `json:"alias"`
			IsPrimary    bool   `json:"is_primary"`
		} `json:"initial_repositories"`
	}
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	initRepos := make([]engine.LinkProjectRepositoryInput, 0, len(req.InitialRepositories))
	for _, ir := range req.InitialRepositories {
		initRepos = append(initRepos, engine.LinkProjectRepositoryInput{
			RepositoryID: ir.RepositoryID,
			Alias:        ir.Alias,
			IsPrimary:    ir.IsPrimary,
		})
	}
	res, err := s.engine.CreateProject(r.Context(), scope, engine.CreateProjectInput{
		SpaceID:             r.PathValue("id"),
		Slug:                req.Slug,
		Title:               req.Title,
		Description:         req.Description,
		BrainPath:           req.BrainPath,
		NodePolicyMode:      domain.NodePolicyMode(req.NodePolicyMode),
		ExplicitNodeIDs:     req.ExplicitNodeIDs,
		DefaultRequires:     req.DefaultRequires,
		InitialRepositories: initRepos,
	})
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, projectMutationResponseDTO{
		Project:      toProjectDTO(s.effectiveHubID(), res.Project),
		AutoExpanded: toAutoExpansionDTOs(res.AutoExpanded),
	})
}

func (s *Server) handleGetProject(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	view, err := s.engine.GetProject(r.Context(), scope, r.PathValue("id"))
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toProjectDTO(s.effectiveHubID(), view))
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req struct {
		Title           *string           `json:"title"`
		Description     *string           `json:"description"`
		BrainPath       *string           `json:"brain_path"`
		Status          *string           `json:"status"`
		DefaultRequires map[string]string `json:"default_requires"`
	}
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	in := engine.UpdateProjectInput{
		Title:           req.Title,
		Description:     req.Description,
		BrainPath:       req.BrainPath,
		DefaultRequires: req.DefaultRequires,
	}
	if req.Status != nil {
		st := domain.ProjectStatus(*req.Status)
		in.Status = &st
	}
	res, err := s.engine.UpdateProject(r.Context(), scope, r.PathValue("id"), in)
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, projectMutationResponseDTO{
		Project:      toProjectDTO(s.effectiveHubID(), res.Project),
		AutoExpanded: toAutoExpansionDTOs(res.AutoExpanded),
	})
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	if err := s.engine.DeleteProject(r.Context(), scope, r.PathValue("id")); err != nil {
		writeTopologyErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUpdateProjectNodePolicy(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req struct {
		NodePolicyMode  string    `json:"node_policy_mode"`
		ExplicitNodeIDs *[]string `json:"explicit_node_ids"`
	}
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	in := engine.UpdateProjectNodePolicyInput{
		NodePolicyMode:   domain.NodePolicyMode(req.NodePolicyMode),
		HasExplicitNodes: req.ExplicitNodeIDs != nil,
	}
	if req.ExplicitNodeIDs != nil {
		in.ExplicitNodeIDs = *req.ExplicitNodeIDs
	}
	res, err := s.engine.UpdateProjectNodePolicy(r.Context(), scope, r.PathValue("id"), in)
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, projectMutationResponseDTO{
		Project:      toProjectDTO(s.effectiveHubID(), res.Project),
		AutoExpanded: toAutoExpansionDTOs(res.AutoExpanded),
	})
}

func (s *Server) handleLinkProjectRepository(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req struct {
		RepositoryID string `json:"repository_id"`
		Alias        string `json:"alias"`
		IsPrimary    bool   `json:"is_primary"`
	}
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.engine.LinkProjectRepository(r.Context(), scope, r.PathValue("id"), engine.LinkProjectRepositoryInput{
		RepositoryID: req.RepositoryID,
		Alias:        req.Alias,
		IsPrimary:    req.IsPrimary,
	})
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, projectMutationResponseDTO{
		Project:      toProjectDTO(s.effectiveHubID(), res.Project),
		AutoExpanded: toAutoExpansionDTOs(res.AutoExpanded),
	})
}

func (s *Server) handleUnlinkProjectRepository(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	view, err := s.engine.UnlinkProjectRepository(r.Context(), scope, r.PathValue("id"), r.PathValue("repo_id"))
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toProjectDTO(s.effectiveHubID(), view))
}

func (s *Server) handleListRepositories(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	items, err := s.engine.ListRepositories(r.Context(), scope, r.PathValue("id"))
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	out := make([]repositoryDTO, 0, len(items))
	hubID := s.effectiveHubID()
	for _, it := range items {
		out = append(out, toRepositoryDTO(hubID, it))
	}
	writeJSON(w, http.StatusOK, out)
}

type repoBindingReqDTO struct {
	NodeID       string `json:"node_id"`
	MountMode    string `json:"mount_mode"`
	LocalPath    string `json:"local_path"`
	AccessMode   string `json:"access_mode"`
	AllowPending bool   `json:"allow_pending"`
}

func (s *Server) handleCreateRepository(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req struct {
		Slug                string              `json:"slug"`
		Name                string              `json:"name"`
		VCSType             string              `json:"vcs_type"`
		RemoteURL           string              `json:"remote_url"`
		DefaultBranch       string              `json:"default_branch"`
		InitialBindings     []repoBindingReqDTO `json:"initial_bindings"`
		ReuseIfRemoteExists bool                `json:"reuse_if_remote_exists"`
		ProjectID           string              `json:"project_id"`
		Alias               string              `json:"alias"`
		IsPrimary           bool                `json:"is_primary"`
	}
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	bindings := make([]engine.RepoBindingSpec, 0, len(req.InitialBindings))
	for _, b := range req.InitialBindings {
		bindings = append(bindings, engine.RepoBindingSpec{
			NodeID:       b.NodeID,
			MountMode:    domain.RepoMountMode(b.MountMode),
			LocalPath:    b.LocalPath,
			AccessMode:   domain.RepoAccessMode(b.AccessMode),
			AllowPending: b.AllowPending,
		})
	}
	res, err := s.engine.CreateRepository(r.Context(), scope, engine.CreateRepositoryInput{
		SpaceID:             r.PathValue("id"),
		Slug:                req.Slug,
		Name:                req.Name,
		VCSType:             req.VCSType,
		RemoteURL:           req.RemoteURL,
		DefaultBranch:       req.DefaultBranch,
		InitialBindings:     bindings,
		ReuseIfRemoteExists: req.ReuseIfRemoteExists,
		ProjectID:           req.ProjectID,
		Alias:               req.Alias,
		IsPrimary:           req.IsPrimary,
	})
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	status := http.StatusCreated
	if res.Reused {
		status = http.StatusOK
	}
	writeJSON(w, status, repositoryMutationResponseDTO{
		Repository:   toRepositoryDTO(s.effectiveHubID(), res.Repository),
		Reused:       res.Reused,
		AutoExpanded: toAutoExpansionDTOs(res.AutoExpanded),
	})
}

func (s *Server) handleGetRepository(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	view, err := s.engine.GetRepository(r.Context(), scope, r.PathValue("id"))
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toRepositoryDTO(s.effectiveHubID(), view))
}

func (s *Server) handleDeleteRepository(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	cleanupManaged := r.URL.Query().Get("cleanup_managed") == "true" || r.URL.Query().Get("cleanup_managed") == "1"
	if err := s.engine.DeleteRepository(r.Context(), scope, r.PathValue("id"), cleanupManaged); err != nil {
		writeTopologyErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleBindRepositoryNode(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req repoBindingReqDTO
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.engine.BindRepositoryNode(r.Context(), scope, r.PathValue("id"), engine.RepoBindingSpec{
		NodeID:       req.NodeID,
		MountMode:    domain.RepoMountMode(req.MountMode),
		LocalPath:    req.LocalPath,
		AccessMode:   domain.RepoAccessMode(req.AccessMode),
		AllowPending: req.AllowPending,
	})
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, repositoryMutationResponseDTO{
		Repository:   toRepositoryDTO(s.effectiveHubID(), res.Repository),
		AutoExpanded: toAutoExpansionDTOs(res.AutoExpanded),
	})
}

func (s *Server) handleVerifyRepositoryNodeBinding(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	repoID := r.PathValue("id")
	binding, err := s.engine.VerifyRepositoryNodeBinding(r.Context(), scope, repoID, r.PathValue("node_id"))
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	repo, err := s.store.Repositories().GetRepository(r.Context(), scope, repoID)
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toRepoNodeBindingDTO(s.effectiveHubID(), repo, binding))
}

func (s *Server) handleRefreshRepositoryProfile(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var body openapi.RefreshRepositoryProfileRequest
	if r.Body != nil {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8*1024))
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid profile request")
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			if uErr := json.Unmarshal(raw, &body); uErr != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid request body")
				return
			}
		}
	}
	mode := engine.RepoProfileModeAuto
	if body.Mode != nil {
		mode = strings.TrimSpace(string(*body.Mode))
		if mode != engine.RepoProfileModeAuto && mode != engine.RepoProfileModeSync && mode != engine.RepoProfileModeDeep {
			writeJSONError(w, http.StatusBadRequest, "invalid profile mode")
			return
		}
	}
	opts := engine.RefreshRepositoryProfileOptions{
		Mode:        mode,
		Force:       true,
		FetchRemote: true,
	}
	if body.Force != nil {
		opts.Force = *body.Force
	}
	if body.FetchRemote != nil {
		opts.FetchRemote = *body.FetchRemote
	}
	res, err := s.engine.RefreshRepositoryProfile(r.Context(), scope, r.PathValue("id"), opts)
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleUnbindRepositoryNode(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	cleanupManaged := r.URL.Query().Get("cleanup_managed") == "true" || r.URL.Query().Get("cleanup_managed") == "1"
	res, err := s.engine.UnbindRepositoryNode(r.Context(), scope, r.PathValue("id"), r.PathValue("node_id"), cleanupManaged)
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, unbindRepositoryNodeResponseDTO{
		Repository:     toRepositoryDTO(s.effectiveHubID(), res.Repository),
		CleanupOutcome: res.CleanupOutcome,
		CleanupWarning: res.CleanupWarning,
	})
}

func (s *Server) handleListMatterArtifacts(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	items, err := s.engine.ListArtifactsByMatter(r.Context(), scope, r.PathValue("id"), "", limit)
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	out := make([]artifactDTO, 0, len(items))
	for _, it := range items {
		out = append(out, toArtifactDTO(it))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateArtifact(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	var in engine.PutArtifactInput
	switch {
	case strings.HasPrefix(ct, "multipart/form-data"):
		r.Body = http.MaxBytesReader(w, r.Body, domain.MaxArtifactBytes+(1<<20))
		if err := r.ParseMultipartForm(2 << 20); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid multipart artifact upload: "+err.Error())
			return
		}
		file, hdr, err := r.FormFile("file")
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "multipart field 'file' is required")
			return
		}
		defer func() { _ = file.Close() }() //nolint:errcheck // best-effort close of uploaded multipart file
		name := strings.TrimSpace(r.FormValue("name"))
		if name == "" && hdr != nil {
			name = hdr.Filename
		}
		mt := strings.TrimSpace(r.FormValue("media_type"))
		if mt == "" && hdr != nil {
			mt = hdr.Header.Get("Content-Type")
		}
		in = engine.PutArtifactInput{
			SpaceID:    r.FormValue("space_id"),
			ProjectID:  r.FormValue("project_id"),
			MatterID:   r.FormValue("matter_id"),
			RunID:      r.FormValue("run_id"),
			Visibility: domain.Visibility(strings.TrimSpace(r.FormValue("visibility"))),
			Name:       name,
			MediaType:  mt,
			Body:       file,
		}
	case strings.HasPrefix(ct, "application/json") || ct == "":
		r.Body = http.MaxBytesReader(w, r.Body, 24<<20)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		var req struct {
			SpaceID    string `json:"space_id"`
			ProjectID  string `json:"project_id"`
			MatterID   string `json:"matter_id"`
			RunID      string `json:"run_id"`
			Visibility string `json:"visibility"`
			Name       string `json:"name"`
			MediaType  string `json:"media_type"`
			Content    string `json:"content"`
			Encoding   string `json:"encoding"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid json: "+err.Error())
			return
		}
		var bodyBytes []byte
		switch strings.ToLower(strings.TrimSpace(req.Encoding)) {
		case "", "utf8", "utf-8":
			bodyBytes = []byte(req.Content)
			if req.MediaType == "" {
				req.MediaType = "text/plain; charset=utf-8"
			}
		case "base64":
			decoded, dErr := base64.StdEncoding.DecodeString(req.Content)
			if dErr != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid base64 content: "+dErr.Error())
				return
			}
			bodyBytes = decoded
		default:
			writeJSONError(w, http.StatusBadRequest, "encoding must be utf8 or base64")
			return
		}
		in = engine.PutArtifactInput{
			SpaceID:    req.SpaceID,
			ProjectID:  req.ProjectID,
			MatterID:   req.MatterID,
			RunID:      req.RunID,
			Visibility: domain.Visibility(strings.TrimSpace(req.Visibility)),
			Name:       req.Name,
			MediaType:  req.MediaType,
			Body:       bytes.NewReader(bodyBytes),
		}
	default:
		r.Body = http.MaxBytesReader(w, r.Body, domain.MaxArtifactBytes+1024)
		q := r.URL.Query()
		in = engine.PutArtifactInput{
			SpaceID:    q.Get("space_id"),
			ProjectID:  q.Get("project_id"),
			MatterID:   q.Get("matter_id"),
			RunID:      q.Get("run_id"),
			Visibility: domain.Visibility(strings.TrimSpace(q.Get("visibility"))),
			Name:       q.Get("name"),
			MediaType:  ct,
			Body:       r.Body,
		}
	}
	art, err := s.engine.PutArtifact(r.Context(), scope, in)
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toArtifactDTO(art))
}

func (s *Server) handleGetArtifact(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	callerSpace := strings.TrimSpace(r.URL.Query().Get("space_id"))
	id := r.PathValue("id")
	if r.URL.Query().Get("meta") == "true" || r.URL.Query().Get("meta") == "1" {
		art, _, err := s.engine.GetArtifact(r.Context(), scope, id, callerSpace, "")
		if err != nil {
			writeTopologyErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, toArtifactDTO(art))
		return
	}
	wantInline := r.URL.Query().Get("inline") == "1" || strings.EqualFold(r.URL.Query().Get("inline"), "true")
	if art, f, info, err := s.engine.OpenArtifactStream(r.Context(), scope, id, callerSpace); err == nil {
		defer func() { _ = f.Close() }() //nolint:errcheck // close streamed artifact file
		safeName := strings.NewReplacer(`"`, "", "\r", "", "\n", "").Replace(art.Name)
		disposition := `attachment; filename="` + safeName + `"`
		if wantInline && domain.IsSafeInlineMediaType(art.MediaType) {
			disposition = `inline; filename="` + safeName + `"`
		}
		w.Header().Set("Content-Type", art.MediaType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", inlineMediaCSP)
		w.Header().Set("Cache-Control", "private, max-age=3600")
		w.Header().Set("X-Artifact-SHA256", art.SHA256)
		w.Header().Set("Content-Disposition", disposition)
		w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
		http.ServeContent(w, r, safeName, art.CreatedAt, f)
		return
	}
	art, data, err := s.engine.GetArtifact(r.Context(), scope, id, callerSpace, "")
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	safeName := strings.NewReplacer(`"`, "", "\r", "", "\n", "").Replace(art.Name)
	disposition := `attachment; filename="` + safeName + `"`
	if wantInline && domain.IsSafeInlineMediaType(art.MediaType) {
		disposition = `inline; filename="` + safeName + `"`
	}
	w.Header().Set("Content-Type", art.MediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", inlineMediaCSP)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Artifact-SHA256", art.SHA256)
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if _, wErr := w.Write(data); wErr != nil {
		return
	}
}

func writeTopologyErr(w http.ResponseWriter, err error) {
	if limit, ok := errors.AsType[*domain.BudgetExceededError](err); ok {
		label := map[string]string{"daily": "当日", "run": "单次运行", "matter": "事项"}[limit.Tier]
		msg := fmt.Sprintf("未派发。%s预算已超限，已用 $%.4f，上限 $%.4f。", label, limit.CostUSD, limit.LimitUSD)
		if limit.Tier == "daily" {
			msg += "每日 00:00 UTC 重置。"
		}
		writeJSON(w, http.StatusConflict, map[string]any{"code": "budget_exceeded", "error": msg})
		return
	}
	if disjoint, ok := errors.AsType[*domain.DisjointRepoNodesError](err); ok {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":      err.Error(),
			"code":       "disjoint_repo_nodes",
			"repo_nodes": disjoint.RepoNodes,
		})
		return
	}
	if lblConflict, ok := errors.AsType[*domain.LabelConflictError](err); ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": err.Error(),
			"code":  "label_conflict",
			"key":   lblConflict.Key,
			"left":  lblConflict.Left,
			"right": lblConflict.Right,
		})
		return
	}
	if locked, ok := errors.AsType[*domain.NodeBoundaryLockedError](err); ok {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":   err.Error(),
			"code":    "node_boundary_locked",
			"reasons": toDerivedReasonDTOs(locked.Reasons),
		})
		return
	}
	if singleOnly, ok := errors.AsType[*domain.SingleNodeOnlyError](err); ok {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":    err.Error(),
			"code":     "single_node_only",
			"vcs_type": singleOnly.VCSType,
			"reason":   singleOnly.Reason,
		})
		return
	}
	if errors.Is(err, domain.ErrNodeCapabilityUnsupported) {
		writeJSON(w, http.StatusNotImplemented, map[string]any{
			"error": err.Error(),
			"code":  "node_capability_unsupported",
		})
		return
	}
	writeJSONError(w, statusForDomainErr(err), err.Error())
}

func (s *Server) effectiveHubID() string {
	if s.nodeHub != nil && strings.TrimSpace(s.nodeHub.hubID) != "" {
		return strings.TrimSpace(s.nodeHub.hubID)
	}
	if s.hubRoot != nil && strings.TrimSpace(s.hubRoot.HubID) != "" {
		return strings.TrimSpace(s.hubRoot.HubID)
	}
	return fsroot.DefaultHubID
}

func toProjectDTO(hubID string, v engine.ProjectView) projectDTO {
	reqLabels := v.Project.DefaultRequires
	if reqLabels == nil {
		reqLabels = map[string]string{}
	}
	repos := make([]projectRepoSummaryDTO, 0, len(v.Repositories))
	for _, r := range v.Repositories {
		repos = append(repos, projectRepoSummaryDTO{
			ProjectID:    r.Link.ProjectID,
			RepositoryID: r.Link.RepositoryID,
			Alias:        r.Link.Alias,
			IsPrimary:    r.Link.IsPrimary,
			CreatedAt:    r.Link.CreatedAt,
			Repository:   toRepositoryCoreDTO(r.Repository),
			Bindings:     toRepoNodeBindingDTOs(hubID, r.Repository, r.Bindings),
		})
	}
	return projectDTO{
		ID:              v.Project.ID,
		SpaceID:         v.Project.SpaceID,
		Slug:            v.Project.Slug,
		Title:           v.Project.Title,
		Description:     v.Project.Description,
		BrainPath:       v.Project.BrainPath,
		Status:          string(v.Project.Status),
		NodePolicyMode:  string(v.Project.NodePolicyMode),
		DefaultRequires: reqLabels,
		NodeBinding: openapi.ResolvedNodeBindingDTO{
			Mode:             openapi.ResolvedNodeBindingDTOMode(v.NodeBinding.Mode),
			ExplicitNodeIds:  nonNilStrSlice(v.NodeBinding.ExplicitNodeIDs),
			DerivedNodeIds:   nonNilStrSlice(v.NodeBinding.DerivedNodeIDs),
			EffectiveNodeIds: nonNilStrSlice(v.NodeBinding.EffectiveNodeIDs),
			DerivedReasons:   toDerivedReasonDTOs(v.NodeBinding.DerivedReasons),
			ExpandedToAll:    v.NodeBinding.ExpandedToAll,
		},
		Repositories: repos,
		CreatedAt:    v.Project.CreatedAt,
		UpdatedAt:    v.Project.UpdatedAt,
	}
}

func toRepositoryCoreDTO(r domain.Repository) repositoryCoreDTO {
	return repositoryCoreDTO{
		ID:                  r.ID,
		SpaceID:             r.SpaceID,
		Slug:                r.Slug,
		Name:                r.Name,
		VCSType:             r.VCSType,
		RemoteURL:           r.RemoteURL,
		NormalizedRemote:    r.NormalizedRemote,
		DefaultBranch:       r.DefaultBranch,
		ProfilePath:         r.ProfilePath,
		ProfileTags:         r.ProfileTags,
		ProfileSummary:      r.ProfileSummary,
		ProfileRevision:     r.ProfileRevision,
		ProfileNodeID:       r.ProfileNodeID,
		AutoFetchEnabled:    r.AutoFetchEnabled,
		LastFetchedAt:       r.LastFetchedAt,
		LastProfiledAt:      r.LastProfiledAt,
		LastProfileError:    r.LastProfileError,
		DeepProfileRevision: r.DeepProfileRevision,
		DeepProfileStatus:   r.DeepProfileStatus,
		DeepProfileMatterID: r.DeepProfileMatterID,
		DeepProfiledAt:      r.DeepProfiledAt,
		CreatedAt:           r.CreatedAt,
		UpdatedAt:           r.UpdatedAt,
	}
}

func toRepositoryDTO(hubID string, v engine.RepositoryView) repositoryDTO {
	linked := make([]linkedProjectSummaryDTO, 0, len(v.LinkedProjects))
	for _, lp := range v.LinkedProjects {
		linked = append(linked, linkedProjectSummaryDTO{
			ProjectID: lp.ProjectID,
			Title:     lp.Title,
			Slug:      lp.Slug,
			Alias:     lp.Alias,
			IsPrimary: lp.IsPrimary,
		})
	}
	return repositoryDTO{
		repositoryCoreDTO:  toRepositoryCoreDTO(v.Repository),
		Bindings:           toRepoNodeBindingDTOs(hubID, v.Repository, v.Bindings),
		LinkedProjectCount: v.LinkedProjectCount,
		LinkedProjects:     linked,
	}
}

func toRepoNodeBindingDTO(hubID string, repo domain.Repository, b domain.RepoNodeBinding) repoNodeBindingDTO {
	return repoNodeBindingDTO{
		ID:                    b.ID,
		RepositoryID:          b.RepositoryID,
		NodeID:                b.NodeID,
		MountMode:             string(b.MountMode),
		LocalPath:             b.LocalPath,
		EffectivePathHint:     domain.EffectiveRepoBindingPathHint(hubID, repo, b),
		AccessMode:            string(b.AccessMode),
		VerifyStatus:          string(b.VerifyStatus),
		ResolvedDefaultBranch: b.ResolvedDefaultBranch,
		LastError:             b.LastError,
		VerifiedAt:            b.VerifiedAt,
		CreatedAt:             b.CreatedAt,
		UpdatedAt:             b.UpdatedAt,
	}
}

func toRepoNodeBindingDTOs(hubID string, repo domain.Repository, list []domain.RepoNodeBinding) []repoNodeBindingDTO {
	out := make([]repoNodeBindingDTO, 0, len(list))
	for _, b := range list {
		out = append(out, toRepoNodeBindingDTO(hubID, repo, b))
	}
	return out
}

func toAutoExpansionDTOs(list []domain.TopologyAutoExpansion) []openapi.TopologyAutoExpansionDTO {
	out := make([]openapi.TopologyAutoExpansionDTO, 0, len(list))
	for _, exp := range list {
		out = append(out, openapi.TopologyAutoExpansionDTO{
			EntityType:    exp.EntityType,
			EntityId:      exp.EntityID,
			AddedNodeIds:  nonNilStrSlice(exp.AddedNodeIDs),
			ExpandedToAll: exp.ExpandedToAll,
			Reasons:       toDerivedReasonDTOs(exp.Reasons),
		})
	}
	return out
}

func toArtifactDTO(a domain.Artifact) artifactDTO {
	return artifactDTO{
		ID:         a.ID,
		SpaceID:    a.SpaceID,
		ProjectID:  a.ProjectID,
		MatterID:   a.MatterID,
		RunID:      a.RunID,
		Visibility: string(a.Visibility),
		Name:       a.Name,
		MediaType:  a.MediaType,
		SHA256:     a.SHA256,
		SizeBytes:  a.SizeBytes,
		CreatedAt:  a.CreatedAt,
		ExpiresAt:  a.ExpiresAt,
	}
}

func nonNilStrSlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

type mcpProjectMetaAdapter struct {
	eng *engine.Service
}

func (a mcpProjectMetaAdapter) GetProjectMeta(ctx context.Context, scope domain.AuthScope, spaceID, projectID, repoID string, vis domain.Visibility) (mcp.ProjectMetaCatalog, error) {
	if a.eng == nil {
		return mcp.ProjectMetaCatalog{}, errors.New("engine unavailable")
	}
	resolvedSpace := strings.TrimSpace(spaceID)
	if resolvedSpace == "" {
		resolvedSpace = a.eng.ResolveDefaultSpaceID(ctx, scope)
	}
	res, err := a.eng.GetProjectMeta(ctx, scope, engine.ProjectMetaQuery{
		SpaceID:   resolvedSpace,
		ProjectID: projectID,
		RepoID:    repoID,
	}, vis)
	if err != nil {
		return mcp.ProjectMetaCatalog{}, err
	}
	mapRepo := func(r engine.ProjectMetaRepoItem) mcp.ProjectMetaRepoDTO {
		dto := mcp.ProjectMetaRepoDTO{
			RepositoryID:        r.RepositoryID,
			Slug:                r.Slug,
			Name:                r.Name,
			Alias:               r.Alias,
			VCSType:             r.VCSType,
			DefaultBranch:       r.DefaultBranch,
			RemoteURL:           r.RemoteURL,
			ProfilePath:         r.ProfilePath,
			ProfileDocs:         r.ProfileDocs,
			ProfileRevision:     r.ProfileRevision,
			ProfileNodeID:       r.ProfileNodeID,
			ProfileSummary:      r.ProfileSummary,
			Tags:                r.Tags,
			DeepProfileRevision: r.DeepProfileRevision,
			DeepProfileStatus:   r.DeepProfileStatus,
			DeepProfileMatterID: r.DeepProfileMatterID,
			LastProfileError:    r.LastProfileError,
			DirectRelations:     r.DirectRelations,
		}
		if r.DeepProfiledAt != nil {
			dto.DeepProfiledAt = r.DeepProfiledAt.UTC().Format(time.RFC3339)
		}
		if r.LastFetchedAt != nil {
			dto.LastFetchedAt = r.LastFetchedAt.UTC().Format(time.RFC3339)
		}
		if r.LastProfiledAt != nil {
			dto.LastProfiledAt = r.LastProfiledAt.UTC().Format(time.RFC3339)
		}
		return dto
	}
	projects := make([]mcp.ProjectMetaProjectDTO, 0, len(res.Projects))
	for _, p := range res.Projects {
		repos := make([]mcp.ProjectMetaRepoDTO, 0, len(p.Repos))
		for _, r := range p.Repos {
			repos = append(repos, mapRepo(r))
		}
		projects = append(projects, mcp.ProjectMetaProjectDTO{
			ProjectID:   p.ProjectID,
			Slug:        p.Slug,
			Name:        p.Name,
			Description: p.Description,
			Status:      string(p.Status),
			ProfilePath: p.ProfilePath,
			Repos:       repos,
		})
	}
	unlinked := make([]mcp.ProjectMetaRepoDTO, 0, len(res.UnlinkedRepo))
	for _, r := range res.UnlinkedRepo {
		unlinked = append(unlinked, mapRepo(r))
	}
	return mcp.ProjectMetaCatalog{
		SpaceID:       res.SpaceID,
		Projects:      projects,
		UnlinkedRepos: unlinked,
	}, nil
}
