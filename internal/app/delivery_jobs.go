package app

import (
	"context"
	"fmt"

	"mgb-light/internal/domain"
	"mgb-light/internal/tasks"
)

type DeliveryRefreshSummary struct {
	Scanned   int `json:"scanned"`
	Updated   int `json:"updated"`
	Completed int `json:"completed"`
	Failed    int `json:"failed"`
}

func (a *App) RefreshActiveDeliveries(ctx context.Context) (*DeliveryRefreshSummary, error) {
	jobs, err := a.Store.ActiveDeliveryJobs(ctx, 100)
	if err != nil {
		return nil, err
	}
	summary := &DeliveryRefreshSummary{}
	var qbService interface {
		Refresh(context.Context, *domain.DeliveryJob) (*domain.DeliveryJob, error)
	}
	var cd2Service interface {
		Refresh(context.Context, *domain.DeliveryJob) (*domain.DeliveryJob, error)
		Close() error
	}
	defer func() {
		if cd2Service != nil {
			_ = cd2Service.Close()
		}
	}()
	for index := range jobs {
		if err := ctx.Err(); err != nil {
			return summary, err
		}
		tasks.Report(ctx, index*95/len(jobs), fmt.Sprintf("正在刷新投递状态 %d/%d", index+1, len(jobs)))
		job := jobs[index].DeliveryJob
		before := job.State
		summary.Scanned++
		switch job.TargetID {
		case "qbittorrent":
			if qbService == nil {
				qbService, err = a.QBittorrentService()
				if err != nil {
					return summary, err
				}
			}
			updated, refreshErr := qbService.Refresh(ctx, &job)
			if refreshErr != nil {
				summary.Failed++
				continue
			}
			job = *updated
		case "clouddrive2":
			if cd2Service == nil {
				cd2Service, err = a.CD2Service(ctx)
				if err != nil {
					return summary, err
				}
			}
			updated, refreshErr := cd2Service.Refresh(ctx, &job)
			if refreshErr != nil {
				summary.Failed++
				continue
			}
			job = *updated
		}
		if job.State != before {
			summary.Updated++
		}
		if job.State == domain.DeliveryCompleted && before != domain.DeliveryCompleted {
			summary.Completed++
			a.Notify(ctx, fmt.Sprintf("下载完成：%s\n任务：%s", job.MovieID, job.ID))
		}
	}
	if len(jobs) > 0 {
		tasks.Report(ctx, 98, fmt.Sprintf("已检查 %d 项，更新 %d 项，完成 %d 项，刷新失败 %d 项",
			summary.Scanned, summary.Updated, summary.Completed, summary.Failed))
	}
	return summary, nil
}
