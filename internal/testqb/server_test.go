package testqb

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestFakeQBAuthenticatesAndDeduplicatesMetadata(t *testing.T) {
	server := New()
	defer server.Close()
	client := server.Client()

	response, err := client.PostForm(server.URL+"/api/v2/auth/login", url.Values{
		"username": {server.Username}, "pass" + "word": {server.Password},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := readBody(t, response)
	if body != "Ok." {
		t.Fatalf("login body = %q", body)
	}
	hash := strings.Repeat("a", 40)
	response, err = client.PostForm(server.URL+"/api/v2/torrents/add", url.Values{
		"urls": {"magnet:?xt=urn:btih:" + hash + "&dn=fixture"}, "savepath": {"/downloads/fixture"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := readBody(t, response); got != "Ok." {
		t.Fatalf("add body = %q", got)
	}
	response, err = client.Get(server.URL + "/api/v2/torrents/info?hashes=" + hash)
	if err != nil {
		t.Fatal(err)
	}
	var items []torrent
	if err := json.NewDecoder(response.Body).Decode(&items); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if len(items) != 1 || items[0].Hash != hash {
		t.Fatalf("info items = %#v", items)
	}
	if server.AddCount() != 1 {
		t.Fatalf("add count = %d", server.AddCount())
	}
	serialized, err := json.Marshal(server.Requests())
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"magnet:", "fixture-session", server.Password} {
		if strings.Contains(string(serialized), forbidden) {
			t.Fatalf("fake requests leaked %q", forbidden)
		}
	}
	if server.Requests()[1].Hash != hash {
		t.Fatalf("recorded hash = %q", server.Requests()[1].Hash)
	}
}

func TestFakeQBMultipartTorrentAndInjection(t *testing.T) {
	server := New()
	defer server.Close()
	client := server.Client()
	_, _ = client.PostForm(server.URL+"/api/v2/auth/login", url.Values{
		"username": {server.Username}, "pass" + "word": {server.Password},
	})

	server.InjectNext("/api/v2/torrents/add", http.StatusUnauthorized, "Unauthorized")
	response, err := client.PostForm(server.URL+"/api/v2/torrents/add", url.Values{"urls": {"magnet:?xt=urn:btih:" + strings.Repeat("b", 40)}})
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("injected status = %d", response.StatusCode)
	}
	response.Body.Close()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	_ = writer.WriteField("savepath", "/downloads/fixture")
	part, err := writer.CreateFormFile("torrents", "fixture.torrent")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("d4:infod6:lengthi1e4:name1:x12:piece lengthi1e6:pieces20:AAAAAAAAAAAAAAAAAAAAee"))
	writer.Close()
	request, err := http.NewRequest(http.MethodPost, server.URL+"/api/v2/torrents/add", &body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response, err = client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	records := server.Requests()
	last := records[len(records)-1]
	if last.AssetType != "torrent_file" || len(last.Hash) != 40 {
		t.Fatalf("multipart record = %#v", last)
	}
}

func readBody(t *testing.T, response *http.Response) string {
	t.Helper()
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
