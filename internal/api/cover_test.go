package api_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mgb-light/internal/cover"
	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
)

type coverStubFetcher struct {
	mu     sync.Mutex
	bodies map[string][]byte
	fail   map[string]bool
	calls  map[string]int
}

func newCoverStub() *coverStubFetcher {
	return &coverStubFetcher{
		bodies: map[string][]byte{}, fail: map[string]bool{}, calls: map[string]int{},
	}
}

func (s *coverStubFetcher) serve(rawURL string, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bodies[rawURL] = body
}

func (s *coverStubFetcher) failURL(rawURL string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail[rawURL] = true
}

func (s *coverStubFetcher) callCount(rawURL string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[rawURL]
}

func (s *coverStubFetcher) Get(_ context.Context, request fetch.Request) (*fetch.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls[request.URL]++
	if s.fail[request.URL] {
		return nil, errors.New("upstream cover failed")
	}
	body, ok := s.bodies[request.URL]
	if !ok {
		return &fetch.Response{Status: http.StatusNotFound, Kind: fetch.NotFound}, nil
	}
	return &fetch.Response{
		Status: http.StatusOK, Kind: fetch.OK, Body: append([]byte(nil), body...),
		Header: http.Header{"Content-Type": []string{http.DetectContentType(body)}},
	}, nil
}

func coverPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	source := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			source.Set(x, y, color.RGBA{R: uint8(x * 3), G: uint8(y * 5), B: 120, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, source); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func newCoverEnvironment(t *testing.T) (*testEnvironment, *coverStubFetcher) {
	t.Helper()
	env := newEnvironment(t, nil)
	stub := newCoverStub()
	env.app.CoverProxy.Fetcher = stub
	env.app.CoverProxy.AllowPrivate = true
	return env, stub
}

func seedCoverMovie(t *testing.T, env *testEnvironment, movie domain.Movie) {
	t.Helper()
	if movie.ID == "" {
		t.Fatal("movie id is required")
	}
	if err := env.app.Store.UpsertMovie(context.Background(), &movie); err != nil {
		t.Fatal(err)
	}
}

func registerCover(t *testing.T, env *testEnvironment, movieID, source, rawURL string) string {
	t.Helper()
	if _, err := env.app.Store.RegisterMovieCoverCandidate(context.Background(), movieID, domain.CoverCandidate{
		Source: source, URL: rawURL,
	}); err != nil {
		t.Fatal(err)
	}
	return cover.CandidateID(source, rawURL)
}

func TestCoverCandidatesKeepUpstreamURLsServerSide(t *testing.T) {
	env, _ := newCoverEnvironment(t)
	movie := domain.Movie{
		ID: "cover-candidates", Title: "candidates", SourceID: "avfan",
		CoverURL: "https://img.test/avfan.jpg",
	}
	seedCoverMovie(t, env, movie)
	status, body, _ := env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover/candidates", nil, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d body = %#v", status, body)
	}
	if body["selection"] != "auto" || body["manual"] != false {
		t.Fatalf("selection = %#v", body)
	}
	candidates, ok := body["candidates"].([]any)
	if !ok || len(candidates) != 1 {
		t.Fatalf("candidates = %#v", body["candidates"])
	}
	first, _ := candidates[0].(map[string]any)
	if first["source"] != "avfan" || first["source_label"] != "AVFan" {
		t.Fatalf("candidate = %#v", first)
	}
	thumbnail, _ := first["thumbnail_url"].(string)
	if !strings.HasPrefix(thumbnail, "/api/movies/"+movie.ID+"/cover?") {
		t.Fatalf("thumbnail = %q", thumbnail)
	}
	serialized := strings.Join([]string{thumbnail, stringOf(body["display_url"])}, " ")
	if strings.Contains(serialized, "img.test") {
		t.Fatalf("response leaked the upstream URL: %q", serialized)
	}
	// Viewing candidates is a read-only preview: it must not create a manual
	// selection or change the version.
	state, err := env.app.Store.MovieCoverState(context.Background(), movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.ManualCandidateID != "" || state.Version != 0 {
		t.Fatalf("candidate view wrote state: %#v", state)
	}
}

func stringOf(value any) string {
	text, _ := value.(string)
	return text
}

func TestCoverSelectionAndRestoreAPI(t *testing.T) {
	env, stub := newCoverEnvironment(t)
	movie := domain.Movie{
		ID: "cover-select", Title: "select", SourceID: "avfan",
		CoverURL: "https://img.test/avfan.jpg",
	}
	seedCoverMovie(t, env, movie)
	stub.serve("https://img.test/avfan.jpg", coverPNG(t, 20, 30))
	importID := registerCover(t, env, movie.ID, "import", "https://img.test/import.jpg")
	stub.serve("https://img.test/import.jpg", coverPNG(t, 22, 33))
	token := env.csrf(t)

	status, body, _ := env.request(t, http.MethodPost, "/api/movies/"+movie.ID+"/cover/select",
		map[string]any{"candidate_id": importID}, token)
	if status != http.StatusOK {
		t.Fatalf("select status = %d body = %#v", status, body)
	}
	if body["manual"] != true || body["selection"] != "manual" || body["saved_source"] != "import" {
		t.Fatalf("selection view = %#v", body)
	}
	version, _ := body["version"].(float64)
	if version < 1 {
		t.Fatalf("version = %#v", body["version"])
	}
	_, _, headers := env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover", nil, "")
	if headers.Get("X-Cover-Source") != "import" {
		t.Fatalf("manual cover source = %q", headers.Get("X-Cover-Source"))
	}
	if headers.Get("Content-Type") != "image/png" {
		t.Fatalf("content type = %q", headers.Get("Content-Type"))
	}

	status, body, _ = env.request(t, http.MethodPost, "/api/movies/"+movie.ID+"/cover/auto", nil, token)
	if status != http.StatusOK {
		t.Fatalf("auto status = %d body = %#v", status, body)
	}
	if body["manual"] != false || body["selection"] != "auto" {
		t.Fatalf("restored view = %#v", body)
	}
	_, _, headers = env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover", nil, "")
	if headers.Get("X-Cover-Source") != "avfan" {
		t.Fatalf("automatic source = %q", headers.Get("X-Cover-Source"))
	}
}

