package tasks

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestManagerEvictsOldestCompletedTasks(t *testing.T) {
	manager := NewManager()
	ids := make([]string, 0, DefaultCompletedLimit+5)
	for index := 0; index < DefaultCompletedLimit+5; index++ {
		operation, err := manager.Start("key-"+time.Duration(index).String(), "test", "test", 0,
			func(context.Context, func(int, string)) (any, error) { return nil, nil })
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, operation.ID)
		if _, err := manager.Wait(context.Background(), operation.ID); err != nil {
			t.Fatal(err)
		}
	}
	if count := manager.CompletedCount(); count != DefaultCompletedLimit {
		t.Fatalf("completed tasks retained = %d, want %d", count, DefaultCompletedLimit)
	}
	for index := 0; index < 5; index++ {
		if _, ok := manager.Get(ids[index]); ok {
			t.Fatalf("oldest task %d was not evicted", index)
		}
	}
	if _, ok := manager.Get(ids[len(ids)-1]); !ok {
		t.Fatal("newest task was evicted")
	}
}

func TestManagerNeverEvictsRunningTasks(t *testing.T) {
	manager := NewManager()
	release := make(chan struct{})
	running, err := manager.Start("long-running", "test", "test", 0,
		func(ctx context.Context, _ func(int, string)) (any, error) {
			select {
			case <-release:
				return nil, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
	if err != nil {
		t.Fatal(err)
	}
	for index := 0; index < DefaultCompletedLimit+5; index++ {
		operation, err := manager.Start("done-"+time.Duration(index).String(), "test", "test", 0,
			func(context.Context, func(int, string)) (any, error) { return nil, nil })
		if err != nil {
			t.Fatal(err)
		}
		if _, err := manager.Wait(context.Background(), operation.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := manager.Get(running.ID); !ok {
		t.Fatal("running task was evicted")
	}
	if count := manager.CompletedCount(); count != DefaultCompletedLimit {
		t.Fatalf("completed tasks retained = %d, want %d", count, DefaultCompletedLimit)
	}
	close(release)
	if _, err := manager.Wait(context.Background(), running.ID); err != nil {
		t.Fatal(err)
	}
}

func TestManagerCancelAllStopsTasks(t *testing.T) {
	manager := NewManager()
	operation, err := manager.Start("cancel-me", "test", "test", 0,
		func(ctx context.Context, _ func(int, string)) (any, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
	if err != nil {
		t.Fatal(err)
	}
	manager.CancelAll()
	final, err := manager.Wait(context.Background(), operation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.State != StateCanceled {
		t.Fatalf("state = %q, want canceled", final.State)
	}
	log, ok := manager.Log(operation.ID)
	if !ok || log.Entries[len(log.Entries)-1].Event != "canceled" {
		t.Fatalf("expected a terminal cancellation entry: %#v", log)
	}
}

func TestManagerLogTracksLiveAndTerminalProgress(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	manager := NewManagerWithContext(ctx)
	reported := make(chan struct{})
	release := make(chan struct{})
	operation, err := manager.Start("demo", "test", "demo", 0,
		func(ctx context.Context, _ func(int, string)) (any, error) {
			Report(ctx, 42, "processed 42 of 100")
			close(reported)
			select {
			case <-release:
				return nil, errors.New("storage unavailable")
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-reported:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	live, ok := manager.Log(operation.ID)
	if !ok || live.Task.State != StateRunning || len(live.Entries) != 2 || live.Entries[1].Progress != 42 {
		t.Fatalf("live log = %#v", live)
	}
	live.Entries[1].Message = "mutated snapshot"
	close(release)
	if _, err := manager.Wait(ctx, operation.ID); err != nil {
		t.Fatal(err)
	}
	final, ok := manager.Log(operation.ID)
	if !ok || final.Task.State != StateFailed || final.Task.Error != "storage unavailable" || len(final.Entries) != 3 ||
		final.Entries[1].Message != "processed 42 of 100" || final.Entries[2].Event != "failed" || final.Entries[2].Progress != 42 {
		t.Fatalf("finished log = %#v", final)
	}
}

func TestLogTextTruncatesOnRuneBoundary(t *testing.T) {
	text := strings.Repeat("中文任务日志", maxLogTextBytes)
	got := LogText(text)
	if !utf8.ValidString(got) || !strings.HasSuffix(got, "…") {
		t.Fatalf("truncated log is not valid UTF-8 or lacks ellipsis: %q", got)
	}
	if len(got) > maxLogTextBytes {
		t.Fatalf("truncated log is %d bytes, limit is %d", len(got), maxLogTextBytes)
	}
}

func TestManagerLogRetentionAndQuietChecks(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	manager := NewManagerWithContext(ctx)
	operation, err := manager.Start("busy", "test", "busy", 0,
		func(_ context.Context, progress func(int, string)) (any, error) {
			for index := 0; index < MaxLogEntries+10; index++ {
				progress(index, fmt.Sprintf("processed %d", index))
			}
			return "private task result", nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Wait(ctx, operation.ID); err != nil {
		t.Fatal(err)
	}
	log, ok := manager.Log(operation.ID)
	if !ok || len(log.Entries) != MaxLogEntries || log.Omitted != 12 || log.OmittedAfter != leadingLogEntries ||
		log.Entries[0].Event != "started" || log.Entries[MaxLogEntries-1].Event != "succeeded" || log.Task.Result != nil {
		t.Fatalf("bounded log = %#v", log)
	}
	quiet, err := manager.StartWithOptions("check", "test", "quiet", 0,
		func(context.Context, func(int, string)) (any, error) { return nil, nil }, StartOptions{QuietUntilProgress: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Wait(ctx, quiet.ID); err != nil {
		t.Fatal(err)
	}
	if recent := manager.Recent(10); len(recent) != 1 || recent[0].ID != operation.ID {
		t.Fatalf("quiet check appeared in history: %#v", recent)
	}
}
