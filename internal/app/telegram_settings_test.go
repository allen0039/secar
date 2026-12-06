package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
	"mgb-light/internal/importer/momo"
	"mgb-light/internal/integrations"
	"mgb-light/internal/store"
	"mgb-light/internal/tasks"
	"mgb-light/internal/telegram"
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
	mu               sync.Mutex
	polls            []string
	requests         []string
	sends            []url.Values
	activePolls      int
	maxActivePolls   int
	sendResultChatID int64
}

func (f *switchableTelegramFetcher) Do(ctx context.Context, request fetch.Request) (*fetch.Response, error) {
	f.mu.Lock()
	f.requests = append(f.requests, request.URL)
	f.mu.Unlock()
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
		chatID := f.sendResultChatID
		if chatID == 0 {
			chatID = 424242
		}
		f.mu.Unlock()
		return &fetch.Response{
			Status: http.StatusOK,
			Body: []byte(fmt.Sprintf(
				`{"ok":true,"result":{"message_id":7,"chat":{"id":%d,"type":"private"}}}`,
				chatID,
			)),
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

func (f *switchableTelegramFetcher) requestURLs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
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
	// The reported destination is the Bot API result, not the requested id.
	if messageID != 7 || chatID != "424242" {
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

	// Empty candidates fall back to the saved credentials; the returned chat
	// is still the resolved numeric id from the Bot API.
	if _, chatID, err := application.SendTelegramTest(context.Background(), "", ""); err != nil || chatID != "424242" {
		t.Fatalf("fallback chat=%q err=%v", chatID, err)
	}
}

func TestSendTelegramTestReportsResolvedChatIDForUsername(t *testing.T) {
	cfg := config.Defaults()
	cfg.Telegram.Enabled = true
	cfg.Telegram.BotToken = "saved-token"
	cfg.Telegram.ChatID = "@channel_name"
	fetcher := &switchableTelegramFetcher{sendResultChatID: -1001234567890}
	application := newTelegramRuntimeTestApp(t, cfg, fetcher)

	messageID, chatID, err := application.SendTelegramTest(context.Background(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if messageID != 7 || chatID != "-1001234567890" {
		t.Fatalf("message=%d chat=%q, want the resolved numeric chat", messageID, chatID)
	}
	_, sends, _ := fetcher.snapshot()
	if len(sends) != 1 || sends[0].Get("chat_id") != "@channel_name" {
		t.Fatalf("request did not target the configured username: %#v", sends)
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

func startTelegramReceiptTestTask(t *testing.T, application *App, release <-chan struct{}) *tasks.Operation {
	t.Helper()
	operation, err := application.Tasks.StartWithOptions("momo:import", "momo_import", "receipt test", time.Minute,
		func(_ context.Context, _ func(int, string)) (any, error) {
			<-release
			return &momo.Result{Stats: domain.ImportStats{RowsTotal: 1, ResourcesCreated: 1}}, nil
		}, tasks.StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return operation
}

func TestTelegramImportReceiptUsesOriginalCredentialsAndAuthorization(t *testing.T) {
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

	origin := application.TelegramRuntime()
	release := make(chan struct{})
	operation := startTelegramReceiptTestTask(t, application, release)
	chat := telegram.Chat{ID: 1, Type: "private"}
	user := telegram.User{ID: 42}
	finished := make(chan struct{})
	go func() {
		application.waitTelegramImport(operation, chat, user, origin, "receipt-allowed")
		close(finished)
	}()
	close(release)
	<-finished

	if state := application.telegramFileState("receipt-allowed"); state != telegramFileCompleted {
		t.Fatalf("file state = %q, want completed", state)
	}
	_, sends, _ := fetcher.snapshot()
	if len(sends) != 1 || sends[0].Get("chat_id") != "1" {
		t.Fatalf("import receipt was not sent once: %#v", sends)
	}
}

func TestTelegramImportReceiptSuppressedAfterTokenChange(t *testing.T) {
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

	origin := application.TelegramRuntime()
	release := make(chan struct{})
	operation := startTelegramReceiptTestTask(t, application, release)
	chat := telegram.Chat{ID: 1, Type: "private"}
	user := telegram.User{ID: 42}
	finished := make(chan struct{})
	go func() {
		application.waitTelegramImport(operation, chat, user, origin, "receipt-token-change")
		close(finished)
	}()

	replacement := "token-two"
	if _, err := manager.Update(context.Background(), integrations.Update{TelegramBotToken: &replacement}); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-finished

	// The task still completes and releases its state, but the new bot must not
	// address the old chat.
	if state := application.telegramFileState("receipt-token-change"); state != telegramFileCompleted {
		t.Fatalf("file state = %q, want completed", state)
	}
	if _, sends, _ := fetcher.snapshot(); len(sends) != 0 {
		t.Fatalf("receipt used the replacement token: %#v", sends)
	}
}

func TestTelegramImportReceiptSuppressedAfterAllowListChange(t *testing.T) {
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

	origin := application.TelegramRuntime()
	release := make(chan struct{})
	operation := startTelegramReceiptTestTask(t, application, release)
	chat := telegram.Chat{ID: 1, Type: "private"}
	user := telegram.User{ID: 42}
	finished := make(chan struct{})
	go func() {
		application.waitTelegramImport(operation, chat, user, origin, "receipt-users-change")
		close(finished)
	}()

	replacementUsers := []string{"99"}
	if _, err := manager.Update(context.Background(), integrations.Update{
		TelegramAllowedUserIDs: &replacementUsers,
	}); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-finished

	if state := application.telegramFileState("receipt-users-change"); state != telegramFileCompleted {
		t.Fatalf("file state = %q, want completed", state)
	}
	if _, sends, _ := fetcher.snapshot(); len(sends) != 0 {
		t.Fatalf("receipt escaped the revoked allow-list: %#v", sends)
	}
}

func TestQueuedTelegramMessageCannotStartImportAfterConfigChange(t *testing.T) {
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

	stale := application.TelegramRuntime()
	replacement := "token-two"
	if _, err := manager.Update(context.Background(), integrations.Update{TelegramBotToken: &replacement}); err != nil {
		t.Fatal(err)
	}

	message := telegram.Message{
		MessageID: 10,
		Chat:      telegram.Chat{ID: 1, Type: "private"},
		From:      telegram.User{ID: 42},
		Document: &telegram.Document{
			FileID: "file-1", FileUniqueID: "unique-queued", FileName: "queued.csv", FileSize: 32,
		},
	}
	reply, err := application.handleTelegramMessageWithConfig(context.Background(), message, stale)
	if err != nil || reply != "" {
		t.Fatalf("stale queued message was handled: reply=%q err=%v", reply, err)
	}
	if _, sends, _ := fetcher.snapshot(); len(sends) != 0 {
		t.Fatalf("stale queued message sent a reply: %#v", sends)
	}
	if requests := fetcher.requestURLs(); len(requests) != 0 {
		t.Fatalf("stale queued message reached Telegram: %#v", requests)
	}
}

func TestTelegramImportReceiptSuppressedAfterConfigRoundTrip(t *testing.T) {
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

	origin := application.TelegramRuntime()
	release := make(chan struct{})
	operation := startTelegramReceiptTestTask(t, application, release)
	chat := telegram.Chat{ID: 1, Type: "private"}
	user := telegram.User{ID: 42}
	finished := make(chan struct{})
	go func() {
		application.waitTelegramImport(operation, chat, user, origin, "receipt-round-trip")
		close(finished)
	}()

	// A→B→A restores every value, but it is still a new configuration period:
	// the old receipt must not become valid again.
	original := cfg.Telegram.BotToken
	replacement := "token-two"
	if _, err := manager.Update(context.Background(), integrations.Update{TelegramBotToken: &replacement}); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Update(context.Background(), integrations.Update{TelegramBotToken: &original}); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-finished

	if state := application.telegramFileState("receipt-round-trip"); state != telegramFileCompleted {
		t.Fatalf("file state = %q, want completed", state)
	}
	if _, sends, _ := fetcher.snapshot(); len(sends) != 0 {
		t.Fatalf("receipt was resurrected after A→B→A: %#v", sends)
	}
}

func TestTelegramImportReceiptSuppressedAfterReceiveDisabled(t *testing.T) {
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

	origin := application.TelegramRuntime()
	release := make(chan struct{})
	operation := startTelegramReceiptTestTask(t, application, release)
	chat := telegram.Chat{ID: 1, Type: "private"}
	user := telegram.User{ID: 42}
	finished := make(chan struct{})
	go func() {
		application.waitTelegramImport(operation, chat, user, origin, "receipt-receive-off")
		close(finished)
	}()

	disabled := false
	if _, err := manager.Update(context.Background(), integrations.Update{TelegramCommandsEnabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-finished

	if state := application.telegramFileState("receipt-receive-off"); state != telegramFileCompleted {
		t.Fatalf("file state = %q, want completed", state)
	}
	if _, sends, _ := fetcher.snapshot(); len(sends) != 0 {
		t.Fatalf("receipt was sent after receive was disabled: %#v", sends)
	}
}

func TestQueuedTelegramMessageCannotStartImportAfterAutoImportChange(t *testing.T) {
	cfg := config.Defaults()
	cfg.Telegram.Enabled = true
	cfg.Telegram.BotToken = "token-one"
	cfg.Telegram.ChatID = "chat"
	cfg.Telegram.AllowedUserIDs = []string{"42"}
	cfg.Telegram.ImportEnabled = true
	cfg.Telegram.AutoImport = false
	fetcher := &switchableTelegramFetcher{}
	application := newTelegramRuntimeTestApp(t, cfg, fetcher)
	manager, _ := telegramManager(t, cfg)
	application.Integrations = manager

	stale := application.TelegramRuntime()
	enabled := true
	if _, err := manager.Update(context.Background(), integrations.Update{TelegramAutoImport: &enabled}); err != nil {
		t.Fatal(err)
	}

	message := telegram.Message{
		MessageID: 10,
		Chat:      telegram.Chat{ID: 1, Type: "private"},
		From:      telegram.User{ID: 42},
		Document: &telegram.Document{
			FileID: "file-1", FileUniqueID: "unique-auto-toggle", FileName: "toggle.csv", FileSize: 32,
		},
	}
	reply, err := application.handleTelegramMessageWithConfig(context.Background(), message, stale)
	if err != nil || reply != "" {
		t.Fatalf("stale message handled after auto-import toggle: reply=%q err=%v", reply, err)
	}
	if requests := fetcher.requestURLs(); len(requests) != 0 {
		t.Fatalf("stale message reached Telegram after auto-import toggle: %#v", requests)
	}
}

func TestTelegramPendingConfirmationCannotSurviveConfigRoundTrip(t *testing.T) {
	cfg := config.Defaults()
	cfg.Telegram.Enabled = true
	cfg.Telegram.BotToken = "token-one"
	cfg.Telegram.ChatID = "chat"
	cfg.Telegram.AllowedUserIDs = []string{"42"}
	cfg.Telegram.ImportEnabled = true
	cfg.Telegram.AutoImport = false
	fetcher := &switchableTelegramFetcher{}
	application := newTelegramRuntimeTestApp(t, cfg, fetcher)
	manager, _ := telegramManager(t, cfg)
	application.Integrations = manager

	started := make(chan struct{}, 1)
	application.telegramImportStart = func(path string, cleanup func(string)) (*tasks.Operation, error) {
		started <- struct{}{}
		cleanup(path)
		return nil, fmt.Errorf("import must not start")
	}

	message := telegram.Message{
		MessageID: 10,
		Chat:      telegram.Chat{ID: 1, Type: "private"},
		From:      telegram.User{ID: 42},
		Document: &telegram.Document{
			FileID: "file-1", FileUniqueID: "unique-confirm", FileName: "confirm.csv",
			MimeType: "text/csv", FileSize: 32,
		},
	}
	if reply, err := application.handleTelegramMessage(context.Background(), message); err != nil || reply != "" {
		t.Fatalf("confirmation reply=%q err=%v", reply, err)
	}
	pending := pendingTelegramEntries(application)
	if len(pending) != 1 {
		t.Fatalf("pending confirmations = %#v", pending)
	}
	var confirmMessageID int64
	for _, entry := range pending {
		confirmMessageID = entry.ConfirmMessageID
	}

	original := cfg.Telegram.BotToken
	replacement := "token-two"
	if _, err := manager.Update(context.Background(), integrations.Update{TelegramBotToken: &replacement}); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Update(context.Background(), integrations.Update{TelegramBotToken: &original}); err != nil {
		t.Fatal(err)
	}

	importMessage := telegram.Message{
		MessageID: 11,
		Text:      "/import",
		Chat:      message.Chat,
		From:      message.From,
		ReplyToMessage: &telegram.Message{
			MessageID: confirmMessageID,
		},
	}
	reply, err := application.handleTelegramMessage(context.Background(), importMessage)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, "失效") {
		t.Fatalf("old confirmation was accepted after A→B→A: %q", reply)
	}
	select {
	case <-started:
		t.Fatal("old confirmation started an import after A→B→A")
	default:
	}
	if requests := fetcher.requestURLs(); len(requests) != 1 { // only the confirmation sendMessage
		t.Fatalf("old confirmation reached the download boundary: %#v", requests)
	}
}

// blockingTelegramDownloadFetcher blocks the file download until released so a
// test can save a new configuration while the old poller is mid-flight.
type blockingTelegramDownloadFetcher struct {
	entered      chan struct{}
	release      chan struct{}
	once         sync.Once
	ignoreCancel bool
}

func (f *blockingTelegramDownloadFetcher) Do(ctx context.Context, request fetch.Request) (*fetch.Response, error) {
	switch {
	case strings.Contains(request.URL, "/getFile"):
		body := fmt.Sprintf(
			`{"ok":true,"result":{"file_id":"file-1","file_unique_id":"unique-block","file_size":%d,"file_path":"documents/file_1.csv"}}`,
			len(validTelegramCSV),
		)
		return &fetch.Response{Status: http.StatusOK, Body: []byte(body)}, nil
	case strings.Contains(request.URL, "/file/bot"):
		f.once.Do(func() { close(f.entered) })
		if f.ignoreCancel {
			<-f.release
		} else {
			select {
			case <-f.release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return &fetch.Response{Status: http.StatusOK, Body: []byte(validTelegramCSV)}, nil
	default:
		return &fetch.Response{Status: http.StatusOK, Body: []byte(`{"ok":true,"result":{"message_id":1}}`)}, nil
	}
}

func TestTelegramImportRechecksConfigAfterDownload(t *testing.T) {
	cfg := config.Defaults()
	cfg.App.DataDir = t.TempDir()
	cfg.Telegram.Enabled = true
	cfg.Telegram.BotToken = "token-one"
	cfg.Telegram.ChatID = "chat"
	cfg.Telegram.AllowedUserIDs = []string{"42"}
	cfg.Telegram.ImportEnabled = true
	fetcher := &blockingTelegramDownloadFetcher{entered: make(chan struct{}), release: make(chan struct{})}
	application := &App{
		Config:          cfg,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		Tasks:           tasks.NewManager(),
		telegramFetcher: fetcher,
	}
	t.Cleanup(application.Tasks.CancelAll)
	manager, _ := telegramManager(t, cfg)
	application.Integrations = manager

	started := make(chan struct{}, 1)
	application.telegramImportStart = func(path string, cleanup func(string)) (*tasks.Operation, error) {
		started <- struct{}{}
		cleanup(path)
		return nil, fmt.Errorf("import must not start")
	}

	snapshot := application.TelegramRuntime()
	done := make(chan string, 1)
	go func() {
		reply, _ := application.startTelegramImport(context.Background(),
			telegram.Chat{ID: 1, Type: "private"}, telegram.User{ID: 42},
			telegram.Document{
				FileID: "file-1", FileUniqueID: "unique-block", FileName: "block.csv",
				MimeType: "text/csv", FileSize: int64(len(validTelegramCSV)),
			}, snapshot)
		done <- reply
	}()

	select {
	case <-fetcher.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("download did not start")
	}
	replacement := []string{"99"}
	if _, err := manager.Update(context.Background(), integrations.Update{TelegramAllowedUserIDs: &replacement}); err != nil {
		t.Fatal(err)
	}
	close(fetcher.release)
	reply := <-done

	if !strings.Contains(reply, "配置已变更") {
		t.Fatalf("import was not rejected after the configuration changed mid-download: %q", reply)
	}
	select {
	case <-started:
		t.Fatal("import task started after the configuration changed mid-download")
	default:
	}
	if state := application.telegramFileState("unique-block"); state != telegramFileFailed {
		t.Fatalf("file state = %q, want failed so a retry is possible", state)
	}
	entries, err := os.ReadDir(filepath.Join(cfg.App.DataDir, "imports"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("staged CSV was not cleaned up: %v", entries)
	}
	if !application.beginTelegramFile("unique-block") {
		t.Fatal("failed import did not release the retry claim")
	}
}

func TestTelegramImportDoesNotStartAfterPollerCanceled(t *testing.T) {
	cfg := config.Defaults()
	cfg.App.DataDir = t.TempDir()
	cfg.Telegram.Enabled = true
	cfg.Telegram.BotToken = "token-one"
	cfg.Telegram.ChatID = "chat"
	cfg.Telegram.AllowedUserIDs = []string{"42"}
	cfg.Telegram.ImportEnabled = true
	fetcher := &blockingTelegramDownloadFetcher{
		entered: make(chan struct{}), release: make(chan struct{}), ignoreCancel: true,
	}
	application := &App{
		Config:          cfg,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		Tasks:           tasks.NewManager(),
		telegramFetcher: fetcher,
	}
	t.Cleanup(application.Tasks.CancelAll)

	started := make(chan struct{}, 1)
	application.telegramImportStart = func(path string, cleanup func(string)) (*tasks.Operation, error) {
		started <- struct{}{}
		cleanup(path)
		return nil, fmt.Errorf("import must not start")
	}

	ctx, cancel := context.WithCancel(context.Background())
	snapshot := application.TelegramRuntime()
	done := make(chan string, 1)
	go func() {
		reply, _ := application.startTelegramImport(ctx,
			telegram.Chat{ID: 1, Type: "private"}, telegram.User{ID: 42},
			telegram.Document{
				FileID: "file-1", FileUniqueID: "unique-canceled", FileName: "canceled.csv",
				MimeType: "text/csv", FileSize: int64(len(validTelegramCSV)),
			}, snapshot)
		done <- reply
	}()

	select {
	case <-fetcher.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("download did not start")
	}
	cancel()
	close(fetcher.release)
	reply := <-done

	if !strings.Contains(reply, "接收已停止") {
		t.Fatalf("import was not rejected after the poller was canceled: %q", reply)
	}
	select {
	case <-started:
		t.Fatal("import task started after the poller was canceled")
	default:
	}
	if state := application.telegramFileState("unique-canceled"); state != telegramFileFailed {
		t.Fatalf("file state = %q, want failed so a retry is possible", state)
	}
	entries, err := os.ReadDir(filepath.Join(cfg.App.DataDir, "imports"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("staged CSV was not cleaned up: %v", entries)
	}
}