func TestCoverSelectionRejectsForeignOrMissingCandidate(t *testing.T) {
	env, _ := newCoverEnvironment(t)
	seedCoverMovie(t, env, domain.Movie{ID: "cover-own", Title: "own", SourceID: "avfan", CoverURL: "https://img.test/own.jpg"})
	seedCoverMovie(t, env, domain.Movie{ID: "cover-other", Title: "other", SourceID: "avfan"})
	foreignID := registerCover(t, env, "cover-own", "avfan", "https://img.test/own.jpg")
	token := env.csrf(t)
	status, _, _ := env.request(t, http.MethodPost, "/api/movies/cover-other/cover/select",
		map[string]any{"candidate_id": foreignID}, token)
	if status != http.StatusNotFound {
		t.Fatalf("foreign candidate status = %d", status)
	}
	status, _, _ = env.request(t, http.MethodPost, "/api/movies/cover-other/cover/select",
		map[string]any{"candidate_id": "not-a-candidate"}, token)
	if status != http.StatusNotFound {
		t.Fatalf("arbitrary candidate status = %d", status)
	}
	status, _, _ = env.request(t, http.MethodPost, "/api/movies/cover-other/cover/select",
		map[string]any{}, token)
	if status != http.StatusBadRequest {
		t.Fatalf("missing candidate status = %d", status)
	}
}

func TestScreenshotOnlyMovieNeverUsesScreenshotAutomatically(t *testing.T) {
	env, stub := newCoverEnvironment(t)
	movie := domain.Movie{
		ID: "cover-shots-only", Title: "shots only", SourceID: "import",
		Metadata: map[string]any{"screenshots": []string{"https://img.test/only-shot.jpg"}},
	}
	seedCoverMovie(t, env, movie)
	stub.serve("https://img.test/only-shot.jpg", coverPNG(t, 64, 36))
	status, body, _ := env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover/candidates", nil, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d body = %#v", status, body)
	}
	if body["display_status"] != "empty" || stringOf(body["display_url"]) != "" {
		t.Fatalf("automatic display = %#v", body)
	}
	candidates, _ := body["candidates"].([]any)
	if len(candidates) != 1 {
		t.Fatalf("candidates = %#v", candidates)
	}
	shot, _ := candidates[0].(map[string]any)
	if shot["manual_only"] != true || shot["current"] != false || shot["selected"] != false {
		t.Fatalf("screenshot candidate = %#v", shot)
	}
	status, _, _ = env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover", nil, "")
	if status != http.StatusNotFound {
		t.Fatalf("automatic screenshot-only status = %d", status)
	}
	shotID, _ := shot["id"].(string)
	status, _, headers := env.request(t, http.MethodGet,
		"/api/movies/"+movie.ID+"/cover?candidate="+shotID, nil, "")
	if status != http.StatusOK || headers.Get("X-Cover-Source") != "screenshot" {
		t.Fatalf("explicit screenshot status = %d source = %q", status, headers.Get("X-Cover-Source"))
	}
}

