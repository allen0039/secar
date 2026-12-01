package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"mgb-light/internal/discovery/javdbapi"
	"mgb-light/internal/store"
)

func (s *Server) listProviders(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"primary":   "avfan",
		"providers": s.App.Providers(),
	})
}

func (s *Server) searchJavDB(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" {
		writeError(w, http.StatusBadRequest, "query_required", "JavDB search query is required")
		return
	}
	movies, err := s.App.SearchJavDB(r.Context(), query, parseLimit(r.URL.Query().Get("limit"), 20, 50))
	if err != nil {
		if strings.Contains(err.Error(), "disabled") {
			writeError(w, http.StatusUnprocessableEntity, "provider_disabled", err.Error())
			return
		}
		s.fetchOrInternalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": "javdb", "movies": movies})
}

func (s *Server) enrichJavDB(w http.ResponseWriter, r *http.Request) {
	result, err := s.App.EnrichMovieFromJavDB(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		if strings.Contains(err.Error(), "disabled") {
			writeError(w, http.StatusUnprocessableEntity, "provider_disabled", err.Error())
			return
		}
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "movie_not_found", "movie not found")
			return
		}
		s.fetchOrInternalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// searchJavDBAPI queries the JavDB mobile App API (jdSignature + JSON).
func (s *Server) searchJavDBAPI(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" {
		writeError(w, http.StatusBadRequest, "query_required", "JavDB App API search query is required")
		return
	}
	movies, err := s.App.SearchJavDBAPI(r.Context(), query, parseLimit(r.URL.Query().Get("limit"), 20, 100))
	if err != nil {
		if errors.Is(err, javdbapi.ErrAPIKeyRequired) {
			writeError(w, http.StatusUnprocessableEntity, "javdb_api_key_required", err.Error())
			return
		}
		if strings.Contains(err.Error(), "disabled") {
			writeError(w, http.StatusUnprocessableEntity, "provider_disabled", err.Error())
			return
		}
		s.fetchOrInternalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": javdbapi.SourceID, "movies": movies})
}

// javdbAPIMagnets returns magnet links straight from the App API.
func (s *Server) javdbAPIMagnets(w http.ResponseWriter, r *http.Request) {
	magnets, err := s.App.JavDBAPIMagnets(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		if errors.Is(err, javdbapi.ErrAPIKeyRequired) {
			writeError(w, http.StatusUnprocessableEntity, "javdb_api_key_required", err.Error())
			return
		}
		s.fetchOrInternalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"magnets": magnets, "count": len(magnets)})
}
