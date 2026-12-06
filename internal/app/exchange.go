package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"mgb-light/internal/domain"
	"mgb-light/internal/exchange"
	"mgb-light/internal/proxy"
	"mgb-light/internal/store"
)

func (a *App) ExportExchange(ctx context.Context, movieID, sourceID string, limit int, includePayload bool) (*domain.ExchangeBundle, error) {
	return a.Store.ExportExchange(ctx, movieID, sourceID, limit, includePayload)
}

func (a *App) ImportExchange(ctx context.Context, bundle *domain.ExchangeBundle, options domain.ExchangeImportOptions) (_ *domain.ExchangeImportStats, importErr error) {
	if !a.poolWrites.TryRLock() {
		return nil, ErrPoolCleanupBusy
	}
	defer a.poolWrites.RUnlock()
	if bundle == nil {
		return nil, errors.New("exchange bundle is required")
	}
	if err := exchange.Validate(bundle); err != nil {
		return nil, err
	}
	if options.BatchSize <= 0 || options.BatchSize > 5000 {
		options.BatchSize = 250
	}
	stats := &domain.ExchangeImportStats{}
	if options.DryRun {
		stats.MoviesUpdated = len(bundle.Movies)
		stats.PostsUpdated = len(bundle.Posts)
		stats.ResourcesCreated = len(bundle.Resources)
		for _, resource := range bundle.Resources {
			if resource.PayloadBase64 != "" {
				stats.Attachments++
			}
		}
		stats.Rows = len(bundle.Posts)
		if stats.Rows == 0 && len(bundle.Resources) > 0 {
			stats.Rows = len(bundle.Resources)
		}
		return stats, nil
	}
	fileName := "交换资源包"
	if options.FileName != "" {
		fileName = filepath.Base(options.FileName)
	}
	var jobToken [16]byte
	if _, err := rand.Read(jobToken[:]); err != nil {
		return nil, err
	}
	job := domain.ImportJob{
		ID: "exchange_" + hex.EncodeToString(jobToken[:]), Kind: "exchange", FileName: fileName,
		Status: "running", TracksPoolData: true,
	}
	if err := a.Store.CreateImportJob(ctx, &job); err != nil {
		return nil, err
	}
	defer func() {
		job.Status = "completed"
		if importErr != nil {
			job.Status = "failed"
		}
		finished := time.Now().UTC()
		job.FinishedAt = &finished
		job.Stats = domain.ImportStats{
			RowsTotal: stats.Rows, PostsCreated: stats.PostsCreated, PostsUpdated: stats.PostsUpdated,
			MoviesCreated: stats.MoviesCreated, MoviesUpdated: stats.MoviesUpdated,
			ResourcesCreated: stats.ResourcesCreated, ResourcesSkipped: stats.ResourcesSkipped,
		}
		finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := a.Store.UpdateImportJob(finishCtx, &job); importErr == nil && err != nil {
			importErr = err
		}
	}()
	movieIDs := make(map[string]string, len(bundle.Movies))
	for index := range bundle.Movies {
		bundled := bundle.Movies[index]
		local, created, err := a.resolveExchangeMovie(ctx, bundled)
		if err != nil {
			return nil, fmt.Errorf("import movie %q: %w", bundled.NormalizedCode, err)
		}
		if bundled.ID != "" {
			movieIDs[bundled.ID] = local.ID
		}
		if bundled.NormalizedCode != "" {
			movieIDs[bundled.NormalizedCode] = local.ID
		}
		if created {
			stats.MoviesCreated++
		} else {
			stats.MoviesUpdated++
		}
	}

	posts := make(map[string]int, len(bundle.Posts))
	sources := make(map[string]bool)
	ensureSource := func(sourceID string) error {
		sourceID = strings.TrimSpace(sourceID)
		if sourceID == "" || sources[sourceID] {
			return nil
		}
		if err := a.ensureExchangeSource(ctx, sourceID); err != nil {
			return err
		}
		sources[sourceID] = true
		return nil
	}
	// Every source_id referenced by the bundle must exist before resources are
	// written; resources.source_id is a foreign key and "exchange"/"momo" are
	// not part of the seed set.
	for index := range bundle.Posts {
		post := &bundle.Posts[index]
		if post.SourceID == "" || post.ExternalID == "" || post.Title == "" {
			return nil, errors.New("exchange post requires source_id, external_id, and title")
		}
		if err := ensureSource(post.SourceID); err != nil {
			return nil, err
		}
		if post.ID != "" {
			posts[post.ID] = index
		}
		posts[post.SourceID+"\x00"+post.ExternalID] = index
	}

	rows := make([]domain.ImportRow, 0, options.BatchSize)
	rowIndex := map[string]int{}
	usedPosts := map[string]bool{}
	ingestedMovieIDs := []string{}
	ingestedSeen := map[string]bool{}
	flush := func() error {
		if len(rows) == 0 || options.DryRun {
			if options.DryRun {
				stats.Rows += len(rows)
				rows = rows[:0]
				rowIndex = map[string]int{}
			}
			return nil
		}
		results, err := a.Store.ApplyImportRowsForJob(ctx, job.ID, rows)
		if err != nil {
			return err
		}
		stats.Rows += len(rows)
		for _, result := range results {
			stats.PostsCreated += boolToInt(result.PostCreated)
			stats.PostsUpdated += boolToInt(!result.PostCreated)
			stats.ResourcesCreated += result.ResourcesCreated
			stats.ResourcesSkipped += result.ResourcesSkipped
			if result.ResourcesCreated > 0 && result.MovieID != "" && !ingestedSeen[result.MovieID] {
				ingestedSeen[result.MovieID] = true
				ingestedMovieIDs = append(ingestedMovieIDs, result.MovieID)
			}
		}
		rows = rows[:0]
		rowIndex = map[string]int{}
		return nil
	}

	for index := range bundle.Resources {
		exported := bundle.Resources[index]
		resource := exported.Resource
		resource.URI = strings.TrimSpace(exported.URI)
		if resource.SourceID == "" {
			resource.SourceID = "exchange"
		}
		if err := ensureSource(resource.SourceID); err != nil {
			return nil, fmt.Errorf("resource source %q: %w", resource.SourceID, err)
		}
		if resource.AssetType == "" {
			resource.AssetType = "magnet"
		}
		if resource.MovieID != "" {
			if mapped := movieIDs[resource.MovieID]; mapped != "" {
				resource.MovieID = mapped
			}
		}
		payload, err := exchange.ResourcePayload(exported)
		if err != nil {
			return nil, fmt.Errorf("resource %s payload: %w", resource.ID, err)
		}
		if payload != nil {
			resource.Payload = payload
			stats.Attachments++
		}
		var post domain.ContentPost
		postIndex, ok := posts[resource.PostID]
		if !ok {
			post = syntheticExchangePost(resource)
		} else {
			post = exchangeContentPost(bundle.Posts[postIndex])
			usedPosts[post.SourceID+"\x00"+post.ExternalID] = true
		}
		key := post.SourceID + "\x00" + post.ExternalID + "\x00" + resource.MovieID
		position, exists := rowIndex[key]
		if !exists {
			position = len(rows)
			rowIndex[key] = position
			rows = append(rows, domain.ImportRow{
				Post:      post,
				Resources: []domain.Resource{},
				RowNumber: len(rows) + 1,
			})
			if resource.MovieID != "" {
				if movie, movieErr := a.Store.MovieByID(ctx, resource.MovieID); movieErr == nil {
					rows[position].Movie = movie
				}
			}
		}
		resource.PostID = ""
		rows[position].Resources = append(rows[position].Resources, resource)
		if len(rows) >= options.BatchSize {
			if err := flush(); err != nil {
				return nil, err
			}
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	seenPosts := map[string]bool{}
	for _, postIndex := range posts {
		post := exchangeContentPost(bundle.Posts[postIndex])
		key := post.SourceID + "\x00" + post.ExternalID
		if usedPosts[key] || seenPosts[key] {
			continue
		}
		seenPosts[key] = true
		rows = append(rows, domain.ImportRow{
			Post:      post,
			Resources: []domain.Resource{},
			RowNumber: len(rows) + 1,
		})
		if len(rows) >= options.BatchSize {
			if err := flush(); err != nil {
				return nil, err
			}
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	if len(ingestedMovieIDs) > 0 {
		if ingestErr := a.OnResourcesIngested(ctx, ingestedMovieIDs, nil); ingestErr != nil {
			a.Logger.Warn("subscription ingestion hook failed after exchange import",
				"error", proxy.RedactText(ingestErr.Error()))
		}
	}
	return stats, nil
}

func exchangeContentPost(post domain.ExchangePost) domain.ContentPost {
	return domain.ContentPost{
		ID: post.ID, SourceID: post.SourceID, ExternalID: post.ExternalID,
		ForumID: post.ForumID, Title: post.Title, URL: post.URL,
		Author: post.Author, PublishedAt: post.PublishedAt,
		Images: post.Images, BodyText: post.BodyText,
		ParseWarnings: post.ParseWarnings, Metadata: post.Metadata,
	}
}

// ensureExchangeSource upserts a source row for an imported bundle. Ported
// bundles commonly carry source ids (exchange, momo, …) that are not in the
// seeded set, and inserting their resources without the parent row fails with
// PostgreSQL foreign-key error 23503.
func (a *App) ensureExchangeSource(ctx context.Context, sourceID string) error {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return nil
	}
	return a.Store.EnsureSource(ctx, sourceID, "exchange", sourceID, "")
}

func (a *App) resolveExchangeMovie(ctx context.Context, bundled domain.Movie) (*domain.Movie, bool, error) {
	var local *domain.Movie
	var err error
	if strings.TrimSpace(bundled.ID) != "" {
		local, err = a.Store.MovieByID(ctx, bundled.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, false, err
		}
	}
	if local == nil && strings.TrimSpace(bundled.NormalizedCode) != "" {
		local, err = a.Store.MovieByCode(ctx, bundled.NormalizedCode)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, false, err
		}
	}
	if local == nil {
		candidate := bundled
		candidate.ID = strings.TrimSpace(candidate.ID)
		if candidate.Title == "" {
			candidate.Title = candidate.NormalizedCode
		}
		if err := a.Store.UpsertMovie(ctx, &candidate); err != nil {
			return nil, false, err
		}
		return &candidate, true, nil
	}
	fill := bundled
	fill.ID = local.ID
	// A legacy bundle may omit the originating source. Treat it as an import
	// so it can only fill empty fields instead of replacing locally collected
	// primary metadata.
	if strings.TrimSpace(fill.SourceID) == "" {
		fill.SourceID = "import"
	}
	if err := a.Store.UpsertMovie(ctx, &fill); err != nil {
		return nil, false, err
	}
	updated, err := a.Store.MovieByID(ctx, local.ID)
	if err != nil {
		return nil, false, err
	}
	return updated, false, nil
}

func syntheticExchangePost(resource domain.Resource) domain.ContentPost {
	externalID := strings.TrimSpace(resource.PostID)
	if externalID == "" {
		externalID = "exchange:" + resource.ID
	} else {
		externalID = "exchange:" + externalID
	}
	title := strings.TrimSpace(resource.Name)
	if title == "" {
		title = "Imported resource"
	}
	return domain.ContentPost{
		SourceID: resource.SourceID, ExternalID: externalID, Title: title,
		BodyText: resource.BodyText,
	}
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}