func TestCoverProxyFallsBackAndReportsActualSource(t *testing.T) {
	env, stub := newCoverEnvironment(t)
	movie := domain.Movie{
		ID: "cover-fallback", Title: "fallback", SourceID: "avfan",
		CoverURL: "https://img.test/broken.jpg",
	}
	seedCoverMovie(t, env, movie)
	stub.failURL("https://img.test/broken.jpg")
	registerCover(t, env, movie.ID, "import", "https://img.test/fallback.jpg")
	stub.serve("https://img.test/fallback.jpg", coverPNG(t, 18, 27))

	status, _, headers := env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover", nil, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	if headers.Get("X-Cover-Source") != "import" {
		t.Fatalf("fallback source = %q label = %q", headers.Get("X-Cover-Source"), headers.Get("X-Cover-Source-Label"))
	}
	if headers.Get("X-Cover-Fallback") != "1" {
		t.Fatalf("fallback header = %q", headers.Get("X-Cover-Fallback"))
	}
	if stub.callCount("https://img.test/broken.jpg") != 1 {
		t.Fatalf("primary attempts = %d", stub.callCount("https://img.test/broken.jpg"))
	}
	// Falling back must not rewrite the saved candidate or the movie record.
	candidates, err := env.app.Store.MovieCoverCandidates(context.Background(), movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 2 {
		t.Fatalf("candidates = %#v", candidates)
	}
	stored, err := env.app.Store.MovieByID(context.Background(), movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.CoverURL != "https://img.test/broken.jpg" {
		t.Fatalf("fallback rewrote the movie cover: %q", stored.CoverURL)
	}
}

func TestCoverProxyCachesAndHandlesHead(t *testing.T) {
	env, stub := newCoverEnvironment(t)
	movie := domain.Movie{
		ID: "cover-cache", Title: "cache", SourceID: "avfan",
		CoverURL: "https://img.test/cached.jpg",
	}
	seedCoverMovie(t, env, movie)
	stub.serve("https://img.test/cached.jpg", coverPNG(t, 16, 24))
	status, _, headers := env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover", nil, "")
	if status != http.StatusOK || headers.Get("X-Cover-Cache") != "" {
		t.Fatalf("first status = %d cache = %q", status, headers.Get("X-Cover-Cache"))
	}
	status, _, headers = env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover", nil, "")
	if status != http.StatusOK || headers.Get("X-Cover-Cache") != "hit" {
		t.Fatalf("second status = %d cache = %q", status, headers.Get("X-Cover-Cache"))
	}
	if stub.callCount("https://img.test/cached.jpg") != 1 {
		t.Fatalf("upstream calls = %d", stub.callCount("https://img.test/cached.jpg"))
	}
	status, _, _ = env.request(t, http.MethodHead, "/api/movies/"+movie.ID+"/cover", nil, "")
	if status != http.StatusOK {
		t.Fatalf("HEAD status = %d", status)
	}
	if stub.callCount("https://img.test/cached.jpg") != 1 {
		t.Fatalf("HEAD refetched upstream: %d", stub.callCount("https://img.test/cached.jpg"))
	}
}

func TestCoverProxyRejectsArbitraryCandidate(t *testing.T) {
	env, _ := newCoverEnvironment(t)
	movie := domain.Movie{
		ID: "cover-arbitrary", Title: "arbitrary", SourceID: "avfan",
		CoverURL: "https://img.test/real.jpg",
	}
	seedCoverMovie(t, env, movie)
	status, _, _ := env.request(t, http.MethodGet,
		"/api/movies/"+movie.ID+"/cover?candidate=deadbeef", nil, "")
	if status != http.StatusNotFound {
		t.Fatalf("status = %d", status)
	}
}

func TestCoverProxyRejectsPrivateAddressesByDefault(t *testing.T) {
	env := newEnvironment(t, nil)
	movie := domain.Movie{
		ID: "cover-private", Title: "private", SourceID: "import",
		CoverURL: "http://127.0.0.1:9/cover.jpg",
	}
	seedCoverMovie(t, env, movie)
	status, _, _ := env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover", nil, "")
	if status != http.StatusBadGateway {
		t.Fatalf("private target status = %d", status)
	}
}

func TestScreenshotCandidatesAreManualOnly(t *testing.T) {
	env, stub := newCoverEnvironment(t)
	movie := domain.Movie{
		ID: "cover-shots", Title: "shots", SourceID: "avfan",
		CoverURL: "https://img.test/poster.jpg",
		Metadata: map[string]any{"screenshots": []string{"https://img.test/shot.jpg"}},
	}
	seedCoverMovie(t, env, movie)
	stub.serve("https://img.test/poster.jpg", coverPNG(t, 20, 30))
	stub.serve("https://img.test/shot.jpg", coverPNG(t, 64, 36))
	status, body, _ := env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover/candidates", nil, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d body = %#v", status, body)
	}
	if body["display_source"] != "avfan" {
		t.Fatalf("automatic display source = %#v", body["display_source"])
	}
	candidates, _ := body["candidates"].([]any)
	if len(candidates) != 2 {
		t.Fatalf("candidates = %#v", candidates)
	}
	var screenshot map[string]any
	for _, raw := range candidates {
		item, _ := raw.(map[string]any)
		if item["source"] == "screenshot" {
			screenshot = item
		}
	}
	if screenshot == nil || screenshot["manual_only"] != true || screenshot["current"] != false {
		t.Fatalf("screenshot candidate = %#v", screenshot)
	}
	shotID, _ := screenshot["id"].(string)
	status, _, headers := env.request(t, http.MethodGet,
		"/api/movies/"+movie.ID+"/cover?candidate="+shotID, nil, "")
	if status != http.StatusOK || headers.Get("X-Cover-Source") != "screenshot" {
		t.Fatalf("manual screenshot preview status = %d source = %q", status, headers.Get("X-Cover-Source"))
	}
	// Previewing a screenshot must not make it the automatic cover.
	_, _, headers = env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover", nil, "")
	if headers.Get("X-Cover-Source") != "avfan" {
		t.Fatalf("screenshot leaked into automatic selection: %q", headers.Get("X-Cover-Source"))
	}
}

