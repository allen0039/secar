package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"mgb-light/internal/domain"
	"mgb-light/internal/match"
	"mgb-light/internal/proxy"
	"mgb-light/internal/store"
	"mgb-light/internal/subscription"
	"mgb-light/internal/telegram"
)

// telegramRuntime is an immutable snapshot of the effective Telegram
// configuration. A running poller keeps its snapshot for its whole lifetime,
// so a saved card can never mutate the credentials or allow-lists under it.
// generation identifies the configuration period the snapshot was read from.
type telegramRuntime struct {
	NotificationsEnabled bool
	CommandsEnabled      bool
	BotToken             string
	ChatID               string
	AllowedUserIDs       []string
	AllowedChatIDs       []string
	ImportEnabled        bool
	AutoImport           bool
	BaseURL              string
	ImportMaxBytes       int64
	generation           <-chan struct{}
}

// TelegramRuntime resolves the live settings. Once an operator saves the
// Telegram card the database values win; otherwise the deployment
// environment/YAML configuration is the startup fallback.
func (a *App) TelegramRuntime() telegramRuntime {
	snapshot, _ := a.telegramRuntimeSnapshot()
	return snapshot
}

// telegramRuntimeSnapshot reads the effective settings and their configuration
// generation in one transaction. For a database-managed deployment the manager
// returns both under one lock, so the values and the change signal cannot come
// from different saves.
func (a *App) telegramRuntimeSnapshot() (telegramRuntime, <-chan struct{}) {
	if a == nil {
		return telegramRuntime{}, nil
	}
	if a.Integrations != nil {
		settings, generation := a.Integrations.Snapshot()
		return telegramRuntime{
			NotificationsEnabled: settings.TelegramNotificationsEnabled,
			CommandsEnabled:      settings.TelegramCommandsEnabled,
			BotToken:             strings.TrimSpace(settings.TelegramBotToken),
			ChatID:               strings.TrimSpace(settings.TelegramChatID),
			AllowedUserIDs:       append([]string(nil), settings.TelegramAllowedUserIDs...),
			AllowedChatIDs:       append([]string(nil), settings.TelegramAllowedChatIDs...),
			ImportEnabled:        settings.TelegramImportEnabled,
			AutoImport:           settings.TelegramAutoImport,
			BaseURL:              a.Config.Telegram.BaseURL,
			ImportMaxBytes:       a.Config.Telegram.ImportMaxBytes,
			generation:           generation,
		}, generation
	}
	return a.telegramConfigRuntime(), nil
}

// telegramConfigRuntime builds the startup fallback snapshot. Its values are
// fixed for the process lifetime, so it has no change generation.
func (a *App) telegramConfigRuntime() telegramRuntime {
	cfg := a.Config.Telegram
	token := strings.TrimSpace(cfg.BotToken)
	chatID := strings.TrimSpace(cfg.ChatID)
	return telegramRuntime{
		// Legacy behaviour: notifications were sent whenever a token and a
		// notification chat were present, even while the command bot was off.
		NotificationsEnabled: token != "" && chatID != "",
		CommandsEnabled:      cfg.Enabled,
		BotToken:             token,
		ChatID:               chatID,
		AllowedUserIDs:       append([]string(nil), cfg.AllowedUserIDs...),
		AllowedChatIDs:       append([]string(nil), cfg.AllowedChatIDs...),
		// CSV delivery needs the receive loop; do not advertise imports that
		// can never be delivered.
		ImportEnabled:  cfg.Enabled && cfg.ImportEnabled,
		AutoImport:     cfg.Enabled && cfg.ImportEnabled && cfg.AutoImport,
		BaseURL:        cfg.BaseURL,
		ImportMaxBytes: cfg.ImportMaxBytes,
	}
}

// telegramSnapshotCurrent reports whether the configuration generation that
// produced snapshot is still live. Channel identity is a strict generation: a
// save closes and replaces the manager's channel even when it restores the
// previous values (A→B→A), so an old poller, confirmation or receipt can never
// become valid again. The fallback configuration never changes at runtime.
func (a *App) telegramSnapshotCurrent(snapshot telegramRuntime) bool {
	if a == nil {
		return false
	}
	if a.Integrations == nil {
		return snapshot.generation == nil
	}
	_, generation := a.Integrations.Snapshot()
	return snapshot.generation != nil && generation == snapshot.generation
}

func (a *App) telegramFetcherOrDefault() telegram.Fetcher {
	if a.telegramFetcher != nil {
		return a.telegramFetcher
	}
	if a.Fetcher != nil {
		return a.Fetcher
	}
	return nil
}

