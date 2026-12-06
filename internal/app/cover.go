package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"mgb-light/internal/tasks"
)

const maxJavDBCoverFallbackPerBatch = 5

type CoverRepairResult struct {
	MovieID string `json:"movie_id"`
	Code    string `json:"code,omitempty"`
	URL     string `json:"url"`
	Source  string `json:"source"`
}

// RepairMovieCover records the existing cover as a candidate and asks the
// configured secondary provider for one more. It never generates a poster and
// never replaces a saved manual choice.
func (a *App) RepairMovieCover(ctx context.Context, movieID string) (*CoverRepairResult, error) {
	budget := 1
	return a.repairMovieCoverWithBudget(ctx, movieID, &budget)
}

func (a *App) repairMovieCoverWithBudget(ctx context.Context, movieID string, javdbBudget *int) (*CoverRepairResult, error) {
	movie, err := a.Store.MovieByID(ctx, movieID)
	if err != nil {
		return nil, err
	}
	media, err := a.repairCoverCandidates(ctx, movie, javdbBudget)
	if err != nil {
		return nil, err
	}
	state, err := a.Store.MovieCoverState(ctx, movie.ID)
	if err != nil {
		return nil, err
	}
	return &CoverRepairResult{
		MovieID: movie.ID, Code: movie.NormalizedCode,
		URL: coverProxyPath(movie.ID, "", state.Version, false), Source: media.Source,
	}, nil
}

func (a *App) StartCoverRepair(limit int) (*tasks.Operation, error) {
	if limit <= 0 || limit > 5000 {
		limit = 200
	}
	return a.Tasks.Start("covers:repair", "cover_repair", "刷新影片封面候选", 2*time.Hour,
		func(ctx context.Context, progress func(int, string)) (any, error) {
			movies, err := a.Store.MoviesNeedingCover(ctx, limit)
			if err != nil {
				return nil, err
			}
			results := make([]CoverRepairResult, 0, len(movies))
			failures := []string{}
			javdbBudget := maxJavDBCoverFallbackPerBatch
			for index, movie := range movies {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				progress((index*95)/max(1, len(movies)), fmt.Sprintf("正在刷新封面 %d/%d：%s", index+1, len(movies), movie.NormalizedCode))
				result, err := a.repairMovieCoverWithBudget(ctx, movie.ID, &javdbBudget)
				if err != nil {
					failures = append(failures, movie.ID+": "+err.Error())
					continue
				}
				results = append(results, *result)
			}
			progress(98, fmt.Sprintf("成功刷新 %d 张封面，未取得 %d 张", len(results), len(failures)))
			return map[string]any{
				"repaired": len(results), "failed": len(failures),
				"failures": failures, "covers": results,
			}, nil
		})
}

func (a *App) RepairCoversOnce(ctx context.Context, limit int) (map[string]any, error) {
	if limit <= 0 || limit > 5000 {
		limit = 200
	}
	movies, err := a.Store.MoviesNeedingCover(ctx, limit)
	if err != nil {
		return nil, err
	}
	repaired := 0
	failures := []string{}
	javdbBudget := maxJavDBCoverFallbackPerBatch
	for index, movie := range movies {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(movies) > 0 {
			tasks.Report(ctx, index*95/len(movies), fmt.Sprintf("正在刷新封面 %d/%d：%s", index+1, len(movies), movie.NormalizedCode))
		}
		if _, err := a.repairMovieCoverWithBudget(ctx, movie.ID, &javdbBudget); err != nil {
			failures = append(failures, movie.ID+": "+err.Error())
			continue
		}
		repaired++
	}
	if len(movies) > 0 {
		tasks.Report(ctx, 98, fmt.Sprintf("成功刷新 %d 张封面，未取得 %d 张", repaired, len(failures)))
	}
	return map[string]any{
		"candidates": len(movies), "repaired": repaired, "failed": len(failures),
		"failures": failures,
	}, nil
}

func metadataStringList(metadata map[string]any, path ...string) []string {
	var current any = metadata
	for _, key := range path {
		object, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = object[key]
	}
	switch typed := current.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, value := range typed {
			if text, ok := value.(string); ok && strings.TrimSpace(text) != "" {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}
