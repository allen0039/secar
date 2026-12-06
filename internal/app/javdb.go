package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/delivery/cd2"
	"mgb-light/internal/discovery"
	"mgb-light/internal/discovery/javdb"
	"mgb-light/internal/discovery/javdbapi"
	"mgb-light/internal/discovery/javdbguard"
	"mgb-light/internal/domain"
	"mgb-light/internal/importer/momo"
	"mgb-light/internal/integrations"
	"mgb-light/internal/match"
	"mgb-light/internal/metadata"
	"mgb-light/internal/proxy"
	"mgb-light/internal/store"
	"mgb-light/internal/tasks"
)

var (
	ErrJavDBDisabled         = errors.New("JavDB is disabled")
	ErrJavDBMetadataDisabled = errors.New("JavDB metadata enrichment is disabled")
	ErrJavDBSearchDisabled   = errors.New("JavDB search is disabled")
	ErrJavDBRankingDisabled  = errors.New("JavDB ranking is disabled")
	ErrJavDBLoginRequired    = errors.New("Top250 榜单需要登录状态，请先配置 JavDB 账号（含 API Key）或网页 Cookie")
)

type EnrichmentResult struct {
	Movie           domain.Movie `json:"movie"`
	Provider        string       `json:"provider"`
	FilledFields    []string     `json:"filled_fields"`
	PrimaryProvider string       `json:"primary_provider"`
}

type JavDBSearchResult struct {
	Provider string         `json:"provider"`
	Movies   []domain.Movie `json:"movies"`
	Cached   bool           `json:"cached"`
}

type JavDBMagnetsResult struct {
	MovieID  string                `json:"movie_id"`
	Code     string                `json:"code"`
	Provider string                `json:"provider"`
	Cached   bool                  `json:"cached"`
	Magnets  []domain.RemoteMagnet `json:"magnets"`
}

type JavDBDeliverRequest struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	SizeBytes   int64  `json:"size_bytes"`
	HD          bool   `json:"hd"`
	Subtitle    bool   `json:"subtitle"`
	PublishedAt string `json:"published_at"`
	Target      string `json:"target"`
	SavePath    string `json:"save_path"`
}

type JavDBTestResult struct {
	Channel   string `json:"channel"`
	Message   string `json:"message"`
	HasLogin  bool   `json:"has_login"`
	LatencyMS int64  `json:"latency_ms"`
}

func newJavDBGuard(doer javdbguard.Doer, settings integrations.Settings) *javdbguard.Guard {
	intervalSec := settings.JavDBMinIntervalSec
	if intervalSec < 3 {
		intervalSec = 5
	}
	if intervalSec > 60 {
		intervalSec = 60
	}
	hourly := settings.JavDBHourlyLimit
	if hourly <= 0 {
		hourly = 60
	}
	if hourly > 120 {
		hourly = 120
	}
	minute := 5
	if hourly < minute {
		minute = hourly
	}
	return javdbguard.New(doer, javdbguard.Options{
		MinInterval:      time.Duration(intervalSec) * time.Second,
		JitterMin:        1500 * time.Millisecond,
		JitterMax:        3500 * time.Millisecond,
		PerMinuteLimit:   minute,
		PerHourLimit:     hourly,
		CooldownDuration: 60 * time.Minute,
	})
}

func (a *App) effectiveJavDBSettings() integrations.Settings {
	if a != nil && a.Integrations != nil {
		return a.Integrations.Settings()
	}
	if a != nil {
		return integrations.Bootstrap(a.Config)
	}
	return integrations.Bootstrap(config.Defaults())
}

func (a *App) javdbGuardInstance() *javdbguard.Guard {
	if a == nil {
		return nil
	}
	a.javdbGuardMu.Lock()
	defer a.javdbGuardMu.Unlock()
	if a.javdbGuard == nil {
		var upstream javdbguard.Doer
		if a.Fetcher != nil {
			upstream = a.Fetcher
		}
		a.javdbGuard = newJavDBGuard(upstream, a.effectiveJavDBSettings())
	}
	return a.javdbGuard
}

func (a *App) JavDBGuard() *javdbguard.Guard {
	return a.javdbGuardInstance()
}

func (a *App) Providers() []discovery.Provider {
	s := a.effectiveJavDBSettings()
	return discovery.RegistryFromFlags(
		s.JavDBEnabled,
		s.JavDBMetadata,
		s.JavDBSearch,
		s.JavDBRanking,
		s.JavDBEnabled && strings.TrimSpace(s.JavDBAppKey) != "",
	)
}

