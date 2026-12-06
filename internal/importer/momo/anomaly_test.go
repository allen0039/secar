package momo

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"mgb-light/internal/domain"
	"mgb-light/internal/store"
	"mgb-light/internal/store/storetest"
)

// anomalyHeader mirrors the real MOMO/1080 export column order. The synthetic
// rows below deliberately reuse this shape without containing production data.
var anomalyHeader = []string{
	"id", "title", "content", "url", "images", "magnets", "code", "size",
	"is_uncensored", "author", "forum_id", "forum_type", "magnet_hash",
	"published_at", "created_at", "source_site", "subtitles", "cover_url",
	"screenshot_urls", "poster_urls", "tags", "categories", "in_emby",
	"emby_item_id", "is_downloaded", "forum_name", "import_identity",
}

type anomalyRowOptions struct {
	id       string
	title    string
	code     string
	source   string
	magnets  string
	url      string
	content  string
	forumID  string
	images   string
	cover    string
	identity string
}

func anomalyRow(options anomalyRowOptions) []string {
	if options.images == "" {
		options.images = "[]"
	}
	if options.forumID == "" {
		options.forumID = "103"
	}
	if options.source == "" {
		options.source = "sehuatang"
	}
	if options.identity == "" {
		options.identity = "id-" + options.id
	}
	return []string{
		options.id, options.title, options.content, options.url, options.images,
		options.magnets, options.code, "1 GB", "f", "author", options.forumID,
		"test-type", "", "2024-01-02 03:04:05", "2024-01-02 03:04:05", options.source,
		"f", options.cover, "[]", "[]", "[]", "[]", "f", "", "f", "test-forum", options.identity,
	}
}

func anomalyCSV(t *testing.T, rows ...[]string) string {
	t.Helper()
	var buffer bytes.Buffer
	buffer.WriteString("\ufeff")
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(anomalyHeader); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if err := writer.Write(row); err != nil {
			t.Fatal(err)
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		t.Fatal(err)
	}
	return buffer.String()
}

func validMagnet(hash, name string) string {
	return fmt.Sprintf(`["magnet:?xt=urn:btih:%s&dn=%s"]`, hash, name)
}

func brokenMagnet() string {
	// 43 characters is neither a 40-hex nor a 32-base32 btih. It must be
	// rejected, never truncated into a 40-character hash.
	return fmt.Sprintf(`["magnet:?xt=urn:btih:%s"]`, strings.Repeat("z", 43))
}

func readerFor(value string) func() (io.ReadCloser, error) {
	return func() (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(value)), nil
	}
}

func TestAnalyzeReportsNoUsableLinksWithoutAborting(t *testing.T) {
	content := anomalyCSV(t,
		anomalyRow(anomalyRowOptions{id: "1", title: "first", code: "AAA-001", magnets: validMagnet(strings.Repeat("a", 40), "AAA-001")}),
		anomalyRow(anomalyRowOptions{id: "2", title: "broken", code: "AAA-002", magnets: brokenMagnet()}),
		anomalyRow(anomalyRowOptions{id: "3", title: "last", code: "AAA-003", magnets: validMagnet(strings.Repeat("b", 40), "AAA-003")}),
	)
	plan, err := Analyze(strings.NewReader(content))
	if err != nil {
		t.Fatalf("analysis aborted on a record-level anomaly: %v", err)
	}
	if plan.Stats.RowsTotal != 3 || plan.Stats.RowsAnalyzed != 3 {
		t.Fatalf("rows=%#v", plan.Stats)
	}
	if plan.Stats.LinksTotal != 2 || plan.Stats.MagnetLinks != 2 {
		t.Fatalf("links=%#v", plan.Stats)
	}
	if plan.Stats.Skipped["no_usable_links"] != 1 {
		t.Fatalf("no_usable_links=%d skipped=%v", plan.Stats.Skipped["no_usable_links"], plan.Stats.Skipped)
	}
	if len(plan.Stats.AnomalyRows) != 1 || plan.Stats.AnomalyRows[0] != 2 {
		t.Fatalf("anomaly rows=%v", plan.Stats.AnomalyRows)
	}
	if plan.Stats.ImportableRows != 3 {
		t.Fatalf("importable rows=%d", plan.Stats.ImportableRows)
	}
}

