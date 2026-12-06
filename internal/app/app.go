package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/cover"
	"mgb-light/internal/delivery/cd2"
	qbittorrent "mgb-light/internal/delivery/qbittorrent"
	"mgb-light/internal/discovery/avfan"
	"mgb-light/internal/discovery/javdbapi"
	"mgb-light/internal/discovery/javdbguard"
	"mgb-light/internal/discovery/sehuatang"
	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
	"mgb-light/internal/flaresolverr"
	"mgb-light/internal/importer/momo"
	"mgb-light/internal/integrations"
	"mgb-light/internal/match"
	"mgb-light/internal/proxy"
	"mgb-light/internal/secret"
	"mgb-light/internal/store"
	"mgb-light/internal/tasks"
	"mgb-light/internal/telegram"
)

const ProbeURL = "https://avfan.com/en"

var ErrAVFanSessionInvalid = errors.New("AVFan login session is invalid or expired")
var ErrAVFanCookieIncomplete = errors.New("AVFan cookie is incomplete: remember_token is required")

var avfanRankingKinds = []string{"hot_24h", "hot_7d", "hot_30d", "fanza_ranking"}

var avfanRankingLabels = map[string]string{
	"hot_24h":       "24 小时热度榜",
	"hot_7d":        "7 天热度榜",
	"hot_30d":       "30 天热度榜",
	"fanza_ranking": "FANZA 排行",
}

func avfanRankingLabel(kind string) string {
	if label := avfanRankingLabels[kind]; label != "" {
		return label
	}
	return kind
}

type App struct {
	Config       config.Config
	Logger       *slog.Logger
	Store        *store.Store
	Secret       *secret.Box
	ProxyManager *proxy.Manager
	Fetcher      *fetch.Fetcher
	Integrations *integrations.Manager
	Tasks        *tasks.Manager
	// CoverProxy is the same-origin image pipeline for movie covers. It only
	// ever fetches a registered candidate, never a client-supplied URL.
	CoverProxy *cover.Proxy

	javdbGuardMu        sync.Mutex
	javdbGuard          *javdbguard.Guard
	javdbAPIMu          sync.Mutex
	javdbAPIClient      *javdbapi.Client
	javdbAPIFingerprint string
	flareSolverrMu      sync.Mutex
	flareClient         *flaresolverr.Client
	flareSolverrKey     string
	poolWrites          sync.RWMutex

	// Telegram CSV import state. Pending confirmations and file unique ids live
	// in process memory only; no file content or token is retained.
	telegramMu          sync.Mutex
	telegramPending     map[string]pendingTelegramImport
	telegramPendingByID map[telegramConfirmKey]pendingTelegramImport
	telegramFiles       map[string]telegramImportRecord
	telegramImportStart func(path string, cleanup func(string)) (*tasks.Operation, error)
	telegramFetcher     telegram.Fetcher

	// OnEmbyItemArrived / OnEmbyItemRemoved are optional hooks used by the
	// cleanup layer. They run after the snapshot and changelog are persisted so
	// a hook failure can never lose library history.
	OnEmbyItemArrived func(context.Context, *domain.EmbyItem)
	OnEmbyItemRemoved func(context.Context, *domain.EmbyItem)

	embyExpectMu     sync.Mutex
	embyExpectations map[string]time.Time
	// embyItemLocks stripes inbound webhook processing per Emby item so
	// duplicate callbacks cannot both read the same pre-update snapshot.
	embyItemLocks [64]sync.Mutex
}

