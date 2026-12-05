package emby

import (
	"context"
	"errors"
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

type sequenceFetcher struct {
	bodies [][]byte
	index  int
	urls   []string
}

func (f *sequenceFetcher) Get(_ context.Context, request fetch.Request) (*fetch.Response, error) {
	f.urls = append(f.urls, request.URL)
	body := []byte(`{"Items":[],"TotalRecordCount":0}`)
	if f.index < len(f.bodies) {
		body = f.bodies[f.index]
	}
	f.index++
	return &fetch.Response{Status: http.StatusOK, Kind: fetch.OK, Body: body}, nil
}

func TestScanLibraryStreamRequiresCompletePagination(t *testing.T) {
	movie := func(id string) string {
		return `{"Id":"` + id + `","Name":"` + id + `","Type":"Movie"}`
	}
	cases := []struct {
		name    string
		pages   []string
		want    int
		wantErr string
	}{
		{
			name:  "empty library with a known zero total",
			pages: []string{`{"Items":[],"TotalRecordCount":0}`},
			want:  0,
		},
		{
			name: "short intermediate page advances by returned rows",
			pages: []string{
				`{"Items":[` + movie("1") + `],"TotalRecordCount":3}`,
				`{"Items":[` + movie("2") + `,` + movie("3") + `],"TotalRecordCount":3}`,
			},
			want: 3,
		},
		{
			name: "empty page before the total is covered",
			pages: []string{
				`{"Items":[` + movie("1") + `],"TotalRecordCount":2}`,
				`{"Items":[],"TotalRecordCount":2}`,
			},
			wantErr: "empty page",
		},
		{
			name:    "missing total",
			pages:   []string{`{"Items":[]}`},
			wantErr: "TotalRecordCount",
		},
		{
			name: "total changes between pages",
			pages: []string{
				`{"Items":[` + movie("1") + `],"TotalRecordCount":3}`,
				`{"Items":[` + movie("2") + `,` + movie("3") + `],"TotalRecordCount":4}`,
			},
			wantErr: "changed",
		},
		{
			name: "page exceeds its reported total",
			pages: []string{
				`{"Items":[` + movie("1") + `,` + movie("2") + `],"TotalRecordCount":1}`,
			},
			wantErr: "more rows",
		},
		{
			name: "duplicate id across pages",
			pages: []string{
				`{"Items":[` + movie("1") + `],"TotalRecordCount":2}`,
				`{"Items":[` + movie("1") + `],"TotalRecordCount":2}`,
			},
			wantErr: "duplicate item id",
		},
		{
			name: "item without an id",
			pages: []string{
				`{"Items":[{"Name":"no-id","Type":"Movie"}],"TotalRecordCount":1}`,
			},
			wantErr: "without an id",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			bodies := make([][]byte, 0, len(testCase.pages))
			for _, page := range testCase.pages {
				bodies = append(bodies, []byte(page))
			}
			fetcher := &sequenceFetcher{bodies: bodies}
			client := New(fetcher, "http://emby.local", "key", "")
			got := 0
			err := client.ScanLibraryStream(context.Background(), "lib-a", 0, nil, func(Item) error {
				got++
				return nil
			})
			if testCase.wantErr == "" {
				if err != nil {
					t.Fatalf("scan error = %v", err)
				}
				if got != testCase.want {
					t.Fatalf("items = %d, want %d", got, testCase.want)
				}
				return
			}
			var incomplete *IncompleteScanError
			if !errors.As(err, &incomplete) || !strings.Contains(err.Error(), testCase.wantErr) {
				t.Fatalf("scan error = %v, want incomplete containing %q", err, testCase.wantErr)
			}
		})
	}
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
	if strings.Contains(fetcher.url, "LibraryId") {
		t.Fatalf("request URL %q contains LibraryId, which is not an official ItemFields value", fetcher.url)
	}
}

func TestAncestorIDsUsesOfficialItemsRoute(t *testing.T) {
	fetcher := &fakeFetcher{body: []byte(`[{"Id":"folder-a"},{"Id":"lib-a"}]`)}
	client := New(fetcher, "http://emby.local", "key", "user-1")
	ids, err := client.AncestorIDs(context.Background(), "emby-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[1] != "lib-a" {
		t.Fatalf("ancestors = %#v", ids)
	}
	if fetcher.url != "http://emby.local/Items/emby-1/Ancestors?UserId=user-1" {
		t.Fatalf("ancestor URL = %q", fetcher.url)
	}

	// Without a configured user the documented route still needs no UserId
	// query and must not fall back to a user-scoped path.
	admin := New(&fakeFetcher{body: []byte(`[]`)}, "http://emby.local", "key", "")
	if _, err := admin.AncestorIDs(context.Background(), "emby-2"); err != nil {
		t.Fatal(err)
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
	if event.Item.LibraryID != "" {
		t.Fatalf("callback library must stay a claim, not item evidence: %q", event.Item.LibraryID)
	}
	if event.Library.ID != "lib-1" || event.Library.Name != "Movies" {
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