// IntegrationsView returns the non-secret integration view enriched with live
// JavDB anti-risk-control guard status.
func (a *App) IntegrationsView() integrations.View {
	var view integrations.View
	if a != nil && a.Integrations != nil {
		view = a.Integrations.View()
	}
	if guard := a.javdbGuardInstance(); guard != nil {
		status := guard.Status()
		view.JavDBGuardState = status.State
		view.JavDBGuardReason = status.Reason
		view.JavDBCooldownUntil = status.CooldownUntil
		view.JavDBMinuteUsed = status.MinuteUsed
		view.JavDBMinuteLimit = status.MinuteLimit
		view.JavDBHourUsed = status.HourUsed
		view.JavDBHourLimit = status.HourLimit
	}
	if a != nil && a.Store != nil && a.Integrations != nil {
		// EmbyStatus is an in-memory read. Compute it once and skip the
		// verification lookup entirely unless a real callback is active.
		status := a.EmbyStatus()
		view.EmbyStatus = status
		if status == "active" {
			if _, at := a.Integrations.EmbyWebhookVerification(); !at.IsZero() {
				view.EmbyLastEventAt = &at
			}
		}
	}
	// The Bot API base URL and the download size limit stay deployment
	// configuration rather than database settings; the console shows them
	// read-only so an operator knows which value is in force.
	if a != nil {
		view.TelegramBaseURL = firstNonEmpty(a.Config.Telegram.BaseURL, "https://api.telegram.org")
		view.TelegramImportMaxBytes = a.Config.Telegram.ImportMaxBytes
	}
	return view
}

// ResetJavDBRuntime updates rate/quota limits from saved settings, flushes the
// JavDB memory cache, clears the cached App API client, and optionally clears
// any active cooldown or hard circuit breaker.
func (a *App) ResetJavDBRuntime(clearBreaker bool) {
	if a == nil {
		return
	}
	s := a.effectiveJavDBSettings()
	intervalSec := s.JavDBMinIntervalSec
	if intervalSec < 3 {
		intervalSec = 5
	}
	if guard := a.javdbGuardInstance(); guard != nil {
		guard.UpdateLimits(time.Duration(intervalSec)*time.Second, s.JavDBHourlyLimit)
		guard.Reset(clearBreaker)
	}
	a.javdbAPIMu.Lock()
	a.javdbAPIClient = nil
	a.javdbAPIFingerprint = ""
	a.javdbAPIMu.Unlock()
}

func (a *App) javdbClient() (*javdb.Client, error) {
	s := a.effectiveJavDBSettings()
	if !s.JavDBEnabled {
		return nil, ErrJavDBDisabled
	}
	return javdb.New(a.javdbGuardInstance(), s.JavDBBaseURL).WithCookie(s.JavDBCookie), nil
}

// JavDBAPIClient returns a process-wide App API client while configuration
// remains unchanged so its bearer token and expiry are preserved across calls.
func (a *App) JavDBAPIClient() *javdbapi.Client {
	s := a.effectiveJavDBSettings()
	fingerprint := strings.Join([]string{
		s.JavDBAppBaseURL,
		s.JavDBAppKey,
		s.JavDBAppUsername,
		s.JavDBAppPassword,
		s.JavDBDeviceID,
	}, "\x00")
	a.javdbAPIMu.Lock()
	defer a.javdbAPIMu.Unlock()
	if a.javdbAPIClient != nil && a.javdbAPIFingerprint == fingerprint {
		return a.javdbAPIClient
	}
	var tokenExpiresAt time.Time
	if s.JavDBAppTokenExpiresAt != "" {
		if parsed, err := time.Parse(time.RFC3339, s.JavDBAppTokenExpiresAt); err == nil {
			tokenExpiresAt = parsed
		}
	}
	guard := a.javdbGuardInstance()
	var doer javdbapi.Doer
	if a.Fetcher != nil {
		doer = guard
	}
	a.javdbAPIClient = javdbapi.New(doer, javdbapi.Options{
		BaseURL:        s.JavDBAppBaseURL,
		Key:            s.JavDBAppKey,
		Username:       s.JavDBAppUsername,
		Password:       s.JavDBAppPassword,
		DeviceID:       s.JavDBDeviceID,
		Token:          s.JavDBAppToken,
		TokenExpiresAt: tokenExpiresAt,
		OnToken: func(deviceID, token string, expiresAt time.Time) {
			if guard != nil {
				guard.ReportAuthSuccess()
			}
			if a.Integrations != nil {
				saveCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_ = a.Integrations.SaveJavDBSession(saveCtx, deviceID, token, expiresAt)
			}
		},
		OnBlocked: func(reason string) {
			if guard != nil {
				guard.ReportBlocked(reason)
			}
		},
		OnAuthFailure: func(reason string) {
			if guard != nil {
				guard.ReportAuthFailure(reason)
			}
		},
	})
	a.javdbAPIFingerprint = fingerprint
	return a.javdbAPIClient
}

// JavDBAPIEnabled reports whether the App API path may be used at all.
func (a *App) JavDBAPIEnabled() bool {
	s := a.effectiveJavDBSettings()
	if !s.JavDBEnabled || strings.TrimSpace(s.JavDBAppKey) == "" {
		return false
	}
	if a.Integrations == nil && a.Config.JavDB.Enabled && !a.Config.JavDB.AppEnabled {
		return false
	}
	return true
}

