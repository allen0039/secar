package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"mgb-light/internal/fetch"
	"mgb-light/internal/importer/momo"
	"mgb-light/internal/proxy"
	"mgb-light/internal/tasks"
	"mgb-light/internal/telegram"
)

const (
	telegramPendingTTL = 30 * time.Minute
	telegramFileTTL    = 24 * time.Hour
	telegramDefaultMax = 20 << 20
)

type telegramFileState string

const (
	telegramFileProcessing telegramFileState = "processing"
	telegramFileCompleted  telegramFileState = "completed"
	telegramFileFailed     telegramFileState = "failed"
)

type telegramImportRecord struct {
	state     telegramFileState
	updatedAt time.Time
}

// pendingTelegramImport holds only metadata about a forwarded file. The file
// itself is downloaded after the operator confirms with /import. Generation
// records the configuration period that authorized the confirmation: an
// A→B→A save still produces a new generation, so an old confirmation cannot
// be replayed once any save has landed.
type pendingTelegramImport struct {
	Document         telegram.Document
	ChatID           int64
	UserID           int64
	ConfirmMessageID int64
	ExpiresAt        time.Time
	Generation       <-chan struct{}
}

// telegramConfirmKey identifies an exact pending confirmation. Telegram message
// ids are unique per chat, not globally, so the chat id is part of the key.
type telegramConfirmKey struct {
	ChatID    int64
	MessageID int64
}

type telegramFileTooLargeError struct {
	Size  int64
	Limit int64
}

func (e *telegramFileTooLargeError) Error() string {
	if e.Size > 0 {
		return fmt.Sprintf("Telegram file is %d bytes; limit is %d bytes", e.Size, e.Limit)
	}
	return fmt.Sprintf("Telegram file exceeds the %d byte limit", e.Limit)
}

// handleTelegramDocument decides what to do with a forwarded attachment.
// Non-CSV documents are ignored unless the caption carries an explicit bot
// command, which keeps group chats quiet.
func (a *App) handleTelegramDocument(ctx context.Context, message telegram.Message, snapshot telegramRuntime) (string, error) {
	document := message.Document
	if document == nil {
		return "", nil
	}
	if !snapshot.ImportEnabled {
		return "CSV 导入功能未启用。", nil
	}
	if reason := a.telegramImportAccessError(message.Chat, message.From, snapshot); reason != "" {
		return reason, nil
	}
	if strings.TrimSpace(document.FileID) == "" {
		return "无法读取该文件：Telegram 未返回 file_id。", nil
	}
	limit := telegramImportLimit(snapshot)
	if document.FileSize > limit {
		return telegramFileTooLargeMessage(&telegramFileTooLargeError{Size: document.FileSize, Limit: limit}), nil
	}

	switch telegramSlashCommand(message.Caption) {
	case "import":
		return a.startTelegramImport(ctx, message.Chat, message.From, *document, snapshot)
	case "cancel":
		return a.cancelTelegramPending(message.Chat.ID, message.From.ID), nil
	}

	switch a.telegramFileState(document.FileUniqueID) {
	case telegramFileProcessing:
		return "该文件正在导入。", nil
	case telegramFileCompleted:
		return "该文件已导入过。", nil
	}

	if snapshot.AutoImport {
		return a.startTelegramImport(ctx, message.Chat, message.From, *document, snapshot)
	}

	confirmation := fmt.Sprintf(
		"检测到 CSV 文件：%s\n大小：%s\n回复 /import 确认导入，或发送 /cancel 取消。",
		telegramDocumentDisplayName(document.FileName), formatTelegramFileSize(document.FileSize),
	)
	messageID, err := a.sendTelegramTextWithID(ctx, message.Chat.ID, confirmation, snapshot)
	if err != nil {
		return "", err
	}
	a.storeTelegramPending(pendingTelegramImport{
		Document:         *document,
		ChatID:           message.Chat.ID,
		UserID:           message.From.ID,
		ConfirmMessageID: messageID,
		ExpiresAt:        time.Now().Add(telegramPendingTTL),
		Generation:       snapshot.generation,
	})
	// The confirmation was already sent so its id could be recorded; Run must
	// not send a second copy of it.
	return "", nil
}

