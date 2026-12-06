package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"mgb-light/internal/api"
	"mgb-light/internal/app"
	"mgb-light/internal/config"
	"mgb-light/internal/discovery/avfan"
	"mgb-light/internal/domain"
	"mgb-light/internal/dryrun"
	"mgb-light/internal/exchange"
	"mgb-light/internal/fetch"
	"mgb-light/internal/importer/momo"
	"mgb-light/internal/jobs"
	"mgb-light/internal/proxy"
	"mgb-light/internal/store"
	"mgb-light/internal/subscription"
	"mgb-light/internal/tasks"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	global := flag.NewFlagSet("mgbd", flag.ContinueOnError)
	global.SetOutput(io.Discard)
	configPath := global.String("config", "", "path to YAML configuration")
	if err := global.Parse(args); err != nil {
		fmt.Fprintln(os.Stderr, "usage: mgbd [-config path] <migrate|serve|doctor|db|proxy|sync|search|import|exchange|emby|cover|push|recommend|subscribe|javdb|archive|deliver|delivery>")
		return 2
	}
	rest := global.Args()
	if len(rest) == 0 {
		fmt.Fprintln(os.Stderr, "usage: mgbd [-config path] <migrate|serve|doctor|db|proxy|sync|search|import|exchange|emby|cover|push|recommend|subscribe|javdb|archive|deliver|delivery>")
		return 2
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "configuration error:", proxy.RedactText(err.Error()))
		return 1
	}
	logger := newLogger(cfg.App.LogLevel)
	ctx := context.Background()

	switch rest[0] {
	case "migrate":
		return commandMigrate(ctx, cfg, logger)
	case "serve":
		return commandServe(ctx, cfg, logger)
	case "doctor":
		return commandDoctor(ctx, cfg, logger, rest[1:])
	case "db":
		if len(rest) == 2 && rest[1] == "stats" {
			return commandDBStats(ctx, cfg, logger)
		}
		fmt.Fprintln(os.Stderr, "usage: mgbd db stats")
		return 2
	case "proxy":
		if len(rest) == 2 && rest[1] == "reset" {
			return commandProxyReset(ctx, cfg, logger)
		}
		fmt.Fprintln(os.Stderr, "usage: mgbd proxy reset")
		return 2
	case "sync":
		if len(rest) >= 2 && rest[1] == "avfan" {
			return commandSyncAVFan(ctx, cfg, logger, rest[2:])
		}
		if len(rest) >= 2 && rest[1] == "sehuatang" {
			return commandSyncSehuatang(ctx, cfg, logger, rest[2:])
		}
		fmt.Fprintln(os.Stderr, "usage: mgbd sync <avfan|sehuatang> ...")
		return 2
	case "search":
		return commandSearch(ctx, cfg, logger, rest[1:])
	case "import":
		if len(rest) >= 2 && (rest[1] == "x1080" || rest[1] == "momo") {
			return commandImportMomo(ctx, cfg, logger, rest[2:])
		}
		fmt.Fprintln(os.Stderr, "usage: mgbd import x1080 --file export.csv [--dry-run] [--report report.json]")
		return 2
	case "exchange":
		return commandExchange(ctx, cfg, logger, rest[1:])
	case "emby":
		if len(rest) >= 2 && rest[1] == "sync" {
			return commandEmbySync(ctx, cfg, logger, rest[2:])
		}
		fmt.Fprintln(os.Stderr, "usage: mgbd emby sync")
		return 2
	case "cover":
		if len(rest) >= 2 && rest[1] == "repair" {
			return commandCoverRepair(ctx, cfg, logger, rest[2:])
		}
		fmt.Fprintln(os.Stderr, "usage: mgbd cover repair [--limit N]")
		return 2
	case "push":
		return commandPush(ctx, cfg, logger, rest[1:])
	case "recommend":
		return commandRecommend(ctx, cfg, logger, rest[1:])
	case "subscribe":
		return commandSubscribe(ctx, cfg, logger, rest[1:])
	case "javdb":
		return commandJavDB(ctx, cfg, logger, rest[1:])
	case "archive":
		return commandArchive(ctx, cfg, logger, rest[1:])
	case "deliver":
		return commandDeliver(ctx, cfg, logger, rest[1:])
	case "delivery":
		if len(rest) >= 2 && rest[1] == "status" {
			return commandDeliveryStatus(ctx, cfg, logger, rest[2:])
		}
		if len(rest) >= 2 && rest[1] == "refresh" {
			return commandDeliveryRefresh(ctx, cfg, logger, rest[2:])
		}
		fmt.Fprintln(os.Stderr, "usage: mgbd delivery status --code CODE --target qbittorrent --once")
		return 2
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", rest[0])
		return 2
	}
}

func commandEmbySync(ctx context.Context, cfg config.Config, logger *slog.Logger, args []string) int {
	flags := flag.NewFlagSet("emby sync", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	if err := flags.Parse(args); err != nil {
		return 2
	}
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "emby sync failed:", proxy.RedactText(err.Error()))
		return 1
	}
	defer application.Close()
	if err := application.Migrate(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "emby sync migration failed:", proxy.RedactText(err.Error()))
		return 1
	}
	result, err := application.SyncEmby(ctx)
	if err != nil {
		printSafeCommandError("emby sync failed", err)
		return 1
	}
	if err := writeIndentedJSON(os.Stdout, result); err != nil {
		fmt.Fprintln(os.Stderr, "emby sync output failed:", err)
		return 1
	}
	return 0
}

func commandCoverRepair(ctx context.Context, cfg config.Config, logger *slog.Logger, args []string) int {
	flags := flag.NewFlagSet("cover repair", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	limit := flags.Int("limit", 100, "maximum movies to repair")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cover repair failed:", proxy.RedactText(err.Error()))
		return 1
	}
	defer application.Close()
	if err := application.Migrate(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "cover repair migration failed:", proxy.RedactText(err.Error()))
		return 1
	}
	result, err := application.RepairCoversOnce(ctx, *limit)
	if err != nil {
		printSafeCommandError("cover repair failed", err)
		return 1
	}
	if err := writeIndentedJSON(os.Stdout, result); err != nil {
		fmt.Fprintln(os.Stderr, "cover repair output failed:", err)
		return 1
	}
	return 0
}