// upsertSecondaryMovie stores a secondary JavDB movie without letting it
// overwrite non-empty primary (AVFan) fields in PostgreSQL.
func (a *App) upsertSecondaryMovie(ctx context.Context, candidate domain.Movie, sourceID string) (domain.Movie, error) {
	code := match.NormalizeCode(candidate.NormalizedCode)
	if code == "" {
		if codes := match.ExtractCodes(candidate.Title); len(codes) > 0 {
			code = match.NormalizeCode(codes[0])
		}
	}
	candidate.NormalizedCode = code
	candidate.SourceID = sourceID
	origExtID := strings.TrimSpace(candidate.ExternalID)
	origURL := strings.TrimSpace(candidate.URL)

	toSave := candidate
	if code != "" {
		existing, err := a.Store.MovieByCode(ctx, code)
		if err == nil && existing != nil {
			primaryProvider := strings.TrimSpace(existing.SourceID)
			if primaryProvider == "" {
				primaryProvider = "avbase"
			}
			merged, _ := metadata.Merge(*existing, primaryProvider, candidate, sourceID)
			merged.ID = existing.ID
			toSave = merged
		}
	}
	if err := a.Store.UpsertMovie(ctx, &toSave); err != nil {
		return domain.Movie{}, err
	}
	if origExtID != "" {
		_ = a.Store.UpsertExternalRef(ctx, sourceID, "movie", origExtID, origURL, toSave.ID)
	}
	toSave.ExternalID = origExtID
	if toSave.URL == "" {
		toSave.URL = origURL
	}
	return toSave, nil
}

// SearchJavDBAuxiliary searches JavDB via the active channel (App API if a key
// is configured, otherwise HTML web), honors guard rate limits/cache, and
// persists results strictly fill-only.
func (a *App) SearchJavDBAuxiliary(ctx context.Context, query string, limit int) (*JavDBSearchResult, error) {
	s := a.effectiveJavDBSettings()
	if !s.JavDBEnabled {
		return nil, ErrJavDBDisabled
	}
	if !s.JavDBSearch {
		return nil, ErrJavDBSearchDisabled
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("JavDB search query is required")
	}
	if limit <= 0 || limit > 30 {
		limit = 20
	}
	provider := javdb.SourceID
	if a.JavDBAPIEnabled() {
		provider = javdbapi.SourceID
	}
	guard := a.javdbGuardInstance()
	cacheKey := fmt.Sprintf("search:%s:%d:%s", provider, limit, strings.ToLower(query))
	if guard != nil {
		if raw, hit, negative := guard.CacheGet(cacheKey); hit {
			if negative {
				return &JavDBSearchResult{Provider: provider, Movies: []domain.Movie{}, Cached: true}, nil
			}
			if cachedMovies, ok := raw.([]domain.Movie); ok {
				return &JavDBSearchResult{Provider: provider, Movies: append([]domain.Movie(nil), cachedMovies...), Cached: true}, nil
			}
		}
	}

	var movies []domain.Movie
	var err error
	if provider == javdbapi.SourceID {
		movies, err = a.JavDBAPIClient().Search(ctx, query, limit)
	} else {
		var client *javdb.Client
		client, err = a.javdbClient()
		if err == nil {
			movies, err = client.Search(ctx, query)
		}
	}
	if err != nil {
		return nil, err
	}
	if len(movies) > limit {
		movies = movies[:limit]
	}
	persisted := make([]domain.Movie, 0, len(movies))
	for _, movie := range movies {
		saved, saveErr := a.upsertSecondaryMovie(ctx, movie, provider)
		if saveErr != nil {
			return nil, saveErr
		}
		persisted = append(persisted, saved)
	}
	if guard != nil {
		guard.CacheSet(cacheKey, append([]domain.Movie(nil), persisted...), len(persisted) == 0)
	}
	return &JavDBSearchResult{Provider: provider, Movies: persisted, Cached: false}, nil
}

