package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func multipartRequest(t *testing.T, filename string, data []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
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
	request := httptest.NewRequest(http.MethodPost, "/upload", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	return request
}

func TestUploadBodyLimitReturns413(t *testing.T) {
	request := multipartRequest(t, "momo.csv", bytes.Repeat([]byte("x"), 2048))
	recorder := httptest.NewRecorder()
	request.Body = http.MaxBytesReader(recorder, request.Body, 512)
	server := &Server{}
	_, err := server.receiveMultipartFile(recorder, request, filepath.Join(t.TempDir(), "imports"), "momo-", ".csv")
	if err == nil {
		t.Fatal("oversized upload was accepted")
	}
	response := httptest.NewRecorder()
	handleBodyError(response, err, "invalid_upload", "upload failed")
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", response.Code)
	}
	var payload map[string]any
	if decodeErr := json.Unmarshal(response.Body.Bytes(), &payload); decodeErr != nil {
		t.Fatalf("413 body is not JSON: %v", decodeErr)
	}
	errorBody, _ := payload["error"].(map[string]any)
	if errorBody["code"] != "request_too_large" {
		t.Fatalf("error body = %#v", payload)
	}
}

func TestUploadSlotLimitReturns429(t *testing.T) {
	server := &Server{uploadSlots: make(chan struct{}, 2)}
	first := httptest.NewRecorder()
	releaseFirst, ok := server.acquireUploadSlot(first)
	if !ok {
		t.Fatal("first upload slot was rejected")
	}
	defer releaseFirst()
	second := httptest.NewRecorder()
	releaseSecond, ok := server.acquireUploadSlot(second)
	if !ok {
		t.Fatal("second upload slot was rejected")
	}
	defer releaseSecond()

	third := httptest.NewRecorder()
	if _, ok := server.acquireUploadSlot(third); ok {
		t.Fatal("third upload slot was accepted above the limit")
	}
	if third.Code != http.StatusTooManyRequests || third.Header().Get("Retry-After") == "" {
		t.Fatalf("status=%d retry-after=%q", third.Code, third.Header().Get("Retry-After"))
	}
}

func TestReceiveMultipartFileCleansUpAfterTrailingMultipartError(t *testing.T) {
	const boundary = "mgb-test-boundary"
	body := "--" + boundary + "\r\n" +
		"Content-Disposition: form-data; name=\"file\"; filename=\"momo.csv\"\r\n" +
		"Content-Type: text/csv\r\n\r\n" +
		"id\n1\n\r\n" +
		"--" + boundary + "\r\n" +
		"this is not a valid MIME header\r\n"
	request := httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader(body))
	request.Header.Set("Content-Type", "multipart/form-data; boundary="+boundary)
	recorder := httptest.NewRecorder()
	dir := filepath.Join(t.TempDir(), "imports")
	server := &Server{}
	if _, err := server.receiveMultipartFile(recorder, request, dir, "momo-", ".csv"); err == nil {
		t.Fatal("malformed trailing multipart data was accepted")
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("partial upload left temporary files behind: %v", entries)
	}
}

func TestUploadIOErrorUsesGenericMessage(t *testing.T) {
	response := httptest.NewRecorder()
	handleBodyError(response, errors.New("short read"), "invalid_upload", "only .csv files are accepted")
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", response.Code)
	}
	var payload struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("error body is not JSON: %v", err)
	}
	if payload.Error.Message != "upload failed" {
		t.Fatalf("message = %q, want generic upload failure", payload.Error.Message)
	}
	if strings.Contains(payload.Error.Message, ".csv") {
		t.Fatalf("generic I/O error leaked the extension message: %q", payload.Error.Message)
	}
}