func (a *App) telegramClientFor(snapshot telegramRuntime) *telegram.Client {
	return telegram.New(a.telegramFetcherOrDefault(), telegram.Config{
		Enabled:        snapshot.CommandsEnabled,
		BotToken:       snapshot.BotToken,
		ChatID:         snapshot.ChatID,
		AllowedUserIDs: snapshot.AllowedUserIDs,
		BaseURL:        snapshot.BaseURL,
	})
}

func (a *App) TelegramClient() *telegram.Client {
	return a.telegramClientFor(a.TelegramRuntime())
}

func (a *App) Notify(ctx context.Context, text string) {
	snapshot := a.TelegramRuntime()
	if !snapshot.NotificationsEnabled || snapshot.BotToken == "" || snapshot.ChatID == "" {
		return
	}
	if err := a.telegramClientFor(snapshot).Send(ctx, text); err != nil && a.Logger != nil {
		a.Logger.Warn("Telegram notification failed", "error", proxy.RedactText(err.Error()))
	}
}

// StartTelegramBot supervises the long-poll loop. It is the only owner of a
// running poller: a settings save cancels the current loop, waits for it to
// exit, drops confirmations created under the old configuration and then
// starts at most one loop with the new immutable snapshot.
func (a *App) StartTelegramBot(ctx context.Context) {
	go a.runTelegramSupervisor(ctx)
}

func (a *App) runTelegramSupervisor(ctx context.Context) {
	for {
		// Settings and the wake signal come from one read transaction, so a save
		// racing with this iteration still closes the captured channel and wakes
		// the loop instead of being lost.
		snapshot, changes := a.telegramRuntimeSnapshot()
		pollCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		if snapshot.CommandsEnabled && snapshot.BotToken != "" {
			go func(pollerSnapshot telegramRuntime) {
				defer close(done)
				client := a.telegramClientFor(pollerSnapshot)
				handler := func(handlerCtx context.Context, message telegram.Message) (string, error) {
					return a.handleTelegramMessageWithConfig(handlerCtx, message, pollerSnapshot)
				}
				if err := client.Run(pollCtx, handler); err != nil && a.Logger != nil {
					a.Logger.Warn("Telegram bot stopped", "error", proxy.RedactText(err.Error()))
				}
			}(snapshot)
		} else {
			close(done)
		}
		select {
		case <-ctx.Done():
			cancel()
			<-done
			return
		case <-changes:
			cancel()
			<-done
			// The old bot may have sent confirmations that are still waiting
			// for /import. They were authorized under the previous token and
			// allow-lists and must not be importable after the change.
			a.invalidateTelegramPending()
		}
	}
}

func (a *App) invalidateTelegramPending() {
	a.telegramMu.Lock()
	defer a.telegramMu.Unlock()
	a.telegramPending = nil
	a.telegramPendingByID = nil
}

// SendTelegramTest sends an explicit test notification to the effective chat
// using the candidate values from the form when present and the saved
// credentials otherwise. It never persists the candidate token.
func (a *App) SendTelegramTest(ctx context.Context, token, chatID string) (int64, string, error) {
	snapshot := a.TelegramRuntime()
	token = strings.TrimSpace(token)
	if token == "" {
		token = snapshot.BotToken
	}
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		chatID = snapshot.ChatID
	}
	if token == "" {
		return 0, "", errors.New("Telegram Bot Token 未配置")
	}
	if chatID == "" {
		return 0, "", errors.New("Telegram 通知 Chat ID 未配置")
	}
	client := telegram.New(a.telegramFetcherOrDefault(), telegram.Config{
		BotToken: token, ChatID: chatID, BaseURL: snapshot.BaseURL,
	})
	sent, err := client.SendMessageResult(ctx, chatID, "SECAR 测试通知：Telegram 配置有效。", 0)
	if err != nil {
		return 0, "", err
	}
	if sent.ChatID == 0 {
		// The Bot API always reports the resolved chat. Without it there is no
		// proof where the message landed, so a test cannot claim success.
		return 0, "", errors.New("Telegram 测试响应缺少实际聊天 ID")
	}
	return sent.MessageID, strconv.FormatInt(sent.ChatID, 10), nil
}

func (a *App) handleTelegramMessage(ctx context.Context, message telegram.Message) (string, error) {
	return a.handleTelegramMessageWithConfig(ctx, message, a.TelegramRuntime())
}

