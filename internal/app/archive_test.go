package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"mgb-light/internal/archive"
	"mgb-light/internal/tasks"
)

func TestTransientArchiveFailuresAreNotMarkedProcessed(t *testing.T) {
	for _, err := range []error{
		archive.ErrEncrypted,
		context.Canceled,
		context.DeadlineExceeded,
	} {
		if !transientArchiveFailure(err) {
			t.Fatalf("%v should be treated as transient", err)
		}
	}
	for _, err := range []error{
		archive.ErrUnsafePath,
		archive.ErrLimitExceeded,
		archive.ErrNoExtractor,
		errors.New("corrupt archive"),
	} {
		if transientArchiveFailure(err) {
			t.Fatalf("%v should be recorded as a permanent failure", err)
		}
	}
}

func TestRunTaskSerializedRejectsOverlappingScheduledWork(t *testing.T) {
	manager := tasks.NewManager()
	application := &App{Tasks: manager}
	release := make(chan struct{})
	running, err := manager.Start("emby:sync", "emby_sync", "manual", 0,
		func(context.Context, func(int, string)) (any, error) {
			<-release
			return "manual", nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := application.RunTaskSerialized(context.Background(), "emby:sync", "emby_sync",
		"scheduled", time.Minute, func(context.Context) (any, error) { return "scheduled", nil }); !errors.Is(err, tasks.ErrAlreadyRunning) {
		t.Fatalf("overlapping scheduled task error = %v", err)
	}
	close(release)
	if _, err := manager.Wait(context.Background(), running.ID); err != nil {
		t.Fatal(err)
	}
	result, err := application.RunTaskSerialized(context.Background(), "emby:sync", "emby_sync",
		"scheduled", time.Minute, func(context.Context) (any, error) { return "scheduled", nil })
	if err != nil || result != "scheduled" {
		t.Fatalf("serialized task result=%v err=%v", result, err)
	}
}