func coverCandidateCount(t *testing.T, env *testEnvironment, movieID string) int {
	t.Helper()
	var count int
	if err := env.app.Store.DB().QueryRowContext(context.Background(),
		`SELECT count(*) FROM movie_cover_candidates WHERE movie_id = $1`, movieID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestLegacyCoverStaysSelectableWithoutWrites(t *testing.T) {
	env, stub := newCoverEnvironment(t)
	movie := domain.Movie{
		ID: "legacy-avfan", Title: "legacy", SourceID: "avfan",
		CoverURL: "https://img.test/legacy-avfan.jpg", URL: "https://avfan.test/detail/9",
		Metadata: map[string]any{"field_authorship": map[string]any{"cover_url": "avfan"}},
	}
	seedCoverMovie(t, env, movie)
	// Simulate a row that predates the candidate table: the cover is still in
	// movies.cover_url but no candidate row was ever written.
	if _, err := env.app.Store.DB().ExecContext(context.Background(),
		`DELETE FROM movie_cover_candidates WHERE movie_id = $1`, movie.ID); err != nil {
		t.Fatal(err)
	}
	// A low-priority import is the first write after the upgrade. Its cover is
	// fill-only, so movies.cover_url keeps the AVFan address while the import
	// URL becomes a candidate.
	imported := domain.Movie{
		ID: movie.ID, SourceID: "import",
		CoverURL: "https://img.test/import-later.jpg",
	}
	if err := env.app.Store.UpsertMovie(context.Background(), &imported); err != nil {
		t.Fatal(err)
	}
	stub.serve("https://img.test/legacy-avfan.jpg", coverPNG(t, 20, 30))
	stub.serve("https://img.test/import-later.jpg", coverPNG(t, 21, 31))
	before := coverCandidateCount(t, env, movie.ID)
	var beforeUpdated time.Time
	if err := env.app.Store.DB().QueryRowContext(context.Background(),
		`SELECT updated_at FROM movies WHERE id = $1`, movie.ID).Scan(&beforeUpdated); err != nil {
		t.Fatal(err)
	}

	status, body, _ := env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover/candidates", nil, "")
	if status != http.StatusOK {
		t.Fatalf("candidate status = %d body = %#v", status, body)
	}
	if body["display_source"] != "avfan" {
		t.Fatalf("legacy AVFan candidate was not selected: %#v", body)
	}
	legacyID := cover.CandidateID("avfan", "https://img.test/legacy-avfan.jpg")
	foundLegacy := false
	for _, raw := range body["candidates"].([]any) {
		candidate, _ := raw.(map[string]any)
		if candidate["id"] == legacyID {
			foundLegacy = true
		}
	}
	if !foundLegacy {
		t.Fatalf("candidate panel hid the legacy cover: %#v", body["candidates"])
	}

	status, _, headers := env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover", nil, "")
	if status != http.StatusOK || headers.Get("X-Cover-Source") != "avfan" {
		t.Fatalf("legacy cover status = %d source = %q", status, headers.Get("X-Cover-Source"))
	}
	status, _, headers = env.request(t, http.MethodHead, "/api/movies/"+movie.ID+"/cover", nil, "")
	if status != http.StatusOK || headers.Get("X-Cover-Candidate") != legacyID {
		t.Fatalf("HEAD status = %d candidate = %q", status, headers.Get("X-Cover-Candidate"))
	}
	if after := coverCandidateCount(t, env, movie.ID); after != before {
		t.Fatalf("read-only cover views wrote candidates: %d -> %d", before, after)
	}
	var afterUpdated time.Time
	if err := env.app.Store.DB().QueryRowContext(context.Background(),
		`SELECT updated_at FROM movies WHERE id = $1`, movie.ID).Scan(&afterUpdated); err != nil {
		t.Fatal(err)
	}
	if !afterUpdated.Equal(beforeUpdated) {
		t.Fatal("read-only cover views changed the movie row")
	}
	var stateRows int
	if err := env.app.Store.DB().QueryRowContext(context.Background(),
		`SELECT count(*) FROM movie_cover_state WHERE movie_id = $1`, movie.ID).Scan(&stateRows); err != nil {
		t.Fatal(err)
	}
	if stateRows != 0 {
		t.Fatalf("read-only cover views wrote state rows: %d", stateRows)
	}
}

func TestUntrackedLegacyCoverSurvivesFirstImportWrite(t *testing.T) {
	env, stub := newCoverEnvironment(t)
	legacyURL := "https://img.test/untracked-legacy.jpg"
	// A row written before provenance existed: a cover value but no source id
	// and no authorship metadata.
	movie := domain.Movie{ID: "untracked-legacy", Title: "legacy", CoverURL: legacyURL}
	seedCoverMovie(t, env, movie)
	if _, err := env.app.Store.DB().ExecContext(context.Background(),
		`DELETE FROM movie_cover_candidates WHERE movie_id = $1`, movie.ID); err != nil {
		t.Fatal(err)
	}
	// First post-upgrade write comes from a low-priority import. It is fill-only,
	// so the stored cover must stay, and the original URL must remain a usable
	// candidate instead of being replaced by the import's image.
	imported := domain.Movie{
		ID: movie.ID, SourceID: "import", CoverURL: "https://img.test/new-import.jpg",
	}
	if err := env.app.Store.UpsertMovie(context.Background(), &imported); err != nil {
		t.Fatal(err)
	}
	stub.serve(legacyURL, coverPNG(t, 20, 30))
	stub.serve("https://img.test/new-import.jpg", coverPNG(t, 21, 31))
	status, body, _ := env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover/candidates", nil, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d body = %#v", status, body)
	}
	legacyID := cover.CandidateID("unknown", legacyURL)
	if body["saved_candidate_id"] != legacyID {
		t.Fatalf("legacy cover lost its automatic precedence: %#v", body)
	}
	found := false
	for _, raw := range body["candidates"].([]any) {
		candidate, _ := raw.(map[string]any)
		if candidate["id"] == legacyID {
			found = true
		}
	}
	if !found {
		t.Fatalf("candidate panel hid the legacy cover: %#v", body["candidates"])
	}
	status, _, headers := env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover", nil, "")
	if status != http.StatusOK || headers.Get("X-Cover-Candidate") != legacyID {
		t.Fatalf("legacy cover status = %d candidate = %q", status, headers.Get("X-Cover-Candidate"))
	}
	stored, err := env.app.Store.MovieByID(context.Background(), movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.CoverURL != legacyURL {
		t.Fatalf("import overwrote the legacy cover: %q", stored.CoverURL)
	}
}

func TestScreenshotPreviewDoesNotPersistCandidates(t *testing.T) {
	env, stub := newCoverEnvironment(t)
	movie := domain.Movie{
		ID: "preview-shots", Title: "preview", SourceID: "import",
		Metadata: map[string]any{"screenshots": []string{"https://img.test/preview-shot.jpg"}},
	}
	seedCoverMovie(t, env, movie)
	stub.serve("https://img.test/preview-shot.jpg", coverPNG(t, 64, 36))
	status, body, _ := env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover/candidates", nil, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d body = %#v", status, body)
	}
	candidates, _ := body["candidates"].([]any)
	if len(candidates) != 1 {
		t.Fatalf("candidates = %#v", candidates)
	}
	shot, _ := candidates[0].(map[string]any)
	shotID, _ := shot["id"].(string)
	status, _, _ = env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover?candidate="+shotID, nil, "")
	if status != http.StatusOK {
		t.Fatalf("preview status = %d", status)
	}
	if count := coverCandidateCount(t, env, movie.ID); count != 0 {
		t.Fatalf("preview persisted %d candidates", count)
	}
	// Confirming the preview is the point where the candidate becomes durable.
	status, _, _ = env.request(t, http.MethodPost, "/api/movies/"+movie.ID+"/cover/select",
		map[string]any{"candidate_id": shotID}, env.csrf(t))
	if status != http.StatusOK {
		t.Fatalf("select status = %d", status)
	}
	if count := coverCandidateCount(t, env, movie.ID); count != 1 {
		t.Fatalf("confirmation did not persist the candidate: %d", count)
	}
}

