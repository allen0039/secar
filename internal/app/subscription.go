package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"mgb-light/internal/discovery/avfan"
	"mgb-light/internal/domain"
	"mgb-light/internal/match"
	"mgb-light/internal/metadata"
	"mgb-light/internal/proxy"
	"mgb-light/internal/store"
	"mgb-light/internal/subscription"
	"mgb-light/internal/tasks"
)

func (a *App) RunSubscription(ctx context.Context, id string) (*subscription.Run, error) {
	return a.runSubscription(ctx, id, func(percent int, message string) { tasks.Report(ctx, percent, message) })
}

func (a *App) runSubscription(ctx context.Context, id string, progress func(int, string)) (*subscription.Run, error) {
	item, err := a.Store.SubscriptionByID(ctx, id)
	if err != nil {
		return nil, err
	}
	item.Normalize()
	run := &subscription.Run{
		SubscriptionID: item.ID,
		Status:         "running",
		StartedAt:      time.Now().UTC(),
	}
	if err := a.Store.CreateSubscriptionRun(ctx, run); err != nil {
		return nil, err
	}
	finish := func(cause error) (*subscription.Run, error) {
		finished := time.Now().UTC()
		run.FinishedAt = &finished
		if cause != nil {
			run.Status = "failed"
			run.Error = proxy.RedactText(cause.Error())
		} else {
			run.Status = "completed"
		}
		_ = a.Store.FinishSubscriptionRun(context.WithoutCancel(ctx), run)
		return run, cause
	}

	progress(5, "正在查找订阅候选")
	movies, err := a.subscriptionCandidates(ctx, *item)
	if err != nil {
		return finish(err)
	}
	run.Scanned = len(movies)
	baseline := item.State == subscription.StateNew && subscriptionBaselineApplies(item.Kind)
	// One settings snapshot and its baseline readiness serve the whole batch:
	// every movie's active read and the "confirmed absent" decision must come
	// from the same Emby configuration.
	emby := a.embyEvaluationSnapshot(ctx)
	for index, movie := range movies {
		if err := ctx.Err(); err != nil {
			return finish(err)
		}
		progress(40+index*55/max(1, len(movies)), fmt.Sprintf("正在检查 %d/%d 部影片，已匹配 %d 部",
			index+1, len(movies), run.Matched))
		resources, resourceErr := a.Store.ResourcesForMovie(ctx, movie.ID)
		if resourceErr != nil {
			return finish(resourceErr)
		}
		activeEmby, activeEmbyErr := a.activeEmbyItemsForMovie(ctx, movie.ID, emby.scope)
		evaluation, evalErr := a.evaluateSubscriptionMovie(ctx, *item, movie, resources, activeEmby, activeEmbyErr, emby, baseline, item.Notify)
		if evalErr != nil {
			return finish(evalErr)
		}
		if !evaluation.Matched {
			continue
		}
		run.Matched++
		if evaluation.NewItem {
			run.NewItems++
		}
		if evaluation.Pushed {
			run.Pushed++
		}
	}
	completed := time.Now().UTC()
	item.LastRunAt = &completed
	item.NextRunAt = completed.Add(time.Duration(item.IntervalMinutes) * time.Minute)
	item.State = subscription.StateWatch
	if item.Cursor == nil {
		item.Cursor = map[string]any{}
	}
	item.Cursor["last_scanned"] = run.Scanned
	item.Cursor["last_matched"] = run.Matched
	item.Cursor["last_finished_at"] = completed.Format(time.RFC3339)
	// Persist only scheduler-owned columns: the operator may have edited the
	// form while this run was executing, and this stale snapshot must not
	// overwrite that save.
	if err := a.Store.UpdateSubscriptionSchedule(ctx, item.ID, item.State, item.Cursor,
		completed, item.NextRunAt); err != nil {
		return finish(err)
	}
	progress(98, fmt.Sprintf("匹配 %d 部影片，新增 %d 项，推送 %d 项", run.Matched, run.NewItems, run.Pushed))
	return finish(nil)
}