// handleTelegramImportCommand imports the newest pending CSV for this
// chat/user, or a CSV document that the command replies to.
func (a *App) handleTelegramImportCommand(ctx context.Context, message telegram.Message, snapshot telegramRuntime) (string, error) {
	if !snapshot.ImportEnabled {
		return "CSV 导入功能未启用。", nil
	}
	if reason := a.telegramImportAccessError(message.Chat, message.From, snapshot); reason != "" {
		return reason, nil
	}
	var replyTo int64
	if message.ReplyToMessage != nil {
		replyTo = message.ReplyToMessage.MessageID
	}
	pending, ok, expired := a.takeTelegramPending(message.Chat.ID, message.From.ID, replyTo)
	if !ok {
		if expired {
			return "待确认的 CSV 文件已过期，请重新发送。", nil
		}
		if message.ReplyToMessage != nil && message.ReplyToMessage.Document != nil &&
			isTelegramCSVFileName(message.ReplyToMessage.Document.FileName) {
			document := *message.ReplyToMessage.Document
			limit := telegramImportLimit(snapshot)
			if document.FileSize > limit {
				return telegramFileTooLargeMessage(&telegramFileTooLargeError{
					Size: document.FileSize, Limit: limit,
				}), nil
			}
			return a.startTelegramImport(ctx, message.Chat, message.From, document, snapshot)
		}
		return "没有待确认的 CSV 文件。请先发送 .csv 文件。", nil
	}
	// The confirmation belongs to the generation that sent it. Channel
	// identity rejects a confirmation replayed after A→B→A or after an
	// auto-import toggle, even if the supervisor has not pruned it yet.
	if pending.Generation != snapshot.generation {
		return "待确认的 CSV 文件已失效，请重新发送。", nil
	}
	if pending.Document.FileSize > telegramImportLimit(snapshot) {
		return telegramFileTooLargeMessage(&telegramFileTooLargeError{
			Size: pending.Document.FileSize, Limit: telegramImportLimit(snapshot),
		}), nil
	}
	return a.startTelegramImport(ctx, message.Chat, message.From, pending.Document, snapshot)
}

func (a *App) handleTelegramCancelCommand(message telegram.Message) (string, error) {
	return a.cancelTelegramPending(message.Chat.ID, message.From.ID), nil
}

func (a *App) cancelTelegramPending(chatID, userID int64) string {
	a.telegramMu.Lock()
	defer a.telegramMu.Unlock()
	if a.telegramPending == nil {
		return "没有待确认的 CSV 文件。"
	}
	key := telegramPendingKey(chatID, userID)
	pending, ok := a.telegramPending[key]
	if !ok {
		return "没有待确认的 CSV 文件。"
	}
	delete(a.telegramPending, key)
	delete(a.telegramPendingByID, telegramConfirmKey{
		ChatID: pending.ChatID, MessageID: pending.ConfirmMessageID,
	})
	return "已取消待导入的 CSV 文件。"
}

// telegramImportAccessError enforces the import allow-lists. The regular bot
// commands stay usable with an empty allow-list, but file imports never do.
func (a *App) telegramImportAccessError(chat telegram.Chat, user telegram.User, snapshot telegramRuntime) string {
	if len(snapshot.AllowedUserIDs) == 0 {
		return "CSV 导入需要先配置 MGB_TELEGRAM_ALLOWED_USER_IDS 用户白名单。"
	}
	if !containsTelegramID(snapshot.AllowedUserIDs, user.ID) {
		return "未授权的 Telegram 用户。"
	}
	chatType := strings.ToLower(strings.TrimSpace(chat.Type))
	if chatType == "group" || chatType == "supergroup" {
		if len(snapshot.AllowedChatIDs) == 0 {
			return "群组导入需要配置 MGB_TELEGRAM_ALLOWED_CHAT_IDS 聊天白名单。"
		}
		if !containsTelegramID(snapshot.AllowedChatIDs, chat.ID) {
			return "当前群组不在 MGB_TELEGRAM_ALLOWED_CHAT_IDS 白名单中。"
		}
		return ""
	}
	// In private chats the user allow-list is authoritative; an optional chat
	// allow-list still narrows access when the operator configured one.
	if len(snapshot.AllowedChatIDs) > 0 && !containsTelegramID(snapshot.AllowedChatIDs, chat.ID) {
		return "当前聊天不在 MGB_TELEGRAM_ALLOWED_CHAT_IDS 白名单中。"
	}
	return ""
}

