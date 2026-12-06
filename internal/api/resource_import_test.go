package api_test

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mgb-light/internal/domain"
	"mgb-light/internal/exchange"
)

// resourceImportFixtureCSV mirrors the importer fixture: five rows, five
// unique resources across three forums. Re-importing it creates no resources.
const resourceImportFixtureCSV = "\ufeffid,title,content,url,images,magnets,code,size,is_uncensored,author,forum_id,forum_type,magnet_hash,published_at,created_at,source_site,subtitles,cover_url,screenshot_urls,poster_urls,tags,categories,in_emby,emby_item_id,is_downloaded,forum_name,import_identity\n" +
	"1,FC2-PPV-1000000 first,,https://example.test/resources/a,\"[\"\"https://img.test/1.jpg\"\"]\",\"[\"\"magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=fc2-ppv-1000000\"\"]\",FC2PPV-1000000,2.5 GB,t,alice,5208,FC2HD,slug-a,2024-01-02 03:04:05,2024-01-02 03:04:05,agaghhh,f,https://img.test/1.jpg,\"[\"\"https://img.test/1.jpg\"\"]\",[],\"[\"\"tag1\"\"]\",\"[\"\"cat1\"\"]\",f,,f,FC2HD,id1\n" +
	"2,ABCD-123 second,,https://example.test/resources/b,\"[]\",\"[\"\"magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=ABCD-123\"\"]\",ABCD-123,3 GB,t,bob,5206,有码HD,slug-b,2024-02-03 04:05:06,2024-02-03 04:05:06,agaghhh,f,,,[],\"[\"\"tag2\"\"]\",\"[]\",f,,f,,id2\n" +
	"3,COLLECTION,,https://example.test/resources/c,\"[]\",\"[\"\"magnet:?xt=urn:btih:89abcdef0123456789abcdef0123456789abcdef&dn=collection\"\"]\",,12 TB,t,carol,5206,有码HD,slug-c,2024-03-04 05:06:07,2024-03-04 05:06:07,agaghhh,f,,,[],[],[],f,,f,,id3\n" +
	"4,ED2K-001,,https://example.test/resources/d,\"[]\",\"[\"\"ed2k://|file|ED2K-001_4K.mp4|123456789|00112233445566778899AABBCCDDEEFF|/\"\"]\",ED2K-001,117.7 MB,t,dave,5207,无码HD,slug-d,2024-04-05 06:07:08,2024-04-05 06:07:08,agaghhh,f,,,[],[],[],f,,f,,id4\n" +
	"5,MULTI-001,\"two links\",https://example.test/resources/e,\"[]\",\"[\"\"magnet:?xt=urn:btih:1111111111111111111111111111111111111111&dn=OTHER-999\"\",\"\"magnet:?xt=urn:btih:2222222222222222222222222222222222222222&dn=OTHER-888\"\"]\",MULTI-001,1 GB,t,eve,5206,有码HD,slug-e,2024-05-06 07:08:09,2024-05-06 07:08:09,agaghhh,t,,,[],[],[],f,,t,,id5\n"

func resourceImportDir(env *testEnvironment) string {
	return filepath.Join(env.config.App.DataDir, "imports")
}

func assertNoLeftoverImports(t *testing.T, env *testEnvironment) {
	t.Helper()
	entries, err := os.ReadDir(resourceImportDir(env))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("resource upload left temporary files behind: %v", entries)
	}
}

func importedPoolCounts(t *testing.T, env *testEnvironment) map[string]int64 {
	t.Helper()
	stats, err := env.app.Store.Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return stats.TableCounts
}