// subscriptionBaselineApplies applies the first-run baseline to discovery and
// pool subscriptions only. A single-movie or entity subscription the operator
// created explicitly must act immediately instead of swallowing its backlog.
func subscriptionBaselineApplies(kind string) bool {
	switch kind {
	case subscription.KindPoolRule, subscription.KindAVFanRanking, subscription.KindAVFanSearch,
		subscription.KindJavDBSearch, subscription.KindJavDBAPISearch, subscription.KindSeHuaTang:
		return true
	default:
		return false
	}
}

func (a *App) StartSubscriptionRun(id string) (*tasks.Operation, error) {
	item, err := a.Store.SubscriptionByID(context.Background(), id)
	if err != nil {
		return nil, err
	}
	return a.Tasks.Start("subscription:"+id, "subscription_run", "运行订阅："+item.Name,
		30*time.Minute, func(ctx context.Context, progress func(int, string)) (any, error) {
			return a.runSubscription(ctx, id, progress)
		})
}

func (a *App) RunDueSubscriptions(ctx context.Context) ([]subscription.Run, error) {
	// Release cooling-period items first: they are driven by the resource pool
	// rather than the scheduler and must not wait for the next subscription run.
	if err := a.ProcessDueDelayedSubscriptionItems(ctx); err != nil {
		a.Logger.Warn("delayed subscription release failed", "error", proxy.RedactText(err.Error()))
	}
	items, err := a.Store.DueSubscriptions(ctx, time.Now().UTC(), 20)
	if err != nil {
		return nil, err
	}
	out := []subscription.Run{}
	for index, item := range items {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		result, runErr := a.runSubscription(ctx, item.ID, func(percent int, message string) {
			tasks.Report(ctx, (index*100+percent)/len(items), fmt.Sprintf("订阅 %d/%d · %s：%s", index+1, len(items), item.Name, message))
		})
		if result != nil {
			out = append(out, *result)
		}
		if runErr != nil {
			tasks.Report(ctx, ((index+1)*100-1)/len(items), fmt.Sprintf("订阅 %d/%d · %s 执行失败，详情见订阅运行记录",
				index+1, len(items), item.Name))
			a.Logger.Warn("subscription run failed", "subscription_id", item.ID,
				"error", proxy.RedactText(runErr.Error()))
			item.NextRunAt = time.Now().UTC().Add(15 * time.Minute)
			// Only re-arm the schedule. Saving the whole old snapshot here would
			// overwrite a form edit made while the run was in flight.
			_ = a.Store.UpdateSubscriptionNextRun(context.WithoutCancel(ctx), item.ID, item.NextRunAt)
		}
	}
	return out, nil
}

func (a *App) subscriptionCandidates(ctx context.Context, item subscription.Subscription) ([]domain.Movie, error) {
	switch item.Kind {
	case subscription.KindAVFanRanking:
		kind := strings.TrimSpace(item.Query)
		if kind == "" {
			kind = "hot_24h"
		}
		settings := a.Integrations.Settings()
		client := avfan.New(a.Fetcher, settings.AVFanBaseURL).WithCookie(settings.AVFanCookie)
		seen := map[string]bool{}
		out := []domain.Movie{}
		for page := 1; page <= item.MaxPages; page++ {
			ranking, err := client.Ranking(ctx, kind, page)
			if err != nil {
				return nil, err
			}
			if err := a.Store.SaveRanking(ctx, ranking); err != nil {
				return nil, err
			}
			for _, entry := range ranking.Entries {
				if entry.Movie.ID == "" || seen[entry.Movie.ID] {
					continue
				}
				seen[entry.Movie.ID] = true
				out = append(out, entry.Movie)
			}
		}
		return out, nil
	case subscription.KindAVFanSearch:
		movies, _, err := a.SearchAVFan(ctx, item.Query, false, 50, nil)
		return movies, err
	case subscription.KindJavDBSearch:
		return a.SearchJavDB(ctx, item.Query, 50)
	case subscription.KindJavDBAPISearch:
		return a.SearchJavDBAPI(ctx, item.Query, 50)
	case subscription.KindSeHuaTang:
		outcome, err := a.syncSehuatangPages(ctx, "", item.MaxPages, item.Query, "", nil)
		if err != nil {
			return nil, err
		}
		return outcome.Movies, nil
	case subscription.KindMovie:
		return a.movieSubscriptionCandidate(ctx, item)
	case subscription.KindActor, subscription.KindMaker, subscription.KindSeries:
		return a.entitySubscriptionCandidates(ctx, item)
	case subscription.KindPoolRule:
		movies, _, err := a.Store.QueryPoolPreviewCandidates(ctx, item, 100)
		return movies, err
	default:
		return nil, fmt.Errorf("unsupported subscription kind %q", item.Kind)
	}
}