// SearchJavDBAPI queries the mobile App API. Results are merged fill-only into
// the local catalog so AVFan primary fields are never overwritten.
func (a *App) SearchJavDBAPI(ctx context.Context, query string, limit int) ([]domain.Movie, error) {
	if !a.JavDBAPIEnabled() {
		return nil, javdbapi.ErrAPIKeyRequired
	}
	s := a.effectiveJavDBSettings()
	if !s.JavDBSearch {
		return nil, errors.New("JavDB discovery is disabled")
	}
	movies, err := a.JavDBAPIClient().Search(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	for index := range movies {
		saved, saveErr := a.upsertSecondaryMovie(ctx, movies[index], javdbapi.SourceID)
		if saveErr != nil {
			return nil, saveErr
		}
		movies[index] = saved
	}
	return movies, nil
}

// JavDBAPIMagnets returns magnet links for one App API movie id.
func (a *App) JavDBAPIMagnets(ctx context.Context, id string) ([]string, error) {
	if !a.JavDBAPIEnabled() {
		return nil, javdbapi.ErrAPIKeyRequired
	}
	return a.JavDBAPIClient().Magnets(ctx, id)
}

func (a *App) SearchJavDB(ctx context.Context, query string, limit int) ([]domain.Movie, error) {
	s := a.effectiveJavDBSettings()
	if !s.JavDBSearch {
		return nil, errors.New("JavDB discovery is disabled")
	}
	client, err := a.javdbClient()
	if err != nil {
		return nil, err
	}
	movies, err := client.Search(ctx, query)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	if len(movies) > limit {
		movies = movies[:limit]
	}
	for index := range movies {
		saved, saveErr := a.upsertSecondaryMovie(ctx, movies[index], javdb.SourceID)
		if saveErr != nil {
			return nil, saveErr
		}
		movies[index] = saved
	}
	return movies, nil
}

// EnrichMovieFromJavDB applies JavDB as a fill-only secondary source. It never
// replaces a non-empty primary field.
func (a *App) EnrichMovieFromJavDB(ctx context.Context, identifier string) (*EnrichmentResult, error) {
	s := a.effectiveJavDBSettings()
	if !s.JavDBEnabled || !s.JavDBMetadata {
		return nil, ErrJavDBMetadataDisabled
	}
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return nil, errors.New("movie identifier is required")
	}
	local, err := a.Store.MovieByID(ctx, identifier)
	if errors.Is(err, store.ErrNotFound) {
		local, err = a.Store.MovieByCode(ctx, match.NormalizeCode(identifier))
	}
	if err != nil {
		return nil, err
	}
	candidate, provider, err := a.javdbCandidate(ctx, local, identifier)
	if err != nil {
		return nil, err
	}
	primaryProvider := strings.TrimSpace(local.SourceID)
	if primaryProvider == "" {
		primaryProvider = "avbase"
	}
	merged, filled := metadata.Merge(*local, primaryProvider, *candidate, provider)
	if err := a.Store.UpsertMovie(ctx, &merged); err != nil {
		return nil, err
	}
	// The fill-only merge keeps the primary cover, so the JavDB image never
	// reaches movies.cover_url on a movie that already had one. A successful
	// same-movie enrichment still proves the image belongs to this movie, so
	// record it as an independent lower-priority candidate; it then remains
	// available if the primary cover later disappears or starts failing.
	if rawURL := strings.TrimSpace(candidate.CoverURL); rawURL != "" {
		source := provider
		if strings.EqualFold(source, javdbapi.SourceID) {
			source = "javdb"
		}
		if _, err := a.Store.RegisterMovieCoverCandidate(ctx, merged.ID, domain.CoverCandidate{
			Source: source, URL: rawURL, Referer: coverRefererForURL(candidate.URL), Origin: "auto",
		}); err != nil {
			return nil, err
		}
	}
	if candidate.ExternalID != "" {
		_ = a.Store.UpsertExternalRef(ctx, provider, "movie", candidate.ExternalID, candidate.URL, merged.ID)
	}
	return &EnrichmentResult{
		Movie: merged, Provider: provider, FilledFields: filled, PrimaryProvider: primaryProvider,
	}, nil
}

