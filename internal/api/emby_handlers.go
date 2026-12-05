package api

import (
	"crypto/subtle"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"mgb-light/internal/app"
	"mgb-light/internal/domain"
	"mgb-light/internal/emby"
	"mgb-light/internal/proxy"
	"mgb-light/internal/quality"
	"mgb-light/internal/tasks"
)

func (s *Server) embyStats(w http.ResponseWriter, r *http.Request) {
	stats, err := s.App.Store.EmbyStats(r.Context())
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) listEmbyItems(w http.ResponseWriter, r *http.Request) {
	items, err := s.App.Store.ListEmbyItems(r.Context(), parseLimit(r.URL.Query().Get("limit"), 200, 1000))
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": embyItemViews(items)})
}

func (s *Server) listEmbyEvents(w http.ResponseWriter, r *http.Request) {
	events, err := s.App.Store.ListEmbyEvents(r.Context(), parseLimit(r.URL.Query().Get("limit"), 50, 200))
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

func (s *Server) listEmbyLibraries(w http.ResponseWriter, r *http.Request) {
	client, err := s.App.EmbyClient()
	if err != nil {
		writeError(w, http.StatusBadRequest, "emby_not_ready", proxy.RedactText(err.Error()))
		return
	}
	libraries, err := client.Libraries(r.Context())
	if err != nil {
		s.fetchOrInternalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"libraries": libraries})
}

func (s *Server) movieEmbyItems(w http.ResponseWriter, r *http.Request) {
	items, err := s.App.Store.EmbyItemsForMovie(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": embyItemViews(items)})
}

// embyItemView adds the derived version label and resolution the console shows
// without persisting display strings in the database.
type embyItemView struct {
	domain.EmbyItem
	VersionLabel string `json:"version_label,omitempty"`
	Resolution   string `json:"resolution,omitempty"`
}

func embyItemViews(items []domain.EmbyItem) []embyItemView {
	out := make([]embyItemView, 0, len(items))
	for _, item := range items {
		view := embyItemView{
			EmbyItem:     item,
			VersionLabel: quality.TierLabel(quality.Tier(item.VersionTier)),
		}
		if resolution, ok := item.VersionProfile["resolution"].(string); ok {
			view.Resolution = resolution
		}
		out = append(out, view)
	}
	return out
}

func (s *Server) syncEmby(w http.ResponseWriter, r *http.Request) {
	operation, err := s.App.StartEmbySync()
	if err != nil {
		if errors.Is(err, tasks.ErrAlreadyRunning) {
			writeError(w, http.StatusConflict, "task_running", "an Emby sync is already running")
			return
		}
		writeError(w, http.StatusBadRequest, "emby_not_ready", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, operation)
}

func (s *Server) embyWebhook(w http.ResponseWriter, r *http.Request) {
	effective := s.App.EffectiveEmbySettings()
	if !effective.Enabled {
		writeError(w, http.StatusServiceUnavailable, "webhook_disabled", "Emby integration is disabled")
		return
	}
	expected := strings.TrimSpace(effective.WebhookToken)
	if expected == "" {
		writeError(w, http.StatusServiceUnavailable, "webhook_disabled", "Emby webhook token is not configured")
		return
	}
	provided := strings.TrimSpace(r.Header.Get("X-Webhook-Token"))
	if provided == "" {
		provided = strings.TrimSpace(r.URL.Query().Get("token"))
	}
	if subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
		writeError(w, http.StatusUnauthorized, "webhook_unauthorized", "invalid Emby webhook token")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeRequestError(w, err, "invalid_webhook", "invalid Emby webhook body")
		return
	}
	event, err := emby.DecodeWebhook(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_webhook", err.Error())
		return
	}
	item, err := s.App.IngestEmbyWebhook(r.Context(), event)
	if errors.Is(err, app.ErrEmbyWebhookIgnored) {
		// Test events and non-movie items are expected webhook traffic, not
		// failures; acknowledge them so Emby does not retry forever.
		writeJSON(w, http.StatusOK, map[string]any{
			"event": event.Event, "status": "ignored", "reason": err.Error(),
		})
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"event": event.Event, "item": item,
	})
}
