package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"mgb-light/internal/cover"
	"mgb-light/internal/tasks"
)

type CoverRepairResult struct {
	MovieID string `json:"movie_id"`
	Code    string `json:"code,omitempty"`
	URL     string `json:"url"`
	Source  string `json:"source"`
}

func (a *App) CoverService() *cover.Service {
	return &cover.Service{
		Dir:     filepath.Join(a.Config.App.DataDir, "covers"),
		Fetcher: a.Fetcher,
	}
}

func (a *App) RepairMovieCover(ctx context.Context, movieID string) (*CoverRepairResult, error) {
	movie, err := a.Store.MovieByID(ctx, movieID)
	if err != nil {
		return nil, err
	}
	resources, err := a.Store.ResourcesForMovie(ctx, movie.ID)
	if err != nil {
		return nil, err
	}
	var screenshots []string
	for _, resource := range resources {
		screenshots = append(screenshots, metadataStringList(resource.Metadata, "import", "screenshots")...)
	}
	screenshots = append(screenshots, metadataStringList(movie.Metadata, "screenshots")...)
	result, err := a.CoverService().Repair(ctx, *movie, screenshots)
	if err != nil {
		return nil, err
	}
	if err := a.Store.SetMovieCover(ctx, movie.ID, result.URL, map[string]any{
		"cover_source":       result.Source,
		"cover_generated_at": time.Now().UTC().Format(time.RFC3339),
		"cover_width":        result.Width,
		"cover_height":       result.Height,
	}); err != nil {
		return nil, err
	}
	return &CoverRepairResult{
		MovieID: movie.ID, Code: movie.NormalizedCode, URL: result.URL, Source: result.Source,
	}, nil
}

func (a *App) StartCoverRepair(limit int) (*tasks.Operation, error) {
	if limit <= 0 || limit > 5000 {
		limit = 200
	}
	return a.Tasks.Start("covers:repair", "cover_repair", "Repair movie covers", 2*time.Hour,
		func(ctx context.Context, progress func(int, string)) (any, error) {
			movies, err := a.Store.MoviesNeedingCover(ctx, limit)
			if err != nil {
				return nil, err
			}
			results := make([]CoverRepairResult, 0, len(movies))
			failures := []string{}
			for index, movie := range movies {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				progress((index*95)/max(1, len(movies)), fmt.Sprintf("repairing %s", movie.NormalizedCode))
				result, err := a.RepairMovieCover(ctx, movie.ID)
				if err != nil {
					failures = append(failures, movie.ID+": "+err.Error())
					continue
				}
				results = append(results, *result)
			}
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
	for _, movie := range movies {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, err := a.RepairMovieCover(ctx, movie.ID); err != nil {
			failures = append(failures, movie.ID+": "+err.Error())
			continue
		}
		repaired++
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
