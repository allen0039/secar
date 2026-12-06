package momo

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"mgb-light/internal/covermeta"
	"mgb-light/internal/domain"
)

type Options struct {
	FileName         string
	DryRun           bool
	BatchSize        int
	JobID            string
	Logger           *slog.Logger
	AnalysisProgress func(int)
	Progress         func(domain.ImportStats)
	// SourceInfo resolves the display name and base URL used when an import has
	// to create a source that does not exist yet. It is never applied to an
	// existing source. A nil value falls back to DefaultSourceInfo.
	SourceInfo func(id string) (name, baseURL string)
	// OnBatch runs after each transaction commits. It is used for optional
	// post-import automation and must not mutate the rows.
	OnBatch func([]domain.ImportRow, []domain.ImportRowResult)
}

type Result struct {
	Job   domain.ImportJob   `json:"job"`
	Stats domain.ImportStats `json:"stats"`
	// Notice carries an explicit, bounded explanation for a dry run that found
	// nothing importable. It keeps such a preflight from reading as an
	// ordinary success without discarding the counts and row samples.
	Notice string `json:"notice,omitempty"`
}

// ErrNoImportableRecords marks a file that produced no post and no resource.
// It is distinct from a structural/parse failure: the records were read, but
// every one was skipped as a data anomaly.
var ErrNoImportableRecords = errors.New("no importable records")

type importStore interface {
	CreateSourceIfMissing(context.Context, string, string, string, string) error
	CreateImportJob(context.Context, *domain.ImportJob) error
	UpdateImportJob(context.Context, *domain.ImportJob) error
	TouchImportJob(context.Context, string, domain.ImportStats) error
	AppendImportItems(context.Context, string, []domain.ImportItem) error
	ApplyImportRowsForJob(context.Context, string, []domain.ImportRow) ([]domain.ImportRowResult, error)
}