func TestCoverSelectionRejectsUnusableCandidateAndKeepsVersion(t *testing.T) {
	env, stub := newCoverEnvironment(t)
	movie := domain.Movie{
		ID: "select-unusable", Title: "unusable", SourceID: "avfan",
		CoverURL: "https://img.test/good.jpg",
	}
	seedCoverMovie(t, env, movie)
	stub.serve("https://img.test/good.jpg", coverPNG(t, 20, 30))
	badID := registerCover(t, env, movie.ID, "import", "https://img.test/broken.jpg")
	stub.failURL("https://img.test/broken.jpg")
	goodID := cover.CandidateID("avfan", "https://img.test/good.jpg")
	token := env.csrf(t)
	status, body, _ := env.request(t, http.MethodPost, "/api/movies/"+movie.ID+"/cover/select",
		map[string]any{"candidate_id": goodID, "version": 0}, token)
	if status != http.StatusOK {
		t.Fatalf("initial select status = %d body = %#v", status, body)
	}
	version, _ := body["version"].(float64)
	status, _, _ = env.request(t, http.MethodPost, "/api/movies/"+movie.ID+"/cover/select",
		map[string]any{"candidate_id": badID, "version": version}, token)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("unusable candidate status = %d", status)
	}
	state, err := env.app.Store.MovieCoverState(context.Background(), movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.ManualCandidateID != goodID || int64(version) != state.Version {
		t.Fatalf("failed selection changed state: %#v", state)
	}
	// A stale version is refused as a conflict, not silently applied. The
	// candidate itself is usable so the version check is what rejects it.
	status, _, _ = env.request(t, http.MethodPost, "/api/movies/"+movie.ID+"/cover/select",
		map[string]any{"candidate_id": goodID, "version": 0}, token)
	if status != http.StatusConflict {
		t.Fatalf("stale selection status = %d", status)
	}
}

func TestLegacyCrawledCoverSurvivesFirstPrimaryOverwrite(t *testing.T) {
	env, stub := newCoverEnvironment(t)
	ctx := context.Background()
	movieID := "legacy-upgrade"
	oldURL := "https://old.avfan.example/legacy.jpg"
	newURL := "https://new.avfan.example/fresh.jpg"
	// The v0.3.25 shape: a crawled cover_url with no candidate table row and no
	// field_authorship at all.
	if _, err := env.app.Store.DB().ExecContext(ctx, `
		INSERT INTO movies(id, normalized_code, title, cover_url, metadata_json, created_at, updated_at)
		VALUES($1, 'LEG-001', 'legacy', $2, '{}'::jsonb, now(), now())`, movieID, oldURL); err != nil {
		t.Fatal(err)
	}
	stub.serve(oldURL, coverPNG(t, 20, 30))
	stub.serve(newURL, coverPNG(t, 20, 31))
	stub.failURL(newURL)

	// A normal AVFan discovery write replaces the stored value.
	update := domain.Movie{
		ID: movieID, NormalizedCode: "LEG-001", Title: "legacy",
		SourceID: "avfan", CoverURL: newURL, URL: "https://avfan.example/v/legacy",
	}
	if err := env.app.Store.UpsertMovie(ctx, &update); err != nil {
		t.Fatal(err)
	}
	oldID := cover.CandidateID("avfan", oldURL)
	candidates, err := env.app.Store.MovieCoverCandidates(ctx, movieID)
	if err != nil {
		t.Fatal(err)
	}
	foundOld := false
	for _, candidate := range candidates {
		if candidate.ID == oldID {
			foundOld = true
			if candidate.Source != "avfan" {
				t.Fatalf("legacy cover attributed to %q, want avfan", candidate.Source)
			}
		}
	}
	if !foundOld {
		t.Fatalf("the overwritten cover was not preserved: %#v", candidates)
	}

	// The new AVFan image fails; the original crawled image still displays.
	status, _, headers := env.request(t, http.MethodGet, "/api/movies/"+movieID+"/cover", nil, "")
	if status != http.StatusOK {
		t.Fatalf("fallback cover status = %d", status)
	}
	if headers.Get("X-Cover-Candidate") != oldID || headers.Get("X-Cover-Fallback") != "1" {
		t.Fatalf("fallback headers = candidate %q fallback %q",
			headers.Get("X-Cover-Candidate"), headers.Get("X-Cover-Fallback"))
	}

	// Once the new AVFan URL works again it becomes the current cover without a
	// restart: a successful explicit fetch clears the recorded failure.
	stub.mu.Lock()
	delete(stub.fail, newURL)
	stub.mu.Unlock()
	newID := cover.CandidateID("avfan", newURL)
	if status, _, _ := env.request(t, http.MethodGet,
		"/api/movies/"+movieID+"/cover?candidate="+newID, nil, ""); status != http.StatusOK {
		t.Fatalf("recovery fetch status = %d", status)
	}
	status, _, headers = env.request(t, http.MethodGet, "/api/movies/"+movieID+"/cover", nil, "")
	if status != http.StatusOK || headers.Get("X-Cover-Candidate") != newID ||
		headers.Get("X-Cover-Fallback") == "1" {
		t.Fatalf("recovered cover status=%d candidate=%q fallback=%q",
			status, headers.Get("X-Cover-Candidate"), headers.Get("X-Cover-Fallback"))
	}
}