// movieSubscriptionCandidate resolves or creates the anchor movie for a single
// movie subscription, so the subscription keeps waiting for a future pool entry
// even when no resource exists yet.
func (a *App) movieSubscriptionCandidate(ctx context.Context, item subscription.Subscription) ([]domain.Movie, error) {
	code := match.NormalizeCode(item.TargetValue)
	if code == "" && len(item.Conditions.Codes) > 0 {
		code = match.NormalizeCode(item.Conditions.Codes[0])
	}
	if code == "" {
		return nil, errors.New("单部追片订阅缺少番号")
	}
	movie, err := a.Store.MovieByCode(ctx, code)
	if errors.Is(err, store.ErrNotFound) {
		if enriched := a.tryJavDBMovie(ctx, code); enriched != nil {
			if upsertErr := a.Store.UpsertMovie(ctx, enriched); upsertErr != nil {
				return nil, upsertErr
			}
			return []domain.Movie{*enriched}, nil
		}
		placeholder := &domain.Movie{
			NormalizedCode: code,
			Title:          code,
			SourceID:       "subscription",
			Metadata:       map[string]any{"subscription_anchor": true},
		}
		if upsertErr := a.Store.UpsertMovie(ctx, placeholder); upsertErr != nil {
			return nil, upsertErr
		}
		return []domain.Movie{*placeholder}, nil
	}
	if err != nil {
		return nil, err
	}
	resources, resourceErr := a.Store.ResourcesForMovie(ctx, movie.ID)
	if resourceErr == nil && len(resources) == 0 && a.javdbAuxiliaryEnabled() {
		if enriched := a.tryJavDBMovie(ctx, code); enriched != nil {
			primaryProvider := strings.TrimSpace(movie.SourceID)
			if primaryProvider == "" {
				primaryProvider = "avbase"
			}
			merged, _ := metadata.Merge(*movie, primaryProvider, *enriched, "javdb")
			merged.ID = movie.ID
			if upsertErr := a.Store.UpsertMovie(ctx, &merged); upsertErr != nil {
				return nil, upsertErr
			}
			*movie = merged
		}
	}
	return []domain.Movie{*movie}, nil
}

func (a *App) entitySubscriptionCandidates(ctx context.Context, item subscription.Subscription) ([]domain.Movie, error) {
	target := strings.TrimSpace(item.TargetValue)
	if target == "" {
		switch item.Kind {
		case subscription.KindActor:
			if len(item.Conditions.Actors) > 0 {
				target = item.Conditions.Actors[0]
			}
		case subscription.KindMaker:
			if len(item.Conditions.Makers) > 0 {
				target = item.Conditions.Makers[0]
			}
		case subscription.KindSeries:
			if len(item.Conditions.Series) > 0 {
				target = item.Conditions.Series[0]
			}
		}
	}
	if target == "" {
		return nil, nil
	}
	movies, err := a.Store.SearchMoviesByEntity(ctx, item.Kind, target, 100)
	if err != nil {
		return nil, err
	}
	out := []domain.Movie{}
	seen := map[string]bool{}
	appendMovie := func(movie domain.Movie) {
		if movie.ID == "" || seen[movie.ID] {
			return
		}
		seen[movie.ID] = true
		out = append(out, movie)
	}
	for _, movie := range movies {
		appendMovie(movie)
	}
	settings := a.Integrations.Settings()
	if strings.TrimSpace(settings.AVFanCookie) != "" &&
		(item.Kind == subscription.KindActor || item.Kind == subscription.KindMaker) {
		if extra, _, extraErr := a.SearchAVFan(ctx, target, false, 20, nil); extraErr == nil {
			for _, movie := range extra {
				appendMovie(movie)
			}
		}
	}
	return out, nil
}

