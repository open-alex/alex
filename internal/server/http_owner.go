package server

import (
	"net/http"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

type ownerSettingsResponse struct {
	Profile     domain.OwnerProfile             `json:"profile"`
	L0Preview   string                          `json:"l0_preview"`
	L3Preview   string                          `json:"l3_preview"`
	Suggestions []domain.OwnerProfileSuggestion `json:"suggestions"`
	BrainPath   string                          `json:"brain_path"`
}

type updateOwnerSettingsRequest struct {
	Name             *string `json:"name,omitempty"`
	Location         *string `json:"location,omitempty"`
	Timezone         *string `json:"timezone,omitempty"`
	Preferences      *string `json:"preferences,omitempty"`
	ActiveProjects   *string `json:"active_projects,omitempty"`
	DispatchPlaybook *string `json:"dispatch_playbook,omitempty"`
}

type resolveOwnerSuggestionRequest struct {
	Accept bool `json:"accept"`
}

func (s *Server) buildOwnerSettingsResponse(r *http.Request, scope domain.AuthScope) (ownerSettingsResponse, error) {
	profile, err := s.engine.GetOwnerProfile(r.Context(), scope)
	if err != nil {
		return ownerSettingsResponse{}, err
	}
	suggestions, err := s.engine.ListOwnerSuggestions(r.Context(), scope)
	if err != nil {
		return ownerSettingsResponse{}, err
	}
	if suggestions == nil {
		suggestions = []domain.OwnerProfileSuggestion{}
	}
	l0 := engine.BuildL0StaticContext(profile, nil, true, domain.AudienceOwnerPrivate)
	actor := profile.Name
	if actor == "" {
		actor = "Owner"
	}
	l3 := engine.BuildL3TurnMetaTail(time.Now().UTC(), profile.Timezone, "web", actor, domain.DefaultSpaceID, "local-workstation", "owner", domain.AudienceOwnerPrivate)
	return ownerSettingsResponse{
		Profile:     profile,
		L0Preview:   l0,
		L3Preview:   l3,
		Suggestions: suggestions,
		BrainPath:   domain.OwnerProfileBrainPath,
	}, nil
}

func (s *Server) handleGetOwnerSettings(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	resp, err := s.buildOwnerSettingsResponse(r, scope)
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleUpdateOwnerSettings(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req updateOwnerSettingsRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	cur, err := s.engine.GetOwnerProfile(r.Context(), scope)
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	if req.Name != nil {
		cur.Name = *req.Name
	}
	if req.Location != nil {
		cur.Location = *req.Location
	}
	if req.Timezone != nil {
		cur.Timezone = *req.Timezone
	}
	if req.Preferences != nil {
		cur.Preferences = *req.Preferences
	}
	if req.ActiveProjects != nil {
		cur.ActiveProjects = *req.ActiveProjects
	}
	if req.DispatchPlaybook != nil {
		cur.DispatchPlaybook = *req.DispatchPlaybook
	}
	if _, err := s.engine.SaveOwnerProfile(r.Context(), scope, cur); err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	resp, err := s.buildOwnerSettingsResponse(r, scope)
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleResolveOwnerSuggestion(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "suggestion id required")
		return
	}
	var req resolveOwnerSuggestionRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	sug, _, err := s.engine.ResolveOwnerSuggestion(r.Context(), scope, id, req.Accept)
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	resp, err := s.buildOwnerSettingsResponse(r, scope)
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"suggestion": sug,
		"settings":   resp,
	})
}
