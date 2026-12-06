package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"mgb-light/internal/app"
	"mgb-light/internal/cover"
	"mgb-light/internal/discovery/avfan"
	"mgb-light/internal/discovery/javdbapi"
	"mgb-light/internal/discovery/javdbguard"
	"mgb-light/internal/dryrun"
	"mgb-light/internal/fetch"
	"mgb-light/internal/match"
	"mgb-light/internal/proxy"
	"mgb-light/internal/store"
	"mgb-light/web"
)

type Server struct {
	App     *app.App
	Logger  *slog.Logger
	Version string
	Probe   func(context.Context, proxy.Settings) error
	// ConnectivityProbe powers the per-target connectivity dialog. It is a field
	// so tests can stub it without touching the network; the real implementation
	// only ever probes targets from the server-side catalog.
	ConnectivityProbe func(context.Context, proxy.Settings, string) (app.ConnectivityResult, error)
	// Credentials is the optional web-login credential manager wired by
	// cmd/mgbd. It stays nil when web authentication is not configured, in
	// which case the account settings endpoints report the feature as disabled.
	Credentials AccountCredentials
	csrfName    string
	csrfTTL     time.Duration
	// uploadSlots is a global concurrency budget for the multipart upload
	// endpoints. A valid session can otherwise hold many slow connections.
	uploadSlots chan struct{}
	// collectionSummary caches the pool aggregate. Reads are served from memory
	// with stale-while-revalidate; a persisted snapshot in
	// collection_summary_cache lets a restarted container answer instantly.
	collectionSummaryMu    sync.Mutex
	collectionSummaryCache collectionSummaryCacheEntry
	// collectionSummaryCompute serializes rebuilds. Without it several
	// concurrent requests all miss the same empty cache and repeat the heavy
	// aggregate queries.
	collectionSummaryCompute       sync.Mutex
	collectionSummaryRefreshQueued bool
	// bootCollectionVersion records the pool write counter at startup, so a
	// hydrated snapshot can tell whether any write has happened since boot.
	bootCollectionVersion uint64
	// dashboardCache serves the dashboard's five table counts with a short SWR
	// window; returning to the dashboard should not rerun five count(*) scans.
	dashboardMu            sync.Mutex
	dashboardCache         dashboardCountsCacheEntry
	dashboardCompute       sync.Mutex
	dashboardRefreshQueued bool
	// collectionImageCache stores allowlisted pool images on disk (bounded) and
	// collectionImageAllow is a small in-memory allowlist fronting the store
	// lookup. The allowlist is scoped to the store's collection version, so a
	// pool cleanup immediately stops serving removed posts' images.
	collectionImageCache *cover.MediaCache
	collectionImageMu    sync.Mutex
	collectionImageAllow map[string]collectionImageAllowEntry
}

type collectionSummaryCacheEntry struct {
	version uint64
	at      time.Time
	value   map[string]any
}

type dashboardCountsCacheEntry struct {
	at    time.Time
	value map[string]int64
}

type collectionImageAllowEntry struct {
	owner   store.CollectionImageOwner
	version uint64
	expires time.Time
}

func NewServer(application *app.App, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	server := &Server{
		App:               application,
		Logger:            logger,
		Version:           application.Config.App.Version,
		csrfName:          "mgb_csrf",
		csrfTTL:           12 * time.Hour,
		uploadSlots:       make(chan struct{}, maxConcurrentUploads),
		ConnectivityProbe: application.ProbeConnectivity,
	}
	server.bootCollectionVersion = application.Store.CollectionVersion()
	if dir := strings.TrimSpace(application.Config.App.DataDir); dir != "" {
		cache := cover.NewMediaCache(filepath.Join(dir, "collection-images-cache"))
		cache.MaxBytes = collectionImageCacheMaxBytes
		cache.MaxEntries = collectionImageCacheMaxEntries
		server.collectionImageCache = cache
	}
	server.collectionImageAllow = map[string]collectionImageAllowEntry{}
	server.Probe = application.ProbeSettings
	return server
}