type QuickSubscribeOptions struct {
	Name             string
	AutoPush         bool
	Notify           bool
	DeliveryTarget   string
	SavePath         string
	IntervalMinutes  int
	SkipEmbyExisting *bool
}

// QuickSubscribe creates a one-click subscription. It is idempotent by kind and
// value: a repeated call returns the existing subscription and created=false.
func (a *App) QuickSubscribe(ctx context.Context, kind, value string, options QuickSubscribeOptions) (*subscription.Subscription, bool, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	switch kind {
	case subscription.KindMovie, subscription.KindActor, subscription.KindMaker, subscription.KindSeries:
	default:
		return nil, false, errors.New("kind must be movie, actor, maker, or series")
	}
	value = strings.TrimSpace(value)
	if kind == subscription.KindMovie {
		value = match.NormalizeCode(value)
	}
	if value == "" {
		return nil, false, errors.New("value is required")
	}
	id := quickSubscriptionKey(kind, value)
	if existing, err := a.Store.SubscriptionByID(ctx, id); err == nil && existing != nil {
		return existing, false, nil
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, false, err
	}
	name := strings.TrimSpace(options.Name)
	if name == "" {
		name = value
	}
	interval := options.IntervalMinutes
	if interval < 5 {
		interval = 60
	}
	skipEmby := true
	if options.SkipEmbyExisting != nil {
		skipEmby = *options.SkipEmbyExisting
	}
	item := subscription.Subscription{
		ID:               id,
		Name:             name,
		Enabled:          true,
		Kind:             kind,
		Query:            value,
		TargetValue:      value,
		DeliveryTarget:   options.DeliveryTarget,
		SavePath:         options.SavePath,
		SkipEmbyExisting: skipEmby,
		IntervalMinutes:  interval,
		InitialMode:      subscription.ModeWatch,
		MaxPages:         1,
		AutoPush:         options.AutoPush,
		Notify:           options.Notify,
		State:            subscription.StateNew,
		NextRunAt:        time.Now().UTC(),
	}
	if err := a.Store.SaveSubscription(ctx, &item); err != nil {
		return nil, false, err
	}
	return &item, true, nil
}

func quickSubscriptionKey(kind, value string) string {
	sum := sha256.Sum256([]byte("quick\x00" + kind + "\x00" + strings.ToUpper(strings.TrimSpace(value))))
	return "sub_" + hex.EncodeToString(sum[:])[:16]
}

func (a *App) javdbAuxiliaryEnabled() bool {
	if a.Integrations == nil {
		return false
	}
	settings := a.Integrations.Settings()
	if !settings.JavDBEnabled {
		return false
	}
	return settings.JavDBSearch || settings.JavDBMetadata
}

func (a *App) tryJavDBMovie(ctx context.Context, code string) *domain.Movie {
	if !a.javdbAuxiliaryEnabled() {
		return nil
	}
	results, err := a.SearchJavDB(ctx, code, 5)
	if err != nil {
		a.Logger.Warn("JavDB auxiliary subscription lookup failed", "code", code,
			"error", proxy.RedactText(err.Error()))
		return nil
	}
	wanted := match.NormalizeCode(code)
	for index := range results {
		if strings.EqualFold(match.NormalizeCode(results[index].NormalizedCode), wanted) {
			return &results[index]
		}
	}
	return nil
}

func deliveryJobIDs(plan *PushPlan) []string {
	if plan == nil {
		return nil
	}
	out := []string{}
	for _, decision := range plan.Decisions {
		if decision.DeliveryJob != "" {
			out = append(out, decision.DeliveryJob)
		}
	}
	return out
}
