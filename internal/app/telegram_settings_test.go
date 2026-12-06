package app

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/fetch"
	"mgb-light/internal/integrations"
	"mgb-light/internal/store"
	"mgb-light/internal/tasks"
)

type telegramSettingStore struct {
	mu   sync.Mutex
	data map[string][]byte
}

func (s *telegramSettingStore) LoadSetting(_ context.Context, key string) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, ok := s.data[key]
	if !ok {
		return nil, false, store.ErrNotFound
	}
	return append([]byte(nil), raw...), true, nil
}

func (s *telegramSettingStore) SaveSetting(_ context.Context, key string, value []byte, _ bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data == nil {
		s.data = make(map[string][]byte)
	}
	s.data[key] = append([]byte(nil), value...)
	return nil
}

func (s *telegramSettingStore) DeleteSetting(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
	return nil
}

// switchableTelegramFetcher blocks every getUpdates call until its context is
// canceled. That makes overlapping pollers observable: the supervisor must
// wait for the old loop to exit before starting the new one.
type switchableTelegramFetcher struct {
	mu             sync.Mutex
	polls          []string
	sends          []url.Values
	activePolls    int
	maxActivePolls int
}

func (f *switchableTelegramFetcher) Do(ctx context.Context, request fetch.Request) (*fetch.Response, error) {
	switch {
	case strings.Contains(request.URL, "/getUpdates"):
		f.mu.Lock()
		f.polls = append(f.polls, request.URL)
		f.activePolls++
		if f.activePolls > f.maxActivePolls {
			f.maxActivePolls = f.activePolls
		}
		f.mu.Unlock()
		<-ctx.Done()
		f.mu.Lock()
		f.activePolls--
		f.mu.Unlock()
		return nil, ctx.Err()
	case strings.Contains(request.URL, "/sendMessage"):
		values, _ := url.ParseQuery(string(request.Body))
		f.mu.Lock()
		f.sends = append(f.sends, values)
		f.mu.Unlock()
		return &fetch.Response{
			Status: http.StatusOK,
			Body:   []byte(`{"ok":true,"result":{"message_id":7}}`),
		}, nil
	default:
		return &fetch.Response{Status: http.StatusNotFound, Body: []byte(`{"ok":false}`)}, nil
	}
}

func (f *switchableTelegramFetcher) snapshot() (polls []string, sends []url.Values, maxActive int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.polls...), append([]url.Values(nil), f.sends...), f.maxActivePolls
}

func waitForTelegramCondition(t *testing.T, message string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal(message)
}

func newTelegramRuntimeTestApp(t *testing.T, cfg config.Config, fetcher *switchableTelegramFetcher) *App {
	t.Helper()
	application := &App{
		Config:          cfg,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		Tasks:           tasks.NewManager(),
		telegramFetcher: fetcher,
	}
	t.Cleanup(application.Tasks.CancelAll)
	return application
}

func telegramManager(t *testing.T, cfg config.Config) (*integrations.Manager, *telegramSettingStore) {
	t.Helper()
	settingStore := &telegramSettingStore{}
	return integrations.NewManager(context.Background(), settingStore, cfg), settingStore
}

func TestTelegramNotificationsOnlyDoesNotPoll(t *testing.T) {
	cfg := config.Defaults()
	cfg.Telegram.Enabled = false
	cfg.Telegram.BotToken = "token"
	cfg.Telegram.ChatID = "chat"
	fetcher := &switchableTelegramFetcher{}
	application := newTelegramRuntimeTestApp(t, cfg, fetcher)

	ctx, cancel := context.WithCancel(context.Background())
	application.StartTelegramBot(ctx)
	time.Sleep(50 * time.Millisecond)
	application.Notify(context.Background(), "hello")
	cancel()

	polls, sends, _ := fetcher.snapshot()
	if len(polls) != 0 {
		t.Fatalf("notifications-only started polling: %#v", polls)
	}
	if len(sends) != 1 || sends[0].Get("text") != "hello" || sends[0].Get("chat_id") != "chat" {
		t.Fatalf("notification was not sent to the configured chat: %#v", sends)
	}
}

func TestTelegramWithoutTokenDoesNotStartBot(t *testing.T) {
	cfg := config.Defaults()
	cfg.Telegram.Enabled = true
	cfg.Telegram.BotToken = ""
	cfg.Telegram.ChatID = "chat"
	cfg.Telegram.AllowedUserIDs = []string{"42"}
	fetcher := &switchableTelegramFetcher{}
	application := newTelegramRuntimeTestApp(t, cfg, fetcher)

	ctx, cancel := context.WithCancel(context.Background())
	application.StartTelegramBot(ctx)
	time.Sleep(50 * time.Millisecond)
	cancel()

	polls, sends, _ := fetcher.snapshot()
	if len(polls) != 0 || len(sends) != 0 {
		t.Fatalf("bot without a token made requests: polls=%#v sends=%#v", polls, sends)
	}
}

