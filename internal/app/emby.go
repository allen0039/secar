package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"mgb-light/internal/domain"
	"mgb-light/internal/emby"
	"mgb-light/internal/proxy"
	"mgb-light/internal/store"
	"mgb-light/internal/tasks"
)

func (a *App) EmbyClient() (*emby.Client, error) {
	if !a.Config.Emby.Enabled {
		return nil, errors.New("Emby integration is disabled")
	}
	client := emby.New(a.Fetcher, a.Config.Emby.BaseURL, a.Config.Emby.APIKey, a.Config.Emby.UserID)
	if !client.Configured() {
		return nil, errors.New("Emby URL and API key are not configured")
	}
	return client, nil
}

// EmbyConfigured reports whether Emby sync can run: the optional integration is
// enabled and both the base URL and API key are present. The console uses this
// to keep Emby controls separate from, and hidden unless ready, the local
// SECAR resource-library statistics, which never depend on Emby.
func (a *App) EmbyConfigured() bool {
	if a == nil || !a.Config.Emby.Enabled {
		return false
	}
	return strings.TrimSpace(a.Config.Emby.BaseURL) != "" && strings.TrimSpace(a.Config.Emby.APIKey) != ""
}

type EmbySyncResult struct {
	Run            store.EmbySyncRun `json:"run"`
	Stats          domain.EmbyStats  `json:"stats"`
	AutoPushed     int               `json:"auto_pushed"`
	AutoPushFailed int               `json:"auto_push_failed"`
}

func (a *App) StartEmbySync() (*tasks.Operation, error) {
	return a.Tasks.Start("emby:sync", "emby_sync", "同步 Emby 媒体库", 30*time.Minute,
		func(ctx context.Context, _ func(int, string)) (any, error) {
			return a.SyncEmby(ctx)
		})
}

func (a *App) SyncEmby(ctx context.Context) (*EmbySyncResult, error) {
	client, err := a.EmbyClient()
	if err != nil {
		return nil, err
	}
	run := &store.EmbySyncRun{Status: "running", StartedAt: time.Now().UTC()}
	if err := a.Store.CreateEmbySyncRun(ctx, run); err != nil {
		return nil, err
	}
	finish := func(cause error) (*EmbySyncResult, error) {
		finished := time.Now().UTC()
		run.FinishedAt = &finished
		if cause != nil {
			run.Status = "failed"
			run.Error = proxy.RedactText(cause.Error())
		} else {
			run.Status = "completed"
		}
		_ = a.Store.FinishEmbySyncRun(context.WithoutCancel(ctx), run)
		stats, _ := a.Store.EmbyStats(context.WithoutCancel(ctx))
		return &EmbySyncResult{Run: *run, Stats: stats}, cause
	}
	tasks.Report(ctx, 5, "正在读取 Emby 媒体库")
	items, err := client.ScanWithProgress(ctx, 0, func(read, total int) {
		tasks.Report(ctx, 5+min(35, read*35/max(1, total)), fmt.Sprintf("已读取 Emby 条目 %d/%d", read, total))
	})
	if err != nil {
		return finish(err)
	}
	autoPushed := 0
	autoPushFailed := 0
	for _, item := range items {
		linked, err := a.linkEmbyItem(ctx, item)
		if err != nil {
			return finish(err)
		}
		run.Scanned++
		if linked.Created {
			run.CreatedMovies++
		}
		if item.Code != "" {
			run.Matched++
		}
		if linked.Linked {
			pushed, failed := a.autoPushEmbyMovie(ctx, linked.MovieID)
			autoPushed += pushed
			autoPushFailed += failed
		}
		if run.Scanned%10 == 0 || run.Scanned == len(items) {
			tasks.Report(ctx, 40+run.Scanned*55/max(1, len(items)), fmt.Sprintf("已同步 %d/%d 项，匹配 %d 项",
				run.Scanned, len(items), run.Matched))
		}
	}
	tasks.Report(ctx, 98, fmt.Sprintf("Emby 同步完成：处理 %d 项，新增 %d 部影片，自动推送失败 %d 项",
		run.Scanned, run.CreatedMovies, autoPushFailed))
	result, finishErr := finish(nil)
	if result != nil {
		result.AutoPushed = autoPushed
		result.AutoPushFailed = autoPushFailed
	}
	return result, finishErr
}

