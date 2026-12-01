package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"mgb-light/internal/domain"
)

func TestDeliveryRetryOpensNewRoundAndKeepsHistory(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	movie, resource := deliveryFixture(t, st)
	job, _, err := st.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: "qb",
		SavePath: "/downloads/fixture", DeliveryKey: "qb:magnet:retry",
	})
	if err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 3; index++ {
		if _, err := st.AppendDeliveryAttempt(ctx, job.ID, "failed", "timeout", "boom", time.Time{}, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.AppendDeliveryAttempt(ctx, job.ID, "failed", "timeout", "boom", time.Time{}, time.Time{}); !errors.Is(err, ErrAttemptLimit) {
		t.Fatalf("expected attempt limit, got %v", err)
	}
	if err := st.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryFailed, ""); err != nil {
		t.Fatal(err)
	}

	prepared, err := st.PrepareDeliveryRetry(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.State != domain.DeliveryPending {
		t.Fatalf("state = %q", prepared.State)
	}
	if prepared.RetryRound != 1 {
		t.Fatalf("retry round = %d", prepared.RetryRound)
	}
	if count, err := st.DeliveryAttemptCount(ctx, job.ID); err != nil || count != 0 {
		t.Fatalf("round attempt count = %d err=%v", count, err)
	}
	if history, err := st.DeliveryAttemptHistory(ctx, job.ID); err != nil || history != 3 {
		t.Fatalf("attempt history = %d err=%v", history, err)
	}

	for index := 0; index < 3; index++ {
		if _, err := st.AppendDeliveryAttempt(ctx, job.ID, "failed", "timeout", "boom", time.Time{}, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.AppendDeliveryAttempt(ctx, job.ID, "failed", "timeout", "boom", time.Time{}, time.Time{}); !errors.Is(err, ErrAttemptLimit) {
		t.Fatalf("second round expected attempt limit, got %v", err)
	}
	if history, err := st.DeliveryAttemptHistory(ctx, job.ID); err != nil || history != 6 {
		t.Fatalf("attempt history after second round = %d err=%v", history, err)
	}
	if count, err := st.DeliveryAttemptCount(ctx, job.ID); err != nil || count != 3 {
		t.Fatalf("round attempt count after second round = %d err=%v", count, err)
	}
}

func TestPrepareDeliveryRetryRejectsNonFailedJobs(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	movie, resource := deliveryFixture(t, st)
	job, _, err := st.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: "qb",
		SavePath: "/downloads/fixture", DeliveryKey: "qb:magnet:pending",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PrepareDeliveryRetry(ctx, job.ID); err != nil {
		t.Fatalf("pending job should be retryable idempotently: %v", err)
	}
	if err := st.TransitionDeliveryJob(ctx, job.ID, domain.DeliverySubmitted, "hash"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PrepareDeliveryRetry(ctx, job.ID); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("submitted job retry error = %v", err)
	}
	if err := st.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryDownloading, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryCompleted, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PrepareDeliveryRetry(ctx, job.ID); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("completed job retry error = %v", err)
	}
}

func TestPrepareDeliveryRetryUnknownJob(t *testing.T) {
	st := newTestStore(t)
	if _, err := st.PrepareDeliveryRetry(context.Background(), "missing-job"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing job retry error = %v", err)
	}
}

func TestRevertDeliveryRetryRestoresFailedWithoutAttempts(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	job := failedRetryFixture(t, st, "qb:magnet:revert")

	prepared, err := st.PrepareDeliveryRetry(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.State != domain.DeliveryPending || prepared.RetryRound != 1 {
		t.Fatalf("prepared = %#v", prepared)
	}
	if err := st.RevertDeliveryRetry(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	after, err := st.DeliveryJobByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != domain.DeliveryFailed || after.RetryRound != 0 {
		t.Fatalf("job after revert = %#v", after)
	}
	if count, err := st.DeliveryAttemptHistory(ctx, job.ID); err != nil || count != 0 {
		t.Fatalf("attempt history = %d err=%v", count, err)
	}
}

func TestRevertDeliveryRetryKeepsRoundWithRecordedAttempts(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	job := failedRetryFixture(t, st, "qb:magnet:attempted")
	if _, err := st.PrepareDeliveryRetry(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendDeliveryAttempt(ctx, job.ID, "failed", "network", "boom", time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := st.RevertDeliveryRetry(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	after, err := st.DeliveryJobByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != domain.DeliveryPending || after.RetryRound != 1 {
		t.Fatalf("job with a recorded attempt was reverted: %#v", after)
	}
}

func TestRevertDeliveryRetryLeavesSubmittedJobAlone(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	job := failedRetryFixture(t, st, "qb:magnet:submitted")
	if _, err := st.PrepareDeliveryRetry(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.TransitionDeliveryJob(ctx, job.ID, domain.DeliverySubmitted, "hash"); err != nil {
		t.Fatal(err)
	}
	if err := st.RevertDeliveryRetry(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	after, err := st.DeliveryJobByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != domain.DeliverySubmitted || after.RetryRound != 1 {
		t.Fatalf("submitted job was reverted: %#v", after)
	}
}

func TestConcurrentPrepareDeliveryRetryOpensSingleRound(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	job := failedRetryFixture(t, st, "qb:magnet:concurrent-retry")
	const workers = 8
	var wg sync.WaitGroup
	rounds := make([]int, workers)
	errs := make(chan error, workers)
	for index := 0; index < workers; index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			prepared, err := st.PrepareDeliveryRetry(ctx, job.ID)
			if err != nil {
				errs <- err
				return
			}
			rounds[index] = prepared.RetryRound
		}(index)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	for index, round := range rounds {
		if round != 1 {
			t.Fatalf("worker %d saw round %d, want a single round", index, round)
		}
	}
	after, err := st.DeliveryJobByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.RetryRound != 1 || after.State != domain.DeliveryPending {
		t.Fatalf("job after concurrent retries = %#v", after)
	}
}

func failedRetryFixture(t *testing.T, st *Store, key string) *domain.DeliveryJob {
	t.Helper()
	ctx := context.Background()
	movie, resource := deliveryFixture(t, st)
	job, _, err := st.CreateOrGetDeliveryJob(ctx, domain.DeliveryJob{
		MovieID: movie.ID, ResourceID: resource.ID, TargetID: "qb",
		SavePath: "/downloads/fixture", DeliveryKey: key,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.TransitionDeliveryJob(ctx, job.ID, domain.DeliveryFailed, ""); err != nil {
		t.Fatal(err)
	}
	return job
}