func commandPush(ctx context.Context, cfg config.Config, logger *slog.Logger, args []string) int {
	flags := flag.NewFlagSet("push", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	code := flags.String("code", "", "normalized production code")
	apply := flags.Bool("apply", false, "apply matching auto_apply rules")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*code) == "" {
		fmt.Fprintln(os.Stderr, "push requires --code")
		return 2
	}
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "push failed:", proxy.RedactText(err.Error()))
		return 1
	}
	defer application.Close()
	if err := application.Migrate(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "push migration failed:", proxy.RedactText(err.Error()))
		return 1
	}
	movie, err := application.Store.MovieByCode(ctx, *code)
	if err != nil {
		printSafeCommandError("push movie lookup failed", err)
		return 1
	}
	var plan any
	if *apply {
		plan, err = application.ApplyAutoPush(ctx, movie.ID)
	} else {
		plan, err = application.EvaluatePush(ctx, movie.ID)
	}
	if err != nil {
		printSafeCommandError("push evaluation failed", err)
		return 1
	}
	if err := writeIndentedJSON(os.Stdout, plan); err != nil {
		fmt.Fprintln(os.Stderr, "push output failed:", err)
		return 1
	}
	return 0
}

func commandRecommend(ctx context.Context, cfg config.Config, logger *slog.Logger, args []string) int {
	flags := flag.NewFlagSet("recommend", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	limit := flags.Int("limit", 20, "number of recommendations")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "recommend failed:", proxy.RedactText(err.Error()))
		return 1
	}
	defer application.Close()
	if err := application.Migrate(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "recommend migration failed:", proxy.RedactText(err.Error()))
		return 1
	}
	items, err := application.Recommendations(ctx, *limit)
	if err != nil {
		printSafeCommandError("recommend failed", err)
		return 1
	}
	if err := writeIndentedJSON(os.Stdout, map[string]any{"recommendations": items}); err != nil {
		fmt.Fprintln(os.Stderr, "recommend output failed:", err)
		return 1
	}
	return 0
}

func commandSubscribe(ctx context.Context, cfg config.Config, logger *slog.Logger, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: mgbd subscribe <list|create|run|delete|runs> ...")
		return 2
	}
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "subscribe failed:", proxy.RedactText(err.Error()))
		return 1
	}
	defer application.Close()
	if err := application.Migrate(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "subscribe migration failed:", proxy.RedactText(err.Error()))
		return 1
	}
	switch args[0] {
	case "list":
		items, err := application.Store.ListSubscriptions(ctx)
		if err != nil {
			printSafeCommandError("subscribe list failed", err)
			return 1
		}
		return writeJSONResult(items)
	case "runs":
		runs, err := application.Store.SubscriptionRuns(ctx, "", 50)
		if err != nil {
			printSafeCommandError("subscribe runs failed", err)
			return 1
		}
		return writeJSONResult(runs)
	case "run":
		flags := flag.NewFlagSet("subscribe run", flag.ContinueOnError)
		flags.SetOutput(os.Stderr)
		id := flags.String("id", "", "subscription id")
		if err := flags.Parse(args[1:]); err != nil {
			return 2
		}
		run, err := application.RunSubscription(ctx, *id)
		if err != nil {
			printSafeCommandError("subscribe run failed", err)
			return 1
		}
		return writeJSONResult(run)
	case "delete":
		flags := flag.NewFlagSet("subscribe delete", flag.ContinueOnError)
		flags.SetOutput(os.Stderr)
		id := flags.String("id", "", "subscription id")
		if err := flags.Parse(args[1:]); err != nil {
			return 2
		}
		if err := application.Store.DeleteSubscription(ctx, *id); err != nil {
			printSafeCommandError("subscribe delete failed", err)
			return 1
		}
		fmt.Println("deleted", *id)
		return 0
	case "create":
		flags := flag.NewFlagSet("subscribe create", flag.ContinueOnError)
		flags.SetOutput(os.Stderr)
		name := flags.String("name", "", "subscription name")
		kind := flags.String("kind", subscription.KindAVFanRanking, "avfan_ranking, avfan_search, javdb_search, javdb_api_search, or sehuatang_sync")
		query := flags.String("query", "", "ranking kind or search query")
		prefixes := flags.String("prefix", "", "comma-separated code prefixes")
		actors := flags.String("actor", "", "comma-separated actors")
		makers := flags.String("maker", "", "comma-separated makers")
		series := flags.String("series", "", "comma-separated series")
		tags := flags.String("tag", "", "comma-separated tags")
		interval := flags.Int("interval", 60, "check interval in minutes")
		mode := flags.String("mode", subscription.ModeWatch, "watch or backfill")
		pages := flags.Int("pages", 1, "maximum ranking pages")
		autoPush := flags.Bool("auto-push", false, "apply auto_apply rules for new matches")
		notify := flags.Bool("notify", false, "send Telegram notifications")
		enabled := flags.Bool("enabled", true, "enable subscription")
		if err := flags.Parse(args[1:]); err != nil {
			return 2
		}
		item := subscription.Subscription{
			ID:   "sub_" + domain.HashName(fmt.Sprintf("%s:%d", *name, time.Now().UnixNano()))[:16],
			Name: *name, Enabled: *enabled, Kind: *kind, Query: *query,
			Conditions: subscription.Conditions{
				CodePrefixes: csvList(*prefixes), Actors: csvList(*actors),
				Makers: csvList(*makers), Series: csvList(*series), Tags: csvList(*tags),
			},
			IntervalMinutes: *interval, InitialMode: *mode, MaxPages: *pages,
			AutoPush: *autoPush, Notify: *notify,
		}
		if err := application.Store.SaveSubscription(ctx, &item); err != nil {
			printSafeCommandError("subscribe create failed", err)
			return 1
		}
		return writeJSONResult(item)
	default:
		fmt.Fprintln(os.Stderr, "usage: mgbd subscribe <list|create|run|delete|runs> ...")
		return 2
	}
}

func writeJSONResult(value any) int {
	if err := writeIndentedJSON(os.Stdout, value); err != nil {
		fmt.Fprintln(os.Stderr, "output failed:", err)
		return 1
	}
	return 0
}

