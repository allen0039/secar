package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"mgb-light/internal/discovery/sehuatang"
	"mgb-light/internal/domain"
	"mgb-light/internal/tasks"
)

const (
	defaultCollectionInterval = 360
	minCollectionInterval     = 5
	maxCollectionInterval     = 7 * 24 * 60
)

type CollectionPlanInput struct {
	Name            string   `json:"name"`
	Enabled         *bool    `json:"enabled"`
	SourceID        string   `json:"source_id"`
	ForumID         string   `json:"forum_id"`
	TypeID          string   `json:"type_id"`
	StartPage       int      `json:"start_page"`
	EndPage         int      `json:"end_page"`
	IntervalMinutes int      `json:"interval_minutes"`
	ScheduleType    string   `json:"schedule_type"`
	CronExpression  string   `json:"cron_expression"`
	CronTimezone    string   `json:"cron_timezone"`
	IncludeKeywords []string `json:"include_keywords"`
	ExcludeKeywords []string `json:"exclude_keywords"`
}

func (a *App) SaveCollectionPlan(ctx context.Context, id string, input CollectionPlanInput) (*domain.CollectionPlan, error) {
	plan := &domain.CollectionPlan{ID: strings.TrimSpace(id)}
	var existing *domain.CollectionPlan
	if plan.ID == "" {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d", input.Name, time.Now().UnixNano())))
		plan.ID = "collection_" + hex.EncodeToString(sum[:])[:16]
	} else if loaded, err := a.Store.CollectionPlanByID(ctx, plan.ID); err == nil {
		plan = loaded
		snapshot := *loaded
		existing = &snapshot
	} else {
		return nil, err
	}
	previousScope := ""
	previousSchedule := ""
	if existing != nil {
		previousScope = collectionPlanScope(*existing)
		previousSchedule = collectionPlanScheduleKey(*existing)
	}
	plan.Name = strings.TrimSpace(input.Name)
	plan.SourceID = sehuatang.SourceID
	plan.ForumID = strings.TrimSpace(input.ForumID)
	plan.TypeID = strings.TrimSpace(input.TypeID)
	if input.Enabled != nil {
		plan.Enabled = *input.Enabled
	} else if plan.CreatedAt.IsZero() {
		plan.Enabled = true
	}
	plan.StartPage = input.StartPage
	plan.EndPage = input.EndPage
	plan.IntervalMinutes = input.IntervalMinutes
	requestedSchedule := strings.ToLower(strings.TrimSpace(input.ScheduleType))
	if requestedSchedule != "" {
		plan.ScheduleType = requestedSchedule
	}
	if plan.ScheduleType == "" {
		plan.ScheduleType = collectionScheduleInterval
	}
	if requestedSchedule == collectionScheduleCron ||
		(requestedSchedule == "" && plan.ScheduleType == collectionScheduleCron &&
			(input.CronExpression != "" || input.CronTimezone != "")) {
		plan.CronExpression = input.CronExpression
		plan.CronTimezone = input.CronTimezone
	}
	if plan.ScheduleType == collectionScheduleInterval {
		plan.CronExpression = ""
		plan.CronTimezone = ""
	}
	plan.IncludeKeywords = cleanKeywordList(input.IncludeKeywords)
	plan.ExcludeKeywords = cleanKeywordList(input.ExcludeKeywords)
	if err := normalizeCollectionPlan(plan); err != nil {
		return nil, err
	}
	// A changed scope should not wait for the old cadence. An unchanged plan
	// keeps its schedule so opening and saving the editor does not postpone it.
	now := time.Now().UTC()
	var scheduleErr error
	if plan.Enabled {
		needsSchedule := existing == nil || !existing.Enabled || existing.NextRunAt.IsZero() ||
			previousScope != collectionPlanScope(*plan) ||
			previousSchedule != collectionPlanScheduleKey(*plan)
		if needsSchedule {
			if plan.ScheduleType == collectionScheduleCron {
				plan.NextRunAt, scheduleErr = nextCollectionPlanRunAt(*plan, now)
				if scheduleErr != nil {
					return nil, scheduleErr
				}
			} else {
				plan.NextRunAt = now
			}
		}
	} else {
		plan.NextRunAt, scheduleErr = nextCollectionPlanRunAt(*plan, now)
		if scheduleErr != nil {
			return nil, scheduleErr
		}
	}
	if err := a.Store.SaveCollectionPlan(ctx, plan); err != nil {
		return nil, err
	}
	return a.Store.CollectionPlanByID(ctx, plan.ID)
}

func collectionPlanScope(plan domain.CollectionPlan) string {
	return fmt.Sprintf("%s\x00%s\x00%d\x00%d", plan.ForumID, plan.TypeID,
		plan.StartPage, plan.EndPage)
}

