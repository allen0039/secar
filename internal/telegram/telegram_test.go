package telegram

import (
	"context"
	"net/http"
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