// javdbCandidate resolves one secondary candidate, preferring the App API when
// enabled and reusing stored external_refs before performing a search+detail
// pair.
func (a *App) javdbCandidate(ctx context.Context, local *domain.Movie, identifier string) (*domain.Movie, string, error) {
	type source struct {
		name      string
		needsFull bool
		get       func(context.Context, string) ([]domain.Movie, error)
		one       func(context.Context, string) (*domain.Movie, error)
	}
	sources := []source{}
	if a.JavDBAPIEnabled() {
		client := a.JavDBAPIClient()
		sources = append(sources, source{
			name: javdbapi.SourceID,
			get: func(callCtx context.Context, query string) ([]domain.Movie, error) {
				return client.Search(callCtx, query, 10)
			},
			one: func(callCtx context.Context, id string) (*domain.Movie, error) {
				return client.Detail(callCtx, id)
			},
		})
	}
	htmlClient, err := a.javdbClient()
	if err == nil {
		sources = append(sources, source{
			name:      javdb.SourceID,
			needsFull: true,
			get: func(callCtx context.Context, query string) ([]domain.Movie, error) {
				return htmlClient.Search(callCtx, query)
			},
			one: func(callCtx context.Context, id string) (*domain.Movie, error) {
				return htmlClient.Detail(callCtx, id)
			},
		})
	}
	if len(sources) == 0 {
		return nil, "", ErrJavDBDisabled
	}

	guard := a.javdbGuardInstance()
	codeKey := strings.ToUpper(strings.TrimSpace(local.NormalizedCode))
	if codeKey == "" {
		codeKey = strings.TrimSpace(identifier)
	}

	var lastErr error
	for _, candidateSource := range sources {
		cacheKey := "detail:" + candidateSource.name + ":" + codeKey
		if guard != nil {
			if raw, hit, negative := guard.CacheGet(cacheKey); hit {
				if negative {
					continue
				}
				if cached, ok := raw.(domain.Movie); ok {
					copyMovie := cached
					return &copyMovie, candidateSource.name, nil
				}
			}
		}

		var found *domain.Movie
		if local.ID != "" && a.Store != nil {
			if extID, _, refErr := a.Store.ExternalRefByMovie(ctx, candidateSource.name, "movie", local.ID); refErr == nil && extID != "" {
				detail, detailErr := candidateSource.one(ctx, extID)
				if detailErr == nil && detail != nil {
					found = detail
				} else if detailErr != nil {
					lastErr = detailErr
					if isJavDBBreakerError(detailErr) {
						return nil, "", detailErr
					}
				}
			}
		}

		if found == nil && local.NormalizedCode != "" {
			results, searchErr := candidateSource.get(ctx, local.NormalizedCode)
			if searchErr == nil {
				for index := range results {
					if strings.EqualFold(results[index].NormalizedCode, local.NormalizedCode) {
						found = &results[index]
						break
					}
				}
				if found != nil && candidateSource.needsFull && found.ExternalID != "" {
					if detail, detailErr := candidateSource.one(ctx, found.ExternalID); detailErr == nil && detail != nil {
						found = detail
					} else if detailErr != nil && isJavDBBreakerError(detailErr) {
						return nil, "", detailErr
					}
				}
			} else {
				lastErr = searchErr
				if isJavDBBreakerError(searchErr) {
					return nil, "", searchErr
				}
			}
		}

		if found == nil && local.NormalizedCode == "" {
			detail, detailErr := candidateSource.one(ctx, identifier)
			if detailErr != nil {
				lastErr = detailErr
				if isJavDBBreakerError(detailErr) {
					return nil, "", detailErr
				}
			} else {
				found = detail
			}
		}

		if found != nil {
			if guard != nil {
				guard.CacheSet(cacheKey, *found, false)
			}
			return found, candidateSource.name, nil
		}
		if guard != nil && lastErr == nil {
			guard.CacheSet(cacheKey, nil, true)
		}
	}
	if lastErr != nil {
		return nil, "", lastErr
	}
	return nil, "", errors.New("JavDB returned no candidate for " + identifier)
}

func isJavDBBreakerError(err error) bool {
	var guardErr *javdbguard.GuardError
	return errors.As(err, &guardErr) || errors.Is(err, javdbapi.ErrBlocked)
}

// JavDBMovieMagnets looks up supplemental magnets for one movie on demand
// without inserting them into the local resource pool.
func (a *App) JavDBMovieMagnets(ctx context.Context, movieID string) (*JavDBMagnetsResult, error) {
	s := a.effectiveJavDBSettings()
	if !s.JavDBEnabled {
		return nil, ErrJavDBDisabled
	}
	if !s.JavDBSearch {
		return nil, ErrJavDBSearchDisabled
	}
	movieID = strings.TrimSpace(movieID)
	if movieID == "" {
		return nil, errors.New("movie id is required")
	}
	movie, err := a.Store.MovieByID(ctx, movieID)
	if errors.Is(err, store.ErrNotFound) {
		movie, err = a.Store.MovieByCode(ctx, match.NormalizeCode(movieID))
	}
	if err != nil {
		return nil, err
	}

	provider := javdb.SourceID
	if a.JavDBAPIEnabled() {
		provider = javdbapi.SourceID
	}
	guard := a.javdbGuardInstance()
	cacheKey := "magnets:" + provider + ":" + strings.ToUpper(firstNonEmpty(movie.NormalizedCode, movie.ID))
	if guard != nil {
		if raw, hit, negative := guard.CacheGet(cacheKey); hit {
			var items []domain.RemoteMagnet
			if !negative {
				if cached, ok := raw.([]domain.RemoteMagnet); ok {
					items = append([]domain.RemoteMagnet(nil), cached...)
				}
			}
			a.markExistingPoolMagnets(ctx, movie.ID, items)
			return &JavDBMagnetsResult{
				MovieID: movie.ID, Code: movie.NormalizedCode, Provider: provider,
				Cached: true, Magnets: nonNilRemoteMagnets(items),
			}, nil
		}
	}

	extID, err := a.resolveJavDBExternalID(ctx, provider, movie)
	if err != nil {
		return nil, err
	}
	if extID == "" {
		if guard != nil {
			guard.CacheSet(cacheKey, []domain.RemoteMagnet(nil), true)
		}
		return &JavDBMagnetsResult{
			MovieID: movie.ID, Code: movie.NormalizedCode, Provider: provider,
			Cached: false, Magnets: []domain.RemoteMagnet{},
		}, nil
	}

	var items []domain.RemoteMagnet
	if provider == javdbapi.SourceID {
		items, err = a.JavDBAPIClient().MagnetsDetailed(ctx, extID)
	} else {
		var webClient *javdb.Client
		webClient, err = a.javdbClient()
		if err == nil {
			items, err = webClient.MagnetsDetailed(ctx, extID)
		}
	}
	if err != nil {
		return nil, err
	}
	if guard != nil {
		guard.CacheSet(cacheKey, append([]domain.RemoteMagnet(nil), items...), len(items) == 0)
	}
	a.markExistingPoolMagnets(ctx, movie.ID, items)
	return &JavDBMagnetsResult{
		MovieID: movie.ID, Code: movie.NormalizedCode, Provider: provider,
		Cached: false, Magnets: nonNilRemoteMagnets(items),
	}, nil
}

