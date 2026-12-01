package emby

import (
	"context"
	"net/http"
	"testing"

	"mgb-light/internal/fetch"
)

type fakeFetcher struct {
	body []byte
	url  string
}

func (f *fakeFetcher) Get(_ context.Context, request fetch.Request) (*fetch.Response, error) {
	f.url = request.URL
	return &fetch.Response{Status: http.StatusOK, Kind: fetch.OK, Body: f.body}, nil
}

func TestItemsAndCodeFromPath(t *testing.T) {
	fetcher := &fakeFetcher{body: []byte(`{"Items":[{"Id":"1","Name":"FC2-PPV-1234567 title","Path":"/media/FC2-PPV-1234567.mp4","ProviderIds":{"Tmdb":"x"}}],"TotalRecordCount":1}`)}
	client := New(fetcher, "http://emby.local/emby", "key", "")
	page, err := client.ItemsPage(context.Background(), 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].Code != "FC2-PPV-1234567" {
		t.Fatalf("page=%#v", page)
	}
	if fetcher.url == "" {
		t.Fatal("request URL was empty")
	}
	if got := CodeFromPath("/media/ABC-123 [4K].mkv", ""); got != "ABC-123" {
		t.Fatalf("code=%q", got)
	}
}
