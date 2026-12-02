package avfan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"mgb-light/internal/fetch"
	"mgb-light/internal/store/storetest"
)

type mockFetcher struct {
	body     []byte
	err      error
	finalURL string
	mu       sync.Mutex
	calls    []fetch.Request
}

func (m *mockFetcher) Get(_ context.Context, request fetch.Request) (*fetch.Response, error) {
	m.mu.Lock()
	m.calls = append(m.calls, request)
	m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	finalURL := m.finalURL
	if finalURL == "" {
		finalURL = request.URL
	}
	return &fetch.Response{
		Status:   200,
		Header:   map[string][]string{"Content-Type": {"text/html"}},
		Body:     m.body,
		FinalURL: finalURL,
	}, nil
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	path := filepath.Join("..", "..", "..", "testdata", "avfan", name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

func TestFourPublicRankings(t *testing.T) {
	body := fixture(t, "ranking-last24h.html")
	for _, kind := range []string{"hot_24h", "hot_7d", "hot_30d", "fanza_ranking"} {
		t.Run(kind, func(t *testing.T) {
			fetcher := &mockFetcher{body: body}
			client := New(fetcher, "https://avfan.example")
			ranking, err := client.Ranking(context.Background(), kind, 1)
			if err != nil {
				t.Fatal(err)
			}
			if len(ranking.Entries) == 0 {
				t.Fatal("expected at least one ranking entry")
			}
			t.Logf("kind=%s entries=%d first=%s", ranking.Kind, len(ranking.Entries), ranking.Entries[0].Movie.NormalizedCode)
			if ranking.Kind != CanonicalKind(kind) {
				t.Fatalf("kind = %q", ranking.Kind)
			}
			first := ranking.Entries[0]
			if first.Rank != 1 || first.Movie.NormalizedCode != "EBWH-361" {
				t.Fatalf("first entry = %#v", first)
			}
			if first.Movie.ExternalID != "P4XXnr1D" {
				t.Fatalf("external id = %q", first.Movie.ExternalID)
			}
			if first.Movie.ReleaseDate != "2026-09-11" {
				t.Fatalf("release date = %q", first.Movie.ReleaseDate)
			}
			if !strings.Contains(first.Movie.CoverURL, "covers/9e/9Eppn4.jpg") {
				t.Fatalf("cover = %q", first.Movie.CoverURL)
			}
			if len(fetcher.calls) != 1 {
				t.Fatalf("calls = %d", len(fetcher.calls))
			}
			expectedPath := rankingPaths[kind].path
			if !strings.Contains(fetcher.calls[0].URL, expectedPath) {
				t.Fatalf("request URL = %q, want path %q", fetcher.calls[0].URL, expectedPath)
			}
		})
	}
}

func TestSearchRequestAndFixtureParsing(t *testing.T) {
	fetcher := &mockFetcher{body: fixture(t, "search.html")}
	client := New(fetcher, "https://avfan.example")
	movies, err := client.Search(context.Background(), "EBWH-361")
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 1 {
		t.Fatalf("movies = %d", len(movies))
	}
	t.Logf("fixture=%s entries=%d code=%s", "search.html", len(movies), movies[0].NormalizedCode)
	// The attached fixture is a PNME-290 result page. The parser is generic;
	// this assertion intentionally records the fixture's actual content.
	if movies[0].NormalizedCode != "PNME-290" {
		t.Fatalf("fixture code = %q", movies[0].NormalizedCode)
	}
	if !strings.Contains(fetcher.calls[0].URL, "/search?q=EBWH-361") {
		t.Fatalf("search URL = %q", fetcher.calls[0].URL)
	}
}

func TestEmptyRankingIsNotSavedAsSuccessfulSync(t *testing.T) {
	fetcher := &mockFetcher{body: []byte("<html><body>changed layout</body></html>")}
	client := New(fetcher, "https://avfan.example")
	ranking, err := client.Ranking(context.Background(), "hot_24h", 1)
	if err == nil {
		t.Fatalf("empty ranking was accepted: %#v", ranking)
	}
	var fetchErr *fetch.Error
	if !errors.As(err, &fetchErr) || fetchErr.Kind != fetch.ParseError {
		t.Fatalf("empty ranking error = %#v", err)
	}
}

func TestClientSendsSessionCookie(t *testing.T) {
	fetcher := &mockFetcher{body: fixture(t, "search.html")}
	client := New(fetcher, "https://avfan.example").WithCookie("session-value")
	if _, err := client.Search(context.Background(), "SCOP-930"); err != nil {
		t.Fatal(err)
	}
	if got := fetcher.calls[0].Headers["Cookie"]; got != "sess_af=session-value" {
		t.Fatalf("Cookie header = %q", got)
	}
}

func TestNormalizeCookieExtractsSessionFromRequestHeader(t *testing.T) {
	header := "Cookie: locale=en; legal_age=1; cf_clearance=browser-bound; " +
		"remember_token=old-remember-token; sess_af=token%2Fvalue; path=/"
	if got, want := NormalizeCookie(header), "sess_af=token%2Fvalue; remember_token=old-remember-token"; got != want {
		t.Fatalf("NormalizeCookie() = %q, want %q", got, want)
	}
}

func TestNormalizeCookieKeepsRememberTokenFromCurlHeader(t *testing.T) {
	header := `curl 'https://avfan.com/' -H 'cookie: sess_af=token-value; remember_token=remember-value; cf_clearance=bound'`
	if got, want := NormalizeCookie(header), "sess_af=token-value; remember_token=remember-value"; got != want {
		t.Fatalf("NormalizeCookie() = %q, want %q", got, want)
	}
}

func TestNormalizeCookieTreatsBareValueAsSession(t *testing.T) {
	if got, want := NormalizeCookie("abc+/def=="), "sess_af=abc+/def=="; got != want {
		t.Fatalf("NormalizeCookie() = %q, want %q", got, want)
	}
}

func TestHasRememberToken(t *testing.T) {
	if HasRememberToken("sess_af=only") {
		t.Fatal("sess_af alone must not be treated as a complete login")
	}
	if !HasRememberToken("sess_af=session; remember_token=token") {
		t.Fatal("remember_token was not detected")
	}
}

func TestNormalizeCookiePrefersExplicitSessionCookie(t *testing.T) {
	if got, want := NormalizeCookie("sess_af=token-value"), "sess_af=token-value"; got != want {
		t.Fatalf("NormalizeCookie() = %q, want %q", got, want)
	}
	if got, want := NormalizeCookie("remember_token=fallback"), "remember_token=fallback"; got != want {
		t.Fatalf("NormalizeCookie() = %q, want %q", got, want)
	}
}

func TestCheckSessionRejectsLoginRedirect(t *testing.T) {
	fetcher := &mockFetcher{
		err: &fetch.Error{Kind: fetch.LoginRequired, Status: 200, Message: "login page"},
	}
	client := New(fetcher, "https://avfan.example").WithCookie("sess_af=expired")
	valid, err := client.CheckSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if valid {
		t.Fatal("expired session was accepted")
	}
}

func TestCheckSessionAcceptsAuthenticatedRedirect(t *testing.T) {
	fetcher := &mockFetcher{finalURL: "https://avfan.example/en"}
	client := New(fetcher, "https://avfan.example").WithCookie("sess_af=valid")
	valid, err := client.CheckSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !valid {
		t.Fatal("valid session was rejected")
	}
}

func TestHomeFixturesAllParse(t *testing.T) {
	cases := []struct {
		name       string
		wantCount  int
		wantCode   string
		wantID     string
		coverPiece string
	}{
		{name: "home.html", wantCount: 53, wantCode: "EBWH-361", wantID: "P4XXnr1D", coverPiece: "9Eppn4.jpg"},
		{name: "home-page2.html", wantCount: 42, wantCode: "HRSM-167", wantID: "WpHItsxm", coverPiece: "7X0HMU.jpg"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fetcher := &mockFetcher{body: fixture(t, testCase.name)}
			client := New(fetcher, "https://avfan.example")
			movies, err := client.Search(context.Background(), "fixture")
			if err != nil {
				t.Fatal(err)
			}
			if len(movies) != testCase.wantCount {
				t.Fatalf("fixture produced %d movies, want %d", len(movies), testCase.wantCount)
			}
			first := movies[0]
			if first.NormalizedCode != testCase.wantCode || first.ExternalID != testCase.wantID {
				t.Fatalf("first movie = %#v", first)
			}
			if !strings.Contains(first.CoverURL, testCase.coverPiece) || first.URL == "" {
				t.Fatalf("first movie URL/cover = %q / %q", first.URL, first.CoverURL)
			}
			t.Logf("fixture=%s entries=%d first=%s external_id=%s", testCase.name, len(movies), first.NormalizedCode, first.ExternalID)
			for _, movie := range movies {
				if movie.ExternalID == "" || movie.Title == "" || movie.URL == "" {
					t.Fatalf("incomplete list movie: %#v", movie)
				}
			}
		})
	}
}

func TestFixturesContainNoLiveTokensOrResourceURIs(t *testing.T) {
	cloudflareToken := regexp.MustCompile(`cdn-cgi/content\?id=([^"&\s]+)`)
	sentryPublicKey := regexp.MustCompile(`(?i)sentry-public_key=([^,"\s]+)`)
	sentryTraceID := regexp.MustCompile(`(?i)sentry-trace_id=([^,"\s]+)`)
	googleAnalyticsID := regexp.MustCompile(`\bG-[A-Z0-9]{8,}\b`)
	forbiddenMarkers := []string{
		"magnet:?xt=",
		"magnet:%3fxt=",
		"magnet%3a%3fxt%3d",
		"urn:btih:",
		"btih%3a",
		"ed2k://",
		"keepshare.org/",
		"cc3001.dmm.co.jp/pv/",
	}
	for _, name := range []string{
		"home.html", "home-page2.html", "detail.html", "search.html", "ranking-last24h.html",
	} {
		t.Run(name, func(t *testing.T) {
			body := string(fixture(t, name))
			lower := strings.ToLower(body)
			for _, forbidden := range forbiddenMarkers {
				if strings.Contains(lower, forbidden) {
					t.Fatalf("fixture contains live resource or signed URL marker %q", forbidden)
				}
			}
			for _, match := range cloudflareToken.FindAllStringSubmatch(body, -1) {
				if match[1] != "REDACTED_FIXTURE_CF_TOKEN" {
					t.Fatalf("fixture contains a Cloudflare content token")
				}
			}
			for _, match := range sentryPublicKey.FindAllStringSubmatch(body, -1) {
				if match[1] != "REDACTED_FIXTURE_SENTRY_PUBLIC_KEY" {
					t.Fatalf("fixture contains a Sentry public key")
				}
			}
			for _, match := range sentryTraceID.FindAllStringSubmatch(body, -1) {
				if match[1] != "REDACTED_FIXTURE_SENTRY_TRACE" {
					t.Fatalf("fixture contains a Sentry trace ID")
				}
			}
			if googleAnalyticsID.MatchString(body) {
				t.Fatal("fixture contains a Google Analytics measurement ID")
			}
			if strings.Contains(body, `name="csrf-token" content="REDACTED_FIXTURE_CSRF"`) == false {
				t.Fatal("fixture is missing the inert CSRF placeholder")
			}
		})
	}
}

func TestDetailJSONLDAndInfoRows(t *testing.T) {
	fetcher := &mockFetcher{body: fixture(t, "detail.html")}
	client := New(fetcher, "https://avfan.example")
	movie, err := client.Detail(context.Background(), "P4XXnr1D")
	if err != nil {
		t.Fatal(err)
	}
	if movie.NormalizedCode != "EBWH-361" {
		t.Fatalf("code = %q", movie.NormalizedCode)
	}
	t.Logf("fixture=%s code=%s release=%s", "detail.html", movie.NormalizedCode, movie.ReleaseDate)
	if !strings.HasPrefix(movie.Title, "EBWH-361 ") {
		t.Fatalf("title = %q", movie.Title)
	}
	if movie.ReleaseDate != "2026-09-11" {
		t.Fatalf("release date = %q", movie.ReleaseDate)
	}
	if movie.DurationMinutes != 150 {
		t.Fatalf("duration = %d", movie.DurationMinutes)
	}
	if movie.Rating != 3.8 || movie.RatingCount != 268 {
		t.Fatalf("rating = %f count=%d", movie.Rating, movie.RatingCount)
	}
	if !strings.Contains(movie.CoverURL, "9Eppn4.jpg") {
		t.Fatalf("cover = %q", movie.CoverURL)
	}
	if movie.Maker != "E-BODY" || movie.Publisher != "E-BODY" || movie.Series != "E-BODY専属デビュー" {
		t.Fatalf("metadata = maker=%q publisher=%q series=%q", movie.Maker, movie.Publisher, movie.Series)
	}
	if len(movie.Performers) < 5 {
		t.Fatalf("performers = %#v", movie.Performers)
	}
	if movie.Performers[0].Name != "Siraisi Koharu" || movie.Performers[0].Gender != "female" {
		t.Fatalf("first performer = %#v", movie.Performers[0])
	}
	if len(movie.Tags) < 4 || movie.Tags[0] != "4K" {
		t.Fatalf("tags = %#v", movie.Tags)
	}
	if !strings.Contains(movie.Description, "歯医者さん") {
		t.Fatalf("description = %q", movie.Description)
	}
	if trailer, _ := movie.Metadata["trailer_url"].(string); trailer != "https://media.invalid/fixture/ebwh00361mmb.mp4" {
		t.Fatalf("trailer = %q", trailer)
	}
	screenshots, _ := movie.Metadata["screenshots"].([]string)
	if len(screenshots) != 15 || !strings.Contains(screenshots[0], "/samples/hm/HMaatV/l_1.jpg") {
		t.Fatalf("screenshots = %#v", screenshots)
	}
	if len(movie.ParseWarnings) != 0 {
		t.Fatalf("unexpected warnings = %#v", movie.ParseWarnings)
	}
	if movie.URL != "https://avfan.example/en/movies/P4XXnr1D" {
		t.Fatalf("URL = %q", movie.URL)
	}
}

func TestLegacyInfoListFallback(t *testing.T) {
	body := []byte(`<html><head><meta property="og:image" content="https://fixture.invalid/cover.jpg"></head><body>
		<h1>Legacy fixture title</h1>
		<ul>
			<li><strong>Number:</strong> EBWH361</li>
			<li><strong>Released Date:</strong> 09/11/2026</li>
			<li><strong>Duration:</strong> 150 mins</li>
			<li><strong>Maker:</strong> E-BODY</li>
			<li><strong>Cast:</strong> Alice Example, Bob Example</li>
			<li><strong>Tags:</strong> 4K, CNSUB</li>
		</ul>
	</body></html>`)
	movie, err := parseDetail(body, "https://avfan.example")
	if err != nil {
		t.Fatal(err)
	}
	if movie.NormalizedCode != "EBWH-361" || movie.ReleaseDate != "2026-09-11" {
		t.Fatalf("legacy movie = %#v", movie)
	}
	if movie.DurationMinutes != 150 || movie.Maker != "E-BODY" {
		t.Fatalf("legacy metadata = %#v", movie)
	}
	if len(movie.Performers) != 2 || movie.Performers[0].Name != "Alice Example" {
		t.Fatalf("legacy performers = %#v", movie.Performers)
	}
	if len(movie.Tags) != 2 || movie.Tags[1] != "CNSUB" {
		t.Fatalf("legacy tags = %#v", movie.Tags)
	}
}

func TestDataNumberPrecedesInfoNumber(t *testing.T) {
	body := []byte(`<html><body>
		<h1>fixture title</h1>
		<span data-number="EBWH-361"></span>
		<dl>
			<dt>Number</dt><dd>OTHER-999</dd>
			<dt>Released Date</dt><dd>09/11/2026</dd>
		</dl>
	</body></html>`)
	movie, err := parseDetail(body, "https://avfan.example")
	if err != nil {
		t.Fatal(err)
	}
	if movie.NormalizedCode != "EBWH-361" {
		t.Fatalf("data-number did not win: %q", movie.NormalizedCode)
	}
}

func TestReleasedDatePrecedesJSONLDUploadDate(t *testing.T) {
	body := []byte(`<html><head>
		<script type="application/ld+json">{"@context":"https://schema.org","@type":"VideoObject","name":"EBWH-361 fixture","uploadDate":"2020-01-01","duration":"PT150M"}</script>
	</head><body>
		<span data-number="EBWH-361"></span>
		<dl>
			<dt>Released Date</dt><dd>09/11/2026</dd>
		</dl>
	</body></html>`)
	movie, err := parseDetail(body, "https://avfan.example")
	if err != nil {
		t.Fatal(err)
	}
	if movie.ReleaseDate != "2026-09-11" {
		t.Fatalf("release date = %q", movie.ReleaseDate)
	}
}

func TestJSONLDListsAndGraphs(t *testing.T) {
	cases := []struct {
		name          string
		json          string
		coverFragment string
	}{
		{
			name:          "array",
			coverFragment: "array.jpg",
			json: `[
				{"@context":"https://schema.org","@type":"WebSite","name":"AVFan"},
				{"@context":"https://schema.org","@type":"VideoObject","name":"EBWH-361 array fixture","uploadDate":"2026-09-11","duration":"PT1H30M","thumbnailUrl":"https://fixture.invalid/array.jpg"}
			]`,
		},
		{
			name:          "graph",
			coverFragment: "graph.jpg",
			json: `{
				"@context":"https://schema.org",
				"@graph":[
					{"@type":"BreadcrumbList"},
					{"@type":"VideoObject","name":"EBWH361 graph fixture","uploadDate":"2026-09-11T06:02:03+08:00","duration":"PT90M","thumbnailUrl":"https://fixture.invalid/graph.jpg"}
				]
			}`,
		},
		{
			name:          "schema_url_type",
			coverFragment: "schema.jpg",
			json:          `{"@context":"https://schema.org","@type":"https://schema.org/VideoObject","name":"EBWH-361 schema type fixture","uploadDate":"2026-09-11","duration":"PT90M","thumbnailUrl":"https://fixture.invalid/schema.jpg"}`,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			body := []byte(`<html><head><script type="application/ld+json">` + testCase.json + `</script></head><body></body></html>`)
			movie, err := parseDetail(body, "https://avfan.example")
			if err != nil {
				t.Fatal(err)
			}
			if movie.NormalizedCode != "EBWH-361" {
				t.Fatalf("code = %q warnings=%#v", movie.NormalizedCode, movie.ParseWarnings)
			}
			if movie.Title == "" || movie.ReleaseDate != "2026-09-11" || movie.DurationMinutes != 90 {
				t.Fatalf("movie = %#v", movie)
			}
			if !strings.Contains(movie.CoverURL, testCase.coverFragment) {
				t.Fatalf("cover = %q", movie.CoverURL)
			}
		})
	}
}

