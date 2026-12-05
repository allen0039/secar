package javdb

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"mgb-light/internal/fetch"
)

type fakeFetcher map[string]string

func (f fakeFetcher) Get(_ context.Context, request fetch.Request) (*fetch.Response, error) {
	body, ok := f[request.URL]
	if !ok {
		return &fetch.Response{Status: http.StatusNotFound, Kind: fetch.NotFound, Body: []byte("missing")}, nil
	}
	return &fetch.Response{
		Status: http.StatusOK, Kind: fetch.OK, Body: []byte(body),
		Header: http.Header{"Content-Type": []string{"text/html"}},
	}, nil
}

func TestSearchAndDetail(t *testing.T) {
	base := "https://javdb.test"
	fetcher := fakeFetcher{
		base + "/search?f=all&q=ABC-123": `<html><div class="movie-list">
<div class="item"><a href="/v/abc123" title="ABC-123 title"><div class="video-title">ABC-123 作品</div>
<div class="meta">ABC-123 2024-01-01</div><img data-src="https://img.test/a.jpg"></a></div>
</div></html>`,
		base + "/v/abc123": `<html><h2 class="title"><strong class="current-title">ABC-123 作品</strong></h2>
<div class="column-video-cover"><img src="https://img.test/cover.jpg"></div>
<div class="movie-panel-info">
<div class="panel-block"><strong>Released Date:</strong><span class="value">2024-01-02</span></div>
<div class="panel-block"><strong>Maker:</strong><span class="value">Maker A</span></div>
<div class="panel-block"><strong>Series:</strong><span class="value">Series B</span></div>
<div class="panel-block"><strong>Rating:</strong><span class="value">4.5 (120)</span></div>
<div class="panel-block"><strong>Actor(s):</strong><span class="value"><a>Actor One</a></span></div>
</div><div class="movie-tags"><a>Tag A</a><a>Tag B</a></div>
<div class="movie-description">Description text</div>
<div class="tile-images preview-images">
<a class="preview-video-container" data-auth-open="signin" href="/login"><span>預告片</span><img src="https://img.test/cover.jpg"></a>
<a class="tile-item" href="https://img.test/samples/l_1.jpg" data-fancybox="gallery"><img src="https://img.test/samples/s_1.jpg"></a>
<a class="tile-item" href="https://img.test/samples/l_2.jpg" data-fancybox="gallery"><img src="https://img.test/samples/s_2.jpg"></a>
</div>
<video src="https://media.test/trailer.mp4"></video>
<a href="https://keepshare.org/aa36p03v/ed2k%3A%2F%2F%7Cfile%7CABC-123-LTX.mp4%7C8341834243">download</a>
<a href="magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567">magnet</a></html>`,
	}
	client := New(fetcher, base)
	movies, err := client.Search(context.Background(), "ABC-123")
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 1 || movies[0].NormalizedCode != "ABC-123" || movies[0].ExternalID != "abc123" {
		t.Fatalf("movies=%#v", movies)
	}
	detail, err := client.Detail(context.Background(), "abc123")
	if err != nil {
		t.Fatal(err)
	}
	if detail.NormalizedCode != "ABC-123" || detail.Maker != "Maker A" ||
		detail.Series != "Series B" || detail.ReleaseDate != "2024-01-02" ||
		detail.CoverURL != "https://img.test/cover.jpg" || len(detail.Tags) != 2 ||
		len(detail.Performers) != 1 || detail.Rating != 4.5 {
		t.Fatalf("detail=%#v", detail)
	}
	screenshots, _ := detail.Metadata["screenshots"].([]string)
	if len(screenshots) != 2 || screenshots[0] != "https://img.test/samples/l_1.jpg" {
		t.Fatalf("screenshots=%#v", screenshots)
	}
	if trailer, _ := detail.Metadata["trailer_url"].(string); trailer != "https://media.test/trailer.mp4" {
		t.Fatalf("trailer=%q", trailer)
	}
	magnets, err := client.Magnets(context.Background(), "abc123")
	if err != nil || len(magnets) != 1 || !strings.Contains(magnets[0], "0123456789abcdef") {
		t.Fatalf("magnets=%v err=%v", magnets, err)
	}
}

type captureFetcher struct {
	requests []fetch.Request
	handler  func(fetch.Request) (*fetch.Response, error)
}

func (c *captureFetcher) Get(_ context.Context, req fetch.Request) (*fetch.Response, error) {
	c.requests = append(c.requests, req)
	return c.handler(req)
}

