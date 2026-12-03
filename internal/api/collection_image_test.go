package api_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"mgb-light/internal/domain"
	"mgb-light/internal/integrations"
)

func TestSehuatangCollectionImageProxy(t *testing.T) {
	env := newEnvironment(t, nil)
	imageBody := []byte("image-proxy-fixture")
	var sameSiteReferer, sameSiteCookie, sameSiteUserAgent string
	imageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sameSiteReferer = r.Header.Get("Referer")
		sameSiteCookie = r.Header.Get("Cookie")
		sameSiteUserAgent = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(imageBody)
	}))
	t.Cleanup(imageServer.Close)

	var externalCookie, externalReferer, externalUserAgent string
	externalServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		externalCookie = r.Header.Get("Cookie")
		externalReferer = r.Header.Get("Referer")
		externalUserAgent = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(imageBody)
	}))
	t.Cleanup(externalServer.Close)

	if _, err := env.app.Integrations.Update(context.Background(), integrations.Update{
		SehuatangBaseURL: imageServer.URL,
		SehuatangCookie:  "fixture-cookie",
	}); err != nil {
		t.Fatal(err)
	}

	imageURL := imageServer.URL + "/cover.jpg"
	externalURL := strings.Replace(externalServer.URL, "127.0.0.1", "localhost", 1) + "/cover.jpg"
	post := domain.ContentPost{
		SourceID:   "sehuatang",
		ExternalID: "image-proxy-post",
		Title:      "image proxy fixture",
		Images:     []string{imageURL, externalURL},
	}
	if err := env.app.Store.SaveContentBundle(context.Background(), &post, nil); err != nil {
		t.Fatal(err)
	}
	importedURL := externalServer.URL + "/imported.jpg"
	importedPost := domain.ContentPost{
		SourceID: "agaghhh", ExternalID: "imported-image-proxy-post",
		Title:  "imported image proxy fixture",
		URL:    "https://1080xin.invalid/resources/imported-image",
		Images: []string{importedURL},
	}
	if err := env.app.Store.SaveContentBundle(context.Background(), &importedPost, nil); err != nil {
		t.Fatal(err)
	}

	request, err := http.NewRequest(http.MethodGet,
		env.http.URL+"/api/sehuatang/image?url="+url.QueryEscape(imageURL), nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := env.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK || string(body) != string(imageBody) {
		t.Fatalf("image proxy status=%d body=%q", response.StatusCode, body)
	}
	if contentType := response.Header.Get("Content-Type"); contentType != "image/jpeg" {
		t.Fatalf("image proxy content type = %q", contentType)
	}
	if sameSiteReferer != imageServer.URL+"/" || sameSiteCookie != "fixture-cookie" {
		t.Fatalf("same-site headers = referer %q cookie %q", sameSiteReferer, sameSiteCookie)
	}
	if !strings.Contains(sameSiteUserAgent, "Mozilla/5.0") {
		t.Fatalf("same-site user agent = %q", sameSiteUserAgent)
	}

	status, _, _ := env.request(t, http.MethodGet,
		"/api/sehuatang/image?url="+url.QueryEscape(externalURL), nil, "")
	if status != http.StatusOK {
		t.Fatalf("external image status = %d", status)
	}
	if externalCookie != "" || externalReferer != imageServer.URL+"/" {
		t.Fatalf("cross-site headers leaked: referer %q cookie %q", externalReferer, externalCookie)
	}
	if !strings.Contains(externalUserAgent, "Mozilla/5.0") {
		t.Fatalf("cross-site user agent = %q", externalUserAgent)
	}

	externalCookie, externalReferer = "", ""
	status, _, _ = env.request(t, http.MethodGet,
		"/api/sehuatang/image?url="+url.QueryEscape(importedURL), nil, "")
	if status != http.StatusOK {
		t.Fatalf("imported image status = %d", status)
	}
	if externalCookie != "" || externalReferer != "https://1080xin.invalid/" {
		t.Fatalf("imported image headers = referer %q cookie %q", externalReferer, externalCookie)
	}

	status, _, _ = env.request(t, http.MethodGet,
		"/api/sehuatang/image?url="+url.QueryEscape(imageServer.URL+"/unknown.jpg"), nil, "")
	if status != http.StatusNotFound {
		t.Fatalf("unknown image status = %d", status)
	}
}
