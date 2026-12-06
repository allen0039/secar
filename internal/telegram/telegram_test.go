package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"mgb-light/internal/fetch"
)

type fakeFetcher struct {
	response *fetch.Response
	request  fetch.Request
}

func (f *fakeFetcher) Do(_ context.Context, request fetch.Request) (*fetch.Response, error) {
	f.request = request
	return f.response, nil
}

func TestSendUsesFormBody(t *testing.T) {
	fetcher := &fakeFetcher{response: &fetch.Response{
		Status: 200, Body: []byte(`{"ok":true}`),
	}}
	client := New(fetcher, Config{Enabled: true, BotToken: "token", ChatID: "123"})
	if err := client.Send(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if fetcher.request.Method != "POST" || len(fetcher.request.Body) == 0 {
		t.Fatalf("unexpected request: %+v", fetcher.request)
	}
}

func TestAuthorization(t *testing.T) {
	client := New(nil, Config{AllowedUserIDs: []string{"42"}})
	if !client.Authorized(Message{From: User{ID: 42}}) {
		t.Fatal("expected user to be authorized")
	}
	if client.Authorized(Message{From: User{ID: 7}}) {
		t.Fatal("expected user to be rejected")
	}
}

type scriptedFetcher struct {
	mu        sync.Mutex
	sendCalls int
}

func (f *scriptedFetcher) Do(_ context.Context, request fetch.Request) (*fetch.Response, error) {
	if strings.Contains(request.URL, "/getUpdates") {
		return &fetch.Response{
			Status: http.StatusOK,
			Body:   []byte(`{"ok":true,"result":[{"update_id":1,"message":{"message_id":1,"text":"hello","chat":{"id":7},"from":{"id":42}}}]}`),
		}, nil
	}
	f.mu.Lock()
	f.sendCalls++
	f.mu.Unlock()
	return &fetch.Response{Status: http.StatusInternalServerError, Body: []byte(`{"ok":false}`)}, nil
}

func TestRunContinuesAfterTransientSendFailure(t *testing.T) {
	fetcher := &scriptedFetcher{}
	client := New(fetcher, Config{Enabled: true, BotToken: "token", ChatID: "7", AllowedUserIDs: []string{"42"}})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	err := client.Run(ctx, func(context.Context, Message) (string, error) { return "reply", nil })
	if err != nil {
		t.Fatalf("Run returned after a transient send failure: %v", err)
	}
	fetcher.mu.Lock()
	calls := fetcher.sendCalls
	fetcher.mu.Unlock()
	if calls < 2 {
		t.Fatalf("polling stopped after %d send failure(s)", calls)
	}
}

func TestDocumentMessageParsing(t *testing.T) {
	raw := `{
		"update_id": 11,
		"message": {
			"message_id": 9,
			"caption": "/import",
			"chat": {"id": -100123, "type": "supergroup"},
			"from": {"id": 42, "username": "operator"},
			"document": {
				"file_id": "file-1",
				"file_unique_id": "unique-1",
				"file_name": "export.CSV",
				"mime_type": "text/csv",
				"file_size": 2048
			},
			"reply_to_message": {"message_id": 3}
		}
	}`
	var update Update
	if err := json.Unmarshal([]byte(raw), &update); err != nil {
		t.Fatal(err)
	}
	message := update.Message
	if message.Document == nil {
		t.Fatal("document was not parsed")
	}
	if message.Document.FileID != "file-1" || message.Document.FileUniqueID != "unique-1" ||
		message.Document.FileName != "export.CSV" || message.Document.MimeType != "text/csv" ||
		message.Document.FileSize != 2048 {
		t.Fatalf("document = %#v", *message.Document)
	}
	if message.Chat.ID != -100123 || message.Chat.Type != "supergroup" {
		t.Fatalf("chat = %#v", message.Chat)
	}
	if message.Caption != "/import" {
		t.Fatalf("caption = %q", message.Caption)
	}
	if message.ReplyToMessage == nil || message.ReplyToMessage.MessageID != 3 {
		t.Fatalf("reply_to_message = %#v", message.ReplyToMessage)
	}
}

func TestGetFileBuildsMethodURLAndParsesResult(t *testing.T) {
	fetcher := &fakeFetcher{response: &fetch.Response{
		Status: http.StatusOK,
		Body:   []byte(`{"ok":true,"result":{"file_id":"file-1","file_unique_id":"unique-1","file_size":42,"file_path":"documents/file_1.csv"}}`),
	}}
	client := New(fetcher, Config{Enabled: true, BotToken: "token", BaseURL: "https://api.telegram.test"})
	file, err := client.GetFile(context.Background(), "file-1")
	if err != nil {
		t.Fatal(err)
	}
	if file.FilePath != "documents/file_1.csv" || file.FileSize != 42 {
		t.Fatalf("file = %#v", file)
	}
	parsed, err := url.Parse(fetcher.request.URL)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Path != "/bottoken/getFile" {
		t.Fatalf("getFile path = %q", parsed.Path)
	}
	if parsed.Query().Get("file_id") != "file-1" {
		t.Fatalf("file_id query = %q", parsed.Query().Get("file_id"))
	}
}

func TestGetFileRejectsTelegramError(t *testing.T) {
	fetcher := &fakeFetcher{response: &fetch.Response{
		Status: http.StatusOK, Body: []byte(`{"ok":false,"description":"bad file_id"}`),
	}}
	client := New(fetcher, Config{Enabled: true, BotToken: "token"})
	if _, err := client.GetFile(context.Background(), "missing"); err == nil {
		t.Fatal("expected getFile error")
	}
}

func TestDownloadFileBuildsFileURLAndSetsLimit(t *testing.T) {
	fetcher := &fakeFetcher{response: &fetch.Response{
		Status: http.StatusOK, Body: []byte("title,magnets\n"),
	}}
	client := New(fetcher, Config{Enabled: true, BotToken: "token", BaseURL: "https://api.telegram.test"})
	body, err := client.DownloadFile(context.Background(), "/documents/file_1.csv", 1024)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "title,magnets\n" {
		t.Fatalf("body = %q", body)
	}
	parsed, err := url.Parse(fetcher.request.URL)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Path != "/file/bottoken/documents/file_1.csv" {
		t.Fatalf("file path = %q", parsed.Path)
	}
	if fetcher.request.MaxBodyBytes != 1024 {
		t.Fatalf("request limit = %d", fetcher.request.MaxBodyBytes)
	}
}

func TestDownloadFileEnforcesLimitAndSafePath(t *testing.T) {
	fetcher := &fakeFetcher{response: &fetch.Response{
		Status: http.StatusOK, Body: []byte("too large"),
	}}
	client := New(fetcher, Config{Enabled: true, BotToken: "token"})
	if _, err := client.DownloadFile(context.Background(), "documents/file_1.csv", 2); err == nil {
		t.Fatal("expected client-side size limit error")
	}
	fetcher.request = fetch.Request{}
	if _, err := client.DownloadFile(context.Background(), "../secret.csv", 1024); err == nil {
		t.Fatal("expected unsafe path rejection")
	}
	if fetcher.request.URL != "" {
		t.Fatal("unsafe path reached the fetcher")
	}
}

type documentFetcher struct {
	mu      sync.Mutex
	handled Message
	hasDoc  bool
}

func (f *documentFetcher) Do(_ context.Context, request fetch.Request) (*fetch.Response, error) {
	if strings.Contains(request.URL, "/getUpdates") {
		return &fetch.Response{
			Status: http.StatusOK,
			Body:   []byte(`{"ok":true,"result":[{"update_id":5,"message":{"message_id":2,"chat":{"id":7,"type":"private"},"from":{"id":42},"document":{"file_id":"f","file_unique_id":"u","file_name":"export.csv","file_size":10}}}]}`),
		}, nil
	}
	f.mu.Lock()
	f.hasDoc = true
	f.mu.Unlock()
	return &fetch.Response{Status: http.StatusOK, Body: []byte(`{"ok":true,"result":{"message_id":3}}`)}, nil
}

func TestRunHandlesDocumentOnlyMessages(t *testing.T) {
	fetcher := &documentFetcher{}
	client := New(fetcher, Config{Enabled: true, BotToken: "token", ChatID: "7", AllowedUserIDs: []string{"42"}})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	err := client.Run(ctx, func(_ context.Context, message Message) (string, error) {
		fetcher.mu.Lock()
		fetcher.handled = message
		fetcher.mu.Unlock()
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	fetcher.mu.Lock()
	defer fetcher.mu.Unlock()
	if fetcher.handled.Document == nil || fetcher.handled.Document.FileName != "export.csv" {
		t.Fatalf("document message was not handled: %#v", fetcher.handled)
	}
	if fetcher.hasDoc {
		t.Fatal("document message should not have been sent a reply")
	}
}
