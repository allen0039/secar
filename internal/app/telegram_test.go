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
	"unicode/utf8"

	"mgb-light/internal/config"
	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
	"mgb-light/internal/importer/momo"
	"mgb-light/internal/tasks"
	"mgb-light/internal/telegram"
)

func TestTruncateTextForTelegramKeepsValidUTF8(t *testing.T) {
	value := "中文标题" + "测试" + "结尾"
	truncated := truncateTextForTelegram(value, 10)
	if !utf8.ValidString(truncated) {
		t.Fatalf("truncated text is not valid UTF-8: %q", truncated)
	}
	if len(truncated) > 13 {
		t.Fatalf("truncated text is longer than expected: %q", truncated)
	}
	if truncateTextForTelegram("short", 20) != "short" {
		t.Fatal("short text was modified")
	}
}

const validTelegramCSV = "title,magnets,is_uncensored,forum_id,magnet_hash\n"

type fakeTelegramFetcher struct {
	mu         sync.Mutex
	requests   []fetch.Request
	sends      []string
	fileBody   []byte
	fileSize   int64
	filePath   string
	sendID     int64
	nextSendID int64
}

func (f *fakeTelegramFetcher) Do(_ context.Context, request fetch.Request) (*fetch.Response, error) {
	f.mu.Lock()
	f.requests = append(f.requests, request)
	fileBody := f.fileBody
	fileSize := f.fileSize
	filePath := f.filePath
	sendID := f.sendID
	f.mu.Unlock()

	switch {
	case strings.Contains(request.URL, "/getFile"):
		body := fmt.Sprintf(
			`{"ok":true,"result":{"file_id":"file-1","file_unique_id":"unique-1","file_size":%d,"file_path":%q}}`,
			fileSize, filePath,
		)
		return &fetch.Response{Status: http.StatusOK, Body: []byte(body)}, nil
	case strings.Contains(request.URL, "/file/bot"):
		return &fetch.Response{Status: http.StatusOK, Body: fileBody}, nil
	case strings.Contains(request.URL, "/sendMessage"):
		values, _ := url.ParseQuery(string(request.Body))
		f.mu.Lock()
		f.sends = append(f.sends, values.Get("text"))
		if f.nextSendID == 0 {
			f.nextSendID = sendID
			if f.nextSendID == 0 {
				f.nextSendID = 1
			}
		}
		messageID := f.nextSendID
		f.nextSendID++
		f.mu.Unlock()
		return &fetch.Response{
			Status: http.StatusOK,
			Body:   []byte(fmt.Sprintf(`{"ok":true,"result":{"message_id":%d}}`, messageID)),
		}, nil
	default:
		return &fetch.Response{Status: http.StatusNotFound, Body: []byte(`{"ok":false}`)}, nil
	}
}

func (f *fakeTelegramFetcher) countPurpose(purpose string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, request := range f.requests {
		if request.Purpose == purpose {
			count++
		}
	}
	return count
}

func (f *fakeTelegramFetcher) sentTexts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sends...)
}

func (f *fakeTelegramFetcher) lastGetFileID() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for index := len(f.requests) - 1; index >= 0; index-- {
		if f.requests[index].Purpose != "telegram_get_file" {
			continue
		}
		parsed, err := url.Parse(f.requests[index].URL)
		if err != nil {
			return ""
		}
		return parsed.Query().Get("file_id")
	}
	return ""
}

func pendingTelegramByID(application *App) map[telegramConfirmKey]pendingTelegramImport {
	application.telegramMu.Lock()
	defer application.telegramMu.Unlock()
	out := make(map[telegramConfirmKey]pendingTelegramImport, len(application.telegramPendingByID))
	for key, pending := range application.telegramPendingByID {
		out[key] = pending
	}
	return out
}

func newTelegramImportTestApp(t *testing.T, fetcher *fakeTelegramFetcher) *App {
	t.Helper()
	cfg := config.Defaults()
	cfg.App.DataDir = t.TempDir()
	cfg.Telegram.Enabled = true
	cfg.Telegram.BotToken = "token"
	cfg.Telegram.AllowedUserIDs = []string{"42"}
	cfg.Telegram.ImportEnabled = true
	application := &App{
		Config:          cfg,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		Tasks:           tasks.NewManager(),
		telegramFetcher: fetcher,
	}
	t.Cleanup(application.Tasks.CancelAll)
	return application
}

