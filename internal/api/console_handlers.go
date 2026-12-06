package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"mgb-light/internal/app"
	"mgb-light/internal/delivery"
	"mgb-light/internal/delivery/cd2"
	qbittorrent "mgb-light/internal/delivery/qbittorrent"
	"mgb-light/internal/discovery/avfan"
	"mgb-light/internal/discovery/javdbapi"
	"mgb-light/internal/discovery/javdbguard"
	"mgb-light/internal/discovery/sehuatang"
	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
	"mgb-light/internal/integrations"
	"mgb-light/internal/proxy"
	"mgb-light/internal/store"
	"mgb-light/internal/tasks"
)

type dashboardView struct {
	CSRFToken      string                   `json:"csrf_token"`
	Version        string                   `json:"version"`
	Migration      string                   `json:"migration"`
	Counts         map[string]int64         `json:"counts"`
	Integrations   integrations.View        `json:"integrations"`
	EmbyConfigured bool                     `json:"emby_configured"`
	Ranking        *domain.Ranking          `json:"ranking,omitempty"`
	Tasks          []tasks.Operation        `json:"tasks"`
	Deliveries     []domain.DeliveryJobView `json:"deliveries"`
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	token := s.ensureCSRF(w, r)
	ctx := r.Context()
	migration, _ := s.App.Store.MigrationVersion(ctx)
	counts, err := s.dashboardCounts(ctx)
	if err != nil {
		s.internalError(w, err)
		return
	}
	var ranking *domain.Ranking
	if value, err := s.App.Store.LatestRanking(ctx, "avfan", "hot_24h"); err == nil {
		ranking = value
	}
	deliveries, _ := s.App.Store.DeliveryJobs(ctx, 12)
	writeJSON(w, http.StatusOK, dashboardView{
		CSRFToken: token, Version: s.Version, Migration: migration,
		Counts: counts, Integrations: s.App.IntegrationsView(),
		EmbyConfigured: s.App.EmbyConfigured(),
		Ranking:        ranking, Tasks: s.App.Tasks.Recent(12), Deliveries: deliveries,
	})
}

const (
	dashboardCountsTTL          = 30 * time.Second
	dashboardCountsRefreshDelay = 3 * time.Second
	dashboardCountsQueryTimeout = 20 * time.Second
)

// dashboardCounts serves the dashboard's five table counts from a short
// stale-while-revalidate cache. The first call (a fresh test database, or a
// restart) computes synchronously so the returned numbers are exact.
func (s *Server) dashboardCounts(ctx context.Context) (map[string]int64, error) {
	now := time.Now()
	s.dashboardMu.Lock()
	cached := s.dashboardCache
	s.dashboardMu.Unlock()
	if cached.value != nil {
		if now.Sub(cached.at) < dashboardCountsTTL {
			return cached.value, nil
		}
		s.scheduleDashboardRefresh()
		return cached.value, nil
	}
	return s.rebuildDashboardCounts(ctx)
}

func (s *Server) rebuildDashboardCounts(ctx context.Context) (map[string]int64, error) {
	s.dashboardCompute.Lock()
	defer s.dashboardCompute.Unlock()
	s.dashboardMu.Lock()
	cached := s.dashboardCache
	s.dashboardMu.Unlock()
	// Only reuse the cached counts while they are still inside the TTL. A stale
	// entry is exactly what the background refresh is for, so returning it
	// unconditionally would leave the dashboard permanently stale.
	if cached.value != nil && time.Since(cached.at) < dashboardCountsTTL {
		return cached.value, nil
	}
	counts, err := s.App.Store.DashboardCounts(ctx)
	if err != nil {
		return nil, err
	}
	s.dashboardMu.Lock()
	s.dashboardCache = dashboardCountsCacheEntry{at: time.Now(), value: counts}
	s.dashboardMu.Unlock()
	return counts, nil
}

