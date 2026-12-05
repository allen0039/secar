package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"mgb-light/internal/integrations"
	"mgb-light/internal/store"
)

// listUpgrades returns the cleanup queue plus the global defaults the console
// needs to render the quick-switch and the allow-delete hint.
func (s *Server) listUpgrades(w http.ResponseWriter, r *http.Request) {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	limit := parseLimit(r.URL.Query().Get("limit"), 100, 500)
	upgrades, err := s.App.Store.ListUpgradeCleanups(r.Context(), status, limit)
	if err != nil {
		s.internalError(w, err)
		return
	}
	counts, err := s.App.Store.UpgradeCleanupCounts(r.Context())
	if err != nil {
		s.internalError(w, err)
		return
	}
	settings := s.App.Integrations.Settings()
	writeJSON(w, http.StatusOK, map[string]any{
		"upgrades":             upgrades,
		"counts":               counts,
		"default_cleanup_mode": s.App.UpgradeCleanupDefaultMode(),
		"emby_allow_delete":    settings.EmbyAllowDelete,
	})
}

func (s *Server) confirmUpgradeCleanup(w http.ResponseWriter, r *http.Request) {
	s.runUpgradeCleanup(w, r)
}

func (s *Server) retryUpgradeCleanup(w http.ResponseWriter, r *http.Request) {
	s.runUpgradeCleanup(w, r)
}

func (s *Server) runUpgradeCleanup(w http.ResponseWriter, r *http.Request) {
	cleanup, err := s.App.ExecuteUpgradeCleanup(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "upgrade_not_found", "upgrade cleanup not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "upgrade_cleanup_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cleanup)
}

func (s *Server) dismissUpgradeCleanup(w http.ResponseWriter, r *http.Request) {
	cleanup, err := s.App.DismissUpgradeCleanup(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "upgrade_not_found", "upgrade cleanup not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "upgrade_dismiss_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cleanup)
}

type upgradeDefaultsRequest struct {
	UpgradeCleanupDefaultMode *string `json:"upgrade_cleanup_default_mode"`
	EmbyAllowDelete           *bool   `json:"emby_allow_delete"`
}

// putUpgradeDefaults changes only the global cleanup switches. AutoSync is
// passed through explicitly because the integrations manager assigns it
// directly rather than through firstNonEmpty.
func (s *Server) putUpgradeDefaults(w http.ResponseWriter, r *http.Request) {
	var request upgradeDefaultsRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid upgrade defaults")
		return
	}
	current := s.App.Integrations.Settings()
	update := integrations.Update{
		AutoSync:                  current.AutoSync,
		SyncIntervalMin:           current.SyncIntervalMin,
		UpgradeCleanupDefaultMode: request.UpgradeCleanupDefaultMode,
		EmbyAllowDelete:           request.EmbyAllowDelete,
	}
	if _, err := s.App.Integrations.Update(r.Context(), update); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_upgrade_defaults", err.Error())
		return
	}
	next := s.App.Integrations.Settings()
	writeJSON(w, http.StatusOK, map[string]any{
		"default_cleanup_mode": s.App.UpgradeCleanupDefaultMode(),
		"emby_allow_delete":    next.EmbyAllowDelete,
	})
}