func csvList(value string) []string {
	var out []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

func commandJavDB(ctx context.Context, cfg config.Config, logger *slog.Logger, args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: mgbd javdb <search|app-search> --q QUERY [--limit N]")
		return 2
	}
	subcommand := args[0]
	if subcommand != "search" && subcommand != "app-search" {
		fmt.Fprintln(os.Stderr, "usage: mgbd javdb <search|app-search> --q QUERY [--limit N]")
		return 2
	}
	flags := flag.NewFlagSet("javdb "+subcommand, flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	query := flags.String("q", "", "search query")
	limit := flags.Int("limit", 20, "maximum results")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "javdb failed:", proxy.RedactText(err.Error()))
		return 1
	}
	defer application.Close()
	if err := application.Migrate(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "javdb migration failed:", proxy.RedactText(err.Error()))
		return 1
	}
	provider := "javdb"
	search := application.SearchJavDB
	if subcommand == "app-search" {
		provider = "javdbapi"
		search = application.SearchJavDBAPI
	}
	movies, err := search(ctx, *query, *limit)
	if err != nil {
		printSafeCommandError("javdb "+subcommand+" failed", err)
		return 1
	}
	return writeJSONResult(map[string]any{"provider": provider, "movies": movies})
}

// commandArchive manages archive watch rules and runs one extraction pass.
func commandArchive(ctx context.Context, cfg config.Config, logger *slog.Logger, args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: mgbd archive <add|list|remove|run> ...")
		return 2
	}
	switch args[0] {
	case "list":
		application, err := openApp(ctx, cfg, logger)
		if err != nil {
			fmt.Fprintln(os.Stderr, "archive failed:", proxy.RedactText(err.Error()))
			return 1
		}
		defer application.Close()
		if err := application.Migrate(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "archive migration failed:", proxy.RedactText(err.Error()))
			return 1
		}
		rules, err := application.Store.ListArchiveRules(ctx)
		if err != nil {
			printSafeCommandError("archive list failed", err)
			return 1
		}
		return writeJSONResult(map[string]any{"rules": rules})
	case "add":
		flags := flag.NewFlagSet("archive add", flag.ContinueOnError)
		flags.SetOutput(os.Stderr)
		name := flags.String("name", "", "rule name")
		watch := flags.String("watch", "", "watch directory")
		output := flags.String("output", "", "output directory")
		minAge := flags.Int("min-age-seconds", 120, "skip archives modified more recently")
		deleteAfter := flags.Bool("delete-after-ok", false, "remove the archive after extraction")
		if err := flags.Parse(args[1:]); err != nil {
			return 2
		}
		application, err := openApp(ctx, cfg, logger)
		if err != nil {
			fmt.Fprintln(os.Stderr, "archive failed:", proxy.RedactText(err.Error()))
			return 1
		}
		defer application.Close()
		if err := application.Migrate(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "archive migration failed:", proxy.RedactText(err.Error()))
			return 1
		}
		rule := &store.ArchiveRule{
			Name: strings.TrimSpace(*name), WatchPath: strings.TrimSpace(*watch),
			OutputPath: strings.TrimSpace(*output), Enabled: true,
			MinAgeSeconds: *minAge, DeleteAfterOK: *deleteAfter,
		}
		if rule.Name == "" {
			rule.Name = filepath.Base(rule.WatchPath)
		}
		if err := application.SaveArchiveRule(ctx, rule); err != nil {
			printSafeCommandError("archive add failed", err)
			return 1
		}
		return writeJSONResult(rule)
	case "remove":
		flags := flag.NewFlagSet("archive remove", flag.ContinueOnError)
		flags.SetOutput(os.Stderr)
		id := flags.String("id", "", "rule id")
		if err := flags.Parse(args[1:]); err != nil {
			return 2
		}
		application, err := openApp(ctx, cfg, logger)
		if err != nil {
			fmt.Fprintln(os.Stderr, "archive failed:", proxy.RedactText(err.Error()))
			return 1
		}
		defer application.Close()
		if err := application.Migrate(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "archive migration failed:", proxy.RedactText(err.Error()))
			return 1
		}
		if err := application.Store.DeleteArchiveRule(ctx, *id); err != nil {
			printSafeCommandError("archive remove failed", err)
			return 1
		}
		return writeJSONResult(map[string]any{"deleted": *id})
	case "run":
		flags := flag.NewFlagSet("archive run", flag.ContinueOnError)
		flags.SetOutput(os.Stderr)
		if err := flags.Parse(args[1:]); err != nil {
			return 2
		}
		application, err := openApp(ctx, cfg, logger)
		if err != nil {
			fmt.Fprintln(os.Stderr, "archive failed:", proxy.RedactText(err.Error()))
			return 1
		}
		defer application.Close()
		if err := application.Migrate(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "archive migration failed:", proxy.RedactText(err.Error()))
			return 1
		}
		result, err := application.ExtractArchivesOnce(ctx)
		if err != nil {
			printSafeCommandError("archive run failed", err)
			return 1
		}
		return writeJSONResult(result)
	default:
		fmt.Fprintln(os.Stderr, "usage: mgbd archive <add|list|remove|run> ...")
		return 2
	}
}

func commandDeliveryRefresh(ctx context.Context, cfg config.Config, logger *slog.Logger, args []string) int {
	flags := flag.NewFlagSet("delivery refresh", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	if err := flags.Parse(args); err != nil {
		return 2
	}
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "delivery refresh failed:", proxy.RedactText(err.Error()))
		return 1
	}
	defer application.Close()
	if err := application.Migrate(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "delivery refresh migration failed:", proxy.RedactText(err.Error()))
		return 1
	}
	result, err := application.RefreshActiveDeliveries(ctx)
	if err != nil {
		printSafeCommandError("delivery refresh failed", err)
		return 1
	}
	return writeJSONResult(result)
}