func TestResourceImportCSVPreflightDoesNotWrite(t *testing.T) {
	env := newEnvironment(t, nil)
	status, body := env.multipartUpload(t, "/api/resources/import/upload", "library.csv",
		[]byte(resourceImportFixtureCSV), map[string]string{"dry_run": "1"})
	if status != http.StatusAccepted {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	if body["kind"] != "csv" || body["dry_run"] != true {
		t.Fatalf("response=%#v", body)
	}
	stored, _ := body["stored_as"].(string)
	if !strings.HasPrefix(stored, resourceImportDir(env)) {
		t.Fatalf("upload was not staged on the data volume: %q", stored)
	}
	operation, _ := body["operation"].(map[string]any)
	id, _ := operation["id"].(string)
	if id == "" {
		t.Fatalf("missing operation: %#v", body)
	}
	waitTaskDone(t, env, id)
	waitGone(t, stored)

	jobs, err := env.app.Store.ListImportJobs(context.Background(), 10)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("preflight wrote import jobs: %#v err=%v", jobs, err)
	}
	counts := importedPoolCounts(t, env)
	if counts["content_posts"] != 0 || counts["movies"] != 0 || counts["resources"] != 0 {
		t.Fatalf("preflight wrote pool data: %v", counts)
	}
}

func TestResourceImportCSVImportsAndSkipsDuplicates(t *testing.T) {
	env := newEnvironment(t, nil)
	status, body := env.multipartUpload(t, "/api/resources/import/upload", "library.csv",
		[]byte(resourceImportFixtureCSV), nil)
	if status != http.StatusAccepted {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	stored, _ := body["stored_as"].(string)
	operation, _ := body["operation"].(map[string]any)
	id, _ := operation["id"].(string)
	waitTaskDone(t, env, id)
	waitGone(t, stored)

	ctx := context.Background()
	jobs, err := env.app.Store.ListImportJobs(ctx, 10)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("first import jobs=%#v err=%v", jobs, err)
	}
	if jobs[0].Status != "completed" || jobs[0].Stats.ResourcesCreated != 5 {
		t.Fatalf("first import job=%#v", jobs[0])
	}

	status, body = env.multipartUpload(t, "/api/resources/import/upload", "library.csv",
		[]byte(resourceImportFixtureCSV), nil)
	if status != http.StatusAccepted {
		t.Fatalf("duplicate status=%d body=%#v", status, body)
	}
	duplicateStored, _ := body["stored_as"].(string)
	duplicateOperation, _ := body["operation"].(map[string]any)
	duplicateID, _ := duplicateOperation["id"].(string)
	waitTaskDone(t, env, duplicateID)
	waitGone(t, duplicateStored)

	jobs, err = env.app.Store.ListImportJobs(ctx, 10)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("after duplicate import jobs=%#v err=%v", jobs, err)
	}
	created, skipped := 0, 0
	for _, job := range jobs {
		created += job.Stats.ResourcesCreated
		skipped += job.Stats.ResourcesSkipped
	}
	if created != 5 || skipped != 5 {
		t.Fatalf("duplicate import jobs=%#v", jobs)
	}
	counts := importedPoolCounts(t, env)
	if counts["content_posts"] != 5 || counts["resources"] != 5 {
		t.Fatalf("duplicate import changed pool counts: %v", counts)
	}
	assertNoLeftoverImports(t, env)
}

func mixedSourceBundle() *domain.ExchangeBundle {
	return &domain.ExchangeBundle{
		Format: domain.ExchangeFormat,
		Posts: []domain.ExchangePost{
			{ID: "mixed_sehuatang", SourceID: "sehuatang", ExternalID: "mixed-1", ForumID: "103", Title: "Mixed sehuatang"},
			{ID: "mixed_x1080", SourceID: "agaghhh", ExternalID: "mixed-2", ForumID: "5208", Title: "Mixed x1080"},
		},
		Resources: []domain.ExchangeResource{
			{
				Resource: domain.Resource{
					SourceID: "sehuatang", PostID: "mixed_sehuatang", AssetType: "magnet",
					Infohash: strings.Repeat("a", 40),
				},
				URI: "magnet:?xt=urn:btih:" + strings.Repeat("a", 40),
			},
			{
				Resource: domain.Resource{
					SourceID: "agaghhh", PostID: "mixed_x1080", AssetType: "magnet",
					Infohash: strings.Repeat("c", 40),
				},
				URI: "magnet:?xt=urn:btih:" + strings.Repeat("c", 40),
			},
		},
	}
}