// ErrEmbyWebhookIgnored marks events the webhook intentionally skips (test
// events and non-movie items). The HTTP layer maps it to 200 + ignored rather
// than a 500, because a test event from the Emby UI is not a server failure.
var ErrEmbyWebhookIgnored = errors.New("Emby webhook event ignored")

func (a *App) IngestEmbyWebhook(ctx context.Context, event *emby.WebhookEvent) (*domain.EmbyItem, error) {
	if event == nil {
		return nil, errors.New("Emby webhook event is required")
	}
	item := event.Item
	if strings.TrimSpace(item.ID) == "" {
		return nil, fmt.Errorf("%w: item has no id (test event)", ErrEmbyWebhookIgnored)
	}
	if !embyWebhookItemSupported(item) {
		return nil, fmt.Errorf("%w: item type is not a movie", ErrEmbyWebhookIgnored)
	}
	linked, err := a.linkEmbyItem(ctx, item)
	if err != nil {
		return nil, err
	}
	if linked.Linked {
		a.autoPushEmbyMovie(ctx, linked.MovieID)
	}
	return a.Store.EmbyItemByEmbyID(ctx, item.ID)
}

// embyWebhookItemSupported filters out series/episode/box sets, which carry no
// single movie code and would otherwise create junk catalog rows.
func embyWebhookItemSupported(item emby.Item) bool {
	kind := strings.ToLower(strings.TrimSpace(item.Type))
	switch kind {
	case "", "movie":
		return true
	default:
		return false
	}
}

type embyLinkResult struct {
	MovieID string
	Created bool
	Linked  bool
}

func (a *App) linkEmbyItem(ctx context.Context, item emby.Item) (embyLinkResult, error) {
	result := embyLinkResult{}
	previous, previousErr := a.Store.EmbyItemByEmbyID(ctx, item.ID)
	if previousErr != nil && !errors.Is(previousErr, store.ErrNotFound) {
		return result, previousErr
	}
	code := strings.TrimSpace(item.Code)
	var movie *domain.Movie
	createdMovie := false
	var err error
	if code != "" {
		movie, err = a.Store.MovieByCode(ctx, code)
		if errors.Is(err, store.ErrNotFound) {
			movie = &domain.Movie{
				NormalizedCode: code,
				Title:          fallbackTitle(item.Name, code),
				SourceID:       emby.SourceID,
				ExternalID:     item.ID,
				Metadata: map[string]any{
					"import": map[string]any{"source": "emby", "path": item.Path},
					"field_authorship": map[string]string{
						"title": "emby",
					},
				},
			}
			if err := a.Store.UpsertMovie(ctx, movie); err != nil {
				return result, err
			}
			createdMovie = true
			err = nil
		}
		if err != nil {
			return result, err
		}
	}
	record := &domain.EmbyItem{
		EmbyID:         item.ID,
		Name:           item.Name,
		Path:           item.Path,
		Code:           code,
		ProviderIDs:    item.ProviderIDs,
		ProductionYear: item.ProductionYear,
		PremiereDate:   item.PremiereDate,
		DateCreated:    item.DateCreated,
	}
	if movie != nil {
		record.MovieID = movie.ID
	}
	if err := a.Store.UpsertEmbyItem(ctx, record); err != nil {
		return result, err
	}
	if movie != nil {
		result.MovieID = movie.ID
		result.Created = createdMovie
		result.Linked = previous == nil || previous.MovieID != movie.ID
	} else if previous != nil {
		result.MovieID = previous.MovieID
	}
	return result, nil
}

func (a *App) autoPushEmbyMovie(ctx context.Context, movieID string) (int, int) {
	if movieID == "" || !a.Config.Automation.PushAutoOnEmby {
		return 0, 0
	}
	plan, err := a.ApplyAutoPush(ctx, movieID)
	if err != nil {
		a.Logger.Warn("automatic Emby push failed", "movie_id", movieID,
			"error", proxy.RedactText(err.Error()))
		return 0, 1
	}
	return plan.Applied, plan.Failed
}

func fallbackTitle(name, code string) string {
	if strings.TrimSpace(name) != "" {
		return name
	}
	if strings.TrimSpace(code) != "" {
		return code
	}
	return "Emby movie"
}