// Import analyzes the export and then applies it in bounded transactions.
// open is called twice so callers can use a file, an uploaded temp file, or an
// object-store reader without retaining 150k raw rows.
func Import(ctx context.Context, st importStore, open func() (io.ReadCloser, error), options Options) (*Result, error) {
	if open == nil {
		return nil, errors.New("import source opener is required")
	}
	if options.FileName == "" {
		options.FileName = "momo.csv"
	}
	if options.BatchSize <= 0 || options.BatchSize > 5000 {
		options.BatchSize = 1000
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	first, err := open()
	if err != nil {
		return nil, err
	}
	plan, err := analyze(ctx, first, options.AnalysisProgress)
	if err != nil {
		return nil, err
	}
	job := domain.ImportJob{
		ID:             options.JobID,
		Kind:           "momo_csv",
		TracksPoolData: true,
		FileName:       filepath.Base(options.FileName),
		Status:         "running",
		Stats:          cloneStats(plan.Stats),
		StartedAt:      time.Now().UTC(),
	}
	if job.ID == "" {
		job.ID = randomJobID()
	}
	if options.DryRun {
		job.Status = "dry_run"
		finished := time.Now().UTC()
		job.FinishedAt = &finished
		result := &Result{Job: job, Stats: job.Stats}
		if plan.ImportableRows == 0 {
			result.Notice = noImportableNotice(plan.Stats)
		}
		return result, nil
	}
	if st == nil {
		return nil, errors.New("import store is required unless --dry-run is set")
	}
	if err := st.CreateImportJob(ctx, &job); err != nil {
		return nil, err
	}
	fail := func(cause error) (*Result, error) {
		job.Status = "failed"
		job.Error = cause.Error()
		finished := time.Now().UTC()
		job.FinishedAt = &finished
		_ = st.UpdateImportJob(context.WithoutCancel(ctx), &job)
		return &Result{Job: job, Stats: job.Stats}, cause
	}
	sourceInfo := options.SourceInfo
	if sourceInfo == nil {
		sourceInfo = DefaultSourceInfo
	}
	for source := range plan.WritableSources {
		if source == "" {
			continue
		}
		name, baseURL := sourceInfo(source)
		if strings.TrimSpace(name) == "" {
			name = source
		}
		if err := st.CreateSourceIfMissing(ctx, source, "import", name, baseURL); err != nil {
			return fail(err)
		}
	}

	second, err := open()
	if err != nil {
		return fail(err)
	}
	reader, err := NewReader(second)
	if err != nil {
		_ = second.Close()
		return fail(err)
	}
	defer second.Close()
	stats := cloneStats(plan.Stats)
	stats.RowsTotal = 0
	stats.PostsCreated = 0
	stats.PostsUpdated = 0
	stats.MoviesCreated = 0
	stats.MoviesUpdated = 0
	stats.ResourcesCreated = 0
	stats.ResourcesSkipped = 0
	var batch []domain.ImportRow
	var items []domain.ImportItem
	flush := func() error {
		if len(batch) == 0 && len(items) == 0 {
			return nil
		}
		var results []domain.ImportRowResult
		hasBatch := len(batch) > 0
		if hasBatch {
			var err error
			results, err = st.ApplyImportRowsForJob(ctx, job.ID, batch)
			if err != nil {
				return err
			}
			for index, result := range results {
				stats.PostsCreated += boolInt(result.PostCreated)
				stats.PostsUpdated += boolInt(!result.PostCreated)
				stats.MoviesCreated += boolInt(result.MovieCreated)
				if batch[index].Movie != nil && !result.MovieCreated {
					stats.MoviesUpdated++
				}
				stats.ResourcesCreated += result.ResourcesCreated
				stats.ResourcesSkipped += result.ResourcesSkipped
				if result.Skipped > 0 {
					items = append(items, domain.ImportItem{
						RowNumber:  batch[index].RowNumber,
						Outcome:    "skipped",
						Reason:     "duplicate_existing",
						MovieID:    result.MovieID,
						ExternalID: batch[index].Post.ExternalID,
					})
				}
			}
		}
		// Anomaly-only files never fill a write batch, so diagnostics must be
		// flushed on their own without inventing a row to write.
		if err := st.AppendImportItems(ctx, job.ID, items); err != nil {
			return err
		}
		if hasBatch && options.OnBatch != nil {
			options.OnBatch(batch, results)
		}
		batch = batch[:0]
		items = items[:0]
		job.Stats = cloneStats(stats)
		if err := st.TouchImportJob(ctx, job.ID, stats); err != nil {
			return err
		}
		if options.Progress != nil {
			options.Progress(cloneStats(stats))
		}
		return nil
	}

	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fail(err)
		}
		importRow, rowItems, write := buildImportRow(row, plan)
		items = append(items, rowItems...)
		stats.RowsTotal++
		if write {
			batch = append(batch, importRow)
			if len(batch) >= options.BatchSize {
				if err := flush(); err != nil {
					return fail(err)
				}
			}
			continue
		}
		if len(items) >= options.BatchSize {
			if err := flush(); err != nil {
				return fail(err)
			}
		}
	}
	if err := flush(); err != nil {
		return fail(err)
	}
	if plan.ImportableRows == 0 {
		// Reading succeeded, but there is nothing to write. Report a distinct
		// outcome instead of a clean success with zero rows imported.
		return fail(noImportableRecordsError(plan.Stats))
	}
	job.Status = "completed"
	finished := time.Now().UTC()
	job.FinishedAt = &finished
	job.Stats = cloneStats(stats)
	if err := st.UpdateImportJob(ctx, &job); err != nil {
		return fail(err)
	}
	options.Logger.Info("resource CSV import completed",
		"job_id", job.ID, "rows", stats.RowsTotal, "rows_analyzed", stats.RowsAnalyzed,
		"resources_created", stats.ResourcesCreated,
		"resources_skipped", stats.ResourcesSkipped,
		"no_usable_links", stats.Skipped["no_usable_links"])
	return &Result{Job: job, Stats: stats}, nil
}