func (s *Server) scheduleDashboardRefresh() {
	s.dashboardMu.Lock()
	if s.dashboardRefreshQueued {
		s.dashboardMu.Unlock()
		return
	}
	s.dashboardRefreshQueued = true
	s.dashboardMu.Unlock()
	time.AfterFunc(dashboardCountsRefreshDelay, func() {
		defer func() {
			s.dashboardMu.Lock()
			s.dashboardRefreshQueued = false
			s.dashboardMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), dashboardCountsQueryTimeout)
		defer cancel()
		if _, err := s.rebuildDashboardCounts(ctx); err != nil {
			s.Logger.Debug("dashboard counts background refresh skipped", "error", err.Error())
		}
	})
}

func (s *Server) searchMovies(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	limit := parseLimit(r.URL.Query().Get("limit"), 30, 100)
	remote := r.URL.Query().Get("remote") == "1"
	enrich := remote && r.URL.Query().Get("enrich") == "1"
	if !remote {
		movies, err := s.App.SearchMovies(r.Context(), query, limit)
		if err != nil {
			s.internalError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"movies": movies, "remote": false})
		return
	}
	if query == "" {
		writeError(w, http.StatusBadRequest, "query_required", "search query is required for remote AVFan search")
		return
	}
	if limit > 12 {
		limit = 12
	}
	movies, warnings, err := s.App.SearchAVFan(r.Context(), query, enrich, limit, nil)
	if err != nil {
		s.fetchOrInternalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"movies": movies, "remote": true, "enriched": enrich, "warnings": warnings,
	})
}

type searchRequest struct {
	Query  string `json:"query"`
	Enrich bool   `json:"enrich"`
	Limit  int    `json:"limit"`
}

func (s *Server) startSearch(w http.ResponseWriter, r *http.Request) {
	var request searchRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid search request")
		return
	}
	operation, err := s.App.StartAVFanSearch(request.Query, request.Enrich, request.Limit)
	if err != nil {
		if errors.Is(err, tasks.ErrAlreadyRunning) {
			writeError(w, http.StatusConflict, "task_running", "an AVFan search is already running")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_search", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, operation)
}

func (s *Server) latestRanking(w http.ResponseWriter, r *http.Request) {
	kind := avfan.CanonicalKind(r.URL.Query().Get("kind"))
	if kind == "" {
		kind = "hot_24h"
	}
	pages, err := parsePages(r.URL.Query().Get("pages"), 1, 10)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_pages", err.Error())
		return
	}
	if pages == 1 {
		ranking, err := s.App.Store.LatestRanking(r.Context(), "avfan", kind)
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusOK, map[string]any{"ranking": nil})
			return
		}
		if err != nil {
			s.internalError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ranking": ranking})
		return
	}
	ranking, err := s.App.Store.LatestRankingPages(r.Context(), "avfan", kind, pages)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusOK, map[string]any{"ranking": nil})
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ranking": ranking})
}

func parsePages(raw string, fallback, maximum int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 || value > maximum {
		return 0, fmt.Errorf("pages must be an integer between 1 and %d", maximum)
	}
	return value, nil
}

type rankingSyncRequest struct {
	Kind   string `json:"kind"`
	Pages  int    `json:"pages"`
	Enrich bool   `json:"enrich"`
}

func (s *Server) syncRanking(w http.ResponseWriter, r *http.Request) {
	var request rankingSyncRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid ranking sync request")
		return
	}
	if request.Pages <= 0 {
		request.Pages = 1
	}
	operation, err := s.App.StartAVFanSync(request.Kind, request.Pages, request.Enrich)
	if err != nil {
		if errors.Is(err, tasks.ErrAlreadyRunning) {
			writeError(w, http.StatusConflict, "task_running", "an AVFan ranking sync is already running")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_ranking_sync", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, operation)
}

type sehuatangSyncRequest struct {
	MaxPages int    `json:"max_pages"`
	ForumID  string `json:"forum_id"`
	TypeID   string `json:"type_id"`
}

func (s *Server) syncSehuatang(w http.ResponseWriter, r *http.Request) {
	var request sehuatangSyncRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid SeHuaTang sync request")
		return
	}
	operation, err := s.App.StartSehuatangSync(app.SehuatangSyncOptions{
		MaxPages: request.MaxPages,
		ForumID:  request.ForumID,
		TypeID:   request.TypeID,
	})
	if err != nil {
		if errors.Is(err, tasks.ErrAlreadyRunning) {
			writeError(w, http.StatusConflict, "task_running", "a SeHuaTang sync is already running")
			return
		}
		writeError(w, http.StatusBadRequest, "integration_not_ready", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, operation)
}

func (s *Server) listSehuatangForums(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"forums":            sehuatang.Forums(),
		"collection_forums": sehuatang.CollectionForums(),
		"default_forum_id":  sehuatang.DefaultForumID,
	})
}