func (s *Server) Router() http.Handler {
	router := chi.NewRouter()
	router.Use(middleware.RequestID)
	router.Use(middleware.RealIP)
	router.Use(middleware.Recoverer)
	router.Use(s.accessLog)
	router.Get("/healthz", s.health)
	router.Get("/internal/healthz", s.health)
	router.Route("/api", func(apiRouter chi.Router) {
		apiRouter.Use(s.csrfProtect)
		apiRouter.Get("/dashboard", s.dashboard)
		apiRouter.Get("/providers", s.listProviders)
		apiRouter.Get("/search", s.searchMovies)
		apiRouter.Post("/search", s.startSearch)
		apiRouter.Get("/rankings/latest", s.latestRanking)
		apiRouter.Post("/rankings/sync", s.syncRanking)
		apiRouter.Get("/sehuatang/forums", s.listSehuatangForums)
		apiRouter.Post("/sehuatang/sync", s.syncSehuatang)
		apiRouter.Get("/sehuatang/results", s.collectionResults)
		apiRouter.Get("/sehuatang/results/{id}", s.collectionPostDetail)
		apiRouter.Get("/sehuatang/summary", s.collectionSummary)
		apiRouter.Post("/resource-pool/cleanup", s.cleanResourcePool)
		apiRouter.Get("/sehuatang/image", s.collectionImage)
		apiRouter.Get("/collection-plans", s.listCollectionPlans)
		apiRouter.Post("/collection-plans", s.saveCollectionPlan)
		apiRouter.Get("/collection-plans/{id}", s.getCollectionPlan)
		apiRouter.Put("/collection-plans/{id}", s.saveCollectionPlan)
		apiRouter.Delete("/collection-plans/{id}", s.deleteCollectionPlan)
		apiRouter.Post("/collection-plans/{id}/run", s.runCollectionPlan)
		apiRouter.Get("/collection-plan-runs", s.listCollectionPlanRuns)
		apiRouter.Get("/imports", s.listImports)
		apiRouter.Post("/imports", s.createImport)
		apiRouter.Post("/imports/upload", s.uploadImport)
		apiRouter.Post("/resources/import/upload", s.uploadResourceImport)
		apiRouter.Get("/imports/{id}", s.getImport)
		apiRouter.Get("/exchange/export", s.exportExchange)
		apiRouter.Post("/exchange/import", s.importExchange)
		apiRouter.Post("/exchange/import/upload", s.uploadExchange)
		apiRouter.Get("/subscriptions", s.listSubscriptions)
		apiRouter.Post("/subscriptions", s.saveSubscription)
		apiRouter.Post("/subscriptions/preview", s.previewSubscription)
		apiRouter.Post("/subscriptions/quick", s.quickSubscribe)
		apiRouter.Get("/subscriptions/{id}", s.getSubscription)
		apiRouter.Put("/subscriptions/{id}", s.saveSubscription)
		apiRouter.Delete("/subscriptions/{id}", s.deleteSubscription)
		apiRouter.Post("/subscriptions/{id}/run", s.runSubscription)
		apiRouter.Get("/subscriptions/{id}/items", s.listSubscriptionItems)
		apiRouter.Post("/subscriptions/{id}/items/{itemKey}/action", s.subscriptionItemAction)
		apiRouter.Get("/subscription-runs", s.listSubscriptionRuns)
		apiRouter.Get("/upgrades", s.listUpgrades)
		apiRouter.Post("/upgrades/{id}/confirm-cleanup", s.confirmUpgradeCleanup)
		apiRouter.Post("/upgrades/{id}/dismiss", s.dismissUpgradeCleanup)
		apiRouter.Post("/upgrades/{id}/retry-cleanup", s.retryUpgradeCleanup)
		apiRouter.Put("/settings/upgrade-defaults", s.putUpgradeDefaults)
		apiRouter.Get("/recommendations", s.recommendations)
		apiRouter.Get("/tasks", s.listTasks)
		apiRouter.Get("/tasks/{id}", s.getTask)
		apiRouter.Get("/tasks/{id}/logs", s.getTaskLog)
		apiRouter.Post("/tasks/{id}/cancel", s.cancelTask)
		apiRouter.Get("/movies/{id}/resources", s.movieResources)
		apiRouter.Get("/resources/{id}/link", s.resourceLink)
		apiRouter.Post("/delivery", s.deliverResource)
		apiRouter.Get("/deliveries", s.listDeliveries)
		apiRouter.Post("/deliveries/{id}/refresh", s.refreshDelivery)
		apiRouter.Post("/deliveries/{id}/retry", s.retryDelivery)
		apiRouter.Get("/settings/integrations", s.getIntegrations)
		apiRouter.Put("/settings/integrations", s.putIntegrations)
		apiRouter.Get("/settings/account", s.getAccountSettings)
		apiRouter.Put("/settings/account", s.updateAccountSettings)
		apiRouter.Post("/settings/integrations/avfan/login", s.loginAVFan)
		apiRouter.Post("/settings/integrations/javdb/clear", s.clearJavDBSettings)
		apiRouter.Post("/settings/integrations/javdb/reset-guard", s.resetJavDBGuard)
		apiRouter.Post("/settings/integrations/test", s.testIntegration)
		apiRouter.Post("/settings/integrations/telegram/test", s.testTelegram)
		apiRouter.Get("/settings/integrations/emby/webhook", s.embyWebhookInfo)
		apiRouter.Post("/settings/integrations/emby/webhook", s.provisionEmbyWebhook)
		apiRouter.Get("/settings/proxy", s.getProxySettings)
		apiRouter.Put("/settings/proxy", s.putProxySettings)
		apiRouter.Post("/settings/proxy/test", s.testProxySettings)
		apiRouter.Post("/settings/proxy/reset", s.resetProxySettings)
		apiRouter.Get("/settings/proxy/targets", s.getProxyTargets)
		apiRouter.Post("/settings/proxy/connectivity", s.probeProxyConnectivity)
		apiRouter.Get("/sources", s.listSources)
		apiRouter.Post("/sources/{id}/sync", s.syncSource)
		apiRouter.Get("/rankings", s.listRankings)
		apiRouter.Get("/movies/covers", s.movieCoverCards)
		apiRouter.Get("/movies/{id}", s.getMovie)
		apiRouter.Post("/movies/{id}/enrich/javdb", s.enrichJavDB)
		apiRouter.Get("/movies/{id}/javdb/magnets", s.movieJavDBMagnets)
		apiRouter.Post("/movies/{id}/javdb/deliver", s.deliverJavDBMagnet)
		apiRouter.Get("/javdb/search", s.searchJavDB)
		apiRouter.Get("/javdb/rankings/latest", s.latestJavDBRanking)
		apiRouter.Post("/javdb/rankings/sync", s.syncJavDBRanking)
		apiRouter.Get("/javdb/app/search", s.searchJavDBAPI)
		apiRouter.Get("/javdb/app/movies/{id}/magnets", s.javdbAPIMagnets)
		apiRouter.Get("/push-rules", s.listPushRules)
		apiRouter.Post("/push-rules", s.savePushRule)
		apiRouter.Get("/push-rules/{id}", s.getPushRule)
		apiRouter.Put("/push-rules/{id}", s.savePushRule)
		apiRouter.Delete("/push-rules/{id}", s.deletePushRule)
		apiRouter.Get("/push-runs", s.listPushRuns)
		apiRouter.Get("/movies/{id}/push", s.previewPush)
		apiRouter.Post("/movies/{id}/push", s.applyPush)
		apiRouter.Get("/emby/stats", s.embyStats)
		apiRouter.Get("/archive/rules", s.listArchiveRules)
		apiRouter.Post("/archive/rules", s.saveArchiveRule)
		apiRouter.Put("/archive/rules/{id}", s.saveArchiveRule)
		apiRouter.Delete("/archive/rules/{id}", s.deleteArchiveRule)
		apiRouter.Get("/archive/runs", s.listArchiveRuns)
		apiRouter.Post("/archive/extract", s.extractArchives)
		apiRouter.Get("/emby/items", s.listEmbyItems)
		apiRouter.Get("/emby/libraries", s.listEmbyLibraries)
		apiRouter.Get("/emby/events", s.listEmbyEvents)
		apiRouter.Post("/emby/sync", s.syncEmby)
		apiRouter.Get("/movies/{id}/emby", s.movieEmbyItems)
		apiRouter.Get("/movies/{id}/cover", s.serveMovieCover)
		apiRouter.Head("/movies/{id}/cover", s.serveMovieCover)
		apiRouter.Get("/movies/{id}/cover/candidates", s.movieCoverCandidates)
		apiRouter.Post("/movies/{id}/cover/select", s.selectMovieCover)
		apiRouter.Post("/movies/{id}/cover/auto", s.restoreMovieCover)
		apiRouter.Post("/movies/{id}/cover/repair", s.repairMovieCover)
		apiRouter.Post("/movies/{id}/view", s.recordMovieView)
		apiRouter.Post("/covers/repair", s.repairCovers)
		apiRouter.Get("/movies/{id}/candidates", s.getCandidates)
		apiRouter.Post("/movies/{id}/match", s.matchMovie)
	})
	router.Get("/", s.consolePage)
	router.Get("/console/app.css", s.consoleStyle)
	router.Get("/console/app.js", s.consoleScript)
	router.Get("/console/theme.js", s.consoleTheme)
	router.Get("/settings/proxy", s.proxyPage)
	router.Get("/settings/proxy.ts", s.proxyScript)
	router.Get("/settings/proxy.css", s.proxyStyle)
	router.Post("/logout", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	router.Post("/emby/webhook", s.embyWebhook)
	router.Get("/covers/{file}", s.serveCover)
	router.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "route not found")
	})
	return router
}