func noImportableNotice(stats domain.ImportStats) string {
	if stats.RowsTotal == 0 {
		return "CSV 没有数据记录"
	}
	notice := fmt.Sprintf("CSV 没有可导入的记录：共 %d 行，其中 %d 行没有可用的 magnet/ED2K 链接",
		stats.RowsTotal, stats.Skipped["no_usable_links"])
	if samples := anomalyRowSamples(stats.AnomalyRows); samples != "" {
		notice += "（行 " + samples + "）"
	}
	return notice
}

// anomalyRowSamples renders at most eight logical row numbers. It never
// includes a link, title or body, so the text is safe for task logs and
// notifications.
func anomalyRowSamples(rows []int) string {
	total := len(rows)
	if total > 8 {
		rows = rows[:8]
	}
	parts := make([]string, 0, len(rows))
	for _, row := range rows {
		parts = append(parts, strconv.Itoa(row))
	}
	samples := strings.Join(parts, "、")
	if total > len(parts) {
		samples += " 等"
	}
	return samples
}

func noImportableRecordsError(stats domain.ImportStats) error {
	return fmt.Errorf("%w: %s", ErrNoImportableRecords, noImportableNotice(stats))
}

func buildImportRow(row *Row, plan *Plan) (domain.ImportRow, []domain.ImportItem, bool) {
	sourceID := rowSourceID(row)
	degraded := row.Warnings
	items := []domain.ImportItem{}
	if row.NoUsableLinks {
		degraded = append(degraded, "no_usable_links")
	}
	if row.Code == "" {
		degraded = append(degraded, "no_code_collection")
	}
	if len(row.Magnets)+len(row.ED2K) > 1 {
		degraded = append(degraded, "multi_magnet_row")
		if row.Code != "" && !codeInAnyDisplay(row.Code, row.Magnets, row.ED2K) {
			degraded = append(degraded, "code_dn_mismatch")
		}
	}
	var resources []domain.Resource
	for _, link := range row.ED2K {
		state := plan.ED2KHash(link.Hash)
		if state != nil && len(state.Codes) > 1 {
			degraded = append(degraded, "multi_movie_ed2k")
		}
		if !plan.IsCanonicalED2K(link.Hash, row.RowNumber, link.Index) {
			continue
		}
		metadata := map[string]any{
			"import": map[string]any{
				"row_id":          row.ID,
				"row_number":      row.RowNumber,
				"source_site":     row.SourceSite,
				"forum_id":        row.ForumID,
				"forum_type":      row.ForumType,
				"forum_name":      row.ForumName,
				"magnet_key":      row.MagnetKey,
				"link_index":      link.Index,
				"link_count":      len(row.ED2K),
				"protocol":        "ed2k",
				"import_identity": row.ImportID,
				"in_emby":         row.InEmby,
				"emby_item_id":    row.EmbyItemID,
				"is_downloaded":   row.Downloaded,
				"tags":            row.Tags,
				"categories":      row.Categories,
				"subtitled":       row.Subtitles,
				"cover_url":       row.CoverURL,
				"screenshots":     row.Screenshots,
			},
		}
		if row.Code != "" {
			metadata["catalog_code"] = row.Code
		} else {
			metadata["kind"] = "collection"
		}
		if state != nil && len(state.Codes) > 1 {
			metadata["alt_codes"] = state.Codes
		}
		if len(degraded) > 0 {
			metadata["degraded"] = uniqueStrings(degraded)
		}
		size := link.Size
		if size == 0 {
			size = row.SizeBytes
		}
		resources = append(resources, domain.Resource{
			SourceID:    sourceID,
			AssetType:   "ed2k",
			URI:         link.URI,
			ED2KHash:    link.Hash,
			Name:        link.Name,
			SizeBytes:   size,
			Quality:     row.Quality,
			Subtitles:   subtitleList(row.Subtitles),
			PublishedAt: row.PublishedAt,
			Metadata:    metadata,
		})
	}
	for _, magnet := range row.Magnets {
		state := plan.Hash(magnet.Infohash)
		if len(state.Codes) > 1 {
			degraded = append(degraded, "multi_movie_infohash")
		}
		if !plan.IsCanonical(magnet.Infohash, row.RowNumber, magnet.Index) {
			continue
		}
		metadata := map[string]any{
			"import": map[string]any{
				"row_id":          row.ID,
				"row_number":      row.RowNumber,
				"source_site":     row.SourceSite,
				"forum_id":        row.ForumID,
				"forum_type":      row.ForumType,
				"forum_name":      row.ForumName,
				"magnet_key":      row.MagnetKey,
				"magnet_index":    magnet.Index,
				"magnet_count":    len(row.Magnets),
				"import_identity": row.ImportID,
				"in_emby":         row.InEmby,
				"emby_item_id":    row.EmbyItemID,
				"is_downloaded":   row.Downloaded,
				"tags":            row.Tags,
				"categories":      row.Categories,
				"subtitled":       row.Subtitles,
				"cover_url":       row.CoverURL,
				"screenshots":     row.Screenshots,
			},
		}
		if row.Code != "" {
			metadata["catalog_code"] = row.Code
		} else {
			metadata["kind"] = "collection"
		}
		if state != nil && len(state.Codes) > 1 {
			metadata["alt_codes"] = state.Codes
		}
		if len(degraded) > 0 {
			metadata["degraded"] = uniqueStrings(degraded)
		}
		name := strings.TrimSpace(magnet.Display)
		if name == "" {
			name = row.Code
		}
		if name == "" {
			name = row.Title
		}
		resources = append(resources, domain.Resource{
			SourceID:    sourceID,
			AssetType:   "magnet",
			URI:         magnet.URI,
			Infohash:    magnet.Infohash,
			Name:        name,
			SizeBytes:   row.SizeBytes,
			Quality:     row.Quality,
			Subtitles:   subtitleList(row.Subtitles),
			PublishedAt: row.PublishedAt,
			Metadata:    metadata,
		})
	}
	var movie *domain.Movie
	// A record with no usable link must not create a resource-less movie; the
	// Sehuatang post is retained, but the catalogue entry is left untouched so
	// an existing valid movie keeps its resources.
	if row.Code != "" && !row.NoUsableLinks {
		movie = &domain.Movie{
			NormalizedCode: row.Code,
			Title:          row.Title,
			Description:    row.Content,
			ReleaseDate:    releaseDate(row.PublishedAt),
			Rating:         row.Rating,
			CoverURL:       row.CoverURL,
			SourceID:       sourceID,
			URL:            row.URL,
			Tags:           uniqueStrings(append(append([]string{}, row.Tags...), row.Categories...)),
			ParseWarnings:  row.Warnings,
			Metadata: map[string]any{
				"import": map[string]any{
					"row_id":      row.ID,
					"source_site": row.SourceSite,
					"forum_id":    row.ForumID,
					"forum_type":  row.ForumType,
					"uncensored":  row.Uncensored,
				},
				"field_authorship": map[string]string{
					"title":        "momo",
					"release_date": "momo",
					// The cover field comes from the row's own site, not from
					// the CSV pipeline. A sehuatang/x1080 image must keep that
					// origin so the cover proxy sends the right referer and
					// credentials, and so an import can never masquerade as an
					// AVFan primary cover.
					"cover_url": covermeta.ResolveImageSource(sourceID, row.SourceSite, "momo"),
					"tags":      "momo",
				},
			},
		}
	}
	post := domain.ContentPost{
		SourceID:      sourceID,
		ExternalID:    "momo:" + row.ID,
		ForumID:       row.ForumID,
		Title:         row.Title,
		URL:           row.URL,
		Author:        row.Author,
		PublishedAt:   row.PublishedAt,
		Images:        row.Images,
		BodyText:      row.Content,
		ParseWarnings: uniqueStrings(degraded),
		Metadata:      importPostMetadata(row),
	}
	importRow := domain.ImportRow{
		Post:      post,
		Movie:     movie,
		Resources: resources,
		RowNumber: row.RowNumber,
		Degraded:  strings.Join(uniqueStrings(degraded), ","),
	}
	if row.NoUsableLinks {
		// Only a bounded sample is persisted, so a file with thousands of bad
		// records still keeps import_items small. The exact count lives in
		// Stats.Skipped["no_usable_links"].
		if plan.IsAnomalySample(row.RowNumber) {
			outcome := "skipped"
			if retainNoLinkPost(row) {
				outcome = "degraded"
			}
			items = append(items, domain.ImportItem{
				RowNumber: row.RowNumber, Outcome: outcome, Reason: "no_usable_links",
			})
		}
		// A retained post is inserted only when it is still missing; an existing
		// post and its original job attribution are never rewritten by a row
		// whose links could not be used.
		importRow.RetainPostOnly = true
		return importRow, items, retainNoLinkPost(row)
	}
	switch {
	case len(resources) == 0:
		reason := "duplicate_global"
		if importRow.Degraded != "" {
			reason += ":" + importRow.Degraded
		}
		items = append(items, domain.ImportItem{
			RowNumber: row.RowNumber, Outcome: "skipped", Reason: reason, ExternalID: post.ExternalID,
		})
	case importRow.Degraded != "":
		items = append(items, domain.ImportItem{
			RowNumber: row.RowNumber, Outcome: "degraded",
			Reason: importRow.Degraded, ExternalID: post.ExternalID,
		})
	}
	return importRow, items, true
}