func TestMissingDetailFieldsAreLeftEmptyWithWarnings(t *testing.T) {
	movie, err := parseDetail([]byte(`<html><body></body></html>`), "https://avfan.example")
	if err != nil {
		t.Fatal(err)
	}
	if movie.NormalizedCode != "" || movie.Title != "" || movie.ReleaseDate != "" || movie.CoverURL != "" || movie.Description != "" {
		t.Fatalf("missing fields were guessed: %#v", movie)
	}
	requiredWarnings := []string{
		"missing_video_object",
		"missing_number",
		"missing_title",
		"missing_release_date",
		"missing_duration",
		"missing_rating",
		"missing_rating_count",
		"missing_maker",
		"missing_publisher",
		"missing_series",
		"missing_director",
		"missing_cast",
		"missing_tags",
		"missing_cover",
		"missing_description",
	}
	for _, warning := range requiredWarnings {
		if !containsString(movie.ParseWarnings, warning) {
			t.Fatalf("missing warning %q in %#v", warning, movie.ParseWarnings)
		}
	}
}

func TestStripCodePrefixVariants(t *testing.T) {
	cases := []struct {
		title string
		code  string
		want  string
	}{
		{title: "[EBWH-361] Fixture title", code: "EBWH-361", want: "Fixture title"},
		{title: "【EBWH361】Fixture title", code: "EBWH-361", want: "Fixture title"},
		{title: "EBWH-361 Fixture title", code: "EBWH-361", want: "Fixture title"},
		{title: "EBWH361 Fixture title", code: "EBWH-361", want: "Fixture title"},
		{title: "EBWH-3612 not the same code", code: "EBWH-361", want: "EBWH-3612 not the same code"},
	}
	for _, testCase := range cases {
		if got := stripCodePrefix(testCase.title, testCase.code); got != testCase.want {
			t.Errorf("stripCodePrefix(%q, %q) = %q, want %q", testCase.title, testCase.code, got, testCase.want)
		}
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestListDuplicateHrefDeduplicated(t *testing.T) {
	body := strings.Repeat(string(fixture(t, "ranking-last24h.html")), 2)
	fetcher := &mockFetcher{body: []byte(body)}
	client := New(fetcher, "https://avfan.example")
	ranking, err := client.Ranking(context.Background(), "hot_24h", 1)
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool)
	for _, entry := range ranking.Entries {
		if seen[entry.Movie.ExternalID] {
			t.Fatalf("duplicate external id %q", entry.Movie.ExternalID)
		}
		seen[entry.Movie.ExternalID] = true
	}
}

func TestListDuplicateHrefKeepsFirstRankAndFillsMissingFields(t *testing.T) {
	body := []byte(`<html><body><div class="cards">
		<a href="/en/movies/merged" title="[EBWH-361]">
			<img src="https://fixture.invalid/merged.jpg">
		</a>
		<a href="/en/movies/merged" title="[EBWH-361] Complete fixture title">
			<span>09/11/2026</span>
		</a>
		<a href="/en/movies/next" title="[NEXT-999] Next fixture title">
			<span>09/12/2026</span>
		</a>
	</div></body></html>`)
	entries, err := parseList(body, "https://avfan.example")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %#v", entries)
	}
	merged := entries[0]
	if merged.Rank != 1 || merged.Movie.ExternalID != "merged" ||
		merged.Movie.NormalizedCode != "EBWH-361" ||
		merged.Movie.Title != "Complete fixture title" ||
		merged.Movie.ReleaseDate != "2026-09-11" ||
		!strings.Contains(merged.Movie.CoverURL, "merged.jpg") {
		t.Fatalf("merged movie = %#v", merged)
	}
	if len(merged.Movie.ParseWarnings) != 0 {
		t.Fatalf("merged warnings = %#v", merged.Movie.ParseWarnings)
	}
	if entries[1].Rank != 2 || entries[1].Movie.ExternalID != "next" {
		t.Fatalf("rank order changed: %#v", entries[1])
	}
}