func TestTelegramCommandsEnabledStartsPolling(t *testing.T) {
	cfg := config.Defaults()
	cfg.Telegram.Enabled = true
	cfg.Telegram.BotToken = "token"
	cfg.Telegram.ChatID = "chat"
	cfg.Telegram.AllowedUserIDs = []string{"42"}
	fetcher := &switchableTelegramFetcher{}
	application := newTelegramRuntimeTestApp(t, cfg, fetcher)

	ctx, cancel := context.WithCancel(context.Background())
	application.StartTelegramBot(ctx)
	waitForTelegramCondition(t, "commands-enabled bot never polled", func() bool {
		polls, _, _ := fetcher.snapshot()
		return len(polls) > 0
	})
	cancel()
	waitForTelegramCondition(t, "poller did not stop after cancellation", func() bool {
		fetcher.mu.Lock()
		defer fetcher.mu.Unlock()
		return fetcher.activePolls == 0
	})
}

func TestTelegramSettingsChangeRestartsPollerAndDropsPending(t *testing.T) {
	cfg := config.Defaults()
	cfg.Telegram.Enabled = true
	cfg.Telegram.BotToken = "token-one"
	cfg.Telegram.ChatID = "chat"
	cfg.Telegram.AllowedUserIDs = []string{"42"}
	cfg.Telegram.ImportEnabled = true
	fetcher := &switchableTelegramFetcher{}
	application := newTelegramRuntimeTestApp(t, cfg, fetcher)
	manager, _ := telegramManager(t, cfg)
	application.Integrations = manager

	application.storeTelegramPending(pendingTelegramImport{
		ChatID: 1, UserID: 42, ConfirmMessageID: 9,
		ExpiresAt: time.Now().Add(time.Minute),
	})
	if len(pendingTelegramEntries(application)) != 1 {
		t.Fatal("pending confirmation was not seeded")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	application.StartTelegramBot(ctx)
	waitForTelegramCondition(t, "poller did not use the initial token", func() bool {
		polls, _, _ := fetcher.snapshot()
		return len(polls) > 0 && strings.Contains(polls[0], "token-one")
	})

	replacement := "token-two"
	if _, err := manager.Update(ctx, integrations.Update{TelegramBotToken: &replacement}); err != nil {
		t.Fatal(err)
	}
	waitForTelegramCondition(t, "pending confirmations survived the settings change", func() bool {
		return len(pendingTelegramEntries(application)) == 0 &&
			len(pendingTelegramByID(application)) == 0
	})
	reloadedPolled := false
	waitForTelegramCondition(t, "poller did not switch to the new token", func() bool {
		polls, _, _ := fetcher.snapshot()
		for _, poll := range polls {
			if strings.Contains(poll, "token-two") {
				reloadedPolled = true
			}
		}
		return reloadedPolled
	})
	if _, _, maxActive := fetcher.snapshot(); maxActive > 1 {
		t.Fatalf("two pollers ran at the same time: maxActive=%d", maxActive)
	}

	cancel()
}

func TestSendTelegramTestUsesCandidateValuesWithoutPersisting(t *testing.T) {
	cfg := config.Defaults()
	cfg.Telegram.Enabled = true
	cfg.Telegram.BotToken = "saved-token"
	cfg.Telegram.ChatID = "saved-chat"
	fetcher := &switchableTelegramFetcher{}
	application := newTelegramRuntimeTestApp(t, cfg, fetcher)
	manager, _ := telegramManager(t, cfg)
	application.Integrations = manager

	messageID, chatID, err := application.SendTelegramTest(context.Background(), "candidate-token", "999")
	if err != nil {
		t.Fatal(err)
	}
	if messageID != 7 || chatID != "999" {
		t.Fatalf("message=%d chat=%q", messageID, chatID)
	}
	_, sends, _ := fetcher.snapshot()
	if len(sends) != 1 || sends[0].Get("chat_id") != "999" {
		t.Fatalf("candidate chat was not used: %#v", sends)
	}
	if settings := manager.Settings(); settings.TelegramBotToken != "saved-token" || settings.TelegramChatID != "saved-chat" {
		t.Fatalf("candidate credentials were persisted: %#v", settings)
	}
	if settings := manager.Settings(); settings.TelegramConfigured {
		t.Fatal("test send marked the Telegram card as saved")
	}

	// Empty candidates fall back to the saved credentials.
	if _, chatID, err := application.SendTelegramTest(context.Background(), "", ""); err != nil || chatID != "saved-chat" {
		t.Fatalf("fallback chat=%q err=%v", chatID, err)
	}
}

func TestSendTelegramTestRequiresCredentials(t *testing.T) {
	cfg := config.Defaults()
	fetcher := &switchableTelegramFetcher{}
	application := newTelegramRuntimeTestApp(t, cfg, fetcher)
	if _, _, err := application.SendTelegramTest(context.Background(), "", ""); err == nil {
		t.Fatal("test send without credentials succeeded")
	}
	if _, _, err := application.SendTelegramTest(context.Background(), "token", ""); err == nil {
		t.Fatal("test send without a chat succeeded")
	}
}