func telegramImportLimit(snapshot telegramRuntime) int64 {
	limit := snapshot.ImportMaxBytes
	if limit <= 0 {
		return telegramDefaultMax
	}
	return limit
}

func (a *App) startTelegramImport(ctx context.Context, chat telegram.Chat, user telegram.User, document telegram.Document, snapshot telegramRuntime) (string, error) {
	// Re-check immediately before downloading: a save can land between the
	// handler entry check and this point, and the downloaded file must not be
	// imported under a configuration the operator already replaced.
	if !a.telegramSnapshotCurrent(snapshot) {
		return "Telegram 配置已变更，本次文件未导入。", nil
	}
	uniqueID := strings.TrimSpace(document.FileUniqueID)
	if !a.beginTelegramFile(uniqueID) {
		switch a.telegramFileState(uniqueID) {
		case telegramFileCompleted:
			return "该文件已导入过。", nil
		default:
			return "该文件正在导入。", nil
		}
	}
	path, cleanup, err := a.downloadTelegramCSV(ctx, &document, snapshot)
	if err != nil {
		a.markTelegramFile(uniqueID, telegramFileFailed)
		return telegramImportErrorMessage(err), nil
	}
	// The download runs on the old poller's behalf, but the import task is
	// independent of it. Re-check the poller and the configuration at this
	// boundary: a save or cancellation during the download must clean up the
	// staged file and release the retry claim instead of starting a task under
	// credentials or permissions the operator already replaced.
	if !a.telegramSnapshotCurrent(snapshot) {
		cleanup(path)
		a.markTelegramFile(uniqueID, telegramFileFailed)
		return "Telegram 配置已变更，本次文件未导入。", nil
	}
	if ctx.Err() != nil {
		cleanup(path)
		a.markTelegramFile(uniqueID, telegramFileFailed)
		return "Telegram 接收已停止，本次文件未导入。", nil
	}
	operation, err := a.startMomoImportForTelegram(path, cleanup)
	if err != nil {
		cleanup(path)
		a.markTelegramFile(uniqueID, telegramFileFailed)
		if errors.Is(err, tasks.ErrAlreadyRunning) {
			return "已有导入任务正在运行，本次文件未导入。", nil
		}
		return "导入启动失败：" + proxy.RedactText(err.Error()), nil
	}
	// The task runs on the application task manager, not on the poller
	// context: canceling the old poller must not cancel an import that was
	// already authorized and started. The receipt stays bound to the original
	// snapshot and is suppressed if the live configuration no longer matches.
	go a.waitTelegramImport(operation, chat, user, snapshot, uniqueID)
	return fmt.Sprintf("已开始导入 %s，完成后会在此聊天发送结果。",
		telegramDocumentDisplayName(document.FileName)), nil
}

// startMomoImportForTelegram is overridable in tests; production always uses
// the existing unified resource CSV import path with cleanup owned by the task.
func (a *App) startMomoImportForTelegram(path string, cleanup func(string)) (*tasks.Operation, error) {
	if a.telegramImportStart != nil {
		return a.telegramImportStart(path, cleanup)
	}
	return a.StartMomoImportWithCleanup(path, false, 1000, cleanup)
}

