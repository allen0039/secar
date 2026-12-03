package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"mgb-light/internal/discovery/avfan"
	"mgb-light/internal/domain"
	"mgb-light/internal/proxy"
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
	baseline := item.State == subscription.StateNew
	for index, movie := range movies {
		if err := ctx.Err(); err != nil {
			return finish(err)
		}
		progress(40+index*55/len(movies), fmt.Sprintf("正在检查 %d/%d 部影片，已匹配 %d 部",
			index+1, len(movies), run.Matched))
		if !item.Conditions.Match(movie) {
			continue
		}
		run.Matched++
		itemKey := "movie:" + movie.ID
		seen, err := a.Store.SubscriptionItemSeen(ctx, item.ID, itemKey)
		if err != nil {
			return finish(err)
		}
		if seen {
			continue
		}
		run.NewItems++
		state := "seen"
		metadata := map[string]any{
			"code": movie.NormalizedCode, "title": movie.Title,
			"source": item.Kind, "query": item.Query,
		}
		switch {
		case baseline:
			state = "baseline"
		case item.AutoPush:
			plan, pushErr := a.ApplyAutoPush(ctx, movie.ID)
			if pushErr != nil {
				state = "push_failed"
				metadata["push_error"] = proxy.RedactText(pushErr.Error())
			} else {
				run.Pushed += plan.Applied
				if plan.Applied > 0 {
					state = "pushed"
					metadata["delivery_jobs"] = deliveryJobIDs(plan)
				}
			}
		}
		if err := a.Store.RecordSubscriptionItem(ctx, item.ID, itemKey, movie.ID, "", state, metadata); err != nil {
			return finish(err)
		}
		if item.Notify && !baseline {
			a.Notify(ctx, formatSubscriptionNotification(*item, movie, state, metadata))
		}
	}
	completed := time.Now().UTC()
	item.LastRunAt = &completed
	item.NextRunAt = completed.Add(time.Duration(item.IntervalMinutes) * time.Minute)
	item.State = subscription.StateWatch
	item.Cursor["last_scanned"] = run.Scanned
	item.Cursor["last_matched"] = run.Matched
	item.Cursor["last_finished_at"] = completed.Format(time.RFC3339)
	if err := a.Store.SaveSubscription(ctx, item); err != nil {
		return finish(err)
	}
	progress(98, fmt.Sprintf("匹配 %d 部影片，新增 %d 项，推送 %d 项", run.Matched, run.NewItems, run.Pushed))
	return finish(nil)
}

func (a *App) StartSubscriptionRun(id string) (*tasks.Operation, error) {
	item, err := a.Store.SubscriptionByID(context.Background(), id)
	if err != nil {
		return nil, err
	}
	return a.Tasks.Start("subscription:"+id, "subscription_run", "Run subscription "+item.Name,
		30*time.Minute, func(ctx context.Context, progress func(int, string)) (any, error) {
			return a.runSubscription(ctx, id, progress)
		})
}

func (a *App) RunDueSubscriptions(ctx context.Context) ([]subscription.Run, error) {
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
			_ = a.Store.SaveSubscription(context.WithoutCancel(ctx), &item)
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
	default:
		return nil, fmt.Errorf("unsupported subscription kind %q", item.Kind)
	}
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

func formatSubscriptionNotification(item subscription.Subscription, movie domain.Movie, state string, metadata map[string]any) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "[%s] %s", item.Name, movie.NormalizedCode)
	if movie.Title != "" {
		fmt.Fprintf(&builder, " %s", movie.Title)
	}
	fmt.Fprintf(&builder, "\nstate=%s", state)
	if jobs, ok := metadata["delivery_jobs"]; ok {
		fmt.Fprintf(&builder, "\njobs=%v", jobs)
	}
	return builder.String()
}
