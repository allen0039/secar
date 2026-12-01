package tasks

import (
	"context"
	"testing"
	"time"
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
}