func TestCoverCardsFallBackAfterExplicitCandidateFailure(t *testing.T) {
	env, stub := newCoverEnvironment(t)
	avfanURL := "https://avfan.example/list-fallback.jpg"
	importURL := "https://sehuatang.invalid/list-fallback.jpg"
	movie := domain.Movie{
		ID: "list-fallback", Title: "list fallback", SourceID: "avfan",
		CoverURL: avfanURL,
	}
	seedCoverMovie(t, env, movie)
	importID := registerCover(t, env, movie.ID, "import", importURL)
	stub.serve(importURL, coverPNG(t, 24, 36))
	stub.failURL(avfanURL)

	status, body, _ := env.request(t, http.MethodGet, "/api/movies/covers?ids="+movie.ID, nil, "")
	if status != http.StatusOK {
		t.Fatalf("batch status = %d body = %#v", status, body)
	}
	covers, _ := body["covers"].(map[string]any)
	card, _ := covers[movie.ID].(map[string]any)
	avfanID := cover.CandidateID("avfan", avfanURL)
	if card["candidate_id"] != avfanID {
		t.Fatalf("cold card = %#v, want the higher-priority AVFan candidate", card)
	}
	if fallbacks, _ := card["fallbacks"].([]any); len(fallbacks) == 0 {
		t.Fatalf("batch did not expose a fallback candidate: %#v", card)
	}
	imageURL := stringOf(card["url"])
	status, _, headers := env.request(t, http.MethodGet, imageURL, nil, "")
	if status != http.StatusOK {
		t.Fatalf("card image status = %d", status)
	}
	if headers.Get("X-Cover-Candidate") != importID || headers.Get("X-Cover-Fallback") != "1" {
		t.Fatalf("card fallback headers = candidate %q fallback %q",
			headers.Get("X-Cover-Candidate"), headers.Get("X-Cover-Fallback"))
	}

	stub.serve(avfanURL, coverPNG(t, 20, 30))
	stub.mu.Lock()
	delete(stub.fail, avfanURL)
	stub.mu.Unlock()
	if status, _, _ := env.request(t, http.MethodGet,
		"/api/movies/"+movie.ID+"/cover?candidate="+avfanID, nil, ""); status != http.StatusOK {
		t.Fatalf("AVFan recovery fetch status = %d", status)
	}
	status, body, _ = env.request(t, http.MethodGet, "/api/movies/covers?ids="+movie.ID, nil, "")
	if status != http.StatusOK {
		t.Fatalf("second batch status = %d", status)
	}
	covers, _ = body["covers"].(map[string]any)
	card, _ = covers[movie.ID].(map[string]any)
	if card["candidate_id"] != avfanID {
		t.Fatalf("recovered card = %#v, want the AVFan candidate", card)
	}
	status, _, headers = env.request(t, http.MethodGet, stringOf(card["url"]), nil, "")
	if status != http.StatusOK || headers.Get("X-Cover-Candidate") != avfanID || headers.Get("X-Cover-Fallback") == "1" {
		t.Fatalf("recovered card image status=%d candidate=%q fallback=%q",
			status, headers.Get("X-Cover-Candidate"), headers.Get("X-Cover-Fallback"))
	}
}