func New(ctx context.Context, cfg config.Config, logger *slog.Logger) (*App, error) {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if err := os.MkdirAll(cfg.App.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	box, keyErr := secret.NewFromEnvironment(cfg.App.DataDir)
	if keyErr != nil {
		logger.Warn("encryption key unavailable; encrypted settings writes are disabled", "error", keyErr.Error())
	}
	dsn, err := cfg.DatabaseURL()
	if err != nil {
		return nil, err
	}
	st, err := store.Open(ctx, dsn, box)
	if err != nil {
		return nil, err
	}
	manager, err := proxy.NewManager(ctx, st, cfg)
	if err != nil {
		st.Close()
		return nil, fmt.Errorf("initialize proxy registry: %w", err)
	}
	fetcher := fetch.New(manager.Registry(), cfg, logger)
	integrationsManager := integrations.NewManager(ctx, st, cfg)
	application := &App{
		Config:       cfg,
		Logger:       logger,
		Store:        st,
		Secret:       box,
		ProxyManager: manager,
		Fetcher:      fetcher,
		Integrations: integrationsManager,
		javdbGuard:   newJavDBGuard(fetcher, integrationsManager.Settings()),
		Tasks: tasks.NewManagerWithHistory(ctx, func(log tasks.Log) error {
			archiveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			log.Task.Error = tasks.LogText(proxy.RedactText(log.Task.Error))
			log.Task.Label = tasks.LogText(log.Task.Label)
			err := st.SaveTaskLog(archiveCtx, log)
			if err != nil {
				logger.Warn("could not archive task log", "task", log.Task.ID, "error", proxy.RedactText(err.Error()))
			}
			return err
		}),
	}
	// Wire the optional FlareSolverr fallback after the App exists: the adapter
	// reads live integration settings on every solve, so later saves take effect
	// without a restart.
	application.EnableFlareSolverr()
	coverLookup, lookupErr := cover.ProxyDNSResolver(cfg.Cover.ProxyDNS)
	if lookupErr != nil {
		fetcher.Close()
		st.Close()
		return nil, fmt.Errorf("initialize cover resolver: %w", lookupErr)
	}
	application.CoverProxy = &cover.Proxy{
		Fetcher: fetcher,
		Cache:   cover.NewMediaCache(filepath.Join(cfg.App.DataDir, "cover-cache")),
		Headers: application.coverRequestHeaders,
		Lookup:  coverLookup,
	}
	return application, nil
}

func (a *App) Close() error {
	if a == nil || a.Store == nil {
		return nil
	}
	// Cancel background tasks before dropping the database handle they use.
	if a.Tasks != nil {
		a.Tasks.CancelAll()
	}
	if a.Fetcher != nil {
		a.Fetcher.Close()
	}
	a.closeFlareSolverrClient()
	return a.Store.Close()
}

func (a *App) Migrate(ctx context.Context) error {
	if err := a.Store.Migrate(ctx); err != nil {
		return err
	}
	if err := a.Store.SeedSources(ctx); err != nil {
		return err
	}
	if err := a.Store.InsertDeliveryTarget(ctx, "qbittorrent", "qbittorrent", "qBittorrent", true); err != nil {
		return err
	}
	if err := a.Store.InsertDeliveryTarget(ctx, "clouddrive2", "clouddrive2", "CloudDrive2", true); err != nil {
		return err
	}
	return nil
}

type SehuatangSyncSummary struct {
	Source         string `json:"source"`
	Fixture        bool   `json:"fixture"`
	ForumID        string `json:"forum_id,omitempty"`
	ForumName      string `json:"forum_name,omitempty"`
	ThreadTypeID   string `json:"thread_type_id,omitempty"`
	ThreadTypeName string `json:"thread_type_name,omitempty"`
	// Stage is the last capture phase reached: list, thread or completed.
	Stage string `json:"stage"`
	// Posts counts committed posts; Resources counts extracted resources. The
	// new/existing split below keeps "attempted" from being read as "new".
	Posts             int `json:"posts"`
	NewPosts          int `json:"new_posts"`
	UpdatedPosts      int `json:"updated_posts"`
	Resources         int `json:"resources"`
	NewResources      int `json:"new_resources"`
	ExistingResources int `json:"existing_resources"`
	FailedPosts       int `json:"failed_posts"`
	MatchedMovies     int `json:"matched_movies"`
	AutomaticMatch    int `json:"automatic_matches"`
	CreatedMovies     int `json:"created_movies"`
	Skipped           int `json:"skipped"`
}

func (a *App) SyncSehuatang(ctx context.Context, fixtureManifest string) (*SehuatangSyncSummary, error) {
	return a.SyncSehuatangPages(ctx, fixtureManifest, 20)
}

func (a *App) SyncSehuatangPages(ctx context.Context, fixtureManifest string, maxPages int) (*SehuatangSyncSummary, error) {
	outcome, err := a.syncSehuatangPages(ctx, fixtureManifest, maxPages, "", "", nil)
	if outcome == nil {
		return nil, err
	}
	// A partial run still reports what was committed; the error carries the
	// stage and progress so callers never lose the outcome of a failed run.
	return outcome.Summary, err
}

type SehuatangSyncOptions struct {
	MaxPages int
	ForumID  string
	TypeID   string
}

type SehuatangPageRange struct {
	StartPage int
	EndPage   int
}

func threadTypeLabel(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	return " · " + name
}

type sehuatangSyncOutcome struct {
	Summary *SehuatangSyncSummary
	Movies  []domain.Movie
}

func (a *App) syncSehuatangPages(ctx context.Context, fixtureManifest string, maxPages int, forumID, typeID string, progress func(int, string)) (*sehuatangSyncOutcome, error) {
	return a.syncSehuatangRange(ctx, fixtureManifest, SehuatangPageRange{StartPage: 1, EndPage: maxPages},
		forumID, typeID, nil, progress)
}

type collectionPlanOptions struct {
	PageRange       SehuatangPageRange
	IncludeKeywords []string
	ExcludeKeywords []string
}

func (a *App) syncSehuatangRange(ctx context.Context, fixtureManifest string, pages SehuatangPageRange,
	forumID, typeID string, keywords *collectionPlanOptions,
	progress func(int, string),
) (*sehuatangSyncOutcome, error) {
	if !a.poolWrites.TryRLock() {
		return nil, ErrPoolCleanupBusy
	}
	defer a.poolWrites.RUnlock()
	forumID = strings.TrimSpace(forumID)
	if forumID == "" {
		forumID = sehuatang.DefaultForumID
	}
	if pages.StartPage <= 0 {
		pages.StartPage = 1
	}
	if pages.EndPage < pages.StartPage {
		pages.EndPage = pages.StartPage
	}
	if pages.EndPage > 20 {
		pages.EndPage = 20
	}
	if pages.StartPage > pages.EndPage {
		pages.StartPage = pages.EndPage
	}
	if _, err := sehuatang.ForumListURL(forumID); err != nil {
		return nil, err
	}
	if !sehuatang.IsCollectionForum(forumID) {
		return nil, errors.New("该论坛分区不在采集范围内")
	}
	allThreadTypes := strings.EqualFold(strings.TrimSpace(typeID), "all")
	typeID = strings.TrimSpace(typeID)
	if allThreadTypes {
		typeID = ""
	} else if typeID == "" {
		if forum, ok := sehuatang.ForumByID(forumID); ok {
			typeID = forum.DefaultThreadTypeID
		}
	}
	if typeID != "" {
		if _, ok := sehuatang.ForumThreadType(forumID, typeID); !ok {
			return nil, errors.New("sehuatang thread type is not available for this forum")
		}
	}
	forumName := sehuatang.ForumName(forumID)
	threadTypeName := ""
	if typeID != "" {
		if threadType, ok := sehuatang.ForumThreadType(forumID, typeID); ok {
			threadTypeName = threadType.Name
		}
	}
	settings := a.Integrations.Settings()
	client := sehuatang.New(a.Fetcher, settings.SehuatangBaseURL, settings.SehuatangCookie).
		WithForum(forumID)
	if typeID != "" {
		client = client.WithThreadType(typeID)
	}
	client = client.WithMaxPages(pages.EndPage - pages.StartPage + 1)
	// Track the stage even when the caller has no progress sink (for example
	// the collection CLI). A failed run must be able to say whether it died in
	// the list, while fetching a thread, or while writing to the database.
	stage := "list"
	trackProgress := func(value sehuatang.SyncProgress) {
		stage = value.Stage
		if progress == nil {
			return
		}
		switch value.Stage {
		case "list":
			if value.Page > pages.EndPage {
				return
			}
			progress(8, fmt.Sprintf("正在读取%s%s第 %d 页", forumName, threadTypeLabel(threadTypeName), value.Page))
		case "thread":
			percent := 15
			if value.ThreadsTotal > 0 {
				percent = 10 + (70*value.ThreadsDone)/value.ThreadsTotal
			}
			current := value.ThreadsDone + 1
			if current > value.ThreadsTotal {
				current = value.ThreadsTotal
			}
			progress(percent, fmt.Sprintf("正在抓取帖子 %d/%d", current, value.ThreadsTotal))
		}
	}
	fixtureMode := strings.TrimSpace(fixtureManifest) != ""
	if fixtureMode {
		fixture, err := sehuatang.LoadFixture(fixtureManifest)
		if err != nil {
			return nil, err
		}
		client = sehuatang.NewFromFixture(fixture)
	}
	client = client.WithProgress(trackProgress)
	summary := &SehuatangSyncSummary{
		Source: sehuatang.SourceID, Fixture: fixtureMode,
		ForumID: forumID, ForumName: forumName,
		ThreadTypeID: typeID, ThreadTypeName: threadTypeName,
		Stage: "list",
	}
	outcome := &sehuatangSyncOutcome{Summary: summary, Movies: []domain.Movie{}}
	seenMovies := map[string]bool{}
	ingestedMovieIDs := []string{}
	ingestedResourceIDs := []string{}
	committed := 0
	emit := func(parsed sehuatang.ParsedPost) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if keywords != nil && !collectionKeywordsMatch(parsed.Post, *keywords) {
			summary.Skipped++
			return nil
		}
		if parsed.Post.ForumID == "" {
			parsed.Post.ForumID = forumID
		}
		// Any database work (movie lookup/creation and the bundle save) belongs
		// to the save stage, including a failure before the bundle write.
		stage = "save"
		var movie *domain.Movie
		if parsed.Code != "" {
			found, lookupErr := a.Store.MovieByCode(ctx, parsed.Code)
			if lookupErr == nil {
				movie = found
				a.registerCollectionCover(ctx, movie.ID, parsed.Post)
				for resourceIndex := range parsed.Resources {
					parsed.Resources[resourceIndex].MovieID = movie.ID
				}
			} else if errors.Is(lookupErr, store.ErrNotFound) {
				title := strings.TrimSpace(parsed.Post.Title)
				if title == "" {
					title = parsed.Code
				}
				movie = &domain.Movie{
					NormalizedCode: parsed.Code,
					Title:          title,
					SourceID:       sehuatang.SourceID,
					ExternalID:     parsed.Post.ExternalID,
					URL:            parsed.Post.URL,
					CoverURL:       firstCollectionImage(parsed.Post),
				}
				if err := a.Store.UpsertMovie(ctx, movie); err != nil {
					return err
				}
				for resourceIndex := range parsed.Resources {
					parsed.Resources[resourceIndex].MovieID = movie.ID
				}
				summary.CreatedMovies++
			} else {
				return lookupErr
			}
		}
		stage = "save"
		saveResult, err := a.Store.SaveContentBundleWithResult(ctx, &parsed.Post, parsed.Resources)
		if err != nil {
			return err
		}
		stage = "thread"
		summary.Posts++
		if saveResult.PostCreated {
			summary.NewPosts++
		} else {
			summary.UpdatedPosts++
		}
		summary.Resources += len(parsed.Resources)
		summary.NewResources += saveResult.ResourcesCreated
		summary.ExistingResources += saveResult.ResourcesExisting
		if isFailedThreadPost(parsed) {
			summary.FailedPosts++
		}
		if movie != nil {
			ingestedMovieIDs = append(ingestedMovieIDs, movie.ID)
		}
		for resourceIndex := range parsed.Resources {
			if id := strings.TrimSpace(parsed.Resources[resourceIndex].ID); id != "" {
				ingestedResourceIDs = append(ingestedResourceIDs, id)
			}
		}
		if movie != nil && !seenMovies[movie.ID] {
			if refreshed, refreshErr := a.Store.MovieByID(ctx, movie.ID); refreshErr == nil {
				movie = refreshed
			}
			seenMovies[movie.ID] = true
			outcome.Movies = append(outcome.Movies, *movie)
			summary.MatchedMovies++
		}
		if movie != nil {
			for resourceIndex := range parsed.Resources {
				candidate := match.ScoreCandidate(*movie, parsed.Resources[resourceIndex], match.DefaultScoreOptions())
				if candidate.Score == 0 && candidate.Reason == "no_match" {
					continue
				}
				if candidate.Status == domain.MatchAutomatic {
					summary.AutomaticMatch++
				}
			}
		}
		committed++
		if progress != nil {
			percent := 80
			if committed > 0 {
				percent = 80 + min(15, committed/5)
			}
			progress(percent, fmt.Sprintf("已保存帖子 %d（新增 %d 资源 / 已有 %d 资源）",
				summary.Posts, summary.NewResources, summary.ExistingResources))
		}
		return nil
	}
	_, syncErr := client.SyncPagesStream(ctx, pages.StartPage, pages.EndPage, emit)
	summary.Stage = stage
	// Only committed posts reach subscriptions, and a later failure must not
	// strand already-saved data without its event-driven follow-up.
	if len(ingestedMovieIDs) > 0 || len(ingestedResourceIDs) > 0 {
		// The task context is often already canceled or timed out here; keep the
		// follow-up running, but bound it so it cannot hold pool locks forever.
		hookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		if err := a.OnResourcesIngested(hookCtx, ingestedMovieIDs, ingestedResourceIDs); err != nil {
			a.Logger.Warn("subscription ingestion hook failed after sehuatang sync",
				"error", proxy.RedactText(err.Error()))
		}
		cancel()
	}
	if syncErr != nil {
		// The task manager's failure branch discards the result, so the redacted
		// error itself must carry the stage and the work already committed.
		return outcome, fmt.Errorf("sehuatang sync failed at %s after %d posts and %d resources: %s",
			stage, summary.Posts, summary.Resources, proxy.RedactText(syncErr.Error()))
	}
	// A placeholder commits a row with no resources. If every committed post is
	// such a placeholder the run extracted nothing and must not look like a
	// clean success. A run that genuinely parsed posts but found no importable
	// links is a legitimate empty result and stays successful.
	if summary.Resources == 0 && summary.Posts > 0 && summary.FailedPosts == summary.Posts {
		return outcome, fmt.Errorf(
			"sehuatang sync failed at %s after %d posts and 0 resources: no resource was extracted (all threads were unavailable or denied)",
			stage, summary.Posts)
	}
	summary.Stage = "completed"
	return outcome, nil
}

