package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mgb-light/internal/domain"
	"mgb-light/internal/exchange"
)

func (e *testEnvironment) multipartUpload(t *testing.T, path, filename string, data []byte, fields map[string]string) (int, map[string]any) {
	t.Helper()
	token := e.csrf(t)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for key, value := range fields {
		if err := writer.WriteField(key, value); err != nil {
			t.Fatal(err)
		}
	}
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodPost, e.http.URL+path, &body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("X-CSRF-Token", token)
	response, err := e.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var decoded map[string]any
	_ = json.NewDecoder(response.Body).Decode(&decoded)
	return response.StatusCode, decoded
}

func waitTaskDone(t *testing.T, env *testEnvironment, id string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		status, body, _ := env.request(t, http.MethodGet, "/api/tasks/"+id, nil, "")
		if status == http.StatusOK {
			if state, _ := body["state"].(string); state != "" && state != "running" {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("task %s did not finish", id)
}

func waitGone(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatalf("temporary upload was not removed: %s", path)
	}
}

func TestUploadImportStreamsAndCleansTemporaryFile(t *testing.T) {
	env := newEnvironment(t, nil)
	csv := "\ufeffid,title,content,url,images,magnets,code,size,is_uncensored,author,forum_id,forum_type,magnet_hash,published_at,created_at,source_site,subtitles,cover_url,screenshot_urls,poster_urls,tags,categories,in_emby,emby_item_id,is_downloaded,forum_name,import_identity\n"
	status, body := env.multipartUpload(t, "/api/imports/upload", "momo.csv", []byte(csv), map[string]string{"dry_run": "true"})
	if status != http.StatusAccepted {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	stored, _ := body["stored_as"].(string)
	if !strings.HasPrefix(stored, filepath.Join(env.config.App.DataDir, "imports")) {
		t.Fatalf("upload was not stored on the data volume: %q", stored)
	}
	operation, _ := body["operation"].(map[string]any)
	id, _ := operation["id"].(string)
	if id == "" {
		t.Fatalf("missing operation: %#v", body)
	}
	waitTaskDone(t, env, id)
	waitGone(t, stored)
}

func TestUploadImportRejectsInvalidExtension(t *testing.T) {
	env := newEnvironment(t, nil)
	status, body := env.multipartUpload(t, "/api/imports/upload", "momo.txt", []byte("id\n1\n"), nil)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	entries, err := os.ReadDir(filepath.Join(env.config.App.DataDir, "imports"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("invalid upload left files behind: %v", entries)
	}
}

func TestHostPathImportIsNotDeleted(t *testing.T) {
	env := newEnvironment(t, nil)
	csv := "\ufeffid,title,content,url,images,magnets,code,size,is_uncensored,author,forum_id,forum_type,magnet_hash,published_at,created_at,source_site,subtitles,cover_url,screenshot_urls,poster_urls,tags,categories,in_emby,emby_item_id,is_downloaded,forum_name,import_identity\n"
	path := filepath.Join(env.config.App.DataDir, "host-owned.csv")
	if err := os.WriteFile(path, []byte(csv), 0o600); err != nil {
		t.Fatal(err)
	}
	token := env.csrf(t)
	status, body, _ := env.request(t, http.MethodPost, "/api/imports",
		map[string]any{"path": path, "dry_run": true}, token)
	if status != http.StatusAccepted {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	id, _ := body["id"].(string)
	if id == "" {
		t.Fatalf("missing operation id: %#v", body)
	}
	waitTaskDone(t, env, id)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("host-owned import path was deleted: %v", err)
	}
}

func TestUploadExchangeZIPStreamsAndCleansTemporaryFile(t *testing.T) {
	env := newEnvironment(t, nil)
	bundle := &domain.ExchangeBundle{
		Format: domain.ExchangeFormat,
		Posts: []domain.ExchangePost{{
			ID: "exchange_fixture_post", SourceID: "sehuatang", ExternalID: "12345", ForumID: "103",
			Title: "Exchange fixture", Images: []string{"https://images.invalid/cover.jpg"},
		}},
		Resources: []domain.ExchangeResource{{
			Resource: domain.Resource{
				SourceID: "sehuatang", PostID: "exchange_fixture_post", AssetType: "magnet",
				Infohash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			},
			URI: "magnet:?xt=urn:btih:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		}},
	}
	var archive bytes.Buffer
	if err := exchange.EncodeArchive(&archive, bundle, nil); err != nil {
		t.Fatal(err)
	}
	status, body := env.multipartUpload(t, "/api/exchange/import/upload", "sehuatang-exchange.zip", archive.Bytes(),
		map[string]string{"dry_run": "1"})
	if status != http.StatusOK || body["dry_run"] != true {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	stats, _ := body["stats"].(map[string]any)
	if stats["posts_updated"] != float64(1) || stats["resources_created"] != float64(1) {
		t.Fatalf("preview stats=%#v", stats)
	}
	ctx := context.Background()
	jobs, err := env.app.Store.ListImportJobs(ctx, 10)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("preflight jobs=%#v err=%v", jobs, err)
	}
	status, body = env.multipartUpload(t, "/api/exchange/import/upload", "sehuatang-exchange.zip", archive.Bytes(), nil)
	if status != http.StatusOK || body["dry_run"] != false {
		t.Fatalf("status=%d body=%#v", status, body)
	}
	stats, _ = body["stats"].(map[string]any)
	if stats["posts_created"] != float64(1) || stats["resources_created"] != float64(1) {
		t.Fatalf("import stats=%#v", stats)
	}
	post, err := env.app.Store.ContentPostByExternalID(ctx, "sehuatang", "12345")
	if err != nil || post.ForumID != "103" || len(post.Images) != 1 {
		t.Fatalf("imported post=%#v err=%v", post, err)
	}
	entries, err := os.ReadDir(filepath.Join(env.config.App.DataDir, "tmp", "exchange"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("uploaded exchange archive was not cleaned up: %v", entries)
	}
}

func TestUploadExchangeRejectsInvalidExtension(t *testing.T) {
	env := newEnvironment(t, nil)
	status, body := env.multipartUpload(t, "/api/exchange/import/upload", "library.txt", []byte("not an archive"), nil)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("status=%d body=%#v", status, body)
	}
}

func TestOrdinaryAPIBodyOverOneMiBReturns413(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	oversized := []byte(`{"query":"` + strings.Repeat("x", (1<<20)+4096) + `"}`)
	request, err := http.NewRequest(http.MethodPost, env.http.URL+"/api/search", bytes.NewReader(oversized))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-CSRF-Token", token)
	response, err := env.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("ordinary API body over 1 MiB returned %d, want 413", response.StatusCode)
	}
}