func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		wrapped := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(wrapped, r)
		s.Logger.Debug("http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", wrapped.Status(),
			"bytes", wrapped.BytesWritten(),
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	dbStatus := "ok"
	migration := ""
	if err := s.App.Store.DB().PingContext(ctx); err != nil {
		dbStatus = "error"
	}
	migration, _ = s.App.Store.MigrationVersion(ctx)
	status := http.StatusOK
	state := "ok"
	if dbStatus != "ok" || migration == "" {
		status = http.StatusServiceUnavailable
		state = "degraded"
	}
	writeJSON(w, status, map[string]any{
		"status":         state,
		"version":        s.Version,
		"database":       dbStatus,
		"migration":      migration,
		"proxy_revision": s.proxySnapshotRevision(),
		"time":           time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) proxySnapshotRevision() uint64 {
	if snapshot := s.App.ProxyManager.Registry().Current(); snapshot != nil {
		return snapshot.Revision
	}
	return 0
}

func (s *Server) listSources(w http.ResponseWriter, r *http.Request) {
	sources, err := s.App.Store.ListSources(r.Context())
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sources": sources})
}

func (s *Server) syncSource(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if id != "avfan" {
		writeError(w, http.StatusUnprocessableEntity, "unsupported_source", "only the public AVFan discovery source is implemented in M0")
		return
	}
	kind := r.URL.Query().Get("kind")
	if kind == "" {
		kind = "hot_24h"
	}
	if !avfan.SupportedKind(kind) {
		writeError(w, http.StatusBadRequest, "invalid_kind", "unsupported AVFan ranking kind")
		return
	}
	page := 1
	if raw := r.URL.Query().Get("page"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			writeError(w, http.StatusBadRequest, "invalid_page", "page must be between 1 and 100")
			return
		}
		page = parsed
	}
	ranking, err := s.App.SyncAVFan(r.Context(), kind, page)
	if err != nil {
		s.fetchOrInternalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"source": "avfan",
		"kind":   ranking.Kind,
		"page":   ranking.Page,
		"count":  len(ranking.Entries),
	})
}