func TestCoverFallbackSkipsManyKnownFailedHighPriorityCandidates(t *testing.T) {
	env, stub := newCoverEnvironment(t)
	workingURL := "https://sehuatang.invalid/working.jpg"
	movie := domain.Movie{ID: "failed-budget", Title: "budget", SourceID: "import"}
	seedCoverMovie(t, env, movie)
	workingID := registerCover(t, env, movie.ID, "import", workingURL)
	stub.serve(workingURL, coverPNG(t, 16, 24))
	ctx := context.Background()
	failed := 0
	for index := 0; index < 5; index++ {
		rawURL := "https://avfan.example/dead-" + strconv.Itoa(index) + ".jpg"
		id := registerCover(t, env, movie.ID, "avfan", rawURL)
		stub.failURL(rawURL)
		if _, err := env.app.CoverProxy.Fetch(ctx, movie.ID, id, "avfan", rawURL, ""); err == nil {
			t.Fatalf("dead candidate %d unexpectedly fetched", index)
		}
		failed++
	}
	status, _, headers := env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover", nil, "")
	if status != http.StatusOK {
		t.Fatalf("%d known-failed high-priority candidates exhausted the budget: status=%d", failed, status)
	}
	if headers.Get("X-Cover-Candidate") != workingID || stub.callCount(workingURL) == 0 {
		t.Fatalf("fallback candidate = %q calls=%d", headers.Get("X-Cover-Candidate"), stub.callCount(workingURL))
	}
}

func TestCoverSelectionRejectsTruncatedImage(t *testing.T) {
	env, stub := newCoverEnvironment(t)
	movie := domain.Movie{ID: "select-truncated", Title: "truncated", SourceID: "avfan"}
	seedCoverMovie(t, env, movie)
	full := coverPNG(t, 40, 60)
	truncated := full[:33] // complete IHDR, no image body or IEND
	rawURL := "https://img.test/truncated.png"
	stub.serve(rawURL, truncated)
	candidateID := registerCover(t, env, movie.ID, "avfan", rawURL)
	token := env.csrf(t)
	status, _, _ := env.request(t, http.MethodPost, "/api/movies/"+movie.ID+"/cover/select",
		map[string]any{"candidate_id": candidateID, "version": 0}, token)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("truncated candidate status = %d", status)
	}
	state, err := env.app.Store.MovieCoverState(context.Background(), movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.ManualCandidateID != "" || state.Version != 0 {
		t.Fatalf("truncated image was saved: %#v", state)
	}
}

func TestCoverCardsResolveInOneBatch(t *testing.T) {
	env, _ := newCoverEnvironment(t)
	withCover := domain.Movie{
		ID: "batch-with", Title: "with", SourceID: "avfan",
		CoverURL: "https://img.test/batch.jpg",
	}
	withoutCover := domain.Movie{ID: "batch-without", Title: "without", SourceID: "import"}
	seedCoverMovie(t, env, withCover)
	seedCoverMovie(t, env, withoutCover)
	before := coverCandidateCount(t, env, withCover.ID)
	status, body, _ := env.request(t, http.MethodGet,
		"/api/movies/covers?ids="+withCover.ID+","+withoutCover.ID, nil, "")
	if status != http.StatusOK {
		t.Fatalf("batch status = %d body = %#v", status, body)
	}
	covers, _ := body["covers"].(map[string]any)
	withCard, _ := covers[withCover.ID].(map[string]any)
	if withCard["candidate_id"] != cover.CandidateID("avfan", "https://img.test/batch.jpg") {
		t.Fatalf("with-cover card = %#v", withCard)
	}
	if !strings.HasPrefix(stringOf(withCard["url"]), "/api/movies/"+withCover.ID+"/cover?") {
		t.Fatalf("with-cover url = %#v", withCard["url"])
	}
	withoutCard, _ := covers[withoutCover.ID].(map[string]any)
	if stringOf(withoutCard["url"]) != "" || withoutCard["status"] != "empty" {
		t.Fatalf("without-cover card = %#v", withoutCard)
	}
	if after := coverCandidateCount(t, env, withCover.ID); after != before {
		t.Fatalf("batch resolution wrote candidates: %d -> %d", before, after)
	}
}

