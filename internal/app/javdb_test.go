package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/discovery/javdbguard"
	"mgb-light/internal/domain"
	"mgb-light/internal/integrations"
	"mgb-light/internal/store/storetest"
	"mgb-light/internal/testqb"
)

func TestJavDBAPIClientIsReused(t *testing.T) {
	application := &App{Config: config.Defaults()}
	application.Config.JavDB.AppBaseURL = "https://javdb.example/api"
	first := application.JavDBAPIClient()
	second := application.JavDBAPIClient()
	if first == nil || first != second {
		t.Fatal("JavDB App client was rebuilt, discarding the JWT cache")
	}
	var wait sync.WaitGroup
	clients := make([]any, 8)
	for index := 0; index < len(clients); index++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			clients[index] = application.JavDBAPIClient()
		}(index)
	}
	wait.Wait()
	for _, client := range clients {
		if client != first {
			t.Fatal("concurrent access returned a different client instance")
		}
	}
}

func newJavDBTestApp(t *testing.T) (*App, *time.Time, *sync.Mutex) {
	t.Helper()
	t.Setenv("MGB_MASTER_KEY", "app-javdb-test-master-key")
	cfg := config.Defaults()
	cfg.App.DataDir = t.TempDir()
	cfg.Database.URL = storetest.DSN(t)
	cfg.Proxy.Enabled = false
	cfg.Proxy.DefaultURL = ""
	for name, src := range cfg.Sources {
		src.MinInterval = 0
		cfg.Sources[name] = src
	}
	application, err := New(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Close() })
	if err := application.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Fixture image servers listen on loopback, so the public-address guard is
	// explicitly relaxed for this test application only.
	application.CoverProxy.AllowPrivate = true
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	application.JavDBGuard().SetClockForTesting(
		func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		},
		func(_ context.Context, d time.Duration) error {
			clockMu.Lock()
			now = now.Add(d)
			clockMu.Unlock()
			return nil
		},
		func(time.Duration) time.Duration { return 0 },
	)
	return application, &now, &clockMu
}

func testJPEGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: 60, G: 120, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestJavDBDisabledByDefaultBlocksRequests(t *testing.T) {
	application, _, _ := newJavDBTestApp(t)
	ctx := context.Background()
	if _, err := application.SearchJavDBAuxiliary(ctx, "SSIS-001", 10); !errors.Is(err, ErrJavDBDisabled) {
		t.Fatalf("SearchJavDBAuxiliary err = %v, want ErrJavDBDisabled", err)
	}
	if _, err := application.EnrichMovieFromJavDB(ctx, "SSIS-001"); !errors.Is(err, ErrJavDBDisabled) && !errors.Is(err, ErrJavDBMetadataDisabled) {
		t.Fatalf("EnrichMovieFromJavDB err = %v", err)
	}
	if _, err := application.JavDBMovieMagnets(ctx, "SSIS-001"); !errors.Is(err, ErrJavDBDisabled) {
		t.Fatalf("JavDBMovieMagnets err = %v", err)
	}
	if _, err := application.StartJavDBRankingSync("censored_daily", 1); !errors.Is(err, ErrJavDBDisabled) {
		t.Fatalf("StartJavDBRankingSync err = %v", err)
	}
}