func importPostMetadata(row *Row) map[string]any {
	if row == nil {
		return nil
	}
	metadata := map[string]any{
		"import_source_site": row.SourceSite,
		"forum_type":         row.ForumType,
		"forum_kind":         "media",
	}
	forumName := strings.TrimSpace(row.ForumName)
	if forumName == "" {
		forumName = strings.TrimSpace(row.ForumType)
	}
	if forumName != "" {
		metadata["forum_name"] = forumName
	}
	if row.CreatedAt != "" {
		metadata["import_created_at"] = row.CreatedAt
	}
	if row.CoverURL != "" {
		// A post retained without a movie has no other place to keep its cover,
		// so preserve the existing CSV cover mapping on the post itself.
		metadata["cover_url"] = row.CoverURL
	}
	if row.Resolution != "" {
		metadata["resolution"] = row.Resolution
	}
	return metadata
}

func subtitleList(value bool) []string {
	if value {
		return []string{"imported_flag"}
	}
	return nil
}

// DefaultSourceInfo returns the metadata used when an import creates a source
// that does not exist yet. Known sources keep their established display name;
// unknown sources use their id as the name. The base URL is deliberately
// empty: a configured value belongs to the caller, and guessing a domain would
// be worse than leaving it blank.
func DefaultSourceInfo(id string) (string, string) {
	id = strings.TrimSpace(id)
	switch strings.ToLower(id) {
	case "sehuatang":
		return "色花堂", ""
	case "agaghhh", "x1080":
		return "x1080", ""
	default:
		return id, ""
	}
}

func cloneStats(stats domain.ImportStats) domain.ImportStats {
	out := stats
	out.Skipped = cloneMap(stats.Skipped)
	out.Degraded = cloneMap(stats.Degraded)
	out.AnomalyRows = append([]int(nil), stats.AnomalyRows...)
	return out
}

func cloneMap(values map[string]int) map[string]int {
	if values == nil {
		return map[string]int{}
	}
	out := make(map[string]int, len(values))
	for key, value := range values {
		out[key] = value
	}
	return out
}

func randomJobID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "import_" + hex.EncodeToString([]byte(time.Now().UTC().Format(time.RFC3339Nano)))[:16]
	}
	return "import_" + hex.EncodeToString(buf)
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

// SortedSkippedReasons is useful for deterministic CLI output and tests.
func SortedSkippedReasons(stats domain.ImportStats) []string {
	out := make([]string, 0, len(stats.Skipped))
	for reason := range stats.Skipped {
		out = append(out, reason)
	}
	sort.Strings(out)
	return out
}