func (a *App) downloadTelegramCSV(ctx context.Context, document *telegram.Document, snapshot telegramRuntime) (string, func(string), error) {
	limit := telegramImportLimit(snapshot)
	client := a.telegramClientFor(snapshot)
	file, err := client.GetFile(ctx, document.FileID)
	if err != nil {
		return "", nil, fmt.Errorf("获取 Telegram 文件信息失败：%w", err)
	}
	if file.FileSize > limit {
		return "", nil, &telegramFileTooLargeError{Size: file.FileSize, Limit: limit}
	}
	data, err := client.DownloadFile(ctx, file.FilePath, limit)
	if err != nil {
		if isTelegramBodyLimitError(err) {
			return "", nil, &telegramFileTooLargeError{Limit: limit}
		}
		return "", nil, fmt.Errorf("下载 Telegram 文件失败：%w", err)
	}
	if int64(len(data)) > limit {
		return "", nil, &telegramFileTooLargeError{Size: int64(len(data)), Limit: limit}
	}

	dir := filepath.Join(a.Config.App.DataDir, "imports")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, fmt.Errorf("创建导入临时目录失败：%w", err)
	}
	temp, err := os.CreateTemp(dir, "telegram-*.csv")
	if err != nil {
		return "", nil, fmt.Errorf("创建导入临时文件失败：%w", err)
	}
	path := temp.Name()
	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		_ = os.Remove(path)
		return "", nil, fmt.Errorf("设置导入临时文件权限失败：%w", err)
	}
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		_ = os.Remove(path)
		return "", nil, fmt.Errorf("写入导入临时文件失败：%w", err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(path)
		return "", nil, fmt.Errorf("写入导入临时文件失败：%w", err)
	}

	header, err := os.Open(path)
	if err != nil {
		_ = os.Remove(path)
		return "", nil, fmt.Errorf("读取导入临时文件失败：%w", err)
	}
	_, parseErr := momo.NewReader(header)
	header.Close()
	if parseErr != nil {
		_ = os.Remove(path)
		return "", nil, fmt.Errorf("CSV 格式校验失败：%w", parseErr)
	}
	return path, func(string) { _ = os.Remove(path) }, nil
}

func (a *App) waitTelegramImport(started *tasks.Operation, chat telegram.Chat, user telegram.User, origin telegramRuntime, uniqueID string) {
	operation, err := a.Tasks.Wait(context.Background(), started.ID)
	var text string
	switch {
	case err != nil:
		a.markTelegramFile(uniqueID, telegramFileFailed)
		text = "资源 CSV 导入失败：" + proxy.RedactText(err.Error())
	case operation.State == tasks.StateSucceeded:
		a.markTelegramFile(uniqueID, telegramFileCompleted)
		text = formatTelegramImportResult(operation.Result)
	case operation.State == tasks.StateFailed || operation.State == tasks.StateCanceled:
		a.markTelegramFile(uniqueID, telegramFileFailed)
		reason := strings.TrimSpace(operation.Error)
		if reason == "" {
			reason = "导入任务未完成"
		}
		text = "资源 CSV 导入失败：" + truncateTextForTelegram(proxy.RedactText(reason), 500)
	default:
		a.markTelegramFile(uniqueID, telegramFileFailed)
		text = "资源 CSV 导入状态未知。"
	}
	// The import itself completes and releases its file under the task
	// manager. The result reply, however, belongs to the configuration that
	// authorized it: after any save the new bot must not address the old chat.
	// Validation and client construction both use the original snapshot, so a
	// save landing between the check and the send cannot swap in a new token.
	if !a.telegramReceiptAllowed(origin, chat, user) {
		if a.Logger != nil {
			a.Logger.Warn("Telegram import result suppressed after configuration change",
				"purpose", "telegram_import_receipt")
		}
		return
	}
	if sendErr := a.telegramClientFor(origin).SendTo(context.Background(),
		strconv.FormatInt(chat.ID, 10), text); sendErr != nil && a.Logger != nil {
		a.Logger.Warn("send Telegram import result failed", "error", proxy.RedactText(sendErr.Error()))
	}
}

// telegramReceiptAllowed binds an asynchronous import receipt to the
// configuration generation that started it. Any save (including A→B→A) makes
// the old generation stale, even when the live values look identical, and the
// requester is re-authorized against the original snapshot rather than a
// second live read.
func (a *App) telegramReceiptAllowed(origin telegramRuntime, chat telegram.Chat, user telegram.User) bool {
	if !origin.CommandsEnabled || !origin.ImportEnabled {
		return false
	}
	if a.telegramImportAccessError(chat, user, origin) != "" {
		return false
	}
	return a.telegramSnapshotCurrent(origin)
}

