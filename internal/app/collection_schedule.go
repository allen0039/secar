package app

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"mgb-light/internal/domain"
)

const (
	collectionScheduleInterval    = "interval"
	collectionScheduleCron        = "cron"
	defaultCollectionCronTimezone = "Asia/Shanghai"
)

var collectionCronParser = cron.NewParser(
	cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor,
)

func normalizeCollectionSchedule(plan *domain.CollectionPlan) error {
	if plan == nil {
		return errors.New("collection plan is required")
	}
	plan.ScheduleType = strings.ToLower(strings.TrimSpace(plan.ScheduleType))
	if plan.ScheduleType == "" {
		plan.ScheduleType = collectionScheduleInterval
	}
	if plan.ScheduleType == collectionScheduleInterval {
		plan.CronExpression = ""
		plan.CronTimezone = ""
		if plan.IntervalMinutes == 0 {
			plan.IntervalMinutes = defaultCollectionInterval
		}
		if plan.IntervalMinutes < minCollectionInterval || plan.IntervalMinutes > maxCollectionInterval {
			return fmt.Errorf("执行间隔需在 %d–%d 分钟之间", minCollectionInterval, maxCollectionInterval)
		}
		return nil
	}
	if plan.ScheduleType != collectionScheduleCron {
		return errors.New("调度方式只能是固定间隔或 Cron")
	}
	if plan.IntervalMinutes < minCollectionInterval || plan.IntervalMinutes > maxCollectionInterval {
		plan.IntervalMinutes = defaultCollectionInterval
	}
	plan.CronExpression = strings.Join(strings.Fields(plan.CronExpression), " ")
	if plan.CronExpression == "" {
		return errors.New("请填写 Cron 表达式")
	}
	if len([]rune(plan.CronExpression)) > 120 {
		return errors.New("Cron 表达式不能超过 120 个字符")
	}
	plan.CronTimezone = strings.TrimSpace(plan.CronTimezone)
	if plan.CronTimezone == "" {
		plan.CronTimezone = defaultCollectionCronTimezone
	}
	if _, err := time.LoadLocation(plan.CronTimezone); err != nil {
		return fmt.Errorf("Cron 时区无效：%s", plan.CronTimezone)
	}
	schedule, err := collectionCronSchedule(*plan)
	if err != nil {
		return fmt.Errorf("Cron 表达式无效：%w", err)
	}
	if schedule.Next(time.Now().UTC()).IsZero() {
		return errors.New("Cron 表达式没有可执行时间")
	}
	return nil
}

func collectionCronSchedule(plan domain.CollectionPlan) (cron.Schedule, error) {
	timezone := strings.TrimSpace(plan.CronTimezone)
	if timezone == "" {
		timezone = defaultCollectionCronTimezone
	}
	return collectionCronParser.Parse("CRON_TZ=" + timezone + " " + plan.CronExpression)
}

func nextCollectionPlanRunAt(plan domain.CollectionPlan, after time.Time) (time.Time, error) {
	if plan.ScheduleType != collectionScheduleCron {
		minutes := plan.IntervalMinutes
		if minutes < minCollectionInterval || minutes > maxCollectionInterval {
			minutes = defaultCollectionInterval
		}
		return after.UTC().Add(time.Duration(minutes) * time.Minute), nil
	}
	schedule, err := collectionCronSchedule(plan)
	if err != nil {
		return time.Time{}, err
	}
	next := schedule.Next(after.UTC())
	if next.IsZero() {
		return time.Time{}, errors.New("Cron 表达式没有可执行时间")
	}
	return next.UTC(), nil
}

func collectionPlanScheduleKey(plan domain.CollectionPlan) string {
	return fmt.Sprintf("%s\x00%d\x00%s\x00%s", plan.ScheduleType, plan.IntervalMinutes,
		plan.CronExpression, plan.CronTimezone)
}