// isFailedThreadPost reports whether a committed post stands in for a thread
// that could not be fetched. It is still persisted so a rerun can update it.
func isFailedThreadPost(parsed sehuatang.ParsedPost) bool {
	for _, warning := range parsed.ParseWarnings {
		switch warning {
		case "thread_unavailable", "thread_permission_denied":
			return true
		}
	}
	return false
}

func collectionKeywordsMatch(post domain.ContentPost, options collectionPlanOptions) bool {
	text := strings.ToLower(post.Title + "\n" + post.BodyText)
	include := normalizeKeywords(options.IncludeKeywords)
	if len(include) > 0 {
		matched := false
		for _, keyword := range include {
			if strings.Contains(text, keyword) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	for _, keyword := range normalizeKeywords(options.ExcludeKeywords) {
		if strings.Contains(text, keyword) {
			return false
		}
	}
	return true
}

func normalizeKeywords(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func (a *App) QBittorrentService() (*qbittorrent.Service, error) {
	settings := a.Integrations.Settings()
	if strings.TrimSpace(settings.QBittorrentURL) == "" ||
		strings.TrimSpace(settings.QBittorrentUser) == "" ||
		strings.TrimSpace(settings.QBittorrentPass) == "" {
		return nil, errors.New("qBittorrent URL and credentials are not configured")
	}
	return qbittorrent.NewService(qbittorrent.Config{
		BaseURL:  settings.QBittorrentURL,
		Username: settings.QBittorrentUser,
		Password: settings.QBittorrentPass,
		SaveRoot: settings.QBittorrentSaveDir,
		Timeout:  a.Config.Delivery["qbittorrent"].Timeout.Duration(),
		Registry: a.ProxyManager.Registry(),
		Store:    a.Store,
	})
}

func (a *App) CD2Service(ctx context.Context) (*cd2.Service, error) {
	settings := a.Integrations.Settings()
	if strings.TrimSpace(settings.CD2URL) == "" {
		return nil, errors.New("CloudDrive2 endpoint is not configured")
	}
	return cd2.NewService(ctx, cd2.Config{
		Endpoint: settings.CD2URL,
		AuthMode: integrations.ResolveCD2AuthMode(settings),
		Token:    settings.CD2Token,
		Username: settings.CD2Username,
		Password: settings.CD2Password,
		SaveRoot: settings.CD2SaveDir,
		Timeout:  a.Config.Delivery[cd2.TargetID].Timeout.Duration(),
		Store:    a.Store,
	})
}

func (a *App) SyncAVFan(ctx context.Context, kind string, page int) (*domain.Ranking, error) {
	settings := a.Integrations.Settings()
	ranking, err := avfan.New(a.Fetcher, settings.AVFanBaseURL).WithCookie(settings.AVFanCookie).Ranking(ctx, kind, page)
	if err != nil {
		return nil, err
	}
	if err := a.Store.SaveRanking(ctx, ranking); err != nil {
		return nil, err
	}
	return ranking, nil
}

type RankingSyncSummary struct {
	Kind       string   `json:"kind"`
	Page       int      `json:"page"`
	Entries    int      `json:"entries"`
	Enriched   int      `json:"enriched"`
	Warnings   []string `json:"warnings,omitempty"`
	CapturedAt string   `json:"captured_at"`
}

func (a *App) SyncAVFanDetailed(ctx context.Context, kind string, page int, enrich bool, progress func(int, string)) (*RankingSyncSummary, error) {
	return a.SyncAVFanPage(ctx, kind, page, time.Time{}, enrich, progress)
}

// SyncAVFanPage stores one ranking page. A non-zero batch timestamp is shared by
// every page of the same sync run so the pages can be read back together.
func (a *App) SyncAVFanPage(ctx context.Context, kind string, page int, batchAt time.Time, enrich bool, progress func(int, string)) (*RankingSyncSummary, error) {
	settings := a.Integrations.Settings()
	client := avfan.New(a.Fetcher, settings.AVFanBaseURL).WithCookie(settings.AVFanCookie)
	ranking, err := client.Ranking(ctx, kind, page)
	if err != nil {
		return nil, err
	}
	if !batchAt.IsZero() {
		ranking.CapturedAt = batchAt
	}
	summary := &RankingSyncSummary{
		Kind: ranking.Kind, Page: ranking.Page, Entries: len(ranking.Entries),
		CapturedAt: ranking.CapturedAt.Format(time.RFC3339),
	}
	if enrich {
		for index := range ranking.Entries {
			entry := &ranking.Entries[index]
			if entry.Movie.ExternalID == "" {
				continue
			}
			if progress != nil {
				progress((index*90)/max(1, len(ranking.Entries)), fmt.Sprintf("正在补全榜单详情 %d/%d：%s", index+1, len(ranking.Entries), entry.Movie.NormalizedCode))
			}
			detail, detailErr := client.Detail(ctx, entry.Movie.ExternalID)
			if detailErr != nil {
				summary.Warnings = append(summary.Warnings, fmt.Sprintf("%s: %s", entry.Movie.ExternalID, proxy.RedactText(detailErr.Error())))
				if isAVFanChallenge(detailErr) {
					break
				}
				continue
			}
			mergeMovie(&entry.Movie, detail)
			summary.Enriched++
		}
	}
	if progress != nil {
		progress(95, "正在保存榜单")
	}
	if err := a.Store.SaveRanking(ctx, ranking); err != nil {
		return nil, err
	}
	return summary, nil
}

func (a *App) SearchAVFan(ctx context.Context, query string, enrich bool, limit int, progress func(int, string)) ([]domain.Movie, []string, error) {
	settings := a.Integrations.Settings()
	client := avfan.New(a.Fetcher, settings.AVFanBaseURL).WithCookie(settings.AVFanCookie)
	movies, err := client.Search(ctx, query)
	if err != nil {
		return nil, nil, err
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	if len(movies) > limit {
		movies = movies[:limit]
	}
	var warnings []string
	for index := range movies {
		if enrich && movies[index].ExternalID != "" {
			if progress != nil {
				progress((index*90)/max(1, len(movies)), fmt.Sprintf("正在加载详情 %d/%d", index+1, len(movies)))
			}
			detail, detailErr := client.Detail(ctx, movies[index].ExternalID)
			if detailErr != nil {
				warnings = append(warnings, proxy.RedactText(detailErr.Error()))
				if isAVFanChallenge(detailErr) {
					break
				}
			} else {
				mergeMovie(&movies[index], detail)
			}
		}
		if err := a.Store.UpsertMovie(ctx, &movies[index]); err != nil {
			return nil, warnings, err
		}
		if movies[index].ExternalID != "" {
			_ = a.Store.UpsertExternalRef(ctx, "avfan", "movie", movies[index].ExternalID, movies[index].URL, movies[index].ID)
		}
	}
	return movies, warnings, nil
}

func (a *App) LoginAVFan(ctx context.Context, cookie string) (integrations.View, error) {
	cookie = avfan.NormalizeCookie(cookie)
	if cookie == "" {
		return integrations.View{}, errors.New("AVFan session cookie is required")
	}
	if !avfan.HasRememberToken(cookie) {
		return integrations.View{}, ErrAVFanCookieIncomplete
	}
	settings := a.Integrations.Settings()
	client := avfan.New(a.Fetcher, settings.AVFanBaseURL).WithCookie(cookie)
	valid, err := client.CheckSession(ctx)
	if err != nil {
		return integrations.View{}, err
	}
	if !valid {
		return integrations.View{}, ErrAVFanSessionInvalid
	}
	return a.Integrations.SetAVFanCookie(ctx, cookie)
}

func (a *App) SearchMovies(ctx context.Context, query string, limit int) ([]domain.Movie, error) {
	return a.Store.SearchMovies(ctx, query, limit)
}

// StartMomoImport runs a CSV import as a background task. The CSV is opened
// twice (analyze then apply), so callers must provide a stable local path.
func (a *App) StartMomoImport(path string, dryRun bool, batchSize int) (*tasks.Operation, error) {
	return a.StartMomoImportWithCleanup(path, dryRun, batchSize, nil)
}

// StartMomoImportWithCleanup is StartMomoImport for a temporary file that the
// task owns. cleanup runs exactly once when the task reaches a terminal state
// (success, failure, or cancellation). Callers must never pass the path of a
// file that was not created for this upload.
func (a *App) StartMomoImportWithCleanup(path string, dryRun bool, batchSize int, cleanup func(string)) (*tasks.Operation, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("resource CSV path is required")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read resource CSV: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("resource CSV path must be a regular file")
	}
	if dryRun {
		batchSize = 0
	}
	options := tasks.StartOptions{}
	if cleanup != nil {
		options.Done = func() { cleanup(path) }
	}
	return a.Tasks.StartWithOptions("momo:import", "momo_import", "导入资源 CSV", 6*time.Hour,
		func(ctx context.Context, progress func(int, string)) (any, error) {
			if !a.poolWrites.TryRLock() {
				return nil, ErrPoolCleanupBusy
			}
			defer a.poolWrites.RUnlock()
			progress(1, "正在分析 CSV，统计行数、重复链接与异常记录")
			autoPushed := 0
			autoFailed := 0
			seenMovies := map[string]bool{}
			ingestedMovieIDs := []string{}
			ingestedSeen := map[string]bool{}
			result, err := momo.Import(ctx, a.Store, func() (io.ReadCloser, error) {
				return os.Open(path)
			}, momo.Options{
				FileName: path, DryRun: dryRun, BatchSize: batchSize, Logger: a.Logger,
				SourceInfo: func(id string) (string, string) {
					return ImportSourceInfo(a.Config, id)
				},
				AnalysisProgress: func(rows int) {
					progress(1, fmt.Sprintf("正在分析 CSV，已读取 %d 行", rows))
				},
				OnBatch: func(_ []domain.ImportRow, results []domain.ImportRowResult) {
					for _, rowResult := range results {
						if rowResult.ResourcesCreated == 0 || rowResult.MovieID == "" ||
							ingestedSeen[rowResult.MovieID] {
							continue
						}
						ingestedSeen[rowResult.MovieID] = true
						ingestedMovieIDs = append(ingestedMovieIDs, rowResult.MovieID)
					}
					if !a.Config.Automation.PushAutoOnImport || ctx.Err() != nil {
						return
					}
					for _, rowResult := range results {
						if rowResult.ResourcesCreated == 0 || rowResult.MovieID == "" ||
							seenMovies[rowResult.MovieID] {
							continue
						}
						if a.Config.Automation.PushAutoImportLimit > 0 &&
							autoPushed+autoFailed >= a.Config.Automation.PushAutoImportLimit {
							return
						}
						seenMovies[rowResult.MovieID] = true
						plan, pushErr := a.ApplyAutoPush(ctx, rowResult.MovieID)
						if pushErr != nil {
							autoFailed++
							continue
						}
						autoPushed += plan.Applied
					}
				},
				Progress: func(stats domain.ImportStats) {
					pct := 5
					if stats.RowsAnalyzed > 0 {
						pct = 5 + (stats.RowsTotal*90)/stats.RowsAnalyzed
					}
					if pct > 95 {
						pct = 95
					}
					progress(pct, fmt.Sprintf("已导入 %d/%d 行，新增 %d 个资源，跳过 %d 个资源",
						stats.RowsTotal, stats.RowsAnalyzed, stats.ResourcesCreated, stats.ResourcesSkipped))
				},
			})
			if err != nil {
				return nil, err
			}
			if result != nil {
				if dryRun {
					notice := fmt.Sprintf("预检完成：共 %d 行，可导入 %d 行%s，没有写入数据",
						result.Stats.RowsAnalyzed, result.Stats.ImportableRows,
						formatImportAnomalies(result.Stats))
					if result.Notice != "" {
						notice += "。" + result.Notice
					}
					progress(98, notice)
				} else {
					progress(98, fmt.Sprintf("导入完成：处理 %d 行，新增 %d 个资源，跳过 %d 个资源%s",
						result.Stats.RowsTotal, result.Stats.ResourcesCreated,
						result.Stats.ResourcesSkipped, formatImportAnomalies(result.Stats)))
				}
				message := formatImportNotification(&result.Stats)
				if a.Config.Automation.PushAutoOnImport {
					message += fmt.Sprintf("\n自动推送成功 %d，失败 %d。", autoPushed, autoFailed)
					a.Logger.Info("post-import automatic push completed",
						"applied", autoPushed, "failed", autoFailed)
				}
				a.Notify(ctx, message)
			}
			if !dryRun && len(ingestedMovieIDs) > 0 {
				if ingestErr := a.OnResourcesIngested(ctx, ingestedMovieIDs, nil); ingestErr != nil {
					a.Logger.Warn("subscription ingestion hook failed after resource CSV import",
						"error", proxy.RedactText(ingestErr.Error()))
				}
			}
			return result, nil
		}, options)
}

// RunTaskSerialized runs fn behind the task manager's per-key mutex so a
// scheduled job cannot overlap the same manual API action. It returns
// tasks.ErrAlreadyRunning instead of queueing, matching the API's 409.
func (a *App) RunTaskSerialized(ctx context.Context, key, kind, label string, timeout time.Duration, fn func(context.Context) (any, error)) (any, error) {
	done := make(chan struct{})
	operation, err := a.Tasks.StartWithOptions(key, kind, label, timeout,
		func(ctx context.Context, _ func(int, string)) (any, error) {
			return fn(ctx)
		}, tasks.StartOptions{Done: func() { close(done) }, QuietUntilProgress: true})
	if err != nil {
		return nil, err
	}
	cancelWatcher := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			a.Tasks.Cancel(operation.ID)
		case <-cancelWatcher:
		}
	}()
	defer close(cancelWatcher)
	select {
	case <-done:
	case <-ctx.Done():
		a.Tasks.Cancel(operation.ID)
		<-done
	}
	result, ok := a.Tasks.Get(operation.ID)
	if !ok || result == nil {
		return nil, errors.New("scheduled task result is unavailable")
	}
	if result.State == tasks.StateSucceeded {
		return result.Result, nil
	}
	if result.Error != "" {
		return nil, errors.New(result.Error)
	}
	if result.State == tasks.StateCanceled {
		return nil, context.Canceled
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, errors.New("scheduled task did not complete")
}

func (a *App) StartAVFanSync(kind string, pages int, enrich bool) (*tasks.Operation, error) {
	if strings.EqualFold(strings.TrimSpace(kind), "all") {
		return a.StartAVFanAutoSync()
	}
	if !avfan.SupportedKind(kind) {
		return nil, errors.New("unsupported AVFan ranking kind")
	}
	if pages <= 0 {
		pages = 1
	}
	if pages > 10 {
		pages = 10
	}
	canonical := avfan.CanonicalKind(kind)
	return a.Tasks.Start("avfan:"+canonical, "avfan_ranking", "同步 AVFan "+avfanRankingLabel(canonical), 30*time.Minute,
		func(ctx context.Context, progress func(int, string)) (any, error) {
			summaries := make([]RankingSyncSummary, 0, pages)
			batchAt := time.Now().UTC()
			entries := 0
			for page := 1; page <= pages; page++ {
				progress(((page-1)*95)/pages, fmt.Sprintf("正在读取 %s第 %d/%d 页", avfanRankingLabel(canonical), page, pages))
				summary, err := a.SyncAVFanPage(ctx, canonical, page, batchAt, enrich, func(percent int, message string) {
					progress(((page-1)*95+20+percent*75/100)/pages, message)
				})
				if err != nil {
					return summaries, err
				}
				summaries = append(summaries, *summary)
				entries += summary.Entries
			}
			progress(98, fmt.Sprintf("已保存 %d 页榜单，共 %d 条", len(summaries), entries))
			return map[string]any{"rankings": summaries}, nil
		})
}

func (a *App) StartAVFanSearch(query string, enrich bool, limit int) (*tasks.Operation, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("search query is required")
	}
	maxLimit := 30
	if enrich {
		maxLimit = 12
	}
	if limit <= 0 || limit > maxLimit {
		limit = maxLimit
	}
	return a.Tasks.Start("avfan:search", "avfan_search", "搜索 AVFan："+query, 15*time.Minute,
		func(ctx context.Context, progress func(int, string)) (any, error) {
			progress(5, "正在搜索 AVFan")
			movies, warnings, err := a.SearchAVFan(ctx, query, enrich, limit, func(percent int, message string) {
				progress(10+percent*85/100, message)
			})
			if err != nil {
				return nil, err
			}
			progress(98, fmt.Sprintf("找到 %d 个结果，%d 条详情未补全", len(movies), len(warnings)))
			return map[string]any{
				"query": query, "movies": movies, "warnings": warnings, "enriched": enrich,
			}, nil
		})
}

func (a *App) StartSehuatangSync(options SehuatangSyncOptions) (*tasks.Operation, error) {
	settings := a.Integrations.Settings()
	if strings.TrimSpace(settings.SehuatangBaseURL) == "" || strings.TrimSpace(settings.SehuatangCookie) == "" {
		return nil, errors.New("SeHuaTang base URL and cookie must be configured first")
	}
	forumID := strings.TrimSpace(options.ForumID)
	if forumID == "" {
		forumID = strings.TrimSpace(settings.SehuatangForumID)
	}
	if forumID == "" {
		forumID = sehuatang.DefaultForumID
	}
	if _, err := sehuatang.ForumListURL(forumID); err != nil {
		return nil, err
	}
	if !sehuatang.IsCollectionForum(forumID) {
		return nil, errors.New("该论坛分区不在采集范围内")
	}
	typeID := strings.TrimSpace(options.TypeID)
	if !strings.EqualFold(typeID, "all") && typeID == "" {
		if forum, ok := sehuatang.ForumByID(forumID); ok {
			typeID = forum.DefaultThreadTypeID
		}
	}
	if typeID != "" && !strings.EqualFold(typeID, "all") {
		if _, ok := sehuatang.ForumThreadType(forumID, typeID); !ok {
			return nil, errors.New("sehuatang thread type is not available for this forum")
		}
	}
	maxPages := options.MaxPages
	if maxPages <= 0 {
		maxPages = 1
	}
	if maxPages > 20 {
		maxPages = 20
	}
	forumName := sehuatang.ForumName(forumID)
	threadTypeName := ""
	if typeID != "" && !strings.EqualFold(typeID, "all") {
		if threadType, ok := sehuatang.ForumThreadType(forumID, typeID); ok {
			threadTypeName = threadType.Name
		}
	}
	return a.Tasks.Start("sehuatang", "sehuatang_sync", "SeHuaTang · "+forumName+threadTypeLabel(threadTypeName), 30*time.Minute,
		func(ctx context.Context, progress func(int, string)) (any, error) {
			progress(5, fmt.Sprintf("准备采集%s%s，最多 %d 页", forumName, threadTypeLabel(threadTypeName), maxPages))
			outcome, err := a.syncSehuatangPages(ctx, "", maxPages, forumID, typeID, progress)
			if outcome == nil {
				return nil, err
			}
			if err != nil {
				// Return the partial summary too; even though the manager's
				// failure branch keeps only the error, an API/CLI caller can
				// still report committed progress.
				return outcome.Summary, err
			}
			progress(97, fmt.Sprintf("已保存 %d 个帖子、%d 个资源", outcome.Summary.Posts, outcome.Summary.Resources))
			return outcome.Summary, nil
		})
}

func (a *App) StartAVFanAutoSync() (*tasks.Operation, error) {
	return a.Tasks.Start("avfan:auto", "avfan_auto_sync", "自动更新 AVFan 榜单", 45*time.Minute,
		func(ctx context.Context, progress func(int, string)) (any, error) {
			summaries := make([]RankingSyncSummary, 0, len(avfanRankingKinds))
			failures := []string{}
			rankings := make([]*domain.Ranking, 0, len(avfanRankingKinds))
			settings := a.Integrations.Settings()
			client := avfan.New(a.Fetcher, settings.AVFanBaseURL).WithCookie(settings.AVFanCookie)
			for index, kind := range avfanRankingKinds {
				if err := ctx.Err(); err != nil {
					return summaries, err
				}
				progress((index*45)/len(avfanRankingKinds), "正在获取 "+avfanRankingLabel(kind))
				ranking, err := client.Ranking(ctx, kind, 1)
				if err != nil {
					a.Logger.Warn("automatic AVFan ranking update failed", "kind", kind, "error", proxy.RedactText(err.Error()))
					failures = append(failures, kind+": "+proxy.RedactText(err.Error()))
					if isAVFanChallenge(err) {
						break
					}
					continue
				}
				if err := a.Store.SaveRanking(ctx, ranking); err != nil {
					return summaries, err
				}
				rankings = append(rankings, ranking)
				summaries = append(summaries, RankingSyncSummary{
					Kind: ranking.Kind, Page: ranking.Page, Entries: len(ranking.Entries),
					CapturedAt: ranking.CapturedAt.Format(time.RFC3339),
				})
			}
			if len(summaries) == 0 && len(failures) > 0 {
				return summaries, errors.New("all AVFan ranking updates failed: " + strings.Join(failures, "; "))
			}
			enriched := map[string]int{}
			warnings := []string{}
			detailChallenge := false
			for index, ranking := range rankings {
				if detailChallenge || ctx.Err() != nil {
					break
				}
				progress(45+(index*50)/len(rankings), "正在补全 "+avfanRankingLabel(ranking.Kind)+"详情")
				for entryIndex := range ranking.Entries {
					entry := &ranking.Entries[entryIndex]
					if entry.Movie.ExternalID == "" {
						continue
					}
					detail, detailErr := client.Detail(ctx, entry.Movie.ExternalID)
					if detailErr != nil {
						warnings = append(warnings, fmt.Sprintf("%s: %s", entry.Movie.ExternalID, proxy.RedactText(detailErr.Error())))
						if isAVFanChallenge(detailErr) {
							detailChallenge = true
							break
						}
						continue
					}
					mergeMovie(&entry.Movie, detail)
					if err := a.Store.UpsertMovie(ctx, &entry.Movie); err != nil {
						return summaries, err
					}
					enriched[ranking.Kind]++
				}
			}
			progress(98, fmt.Sprintf("已更新 %d 个榜单，%d 个榜单失败，%d 条详情未补全", len(summaries), len(failures), len(warnings)))
			return map[string]any{
				"rankings": summaries, "enriched": enriched, "warnings": warnings,
			}, nil
		})
}

func isAVFanChallenge(err error) bool {
	var fetchErr *fetch.Error
	return errors.As(err, &fetchErr) && fetchErr.Kind == fetch.Challenge
}

func (a *App) StartAVFanUpdater(ctx context.Context) {
	go func() {
		next := a.initialAVFanSyncAt(time.Now())
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				settings := a.Integrations.Settings()
				if !settings.AutoSync || now.Before(next) {
					continue
				}
				if _, err := a.StartAVFanAutoSync(); err != nil && !errors.Is(err, tasks.ErrAlreadyRunning) {
					a.Logger.Warn("start automatic AVFan sync", "error", proxy.RedactText(err.Error()))
				}
				next = now.Add(a.Integrations.Interval())
			}
		}
	}()
}

