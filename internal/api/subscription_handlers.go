package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"mgb-light/internal/store"
	"mgb-light/internal/subscription"
	"mgb-light/internal/tasks"
)

func (s *Server) listSubscriptions(w http.ResponseWriter, r *http.Request) {
	items, err := s.App.Store.ListSubscriptions(r.Context())
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscriptions": items})
}

func (s *Server) getSubscription(w http.ResponseWriter, r *http.Request) {
	item, err := s.App.Store.SubscriptionByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "subscription_not_found", "subscription not found")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) saveSubscription(w http.ResponseWriter, r *http.Request) {
	var item subscription.Subscription
	if err := decodeJSON(w, r, &item); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid subscription")
		return
	}
	if id := strings.TrimSpace(chi.URLParam(r, "id")); id != "" {
		item.ID = id
	}
	if item.ID == "" {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d", item.Name, time.Now().UnixNano())))
		item.ID = "sub_" + hex.EncodeToString(sum[:])[:16]
	}
	if err := s.App.Store.SaveSubscription(r.Context(), &item); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_subscription", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) deleteSubscription(w http.ResponseWriter, r *http.Request) {
	if err := s.App.Store.DeleteSubscription(r.Context(), chi.URLParam(r, "id")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "subscription_not_found", "subscription not found")
			return
		}
		s.internalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) runSubscription(w http.ResponseWriter, r *http.Request) {
	operation, err := s.App.StartSubscriptionRun(chi.URLParam(r, "id"))
	if err != nil {
		if errors.Is(err, tasks.ErrAlreadyRunning) {
			writeError(w, http.StatusConflict, "task_running", "subscription is already running")
			return
		}
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "subscription_not_found", "subscription not found")
			return
		}
		writeError(w, http.StatusBadRequest, "subscription_run_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, operation)
}

func (s *Server) listSubscriptionRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := s.App.Store.SubscriptionRuns(r.Context(), r.URL.Query().Get("subscription_id"),
		parseLimit(r.URL.Query().Get("limit"), 50, 200))
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (s *Server) recommendations(w http.ResponseWriter, r *http.Request) {
	items, err := s.App.Recommendations(r.Context(), parseLimit(r.URL.Query().Get("limit"), 20, 100))
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"recommendations": items})
}

type watchEventRequest struct {
	EventType string  `json:"event_type"`
	Source    string  `json:"source"`
	Weight    float64 `json:"weight"`
}

func (s *Server) recordMovieView(w http.ResponseWriter, r *http.Request) {
	if _, err := s.App.Store.MovieByID(r.Context(), chi.URLParam(r, "id")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "movie_not_found", "movie not found")
			return
		}
		s.internalError(w, err)
		return
	}
	var request watchEventRequest
	if r.ContentLength != 0 {
		if err := decodeJSON(w, r, &request); err != nil {
			writeRequestError(w, err, "invalid_json", "invalid event request")
			return
		}
	}
	if request.EventType == "" {
		request.EventType = "view"
	}
	if len(request.EventType) > 32 || len(request.Source) > 64 {
		writeError(w, http.StatusBadRequest, "invalid_event", "event type or source is too long")
		return
	}
	if request.Weight < 0 || request.Weight > 100 {
		writeError(w, http.StatusBadRequest, "invalid_event", "event weight must be between 0 and 100")
		return
	}
	event, err := s.App.RecordMovieEvent(r.Context(), chi.URLParam(r, "id"),
		request.EventType, request.Source, request.Weight)
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, event)
}
