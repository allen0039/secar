package app

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"mgb-light/internal/domain"
	"mgb-light/internal/match"
	"mgb-light/internal/store"
	"mgb-light/internal/subscription"
	"mgb-light/internal/telegram"
)

func (a *App) TelegramClient() *telegram.Client {
	var fetcher telegram.Fetcher
	if a.telegramFetcher != nil {
		fetcher = a.telegramFetcher
	} else if a.Fetcher != nil {
		fetcher = a.Fetcher
	}
	return telegram.New(fetcher, telegram.Config{
		Enabled:        a.Config.Telegram.Enabled,
		BotToken:       a.Config.Telegram.BotToken,
		ChatID:         a.Config.Telegram.ChatID,
		AllowedUserIDs: a.Config.Telegram.AllowedUserIDs,
		BaseURL:        a.Config.Telegram.BaseURL,
	})
}

func (a *App) Notify(ctx context.Context, text string) {
	client := a.TelegramClient()
	if !client.NotificationsConfigured() {
		return
	}
	if err := client.Send(ctx, text); err != nil {
		a.Logger.Warn("Telegram notification failed", "error", err.Error())
	}
}

func (a *App) StartTelegramBot(ctx context.Context) {
	if !a.Config.Telegram.Enabled || strings.TrimSpace(a.Config.Telegram.BotToken) == "" {
		return
	}
	go func() {
		client := a.TelegramClient()
		if err := client.Run(ctx, a.handleTelegramMessage); err != nil {
			a.Logger.Warn("Telegram bot stopped", "error", err.Error())
		}
	}()
}

func (a *App) handleTelegramMessage(ctx context.Context, message telegram.Message) (string, error) {
	// A forwarded CSV is handled before ordinary text: the document itself has
	// no text, and a caption is only an optional command hint.
	if message.Document != nil {
		if isTelegramCSVFileName(message.Document.FileName) {
			return a.handleTelegramDocument(ctx, message)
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
		return a.handleTelegramImportCommand(ctx, message)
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
		"x1080 导入完成：行 %d，资源新增 %d，跳过 %d，影片新增 %d，ED2K %d。",
		result.RowsTotal, result.ResourcesCreated, result.ResourcesSkipped,
		result.MoviesCreated, result.ED2KLinks,
	)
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
