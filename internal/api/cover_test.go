package api_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"strings"
	"sync"
	"testing"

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
		Header: http.Header{"Content-Type": []string{"image/png"}},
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