func (a *App) resolveJavDBExternalID(ctx context.Context, provider string, movie *domain.Movie) (string, error) {
	if extID, _, err := a.Store.ExternalRefByMovie(ctx, provider, "movie", movie.ID); err == nil && extID != "" {
		return extID, nil
	}
	code := strings.TrimSpace(movie.NormalizedCode)
	if code == "" {
		return "", nil
	}
	var results []domain.Movie
	var err error
	if provider == javdbapi.SourceID {
		results, err = a.JavDBAPIClient().Search(ctx, code, 10)
	} else {
		var webClient *javdb.Client
		webClient, err = a.javdbClient()
		if err == nil {
			results, err = webClient.Search(ctx, code)
		}
	}
	if err != nil {
		return "", err
	}
	for _, item := range results {
		if strings.EqualFold(item.NormalizedCode, code) && item.ExternalID != "" {
			_ = a.Store.UpsertExternalRef(ctx, provider, "movie", item.ExternalID, item.URL, movie.ID)
			return item.ExternalID, nil
		}
	}
	return "", nil
}

func (a *App) markExistingPoolMagnets(ctx context.Context, movieID string, items []domain.RemoteMagnet) {
	if len(items) == 0 || a.Store == nil {
		return
	}
	existing, err := a.Store.ResourcesForMovie(ctx, movieID)
	if err != nil || len(existing) == 0 {
		return
	}
	hashes := make(map[string]bool, len(existing))
	uriHashes := make(map[string]bool, len(existing))
	for _, res := range existing {
		if h := strings.ToLower(strings.TrimSpace(res.Infohash)); h != "" {
			hashes[h] = true
		}
		if uh := strings.TrimSpace(res.URIHash); uh != "" {
			uriHashes[uh] = true
		}
	}
	for index := range items {
		hash := strings.ToLower(strings.TrimSpace(items[index].Hash))
		if (hash != "" && hashes[hash]) || uriHashes[domain.HashName(strings.TrimSpace(items[index].URI))] {
			items[index].AlreadyInPool = true
		}
	}
}

func nonNilRemoteMagnets(items []domain.RemoteMagnet) []domain.RemoteMagnet {
	if items == nil {
		return []domain.RemoteMagnet{}
	}
	return items
}

// DeliverJavDBMagnet persists only the single user-selected supplemental magnet
// and delivers it through qBittorrent or CloudDrive2.
func (a *App) DeliverJavDBMagnet(ctx context.Context, movieID string, req JavDBDeliverRequest) (any, error) {
	s := a.effectiveJavDBSettings()
	if !s.JavDBEnabled {
		return nil, ErrJavDBDisabled
	}
	if !s.JavDBSearch {
		return nil, ErrJavDBSearchDisabled
	}
	target := strings.ToLower(strings.TrimSpace(req.Target))
	switch target {
	case "qbittorrent", "qb":
		target = "qbittorrent"
	case "cd2", cd2.TargetID:
		target = cd2.TargetID
	default:
		return nil, errors.New("delivery target must be qbittorrent or cd2")
	}
	parsed, err := momo.ParseMagnet(req.URI)
	if err != nil {
		return nil, fmt.Errorf("invalid magnet URI: %w", err)
	}
	movie, err := a.Store.MovieByID(ctx, strings.TrimSpace(movieID))
	if err != nil {
		return nil, err
	}
	sourceID := javdb.SourceID
	if a.JavDBAPIEnabled() {
		sourceID = javdbapi.SourceID
	}
	var quality []string
	if req.HD {
		quality = []string{"HD"}
	}
	var subtitles []string
	if req.Subtitle {
		subtitles = []string{"中字"}
	}
	resource := domain.Resource{
		SourceID:    sourceID,
		MovieID:     movie.ID,
		AssetType:   "magnet",
		URI:         parsed.URI,
		URIHash:     domain.HashName(parsed.URI),
		Infohash:    parsed.Infohash,
		Name:        firstNonEmpty(strings.TrimSpace(req.Name), parsed.Display, movie.NormalizedCode),
		SizeBytes:   req.SizeBytes,
		Quality:     quality,
		Subtitles:   subtitles,
		PublishedAt: strings.TrimSpace(req.PublishedAt),
		Metadata:    map[string]any{"origin": "javdb_auxiliary"},
	}
	if err := a.Store.UpsertResource(ctx, &resource); err != nil {
		return nil, err
	}
	if saved, loadErr := a.Store.ResourceByID(ctx, resource.ID); loadErr == nil && saved != nil {
		resource = *saved
	}
	if target == "qbittorrent" {
		service, err := a.QBittorrentService()
		if err != nil {
			return nil, err
		}
		return service.Apply(ctx, *movie, resource)
	}
	savePath := strings.TrimSpace(req.SavePath)
	if savePath == "" {
		savePath = a.Integrations.Settings().CD2SaveDir
	}
	service, err := a.CD2Service(ctx)
	if err != nil {
		return nil, err
	}
	defer service.Close()
	return service.Apply(ctx, *movie, resource, savePath)
}

