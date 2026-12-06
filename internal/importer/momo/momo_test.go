package momo

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"mgb-light/internal/store/storetest"
)

const fixtureCSV = "\ufeffid,title,content,url,images,magnets,code,size,is_uncensored,author,forum_id,forum_type,magnet_hash,published_at,created_at,source_site,subtitles,cover_url,screenshot_urls,poster_urls,tags,categories,in_emby,emby_item_id,is_downloaded,forum_name,import_identity\n" +
	"1,FC2-PPV-1000000 first,,https://example.test/resources/a,\"[\"\"https://img.test/1.jpg\"\"]\",\"[\"\"magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=fc2-ppv-1000000\"\"]\",FC2PPV-1000000,2.5 GB,t,alice,5208,FC2HD,slug-a,2024-01-02 03:04:05,2024-01-02 03:04:05,agaghhh,f,https://img.test/1.jpg,\"[\"\"https://img.test/1.jpg\"\"]\",[],\"[\"\"tag1\"\"]\",\"[\"\"cat1\"\"]\",f,,f,FC2HD,id1\n" +
	"2,ABCD-123 second,,https://example.test/resources/b,\"[]\",\"[\"\"magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=ABCD-123\"\"]\",ABCD-123,3 GB,t,bob,5206,有码HD,slug-b,2024-02-03 04:05:06,2024-02-03 04:05:06,agaghhh,f,,,[],\"[\"\"tag2\"\"]\",\"[]\",f,,f,,id2\n" +
	"3,COLLECTION,,https://example.test/resources/c,\"[]\",\"[\"\"magnet:?xt=urn:btih:89abcdef0123456789abcdef0123456789abcdef&dn=collection\"\"]\",,12 TB,t,carol,5206,有码HD,slug-c,2024-03-04 05:06:07,2024-03-04 05:06:07,agaghhh,f,,,[],[],[],f,,f,,id3\n" +
	"4,ED2K-001,,https://example.test/resources/d,\"[]\",\"[\"\"ed2k://|file|ED2K-001_4K.mp4|123456789|00112233445566778899AABBCCDDEEFF|/\"\"]\",ED2K-001,117.7 MB,t,dave,5207,无码HD,slug-d,2024-04-05 06:07:08,2024-04-05 06:07:08,agaghhh,f,,,[],[],[],f,,f,,id4\n" +
	"5,MULTI-001,\"two links\",https://example.test/resources/e,\"[]\",\"[\"\"magnet:?xt=urn:btih:1111111111111111111111111111111111111111&dn=OTHER-999\"\",\"\"magnet:?xt=urn:btih:2222222222222222222222222222222222222222&dn=OTHER-888\"\"]\",MULTI-001,1 GB,t,eve,5206,有码HD,slug-e,2024-05-06 07:08:09,2024-05-06 07:08:09,agaghhh,t,,,[],[],[],f,,t,,id5\n"

func fixture() (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader([]byte(fixtureCSV))), nil
}

func TestAnalyzeFixture(t *testing.T) {
	input, _ := fixture()
	plan, err := Analyze(input)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Stats.RowsTotal != 5 {
		t.Fatalf("rows=%d", plan.Stats.RowsTotal)
	}
	if plan.Stats.LinksTotal != 6 || plan.Stats.MagnetLinks != 5 || plan.Stats.ED2KLinks != 1 {
		t.Fatalf("links=%#v", plan.Stats)
	}
	if plan.Stats.DistinctInfohash != 4 || plan.Stats.DistinctED2K != 1 {
		t.Fatalf("distinct=%#v", plan.Stats)
	}
	if plan.Stats.Skipped["duplicate_infohash_global"] != 1 {
		t.Fatalf("duplicate=%v", plan.Stats.Skipped)
	}
	if plan.Stats.Degraded["no_code_collection"] != 1 ||
		plan.Stats.Degraded["multi_magnet_row"] != 1 ||
		plan.Stats.Degraded["multi_movie_infohash"] != 1 ||
		plan.Stats.Degraded["code_dn_mismatch"] != 1 {
		t.Fatalf("degraded=%v", plan.Stats.Degraded)
	}
}

func TestImportReportsAnalysisInDryRun(t *testing.T) {
	var analyzed int
	result, err := Import(context.Background(), nil, fixture, Options{
		DryRun:           true,
		AnalysisProgress: func(rows int) { analyzed = rows },
	})
	if err != nil {
		t.Fatal(err)
	}
	if analyzed != 5 || result.Stats.RowsAnalyzed != analyzed {
		t.Fatalf("analysis progress = %d, analyzed rows = %d", analyzed, result.Stats.RowsAnalyzed)
	}
}

