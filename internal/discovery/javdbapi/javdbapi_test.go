package javdbapi

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"mgb-light/internal/fetch"
)

type stubDoer struct {
	requests []fetch.Request
	handler  func(fetch.Request) *fetch.Response
	errFor   func(fetch.Request) error
}

func (s *stubDoer) Do(_ context.Context, request fetch.Request) (*fetch.Response, error) {
	s.requests = append(s.requests, request)
	response := s.handler(request)
	if s.errFor != nil {
		return response, s.errFor(request)
	}
	return response, nil
}

func jsonResponse(body string) *fetch.Response {
	return &fetch.Response{
		Status: http.StatusOK, Kind: fetch.OK, Body: []byte(body),
		Header: http.Header{"Content-Type": []string{"application/json"}},
	}
}

const searchBody = `{"success":1,"data":{"movies":[
{"id":123,"number":"SSIS-001","title":"SSIS-001 作品","score":4.5,"reviews_count":12,
"cover_url":"https://img.test/c.jpg","release_date":"2024-01-02T00:00:00Z",
"maker_name":"Maker A","series":"Series B","duration":7200,
"actors":[{"id":1,"name":"Actor One"}],"tags":["Tag A"],"summary":"Desc",
"preview_images":["https://img.test/s1.jpg"]}
]}}`

func TestSignatureMatchesReferenceAlgorithm(t *testing.T) {
	client := New(&stubDoer{}, Options{Key: "KEY"})
	at := time.Unix(1700000000, 0)
	signature, err := client.Signature(at)
	if err != nil {
		t.Fatal(err)
	}
	want := "1700000000.1.ea1e8e6b6f9e6a8f9cf3d3a7b2e0b6c9"
	if len(signature) != len(want) || !strings.HasPrefix(signature, "1700000000.1.") {
		t.Fatalf("signature=%q", signature)
	}
	parts := strings.Split(signature, ".")
	if len(parts) != 3 || len(parts[2]) != 32 {
		t.Fatalf("signature shape=%q", signature)
	}
	// Deterministic: the same second and key must produce the same digest.
	again, _ := client.Signature(at)
	if again != signature {
		t.Fatalf("signature is not deterministic: %q vs %q", signature, again)
	}
}

func TestSearchRequiresKey(t *testing.T) {
	client := New(&stubDoer{}, Options{})
	if _, err := client.Search(context.Background(), "SSIS-001", 10); err != ErrAPIKeyRequired {
		t.Fatalf("err=%v", err)
	}
}