func commandExchange(ctx context.Context, cfg config.Config, logger *slog.Logger, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: mgbd exchange <export|import> ...")
		return 2
	}
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "exchange failed:", proxy.RedactText(err.Error()))
		return 1
	}
	defer application.Close()
	if err := application.Migrate(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "exchange migration failed:", proxy.RedactText(err.Error()))
		return 1
	}
	switch args[0] {
	case "export":
		flags := flag.NewFlagSet("exchange export", flag.ContinueOnError)
		flags.SetOutput(os.Stderr)
		out := flags.String("out", "mgb-exchange.json", "output JSON path")
		movieID := flags.String("movie", "", "movie id or code")
		sourceID := flags.String("source", "", "source id (sehuatang or x1080/agaghhh)")
		limit := flags.Int("limit", 5000, "maximum resources")
		includePayload := flags.Bool("include-payload", false, "include encrypted torrent payloads as base64")
		if err := flags.Parse(args[1:]); err != nil {
			return 2
		}
		identifier := strings.TrimSpace(*movieID)
		if identifier != "" {
			movie, lookupErr := application.Store.MovieByID(ctx, identifier)
			if errors.Is(lookupErr, store.ErrNotFound) {
				movie, lookupErr = application.Store.MovieByCode(ctx, identifier)
			}
			if lookupErr != nil {
				printSafeCommandError("exchange movie lookup failed", lookupErr)
				return 1
			}
			identifier = movie.ID
		}
		bundle, err := application.ExportExchange(ctx, identifier, strings.TrimSpace(*sourceID), *limit, *includePayload)
		if err != nil {
			printSafeCommandError("exchange export failed", err)
			return 1
		}
		file, err := os.OpenFile(*out, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			fmt.Fprintln(os.Stderr, "exchange output open failed:", err)
			return 1
		}
		var encodeErr error
		if strings.EqualFold(filepath.Ext(*out), ".zip") {
			// A .zip output must be a real archive; writing plain JSON here was
			// why a later "exchange import" reported "not a valid ZIP file".
			attachments, attachErr := exchange.AttachmentsFromBundle(bundle)
			if attachErr != nil {
				file.Close()
				fmt.Fprintln(os.Stderr, "exchange export failed:", attachErr)
				return 1
			}
			encodeErr = exchange.EncodeArchive(file, bundle, attachments)
		} else {
			encodeErr = exchange.Encode(file, bundle)
		}
		closeErr := file.Close()
		if encodeErr != nil {
			fmt.Fprintln(os.Stderr, "exchange export failed:", proxy.RedactText(encodeErr.Error()))
			return 1
		}
		if closeErr != nil {
			fmt.Fprintln(os.Stderr, "exchange output close failed:", closeErr)
			return 1
		}
		fmt.Printf("exported movies=%d posts=%d resources=%d path=%s\n",
			len(bundle.Movies), len(bundle.Posts), len(bundle.Resources), *out)
		return 0
	case "import":
		flags := flag.NewFlagSet("exchange import", flag.ContinueOnError)
		flags.SetOutput(os.Stderr)
		filePath := flags.String("file", "", "exchange .json or .zip")
		dryRun := flags.Bool("dry-run", false, "validate without writing")
		if err := flags.Parse(args[1:]); err != nil {
			return 2
		}
		if strings.TrimSpace(*filePath) == "" {
			fmt.Fprintln(os.Stderr, "exchange import requires --file")
			return 2
		}
		file, err := os.Open(*filePath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "exchange input open failed:", err)
			return 1
		}
		defer file.Close()
		var bundle *domain.ExchangeBundle
		if strings.EqualFold(filepath.Ext(*filePath), ".zip") {
			info, statErr := file.Stat()
			if statErr != nil {
				fmt.Fprintln(os.Stderr, "exchange input stat failed:", statErr)
				return 1
			}
			archive, archiveErr := exchange.ReadArchive(file, info.Size())
			if archiveErr == nil {
				archiveErr = exchange.MergeAttachments(archive.Bundle, archive.Attachments)
			}
			if archiveErr != nil {
				fmt.Fprintln(os.Stderr, "exchange archive failed:", archiveErr)
				return 1
			}
			bundle = archive.Bundle
		} else {
			bundle, err = exchange.Decode(file)
			if err != nil {
				fmt.Fprintln(os.Stderr, "exchange import failed:", err)
				return 1
			}
		}
		stats, err := application.ImportExchange(ctx, bundle, domain.ExchangeImportOptions{
			FileName: *filePath, DryRun: *dryRun, BatchSize: 250, ImportPosts: true,
		})
		if err != nil {
			printSafeCommandError("exchange import failed", err)
			return 1
		}
		if err := writeIndentedJSON(os.Stdout, map[string]any{"dry_run": *dryRun, "stats": stats}); err != nil {
			fmt.Fprintln(os.Stderr, "exchange output failed:", err)
			return 1
		}
		return 0
	default:
		fmt.Fprintln(os.Stderr, "usage: mgbd exchange <export|import> ...")
		return 2
	}
}

func newLogger(level string) *slog.Logger {
	numeric, err := config.ParseLogLevel(level)
	if err != nil {
		numeric = 0
	}
	handler := slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.Level(numeric)})
	return slog.New(handler)
}

func openApp(ctx context.Context, cfg config.Config, logger *slog.Logger) (*app.App, error) {
	application, err := app.New(ctx, cfg, logger)
	if err != nil {
		return nil, err
	}
	return application, nil
}

func commandMigrate(ctx context.Context, cfg config.Config, logger *slog.Logger) int {
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "migrate failed:", proxy.RedactText(err.Error()))
		return 1
	}
	defer application.Close()
	if err := application.Migrate(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "migrate failed:", proxy.RedactText(err.Error()))
		return 1
	}
	version, _ := application.Store.MigrationVersion(ctx)
	fmt.Printf("migrated database=%s migration=%s\n", cfg.DatabaseDisplay(), version)
	return 0
}

