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

	"mgb-light/internal/app"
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
	counts, err := s.App.Store.SubscriptionItemCounts(r.Context())
	if err == nil {
		for index := range items {
			snapshot := counts[items[index].ID]
			items[index].Counts = &snapshot
		}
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
	counts, countErr := s.App.Store.SubscriptionItemCounts(r.Context())
	if countErr == nil {
		snapshot := counts[item.ID]
		item.Counts = &snapshot
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) saveSubscription(w http.ResponseWriter, r *http.Request) {
	var item subscription.Subscription
	if err := decodeJSON(w, r, &item); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid subscription")
		return
	}
	editing := strings.TrimSpace(chi.URLParam(r, "id"))
	if editing != "" {
		item.ID = editing
		// The form payload intentionally omits scheduler fields. Update only the
		// operator-editable columns at the SQL layer so a run that advances
		// state/cursor/next_run_at while the drawer is open is never rewound,
		// regardless of which write lands first.
		err := s.App.Store.UpdateSubscriptionForm(r.Context(), &item)
		if errors.Is(err, store.ErrNotFound) {
			// Preserve the historical PUT-create behavior for an unknown id.
			err = s.App.Store.SaveSubscription(r.Context(), &item)
			if err == nil {
				if saved, loadErr := s.App.Store.SubscriptionByID(r.Context(), item.ID); loadErr == nil {
					item = *saved
				}
			}
		}
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, "invalid_subscription", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, item)
		return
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

// previewSubscription is a strictly read-only dry run over an unsaved form.
func (s *Server) previewSubscription(w http.ResponseWriter, r *http.Request) {
	var item subscription.Subscription
	if err := decodeJSON(w, r, &item); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid subscription")
		return
	}
	preview, err := s.App.PreviewSubscription(r.Context(), item,
		parseLimit(r.URL.Query().Get("limit"), 25, 50))
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_subscription", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

type quickSubscriptionRequest struct {
	Kind             string `json:"kind"`
	Value            string `json:"value"`
	Name             string `json:"name"`
	AutoPush         bool   `json:"auto_push"`
	Notify           bool   `json:"notify_telegram"`
	DeliveryTarget   string `json:"delivery_target"`
	SavePath         string `json:"save_path"`
	IntervalMinutes  int    `json:"interval_minutes"`
	SkipEmbyExisting *bool  `json:"skip_emby_existing"`
}

// quickSubscribe creates a one-click subscription and is idempotent by kind and
// value, so a repeated click returns the existing subscription instead of
// creating a duplicate.
func (s *Server) quickSubscribe(w http.ResponseWriter, r *http.Request) {
	var request quickSubscriptionRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid quick subscription")
		return
	}
	item, created, err := s.App.QuickSubscribe(r.Context(), request.Kind, request.Value,
		app.QuickSubscribeOptions{
			Name:             request.Name,
			AutoPush:         request.AutoPush,
			Notify:           request.Notify,
			DeliveryTarget:   request.DeliveryTarget,
			SavePath:         request.SavePath,
			IntervalMinutes:  request.IntervalMinutes,
			SkipEmbyExisting: request.SkipEmbyExisting,
		})
	if errors.Is(err, store.ErrNotFound) {
		s.internalError(w, err)
		return
	}
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_subscription", err.Error())
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, item)
}

func (s *Server) listSubscriptionItems(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := s.App.Store.SubscriptionByID(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "subscription_not_found", "subscription not found")
			return
		}
		s.internalError(w, err)
		return
	}
	items, err := s.App.Store.ListSubscriptionItems(r.Context(), id,
		r.URL.Query().Get("state"), parseLimit(r.URL.Query().Get("limit"), 100, 500))
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

type subscriptionItemActionRequest struct {
	Action string `json:"action"`
}

func (s *Server) subscriptionItemAction(w http.ResponseWriter, r *http.Request) {
	var request subscriptionItemActionRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid item action")
		return
	}
	item, err := s.App.ActOnSubscriptionItem(r.Context(), chi.URLParam(r, "id"),
		chi.URLParam(r, "itemKey"), request.Action)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "subscription_item_not_found", "subscription item not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "subscription_item_action_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, item)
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