func (s *Server) listRankings(w http.ResponseWriter, r *http.Request) {
	source := r.URL.Query().Get("source")
	if source == "" {
		source = "avfan"
	}
	if source != "avfan" {
		writeError(w, http.StatusBadRequest, "invalid_source", "M0 exposes AVFan rankings only")
		return
	}
	kind := r.URL.Query().Get("kind")
	if kind == "" {
		kind = "hot_24h"
	}
	canonical := avfan.CanonicalKind(kind)
	if canonical == "" {
		writeError(w, http.StatusBadRequest, "invalid_kind", "unsupported AVFan ranking kind")
		return
	}
	rankings, err := s.App.Store.Rankings(r.Context(), source, canonical, 10)
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rankings": rankings})
}

func (s *Server) getMovie(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	movie, err := s.App.Store.MovieByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		movie, err = s.App.Store.MovieByCode(r.Context(), match.NormalizeCode(id))
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "movie_not_found", "movie not found")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, movie)
}

func (s *Server) getCandidates(w http.ResponseWriter, r *http.Request) {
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
	candidates := match.ScoreAll(*movie, resources, match.DefaultScoreOptions())
	writeJSON(w, http.StatusOK, map[string]any{"movie": movie, "candidates": candidates})
}

func (s *Server) matchMovie(w http.ResponseWriter, r *http.Request) {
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
	planner := dryrun.Service{Store: s.App.Store, AutoThreshold: 95}
	plan, err := planner.Plan(r.Context(), *movie, resources)
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) proxyPage(w http.ResponseWriter, r *http.Request) {
	s.serveEmbedded(w, "settings/proxy.html", "text/html; charset=utf-8")
}