// testWebP is a complete 4x6 lossless WebP (cwebp output): the format the
// proxy advertises, but which the standard library cannot fully decode.
func testWebP(t *testing.T) []byte {
	t.Helper()
	const encoded = "UklGRioAAABXRUJQVlA4TB0AAAAvA0ABALkKRPQ/dhHR/4BAIAlnf8oRhmfwIikpFgA="
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func corruptWebP(t *testing.T) []byte {
	t.Helper()
	data := testWebP(t)
	// Keep the RIFF size and VP8L header intact; corrupt only the compressed
	// stream so a header check would still accept it.
	for index := 25; index < len(data); index++ {
		data[index] = 0xFF
	}
	return data
}

func TestCandidatePreviewIsExactAndListOptsIntoFallback(t *testing.T) {
	env, stub := newCoverEnvironment(t)
	avfanURL := "https://avfan.example/exact-preview.jpg"
	importURL := "https://sehuatang.invalid/exact-fallback.jpg"
	movie := domain.Movie{
		ID: "exact-preview", Title: "exact preview", SourceID: "avfan",
		CoverURL: avfanURL,
	}
	seedCoverMovie(t, env, movie)
	badID := cover.CandidateID("avfan", avfanURL)
	goodID := registerCover(t, env, movie.ID, "import", importURL)
	stub.failURL(avfanURL)
	stub.serve(importURL, coverPNG(t, 24, 36))

	// The panel's thumbnail and original URLs are exact candidate requests.
	status, body, _ := env.request(t, http.MethodGet, "/api/movies/"+movie.ID+"/cover/candidates", nil, "")
	if status != http.StatusOK {
		t.Fatalf("candidates status = %d body = %#v", status, body)
	}
	candidates, _ := body["candidates"].([]any)
	var badView, goodView map[string]any
	for _, raw := range candidates {
		item, _ := raw.(map[string]any)
		switch item["id"] {
		case badID:
			badView = item
		case goodID:
			goodView = item
		}
	}
	if badView == nil || goodView == nil {
		t.Fatalf("candidates = %#v", candidates)
	}
	for _, key := range []string{"thumbnail_url", "original_url"} {
		if strings.Contains(stringOf(badView[key]), "fallback=1") {
			t.Fatalf("candidate %s is not exact: %q", key, badView[key])
		}
	}

	// List cards explicitly opt into fallback after the first choice fails.
	status, body, _ = env.request(t, http.MethodGet, "/api/movies/covers?ids="+movie.ID, nil, "")
	if status != http.StatusOK {
		t.Fatalf("batch status = %d body = %#v", status, body)
	}
	covers, _ := body["covers"].(map[string]any)
	card, _ := covers[movie.ID].(map[string]any)
	if card["candidate_id"] != badID || !strings.Contains(stringOf(card["url"]), "fallback=1") {
		t.Fatalf("cold card = %#v, want the explicit list fallback mode", card)
	}
	status, _, headers := env.request(t, http.MethodGet, stringOf(card["url"]), nil, "")
	if status != http.StatusOK || headers.Get("X-Cover-Candidate") != goodID ||
		headers.Get("X-Cover-Fallback") != "1" {
		t.Fatalf("list fallback status=%d candidate=%q fallback=%q",
			status, headers.Get("X-Cover-Candidate"), headers.Get("X-Cover-Fallback"))
	}

	// The same failed candidate requested exactly (as the dialog preview does)
	// must be rejected instead of silently returning the other candidate.
	status, body, headers = env.request(t, http.MethodGet,
		"/api/movies/"+movie.ID+"/cover?candidate="+badID, nil, "")
	if status == http.StatusOK {
		t.Fatalf("exact bad preview returned %d with candidate %q", status, headers.Get("X-Cover-Candidate"))
	}
	if headers.Get("X-Cover-Candidate") != "" || headers.Get("X-Cover-Fallback") == "1" {
		t.Fatalf("rejected preview leaked another candidate: candidate=%q fallback=%q",
			headers.Get("X-Cover-Candidate"), headers.Get("X-Cover-Fallback"))
	}
	if len(body) != 0 && body["candidate_id"] != nil {
		t.Fatalf("rejected preview body named a candidate: %#v", body)
	}

	status, _, headers = env.request(t, http.MethodGet,
		"/api/movies/"+movie.ID+"/cover?candidate="+goodID, nil, "")
	if status != http.StatusOK || headers.Get("X-Cover-Candidate") != goodID ||
		headers.Get("X-Cover-Fallback") == "1" {
		t.Fatalf("exact good preview status=%d candidate=%q fallback=%q",
			status, headers.Get("X-Cover-Candidate"), headers.Get("X-Cover-Fallback"))
	}
}

func TestValidWebPIsBrowsableAndSavable(t *testing.T) {
	env, stub := newCoverEnvironment(t)
	movie := domain.Movie{ID: "webp-valid", Title: "webp", SourceID: "avfan"}
	seedCoverMovie(t, env, movie)
	rawURL := "https://img.test/valid.webp"
	stub.serve(rawURL, testWebP(t))
	candidateID := registerCover(t, env, movie.ID, "avfan", rawURL)

	status, _, headers := env.request(t, http.MethodGet,
		"/api/movies/"+movie.ID+"/cover?candidate="+candidateID, nil, "")
	if status != http.StatusOK || headers.Get("Content-Type") != "image/webp" {
		t.Fatalf("valid WebP preview status=%d type=%q", status, headers.Get("Content-Type"))
	}
	status, _, _ = env.request(t, http.MethodPost, "/api/movies/"+movie.ID+"/cover/select",
		map[string]any{"candidate_id": candidateID, "version": 0}, env.csrf(t))
	if status != http.StatusOK {
		t.Fatalf("valid WebP selection status = %d", status)
	}
	state, err := env.app.Store.MovieCoverState(context.Background(), movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.ManualCandidateID != candidateID || state.Version != 1 {
		t.Fatalf("valid WebP was not saved: %#v", state)
	}
}

func TestCorruptWebPIsRejectedWithoutChangingSelection(t *testing.T) {
	env, stub := newCoverEnvironment(t)
	movie := domain.Movie{ID: "webp-corrupt", Title: "webp corrupt", SourceID: "avfan"}
	seedCoverMovie(t, env, movie)
	validURL := "https://img.test/valid-selection.webp"
	corruptURL := "https://img.test/corrupt.webp"
	stub.serve(validURL, testWebP(t))
	stub.serve(corruptURL, corruptWebP(t))
	validID := registerCover(t, env, movie.ID, "avfan", validURL)
	corruptID := registerCover(t, env, movie.ID, "avfan", corruptURL)
	token := env.csrf(t)
	status, _, _ := env.request(t, http.MethodPost, "/api/movies/"+movie.ID+"/cover/select",
		map[string]any{"candidate_id": validID, "version": 0}, token)
	if status != http.StatusOK {
		t.Fatalf("initial selection status = %d", status)
	}
	status, _, _ = env.request(t, http.MethodPost, "/api/movies/"+movie.ID+"/cover/select",
		map[string]any{"candidate_id": corruptID, "version": 1}, token)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("corrupt WebP selection status = %d", status)
	}
	state, err := env.app.Store.MovieCoverState(context.Background(), movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.ManualCandidateID != validID || state.Version != 1 {
		t.Fatalf("corrupt WebP changed the saved selection: %#v", state)
	}
}