func formatTelegramImportResult(value any) string {
	result, ok := value.(*momo.Result)
	if !ok || result == nil {
		return "资源 CSV 导入成功。"
	}
	stats := result.Stats
	return fmt.Sprintf(
		"资源 CSV 导入成功：\n行数 %d\n新增资源 %d\n跳过资源 %d\n新增影片 %d\nED2K %d%s",
		stats.RowsTotal, stats.ResourcesCreated, stats.ResourcesSkipped,
		stats.MoviesCreated, stats.ED2KLinks, formatImportAnomalies(stats),
	)
}

func telegramImportErrorMessage(err error) string {
	var tooLarge *telegramFileTooLargeError
	if errors.As(err, &tooLarge) {
		return telegramFileTooLargeMessage(tooLarge)
	}
	return "CSV 导入失败：" + proxy.RedactText(err.Error())
}

func telegramFileTooLargeMessage(err *telegramFileTooLargeError) string {
	size := ""
	if err.Size > 0 {
		size = "（" + formatTelegramFileSize(err.Size) + "）"
	}
	return fmt.Sprintf(
		"文件大小%s超过导入上限 %s。Telegram 官方 Bot API 通过 getFile 下载通常限制约 20 MB；自建 Bot API 可提高 MGB_TELEGRAM_IMPORT_MAX_BYTES。",
		size, formatTelegramFileSize(err.Limit),
	)
}

func isTelegramBodyLimitError(err error) bool {
	var fetchErr *fetch.Error
	if errors.As(err, &fetchErr) {
		return strings.Contains(fetchErr.Message, "exceeds configured limit")
	}
	return false
}

func (a *App) sendTelegramTextWithID(ctx context.Context, chatID int64, text string, snapshot telegramRuntime) (int64, error) {
	if snapshot.BotToken == "" {
		return 0, errors.New("Telegram bot token is not configured")
	}
	return a.telegramClientFor(snapshot).SendMessage(ctx, strconv.FormatInt(chatID, 10), text, 0)
}

func (a *App) storeTelegramPending(pending pendingTelegramImport) {
	a.telegramMu.Lock()
	defer a.telegramMu.Unlock()
	if a.telegramPending == nil {
		a.telegramPending = make(map[string]pendingTelegramImport)
	}
	if a.telegramPendingByID == nil {
		a.telegramPendingByID = make(map[telegramConfirmKey]pendingTelegramImport)
	}
	now := time.Now()
	a.pruneTelegramStateLocked(now)
	// Keep every confirmation in the by-id index until it expires, while the
	// chat+user index always points at the newest one. That way a reply to an
	// older confirmation imports the file it actually replies to.
	a.telegramPending[telegramPendingKey(pending.ChatID, pending.UserID)] = pending
	if pending.ConfirmMessageID > 0 {
		a.telegramPendingByID[telegramConfirmKey{
			ChatID: pending.ChatID, MessageID: pending.ConfirmMessageID,
		}] = pending
	}
}

func (a *App) takeTelegramPending(chatID, userID, replyToMessageID int64) (pendingTelegramImport, bool, bool) {
	a.telegramMu.Lock()
	defer a.telegramMu.Unlock()
	now := time.Now()
	// A reply to a bot confirmation resolves that exact message id. If the id
	// is no longer tracked, do not fall back to the newest pending file: that
	// would import a different CSV than the one the operator replied to.
	if replyToMessageID > 0 {
		key := telegramConfirmKey{ChatID: chatID, MessageID: replyToMessageID}
		pending, ok := a.telegramPendingByID[key]
		if !ok || pending.UserID != userID {
			return pendingTelegramImport{}, false, false
		}
		delete(a.telegramPendingByID, key)
		latestKey := telegramPendingKey(chatID, userID)
		if latest, ok := a.telegramPending[latestKey]; ok &&
			latest.ConfirmMessageID == replyToMessageID {
			delete(a.telegramPending, latestKey)
		}
		if !now.Before(pending.ExpiresAt) {
			return pendingTelegramImport{}, false, true
		}
		return pending, true, false
	}
	// A bare /import imports the newest pending file for this chat/user.
	key := telegramPendingKey(chatID, userID)
	pending, ok := a.telegramPending[key]
	if !ok {
		return pendingTelegramImport{}, false, false
	}
	delete(a.telegramPending, key)
	delete(a.telegramPendingByID, telegramConfirmKey{
		ChatID: pending.ChatID, MessageID: pending.ConfirmMessageID,
	})
	if !now.Before(pending.ExpiresAt) {
		return pendingTelegramImport{}, false, true
	}
	return pending, true, false
}