func (s *Server) listTasks(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"tasks": s.App.Tasks.Recent(parseLimit(r.URL.Query().Get("limit"), 20, 100))})
}

func (s *Server) getTask(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "invalid_task", "task id is required")
		return
	}
	operation, ok := s.App.Tasks.Get(id)
	if !ok {
		writeError(w, http.StatusNotFound, "task_not_found", "task not found")
		return
	}
	writeJSON(w, http.StatusOK, operation)
}

func (s *Server) getTaskLog(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	log, ok := s.App.Tasks.Log(id)
	if !ok {
		var err error
		log, err = s.App.Store.TaskLog(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task_not_found", "task not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "task_log_read_failed", "could not read task log")
			return
		}
	}
	log.Task.Error = tasks.LogText(proxy.RedactText(log.Task.Error))
	writeJSON(w, http.StatusOK, log)
}

func (s *Server) cancelTask(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if !s.App.Tasks.Cancel(id) {
		writeError(w, http.StatusNotFound, "task_not_found", "running task not found")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"cancel_requested": true})
}

type resourceView struct {
	domain.Resource
	QBCapability  domain.DeliveryCapability `json:"qbittorrent_capability"`
	CD2Capability domain.DeliveryCapability `json:"cd2_capability"`
}

func (s *Server) movieResources(w http.ResponseWriter, r *http.Request) {
	movie, err := s.App.Store.MovieByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "movie_not_found", "movie not found")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	resources, err := s.App.Store.ResourcesForMovie(r.Context(), movie.ID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	views := make([]resourceView, 0, len(resources))
	for _, resource := range resources {
		views = append(views, resourceView{
			Resource:      resource,
			QBCapability:  delivery.Capability("qbittorrent", resource.AssetType),
			CD2Capability: cd2Capability(resource.AssetType),
		})
	}
	inLibrary := false
	if value, err := s.App.EmbyMovieInLibrary(r.Context(), movie.ID); err == nil {
		inLibrary = value
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"movie":           movie,
		"resources":       views,
		"emby_in_library": inLibrary,
	})
}

func (s *Server) resourceLink(w http.ResponseWriter, r *http.Request) {
	resource, err := s.App.Store.ResourceByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "resource_not_found", "resource not found")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	uri, err := s.App.Store.ResourceURI(r.Context(), resource.ID)
	if err != nil || strings.TrimSpace(uri) == "" {
		writeError(w, http.StatusNotFound, "resource_link_unavailable", "resource link is unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"id": resource.ID, "asset_type": resource.AssetType, "link": uri,
	})
}

type deliveryRequest struct {
	MovieID    string `json:"movie_id"`
	ResourceID string `json:"resource_id"`
	Target     string `json:"target"`
	SavePath   string `json:"save_path"`
	Apply      bool   `json:"apply"`
}