func (s *Server) consolePage(w http.ResponseWriter, r *http.Request) {
	s.serveEmbedded(w, "console/index.html", "text/html; charset=utf-8")
}

func (s *Server) consoleScript(w http.ResponseWriter, r *http.Request) {
	s.serveEmbedded(w, "console/app.js", "application/javascript; charset=utf-8")
}

func (s *Server) consoleTheme(w http.ResponseWriter, r *http.Request) {
	s.serveEmbedded(w, "console/theme.js", "application/javascript; charset=utf-8")
}

func (s *Server) consoleStyle(w http.ResponseWriter, r *http.Request) {
	s.serveEmbedded(w, "console/app.css", "text/css; charset=utf-8")
}

func (s *Server) proxyScript(w http.ResponseWriter, r *http.Request) {
	s.serveEmbedded(w, "settings/proxy.ts", "application/javascript; charset=utf-8")
}

func (s *Server) proxyStyle(w http.ResponseWriter, r *http.Request) {
	s.serveEmbedded(w, "settings/proxy.css", "text/css; charset=utf-8")
}

func (s *Server) serveEmbedded(w http.ResponseWriter, name, contentType string) {
	data, err := web.Files.ReadFile(name)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "asset not found")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data: https: blob:; media-src 'self' https:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write(data)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(true)
	_ = encoder.Encode(value)
}

type errorEnvelope struct {
	Error apiError `json:"error"`
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorEnvelope{Error: apiError{Code: code, Message: proxy.RedactText(message)}})
}

func (s *Server) internalError(w http.ResponseWriter, err error) {
	s.Logger.Error("internal request error", "error", proxy.RedactText(err.Error()))
	writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
}

