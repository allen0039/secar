package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mgb-light/internal/domain"
	"mgb-light/internal/integrations"
	"mgb-light/internal/testqb"
)

func installTestJavDBClock(env *testEnvironment) func(time.Duration) {
	var mu sync.Mutex
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	env.app.JavDBGuard().SetClockForTesting(
		func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		},
		func(_ context.Context, d time.Duration) error {
			mu.Lock()
			now = now.Add(d)
			mu.Unlock()
			return nil
		},
		func(time.Duration) time.Duration { return 0 },
	)
	return func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}
}

func TestAPIJavDBSettingsEncryptionRedactionTestClearAndReset(t *testing.T) {
	env := newEnvironment(t, nil)
	installTestJavDBClock(env)
	token := env.csrf(t)

	status, initial, _ := env.request(t, http.MethodGet, "/api/settings/integrations", nil, "")
	if status != http.StatusOK {
		t.Fatalf("GET integrations status=%d body=%#v", status, initial)
	}
	settingsMap, _ := initial["settings"].(map[string]any)
	if settingsMap["javdb_enabled"] != false || settingsMap["javdb_ranking"] != false ||
		settingsMap["javdb_metadata"] != true || settingsMap["javdb_search"] != true ||
		settingsMap["javdb_min_interval_seconds"] != float64(5) || settingsMap["javdb_hourly_limit"] != float64(60) ||
		settingsMap["javdb_guard_state"] != "ok" {
		t.Fatalf("unexpected initial JavDB settings view: %#v", settingsMap)
	}

	// Disabled by default -> search must fail closed with 422 provider_disabled.
	status, disabledBody, _ := env.request(t, http.MethodGet, "/api/javdb/search?q=SSIS-001", nil, "")
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("disabled search status=%d body=%#v", status, disabledBody)
	}
	if errObj, _ := disabledBody["error"].(map[string]any); errObj["code"] != "provider_disabled" {
		t.Fatalf("disabled search error=%#v", disabledBody)
	}

	mockJavDB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users/profile":
			if r.Header.Get("Cookie") != "secret-cookie-123" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html><body>profile ok</body></html>"))
		case "/rankings/movies":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><div class="movie-list"></div></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockJavDB.Close()

	status, updated, _ := env.request(t, http.MethodPut, "/api/settings/integrations", map[string]any{
		"javdb_enabled":              true,
		"javdb_metadata":             true,
		"javdb_search":               true,
		"javdb_ranking":              true,
		"javdb_base_url":             mockJavDB.URL,
		"javdb_cookie":               "secret-cookie-123",
		"javdb_app_username":         "secret-user",
		"javdb_app_password":         "secret-pass",
		"javdb_min_interval_seconds": 6,
		"javdb_hourly_limit":         50,
	}, token)
	if status != http.StatusOK {
		t.Fatalf("PUT integrations status=%d body=%#v", status, updated)
	}

	// Responses and encrypted DB storage must never expose secrets in plaintext.
	serializedPut, _ := json.Marshal(updated)
	for _, secret := range []string{"secret-cookie-123", "secret-user", "secret-pass"} {
		if bytes.Contains(serializedPut, []byte(secret)) {
			t.Fatalf("PUT response leaked secret %q: %s", secret, serializedPut)
		}
	}
	status, readBack, _ := env.request(t, http.MethodGet, "/api/settings/integrations", nil, "")
	if status != http.StatusOK {
		t.Fatalf("GET integrations after PUT status=%d", status)
	}
	serializedGet, _ := json.Marshal(readBack)
	for _, secret := range []string{"secret-cookie-123", "secret-user", "secret-pass"} {
		if bytes.Contains(serializedGet, []byte(secret)) {
			t.Fatalf("GET response leaked secret %q: %s", secret, serializedGet)
		}
	}
	rawDB, err := env.app.Store.RawSettingBytes(context.Background(), integrations.DBKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"secret-cookie-123", "secret-user", "secret-pass"} {
		if bytes.Contains(rawDB, []byte(secret)) {
			t.Fatalf("raw DB setting stored secret %q in plaintext", secret)
		}
	}

	// Test JavDB connection -> web cookie login check.
	status, testBody, _ := env.request(t, http.MethodPost, "/api/settings/integrations/test", map[string]any{
		"target": "javdb",
	}, token)
	if status != http.StatusOK {
		t.Fatalf("test integration status=%d body=%#v", status, testBody)
	}
	if testBody["ok"] != true || testBody["channel"] != "web" || testBody["has_login"] != true {
		t.Fatalf("unexpected test response: %#v", testBody)
	}

	// Clear JavDB settings -> disables JavDB and removes credentials.
	status, clearedBody, _ := env.request(t, http.MethodPost, "/api/settings/integrations/javdb/clear", map[string]any{}, token)
	if status != http.StatusOK {
		t.Fatalf("clear javdb status=%d body=%#v", status, clearedBody)
	}
	clearedSettings, _ := clearedBody["settings"].(map[string]any)
	if clearedSettings["javdb_enabled"] != false ||
		clearedSettings["javdb_cookie_present"] != false ||
		clearedSettings["javdb_configured"] != false {
		t.Fatalf("clear javdb did not reset state: %#v", clearedSettings)
	}
}

