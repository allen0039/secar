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