func fakeTelegramFetcherWithCSV(body string) *fakeTelegramFetcher {
	return &fakeTelegramFetcher{
		fileBody: []byte(body), fileSize: int64(len(body)),
		filePath: "documents/file_1.csv", sendID: 77,
	}
}

func telegramCSVMessage(uniqueID, name string, size int64, chatType string, chatID int64) telegram.Message {
	return telegram.Message{
		MessageID: 10,
		Chat:      telegram.Chat{ID: chatID, Type: chatType},
		From:      telegram.User{ID: 42},
		Document: &telegram.Document{
			FileID: "file-1", FileUniqueID: uniqueID, FileName: name,
			MimeType: "text/csv", FileSize: size,
		},
	}
}

type startedImport struct {
	path string
	size int64
	mode os.FileMode
	err  error
}

// installBlockingImportStarter replaces the real x1080 start with a task that
// stays running until release is called. It reports the temp path it received.
func installBlockingImportStarter(t *testing.T, application *App) (chan startedImport, func()) {
	t.Helper()
	started := make(chan startedImport, 4)
	releaseChannel := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(releaseChannel) }) }
	application.telegramImportStart = func(path string, cleanup func(string)) (*tasks.Operation, error) {
		info, err := os.Stat(path)
		item := startedImport{path: path, err: err}
		if err == nil {
			item.size = info.Size()
			item.mode = info.Mode().Perm()
		}
		started <- item
		return application.Tasks.StartWithOptions("momo:import", "momo_import", "test import", time.Minute,
			func(_ context.Context, _ func(int, string)) (any, error) {
				<-releaseChannel
				return &momo.Result{Stats: domain.ImportStats{
					RowsTotal: 5, ResourcesCreated: 3, ResourcesSkipped: 2,
					MoviesCreated: 1, ED2KLinks: 4,
				}}, nil
			}, tasks.StartOptions{Done: func() { cleanup(path) }})
	}
	t.Cleanup(release)
	return started, release
}

func waitForTelegramFileState(t *testing.T, application *App, uniqueID string, want telegramFileState) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if application.telegramFileState(uniqueID) == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("file state %q for %s not reached; got %q", want, uniqueID, application.telegramFileState(uniqueID))
}

func waitForTelegramSend(t *testing.T, fetcher *fakeTelegramFetcher, fragment string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, text := range fetcher.sentTexts() {
			if strings.Contains(text, fragment) {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no Telegram message containing %q; sent=%#v", fragment, fetcher.sentTexts())
}

func pendingTelegramEntries(application *App) map[string]pendingTelegramImport {
	application.telegramMu.Lock()
	defer application.telegramMu.Unlock()
	out := make(map[string]pendingTelegramImport, len(application.telegramPending))
	for key, pending := range application.telegramPending {
		out[key] = pending
	}
	return out
}

func TestTelegramCSVRequiresUserAllowList(t *testing.T) {
	fetcher := fakeTelegramFetcherWithCSV(validTelegramCSV)
	application := newTelegramImportTestApp(t, fetcher)
	application.Config.Telegram.AllowedUserIDs = nil
	reply, err := application.handleTelegramMessage(context.Background(),
		telegramCSVMessage("unique", "export.csv", 100, "private", 42))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, "MGB_TELEGRAM_ALLOWED_USER_IDS") {
		t.Fatalf("reply = %q", reply)
	}
	if fetcher.countPurpose("telegram_get_file") != 0 {
		t.Fatal("file was resolved without a user allow-list")
	}
}

func TestTelegramCSVGroupRequiresAllowedChat(t *testing.T) {
	fetcher := fakeTelegramFetcherWithCSV(validTelegramCSV)
	application := newTelegramImportTestApp(t, fetcher)

	reply, err := application.handleTelegramMessage(context.Background(),
		telegramCSVMessage("unique", "export.csv", 100, "supergroup", -100111))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, "MGB_TELEGRAM_ALLOWED_CHAT_IDS") {
		t.Fatalf("reply without chat allow-list = %q", reply)
	}

	application.Config.Telegram.AllowedChatIDs = []string{"-100999"}
	reply, err = application.handleTelegramMessage(context.Background(),
		telegramCSVMessage("unique", "export.csv", 100, "group", -100111))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, "不在") {
		t.Fatalf("reply with mismatched chat = %q", reply)
	}
	if fetcher.countPurpose("telegram_get_file") != 0 {
		t.Fatal("file was resolved for a disallowed group")
	}
}