func (s *Server) deliverResource(w http.ResponseWriter, r *http.Request) {
	var request deliveryRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid delivery request")
		return
	}
	target, ok := normalizeTarget(request.Target)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_target", "target must be qbittorrent or cd2")
		return
	}
	movie, err := s.App.Store.MovieByID(r.Context(), request.MovieID)
	if err != nil {
		writeError(w, http.StatusNotFound, "movie_not_found", "movie not found")
		return
	}
	resource, err := s.App.Store.ResourceByID(r.Context(), request.ResourceID)
	if err != nil {
		writeError(w, http.StatusNotFound, "resource_not_found", "resource not found")
		return
	}
	if resource.MovieID != movie.ID {
		writeError(w, http.StatusConflict, "resource_movie_mismatch", "resource is not linked to this movie")
		return
	}
	capability := targetCapability(target, resource.AssetType)
	savePath := request.SavePath
	settings := s.App.Integrations.Settings()
	if target == "qbittorrent" {
		savePath = delivery.SavePathForResource(resource.SourceID, movie.ReleaseDate, movie.NormalizedCode, settings.QBittorrentSaveDir)
	}
	if target == cd2.TargetID && strings.TrimSpace(savePath) == "" {
		savePath = settings.CD2SaveDir
	}
	duplicate, _ := s.App.Store.DeliveryJobExists(r.Context(), delivery.DeliveryKey(target, *resource))
	if !request.Apply {
		writeJSON(w, http.StatusOK, map[string]any{
			"preview": true, "capability": capability, "save_path": savePath,
			"would_duplicate": duplicate,
		})
		return
	}
	if !capability.Supported {
		writeError(w, http.StatusUnprocessableEntity, "delivery_unsupported", capability.Reason)
		return
	}
	if target == "qbittorrent" {
		service, err := s.App.QBittorrentService()
		if err != nil {
			writeError(w, http.StatusBadRequest, "qbittorrent_not_ready", err.Error())
			return
		}
		result, err := service.Apply(r.Context(), *movie, *resource)
		if err != nil {
			s.writeDeliveryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
		return
	}
	service, err := s.App.CD2Service(r.Context())
	if err != nil {
		writeError(w, http.StatusBadRequest, "cd2_not_ready", err.Error())
		return
	}
	defer service.Close()
	result, err := service.Apply(r.Context(), *movie, *resource, savePath)
	if err != nil {
		s.writeDeliveryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) listDeliveries(w http.ResponseWriter, r *http.Request) {
	jobs, err := s.App.Store.DeliveryJobs(r.Context(), parseLimit(r.URL.Query().Get("limit"), 100, 500))
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deliveries": jobs})
}

func (s *Server) refreshDelivery(w http.ResponseWriter, r *http.Request) {
	job, err := s.App.Store.DeliveryJobByID(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "delivery_not_found", "delivery job not found")
		return
	}
	switch job.TargetID {
	case "qbittorrent":
		service, err := s.App.QBittorrentService()
		if err != nil {
			writeError(w, http.StatusBadRequest, "qbittorrent_not_ready", err.Error())
			return
		}
		job, err = service.Refresh(r.Context(), job)
		if err != nil {
			s.writeDeliveryError(w, err)
			return
		}
	case cd2.TargetID:
		service, err := s.App.CD2Service(r.Context())
		if err != nil {
			writeError(w, http.StatusBadRequest, "cd2_not_ready", err.Error())
			return
		}
		defer service.Close()
		job, err = service.Refresh(r.Context(), job)
		if err != nil {
			s.writeDeliveryError(w, err)
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "unsupported_target", "delivery target is unsupported")
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) retryDelivery(w http.ResponseWriter, r *http.Request) {
	job, err := s.App.Store.DeliveryJobByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "delivery_not_found", "delivery job not found")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	if job.State != domain.DeliveryFailed {
		writeError(w, http.StatusConflict, "delivery_not_failed", "only failed delivery jobs can be retried")
		return
	}
	var result any
	switch job.TargetID {
	case "qbittorrent":
		service, err := s.App.QBittorrentService()
		if err != nil {
			writeError(w, http.StatusBadRequest, "qbittorrent_not_ready", err.Error())
			return
		}
		result, err = service.Retry(r.Context(), job)
		if err != nil {
			s.writeDeliveryError(w, err)
			return
		}
	case cd2.TargetID:
		service, err := s.App.CD2Service(r.Context())
		if err != nil {
			writeError(w, http.StatusBadRequest, "cd2_not_ready", err.Error())
			return
		}
		defer service.Close()
		result, err = service.Retry(r.Context(), job)
		if err != nil {
			s.writeDeliveryError(w, err)
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "unsupported_target", "delivery target is unsupported")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) getIntegrations(w http.ResponseWriter, r *http.Request) {
	token := s.ensureCSRF(w, r)
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": s.App.IntegrationsView(), "csrf_token": token,
	})
}

