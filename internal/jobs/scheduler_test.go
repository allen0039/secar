package jobs

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"
)

func TestStopWaitsForInFlightJob(t *testing.T) {
	scheduler := New(slog.New(slog.NewTextHandler(io.Discard, nil)))
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	scheduler.Add("blocking", func() time.Duration { return time.Hour },
		func(context.Context) error {
			close(started)
			<-release
			close(finished)
			return nil
		})
	scheduler.Start()
	scheduler.tick(context.Background(), time.Now().Add(2*time.Hour))
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("scheduled job did not start")
	}

	stopped := make(chan struct{})
	go func() {
		scheduler.Stop()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("Stop returned before the in-flight job finished")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not return after the in-flight job finished")
	}
	select {
	case <-finished:
	default:
		t.Fatal("job did not finish before Stop returned")
	}
}