func TestTelegramCSVNonCSVIsIgnored(t *testing.T) {
	fetcher := fakeTelegramFetcherWithCSV(validTelegramCSV)
	application := newTelegramImportTestApp(t, fetcher)
	reply, err := application.handleTelegramMessage(context.Background(),
		telegramCSVMessage("unique", "notes.txt", 100, "private", 42))
	if err != nil {
		t.Fatal(err)
	}
	if reply != "" {
		t.Fatalf("non-CSV document produced a reply: %q", reply)
	}
	if fetcher.countPurpose("telegram_get_file") != 0 {
		t.Fatal("non-CSV document was downloaded")
	}
	if len(pendingTelegramEntries(application)) != 0 {
		t.Fatal("non-CSV document created a pending import")
	}
}

func TestTelegramCSVTooLargeIsRejectedBeforeDownload(t *testing.T) {
	fetcher := fakeTelegramFetcherWithCSV(validTelegramCSV)
	application := newTelegramImportTestApp(t, fetcher)
	application.Config.Telegram.ImportMaxBytes = 1 << 20
	reply, err := application.handleTelegramMessage(context.Background(),
		telegramCSVMessage("unique", "big.csv", 2<<20, "private", 42))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, "超过导入上限") {
		t.Fatalf("reply = %q", reply)
	}
	if fetcher.countPurpose("telegram_get_file") != 0 {
		t.Fatal("oversized file was resolved")
	}
}