func (s *Server) putIntegrations(w http.ResponseWriter, r *http.Request) {
	var update integrations.Update
	if err := decodeJSON(w, r, &update); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid integration settings")
		return
	}
	prev := s.App.Integrations.Settings()
	if _, err := s.App.Integrations.Update(r.Context(), update); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_integration_settings", err.Error())
		return
	}
	next := s.App.Integrations.Settings()
	clearBreaker := (!prev.JavDBEnabled && next.JavDBEnabled) ||
		prev.JavDBCookie != next.JavDBCookie ||
		prev.JavDBAppKey != next.JavDBAppKey ||
		prev.JavDBAppUsername != next.JavDBAppUsername ||
		prev.JavDBAppPassword != next.JavDBAppPassword ||
		prev.JavDBBaseURL != next.JavDBBaseURL ||
		prev.JavDBAppBaseURL != next.JavDBAppBaseURL
	s.App.ResetJavDBRuntime(clearBreaker)
	s.App.EnableFlareSolverr()
	token := s.ensureCSRF(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"settings": s.App.IntegrationsView(), "csrf_token": token})
}

func (s *Server) clearJavDBSettings(w http.ResponseWriter, r *http.Request) {
	if _, err := s.App.ClearJavDBSettings(r.Context()); err != nil {
		writeError(w, http.StatusBadRequest, "clear_javdb_failed", proxy.RedactText(err.Error()))
		return
	}
	token := s.ensureCSRF(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"settings": s.App.IntegrationsView(), "csrf_token": token})
}

func (s *Server) resetJavDBGuard(w http.ResponseWriter, r *http.Request) {
	s.App.ResetJavDBRuntime(true)
	token := s.ensureCSRF(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"settings": s.App.IntegrationsView(), "csrf_token": token})
}

type avfanLoginRequest struct {
	Cookie string `json:"cookie"`
}

func (s *Server) loginAVFan(w http.ResponseWriter, r *http.Request) {
	var request avfanLoginRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid AVFan login request")
		return
	}
	if _, err := s.App.LoginAVFan(r.Context(), request.Cookie); err != nil {
		if errors.Is(err, app.ErrAVFanSessionInvalid) {
			writeError(w, http.StatusUnauthorized, "login_required", "AVFan login session is invalid or expired")
			return
		}
		if errors.Is(err, app.ErrAVFanCookieIncomplete) {
			writeError(w, http.StatusBadRequest, "avfan_cookie_incomplete", "AVFan cookie must include remember_token; copy the full Cookie request header instead of only the sess_af value")
			return
		}
		var fetchErr *fetch.Error
		if errors.As(err, &fetchErr) {
			s.fetchOrInternalError(w, err)
			return
		}
		writeError(w, http.StatusBadRequest, "avfan_login_failed", err.Error())
		return
	}
	token := s.ensureCSRF(w, r)
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": s.App.IntegrationsView(), "csrf_token": token, "logged_in": true,
	})
}

type integrationTestRequest struct {
	Target   string `json:"target"`
	Endpoint string `json:"endpoint,omitempty"`
}

// telegramTestRequest carries the form's candidate credentials. Either field
// may be empty to fall back to the saved value. The token is used once for the
// outbound request and is never persisted by this endpoint.
type telegramTestRequest struct {
	BotToken string `json:"bot_token,omitempty"`
	ChatID   string `json:"chat_id,omitempty"`
}

func (s *Server) testTelegram(w http.ResponseWriter, r *http.Request) {
	var request telegramTestRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid Telegram test request")
		return
	}
	start := time.Now()
	messageID, chatID, err := s.App.SendTelegramTest(r.Context(), request.BotToken, request.ChatID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "telegram_test_failed", proxy.RedactText(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "message_id": messageID, "chat_id": chatID,
		"latency_ms": time.Since(start).Milliseconds(),
	})
}

