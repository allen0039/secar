package api

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"

	"mgb-light/internal/store"
	"mgb-light/internal/tasks"
)

func (s *Server) repairMovieCover(w http.ResponseWriter, r *http.Request) {
	result, err := s.App.RepairMovieCover(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "movie_not_found", "movie not found")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

type coverRepairRequest struct {
	Limit int `json:"limit"`
}

func (s *Server) repairCovers(w http.ResponseWriter, r *http.Request) {
	var request coverRepairRequest
	if r.ContentLength != 0 {
		if err := decodeJSON(w, r, &request); err != nil {
			writeRequestError(w, err, "invalid_json", "invalid cover repair request")
			return
		}
	}
	operation, err := s.App.StartCoverRepair(request.Limit)
	if err != nil {
		if errors.Is(err, tasks.ErrAlreadyRunning) {
			writeError(w, http.StatusConflict, "task_running", "a cover repair task is already running")
			return
		}
		writeError(w, http.StatusBadRequest, "cover_repair_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, operation)
}

func (s *Server) serveCover(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(strings.TrimSpace(chi.URLParam(r, "file")))
	if name == "." || name != chi.URLParam(r, "file") || !strings.HasSuffix(strings.ToLower(name), ".jpg") {
		writeError(w, http.StatusNotFound, "not_found", "cover not found")
		return
	}
	path := filepath.Join(s.App.Config.App.DataDir, "covers", name)
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		writeError(w, http.StatusNotFound, "not_found", "cover not found")
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeFile(w, r, path)
}
