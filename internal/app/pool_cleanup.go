package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"mgb-light/internal/tasks"
)

var (
	ErrPoolCleanupBusy       = errors.New("资源池正在清理、导入或采集，请等任务结束后再试")
	ErrPoolImportUnavailable = errors.New("此导入批次尚未结束，或缺少批次归属记录")
)

func (a *App) StartPoolCleanup(ctx context.Context, sources []string, jobID string) (*tasks.Operation, error) {
	if !a.poolWrites.TryLock() {
		return nil, ErrPoolCleanupBusy
	}
	operation, err := a.startPoolCleanup(ctx, sources, jobID)
	if err != nil {
		a.poolWrites.Unlock()
	}
	return operation, err
}

func (a *App) startPoolCleanup(ctx context.Context, sources []string, jobID string) (*tasks.Operation, error) {
	if jobID != "" {
		job, err := a.Store.GetImportJob(ctx, jobID)
		if err != nil {
			return nil, err
		}
		if !job.TracksPoolData || (job.Status != "completed" && job.Status != "failed") {
			return nil, ErrPoolImportUnavailable
		}
	}
	return a.Tasks.StartWithOptions("pool:cleanup", "pool_cleanup", "清理资源池", 30*time.Minute,
		func(ctx context.Context, progress func(int, string)) (any, error) {
			progress(10, "正在清理资源池")
			result, err := a.Store.CleanResourcePool(ctx, sources, jobID)
			if err == nil {
				progress(98, fmt.Sprintf("已清理 %d 个帖子、%d 个资源，保留 %d 个关联资源",
					result.PostsDeleted, result.ResourcesDeleted, result.ResourcesRetained))
			}
			return result, err
		}, tasks.StartOptions{Done: a.poolWrites.Unlock})
}