func (s *Server) testIntegration(w http.ResponseWriter, r *http.Request) {
	var request integrationTestRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeRequestError(w, err, "invalid_json", "invalid integration test request")
		return
	}
	start := time.Now()
	switch strings.ToLower(strings.TrimSpace(request.Target)) {
	case "qbittorrent", "qb":
		service, err := s.App.QBittorrentService()
		if err != nil {
			writeError(w, http.StatusBadRequest, "qbittorrent_not_ready", err.Error())
			return
		}
		if err := service.TestConnection(r.Context()); err != nil {
			s.writeDeliveryError(w, err)
			return
		}
	case "cd2", cd2.TargetID:
		service, err := s.App.CD2Service(r.Context())
		if err != nil {
			writeError(w, http.StatusBadRequest, "cd2_not_ready", err.Error())
			return
		}
		defer service.Close()
		if err := service.Test(r.Context()); err != nil {
			s.writeDeliveryError(w, err)
			return
		}
	case "javdb":
		result, err := s.App.TestJavDBConnection(r.Context())
		if err != nil {
			var guardErr *javdbguard.GuardError
			var fetchErr *fetch.Error
			if errors.As(err, &guardErr) || errors.As(err, &fetchErr) ||
				errors.Is(err, javdbapi.ErrBlocked) || errors.Is(err, javdbapi.ErrLoginRequired) ||
				errors.Is(err, javdbapi.ErrAPIKeyRequired) {
				s.fetchOrInternalError(w, err)
				return
			}
			writeError(w, http.StatusBadRequest, "javdb_test_failed", proxy.RedactText(err.Error()))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"latency_ms": result.LatencyMS,
			"channel":    result.Channel,
			"has_login":  result.HasLogin,
			"message":    result.Message,
			"settings":   s.App.IntegrationsView(),
		})
		return
	case "flaresolverr":
		latency, err := s.App.TestFlareSolverr(r.Context(), request.Endpoint)
		if err != nil {
			writeError(w, http.StatusBadGateway, "flaresolverr_test_failed", proxy.RedactText(err.Error()))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"latency_ms": latency.Milliseconds(),
		})
		return
	case "emby":
		client, err := s.App.EmbyClient()
		if err != nil {
			writeError(w, http.StatusBadRequest, "emby_not_ready", proxy.RedactText(err.Error()))
			return
		}
		info, err := client.TestConnection(r.Context())
		if err != nil {
			s.fetchOrInternalError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"latency_ms":  time.Since(start).Milliseconds(),
			"server_name": info.ServerName,
			"version":     info.Version,
		})
		return
	default:
		writeError(w, http.StatusBadRequest, "invalid_target", "integration target must be qbittorrent, cd2, javdb, flaresolverr, or emby")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "latency_ms": time.Since(start).Milliseconds()})
}

func (s *Server) writeDeliveryError(w http.ResponseWriter, err error) {
	var fetchErr *fetch.Error
	var qbErr *qbittorrent.Error
	var cd2Err *cd2.Error
	switch {
	case errors.As(err, &fetchErr):
		s.fetchOrInternalError(w, err)
	case errors.Is(err, qbittorrent.ErrUnsupportedAsset):
		writeError(w, http.StatusUnprocessableEntity, "delivery_unsupported", proxy.RedactText(err.Error()))
	case errors.As(err, &qbErr):
		writeError(w, http.StatusBadGateway, "qbittorrent_error", qbErr.Error())
	case errors.As(err, &cd2Err):
		writeError(w, http.StatusBadGateway, "cd2_error", cd2Err.Error())
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "delivery data was not found")
	case errors.Is(err, store.ErrInvalidState), errors.Is(err, store.ErrAttemptLimit):
		writeError(w, http.StatusConflict, "delivery_state", proxy.RedactText(err.Error()))
	default:
		writeError(w, http.StatusBadGateway, "delivery_failed", proxy.RedactText(err.Error()))
	}
}

func normalizeTarget(value string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "qbittorrent", "qb":
		return "qbittorrent", true
	case "cd2", cd2.TargetID:
		return cd2.TargetID, true
	default:
		return "", false
	}
}

func targetCapability(target, assetType string) domain.DeliveryCapability {
	switch target {
	case cd2.TargetID:
		return cd2Capability(assetType)
	default:
		return delivery.Capability(target, assetType)
	}
}

func cd2Capability(assetType string) domain.DeliveryCapability {
	return delivery.Capability(cd2.TargetID, assetType)
}

func parseLimit(raw string, fallback, maximum int) int {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || value <= 0 {
		return fallback
	}
	if value > maximum {
		return maximum
	}
	return value
}