func TestTelegramCSVDefaultModeConfirmsThenImports(t *testing.T) {
	fetcher := fakeTelegramFetcherWithCSV(validTelegramCSV)
	application := newTelegramImportTestApp(t, fetcher)
	started, release := installBlockingImportStarter(t, application)

	message := telegramCSVMessage("unique-default", "export.csv", int64(len(validTelegramCSV)), "private", 42)
	reply, err := application.handleTelegramMessage(context.Background(), message)
	if err != nil {
		t.Fatal(err)
	}
	if reply != "" {
		t.Fatalf("confirmation should be sent directly, handler reply = %q", reply)
	}
	sent := fetcher.sentTexts()
	if len(sent) != 1 || !strings.Contains(sent[0], "检测到 CSV 文件") || !strings.Contains(sent[0], "/import") {
		t.Fatalf("confirmation = %#v", sent)
	}
	pending := pendingTelegramEntries(application)
	if len(pending) != 1 {
		t.Fatalf("pending = %#v", pending)
	}
	if fetcher.countPurpose("telegram_get_file") != 0 {
		t.Fatal("file was downloaded before /import")
	}
	pendingItem := pending[telegramPendingKey(message.Chat.ID, message.From.ID)]

	importMessage := telegram.Message{
		MessageID: 11,
		Text:      "/import",
		Chat:      message.Chat,
		From:      message.From,
		ReplyToMessage: &telegram.Message{
			MessageID: pendingItem.ConfirmMessageID,
		},
	}
	reply, err = application.handleTelegramMessage(context.Background(), importMessage)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, "已开始导入") {
		t.Fatalf("import reply = %q", reply)
	}
	if len(pendingTelegramEntries(application)) != 0 {
		t.Fatal("pending import was not cleared after /import")
	}
	download := <-started
	if download.err != nil {
		t.Fatalf("temporary file is not readable: %v", download.err)
	}
	if download.size != int64(len(validTelegramCSV)) || download.mode != 0o600 {
		t.Fatalf("temporary file size=%d mode=%04o", download.size, download.mode)
	}
	if !strings.HasPrefix(download.path, filepath.Join(application.Config.App.DataDir, "imports")) {
		t.Fatalf("temporary file is outside the imports directory: %s", download.path)
	}
	if fetcher.countPurpose("telegram_get_file") != 1 || fetcher.countPurpose("telegram_file") != 1 {
		t.Fatalf("download calls: getFile=%d file=%d",
			fetcher.countPurpose("telegram_get_file"), fetcher.countPurpose("telegram_file"))
	}
	waitForTelegramFileState(t, application, "unique-default", telegramFileProcessing)
	release()
	waitForTelegramFileState(t, application, "unique-default", telegramFileCompleted)
	waitForTelegramSend(t, fetcher, "新增资源 3")
	waitForTelegramSend(t, fetcher, "ED2K 4")

	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, statErr := os.Stat(download.path); os.IsNotExist(statErr) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("temporary file was not cleaned up: %s", download.path)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestTelegramCSVImportReplySelectsExactConfirmation(t *testing.T) {
	fetcher := fakeTelegramFetcherWithCSV(validTelegramCSV)
	application := newTelegramImportTestApp(t, fetcher)
	started, release := installBlockingImportStarter(t, application)

	size := int64(len(validTelegramCSV))
	first := telegramCSVMessage("unique-a", "a.csv", size, "private", 42)
	first.Document.FileID = "file-a"
	second := telegramCSVMessage("unique-b", "b.csv", size, "private", 42)
	second.Document.FileID = "file-b"

	if _, err := application.handleTelegramMessage(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	if _, err := application.handleTelegramMessage(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	byID := pendingTelegramByID(application)
	if len(byID) != 2 {
		t.Fatalf("pending confirmations = %d, want 2", len(byID))
	}
	var confirmA int64
	for _, pending := range byID {
		if pending.Document.FileID == "file-a" {
			confirmA = pending.ConfirmMessageID
		}
	}
	if confirmA == 0 {
		t.Fatal("confirmation for the first file was not retained")
	}

	importMessage := telegram.Message{
		MessageID: 20,
		Text:      "/import",
		Chat:      first.Chat,
		From:      first.From,
		ReplyToMessage: &telegram.Message{
			MessageID: confirmA,
		},
	}
	reply, err := application.handleTelegramMessage(context.Background(), importMessage)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, "已开始导入") {
		t.Fatalf("import reply = %q", reply)
	}
	download := <-started
	if download.err != nil {
		t.Fatalf("temporary file is not readable: %v", download.err)
	}
	if got := fetcher.lastGetFileID(); got != "file-a" {
		t.Fatalf("reply to A imported file_id %q, want file-a", got)
	}
	latest := pendingTelegramEntries(application)
	if len(latest) != 1 || latest[telegramPendingKey(second.Chat.ID, second.From.ID)].Document.FileID != "file-b" {
		t.Fatalf("latest pending should still be B: %#v", latest)
	}
	release()
	waitForTelegramFileState(t, application, "unique-a", telegramFileCompleted)
}

func TestTelegramCSVImportReplyToUnknownConfirmationDoesNotFallBack(t *testing.T) {
	fetcher := fakeTelegramFetcherWithCSV(validTelegramCSV)
	application := newTelegramImportTestApp(t, fetcher)

	message := telegramCSVMessage("unique-only", "only.csv", int64(len(validTelegramCSV)), "private", 42)
	if _, err := application.handleTelegramMessage(context.Background(), message); err != nil {
		t.Fatal(err)
	}
	reply, err := application.handleTelegramMessage(context.Background(), telegram.Message{
		MessageID: 21,
		Text:      "/import",
		Chat:      message.Chat,
		From:      message.From,
		ReplyToMessage: &telegram.Message{
			MessageID: 999999,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, "没有待确认") {
		t.Fatalf("unknown confirmation reply = %q", reply)
	}
	if fetcher.countPurpose("telegram_get_file") != 0 {
		t.Fatal("reply to an unknown confirmation imported a different file")
	}
	if len(pendingTelegramEntries(application)) != 1 {
		t.Fatal("the valid pending confirmation was consumed by an unrelated reply")
	}
}

func TestTelegramCSVAutoModeStartsImmediately(t *testing.T) {
	fetcher := fakeTelegramFetcherWithCSV(validTelegramCSV)
	application := newTelegramImportTestApp(t, fetcher)
	application.Config.Telegram.AutoImport = true
	started, release := installBlockingImportStarter(t, application)

	reply, err := application.handleTelegramMessage(context.Background(),
		telegramCSVMessage("unique-auto", "export.csv", int64(len(validTelegramCSV)), "private", 42))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, "已开始导入") {
		t.Fatalf("reply = %q", reply)
	}
	download := <-started
	if download.err != nil {
		t.Fatalf("temporary file is not readable: %v", download.err)
	}
	if len(pendingTelegramEntries(application)) != 0 {
		t.Fatal("auto mode must not create a pending confirmation")
	}
	release()
	waitForTelegramFileState(t, application, "unique-auto", telegramFileCompleted)
}

func TestTelegramCSVDuplicateUniqueID(t *testing.T) {
	fetcher := fakeTelegramFetcherWithCSV(validTelegramCSV)
	application := newTelegramImportTestApp(t, fetcher)
	application.Config.Telegram.AutoImport = true
	started, release := installBlockingImportStarter(t, application)

	message := telegramCSVMessage("unique-dup", "export.csv", int64(len(validTelegramCSV)), "private", 42)
	if _, err := application.handleTelegramMessage(context.Background(), message); err != nil {
		t.Fatal(err)
	}
	<-started
	reply, err := application.handleTelegramMessage(context.Background(), message)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, "正在导入") {
		t.Fatalf("in-flight duplicate reply = %q", reply)
	}
	if fetcher.countPurpose("telegram_get_file") != 1 {
		t.Fatal("in-flight duplicate was downloaded again")
	}
	release()
	waitForTelegramFileState(t, application, "unique-dup", telegramFileCompleted)

	reply, err = application.handleTelegramMessage(context.Background(), message)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, "已导入过") {
		t.Fatalf("completed duplicate reply = %q", reply)
	}
	if fetcher.countPurpose("telegram_get_file") != 1 {
		t.Fatal("completed duplicate was downloaded again")
	}
}

