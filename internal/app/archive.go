package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mgb-light/internal/archive"
	"mgb-light/internal/store"
	"mgb-light/internal/tasks"
)

// ArchiveExtractResult summarizes one pass over every enabled watch folder.
type ArchiveExtractResult struct {
	Runs      []store.ArchiveRun `json:"runs"`
	Scanned   int                `json:"scanned"`
	Extracted int                `json:"extracted"`
	Failed    int                `json:"failed"`
	Files     int                `json:"files"`
	Bytes     int64              `json:"bytes"`
	Items     []archive.Result   `json:"items"`
}

type archiveItemDetail struct {
	Path      string   `json:"path"`
	OutputDir string   `json:"output_dir"`
	Kind      string   `json:"kind"`
	Status    string   `json:"status"`
	Files     int      `json:"files"`
	Bytes     int64    `json:"bytes"`
	Method    string   `json:"method,omitempty"`
	Error     string   `json:"error,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
}

func (a *App) archiveOptions() archive.Options {
	cfg := a.Config.Automation
	return archive.Options{
		Passwords:     cfg.ArchivePasswords,
		MaxTotalBytes: cfg.ArchiveMaxTotalBytes,
		Timeout:       time.Hour,
		KeepFiles:     true,
	}
}

// ExtractArchivesOnce runs every enabled rule sequentially. A failing rule is
// recorded and does not abort the remaining rules.
func (a *App) ExtractArchivesOnce(ctx context.Context) (*ArchiveExtractResult, error) {
	rules, err := a.Store.ListArchiveRules(ctx)
	if err != nil {
		return nil, err
	}
	enabled := 0
	for _, rule := range rules {
		if rule.Enabled {
			enabled++
		}
	}
	result := &ArchiveExtractResult{Runs: []store.ArchiveRun{}, Items: []archive.Result{}}
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		if err := ctx.Err(); err != nil {
			return result, err
		}
		completed := len(result.Runs)
		tasks.Report(ctx, 5+completed*90/enabled, fmt.Sprintf("正在扫描解压规则 %d/%d：%s", completed+1, enabled, rule.Name))
		run := a.extractRule(ctx, rule, func(current, total int) {
			percent := 5 + (completed*90+(current-1)*90/total)/enabled
			tasks.Report(ctx, percent, fmt.Sprintf("规则 %d/%d：正在处理压缩包 %d/%d", completed+1, enabled, current, total))
		})
		result.Runs = append(result.Runs, *run)
		result.Scanned += run.Scanned
		result.Extracted += run.Extracted
		result.Failed += run.Failed
		result.Bytes += run.BytesTotal
		var details []archiveItemDetail
		if len(run.Detail) > 0 {
			_ = json.Unmarshal(run.Detail, &details)
		}
		for _, detail := range details {
			result.Files += detail.Files
			result.Items = append(result.Items, archive.Result{
				Path: detail.Path, OutputDir: detail.OutputDir, Kind: detail.Kind,
				Files: detail.Files, Bytes: detail.Bytes, Method: detail.Method,
				Warnings: detail.Warnings,
			})
		}
	}
	if enabled > 0 {
		tasks.Report(ctx, 98, fmt.Sprintf("扫描 %d 个压缩包，解压 %d 个，失败 %d 个", result.Scanned, result.Extracted, result.Failed))
	}
	return result, nil
}

func (a *App) extractRule(ctx context.Context, rule store.ArchiveRule, progress func(int, int)) *store.ArchiveRun {
	run := &store.ArchiveRun{
		ID:        archiveRunID(rule.ID),
		RuleID:    rule.ID,
		RuleName:  rule.Name,
		Status:    "running",
		StartedAt: time.Now().UTC(),
	}
	if err := a.Store.CreateArchiveRun(ctx, run); err != nil {
		a.Logger.Warn("archive run could not be recorded", "rule", rule.ID, "error", err.Error())
	}
	finish := func(status, kind, text string, details []archiveItemDetail, files int) *store.ArchiveRun {
		now := time.Now().UTC()
		run.Status = status
		run.ErrorKind = kind
		run.ErrorText = text
		run.FinishedAt = &now
		if payload, err := json.Marshal(details); err == nil {
			run.Detail = payload
		}
		if err := a.Store.FinishArchiveRun(context.WithoutCancel(ctx), run); err != nil {
			a.Logger.Warn("archive run could not be finalized", "run", run.ID, "error", err.Error())
		}
		return run
	}

	minAge := time.Duration(rule.MinAgeSeconds) * time.Second
	candidates, err := archive.Collect(rule.WatchPath, minAge, time.Now())
	if err != nil {
		return finish("failed", "scan_failed", err.Error(), nil, 0)
	}
	run.Scanned = len(candidates)
	details := make([]archiveItemDetail, 0, len(candidates))
	files := 0
	skipped := 0
	for index, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return finish("failed", "canceled", "archive extraction was canceled", details, files)
		}
		progress(index+1, len(candidates))
		fingerprint := archive.Fingerprint(candidate)
		if seen, seenErr := a.Store.ArchiveSeen(ctx, fingerprint); seenErr == nil && seen {
			// The same file (same path, size, and mtime) was already handled;
			// a scheduler pass must not re-extract it every interval.
			skipped++
			continue
		}
		outputDir := filepath.Join(rule.OutputPath, strings.TrimSuffix(filepath.Base(candidate.Path), filepath.Ext(candidate.Path)))
		extracted, extractErr := archive.Extract(ctx, candidate.Path, outputDir, a.archiveOptions())
		detail := archiveItemDetail{
			Path: candidate.Path, OutputDir: outputDir, Kind: candidate.Kind,
			Files: extracted.Files, Bytes: extracted.Bytes, Method: extracted.Method,
			Warnings: extracted.Warnings,
		}
		if extractErr != nil {
			detail.Status = "failed"
			detail.Error = extractErr.Error()
			run.Failed++
			details = append(details, detail)
			// Password-required, timeout, and cancellation failures are
			// transient: recording them in archive_processed would skip the
			// file forever after one unlucky pass.
			if !transientArchiveFailure(extractErr) {
				_ = a.Store.MarkArchiveProcessed(ctx, fingerprint, candidate.Path, rule.ID,
					candidate.Size, "failed", archive.ExitKind(extractErr))
			}
			a.Logger.Warn("archive extraction failed",
				"path", candidate.Path, "kind", archive.ExitKind(extractErr), "error", extractErr.Error())
			continue
		}
		detail.Status = "extracted"
		run.Extracted++
		run.BytesTotal += extracted.Bytes
		files += extracted.Files
		details = append(details, detail)
		_ = a.Store.MarkArchiveProcessed(ctx, fingerprint, candidate.Path, rule.ID,
			candidate.Size, "extracted", "")
		if rule.DeleteAfterOK {
			if err := os.Remove(candidate.Path); err != nil {
				a.Logger.Warn("archive could not be removed after extraction",
					"path", candidate.Path, "error", err.Error())
			}
		}
	}
	if skipped > 0 {
		a.Logger.Debug("archive pass skipped already-processed files",
			"rule", rule.ID, "skipped", skipped)
	}
	status := "succeeded"
	if run.Failed > 0 {
		status = "partial"
	}
	return finish(status, "", "", details, files)
}

// transientArchiveFailure reports errors that may succeed on a later pass.
func transientArchiveFailure(err error) bool {
	return errors.Is(err, archive.ErrEncrypted) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded)
}

func archiveRunID(ruleID string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d", ruleID, time.Now().UnixNano())))
	return "arc_" + hex.EncodeToString(sum[:])[:16]
}

// SaveArchiveRule validates and stores one watch rule.
func (a *App) SaveArchiveRule(ctx context.Context, rule *store.ArchiveRule) error {
	if strings.TrimSpace(rule.ID) == "" {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d", rule.Name, time.Now().UnixNano())))
		rule.ID = "arule_" + hex.EncodeToString(sum[:])[:16]
	}
	return a.Store.SaveArchiveRule(ctx, rule)
}

// StartArchiveExtract runs one extraction pass as a background task.
func (a *App) StartArchiveExtract() (*tasks.Operation, error) {
	return a.Tasks.Start("archives:extract", "archive_extract", "Extract downloaded archives", 2*time.Hour,
		func(ctx context.Context, progress func(int, string)) (any, error) {
			progress(2, "正在扫描监控目录")
			result, err := a.ExtractArchivesOnce(ctx)
			if err != nil {
				return nil, err
			}
			if len(result.Runs) == 0 {
				progress(98, "没有启用的解压规则")
			}
			return result, nil
		})
}

// ErrArchiveRuleNotFound keeps handler code readable without importing store.
var ErrArchiveRuleNotFound = errors.New("archive rule not found")