func (a *App) initialAVFanSyncAt(now time.Time) time.Time {
	earliest := now.Add(15 * time.Second)
	var latest time.Time
	for _, kind := range avfanRankingKinds {
		ranking, err := a.Store.LatestRanking(context.Background(), "avfan", kind)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				a.Logger.Warn("read latest AVFan ranking", "kind", kind, "error", proxy.RedactText(err.Error()))
			}
			return earliest
		}
		if ranking.CapturedAt.After(latest) {
			latest = ranking.CapturedAt
		}
	}
	due := latest.Add(a.Integrations.Interval())
	if due.Before(earliest) {
		return earliest
	}
	return due
}

func mergeMovie(destination *domain.Movie, source *domain.Movie) {
	if source == nil {
		return
	}
	if source.Title != "" {
		destination.Title = source.Title
	}
	if source.Description != "" {
		destination.Description = source.Description
	}
	if source.ReleaseDate != "" {
		destination.ReleaseDate = source.ReleaseDate
	}
	if source.DurationMinutes > 0 {
		destination.DurationMinutes = source.DurationMinutes
	}
	if source.Rating > 0 {
		destination.Rating = source.Rating
	}
	if source.RatingCount > 0 {
		destination.RatingCount = source.RatingCount
	}
	if source.CoverURL != "" {
		destination.CoverURL = source.CoverURL
	}
	if source.Maker != "" {
		destination.Maker = source.Maker
	}
	if source.Publisher != "" {
		destination.Publisher = source.Publisher
	}
	if source.Series != "" {
		destination.Series = source.Series
	}
	if len(source.Directors) > 0 {
		destination.Directors = source.Directors
	}
	if len(source.Performers) > 0 {
		destination.Performers = source.Performers
	}
	if len(source.Tags) > 0 {
		destination.Tags = source.Tags
	}
	if len(source.ParseWarnings) > 0 {
		destination.ParseWarnings = source.ParseWarnings
	}
	mergeMovieMetadata(destination, source.Metadata)
}