func normalizeCollectionPlan(plan *domain.CollectionPlan) error {
	if plan == nil {
		return errors.New("collection plan is required")
	}
	if plan.Name == "" {
		return errors.New("采集计划名称不能为空")
	}
	if len(plan.Name) > 80 {
		return errors.New("采集计划名称不能超过 80 个字符")
	}
	if plan.SourceID != sehuatang.SourceID {
		return errors.New("当前只支持 SeHuaTang 采集计划")
	}
	if _, err := sehuatang.ForumListURL(plan.ForumID); err != nil {
		return errors.New("请选择有效的论坛分区")
	}
	if !sehuatang.IsCollectionForum(plan.ForumID) {
		return errors.New("该论坛分区不在定时采集范围内")
	}
	if plan.TypeID != "" && !strings.EqualFold(plan.TypeID, "all") {
		if _, ok := sehuatang.ForumThreadType(plan.ForumID, plan.TypeID); !ok {
			return errors.New("所选内容类型不属于该分区")
		}
	}
	if strings.EqualFold(plan.TypeID, "all") {
		plan.TypeID = "all"
	}
	if plan.StartPage <= 0 {
		plan.StartPage = 1
	}
	if plan.EndPage <= 0 {
		plan.EndPage = plan.StartPage
	}
	if plan.StartPage > 20 || plan.EndPage > 20 {
		return errors.New("页码不能超过 20")
	}
	if plan.EndPage < plan.StartPage {
		return errors.New("结束页码不能小于开始页码")
	}
	if err := normalizeCollectionSchedule(plan); err != nil {
		return err
	}
	if len(plan.IncludeKeywords) > 20 || len(plan.ExcludeKeywords) > 20 {
		return errors.New("关键词数量不能超过 20 个")
	}
	for _, keyword := range append(append([]string{}, plan.IncludeKeywords...), plan.ExcludeKeywords...) {
		if len([]rune(keyword)) > 64 {
			return errors.New("单个关键词不能超过 64 个字符")
		}
	}
	return nil
}

func cleanKeywordList(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		key := strings.ToLower(value)
		if value == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, value)
	}
	return out
}

func (a *App) StartCollectionPlan(id string) (*tasks.Operation, error) {
	plan, err := a.Store.CollectionPlanByID(context.Background(), id)
	if err != nil {
		return nil, err
	}
	if !plan.Enabled {
		return nil, errors.New("采集计划已暂停，请先启用")
	}
	if !sehuatang.IsCollectionForum(plan.ForumID) {
		return nil, errors.New("该论坛分区不在定时采集范围内")
	}
	if err := a.checkCollectionReady(); err != nil {
		return nil, err
	}
	return a.Tasks.Start("sehuatang", "sehuatang_sync", "定时采集 · "+plan.Name,
		30*time.Minute, func(ctx context.Context, progress func(int, string)) (any, error) {
			return a.runCollectionPlan(ctx, plan.ID, progress)
		})
}

func (a *App) checkCollectionReady() error {
	settings := a.Integrations.Settings()
	if strings.TrimSpace(settings.SehuatangBaseURL) == "" ||
		strings.TrimSpace(settings.SehuatangCookie) == "" {
		return errors.New("SeHuaTang 站点地址和 Cookie 必须先完成配置")
	}
	return nil
}

func (a *App) RunDueCollectionPlans(ctx context.Context) ([]domain.CollectionPlanRun, error) {
	plans, err := a.Store.DueCollectionPlans(ctx, time.Now().UTC(), 5)
	if err != nil {
		return nil, err
	}
	runs := []domain.CollectionPlanRun{}
	for _, plan := range plans {
		if err := ctx.Err(); err != nil {
			return runs, err
		}
		result, runErr := a.runScheduledCollectionPlan(ctx, plan.ID)
		if result != nil {
			runs = append(runs, *result)
		}
		if runErr != nil && ctx.Err() == nil {
			a.Logger.Warn("scheduled collection plan failed", "plan_id", plan.ID,
				"error", runErr.Error())
		}
	}
	return runs, nil
}

func (a *App) runScheduledCollectionPlan(ctx context.Context, planID string) (*domain.CollectionPlanRun, error) {
	if err := a.checkCollectionReady(); err != nil {
		// Missing credentials is an operator problem, not a capture failure:
		// record the reason and wait for the plan's own cadence.
		return a.deferCollectionPlan(ctx, planID, err)
	}
	plan, err := a.Store.CollectionPlanByID(ctx, planID)
	if err != nil {
		return nil, err
	}
	if !sehuatang.IsCollectionForum(plan.ForumID) {
		return a.deferCollectionPlan(ctx, planID, errors.New("该论坛分区不在定时采集范围内"))
	}
	value, err := a.RunTaskSerialized(ctx, "sehuatang", "sehuatang_sync",
		"定时采集 · "+plan.Name, 30*time.Minute, func(ctx context.Context) (any, error) {
			return a.runCollectionPlan(ctx, planID, func(percent int, message string) { tasks.Report(ctx, percent, message) })
		})
	if errors.Is(err, tasks.ErrAlreadyRunning) {
		return nil, nil
	}
	if err != nil {
		// runCollectionPlan already persisted the failed run and next attempt.
		return nil, err
	}
	run, _ := value.(*domain.CollectionPlanRun)
	return run, nil
}