func commandServe(ctx context.Context, cfg config.Config, logger *slog.Logger) int {
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "serve failed:", proxy.RedactText(err.Error()))
		return 1
	}
	defer application.Close()
	if err := application.Migrate(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "serve migration failed:", proxy.RedactText(err.Error()))
		return 1
	}
	// A cleanup row left in "cleaning" means the previous process died or the
	// request was cancelled between layers. Recover it before serving traffic so
	// the console never shows a permanently stuck upgrade.
	if recovered, err := application.RecoverUpgradeCleanups(ctx); err != nil {
		logger.Warn("could not recover interrupted upgrade cleanups", "error", proxy.RedactText(err.Error()))
	} else if recovered > 0 {
		logger.Info("recovered interrupted upgrade cleanups", "count", recovered)
	}
	// Credentials rotated through the console live in encrypted settings. Load
	// them before deciding whether authentication is configured, so a deployment
	// that removed the environment variables after rotating still stays locked.
	storedCredentials, err := loadStoredCredential(ctx, application.Store)
	if err != nil {
		logger.Warn("could not load stored web login credentials", "error", proxy.RedactText(err.Error()))
	}
	if !cfg.IsLoopback() && !cfg.BasicAuthConfigured() && storedCredentials == nil {
		fmt.Fprintln(os.Stderr, "refusing non-loopback listen address without MGB_AUTH_USER and MGB_AUTH_PASSWORD")
		return 1
	}
	if history, err := application.Store.RecentTaskSummaries(ctx); err != nil {
		logger.Warn("could not restore task history", "error", proxy.RedactText(err.Error()))
	} else {
		application.Tasks.RestoreHistory(history)
	}
	serverAPI := api.NewServer(application, logger)
	handler := serverAPI.Router()
	if cfg.BasicAuthConfigured() || storedCredentials != nil {
		auth, err := newSessionAuth(cfg.App.BasicAuthUsername, cfg.App.BasicAuthPassword)
		if err != nil {
			fmt.Fprintln(os.Stderr, "serve authentication setup failed:", err)
			return 1
		}
		auth.SetStore(application.Store)
		if storedCredentials != nil {
			if err := auth.applyStoredCredential(storedCredentials); err != nil {
				fmt.Fprintln(os.Stderr, "serve authentication setup failed:", err)
				return 1
			}
		}
		serverAPI.Credentials = auth
		handler = auth.wrap(handler, application.EmbyWebhookEnabled)
	}
	handler = securityHeaders(handler)

	server := &http.Server{
		Addr:              cfg.App.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	scheduler := jobs.New(logger)
	scheduler.Add("emby_auto_sync", func() time.Duration {
		effective := application.EffectiveEmbySettings()
		// A disabled or half-configured integration must not keep scheduling
		// scans that can only fail.
		if !application.EmbyConfigured() || !effective.AutoSync {
			return 0
		}
		return time.Duration(effective.SyncIntervalMin) * time.Minute
	}, func(jobCtx context.Context) error {
		// Reuse the manual API's task key so an automatic sync cannot overlap
		// a user-triggered one; the second caller gets ErrAlreadyRunning.
		value, err := application.RunTaskSerialized(jobCtx, "emby:sync", "emby_sync",
			"定时同步 Emby 媒体库", 30*time.Minute, func(ctx context.Context) (any, error) {
				return application.SyncEmby(ctx)
			})
		if err != nil {
			if errors.Is(err, tasks.ErrAlreadyRunning) {
				return nil
			}
			return err
		}
		result, _ := value.(*app.EmbySyncResult)
		if result == nil {
			return nil
		}
		application.Logger.Info("automatic Emby sync completed",
			"scanned", result.Run.Scanned, "created_movies", result.Run.CreatedMovies)
		return nil
	})
	scheduler.Add("subscriptions", func() time.Duration {
		return time.Minute
	}, func(jobCtx context.Context) error {
		value, err := application.RunTaskSerialized(jobCtx, "subscriptions:due", "subscription_run",
			"定时检查订阅", 30*time.Minute, func(ctx context.Context) (any, error) {
				return application.RunDueSubscriptions(ctx)
			})
		if errors.Is(err, tasks.ErrAlreadyRunning) {
			return nil
		}
		if err != nil {
			return err
		}
		runs, _ := value.([]subscription.Run)
		if len(runs) > 0 {
			application.Logger.Info("subscription checks completed", "runs", len(runs))
		}
		return nil
	})
	scheduler.Add("upgrade_recovery", func() time.Duration {
		return time.Minute
	}, func(jobCtx context.Context) error {
		if _, err := application.RecoverUpgradeCleanups(jobCtx); err != nil {
			return err
		}
		return nil
	})
	scheduler.Add("collection_plans", func() time.Duration {
		return 30 * time.Second
	}, func(jobCtx context.Context) error {
		value, err := application.RunTaskSerialized(jobCtx, "collection-plans:due",
			"collection_plan", "定时执行采集计划", 45*time.Minute,
			func(ctx context.Context) (any, error) {
				return application.RunDueCollectionPlans(ctx)
			})
		if errors.Is(err, tasks.ErrAlreadyRunning) {
			return nil
		}
		if err != nil {
			return err
		}
		runs, _ := value.([]domain.CollectionPlanRun)
		if len(runs) > 0 {
			application.Logger.Info("collection plans completed", "runs", len(runs))
		}
		return nil
	})
	scheduler.Add("delivery_refresh", func() time.Duration {
		return 2 * time.Minute
	}, func(jobCtx context.Context) error {
		_, err := application.RunTaskSerialized(jobCtx, "deliveries:refresh", "delivery_refresh",
			"定时刷新投递状态", 15*time.Minute, func(ctx context.Context) (any, error) {
				return application.RefreshActiveDeliveries(ctx)
			})
		if errors.Is(err, tasks.ErrAlreadyRunning) {
			return nil
		}
		return err
	})
	if cfg.Automation.CoverAutoRepair {
		scheduler.Add("cover_repair", func() time.Duration {
			return time.Duration(cfg.Automation.CoverRepairIntervalMin) * time.Minute
		}, func(jobCtx context.Context) error {
			_, err := application.RunTaskSerialized(jobCtx, "covers:repair", "cover_repair",
				"定时修复影片封面", 2*time.Hour, func(ctx context.Context) (any, error) {
					return application.RepairCoversOnce(ctx, cfg.Automation.CoverRepairLimit)
				})
			if errors.Is(err, tasks.ErrAlreadyRunning) {
				return nil
			}
			return err
		})
	}
	if cfg.Automation.ArchiveAutoExtract {
		scheduler.Add("archive_extract", func() time.Duration {
			return time.Duration(cfg.Automation.ArchiveIntervalMin) * time.Minute
		}, func(jobCtx context.Context) error {
			_, err := application.RunTaskSerialized(jobCtx, "archives:extract", "archive_extract",
				"定时解压下载文件", 2*time.Hour, func(ctx context.Context) (any, error) {
					return application.ExtractArchivesOnce(ctx)
				})
			if errors.Is(err, tasks.ErrAlreadyRunning) {
				return nil
			}
			return err
		})
	}
	scheduler.Start()
	defer scheduler.Stop()
	updaterContext, stopUpdater := context.WithCancel(context.Background())
	defer stopUpdater()
	application.StartAVFanUpdater(updaterContext)
	application.StartTelegramBot(updaterContext)

	errorChannel := make(chan error, 1)
	go func() {
		logger.Info("mgbd listening", "address", cfg.App.Listen, "version", cfg.App.Version)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errorChannel <- err
		}
		close(errorChannel)
	}()

	signalContext, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-errorChannel:
		if err != nil {
			fmt.Fprintln(os.Stderr, "serve failed:", proxy.RedactText(err.Error()))
			return 1
		}
	case <-signalContext.Done():
		logger.Info("shutdown requested")
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err.Error())
		return 1
	}
	return 0
}