func mergeMovieMetadata(destination *domain.Movie, source map[string]any) {
	if len(source) == 0 {
		return
	}
	if destination.Metadata == nil {
		destination.Metadata = map[string]any{}
	}
	for key, value := range source {
		if key == "field_authorship" {
			continue
		}
		if !hasMetadataValue(destination.Metadata[key]) {
			destination.Metadata[key] = value
		}
	}
}

func hasMetadataValue(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(typed) != ""
	case []string:
		return len(typed) > 0
	case []any:
		return len(typed) > 0
	default:
		return true
	}
}

// ProbeSettings tests a candidate proxy snapshot against a fixed, non-secret
// target. The target cannot be provided by an API caller.
func (a *App) ProbeSettings(ctx context.Context, settings proxy.Settings) error {
	snapshot, err := a.ProxyManager.Registry().Build(settings, "probe")
	if err != nil {
		return err
	}
	transport, _, err := snapshot.TransportFor("avfan")
	if err != nil {
		return err
	}
	defer transport.CloseIdleConnections()
	timeout := settings.RequestTimeout
	if timeout <= 0 || timeout > 10*time.Second {
		timeout = 10 * time.Second
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, ProbeURL, nil)
	if err != nil {
		return errors.New("proxy probe request failed")
	}
	req.Header.Set("User-Agent", "mgbd/0.1 proxy-probe")
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many probe redirects")
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return &fetch.Error{Kind: fetch.NetworkError, Message: "proxy probe failed: network_error"}
	}
	defer resp.Body.Close()
	return nil
}

func (a *App) CheckKeyPermissions() error {
	path := filepath.Join(a.Config.App.DataDir, "master.key")
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("master.key permissions are %04o; expected 0600", info.Mode().Perm())
	}
	return nil
}