func ParseJavDBRankingKind(raw string) (javdb.RankingSpec, string, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" {
		value = "censored_daily"
	}
	if value == "top250" || value == "top250_all" {
		return javdb.RankingSpec{Category: "top250", Year: "all"}, "top250_all", nil
	}
	if strings.HasPrefix(value, "top250_") {
		yearStr := strings.TrimPrefix(value, "top250_")
		year, err := strconv.Atoi(yearStr)
		if err != nil || year < 1990 || year > 2100 {
			return javdb.RankingSpec{}, "", errors.New("unsupported JavDB Top250 year")
		}
		return javdb.RankingSpec{Category: "top250", Year: yearStr}, "top250_" + yearStr, nil
	}
	parts := strings.Split(value, "_")
	if len(parts) != 2 {
		return javdb.RankingSpec{}, "", errors.New("unsupported JavDB ranking kind")
	}
	category, period := parts[0], parts[1]
	switch category {
	case "censored", "uncensored", "playback":
	default:
		return javdb.RankingSpec{}, "", errors.New("unsupported JavDB ranking category")
	}
	switch period {
	case "daily", "weekly", "monthly":
	default:
		return javdb.RankingSpec{}, "", errors.New("unsupported JavDB ranking period")
	}
	return javdb.RankingSpec{Category: category, Period: period}, category + "_" + period, nil
}

func javdbRankingLabel(canonicalKind string) string {
	labels := map[string]string{
		"censored_daily":     "有码日榜",
		"censored_weekly":    "有码周榜",
		"censored_monthly":   "有码月榜",
		"uncensored_daily":   "无码日榜",
		"uncensored_weekly":  "无码周榜",
		"uncensored_monthly": "无码月榜",
		"playback_daily":     "热播日榜",
		"playback_weekly":    "热播周榜",
		"playback_monthly":   "热播月榜",
		"top250_all":         "Top250 全部",
	}
	if label := labels[canonicalKind]; label != "" {
		return label
	}
	if strings.HasPrefix(canonicalKind, "top250_") {
		return "Top250 " + strings.TrimPrefix(canonicalKind, "top250_")
	}
	return canonicalKind
}

func (a *App) LatestJavDBRanking(ctx context.Context, kind string, pages int) (*domain.Ranking, error) {
	_, canonicalKind, err := ParseJavDBRankingKind(kind)
	if err != nil {
		return nil, err
	}
	if pages <= 0 {
		pages = 1
	}
	if pages > 2 {
		pages = 2
	}
	return a.Store.LatestRankingPages(ctx, javdb.SourceID, canonicalKind, pages)
}