func TestAnalyzeAnomalySamplesAreBounded(t *testing.T) {
	// A scale fixture: 5,000 synthetic broken records must not produce 5,000
	// diagnostics, and it must be read as a stream rather than retained.
	rows := make([][]string, 0, 5000)
	for index := 1; index <= 5000; index++ {
		rows = append(rows, anomalyRow(anomalyRowOptions{
			id: fmt.Sprintf("%d", index), title: fmt.Sprintf("broken-%d", index),
			code: fmt.Sprintf("BAD-%05d", index), magnets: brokenMagnet(),
		}))
	}
	plan, err := Analyze(strings.NewReader(anomalyCSV(t, rows...)))
	if err != nil {
		t.Fatal(err)
	}
	if plan.Stats.RowsTotal != 5000 || plan.Stats.Skipped["no_usable_links"] != 5000 {
		t.Fatalf("stats=%#v", plan.Stats)
	}
	if len(plan.Stats.AnomalyRows) != domain.MaxImportAnomalySamples {
		t.Fatalf("anomaly sample length=%d want %d", len(plan.Stats.AnomalyRows), domain.MaxImportAnomalySamples)
	}
	if plan.Stats.AnomalyRows[0] != 1 {
		t.Fatalf("first anomaly row=%d want 1", plan.Stats.AnomalyRows[0])
	}
}