func (a *App) handleTelegramMessageWithConfig(ctx context.Context, message telegram.Message, snapshot telegramRuntime) (string, error) {
	// The supervisor cancels the old poller on save, but a message already in
	// its batch can still reach the handler. Dropping it here prevents an
	// import from starting under credentials or permissions that were replaced.
	if !a.telegramSnapshotCurrent(snapshot) {
		return "", nil
	}
	// A forwarded CSV is handled before ordinary text: the document itself has
	// no text, and a caption is only an optional command hint.
	if message.Document != nil {
		if isTelegramCSVFileName(message.Document.FileName) {
			return a.handleTelegramDocument(ctx, message, snapshot)
		}
		if telegramSlashCommand(message.Caption) == "" {
			// Non-CSV attachments without an explicit command stay silent so a
			// busy group is not spammed.
			return "", nil
		}
	}
	text := message.Text
	if strings.TrimSpace(text) == "" {
		text = message.Caption
	}
	fields := strings.Fields(strings.TrimSpace(text))
	if len(fields) == 0 {
		return "", nil
	}
	command := telegramCommandName(fields[0])
	switch command {
	case "start", "help":
		return strings.Join([]string{
			"SECAR 控制机器人",
			"/status - 服务与任务状态",
			"/search 关键词 - 搜索本地片库",
			"/push 番号 [apply] - 预览或按规则投递",
			"/sub 番号 | actor 演员 | maker 片商 | series 系列 - 一键订阅",
			"/subscriptions - 订阅列表",
			"/import - 导入待确认的 CSV 文件",
			"/cancel - 取消待确认的 CSV 文件",
			"群组导入：发送或转发 .csv 后回复 /import；Bot 需在 BotFather 关闭隐私模式或设为群管理员。",
		}, "\n"), nil
	case "import":
		return a.handleTelegramImportCommand(ctx, message, snapshot)
	case "cancel":
		return a.handleTelegramCancelCommand(message)
	case "status":
		return a.telegramStatus(ctx)
	case "search":
		query := strings.TrimSpace(strings.TrimPrefix(text, fields[0]))
		if query == "" {
			return "用法：/search 关键词", nil
		}
		movies, err := a.SearchMovies(ctx, query, 8)
		if err != nil {
			return "", err
		}
		if len(movies) == 0 {
			return "没有找到匹配影片。", nil
		}
		var builder strings.Builder
		for _, movie := range movies {
			fmt.Fprintf(&builder, "%s | %s | %s\n",
				movie.NormalizedCode, truncateTextForTelegram(movie.Title, 60), movie.ReleaseDate)
		}
		return strings.TrimSpace(builder.String()), nil
	case "push":
		if len(fields) < 2 {
			return "用法：/push 番号 [apply]", nil
		}
		code := fields[1]
		apply := len(fields) >= 3 && strings.EqualFold(fields[2], "apply")
		movie, err := a.Store.MovieByCode(ctx, code)
		if err != nil {
			return "", err
		}
		plan, err := a.ApplyPush(ctx, movie.ID, apply)
		if err != nil {
			return "", err
		}
		if !apply {
			matched := 0
			for _, decision := range plan.Decisions {
				if decision.Matched {
					matched++
				}
			}
			return fmt.Sprintf("%s：%d 个资源匹配规则，追加 apply 执行投递。", movie.NormalizedCode, matched), nil
		}
		return fmt.Sprintf("%s：投递 %d，失败 %d。", movie.NormalizedCode, plan.Applied, plan.Failed), nil
	case "sub":
		return a.telegramSubscribe(ctx, fields[1:])
	case "subscriptions":
		items, err := a.Store.ListSubscriptions(ctx)
		if err != nil {
			return "", err
		}
		if len(items) == 0 {
			return "暂无订阅。", nil
		}
		var builder strings.Builder
		for _, item := range items {
			fmt.Fprintf(&builder, "%s [%s] %s next=%s\n", item.Name, item.State,
				item.Kind, item.NextRunAt.Format("01-02 15:04"))
		}
		return strings.TrimSpace(builder.String()), nil
	default:
		return "未知命令。发送 /help 查看可用命令。", nil
	}
}

