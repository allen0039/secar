package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"mgb-light/internal/app"
	"mgb-light/internal/store"
	"mgb-light/internal/tasks"
)

func (s *Server) listCollectionPlans(w http.ResponseWriter, r *http.Request) {
	plans, err := s.App.Store.ListCollectionPlans(r.Context())
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"plans": plans,
	})
}

func (s *Server) getCollectionPlan(w http.ResponseWriter, r *http.Request) {
	plan, err := s.App.Store.CollectionPlanByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "collection_plan_not_found", "collection plan not found")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) saveCollectionPlan(w http.ResponseWriter, r *http.Request) {
	var input app.CollectionPlanInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid collection plan")
		return
	}
	plan, err := s.App.SaveCollectionPlan(r.Context(), chi.URLParam(r, "id"), input)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "collection_plan_not_found", "collection plan not found")
			return
		}
		writeError(w, http.StatusUnprocessableEntity, "invalid_collection_plan", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) deleteCollectionPlan(w http.ResponseWriter, r *http.Request) {
	err := s.App.Store.DeleteCollectionPlan(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "collection_plan_not_found", "collection plan not found")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) runCollectionPlan(w http.ResponseWriter, r *http.Request) {
	operation, err := s.App.StartCollectionPlan(chi.URLParam(r, "id"))
	if err != nil {
		switch {
		case errors.Is(err, tasks.ErrAlreadyRunning):
			writeError(w, http.StatusConflict, "task_running", "collection plan is already running")
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, "collection_plan_not_found", "collection plan not found")
		default:
			writeError(w, http.StatusBadRequest, "collection_plan_run_failed", err.Error())
		}
		return
	}
	writeJSON(w, http.StatusAccepted, operation)
}

func (s *Server) listCollectionPlanRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := s.App.Store.CollectionPlanRuns(r.Context(),
		strings.TrimSpace(r.URL.Query().Get("plan_id")),
		parseLimit(r.URL.Query().Get("limit"), 20, 100))
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}