func (a *App) runCollectionPlan(ctx context.Context, planID string, progress func(int, string)) (*domain.CollectionPlanRun, error) {
	plan, err := a.Store.CollectionPlanByID(ctx, planID)
	if err != nil {
		return nil, err
	}
	if !plan.Enabled {
		return nil, errors.New("采集计划已暂停")
	}
	if !sehuatang.IsCollectionForum(plan.ForumID) {
		return nil, errors.New("该论坛分区不在定时采集范围内")
	}
	run := &domain.CollectionPlanRun{
		PlanID: plan.ID, Status: "running", ForumID: plan.ForumID, TypeID: plan.TypeID,
		StartPage: plan.StartPage, EndPage: plan.EndPage, StartedAt: time.Now().UTC(),
	}
	if err := a.Store.CreateCollectionPlanRun(ctx, run); err != nil {
		return nil, err
	}
	_ = a.Store.MarkCollectionPlanRunning(context.WithoutCancel(ctx), plan.ID)
	finish := func(cause error) (*domain.CollectionPlanRun, error) {
		finished := time.Now().UTC()
		run.FinishedAt = &finished
		if cause != nil {
			run.Status = "failed"
			run.Error = cause.Error()
		} else {
			run.Status = "completed"
		}
		schedulePlan := plan
		if current, lookupErr := a.Store.CollectionPlanByID(
			context.WithoutCancel(ctx), plan.ID); lookupErr == nil {
			schedulePlan = current
		}
		_ = a.Store.RecordCollectionPlanResult(context.WithoutCancel(ctx), plan.ID,
			run.Status, run.Error, run.Posts, run.Resources, finished,
			a.collectionPlanNextRun(schedulePlan, finished))
		_ = a.Store.FinishCollectionPlanRun(context.WithoutCancel(ctx), run)
		return run, cause
	}
	if progress != nil {
		progress(5, fmt.Sprintf("定时采集 %s · %s", plan.Name, sehuatang.ForumName(plan.ForumID)))
	}
	outcome, err := a.syncSehuatangRange(ctx, "", SehuatangPageRange{
		StartPage: plan.StartPage, EndPage: plan.EndPage,
	}, plan.ForumID, plan.TypeID, &collectionPlanOptions{
		IncludeKeywords: plan.IncludeKeywords, ExcludeKeywords: plan.ExcludeKeywords,
	}, progress)
	// A partial run still committed the posts it already saved, so record those
	// counts and the last reached stage instead of reporting a blank failure.
	if outcome != nil && outcome.Summary != nil {
		run.Posts = outcome.Summary.Posts
		run.Resources = outcome.Summary.Resources
		run.Skipped = outcome.Summary.Skipped
	}
	if err != nil {
		if outcome != nil && outcome.Summary != nil && outcome.Summary.Stage != "" &&
			outcome.Summary.Stage != "completed" {
			err = fmt.Errorf("采集在 %s 阶段中止（已保存 %d 帖、%d 资源）：%w",
				outcome.Summary.Stage, run.Posts, run.Resources, err)
		}
		return finish(err)
	}
	if progress != nil {
		progress(98, fmt.Sprintf("已保存 %d 个帖子、%d 个资源（新增 %d / 已有 %d），跳过 %d 条",
			run.Posts, run.Resources, outcome.Summary.NewResources,
			outcome.Summary.ExistingResources, run.Skipped))
	}
	return finish(nil)
}

func (a *App) deferCollectionPlan(ctx context.Context, planID string, cause error) (*domain.CollectionPlanRun, error) {
	plan, err := a.Store.CollectionPlanByID(ctx, planID)
	if err != nil {
		return nil, err
	}
	finished := time.Now().UTC()
	_ = a.Store.RecordCollectionPlanResult(context.WithoutCancel(ctx), plan.ID,
		"failed", cause.Error(), 0, 0, finished, a.collectionPlanNextRun(plan, finished))
	return nil, cause
}

func (a *App) collectionPlanNextRun(plan *domain.CollectionPlan, after time.Time) time.Time {
	if plan != nil {
		next, err := nextCollectionPlanRunAt(*plan, after)
		if err == nil {
			return next
		}
		a.Logger.Warn("could not calculate collection plan next run",
			"plan_id", plan.ID, "error", err.Error())
	}
	return after.UTC().Add(time.Hour)
}
