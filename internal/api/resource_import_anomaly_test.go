package api_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// anomalyImportHeader mirrors the real unified CSV column order.
var anomalyImportHeader = []string{
	"id", "title", "content", "url", "images", "magnets", "code", "size",
	"is_uncensored", "author", "forum_id", "forum_type", "magnet_hash",
	"published_at", "created_at", "source_site", "subtitles", "cover_url",
	"screenshot_urls", "poster_urls", "tags", "categories", "in_emby",
	"emby_item_id", "is_downloaded", "forum_name", "import_identity",
}

func anomalyImportRow(id, title, code, source, magnets string) []string {
	return []string{
		id, title, "", "https://example.test/threads/" + id, "[]", magnets, code,
		"1 GB", "f", "author", "103", "test-type", "", "2024-01-02 03:04:05",
		"2024-01-02 03:04:05", source, "f", "", "[]", "[]", "[]", "[]", "f", "",
		"f", "test-forum", "id-" + id,
	}
}

func anomalyImportCSV(t *testing.T) []byte {
	t.Helper()
	var buffer bytes.Buffer
	buffer.WriteString("\ufeff")
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(anomalyImportHeader); err != nil {
		t.Fatal(err)
	}
	rows := [][]string{
		anomalyImportRow("1", "valid sehuatang", "AAA-001", "sehuatang",
			fmt.Sprintf(`["magnet:?xt=urn:btih:%s&dn=AAA-001"]`, strings.Repeat("a", 40))),
		anomalyImportRow("2", "broken sehuatang", "AAA-002", "sehuatang",
			fmt.Sprintf(`["magnet:?xt=urn:btih:%s"]`, strings.Repeat("z", 43))),
		anomalyImportRow("3", "broken x1080", "AAA-003", "agaghhh",
			fmt.Sprintf(`["magnet:?xt=urn:btih:%s"]`, strings.Repeat("y", 43))),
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
	return buffer.Bytes()
}

func TestResourceImportCSVPreflightReportsAnomaliesWithoutWrites(t *testing.T) {
	env := newEnvironment(t, nil)
	status, body := env.multipartUpload(t, "/api/resources/import/upload", "library.csv",
		anomalyImportCSV(t), map[string]string{"dry_run": "1"})
	if status != http.StatusAccepted {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	operation, _ := body["operation"].(map[string]any)
	id, _ := operation["id"].(string)
	if id == "" {
		t.Fatalf("missing operation: %#v", body)
	}
	waitTaskDone(t, env, id)

	status, task, _ := env.request(t, http.MethodGet, "/api/tasks/"+id, nil, "")
	if status != http.StatusOK || task["state"] != "succeeded" {
		t.Fatalf("task=%#v", task)
	}
	result, _ := task["result"].(map[string]any)
	stats, _ := result["stats"].(map[string]any)
	skipped, _ := stats["skipped"].(map[string]any)
	if skipped["no_usable_links"] != float64(2) {
		t.Fatalf("preflight stats=%#v", stats)
	}
	rows, _ := stats["anomaly_rows"].([]any)
	if len(rows) != 2 || rows[0] != float64(2) || rows[1] != float64(3) {
		t.Fatalf("preflight anomaly rows=%#v", stats["anomaly_rows"])
	}

	jobs, err := env.app.Store.ListImportJobs(context.Background(), 10)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("preflight wrote jobs=%#v err=%v", jobs, err)
	}
	if counts := importedPoolCounts(t, env); counts["content_posts"] != 0 ||
		counts["movies"] != 0 || counts["resources"] != 0 {
		t.Fatalf("preflight wrote pool data: %v", counts)
	}
}

func TestResourceImportCSVKeepsSehuatangPostAndSkipsOtherSources(t *testing.T) {
	env := newEnvironment(t, nil)
	status, body := env.multipartUpload(t, "/api/resources/import/upload", "library.csv",
		anomalyImportCSV(t), nil)
	if status != http.StatusAccepted {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	operation, _ := body["operation"].(map[string]any)
	id, _ := operation["id"].(string)
	waitTaskDone(t, env, id)

	ctx := context.Background()
	jobs, err := env.app.Store.ListImportJobs(ctx, 10)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs=%#v err=%v", jobs, err)
	}
	job := jobs[0]
	if job.Status != "completed" || job.Stats.Skipped["no_usable_links"] != 2 ||
		job.Stats.ResourcesCreated != 1 || job.Stats.PostsCreated != 2 ||
		job.Stats.MoviesCreated != 1 {
		t.Fatalf("job=%#v", job)
	}
	if len(job.Stats.AnomalyRows) != 2 || job.Stats.AnomalyRows[0] != 2 || job.Stats.AnomalyRows[1] != 3 {
		t.Fatalf("job anomaly rows=%v", job.Stats.AnomalyRows)
	}

	post, err := env.app.Store.ContentPostByExternalID(ctx, "sehuatang", "momo:2")
	if err != nil {
		t.Fatalf("retained sehuatang post missing: %v", err)
	}
	if post.Title != "broken sehuatang" || post.URL != "https://example.test/threads/2" ||
		post.ForumID != "103" {
		t.Fatalf("retained post=%#v", post)
	}
	resources, err := env.app.Store.ResourcesForPost(ctx, post.ID)
	if err != nil || len(resources) != 0 {
		t.Fatalf("retained post resources=%#v err=%v", resources, err)
	}
	if _, err := env.app.Store.ContentPostByExternalID(ctx, "agaghhh", "momo:3"); err == nil {
		t.Fatal("other-source row without usable links was written")
	}
	if counts := importedPoolCounts(t, env); counts["content_posts"] != 2 ||
		counts["movies"] != 1 || counts["resources"] != 1 {
		t.Fatalf("pool counts=%v", counts)
	}
}
