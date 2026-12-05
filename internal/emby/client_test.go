package emby

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestItemsPageScopesToParentLibrary(t *testing.T) {
	fetcher := &fakeFetcher{body: []byte(`{"Items":[],"TotalRecordCount":0}`)}
	client := New(fetcher, "http://emby.local", "key", "user-1")
	if _, err := client.ItemsPage(context.Background(), 0, 10, "library-9"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ParentId=library-9", "UserId=user-1", "MediaSources", "Tags", "Genres", "ParentId"} {
		if !strings.Contains(fetcher.url, want) {
			t.Fatalf("request URL %q is missing %q", fetcher.url, want)
		}
	}
}

func TestDecodeWebhookFoldsNotificationTypeAndNestedPayload(t *testing.T) {
	body := []byte(`{
		"NotificationType": "ItemRemoved",
		"Item": {"Id": "emby-1", "Name": "ABC-123", "Type": "Movie", "Path": "/media/ABC-123.mkv"},
		"Library": {"Id": "lib-1", "Name": "Movies"},
		"Server": {"ServerName": "home", "Version": "4.8"}
	}`)
	event, err := DecodeWebhook(body)
	if err != nil {
		t.Fatal(err)
	}
	if event.Kind() != "removed" || !event.IsDeletion() {
		t.Fatalf("kind = %q deletion = %v", event.Kind(), event.IsDeletion())
	}
	if event.Item.LibraryID != "lib-1" || event.Library.Name != "Movies" {
		t.Fatalf("library = %#v item library = %q", event.Library, event.Item.LibraryID)
	}
	if event.Item.Code != "ABC-123" {
		t.Fatalf("code = %q", event.Item.Code)
	}
	if event.Server.Version != "4.8" {
		t.Fatalf("server = %#v", event.Server)
	}
}

func TestLibrariesParsesViews(t *testing.T) {
	fetcher := &fakeFetcher{body: []byte(`{"Items":[
		{"Id":"lib-1","Name":"Movies","CollectionType":"movies","Locations":["/media/movies"]},
		{"Id":"lib-2","Name":"TV","CollectionType":"tvshows"}
	]}`)}
	client := New(fetcher, "http://emby.local", "key", "user-1")
	libraries, err := client.Libraries(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(libraries) != 2 || libraries[0].ID != "lib-1" || libraries[0].CollectionType != "movies" {
		t.Fatalf("libraries = %#v", libraries)
	}
	if !strings.Contains(fetcher.url, "/Users/user-1/Views") {
		t.Fatalf("libraries URL = %q", fetcher.url)
	}
}

func TestItemByIDParsesMediaSources(t *testing.T) {
	fetcher := &fakeFetcher{body: []byte(`{
		"Id": "emby-1", "Name": "ABC-123", "Type": "Movie", "Path": "/media/ABC-123.strm",
		"MediaSources": [{"Id": "s1", "Path": "/media/ABC-123.strm", "Size": 42,
			"MediaStreams": [{"Type": "Video", "Height": 2160}]}],
		"Tags": ["中字"]
	}`)}
	client := New(fetcher, "http://emby.local", "key", "")
	item, err := client.ItemByID(context.Background(), "emby-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(item.MediaSources) != 1 || item.MediaSources[0].Size != 42 {
		t.Fatalf("media sources = %#v", item.MediaSources)
	}
	if item.MediaSources[0].MediaStreams[0].Height != 2160 || len(item.Tags) != 1 {
		t.Fatalf("item = %#v", item)
	}
	if !strings.Contains(fetcher.url, "/Items/emby-1?") {
		t.Fatalf("item URL = %q", fetcher.url)
	}
}

func TestTestConnectionReadsSystemInfo(t *testing.T) {
	fetcher := &fakeFetcher{body: []byte(`{"Id":"server","ServerName":"home","Version":"4.8.0"}`)}
	client := New(fetcher, "http://emby.local", "key", "")
	info, err := client.TestConnection(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.ServerName != "home" || info.Version != "4.8.0" {
		t.Fatalf("info = %#v", info)
	}
}

func TestDeleteItemUsesDirectTransportAndTreats404AsSuccess(t *testing.T) {
	status := http.StatusNoContent
	var method, path, token string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path, token = r.Method, r.URL.Path, r.Header.Get("X-Emby-Token")
		w.WriteHeader(status)
	}))
	defer server.Close()
	client := New(&fakeFetcher{}, server.URL, "secret-key", "")
	if err := client.DeleteItem(context.Background(), "emby-1"); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodDelete || path != "/Items/emby-1" || token != "secret-key" {
		t.Fatalf("request = %s %s token=%q", method, path, token)
	}
	status = http.StatusNotFound
	if err := client.DeleteItem(context.Background(), "emby-1"); err != nil {
		t.Fatalf("404 must be idempotent: %v", err)
	}
}

func TestRefreshLibraryPostsToLibraryRefresh(t *testing.T) {
	var method, path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	client := New(&fakeFetcher{}, server.URL, "secret-key", "")
	if err := client.RefreshLibrary(context.Background()); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPost || path != "/Library/Refresh" {
		t.Fatalf("request = %s %s", method, path)
	}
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