func TestMissingListFieldsAreLeftEmptyWithWarnings(t *testing.T) {
	body := []byte(`<html><body>
		<a href="/en/movies/sparse" title="title without a production code">fixture</a>
	</body></html>`)
	entries, err := parseList(body, "https://avfan.example")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %#v", entries)
	}
	movie := entries[0].Movie
	if movie.NormalizedCode != "" || movie.ReleaseDate != "" || movie.CoverURL != "" {
		t.Fatalf("missing list fields were guessed: %#v", movie)
	}
	for _, warning := range []string{"missing_number", "missing_release_date", "missing_cover"} {
		if !containsString(movie.ParseWarnings, warning) {
			t.Fatalf("missing warning %q in %#v", warning, movie.ParseWarnings)
		}
	}
}

func TestListCodeOnlyTitleIsEmptyWithWarning(t *testing.T) {
	body := []byte(`<html><body>
		<a href="/en/movies/code-only" title="[EBWH-361]">
			<img src="https://fixture.invalid/code-only.jpg">
			<span>09/11/2026</span>
		</a>
	</body></html>`)
	entries, err := parseList(body, "https://avfan.example")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %#v", entries)
	}
	movie := entries[0].Movie
	if movie.NormalizedCode != "EBWH-361" || movie.Title != "" {
		t.Fatalf("code-only title was guessed: %#v", movie)
	}
	if !containsString(movie.ParseWarnings, "missing_title") {
		t.Fatalf("missing title warning in %#v", movie.ParseWarnings)
	}
}