func commandDoctor(ctx context.Context, cfg config.Config, logger *slog.Logger, args []string) int {
	doctorFlags := flag.NewFlagSet("doctor", flag.ContinueOnError)
	doctorFlags.SetOutput(os.Stderr)
	online := doctorFlags.Bool("online", false, "perform one no-cookie AVFan request through the active proxy")
	if err := doctorFlags.Parse(args); err != nil {
		return 2
	}
	failures := 0
	report := func(level, name, detail string) {
		fmt.Printf("[%-4s] %s: %s\n", level, name, detail)
		if level == "FAIL" {
			failures++
		}
	}
	if cfg.ConfigFileUsed {
		report("OK", "config", cfg.ConfigPath)
	} else {
		report("OK", "config", "defaults with environment overrides")
	}
	report("OK", "data_dir", cfg.App.DataDir)

	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		report("FAIL", "database", proxy.RedactText(err.Error()))
		fmt.Printf("doctor: %d failure(s)\n", failures)
		return 1
	}
	defer application.Close()
	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	if err := application.Store.DB().PingContext(pingCtx); err != nil {
		report("FAIL", "database", proxy.RedactText(err.Error()))
	} else {
		report("OK", "database", cfg.DatabaseDisplay())
	}
	cancel()
	version, _ := application.Store.MigrationVersion(ctx)
	if version == "" {
		report("FAIL", "migrations", "database is not migrated; run mgbd migrate")
	} else {
		report("OK", "migrations", version)
	}
	if application.Secret == nil {
		report("FAIL", "master_key", "unavailable; encrypted settings writes are disabled")
	} else if err := application.CheckKeyPermissions(); err != nil {
		report("FAIL", "master_key", proxy.RedactText(err.Error()))
	} else {
		report("OK", "master_key", "available")
	}
	snapshot := application.ProxyManager.Registry().Current()
	if snapshot == nil {
		report("FAIL", "proxy", "registry not initialized")
	} else {
		report("OK", "proxy", fmt.Sprintf("origin=%s revision=%d", snapshot.Origin, snapshot.Revision))
		info := application.ProxyManager.Registry().InfoFor("avfan")
		report("OK", "proxy.avfan", fmt.Sprintf("mode=%s url=%s", info.Mode, info.URL))
		qb := application.ProxyManager.Registry().InfoFor("qbittorrent")
		cd2 := application.ProxyManager.Registry().InfoFor("clouddrive2")
		if qb.Mode != proxy.ModeDirect || cd2.Mode != proxy.ModeDirect {
			report("WARN", "proxy.delivery", "qBittorrent/CloudDrive2 defaults are not direct")
		} else {
			report("OK", "proxy.delivery", "qbittorrent=direct clouddrive2=direct")
		}
	}
	if application.ProxyManager.LoadError() != nil {
		report("WARN", "proxy.runtime", "stored runtime proxy settings are invalid; bootstrap is active")
	}
	if *online {
		onlineCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		response, err := application.Fetcher.Get(onlineCtx, fetch.Request{
			SourceID: "avfan",
			URL:      cfg.Sources["avfan"].BaseURL + "/en",
			Purpose:  "doctor_online",
		})
		if err != nil {
			var fetchErr *fetch.Error
			if errors.As(err, &fetchErr) {
				report("FAIL", "online", fmt.Sprintf("kind=%s status=%d", fetchErr.Kind, fetchErr.Status))
			} else {
				report("FAIL", "online", proxy.RedactText(err.Error()))
			}
		} else {
			report("OK", "online", fmt.Sprintf("AVFan HTTP %d, bytes=%d", response.Status, len(response.Body)))
		}
	}
	fmt.Printf("doctor: %d failure(s)\n", failures)
	if failures > 0 {
		return 1
	}
	return 0
}

func commandDBStats(ctx context.Context, cfg config.Config, logger *slog.Logger) int {
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "db stats failed:", proxy.RedactText(err.Error()))
		return 1
	}
	defer application.Close()
	stats, err := application.Store.Stats(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "db stats failed:", proxy.RedactText(err.Error()))
		return 1
	}
	if err := writeIndentedJSON(os.Stdout, stats); err != nil {
		fmt.Fprintln(os.Stderr, "db stats output failed:", err)
		return 1
	}
	return 0
}

func commandProxyReset(ctx context.Context, cfg config.Config, logger *slog.Logger) int {
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "proxy reset failed:", proxy.RedactText(err.Error()))
		return 1
	}
	defer application.Close()
	snapshot, err := application.ProxyManager.Reset(ctx)
	if err != nil {
		if store.IsMissingRelation(err) {
			fmt.Printf("proxy reset: no database override found; bootstrap configuration is active\n")
			return 0
		}
		fmt.Fprintln(os.Stderr, "proxy reset failed:", proxy.RedactText(err.Error()))
		return 1
	}
	fmt.Printf("proxy reset: database override cleared; bootstrap origin=%s revision=%d\n", snapshot.Origin, snapshot.Revision)
	return 0
}

func commandSyncAVFan(ctx context.Context, cfg config.Config, logger *slog.Logger, args []string) int {
	syncFlags := flag.NewFlagSet("sync avfan", flag.ContinueOnError)
	syncFlags.SetOutput(os.Stderr)
	kind := syncFlags.String("kind", "hot_24h", "hot_24h, hot_7d, hot_30d, or fanza_ranking")
	page := syncFlags.Int("page", 1, "ranking page")
	fixturePath := syncFlags.String("fixture", os.Getenv("MGB_AVFAN_FIXTURE"), "offline HTML fixture path")
	if err := syncFlags.Parse(args); err != nil {
		return 2
	}
	if !avfan.SupportedKind(*kind) {
		fmt.Fprintln(os.Stderr, "unsupported AVFan kind:", *kind)
		return 2
	}
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sync failed:", proxy.RedactText(err.Error()))
		return 1
	}
	defer application.Close()
	if err := application.Migrate(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "sync migration failed:", proxy.RedactText(err.Error()))
		return 1
	}
	var ranking *domain.Ranking
	if *fixturePath != "" {
		body, err := os.ReadFile(*fixturePath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "sync fixture read failed:", err)
			return 1
		}
		client := avfan.New(fixtureFetcher{body: body}, cfg.Sources["avfan"].BaseURL)
		ranking, err = client.Ranking(ctx, *kind, *page)
		if err == nil {
			err = application.Store.SaveRanking(ctx, ranking)
		}
	} else {
		ranking, err = application.SyncAVFan(ctx, *kind, *page)
	}
	if err != nil {
		var fetchErr *fetch.Error
		if errors.As(err, &fetchErr) {
			fmt.Fprintf(os.Stderr, "sync failed: kind=%s status=%d error=%s\n", fetchErr.Kind, fetchErr.Status, fetchErr.Error())
		} else {
			fmt.Fprintln(os.Stderr, "sync failed:", proxy.RedactText(err.Error()))
		}
		return 1
	}
	if *fixturePath != "" {
		fmt.Printf("synced source=avfan kind=%s page=%d entries=%d fixture=%s\n", ranking.Kind, ranking.Page, len(ranking.Entries), *fixturePath)
	} else {
		fmt.Printf("synced source=avfan kind=%s page=%d entries=%d\n", ranking.Kind, ranking.Page, len(ranking.Entries))
	}
	return 0
}

