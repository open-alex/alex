package server

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

func (s *Server) handleSearchBrainSAG2(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	spaceID := strings.TrimSpace(r.URL.Query().Get("space_id"))
	limit := 10
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 30 {
			limit = n
		}
	}
	res, err := s.engine.SearchSAG2(r.Context(), scope, spaceID, query, domain.VisibilityPrivate, limit)
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetSAG2Status(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	st, err := s.engine.GetSAG2Status(r.Context(), scope)
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleRebuildSAG2(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	st, err := s.engine.RebuildSAG2Index(r.Context(), scope)
	if err != nil {
		writeFrontDeskErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}