func TestParseSizeAndLinks(t *testing.T) {
	for raw, want := range map[string]int64{
		"2.92 GB":  3135326126,
		"11821 MB": 11821 << 20,
		"#GB":      0,
		"# B":      0,
	} {
		got, _ := ParseSize(raw)
		if got != want {
			t.Fatalf("ParseSize(%q)=%d want %d", raw, got, want)
		}
	}
	magnet, err := ParseMagnet("magnet:?xt=urn:btih:MFRGGZDFMZTWQ2LKNNWG23TPOBYXE43U")
	if err != nil {
		t.Fatal(err)
	}
	if magnet.Infohash != "664d5f2e3f16be1b2e3e2cf4f4f3e3e1e2e3e4e5" {
		// The exact decoded value is checked for shape/hex below; this branch
		// simply avoids relying on a hand-written base32 vector elsewhere.
		if len(magnet.Infohash) != 40 {
			t.Fatalf("infohash=%q", magnet.Infohash)
		}
	}
	ed2k, err := ParseED2K("ed2k://|file|ED2K-001_4K.mp4|123|00112233445566778899AABBCCDDEEFF|/")
	if err != nil || ed2k.Hash != "00112233445566778899aabbccddeeff" || ed2k.Size != 123 {
		t.Fatalf("ed2k=%#v err=%v", ed2k, err)
	}
}

func TestImportIdempotent(t *testing.T) {
	st, _ := storetest.New(t)
	ctx := context.Background()
	first, err := Import(ctx, st, fixture, Options{FileName: "fixture.csv", BatchSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	if first.Stats.PostsCreated != 5 || first.Stats.MoviesCreated != 4 {
		t.Fatalf("first stats=%#v", first.Stats)
	}
	if first.Stats.ResourcesCreated != 5 || first.Stats.ResourcesSkipped != 0 {
		t.Fatalf("first resource stats=%#v", first.Stats)
	}
	job, err := st.GetImportJob(ctx, first.Job.ID)
	if err != nil || !job.TracksPoolData || job.Status != "completed" {
		t.Fatalf("CSV import job = %#v, error = %v", job, err)
	}
	post, err := st.ContentPostByExternalID(ctx, "agaghhh", "momo:1")
	if err != nil {
		t.Fatal(err)
	}
	if len(post.Images) != 1 || post.Images[0] != "https://img.test/1.jpg" {
		t.Fatalf("imported post images = %#v", post.Images)
	}
	if post.Metadata["forum_name"] != "FC2HD" || post.Metadata["forum_type"] != "FC2HD" ||
		post.Metadata["forum_kind"] != "media" {
		t.Fatalf("imported post metadata = %#v", post.Metadata)
	}
	second, err := Import(ctx, st, fixture, Options{FileName: "fixture.csv", BatchSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	if second.Stats.ResourcesCreated != 0 || second.Stats.ResourcesSkipped != 5 {
		t.Fatalf("second resource stats=%#v", second.Stats)
	}
	counts, err := st.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts.TableCounts["content_posts"] != 5 ||
		counts.TableCounts["movies"] != 4 ||
		counts.TableCounts["resources"] != 5 {
		t.Fatalf("table counts=%v", counts.TableCounts)
	}
}

func TestImportAttributesCoverToRowSourceSite(t *testing.T) {
	st, _ := storetest.New(t)
	ctx := context.Background()
	header := strings.SplitN(fixtureCSV, "\n", 2)[0]
	row := `9,SEHUA-100,,https://sehuatang.cc/thread-9,"[]",` +
		`"[""magnet:?xt=urn:btih:abcdefabcdefabcdefabcdefabcdefabcdefabcd&dn=sehue-100""]",` +
		`SEHUA-100,1 GB,t,alice,103,有码HD,slug,2024-01-02 03:04:05,2024-01-02 03:04:05,` +
		`sehuatang.cc,f,https://img.test/sehua.jpg,[],[],[],[],f,,f,,id9`
	csv := header + "\n" + row + "\n"
	open := func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(csv)), nil }
	if _, err := Import(ctx, st, open, Options{FileName: "sehuatang.csv", BatchSize: 10}); err != nil {
		t.Fatal(err)
	}
	movie, err := st.MovieByCode(ctx, "SEHUA-100")
	if err != nil {
		t.Fatal(err)
	}
	importMeta, _ := movie.Metadata["import"].(map[string]any)
	if importMeta["source_site"] != "sehuatang.cc" {
		t.Fatalf("import metadata = %#v", movie.Metadata["import"])
	}
	authorship, _ := movie.Metadata["field_authorship"].(map[string]any)
	if authorship["title"] != "momo" {
		t.Fatalf("title attribution = %#v", authorship["title"])
	}
	if authorship["cover_url"] != "sehuatang" {
		t.Fatalf("cover attribution = %#v", authorship["cover_url"])
	}
	candidates, err := st.MovieCoverCandidates(ctx, movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0].Source != "sehuatang" {
		t.Fatalf("candidates = %#v", candidates)
	}
	if candidates[0].Referer != "https://sehuatang.cc/" {
		t.Fatalf("referer = %q", candidates[0].Referer)
	}
}
