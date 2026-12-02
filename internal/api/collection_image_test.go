package api_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"mgb-light/internal/domain"
)

func TestSehuatangCollectionImageProxy(t *testing.T) {
	env := newEnvironment(t, nil)
	imageBody := []byte("image-proxy-fixture")
	imageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "https://sehuatang.net/" {
			t.Errorf("referer = %q", r.Header.Get("Referer"))
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(imageBody)
	}))
	t.Cleanup(imageServer.Close)

	imageURL := imageServer.URL + "/cover.jpg"
	post := domain.ContentPost{
		SourceID:   "sehuatang",
		ExternalID: "image-proxy-post",
		Title:      "image proxy fixture",
		Images:     []string{imageURL},
	}
	if err := env.app.Store.SaveContentBundle(context.Background(), &post, nil); err != nil {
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

	status, _, _ := env.request(t, http.MethodGet,
		"/api/sehuatang/image?url="+url.QueryEscape(imageServer.URL+"/unknown.jpg"), nil, "")
	if status != http.StatusNotFound {
		t.Fatalf("unknown image status = %d", status)
	}
}