func TestResourceImportZIPMixedSourcesPreflightThenImport(t *testing.T) {
	env := newEnvironment(t, nil)
	var archive bytes.Buffer
	if err := exchange.EncodeArchive(&archive, mixedSourceBundle(), nil); err != nil {
		t.Fatal(err)
	}
	status, body := env.multipartUpload(t, "/api/resources/import/upload", "mixed.zip",
		archive.Bytes(), map[string]string{"dry_run": "1"})
	if status != http.StatusOK {
		t.Fatalf("preflight status=%d body=%#v", status, body)
	}
	if body["kind"] != "zip" || body["dry_run"] != true {
		t.Fatalf("preflight response=%#v", body)
	}
	stats, _ := body["stats"].(map[string]any)
	if stats["posts_updated"] != float64(2) || stats["resources_created"] != float64(2) {
		t.Fatalf("preflight stats=%#v", stats)
	}
	if counts := importedPoolCounts(t, env); counts["content_posts"] != 0 || counts["resources"] != 0 {
		t.Fatalf("zip preflight wrote pool data: %v", counts)
	}
	assertNoLeftoverImports(t, env)

	status, body = env.multipartUpload(t, "/api/resources/import/upload", "mixed.zip", archive.Bytes(), nil)
	if status != http.StatusOK || body["dry_run"] != false {
		t.Fatalf("import status=%d body=%#v", status, body)
	}
	stats, _ = body["stats"].(map[string]any)
	if stats["posts_created"] != float64(2) || stats["resources_created"] != float64(2) {
		t.Fatalf("import stats=%#v", stats)
	}
	ctx := context.Background()
	if _, err := env.app.Store.ContentPostByExternalID(ctx, "sehuatang", "mixed-1"); err != nil {
		t.Fatalf("sehuatang post missing: %v", err)
	}
	if _, err := env.app.Store.ContentPostByExternalID(ctx, "agaghhh", "mixed-2"); err != nil {
		t.Fatalf("x1080 post missing: %v", err)
	}
	assertNoLeftoverImports(t, env)
}

func TestResourceImportJSONBundle(t *testing.T) {
	env := newEnvironment(t, nil)
	var encoded bytes.Buffer
	if err := exchange.Encode(&encoded, mixedSourceBundle()); err != nil {
		t.Fatal(err)
	}
	status, body := env.multipartUpload(t, "/api/resources/import/upload", "bundle.json",
		encoded.Bytes(), map[string]string{"dry_run": "true"})
	if status != http.StatusOK || body["kind"] != "json" {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	stats, _ := body["stats"].(map[string]any)
	if stats["posts_updated"] != float64(2) || stats["resources_created"] != float64(2) {
		t.Fatalf("json preflight stats=%#v", stats)
	}
	if counts := importedPoolCounts(t, env); counts["content_posts"] != 0 {
		t.Fatalf("json preflight wrote pool data: %v", counts)
	}
	assertNoLeftoverImports(t, env)
}

func TestResourceImportRejectsUnknownFormatsWithoutWrites(t *testing.T) {
	cases := []struct {
		name     string
		filename string
		data     []byte
	}{
		{"unsupported extension", "library.txt", []byte("id,title\n1,two\n")},
		{"unknown csv header", "broken.csv", []byte("hello,world\n1,2\n")},
		{"corrupt json", "broken.json", []byte(`{"format":"mgb-light.resource-exchange/v1"`)},
		{"corrupt zip", "broken.zip", append([]byte("PK\x03\x04"), []byte("not really a zip")...)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newEnvironment(t, nil)
			status, body := env.multipartUpload(t, "/api/resources/import/upload", tc.filename, tc.data, nil)
			if status != http.StatusUnprocessableEntity {
				t.Fatalf("status=%d body=%#v", status, body)
			}
			jobs, err := env.app.Store.ListImportJobs(context.Background(), 10)
			if err != nil || len(jobs) != 0 {
				t.Fatalf("rejected upload wrote import jobs: %#v err=%v", jobs, err)
			}
			if counts := importedPoolCounts(t, env); counts["content_posts"] != 0 || counts["resources"] != 0 {
				t.Fatalf("rejected upload wrote pool data: %v", counts)
			}
			assertNoLeftoverImports(t, env)
		})
	}
}