func TestTelegramCSVCancelClearsPending(t *testing.T) {
	fetcher := fakeTelegramFetcherWithCSV(validTelegramCSV)
	application := newTelegramImportTestApp(t, fetcher)

	message := telegramCSVMessage("unique-cancel", "export.csv", int64(len(validTelegramCSV)), "private", 42)
	if _, err := application.handleTelegramMessage(context.Background(), message); err != nil {
		t.Fatal(err)
	}
	if len(pendingTelegramEntries(application)) != 1 {
		t.Fatal("confirmation was not stored")
	}
	cancel := telegram.Message{MessageID: 12, Text: "/cancel", Chat: message.Chat, From: message.From}
	reply, err := application.handleTelegramMessage(context.Background(), cancel)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, "已取消") {
		t.Fatalf("cancel reply = %q", reply)
	}
	if len(pendingTelegramEntries(application)) != 0 {
		t.Fatal("pending import survived /cancel")
	}
	importReply, err := application.handleTelegramMessage(context.Background(), telegram.Message{
		MessageID: 13, Text: "/import", Chat: message.Chat, From: message.From,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(importReply, "没有待确认") {
		t.Fatalf("import after cancel reply = %q", importReply)
	}
}

func TestTelegramCSVInvalidHeaderIsRejectedAndCleaned(t *testing.T) {
	fetcher := fakeTelegramFetcherWithCSV("not,a,valid,header\n")
	application := newTelegramImportTestApp(t, fetcher)
	application.Config.Telegram.AutoImport = true

	reply, err := application.handleTelegramMessage(context.Background(),
		telegramCSVMessage("unique-bad", "export.csv", 20, "private", 42))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, "CSV 格式校验失败") {
		t.Fatalf("reply = %q", reply)
	}
	if state := application.telegramFileState("unique-bad"); state != telegramFileFailed {
		t.Fatalf("file state = %q", state)
	}
	entries, err := os.ReadDir(filepath.Join(application.Config.App.DataDir, "imports"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temporary files were not cleaned: %#v", entries)
	}
}