func TestJavDBFillOnlyMergeEnrichMagnetsDeliverAndRanking(t *testing.T) {
	var detailCalls, searchCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/search"):
			searchCalls.Add(1)
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><div class="movie-list"><div class="item">
<a href="/v/jdb1" title="SSIS-001 JavDB Title"><div class="video-title">SSIS-001 JavDB Title</div>
<div class="meta">2026-01-05</div><img data-src="https://javdb.test/cover-search.jpg"></a>
</div></div></html>`))
		case r.URL.Path == "/v/jdb1":
			detailCalls.Add(1)
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><h2 class="title"><strong class="current-title">SSIS-001 JavDB Title</strong></h2>
<div class="column-video-cover"><img src="https://javdb.test/cover-detail.jpg"></div>
<div class="movie-panel-info">
<div class="panel-block"><strong>Released Date:</strong><span class="value">2026-01-05</span></div>
<div class="panel-block"><strong>Maker:</strong><span class="value">JavDB Maker</span></div>
<div class="panel-block"><strong>Series:</strong><span class="value">JavDB Series</span></div>
<div class="panel-block"><strong>Rating:</strong><span class="value">4.8 (320)</span></div>
<div class="panel-block"><strong>Actor(s):</strong><span class="value"><a>Actor A</a></span></div>
</div>
<div class="movie-tags"><a>TagX</a></div>
<div class="movie-description">JavDB Description</div>
<div id="magnets-content"><div class="item">
  <div class="magnet-name"><a href="magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=SSIS-001">
    <span class="name">SSIS-001-C.mp4</span>
    <span class="meta">5.20GB, 1個文件</span>
    <div class="tags"><span class="tag">高清</span><span class="tag">字幕</span></div>
  </a></div>
  <span class="time">2026-01-06</span>
</div></div></html>`))
		case strings.HasPrefix(r.URL.Path, "/rankings/movies"):
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><div class="movie-list"><div class="item">
<a href="/v/jdb1" title="SSIS-001 JavDB Rank Title"><div class="video-title">SSIS-001 JavDB Rank Title</div>
<div class="score"><span class="value">4.7分, 由99人評價</span></div>
<div class="meta">2026-01-05</div><img data-src="https://javdb.test/rank-cover.jpg"></a>
</div></div></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	qb := testqb.New()
	defer qb.Close()

	application, now, clockMu := newJavDBTestApp(t)
	ctx := context.Background()
	enabled, ranking := true, true
	if _, err := application.Integrations.Update(ctx, integrations.Update{
		JavDBEnabled:    &enabled,
		JavDBRanking:    &ranking,
		JavDBBaseURL:    server.URL,
		JavDBCookie:     "session=ok",
		QBittorrentURL:  qb.URL,
		QBittorrentUser: qb.Username,
		QBittorrentPass: qb.Password,
	}); err != nil {
		t.Fatal(err)
	}
	application.ResetJavDBRuntime(true)

	// Seed an AVFan primary movie with title and cover already set, but missing
	// description, series, performers, tags.
	primary := domain.Movie{
		SourceID:       "avfan",
		NormalizedCode: "SSIS-001",
		Title:          "AVFan Primary Title",
		CoverURL:       "https://avfan.test/primary-cover.jpg",
		Maker:          "AVFan Maker",
	}
	if err := application.Store.UpsertMovie(ctx, &primary); err != nil {
		t.Fatal(err)
	}

	// Top250 must require login if neither cookie nor App API credentials exist;
	// here cookie is set, but let's verify non-login check in a dedicated subtest too.
	enriched, err := application.EnrichMovieFromJavDB(ctx, primary.ID)
	if err != nil {
		t.Fatal(err)
	}
	if enriched.Movie.Title != "AVFan Primary Title" || enriched.Movie.CoverURL != "https://avfan.test/primary-cover.jpg" || enriched.Movie.Maker != "AVFan Maker" {
		t.Fatalf("JavDB overwrote AVFan primary fields: %#v", enriched.Movie)
	}
	if enriched.Movie.Description != "JavDB Description" || enriched.Movie.Series != "JavDB Series" || len(enriched.Movie.Performers) != 1 || len(enriched.Movie.Tags) != 1 {
		t.Fatalf("JavDB did not fill empty metadata fields: %#v", enriched.Movie)
	}

	// Because Enrich saved external_refs(javdb -> jdb1), JavDBMovieMagnets must NOT
	// issue another search request!
	prevSearchCalls := searchCalls.Load()
	clockMu.Lock()
	*now = now.Add(2 * time.Minute)
	clockMu.Unlock()
	magnetsRes, err := application.JavDBMovieMagnets(ctx, primary.ID)
	if err != nil {
		t.Fatal(err)
	}
	if searchCalls.Load() != prevSearchCalls {
		t.Fatalf("JavDBMovieMagnets issued redundant search: before=%d after=%d", prevSearchCalls, searchCalls.Load())
	}
	if len(magnetsRes.Magnets) != 1 || magnetsRes.Magnets[0].AlreadyInPool || !magnetsRes.Magnets[0].HD || !magnetsRes.Magnets[0].Subtitle {
		t.Fatalf("unexpected magnets result: %#v", magnetsRes)
	}
	// Supplemental lookup must NOT write to resources table until user delivers!
	localRes, err := application.Store.ResourcesForMovie(ctx, primary.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(localRes) != 0 {
		t.Fatalf("lookup polluted local resources: %#v", localRes)
	}

	// Deliver only the selected magnet.
	delivRes, err := application.DeliverJavDBMagnet(ctx, primary.ID, JavDBDeliverRequest{
		URI:         magnetsRes.Magnets[0].URI,
		Name:        magnetsRes.Magnets[0].Name,
		SizeBytes:   magnetsRes.Magnets[0].SizeBytes,
		HD:          true,
		Subtitle:    true,
		PublishedAt: magnetsRes.Magnets[0].PublishedAt,
		Target:      "qbittorrent",
	})
	if err != nil {
		t.Fatal(err)
	}
	rawDeliv, _ := json.Marshal(delivRes)
	if !strings.Contains(string(rawDeliv), `"added":true`) {
		t.Fatalf("unexpected delivery result: %s", rawDeliv)
	}
	// Cached magnets lookup now reflects AlreadyInPool=true.
	magnetsAgain, err := application.JavDBMovieMagnets(ctx, primary.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !magnetsAgain.Cached || !magnetsAgain.Magnets[0].AlreadyInPool {
		t.Fatalf("expected cached magnet marked AlreadyInPool=true: %#v", magnetsAgain)
	}

	// Sync JavDB ranking (manual only, no per-movie detail requests) and confirm
	// AVFan primary fields on SSIS-001 are still intact.
	clockMu.Lock()
	*now = now.Add(2 * time.Minute)
	clockMu.Unlock()
	beforeRankDetails := detailCalls.Load()
	op, err := application.StartJavDBRankingSync("censored_daily", 1)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, ok := application.Tasks.Get(op.ID)
		if ok && cur.State != "running" {
			if cur.State != "succeeded" {
				t.Fatalf("ranking sync failed: %#v", cur)
			}
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if detailCalls.Load() != beforeRankDetails {
		t.Fatalf("ranking sync fetched per-movie details (%d extra calls)", detailCalls.Load()-beforeRankDetails)
	}
	latest, err := application.LatestJavDBRanking(ctx, "censored_daily", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(latest.Entries) != 1 || latest.Entries[0].Movie.Title != "AVFan Primary Title" {
		t.Fatalf("ranking overwrote primary title or missing entry: %#v", latest)
	}
}

func TestJavDBTop250RequiresLogin(t *testing.T) {
	application, _, _ := newJavDBTestApp(t)
	enabled, ranking := true, true
	if _, err := application.Integrations.Update(context.Background(), integrations.Update{
		JavDBEnabled: &enabled,
		JavDBRanking: &ranking,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := application.StartJavDBRankingSync("top250_all", 1); !errors.Is(err, ErrJavDBLoginRequired) {
		t.Fatalf("Top250 without login err = %v, want ErrJavDBLoginRequired", err)
	}
}

func TestCoverRepairFallbackRespectsBatchBudget(t *testing.T) {
	jpegBytes := testJPEGBytes(t)
	var detailCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/cover.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(jpegBytes)
		case strings.HasPrefix(r.URL.Path, "/v/"):
			detailCalls.Add(1)
			id := strings.TrimPrefix(r.URL.Path, "/v/")
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><h2 class="title"><strong class="current-title">` + id + `</strong></h2>
<div class="column-video-cover"><img src="` + "http://" + r.Host + `/cover.jpg"></div>
<div class="movie-panel-info"><div class="panel-block"><strong>Maker:</strong><span class="value">M</span></div></div></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	application, _, _ := newJavDBTestApp(t)
	ctx := context.Background()
	enabled := true
	hourly := 60
	if _, err := application.Integrations.Update(ctx, integrations.Update{
		JavDBEnabled:     &enabled,
		JavDBBaseURL:     server.URL,
		JavDBHourlyLimit: &hourly,
	}); err != nil {
		t.Fatal(err)
	}
	// Raise minute window in test guard only? Actually 5 movies * 1 Detail call = 5 calls,
	// which fits within the 5/min quota, while movies 6 and 7 must be skipped by budget=5!
	application.ResetJavDBRuntime(true)

	codes := []string{"BUDGET-01", "BUDGET-02", "BUDGET-03", "BUDGET-04", "BUDGET-05", "BUDGET-06", "BUDGET-07"}
	for idx, code := range codes {
		movie := domain.Movie{NormalizedCode: code, Title: code}
		if err := application.Store.UpsertMovie(ctx, &movie); err != nil {
			t.Fatal(err)
		}
		if err := application.Store.UpsertExternalRef(ctx, "javdb", "movie", code, server.URL+"/v/"+code, movie.ID); err != nil {
			t.Fatal(err)
		}
		// Ensure distinct updated_at ordering doesn't change count.
		_ = idx
	}

	summary, err := application.RepairCoversOnce(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	// Only the candidates covered by the JavDB budget can be refreshed; the
	// remaining movies have no cover source and must not receive a generated
	// placeholder.
	if summary["repaired"] != maxJavDBCoverFallbackPerBatch {
		t.Fatalf("summary = %#v", summary)
	}
	if summary["failed"] != len(codes)-maxJavDBCoverFallbackPerBatch {
		t.Fatalf("summary = %#v", summary)
	}
	if got := detailCalls.Load(); got != maxJavDBCoverFallbackPerBatch {
		t.Fatalf("JavDB cover fallback made %d calls, want %d (batch budget)", got, maxJavDBCoverFallbackPerBatch)
	}
	// Verify the guard didn't hit a false error.
	if st := application.JavDBGuard().Status(); st.State != "ok" && st.State != string(javdbguard.KindQuota) {
		t.Fatalf("unexpected guard state: %#v", st)
	}
}