func TestImportKeepsSehuatangPostWithoutResources(t *testing.T) {
	content := anomalyCSV(t,
		anomalyRow(anomalyRowOptions{id: "1", title: "valid first", code: "AAA-001", magnets: validMagnet(strings.Repeat("a", 40), "AAA-001")}),
		anomalyRow(anomalyRowOptions{
			id: "2", title: "retained sehuatang post", code: "AAA-002", magnets: brokenMagnet(),
			url: "https://example.test/threads/2", content: "retained body", forumID: "103",
			images: `["https://img.test/2.jpg"]`, cover: "https://img.test/2.jpg",
		}),
		anomalyRow(anomalyRowOptions{id: "3", title: "valid last", code: "AAA-003", magnets: validMagnet(strings.Repeat("b", 40), "AAA-003")}),
	)
	st, _ := storetest.New(t)
	ctx := context.Background()
	result, err := Import(ctx, st, readerFor(content), Options{FileName: "anomaly.csv", BatchSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	if result.Stats.Skipped["no_usable_links"] != 1 {
		t.Fatalf("no_usable_links=%d", result.Stats.Skipped["no_usable_links"])
	}
	if result.Stats.ResourcesCreated != 2 || result.Stats.MoviesCreated != 2 {
		t.Fatalf("resources/movies=%#v", result.Stats)
	}
	if result.Stats.PostsCreated != 3 {
		t.Fatalf("posts=%d", result.Stats.PostsCreated)
	}

	post, err := st.ContentPostByExternalID(ctx, "sehuatang", "momo:2")
	if err != nil {
		t.Fatalf("retained post missing: %v", err)
	}
	if post.Title != "retained sehuatang post" || post.URL != "https://example.test/threads/2" ||
		post.ForumID != "103" || post.BodyText != "retained body" {
		t.Fatalf("retained post mappings=%#v", post)
	}
	if len(post.Images) != 1 || post.Images[0] != "https://img.test/2.jpg" ||
		post.Metadata["forum_name"] != "test-forum" ||
		post.Metadata["cover_url"] != "https://img.test/2.jpg" {
		t.Fatalf("retained post media/metadata=%#v %#v", post.Images, post.Metadata)
	}
	if !containsString(post.ParseWarnings, "no_usable_links") {
		t.Fatalf("retained post warnings=%v", post.ParseWarnings)
	}
	resources, err := st.ResourcesForPost(ctx, post.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(resources) != 0 {
		t.Fatalf("resource-less post gained resources: %#v", resources)
	}

	job, err := st.GetImportJob(ctx, result.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != "completed" || job.Stats.Skipped["no_usable_links"] != 1 {
		t.Fatalf("job=%#v", job)
	}
	if len(job.Stats.AnomalyRows) != 1 || job.Stats.AnomalyRows[0] != 2 {
		t.Fatalf("job anomaly rows=%v", job.Stats.AnomalyRows)
	}

	// A rerun keeps the retained post and its diagnostics without duplicating
	// resources or counting the anomaly twice.
	second, err := Import(ctx, st, readerFor(content), Options{FileName: "anomaly.csv", BatchSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	if second.Stats.ResourcesCreated != 0 || second.Stats.ResourcesSkipped != 2 ||
		second.Stats.Skipped["no_usable_links"] != 1 {
		t.Fatalf("second stats=%#v", second.Stats)
	}
	counts, err := st.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts.TableCounts["content_posts"] != 3 || counts.TableCounts["resources"] != 2 ||
		counts.TableCounts["movies"] != 2 {
		t.Fatalf("rerun table counts=%v", counts.TableCounts)
	}
}

func TestImportSkipsOtherSourceWithoutUsableLinks(t *testing.T) {
	content := anomalyCSV(t,
		anomalyRow(anomalyRowOptions{id: "1", title: "skip me", code: "SKIP-001", source: "agaghhh", magnets: brokenMagnet()}),
		anomalyRow(anomalyRowOptions{id: "2", title: "keep me", code: "KEEP-001", source: "agaghhh", magnets: validMagnet(strings.Repeat("c", 40), "KEEP-001")}),
	)
	st, _ := storetest.New(t)
	ctx := context.Background()
	result, err := Import(ctx, st, readerFor(content), Options{FileName: "skip.csv"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Stats.Skipped["no_usable_links"] != 1 || result.Stats.ResourcesCreated != 1 {
		t.Fatalf("stats=%#v", result.Stats)
	}
	if _, err := st.ContentPostByExternalID(ctx, "agaghhh", "momo:1"); err == nil {
		t.Fatal("other-source row without links was written")
	}
	job, err := st.GetImportJob(ctx, result.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(job.Stats.AnomalyRows) != 1 || job.Stats.AnomalyRows[0] != 1 {
		t.Fatalf("skipped row numbers=%v", job.Stats.AnomalyRows)
	}
}

func TestImportMixedValidAndInvalidLinksKeepsValidPart(t *testing.T) {
	magnets := fmt.Sprintf(`["magnet:?xt=urn:btih:%s","magnet:?xt=urn:btih:%s&dn=MIX-001"]`,
		strings.Repeat("z", 43), strings.Repeat("d", 40))
	content := anomalyCSV(t, anomalyRow(anomalyRowOptions{
		id: "1", title: "mixed", code: "MIX-001", magnets: magnets,
	}))
	st, _ := storetest.New(t)
	ctx := context.Background()
	result, err := Import(ctx, st, readerFor(content), Options{FileName: "mixed.csv"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Stats.Skipped["no_usable_links"] != 0 || result.Stats.ResourcesCreated != 1 {
		t.Fatalf("stats=%#v", result.Stats)
	}
	if result.Stats.Degraded["magnet_0_invalid"] != 1 {
		t.Fatalf("degraded=%#v", result.Stats.Degraded)
	}
}

func TestImportPreflightReportsAnomaliesWithoutWrites(t *testing.T) {
	content := anomalyCSV(t,
		anomalyRow(anomalyRowOptions{id: "1", title: "valid", code: "AAA-001", magnets: validMagnet(strings.Repeat("a", 40), "AAA-001")}),
		anomalyRow(anomalyRowOptions{id: "2", title: "broken", code: "AAA-002", magnets: brokenMagnet()}),
	)
	st, _ := storetest.New(t)
	ctx := context.Background()
	result, err := Import(ctx, st, readerFor(content), Options{FileName: "preflight.csv", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Stats.Skipped["no_usable_links"] != 1 || len(result.Stats.AnomalyRows) != 1 || result.Stats.AnomalyRows[0] != 2 {
		t.Fatalf("preflight stats=%#v", result.Stats)
	}
	if result.Notice != "" {
		t.Fatalf("unexpected notice=%q", result.Notice)
	}
	jobs, err := st.ListImportJobs(ctx, 10)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("preflight wrote jobs=%#v err=%v", jobs, err)
	}
	counts, err := st.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts.TableCounts["content_posts"] != 0 || counts.TableCounts["resources"] != 0 || counts.TableCounts["movies"] != 0 {
		t.Fatalf("preflight wrote pool data: %v", counts.TableCounts)
	}
}

func TestImportAllAnomaliesIsExplicitFailure(t *testing.T) {
	content := anomalyCSV(t,
		anomalyRow(anomalyRowOptions{id: "1", title: "bad one", source: "agaghhh", magnets: brokenMagnet()}),
		anomalyRow(anomalyRowOptions{id: "2", title: "bad two", source: "agaghhh", magnets: brokenMagnet()}),
	)
	dry, dryErr := Import(context.Background(), nil, readerFor(content), Options{DryRun: true})
	if dryErr != nil {
		t.Fatal(dryErr)
	}
	if dry.Notice == "" || !strings.Contains(dry.Notice, "没有可导入的记录") {
		t.Fatalf("dry-run notice=%q", dry.Notice)
	}
	if dry.Stats.Skipped["no_usable_links"] != 2 || len(dry.Stats.AnomalyRows) != 2 {
		t.Fatalf("dry-run stats=%#v", dry.Stats)
	}
	st, _ := storetest.New(t)
	ctx := context.Background()
	result, err := Import(ctx, st, readerFor(content), Options{FileName: "empty.csv"})
	if !errors.Is(err, ErrNoImportableRecords) {
		t.Fatalf("err=%v want ErrNoImportableRecords", err)
	}
	if result == nil || result.Stats.Skipped["no_usable_links"] != 2 {
		t.Fatalf("result=%#v", result)
	}
	jobs, listErr := st.ListImportJobs(ctx, 10)
	if listErr != nil || len(jobs) != 1 {
		t.Fatalf("jobs=%#v err=%v", jobs, listErr)
	}
	if jobs[0].Status != "failed" || jobs[0].Stats.Skipped["no_usable_links"] != 2 {
		t.Fatalf("failed job=%#v", jobs[0])
	}
	if len(jobs[0].Stats.AnomalyRows) != 2 || jobs[0].Stats.AnomalyRows[0] != 1 {
		t.Fatalf("failed job anomaly rows=%v", jobs[0].Stats.AnomalyRows)
	}
	counts, statsErr := st.Stats(ctx)
	if statsErr != nil {
		t.Fatal(statsErr)
	}
	if counts.TableCounts["content_posts"] != 0 || counts.TableCounts["resources"] != 0 {
		t.Fatalf("all-anomaly import wrote pool data: %v", counts.TableCounts)
	}
}

func TestEmptyCSVIsExplicit(t *testing.T) {
	content := anomalyCSV(t)
	dry, err := Import(context.Background(), nil, readerFor(content), Options{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if dry.Notice != "CSV 没有数据记录" {
		t.Fatalf("dry notice=%q", dry.Notice)
	}
	st, _ := storetest.New(t)
	_, err = Import(context.Background(), st, readerFor(content), Options{FileName: "empty.csv"})
	if !errors.Is(err, ErrNoImportableRecords) {
		t.Fatalf("err=%v", err)
	}
}

func TestImportAnomalyDoesNotOverwriteExistingResources(t *testing.T) {
	valid := anomalyCSV(t, anomalyRow(anomalyRowOptions{
		id: "1", title: "original", code: "AAA-001",
		url: "https://example.test/threads/1", magnets: validMagnet(strings.Repeat("e", 40), "AAA-001"),
	}))
	broken := anomalyCSV(t, anomalyRow(anomalyRowOptions{
		id: "1", title: "later broken copy", code: "AAA-001",
		url: "https://example.test/threads/1", magnets: brokenMagnet(),
	}))
	st, _ := storetest.New(t)
	ctx := context.Background()
	if _, err := Import(ctx, st, readerFor(valid), Options{FileName: "valid.csv"}); err != nil {
		t.Fatal(err)
	}
	post, err := st.ContentPostByExternalID(ctx, "sehuatang", "momo:1")
	if err != nil {
		t.Fatal(err)
	}
	before, err := st.ResourcesForPost(ctx, post.ID)
	if err != nil || len(before) != 1 {
		t.Fatalf("resources before=%#v err=%v", before, err)
	}
	second, err := Import(ctx, st, readerFor(broken), Options{FileName: "broken.csv"})
	if err != nil {
		t.Fatal(err)
	}
	if second.Stats.Skipped["no_usable_links"] != 1 || second.Stats.ResourcesCreated != 0 {
		t.Fatalf("second stats=%#v", second.Stats)
	}
	after, err := st.ResourcesForPost(ctx, post.ID)
	if err != nil || len(after) != 1 || after[0].ID != before[0].ID {
		t.Fatalf("existing resources damaged: before=%#v after=%#v err=%v", before, after, err)
	}
	counts, err := st.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts.TableCounts["resources"] != 1 || counts.TableCounts["movies"] != 1 {
		t.Fatalf("table counts=%v", counts.TableCounts)
	}
}

func TestImportSevereHeaderErrorStillFails(t *testing.T) {
	_, err := Import(context.Background(), nil, readerFor("id,title\n1,two\n"), Options{DryRun: true})
	if err == nil || errors.Is(err, ErrNoImportableRecords) {
		t.Fatalf("header error was masked: %v", err)
	}
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func sourceMetadata(t *testing.T, st *store.Store, id string) (string, string, string) {
	t.Helper()
	var kind, name, base string
	if err := st.DB().QueryRowContext(context.Background(), `
		SELECT kind, name, coalesce(base_url, '') FROM sources WHERE id=$1`, id).
		Scan(&kind, &name, &base); err != nil {
		t.Fatalf("source %s: %v", id, err)
	}
	return kind, name, base
}

func postJobID(t *testing.T, st *store.Store, postID string) string {
	t.Helper()
	var jobID sql.NullString
	if err := st.DB().QueryRowContext(context.Background(), `
		SELECT import_job_id FROM content_posts WHERE id=$1`, postID).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	if !jobID.Valid {
		return ""
	}
	return jobID.String
}

func TestRetainNoLinkPostRequiresPostIdentity(t *testing.T) {
	base := func() *Row {
		return &Row{ID: "1", Title: "untitled-1", SourceSite: "sehuatang", NoUsableLinks: true}
	}
	if retainNoLinkPost(base()) {
		t.Fatal("an id-and-source-only shell was treated as a retained post")
	}
	identifiable := map[string]func(*Row){
		"original title": func(row *Row) { row.TitleFromSource = true },
		"valid url":      func(row *Row) { row.URLValid = true },
		"body":           func(row *Row) { row.Content = "body" },
		"images":         func(row *Row) { row.Images = []string{"https://img.test/1.jpg"} },
		"cover":          func(row *Row) { row.CoverURL = "https://img.test/1.jpg" },
	}
	for name, mutate := range identifiable {
		row := base()
		mutate(row)
		if !retainNoLinkPost(row) {
			t.Fatalf("%s did not make the post identifiable", name)
		}
	}
	other := base()
	other.SourceSite = "agaghhh"
	other.TitleFromSource = true
	if retainNoLinkPost(other) {
		t.Fatal("another source's record was retained")
	}
	if !retainNoLinkPost(&Row{ID: "1", SourceSite: "sehuatang.cc", NoUsableLinks: true, Content: "body"}) {
		t.Fatal("a sehuatang host source was not retained")
	}
}

func TestImportEmptyShellNoLinkAnomalyIsNotImportable(t *testing.T) {
	content := anomalyCSV(t, anomalyRow(anomalyRowOptions{id: "1", magnets: brokenMagnet()}))
	dry, err := Import(context.Background(), nil, readerFor(content), Options{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if dry.Notice == "" || !strings.Contains(dry.Notice, "没有可导入的记录") {
		t.Fatalf("dry-run notice=%q", dry.Notice)
	}
	if dry.Stats.ImportableRows != 0 || dry.Stats.Skipped["no_usable_links"] != 1 ||
		len(dry.Stats.AnomalyRows) != 1 || dry.Stats.AnomalyRows[0] != 1 {
		t.Fatalf("dry-run stats=%#v", dry.Stats)
	}

	st, _ := storetest.New(t)
	ctx := context.Background()
	if _, err := Import(ctx, st, readerFor(content), Options{FileName: "shell.csv"}); !errors.Is(err, ErrNoImportableRecords) {
		t.Fatalf("err=%v want ErrNoImportableRecords", err)
	}
	if _, err := st.ContentPostByExternalID(ctx, "sehuatang", "momo:1"); err == nil {
		t.Fatal("an empty-shell record created a post")
	}
	sources, err := st.ListSources(ctx)
	if err != nil || len(sources) != 0 {
		t.Fatalf("an all-skipped file created sources=%v err=%v", sources, err)
	}
}

func TestImportPreservesExistingSourceMetadata(t *testing.T) {
	st, _ := storetest.New(t)
	ctx := context.Background()
	if err := st.EnsureSource(ctx, "sehuatang", "content", "custom sehuatang",
		"https://custom.example"); err != nil {
		t.Fatal(err)
	}
	content := anomalyCSV(t, anomalyRow(anomalyRowOptions{
		id: "1", title: "valid", code: "AAA-001",
		magnets: validMagnet(strings.Repeat("a", 40), "AAA-001"),
	}))
	if _, err := Import(ctx, st, readerFor(content), Options{FileName: "source.csv"}); err != nil {
		t.Fatal(err)
	}
	kind, name, base := sourceMetadata(t, st, "sehuatang")
	if kind != "content" || name != "custom sehuatang" || base != "https://custom.example" {
		t.Fatalf("existing source was rewritten: kind=%q name=%q base=%q", kind, name, base)
	}
}

func TestImportCreatesOnlyWritableSources(t *testing.T) {
	st, _ := storetest.New(t)
	ctx := context.Background()
	content := anomalyCSV(t,
		anomalyRow(anomalyRowOptions{
			id: "1", title: "keep", code: "KEEP-001", source: "goodsite",
			magnets: validMagnet(strings.Repeat("b", 40), "KEEP-001"),
		}),
		anomalyRow(anomalyRowOptions{
			id: "2", title: "skip", code: "SKIP-001", source: "badsite",
			magnets: brokenMagnet(),
		}),
	)
	result, err := Import(ctx, st, readerFor(content), Options{FileName: "sources.csv"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Stats.Skipped["no_usable_links"] != 1 {
		t.Fatalf("stats=%#v", result.Stats)
	}
	kind, name, base := sourceMetadata(t, st, "goodsite")
	if kind != "import" || name != "goodsite" || base != "" {
		t.Fatalf("new source metadata: kind=%q name=%q base=%q", kind, name, base)
	}
	var count int
	if err := st.DB().QueryRowContext(ctx,
		`SELECT count(*) FROM sources WHERE id='badsite'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("a bad-only source was created (%d rows)", count)
	}
}

func TestImportAllSkippedFileCreatesNoSources(t *testing.T) {
	st, _ := storetest.New(t)
	ctx := context.Background()
	content := anomalyCSV(t,
		anomalyRow(anomalyRowOptions{id: "1", title: "broken one", source: "skipsite", magnets: brokenMagnet()}),
		anomalyRow(anomalyRowOptions{id: "2", title: "broken two", source: "skipsite", magnets: brokenMagnet()}),
	)
	if _, err := Import(ctx, st, readerFor(content), Options{FileName: "skip.csv"}); !errors.Is(err, ErrNoImportableRecords) {
		t.Fatalf("err=%v want ErrNoImportableRecords", err)
	}
	sources, err := st.ListSources(ctx)
	if err != nil || len(sources) != 0 {
		t.Fatalf("an all-skipped file created sources=%v err=%v", sources, err)
	}
}

func TestImportNoLinkPostNeverOverwritesCompletePost(t *testing.T) {
	st, _ := storetest.New(t)
	ctx := context.Background()
	full := anomalyCSV(t, anomalyRow(anomalyRowOptions{
		id: "1", title: "complete title", code: "AAA-001", content: "complete body",
		url: "https://example.test/threads/1", images: `["https://img.test/1.jpg"]`,
		cover:   "https://img.test/1.jpg",
		magnets: validMagnet(strings.Repeat("a", 40), "AAA-001"),
	}))
	first, err := Import(ctx, st, readerFor(full), Options{FileName: "full.csv"})
	if err != nil {
		t.Fatal(err)
	}
	original, err := st.ContentPostByExternalID(ctx, "sehuatang", "momo:1")
	if err != nil {
		t.Fatal(err)
	}
	originalResources, err := st.ResourcesForPost(ctx, original.ID)
	if err != nil || len(originalResources) != 1 {
		t.Fatalf("original resources=%#v err=%v", originalResources, err)
	}
	if jobID := postJobID(t, st, original.ID); jobID != first.Job.ID {
		t.Fatalf("original job=%q want %q", jobID, first.Job.ID)
	}

	// A later record with the same external id carries different post fields and
	// a broken link; it is still retained, but it must only fill a missing post.
	changed := anomalyCSV(t,
		anomalyRow(anomalyRowOptions{
			id: "1", title: "changed title", content: "changed body",
			url: "https://example.test/threads/1-changed", magnets: brokenMagnet(),
		}),
		anomalyRow(anomalyRowOptions{
			id: "2", title: "new retained post",
			url: "https://example.test/threads/2", magnets: brokenMagnet(),
		}),
	)
	second, err := Import(ctx, st, readerFor(changed), Options{FileName: "changed.csv"})
	if err != nil {
		t.Fatal(err)
	}
	after, err := st.ContentPostByExternalID(ctx, "sehuatang", "momo:1")
	if err != nil {
		t.Fatal(err)
	}
	if after.Title != "complete title" || after.BodyText != "complete body" ||
		after.URL != "https://example.test/threads/1" {
		t.Fatalf("retained anomaly overwrote the post: %#v", after)
	}
	if len(after.Images) != 1 || after.Images[0] != "https://img.test/1.jpg" ||
		after.Metadata["cover_url"] != "https://img.test/1.jpg" {
		t.Fatalf("retained anomaly overwrote post media: %#v %#v", after.Images, after.Metadata)
	}
	if len(after.ParseWarnings) != 0 {
		t.Fatalf("retained anomaly added warnings to an existing post: %v", after.ParseWarnings)
	}
	afterResources, err := st.ResourcesForPost(ctx, after.ID)
	if err != nil || len(afterResources) != 1 || afterResources[0].ID != originalResources[0].ID {
		t.Fatalf("existing resources damaged: before=%#v after=%#v err=%v",
			originalResources, afterResources, err)
	}
	var resourceJob sql.NullString
	if err := st.DB().QueryRowContext(ctx,
		`SELECT import_job_id FROM resources WHERE id=$1`, originalResources[0].ID).
		Scan(&resourceJob); err != nil {
		t.Fatal(err)
	}
	if !resourceJob.Valid || resourceJob.String != first.Job.ID {
		t.Fatalf("existing resource job attribution=%q", resourceJob.String)
	}
	if jobID := postJobID(t, st, after.ID); jobID != first.Job.ID {
		t.Fatalf("existing post job attribution changed to %q", jobID)
	}

	newPost, err := st.ContentPostByExternalID(ctx, "sehuatang", "momo:2")
	if err != nil {
		t.Fatalf("new no-link post was not retained: %v", err)
	}
	if newPost.Title != "new retained post" || postJobID(t, st, newPost.ID) != second.Job.ID {
		t.Fatalf("new retained post=%#v job=%q", newPost, postJobID(t, st, newPost.ID))
	}
	if newResources, err := st.ResourcesForPost(ctx, newPost.ID); err != nil || len(newResources) != 0 {
		t.Fatalf("new retained post gained resources: %#v err=%v", newResources, err)
	}

	// Empty title/body/url fields must not erase the stored post either; the
	// record stays identifiable through its image.
	emptyFields := anomalyCSV(t, anomalyRow(anomalyRowOptions{
		id: "1", magnets: brokenMagnet(), images: `["https://img.test/1-new.jpg"]`,
	}))
	if _, err := Import(ctx, st, readerFor(emptyFields), Options{FileName: "empty-fields.csv"}); err != nil {
		t.Fatal(err)
	}
	final, err := st.ContentPostByExternalID(ctx, "sehuatang", "momo:1")
	if err != nil {
		t.Fatal(err)
	}
	if final.Title != "complete title" || final.BodyText != "complete body" ||
		final.URL != "https://example.test/threads/1" ||
		len(final.Images) != 1 || final.Images[0] != "https://img.test/1.jpg" ||
		postJobID(t, st, final.ID) != first.Job.ID {
		t.Fatalf("empty anomaly fields overwrote the post: %#v", final)
	}
}