func commandSyncSehuatang(ctx context.Context, cfg config.Config, logger *slog.Logger, args []string) int {
	syncFlags := flag.NewFlagSet("sync sehuatang", flag.ContinueOnError)
	syncFlags.SetOutput(os.Stderr)
	once := syncFlags.Bool("once", false, "perform one source pass")
	fixtureManifest := syncFlags.String("fixture-manifest", "", "offline fixture manifest")
	if err := syncFlags.Parse(args); err != nil {
		return 2
	}
	if !*once {
		fmt.Fprintln(os.Stderr, "sync sehuatang requires --once; M1 has no scheduler")
		return 2
	}
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sync failed:", proxy.RedactText(err.Error()))
		return 1
	}
	defer application.Close()
	if err := application.Migrate(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "sync migration failed:", proxy.RedactText(err.Error()))
		return 1
	}
	summary, err := application.SyncSehuatang(ctx, *fixtureManifest)
	if err != nil {
		printSafeCommandError("sync failed", err)
		return 1
	}
	if err := writeIndentedJSON(os.Stdout, summary); err != nil {
		fmt.Fprintln(os.Stderr, "sync output failed:", err)
		return 1
	}
	return 0
}

func commandImportMomo(ctx context.Context, cfg config.Config, logger *slog.Logger, args []string) int {
	importFlags := flag.NewFlagSet("import x1080", flag.ContinueOnError)
	importFlags.SetOutput(os.Stderr)
	filePath := importFlags.String("file", "", "resource CSV export (x1080/MOMO compatible)")
	dryRun := importFlags.Bool("dry-run", false, "analyze and report without writing")
	reportPath := importFlags.String("report", "", "write the JSON report to this path")
	batchSize := importFlags.Int("batch-size", 1000, "rows per database transaction")
	if err := importFlags.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*filePath) == "" {
		fmt.Fprintln(os.Stderr, "import x1080 requires --file")
		return 2
	}
	open := func() (io.ReadCloser, error) {
		return os.Open(*filePath)
	}
	var st *store.Store
	var application *app.App
	if !*dryRun {
		var err error
		application, err = openApp(ctx, cfg, logger)
		if err != nil {
			fmt.Fprintln(os.Stderr, "import failed:", proxy.RedactText(err.Error()))
			return 1
		}
		defer application.Close()
		if err := application.Migrate(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "import migration failed:", proxy.RedactText(err.Error()))
			return 1
		}
		st = application.Store
	}
	lastProgress := 0
	result, err := momo.Import(ctx, st, open, momo.Options{
		FileName: *filePath, DryRun: *dryRun, BatchSize: *batchSize, Logger: logger,
		SourceInfo: func(id string) (string, string) {
			return app.ImportSourceInfo(cfg, id)
		},
		Progress: func(stats domain.ImportStats) {
			if stats.RowsTotal-lastProgress < 5000 && stats.RowsTotal != stats.RowsAnalyzed {
				return
			}
			lastProgress = stats.RowsTotal
			logger.Info("resource CSV import progress",
				"rows", stats.RowsTotal,
				"rows_analyzed", stats.RowsAnalyzed,
				"movies_created", stats.MoviesCreated,
				"resources_created", stats.ResourcesCreated,
				"resources_skipped", stats.ResourcesSkipped)
		},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "import failed:", proxy.RedactText(err.Error()))
		return 1
	}
	if application != nil {
		application.Notify(ctx, fmt.Sprintf(
			"资源 CSV 导入完成：行 %d，资源新增 %d，跳过 %d，影片新增 %d。",
			result.Stats.RowsTotal, result.Stats.ResourcesCreated,
			result.Stats.ResourcesSkipped, result.Stats.MoviesCreated))
	}
	if *reportPath != "" {
		if err := os.MkdirAll(filepath.Dir(*reportPath), 0o755); err != nil {
			fmt.Fprintln(os.Stderr, "import report directory failed:", err)
			return 1
		}
		file, err := os.OpenFile(*reportPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			fmt.Fprintln(os.Stderr, "import report open failed:", err)
			return 1
		}
		err = writeIndentedJSON(file, result)
		closeErr := file.Close()
		if err == nil {
			err = closeErr
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "import report write failed:", err)
			return 1
		}
	}
	if err := writeIndentedJSON(os.Stdout, result); err != nil {
		fmt.Fprintln(os.Stderr, "import output failed:", err)
		return 1
	}
	return 0
}