func (a *App) telegramStatus(ctx context.Context) (string, error) {
	stats, err := a.Store.Stats(ctx)
	if err != nil {
		return "", err
	}
	emby, _ := a.Store.EmbyStats(ctx)
	tasks := a.Tasks.Recent(5)
	running := 0
	for _, task := range tasks {
		if task.State == "running" {
			running++
		}
	}
	imports, _ := a.Store.ListImportJobs(ctx, 1)
	lastImport := "none"
	if len(imports) > 0 {
		lastImport = fmt.Sprintf("%s rows=%d created=%d", imports[0].Status,
			imports[0].Stats.RowsTotal, imports[0].Stats.ResourcesCreated)
	}
	return fmt.Sprintf(
		"SECAR %s\n迁移 %s\n影片 %d / 资源 %d / 帖子 %d\n任务运行中 %d\nEmby 覆盖 %.1f%%\n最近导入 %s",
		a.Config.App.Version, stats.Migration, stats.TableCounts["movies"],
		stats.TableCounts["resources"], stats.TableCounts["content_posts"],
		running, emby.CoveragePercent, lastImport,
	), nil
}

func formatImportNotification(result *domain.ImportStats) string {
	if result == nil {
		return ""
	}
	return fmt.Sprintf(
		"资源 CSV 导入完成：行 %d，资源新增 %d，跳过 %d，影片新增 %d，ED2K %d%s。",
		result.RowsTotal, result.ResourcesCreated, result.ResourcesSkipped,
		result.MoviesCreated, result.ED2KLinks, formatImportAnomalies(*result),
	)
}

// formatImportAnomalies renders only counts and logical row numbers. Raw link
// values and post bodies must never reach a notification or task log.
func formatImportAnomalies(stats domain.ImportStats) string {
	count := stats.Skipped["no_usable_links"]
	if count == 0 {
		return ""
	}
	rows := stats.AnomalyRows
	if len(rows) > 8 {
		rows = rows[:8]
	}
	if len(rows) == 0 {
		return fmt.Sprintf("，数据异常 %d 条", count)
	}
	parts := make([]string, 0, len(rows))
	for _, row := range rows {
		parts = append(parts, strconv.Itoa(row))
	}
	suffix := ""
	if count > len(rows) {
		suffix = " 等"
	}
	return fmt.Sprintf("，数据异常 %d 条（行 %s%s）", count, strings.Join(parts, "、"), suffix)
}

func truncateTextForTelegram(value string, max int) string {
	if len(value) <= max {
		return value
	}
	// Cut on a rune boundary so a multi-byte Chinese character is never
	// split into invalid UTF-8 (Telegram rejects malformed text).
	cut := max
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut] + "..."
}

func (a *App) telegramSubscribe(ctx context.Context, args []string) (string, error) {
	if len(args) == 0 {
		return "用法：/sub 番号 或 /sub actor|maker|series 名称", nil
	}
	kind := subscription.KindMovie
	value := strings.TrimSpace(strings.Join(args, " "))
	switch strings.ToLower(args[0]) {
	case "actor", "maker", "series":
		kind = strings.ToLower(args[0])
		value = strings.TrimSpace(strings.Join(args[1:], " "))
	case "movie":
		value = strings.TrimSpace(strings.Join(args[1:], " "))
	}
	if value == "" {
		return "用法：/sub 番号 或 /sub actor|maker|series 名称", nil
	}
	if kind == subscription.KindMovie {
		value = match.NormalizeCode(value)
		if value == "" {
			return "番号格式无法识别。", nil
		}
	}
	item, created, err := a.QuickSubscribe(ctx, kind, value, QuickSubscribeOptions{
		AutoPush: true,
		Notify:   true,
	})
	if err != nil {
		return "", err
	}
	if !created {
		return fmt.Sprintf("订阅已存在：%s（%s）", item.Name, subscriptionKindLabel(item.Kind)), nil
	}
	return fmt.Sprintf("已创建订阅「%s」\n类型：%s\n目标：%s\n资源入池并命中后将自动投递到下载器。",
		item.Name, subscriptionKindLabel(item.Kind), deliveryTargetLabel(item.DeliveryTarget)), nil
}

func subscriptionKindLabel(kind string) string {
	switch kind {
	case subscription.KindMovie:
		return "单部追片"
	case subscription.KindActor:
		return "演员追更"
	case subscription.KindMaker:
		return "片商追更"
	case subscription.KindSeries:
		return "系列追更"
	case subscription.KindPoolRule:
		return "资源池规则"
	default:
		return kind
	}
}

func (a *App) FindMovie(ctx context.Context, code string) (*domain.Movie, error) {
	movie, err := a.Store.MovieByCode(ctx, code)
	if err == store.ErrNotFound {
		return nil, err
	}
	return movie, err
}