func (a *App) beginTelegramFile(uniqueID string) bool {
	uniqueID = strings.TrimSpace(uniqueID)
	if uniqueID == "" {
		// Without a unique id there is nothing safe to deduplicate against.
		return true
	}
	a.telegramMu.Lock()
	defer a.telegramMu.Unlock()
	if a.telegramFiles == nil {
		a.telegramFiles = make(map[string]telegramImportRecord)
	}
	now := time.Now()
	a.pruneTelegramStateLocked(now)
	if record, ok := a.telegramFiles[uniqueID]; ok {
		if record.state == telegramFileProcessing || record.state == telegramFileCompleted {
			return false
		}
	}
	a.telegramFiles[uniqueID] = telegramImportRecord{state: telegramFileProcessing, updatedAt: now}
	return true
}

func (a *App) markTelegramFile(uniqueID string, state telegramFileState) {
	uniqueID = strings.TrimSpace(uniqueID)
	if uniqueID == "" {
		return
	}
	a.telegramMu.Lock()
	defer a.telegramMu.Unlock()
	if a.telegramFiles == nil {
		a.telegramFiles = make(map[string]telegramImportRecord)
	}
	a.telegramFiles[uniqueID] = telegramImportRecord{state: state, updatedAt: time.Now()}
}

func (a *App) telegramFileState(uniqueID string) telegramFileState {
	uniqueID = strings.TrimSpace(uniqueID)
	if uniqueID == "" {
		return ""
	}
	a.telegramMu.Lock()
	defer a.telegramMu.Unlock()
	record, ok := a.telegramFiles[uniqueID]
	if !ok {
		return ""
	}
	if time.Since(record.updatedAt) >= telegramFileTTL {
		delete(a.telegramFiles, uniqueID)
		return ""
	}
	return record.state
}

// pruneTelegramStateLocked drops expired pending entries and file records. It
// must run with a.telegramMu held.
func (a *App) pruneTelegramStateLocked(now time.Time) {
	for key, pending := range a.telegramPending {
		if !now.Before(pending.ExpiresAt) {
			delete(a.telegramPending, key)
		}
	}
	for key, pending := range a.telegramPendingByID {
		if !now.Before(pending.ExpiresAt) {
			delete(a.telegramPendingByID, key)
		}
	}
	for key, record := range a.telegramFiles {
		if now.Sub(record.updatedAt) >= telegramFileTTL {
			delete(a.telegramFiles, key)
		}
	}
}

func telegramPendingKey(chatID, userID int64) string {
	return strconv.FormatInt(chatID, 10) + ":" + strconv.FormatInt(userID, 10)
}

func containsTelegramID(values []string, id int64) bool {
	target := strconv.FormatInt(id, 10)
	for _, value := range values {
		if strings.TrimSpace(value) == target {
			return true
		}
	}
	return false
}

func isTelegramCSVFileName(name string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(name)), ".csv")
}

func telegramSlashCommand(value string) string {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "/") {
		return ""
	}
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return ""
	}
	return telegramCommandName(fields[0])
}

func telegramCommandName(token string) string {
	command := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(token), "/"))
	if index := strings.Index(command, "@"); index >= 0 {
		command = command[:index]
	}
	return command
}

func telegramDocumentDisplayName(name string) string {
	name = filepath.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	name = strings.Map(func(char rune) rune {
		if char < 0x20 || char == 0x7f {
			return -1
		}
		return char
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == "/" || name == "\\" {
		return "CSV 文件"
	}
	return truncateTextForTelegram(name, 80)
}

func formatTelegramFileSize(size int64) string {
	if size <= 0 {
		return "未知"
	}
	if size >= 1<<20 {
		return fmt.Sprintf("%.1f MB", float64(size)/float64(1<<20))
	}
	return fmt.Sprintf("%.1f KB", float64(size)/float64(1<<10))
}