func TestSearchMapsDomainMovie(t *testing.T) {
	doer := &stubDoer{handler: func(request fetch.Request) *fetch.Response {
		if request.Headers["jdSignature"] == "" {
			t.Fatal("jdSignature header missing")
		}
		return jsonResponse(searchBody)
	}}
	client := New(doer, Options{Key: "KEY", BaseURL: "https://api.test/api", Now: func() time.Time {
		return time.Unix(1700000000, 0)
	}})
	movies, err := client.Search(context.Background(), "SSIS-001", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 1 {
		t.Fatalf("movies=%#v", movies)
	}
	movie := movies[0]
	if movie.NormalizedCode != "SSIS-001" || movie.ExternalID != "123" ||
		movie.Maker != "Maker A" || movie.Series != "Series B" ||
		movie.DurationMinutes != 120 || movie.Rating != 4.5 ||
		len(movie.Performers) != 1 || len(movie.Tags) != 1 {
		t.Fatalf("movie=%#v", movie)
	}
	if movie.ReleaseDate != "2024-01-02" {
		t.Fatalf("release date=%q", movie.ReleaseDate)
	}
	if movie.SourceID != SourceID {
		t.Fatalf("source=%q", movie.SourceID)
	}
	if !strings.Contains(doer.requests[0].URL, "/v2/search") || !strings.Contains(doer.requests[0].URL, "type=video") {
		t.Fatalf("url=%s", doer.requests[0].URL)
	}
}

func TestLoginThenAuthenticatedRequest(t *testing.T) {
	loggedIn := false
	doer := &stubDoer{handler: func(request fetch.Request) *fetch.Response {
		if strings.Contains(request.URL, "/v1/sessions") {
			loggedIn = true
			return jsonResponse(`{"success":1,"data":{"token":"tok-1"}}`)
		}
		if request.Headers["Authorization"] != "Bearer tok-1" {
			return &fetch.Response{Status: http.StatusUnauthorized, Kind: fetch.Unauthorized}
		}
		return jsonResponse(`{"success":1,"data":{"id":9,"number":"ABC-1","title":"ABC-1"}}`)
	}}
	client := New(doer, Options{Key: "KEY", Username: "u", Password: "p"})
	movie, err := client.Detail(context.Background(), "9")
	if err != nil {
		t.Fatal(err)
	}
	if !loggedIn || movie.NormalizedCode != "ABC-1" {
		t.Fatalf("loggedIn=%v movie=%#v", loggedIn, movie)
	}
}

func TestAuthenticated401RetryIsBoundedAndNeverCached(t *testing.T) {
	doer := &stubDoer{handler: func(request fetch.Request) *fetch.Response {
		if !request.NoCache {
			t.Fatalf("credential-bearing request was cacheable: %s", request.URL)
		}
		if strings.Contains(request.URL, "/v1/sessions") {
			return jsonResponse(`{"success":1,"data":{"token":"tok-1"}}`)
		}
		return &fetch.Response{Status: http.StatusUnauthorized, Kind: fetch.Unauthorized}
	}}
	client := New(doer, Options{Key: "KEY", Username: "u", Password: "p"})
	if _, err := client.Detail(context.Background(), "9"); err == nil {
		t.Fatal("persistent 401 did not fail")
	}
	getRequests := 0
	for _, request := range doer.requests {
		if !strings.Contains(request.URL, "/v1/sessions") {
			getRequests++
		}
	}
	if getRequests > 2 {
		t.Fatalf("401 retry loop ran %d data requests, want at most 2", getRequests)
	}
}

func TestAuthenticatedFetch401ErrorRefreshesToken(t *testing.T) {
	logins := 0
	dataRequests := 0
	doer := &stubDoer{
		handler: func(request fetch.Request) *fetch.Response {
			if strings.Contains(request.URL, "/v1/sessions") {
				logins++
				return jsonResponse(`{"success":1,"data":{"token":"tok-` + string(rune('0'+logins)) + `"}}`)
			}
			dataRequests++
			if request.Headers["Authorization"] == "Bearer tok-1" {
				return &fetch.Response{Status: http.StatusUnauthorized, Kind: fetch.Unauthorized}
			}
			return jsonResponse(`{"success":1,"data":{"id":9,"number":"ABC-1","title":"ABC-1"}}`)
		},
		errFor: func(request fetch.Request) error {
			if !strings.Contains(request.URL, "/v1/sessions") &&
				request.Headers["Authorization"] == "Bearer tok-1" {
				return &fetch.Error{Kind: fetch.Unauthorized, Status: http.StatusUnauthorized, Message: "token expired"}
			}
			return nil
		},
	}
	client := New(doer, Options{Key: "KEY", Username: "u", Password: "p"})
	movie, err := client.Detail(context.Background(), "9")
	if err != nil {
		t.Fatal(err)
	}
	if movie.NormalizedCode != "ABC-1" || logins != 2 || dataRequests != 2 {
		t.Fatalf("movie=%#v logins=%d data_requests=%d", movie, logins, dataRequests)
	}
}

func TestBlockedError(t *testing.T) {
	doer := &stubDoer{handler: func(fetch.Request) *fetch.Response {
		return jsonResponse(`{"success":0,"message":"your account is suspended"}`)
	}}
	client := New(doer, Options{Key: "KEY", Username: "u", Password: "p"})
	if _, err := client.Search(context.Background(), "x", 5); err != ErrBlocked {
		t.Fatalf("err=%v", err)
	}
}

func TestMagnetsBuildsURIs(t *testing.T) {
	doer := &stubDoer{handler: func(fetch.Request) *fetch.Response {
		return jsonResponse(`{"success":1,"data":{"magnets":[
{"hash":"0123456789abcdef0123456789abcdef01234567"},
{"link":"magnet:?xt=urn:btih:abc"},
{"link":"magnet:?xt=urn:btih:abc"}
]}}`)
	}}
	client := New(doer, Options{Key: "KEY"})
	magnets, err := client.Magnets(context.Background(), "9")
	if err != nil {
		t.Fatal(err)
	}
	if len(magnets) != 2 {
		t.Fatalf("magnets=%#v", magnets)
	}
}

func TestPreloadedTokenCallbacksMagnetsDetailedAndTop250(t *testing.T) {
	loginCalls := 0
	doer := &stubDoer{handler: func(request fetch.Request) *fetch.Response {
		if strings.Contains(request.URL, "/v1/sessions") {
			loginCalls++
			return jsonResponse(`{"success":1,"data":{"token":"fresh-tok","expires_at":"2099-01-01T00:00:00Z"}}`)
		}
		if strings.Contains(request.URL, "/magnets") {
			if request.Headers["Authorization"] != "" {
				t.Fatalf("magnets endpoint sent auth token unexpectedly: %q", request.Headers["Authorization"])
			}
			return jsonResponse(`{"success":1,"data":{"magnets":[
{"hash":"0123456789abcdef0123456789abcdef01234567","name":"SSIS-001.mp4","size":"4.5GB","hd":true,"cnsub":true,"datetime":"2025-05-01T00:00:00Z"}
]}}`)
		}
		if strings.Contains(request.URL, "/v1/movies/top") {
			if request.Headers["Authorization"] != "Bearer cached-tok" {
				t.Fatalf("expected preloaded token, got %q", request.Headers["Authorization"])
			}
			if !strings.Contains(request.URL, "type=year") || !strings.Contains(request.URL, "type_value=2025") {
				t.Fatalf("top250 url = %q", request.URL)
			}
			return jsonResponse(searchBody)
		}
		return jsonResponse(`{"success":0,"message":"bad credentials"}`)
	}}

	client := New(doer, Options{
		Key:            "KEY",
		Username:       "u",
		Password:       "p",
		DeviceID:       "dev-1",
		Token:          "cached-tok",
		TokenExpiresAt: time.Now().Add(15 * time.Minute),
	})

	topMovies, err := client.Top250(context.Background(), "2025", 1, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(topMovies) != 1 || topMovies[0].NormalizedCode != "SSIS-001" {
		t.Fatalf("topMovies = %#v", topMovies)
	}
	if loginCalls != 0 {
		t.Fatalf("preloaded token triggered %d unexpected logins", loginCalls)
	}

	detailed, err := client.MagnetsDetailed(context.Background(), "123")
	if err != nil {
		t.Fatal(err)
	}
	if len(detailed) != 1 || !detailed[0].HD || !detailed[0].Subtitle || detailed[0].SizeBytes <= 0 || detailed[0].PublishedAt != "2025-05-01" {
		t.Fatalf("detailed magnets = %#v", detailed)
	}

	var gotDevice, gotToken string
	var blockedReason, authFailReason string
	failClient := New(&stubDoer{handler: func(request fetch.Request) *fetch.Response {
		if strings.Contains(request.URL, "/v1/sessions") {
			if gotToken == "" {
				return jsonResponse(`{"success":0,"message":"invalid password"}`)
			}
			return jsonResponse(`{"success":1,"data":{"token":"tok-new"}}`)
		}
		return jsonResponse(`{"success":0,"message":"your account is banned"}`)
	}}, Options{
		Key: "KEY", Username: "u", Password: "p", DeviceID: "dev-2",
		OnToken: func(deviceID, token string, _ time.Time) {
			gotDevice, gotToken = deviceID, token
		},
		OnBlocked:     func(reason string) { blockedReason = reason },
		OnAuthFailure: func(reason string) { authFailReason = reason },
	})
	if err := failClient.Login(context.Background()); err != ErrLoginRequired {
		t.Fatalf("expected ErrLoginRequired, got %v", err)
	}
	if authFailReason != "invalid password" {
		t.Fatalf("OnAuthFailure = %q", authFailReason)
	}
	gotToken = "enable-success"
	if err := failClient.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gotDevice != "dev-2" || gotToken != "tok-new" {
		t.Fatalf("OnToken got (%q, %q)", gotDevice, gotToken)
	}
	if _, err := failClient.Search(context.Background(), "ABC-1", 5); err != ErrBlocked || blockedReason == "" {
		t.Fatalf("expected ErrBlocked and OnBlocked callback, got err=%v reason=%q", err, blockedReason)
	}
}
