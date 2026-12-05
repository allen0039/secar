package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"mgb-light/internal/app"
	"mgb-light/internal/discovery/javdbapi"
	"mgb-light/internal/proxy"
	"mgb-light/internal/store"
	"mgb-light/internal/tasks"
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
	result, err := s.App.SearchJavDBAuxiliary(r.Context(), query, parseLimit(r.URL.Query().Get("limit"), 20, 30))
	if err != nil {
		if errors.Is(err, app.ErrJavDBDisabled) || errors.Is(err, app.ErrJavDBSearchDisabled) || strings.Contains(err.Error(), "disabled") {
			writeError(w, http.StatusUnprocessableEntity, "provider_disabled", err.Error())
			return
		}
		s.fetchOrInternalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) enrichJavDB(w http.ResponseWriter, r *http.Request) {
	result, err := s.App.EnrichMovieFromJavDB(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		if errors.Is(err, app.ErrJavDBDisabled) || errors.Is(err, app.ErrJavDBMetadataDisabled) || strings.Contains(err.Error(), "disabled") {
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

func (s *Server) movieJavDBMagnets(w http.ResponseWriter, r *http.Request) {
	result, err := s.App.JavDBMovieMagnets(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		if errors.Is(err, app.ErrJavDBDisabled) || errors.Is(err, app.ErrJavDBSearchDisabled) || strings.Contains(err.Error(), "disabled") {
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

func (s *Server) deliverJavDBMagnet(w http.ResponseWriter, r *http.Request) {
	var request app.JavDBDeliverRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid JavDB delivery request")
		return
	}
	result, err := s.App.DeliverJavDBMagnet(r.Context(), chi.URLParam(r, "id"), request)
	if err != nil {
		if errors.Is(err, app.ErrJavDBDisabled) || errors.Is(err, app.ErrJavDBSearchDisabled) || strings.Contains(err.Error(), "disabled") {
			writeError(w, http.StatusUnprocessableEntity, "provider_disabled", err.Error())
			return
		}
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "movie_not_found", "movie not found")
			return
		}
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "invalid magnet") || strings.Contains(msg, "delivery target") {
			writeError(w, http.StatusBadRequest, "invalid_delivery_request", proxy.RedactText(err.Error()))
			return
		}
		s.writeDeliveryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) latestJavDBRanking(w http.ResponseWriter, r *http.Request) {
	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	pages, err := parsePages(r.URL.Query().Get("pages"), 1, 2)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_pages", err.Error())
		return
	}
	ranking, err := s.App.LatestJavDBRanking(r.Context(), kind, pages)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusOK, map[string]any{"ranking": nil})
		return
	}
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unsupported javdb") {
			writeError(w, http.StatusBadRequest, "invalid_ranking_kind", err.Error())
			return
		}
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ranking": ranking})
}

type javdbRankingSyncRequest struct {
	Kind  string `json:"kind"`
	Pages int    `json:"pages"`
}

func (s *Server) syncJavDBRanking(w http.ResponseWriter, r *http.Request) {
	var request javdbRankingSyncRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid JavDB ranking sync request")
		return
	}
	if request.Pages <= 0 {
		request.Pages = 1
	}
	operation, err := s.App.StartJavDBRankingSync(request.Kind, request.Pages)
	if err != nil {
		if errors.Is(err, tasks.ErrAlreadyRunning) {
			writeError(w, http.StatusConflict, "task_running", "this JavDB ranking sync is already running")
			return
		}
		if errors.Is(err, app.ErrJavDBDisabled) || errors.Is(err, app.ErrJavDBRankingDisabled) {
			writeError(w, http.StatusUnprocessableEntity, "provider_disabled", err.Error())
			return
		}
		if errors.Is(err, app.ErrJavDBLoginRequired) {
			writeError(w, http.StatusUnauthorized, "login_required", err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_ranking_sync", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, operation)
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