func TestAPIJavDBSearchEnrichMagnetsDeliverRankingsAndCooldown(t *testing.T) {
	var return429 atomic.Bool
	var searchHits atomic.Int32
	mockJavDB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/search") {
			searchHits.Add(1)
		}
		if return429.Load() {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte("rate limited"))
			return
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/search"):
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><div class="movie-list"><div class="item">
<a href="/v/jdb1" title="SSIS-001 JavDB Title"><div class="video-title">SSIS-001 JavDB Title</div>
<div class="meta">2026-01-05</div><img data-src="https://javdb.test/cover-search.jpg"></a>
</div></div></html>`))
		case r.URL.Path == "/v/jdb1":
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
	defer mockJavDB.Close()

	qb := testqb.New()
	defer qb.Close()
	env := newEnvironment(t, nil)
	advanceClock := installTestJavDBClock(env)
	token := env.csrf(t)

	status, body, _ := env.request(t, http.MethodPut, "/api/settings/integrations", map[string]any{
		"javdb_enabled":        true,
		"javdb_metadata":       true,
		"javdb_search":         true,
		"javdb_ranking":        true,
		"javdb_base_url":       mockJavDB.URL,
		"qbittorrent_url":      qb.URL,
		"qbittorrent_user":     qb.Username,
		"qbittorrent_password": qb.Password,
		"qbittorrent_save_dir": "/downloads",
	}, token)
	if status != http.StatusOK {
		t.Fatalf("PUT integrations status=%d body=%#v", status, body)
	}

	ctx := context.Background()
	primary := domain.Movie{
		SourceID:       "avfan",
		NormalizedCode: "SSIS-001",
		Title:          "AVFan Primary",
		CoverURL:       "https://avfan.test/c.jpg",
	}
	if err := env.app.Store.UpsertMovie(ctx, &primary); err != nil {
		t.Fatal(err)
	}

	// Top250 requires login when neither web cookie nor App login is set.
	status, top250Body, _ := env.request(t, http.MethodPost, "/api/javdb/rankings/sync", map[string]any{
		"kind": "top250_all", "pages": 1,
	}, token)
	if status != http.StatusUnauthorized {
		t.Fatalf("top250 without login status=%d body=%#v", status, top250Body)
	}
	if errObj, _ := top250Body["error"].(map[string]any); errObj["code"] != "login_required" {
		t.Fatalf("top250 without login error=%#v", top250Body)
	}

	// Fill-only enrich preserves AVFan title/cover and fills description & series.
	status, enrichBody, _ := env.request(t, http.MethodPost, "/api/movies/"+primary.ID+"/enrich/javdb", map[string]any{}, token)
	if status != http.StatusOK {
		t.Fatalf("enrich status=%d body=%#v", status, enrichBody)
	}
	enrichedMovie, _ := enrichBody["movie"].(map[string]any)
	if enrichedMovie["title"] != "AVFan Primary" || enrichedMovie["cover_url"] != "https://avfan.test/c.jpg" ||
		enrichedMovie["description"] != "JavDB Description" || enrichedMovie["series"] != "JavDB Series" {
		t.Fatalf("enrich result mismatch: %#v", enrichedMovie)
	}
	// The fill-only merge keeps the AVFan cover in movies.cover_url, but the
	// match still proves the JavDB image belongs to this movie. It must exist as
	// an independent lower-priority candidate.
	coverCandidates, err := env.app.Store.MovieCoverCandidates(ctx, primary.ID)
	if err != nil {
		t.Fatal(err)
	}
	foundJavDBCover := false
	for _, candidate := range coverCandidates {
		if candidate.Source == "javdb" && candidate.URL == "https://javdb.test/cover-detail.jpg" {
			foundJavDBCover = true
		}
	}
	if !foundJavDBCover {
		t.Fatalf("JavDB enrich did not retain its cover candidate: %#v", coverCandidates)
	}

	// Search + repeat search hits memory cache.
	advanceClock(2 * time.Minute)
	status, search1, _ := env.request(t, http.MethodGet, "/api/javdb/search?q=SSIS-001", nil, "")
	if status != http.StatusOK || search1["cached"] != false {
		t.Fatalf("first search status=%d body=%#v", status, search1)
	}
	status, search2, _ := env.request(t, http.MethodGet, "/api/javdb/search?q=SSIS-001", nil, "")
	if status != http.StatusOK || search2["cached"] != true {
		t.Fatalf("cached search status=%d body=%#v", status, search2)
	}

	// On-demand magnets lookup does not pollute local resources table.
	advanceClock(2 * time.Minute)
	status, magBody, _ := env.request(t, http.MethodGet, "/api/movies/"+primary.ID+"/javdb/magnets", nil, "")
	if status != http.StatusOK {
		t.Fatalf("magnets status=%d body=%#v", status, magBody)
	}
	magnets, _ := magBody["magnets"].([]any)
	if len(magnets) != 1 {
		t.Fatalf("expected 1 magnet, got %#v", magBody)
	}
	m0, _ := magnets[0].(map[string]any)
	if already, _ := m0["already_in_pool"].(bool); already {
		t.Fatalf("expected already_in_pool=false before deliver, got %#v", m0)
	}
	status, resBefore, _ := env.request(t, http.MethodGet, "/api/movies/"+primary.ID+"/resources", nil, "")
	if status != http.StatusOK {
		t.Fatalf("resources before status=%d", status)
	}
	if list, _ := resBefore["resources"].([]any); len(list) != 0 {
		t.Fatalf("expected 0 resources before deliver, got %d", len(list))
	}

	// Deliver single selected magnet to qBittorrent -> adds 1 resource & calls qB.
	status, delivBody, _ := env.request(t, http.MethodPost, "/api/movies/"+primary.ID+"/javdb/deliver", map[string]any{
		"uri":        m0["uri"],
		"name":       m0["name"],
		"size_bytes": m0["size_bytes"],
		"hd":         true,
		"subtitle":   true,
		"target":     "qbittorrent",
	}, token)
	if status != http.StatusOK || delivBody["added"] != true {
		t.Fatalf("deliver status=%d body=%#v", status, delivBody)
	}
	if qb.AddCount() != 1 {
		t.Fatalf("qB add count = %d, want 1", qb.AddCount())
	}
	status, resAfter, _ := env.request(t, http.MethodGet, "/api/movies/"+primary.ID+"/resources", nil, "")
	if status != http.StatusOK {
		t.Fatalf("resources after status=%d", status)
	}
	if list, _ := resAfter["resources"].([]any); len(list) != 1 {
		t.Fatalf("expected 1 resource after deliver, got %d", len(list))
	}

	// Public manual ranking sync (censored_daily, 1 page) completes and preserves AVFan primary title.
	advanceClock(2 * time.Minute)
	status, syncOp, _ := env.request(t, http.MethodPost, "/api/javdb/rankings/sync", map[string]any{
		"kind": "censored_daily", "pages": 1,
	}, token)
	if status != http.StatusAccepted {
		t.Fatalf("ranking sync status=%d body=%#v", status, syncOp)
	}
	taskID, _ := syncOp["id"].(string)
	succeeded := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, opBody, _ := env.request(t, http.MethodGet, "/api/tasks/"+taskID, nil, "")
		if st == http.StatusOK && opBody["state"] != "running" {
			if opBody["state"] != "succeeded" {
				t.Fatalf("ranking task failed: %#v", opBody)
			}
			succeeded = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !succeeded {
		t.Fatalf("ranking task %s did not finish before deadline", taskID)
	}
	status, latestRank, _ := env.request(t, http.MethodGet, "/api/javdb/rankings/latest?kind=censored_daily", nil, "")
	if status != http.StatusOK {
		t.Fatalf("latest ranking status=%d body=%#v", status, latestRank)
	}
	rankingObj, _ := latestRank["ranking"].(map[string]any)
	entries, _ := rankingObj["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("expected 1 ranking entry, got %#v", latestRank)
	}
	firstMovie, _ := entries[0].(map[string]any)["movie"].(map[string]any)
	if firstMovie["title"] != "AVFan Primary" {
		t.Fatalf("ranking overwrote AVFan primary title: %#v", firstMovie)
	}

	// 429 from upstream triggers 60m cooldown; next request short-circuits locally.
	return429.Store(true)
	advanceClock(2 * time.Minute)
	hitsBefore429 := searchHits.Load()
	status, rlBody, _ := env.request(t, http.MethodGet, "/api/javdb/search?q=OTHER-999", nil, "")
	if status != http.StatusTooManyRequests {
		t.Fatalf("expected 429 from upstream 429, got %d body=%#v", status, rlBody)
	}
	if searchHits.Load() != hitsBefore429+1 {
		t.Fatalf("expected 1 upstream call before cooldown, hits=%d", searchHits.Load())
	}

	status, cdBody, _ := env.request(t, http.MethodGet, "/api/javdb/search?q=OTHER-888", nil, "")
	if status != http.StatusTooManyRequests {
		t.Fatalf("expected 429 cooldown status, got %d body=%#v", status, cdBody)
	}
	if errObj, _ := cdBody["error"].(map[string]any); errObj["code"] != "javdb_cooldown" {
		t.Fatalf("expected javdb_cooldown error code, got %#v", cdBody)
	}
	if searchHits.Load() != hitsBefore429+1 {
		t.Fatalf("cooldown leaked request to upstream: hits=%d", searchHits.Load())
	}

	status, integDuringCD, _ := env.request(t, http.MethodGet, "/api/settings/integrations", nil, "")
	if status != http.StatusOK {
		t.Fatalf("GET integrations during cooldown status=%d", status)
	}
	if sMap, _ := integDuringCD["settings"].(map[string]any); sMap["javdb_guard_state"] != "cooldown" {
		t.Fatalf("expected javdb_guard_state=cooldown, got %#v", sMap["javdb_guard_state"])
	}

	// Reset guard clears cooldown back to ok.
	status, resetBody, _ := env.request(t, http.MethodPost, "/api/settings/integrations/javdb/reset-guard", map[string]any{}, token)
	if status != http.StatusOK {
		t.Fatalf("reset guard status=%d body=%#v", status, resetBody)
	}
	if sMap, _ := resetBody["settings"].(map[string]any); sMap["javdb_guard_state"] != "ok" {
		t.Fatalf("expected javdb_guard_state=ok after reset, got %#v", sMap["javdb_guard_state"])
	}
}