func TestRankingBySpecAndAnonymousBoundary(t *testing.T) {
	base := "https://javdb.test"
	fetcher := &captureFetcher{
		handler: func(req fetch.Request) (*fetch.Response, error) {
			if ua := req.Headers["User-Agent"]; ua == "" || strings.Contains(ua, "mgbd/") {
				t.Fatalf("unexpected User-Agent: %q", ua)
			}
			return &fetch.Response{
				Status: http.StatusOK,
				Kind:   fetch.OK,
				Body: []byte(`<html><div class="movie-list"><div class="item">
<a href="/v/xyz9" title="SSIS-009 Title"><div class="video-title">SSIS-009 作品</div>
<div class="score"><span class="value">4.61分, 由204人評價</span></div>
<div class="meta">2025-11-20</div><img data-src="https://img.test/x.jpg"></a>
</div></div></html>`),
			}, nil
		},
	}
	client := New(fetcher, base).WithCookie("session=secret")

	movies, err := client.RankingBySpec(context.Background(), RankingSpec{Category: "censored", Period: "weekly", Page: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 1 || movies[0].NormalizedCode != "SSIS-009" || movies[0].Rating != 4.61 || movies[0].RatingCount != 204 || movies[0].ReleaseDate != "2025-11-20" {
		t.Fatalf("parsed ranking movie = %#v", movies)
	}
	if got := fetcher.requests[0].Headers["Cookie"]; got != "" {
		t.Fatalf("public censored ranking leaked cookie: %q", got)
	}
	if !strings.Contains(fetcher.requests[0].URL, "/rankings/movies?p=weekly&t=censored") {
		t.Fatalf("censored ranking URL = %q", fetcher.requests[0].URL)
	}

	if _, err := client.RankingBySpec(context.Background(), RankingSpec{Category: "playback", Period: "monthly", Page: 2}); err != nil {
		t.Fatal(err)
	}
	if got := fetcher.requests[1].Headers["Cookie"]; got != "" {
		t.Fatalf("public playback ranking leaked cookie: %q", got)
	}
	if !strings.Contains(fetcher.requests[1].URL, "/rankings/playback?") || !strings.Contains(fetcher.requests[1].URL, "p=monthly") || !strings.Contains(fetcher.requests[1].URL, "page=2") {
		t.Fatalf("playback ranking URL = %q", fetcher.requests[1].URL)
	}

	if _, err := client.RankingBySpec(context.Background(), RankingSpec{Category: "top250", Year: "2025", Page: 1}); err != nil {
		t.Fatal(err)
	}
	if got := fetcher.requests[2].Headers["Cookie"]; got != "session=secret" {
		t.Fatalf("top250 ranking must attach cookie, got %q", got)
	}
	if !strings.Contains(fetcher.requests[2].URL, "/rankings/top?t=y2025") {
		t.Fatalf("top250 ranking URL = %q", fetcher.requests[2].URL)
	}
}

func TestMagnetsDetailedAndCheckSession(t *testing.T) {
	base := "https://javdb.test"
	fetcher := &captureFetcher{
		handler: func(req fetch.Request) (*fetch.Response, error) {
			if strings.Contains(req.URL, "/users/profile") {
				return &fetch.Response{Status: http.StatusOK, Kind: fetch.OK, Body: []byte("<html>profile</html>")}, nil
			}
			return &fetch.Response{
				Status: http.StatusOK,
				Kind:   fetch.OK,
				Body: []byte(`<html><div id="magnets-content">
<div class="item">
  <div class="magnet-name"><a href="magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=SSIS-001">
    <span class="name">SSIS-001.mp4</span>
    <span class="meta">4.50GB, 1個文件</span>
    <div class="tags"><span class="tag">高清</span><span class="tag">字幕</span></div>
  </a></div>
  <span class="time">2025-10-01</span>
</div></div></html>`),
			}, nil
		},
	}
	client := New(fetcher, base).WithCookie("session=secret")

	items, err := client.MagnetsDetailed(context.Background(), "ssis1")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Hash != "0123456789abcdef0123456789abcdef01234567" ||
		!items[0].HD || !items[0].Subtitle || items[0].SizeBytes <= 0 || items[0].PublishedAt != "2025-10-01" {
		t.Fatalf("magnets detailed = %#v", items)
	}
	if fetcher.requests[0].Headers["Cookie"] != "" {
		t.Fatalf("public magnets fetch leaked cookie: %q", fetcher.requests[0].Headers["Cookie"])
	}

	ok, err := client.CheckSession(context.Background())
	if err != nil || !ok {
		t.Fatalf("CheckSession = (%v, %v), want (true, nil)", ok, err)
	}
	if fetcher.requests[1].Headers["Cookie"] != "session=secret" {
		t.Fatalf("CheckSession missing cookie: %q", fetcher.requests[1].Headers["Cookie"])
	}
}