func (a *App) StartJavDBRankingSync(kind string, pages int) (*tasks.Operation, error) {
	s := a.effectiveJavDBSettings()
	if !s.JavDBEnabled {
		return nil, ErrJavDBDisabled
	}
	if !s.JavDBRanking {
		return nil, ErrJavDBRankingDisabled
	}
	spec, canonicalKind, err := ParseJavDBRankingKind(kind)
	if err != nil {
		return nil, err
	}
	if pages <= 0 {
		pages = 1
	}
	if pages > 2 {
		pages = 2
	}
	hasWebCookie := strings.TrimSpace(s.JavDBCookie) != ""
	hasAppLogin := strings.TrimSpace(s.JavDBAppKey) != "" &&
		strings.TrimSpace(s.JavDBAppUsername) != "" &&
		strings.TrimSpace(s.JavDBAppPassword) != ""
	if spec.Category == "top250" && !hasWebCookie && !hasAppLogin {
		return nil, ErrJavDBLoginRequired
	}

	return a.Tasks.Start("javdb:ranking:"+canonicalKind, "javdb_ranking", "同步 JavDB "+javdbRankingLabel(canonicalKind), 5*time.Minute,
		func(ctx context.Context, progress func(int, string)) (any, error) {
			batchAt := time.Now().UTC()
			var lastSummary *RankingSyncSummary
			var warnings []string
			rankOffset := 0
			for page := 1; page <= pages; page++ {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				progress(((page-1)*85)/pages+5, fmt.Sprintf("正在获取 %s 第 %d/%d 页", javdbRankingLabel(canonicalKind), page, pages))
				pageSpec := spec
				pageSpec.Page = page
				var movies []domain.Movie
				entrySourceID := javdb.SourceID
				var fetchErr error
				if spec.Category == "top250" && a.JavDBAPIEnabled() && hasAppLogin {
					entrySourceID = javdbapi.SourceID
					movies, fetchErr = a.JavDBAPIClient().Top250(ctx, spec.Year, page, 50)
				} else {
					webClient := javdb.New(a.javdbGuardInstance(), s.JavDBBaseURL).WithCookie(s.JavDBCookie)
					movies, fetchErr = webClient.RankingBySpec(ctx, pageSpec)
				}
				if fetchErr != nil {
					if page == 1 {
						return nil, fetchErr
					}
					warnings = append(warnings, proxy.RedactText(fetchErr.Error()))
					break
				}
				if len(movies) == 0 && page > 1 {
					break
				}
				entries := make([]domain.RankingEntry, 0, len(movies))
				hashInput := canonicalKind + "|" + strconv.Itoa(page)
				for index, movie := range movies {
					origExtID := strings.TrimSpace(movie.ExternalID)
					saved, saveErr := a.upsertSecondaryMovie(ctx, movie, entrySourceID)
					if saveErr != nil {
						return nil, saveErr
					}
					if entrySourceID != javdb.SourceID {
						saved.ExternalID = ""
					} else {
						saved.ExternalID = origExtID
					}
					entries = append(entries, domain.RankingEntry{
						Rank:  rankOffset + index + 1,
						Page:  page,
						Movie: saved,
						Score: saved.Rating,
					})
					hashInput += "|" + firstNonEmpty(saved.NormalizedCode, saved.ID)
				}
				rankOffset += len(movies)
				rawSum := sha256.Sum256([]byte(hashInput))
				ranking := domain.Ranking{
					SourceID:   javdb.SourceID,
					Kind:       canonicalKind,
					CapturedAt: batchAt,
					Page:       page,
					RawHash:    hex.EncodeToString(rawSum[:]),
					Entries:    entries,
				}
				if err := a.Store.SaveRanking(ctx, &ranking); err != nil {
					return nil, err
				}
				lastSummary = &RankingSyncSummary{
					Kind:       canonicalKind,
					Page:       page,
					Entries:    len(entries),
					CapturedAt: batchAt.Format(time.RFC3339),
				}
			}
			progress(98, "JavDB 榜单同步完成")
			if lastSummary != nil && len(warnings) > 0 {
				lastSummary.Warnings = warnings
			}
			return lastSummary, nil
		})
}

func (a *App) TestJavDBConnection(ctx context.Context) (*JavDBTestResult, error) {
	s := a.effectiveJavDBSettings()
	start := time.Now()
	if strings.TrimSpace(s.JavDBAppKey) != "" {
		client := a.JavDBAPIClient()
		hasCreds := strings.TrimSpace(s.JavDBAppUsername) != "" && strings.TrimSpace(s.JavDBAppPassword) != ""
		if hasCreds && strings.TrimSpace(s.JavDBAppToken) == "" {
			if err := client.Login(ctx); err != nil {
				return nil, err
			}
			return &JavDBTestResult{
				Channel:   "app",
				Message:   "JavDB App API 登录验证通过",
				HasLogin:  true,
				LatencyMS: time.Since(start).Milliseconds(),
			}, nil
		}
		if _, err := client.Search(ctx, "SSIS-001", 1); err != nil {
			return nil, err
		}
		msg := "JavDB App API 连通正常（匿名签名模式）"
		if hasCreds {
			msg = "JavDB App API 会话与接口连通正常"
		}
		return &JavDBTestResult{
			Channel:   "app",
			Message:   msg,
			HasLogin:  hasCreds,
			LatencyMS: time.Since(start).Milliseconds(),
		}, nil
	}

	webClient := javdb.New(a.javdbGuardInstance(), s.JavDBBaseURL).WithCookie(s.JavDBCookie)
	if strings.TrimSpace(s.JavDBCookie) != "" {
		valid, err := webClient.CheckSession(ctx)
		if err != nil {
			return nil, err
		}
		if !valid {
			return nil, errors.New("JavDB 网页 Cookie 无效或已过期")
		}
		return &JavDBTestResult{
			Channel:   "web",
			Message:   "JavDB 网页 Cookie 登录态有效",
			HasLogin:  true,
			LatencyMS: time.Since(start).Milliseconds(),
		}, nil
	}

	if err := webClient.PingPublic(ctx); err != nil {
		return nil, err
	}
	msg := "JavDB 网页匿名连通正常（可浏览公开榜单与磁力；如需搜索或 Top250 请补充 Cookie 或 API Key）"
	if strings.TrimSpace(s.JavDBAppUsername) != "" {
		msg = "JavDB 网页匿名连通正常（检测到已填账号但高级选项未填 API Key，当前不会发起 App 登录）"
	}
	return &JavDBTestResult{
		Channel:   "web",
		Message:   msg,
		HasLogin:  false,
		LatencyMS: time.Since(start).Milliseconds(),
	}, nil
}

func (a *App) ClearJavDBSettings(ctx context.Context) (integrations.View, error) {
	if _, err := a.Integrations.ClearJavDB(ctx); err != nil {
		return integrations.View{}, err
	}
	a.ResetJavDBRuntime(true)
	return a.IntegrationsView(), nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