func TestListFieldsDoNotBorrowFromSiblingCards(t *testing.T) {
	body := []byte(`<html><body><div class="cards">
		<a href="/en/movies/first" title="[AAA-111] first fixture">
			<img src="https://fixture.invalid/first.jpg">
			<span>01/02/2026</span>
		</a>
		<a href="/en/movies/second" title="[BBB-222] second fixture"></a>
	</div></body></html>`)
	entries, err := parseList(body, "https://avfan.example")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %#v", entries)
	}
	first := entries[0].Movie
	if first.ReleaseDate != "2026-01-02" || !strings.Contains(first.CoverURL, "first.jpg") {
		t.Fatalf("first movie = %#v", first)
	}
	second := entries[1].Movie
	if second.ReleaseDate != "" || second.CoverURL != "" {
		t.Fatalf("sibling fields were borrowed: %#v", second)
	}
	for _, warning := range []string{"missing_release_date", "missing_cover"} {
		if !containsString(second.ParseWarnings, warning) {
			t.Fatalf("missing warning %q in %#v", warning, second.ParseWarnings)
		}
	}
}

func TestListFieldsDoNotUsePageChrome(t *testing.T) {
	body := []byte(`<html><body>
		<p>Catalog updated 12/31/2025</p>
		<img src="https://fixture.invalid/site-logo.jpg">
		<a href="/en/movies/solo" title="[CCC-333] solo fixture"></a>
	</body></html>`)
	entries, err := parseList(body, "https://avfan.example")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %#v", entries)
	}
	movie := entries[0].Movie
	if movie.ReleaseDate != "" || movie.CoverURL != "" {
		t.Fatalf("page chrome was assigned to the movie: %#v", movie)
	}
	for _, warning := range []string{"missing_release_date", "missing_cover"} {
		if !containsString(movie.ParseWarnings, warning) {
			t.Fatalf("missing warning %q in %#v", warning, movie.ParseWarnings)
		}
	}
}

func TestUnauthorizedDetailDoesNotWriteDatabase(t *testing.T) {
	st, _ := storetest.New(t)
	fetcher := &mockFetcher{err: &fetch.Error{Kind: fetch.Unauthorized, Status: 401, Message: "authentication required"}}
	client := New(fetcher, "https://avfan.example")
	if _, err := client.Detail(context.Background(), "P4XXnr1D"); err == nil {
		t.Fatal("expected unauthorized error")
	}
	stats, err := st.Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.TableCounts["movies"] != 0 {
		t.Fatalf("movies written on 401: %d", stats.TableCounts["movies"])
	}
}

func TestUnsupportedKind(t *testing.T) {
	client := New(&mockFetcher{}, "https://avfan.example")
	if _, err := client.Ranking(context.Background(), "top300", 1); err == nil {
		t.Fatal("TOP300 must not be implemented in M0")
	}
}
