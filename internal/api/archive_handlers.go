package api

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"mgb-light/internal/store"
	"mgb-light/internal/tasks"
)

func (s *Server) listArchiveRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.App.Store.ListArchiveRules(r.Context())
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules})
}

func (s *Server) saveArchiveRule(w http.ResponseWriter, r *http.Request) {
	var rule store.ArchiveRule
	if err := decodeJSON(w, r, &rule); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid archive rule")
		return
	}
	if id := chi.URLParam(r, "id"); id != "" {
		rule.ID = id
	}
	if err := s.App.SaveArchiveRule(r.Context(), &rule); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_archive_rule", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rule)
}

func (s *Server) deleteArchiveRule(w http.ResponseWriter, r *http.Request) {
	if err := s.App.Store.DeleteArchiveRule(r.Context(), chi.URLParam(r, "id")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "archive_rule_not_found", "archive rule not found")
			return
		}
		s.internalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listArchiveRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := s.App.Store.ListArchiveRuns(r.Context(), parseLimit(r.URL.Query().Get("limit"), 50, 200))
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (s *Server) extractArchives(w http.ResponseWriter, r *http.Request) {
	operation, err := s.App.StartArchiveExtract()
	if err != nil {
		if errors.Is(err, tasks.ErrAlreadyRunning) {
			writeError(w, http.StatusConflict, "task_running", "an archive extraction task is already running")
			return
		}
		writeError(w, http.StatusBadRequest, "archive_extract_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, operation)
}