func commandDeliver(ctx context.Context, cfg config.Config, logger *slog.Logger, args []string) int {
	deliverFlags := flag.NewFlagSet("deliver", flag.ContinueOnError)
	deliverFlags.SetOutput(os.Stderr)
	code := deliverFlags.String("code", "", "normalized production code")
	target := deliverFlags.String("target", "qbittorrent", "delivery target")
	dryRun := deliverFlags.Bool("dry-run", false, "preview without side effects")
	apply := deliverFlags.Bool("apply", false, "create a delivery job and submit it")
	if err := deliverFlags.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*code) == "" {
		fmt.Fprintln(os.Stderr, "deliver requires --code")
		return 2
	}
	if *dryRun && *apply {
		fmt.Fprintln(os.Stderr, "deliver accepts either --dry-run or --apply, not both")
		return 2
	}
	if strings.ToLower(strings.TrimSpace(*target)) != "qbittorrent" {
		fmt.Fprintln(os.Stderr, "M1 only supports --target qbittorrent")
		return 2
	}
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "deliver failed:", proxy.RedactText(err.Error()))
		return 1
	}
	defer application.Close()
	if *apply {
		if err := application.Migrate(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "deliver migration failed:", proxy.RedactText(err.Error()))
			return 1
		}
	}
	plan, err := (&dryrun.Service{
		Store:         application.Store,
		AutoThreshold: 95,
		SaveRoot:      cfg.Qbittorrent.SaveRoot,
	}).PlanByCode(ctx, *code)
	if err != nil {
		printSafeCommandError("deliver preview failed", err)
		return 1
	}
	if !*apply {
		if err := writeIndentedJSON(os.Stdout, plan); err != nil {
			fmt.Fprintln(os.Stderr, "deliver output failed:", err)
			return 1
		}
		return 0
	}

	var chosen *domain.DryRunCandidate
	for index := range plan.Candidates {
		candidate := &plan.Candidates[index]
		if candidate.Status != domain.MatchAutomatic || candidate.Score < 95 ||
			candidate.Target != "qbittorrent" || !candidate.Capability.Supported {
			continue
		}
		chosen = candidate
		break
	}
	if chosen == nil {
		fmt.Fprintln(os.Stderr, "deliver: no automatic qBittorrent candidate; nothing was submitted")
		return 1
	}
	resource, err := application.Store.ResourceByID(ctx, chosen.ResourceID)
	if err != nil {
		printSafeCommandError("deliver resource lookup failed", err)
		return 1
	}
	if resource.MovieID != plan.Movie.ID {
		fmt.Fprintln(os.Stderr, "deliver: resource is not linked to target movie")
		return 1
	}
	qbService, err := application.QBittorrentService()
	if err != nil {
		fmt.Fprintln(os.Stderr, "deliver unavailable:", proxy.RedactText(err.Error()))
		return 1
	}
	result, err := qbService.Apply(ctx, plan.Movie, *resource)
	if err != nil {
		printSafeCommandError("deliver failed", err)
		return 1
	}
	if err := writeIndentedJSON(os.Stdout, result); err != nil {
		fmt.Fprintln(os.Stderr, "deliver output failed:", err)
		return 1
	}
	return 0
}

func commandDeliveryStatus(ctx context.Context, cfg config.Config, logger *slog.Logger, args []string) int {
	statusFlags := flag.NewFlagSet("delivery status", flag.ContinueOnError)
	statusFlags.SetOutput(os.Stderr)
	code := statusFlags.String("code", "", "normalized production code")
	target := statusFlags.String("target", "qbittorrent", "delivery target")
	once := statusFlags.Bool("once", false, "perform one status pass")
	if err := statusFlags.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*code) == "" || !*once {
		fmt.Fprintln(os.Stderr, "delivery status requires --code and --once")
		return 2
	}
	if strings.ToLower(strings.TrimSpace(*target)) != "qbittorrent" {
		fmt.Fprintln(os.Stderr, "M1 only supports --target qbittorrent")
		return 2
	}
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "delivery status failed:", proxy.RedactText(err.Error()))
		return 1
	}
	defer application.Close()
	if err := application.Migrate(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "delivery status migration failed:", proxy.RedactText(err.Error()))
		return 1
	}
	qbService, err := application.QBittorrentService()
	if err != nil {
		fmt.Fprintln(os.Stderr, "delivery status unavailable:", proxy.RedactText(err.Error()))
		return 1
	}
	jobs, err := qbService.JobsByCode(ctx, *code)
	if err != nil {
		printSafeCommandError("delivery status query failed", err)
		return 1
	}
	for index := range jobs {
		job := jobs[index].DeliveryJob
		if _, err := qbService.Refresh(ctx, &job); err != nil {
			printSafeCommandError("delivery status refresh failed", err)
			return 1
		}
	}
	jobs, err = qbService.JobsByCode(ctx, *code)
	if err != nil {
		printSafeCommandError("delivery status query failed", err)
		return 1
	}
	if err := writeIndentedJSON(os.Stdout, jobs); err != nil {
		fmt.Fprintln(os.Stderr, "delivery status output failed:", err)
		return 1
	}
	return 0
}

func printSafeCommandError(prefix string, err error) {
	var fetchErr *fetch.Error
	if errors.As(err, &fetchErr) {
		fmt.Fprintf(os.Stderr, "%s: kind=%s status=%d error=%s\n", prefix, fetchErr.Kind, fetchErr.Status, fetchErr.Error())
		return
	}
	fmt.Fprintln(os.Stderr, prefix+":", proxy.RedactText(err.Error()))
}

type fixtureFetcher struct {
	body []byte
}

func (f fixtureFetcher) Get(_ context.Context, request fetch.Request) (*fetch.Response, error) {
	return &fetch.Response{
		Status:   http.StatusOK,
		Header:   http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
		Body:     f.body,
		FinalURL: request.URL,
		Kind:     fetch.OK,
	}, nil
}

func commandSearch(ctx context.Context, cfg config.Config, logger *slog.Logger, args []string) int {
	searchFlags := flag.NewFlagSet("search", flag.ContinueOnError)
	searchFlags.SetOutput(os.Stderr)
	code := searchFlags.String("code", "", "normalized production code")
	dry := searchFlags.Bool("dry-run", false, "preview routing without creating jobs")
	if err := searchFlags.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*code) == "" {
		fmt.Fprintln(os.Stderr, "search requires --code")
		return 2
	}
	if !*dry {
		fmt.Fprintln(os.Stderr, "M0 only supports search --dry-run")
		return 2
	}
	application, err := openApp(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, "search failed:", proxy.RedactText(err.Error()))
		return 1
	}
	defer application.Close()
	planner := dryrun.Service{Store: application.Store, AutoThreshold: 95}
	plan, err := planner.PlanByCode(ctx, *code)
	if err != nil {
		fmt.Fprintln(os.Stderr, "search failed:", proxy.RedactText(err.Error()))
		return 1
	}
	if err := writeIndentedJSON(os.Stdout, plan); err != nil {
		fmt.Fprintln(os.Stderr, "search output failed:", err)
		return 1
	}
	return 0
}

func writeIndentedJSON(writer io.Writer, value any) error {
	encoder := json.NewEncoder(writer)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}