func (s *Server) fetchOrInternalError(w http.ResponseWriter, err error) {
	var guardErr *javdbguard.GuardError
	if errors.As(err, &guardErr) {
		switch guardErr.Kind {
		case javdbguard.KindBlocked:
			writeError(w, http.StatusForbidden, "javdb_blocked", guardErr.Error())
		case javdbguard.KindCooldown:
			writeError(w, http.StatusTooManyRequests, "javdb_cooldown", guardErr.Error())
		default:
			writeError(w, http.StatusTooManyRequests, "javdb_quota", guardErr.Error())
		}
		return
	}
	if errors.Is(err, javdbapi.ErrBlocked) {
		writeError(w, http.StatusForbidden, "javdb_blocked", "JavDB 接口返回账号受限，已暂停请求，请检查账号状态")
		return
	}
	if errors.Is(err, javdbapi.ErrLoginRequired) || errors.Is(err, app.ErrJavDBLoginRequired) {
		writeError(w, http.StatusUnauthorized, "login_required", err.Error())
		return
	}
	if errors.Is(err, javdbapi.ErrAPIKeyRequired) {
		writeError(w, http.StatusUnprocessableEntity, "javdb_api_key_required", err.Error())
		return
	}
	var fetchErr *fetch.Error
	if errors.As(err, &fetchErr) {
		status := http.StatusBadGateway
		code := "network_error"
		switch fetchErr.Kind {
		case fetch.Unauthorized:
			status, code = http.StatusUnauthorized, "unauthorized"
		case fetch.LoginRequired:
			status, code = http.StatusUnauthorized, "login_required"
		case fetch.Forbidden:
			status, code = http.StatusForbidden, "forbidden"
		case fetch.Challenge:
			status, code = http.StatusForbidden, "challenge_detected"
		case fetch.Blocked:
			status, code = http.StatusForbidden, "network_blocked"
		case fetch.NotFound:
			status, code = http.StatusNotFound, "not_found"
		case fetch.RateLimited:
			status, code = http.StatusTooManyRequests, "rate_limited"
		}
		writeError(w, status, code, fetchErr.Error())
		return
	}
	s.internalError(w, err)
}

func (s *Server) csrfProtect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			parsed, err := url.Parse(origin)
			if err != nil || !strings.EqualFold(parsed.Host, r.Host) {
				writeError(w, http.StatusForbidden, "origin_invalid", "cross-origin mutation rejected")
				return
			}
		}
		cookie, err := r.Cookie(s.csrfName)
		if err != nil || cookie.Value == "" {
			writeError(w, http.StatusForbidden, "csrf_invalid", "CSRF token missing")
			return
		}
		header := r.Header.Get("X-CSRF-Token")
		if header == "" || subtle.ConstantTimeCompare([]byte(header), []byte(cookie.Value)) != 1 {
			writeError(w, http.StatusForbidden, "csrf_invalid", "CSRF token mismatch")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) ensureCSRF(w http.ResponseWriter, r *http.Request) string {
	if cookie, err := r.Cookie(s.csrfName); err == nil && len(cookie.Value) >= 32 {
		return cookie.Value
	}
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return ""
	}
	token := base64.RawURLEncoding.EncodeToString(tokenBytes)
	http.SetCookie(w, &http.Cookie{
		Name:     s.csrfName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(s.csrfTTL.Seconds()),
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteStrictMode,
	})
	return token
}

func decodeJSON(w http.ResponseWriter, r *http.Request, destination any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return errors.New("request body must contain one JSON object")
	}
	return nil
}

// longRequestGrace is how long a large upload may take on a slow link. The
// server-wide read/write timeouts are short enough to cut off a multi-hundred
// megabyte body, and the write deadline is fixed when the headers are read, so
// upload handlers have to extend both deadlines before reading the body.
const longRequestGrace = 30 * time.Minute

func allowLongRequest(w http.ResponseWriter) {
	deadline := time.Now().Add(longRequestGrace)
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(deadline)
	_ = controller.SetWriteDeadline(deadline)
}

func parsePositiveDuration(value string, fallback time.Duration) (time.Duration, error) {
	if strings.TrimSpace(value) == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(strings.TrimSpace(value))
	if err != nil || parsed <= 0 {
		return 0, fmt.Errorf("invalid duration: %s", value)
	}
	return parsed, nil
}

func isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	forwarded := strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")
	return len(forwarded) > 0 && strings.EqualFold(strings.TrimSpace(forwarded[0]), "https")
}
